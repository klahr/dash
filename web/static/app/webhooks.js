import { $, dateTimeText, h } from "./dom.js";
import { api, here } from "./api.js";
import { ask, attempt, busy, fail, guardDiscard, toast } from "./dialogs.js";
import { state } from "./state.js";
import { projectKey } from "./events.js";
import { accountSection } from "./accountsheet.js";
import { copyBlock } from "./prefs.js";
import { agoText } from "../time.js";
import { sheetDraft } from "./sheetdraft.js";

// ------------------------------------------------------------------ notification webhooks
// Outgoing webhooks: a project's, in its settings, and the user's personal
// ones (every project of their org), in Account → Notifications. They save as
// you go, not with the settings form. Each row can show its recent
// deliveries.
export const WEBHOOK_EVENTS = {
  "task.review": "Ready for review",
  "task.failed": "Failed",
  "task.merged": "Merged",
  "permission.needed": "Claude needs approval",
  "goal.attention": "Goal needs you, done or out of budget",
  "issue.new": "New issue: a draft from a scan or Claude",
  "build.failing": "Build failing",
  "deploy.failed": "Deploy failed",
  "runner.disk": "Runner disk nearly full",
  "spend.warning": "Spending at 80% of a cap",
  "checkout.behind": "Checkout left behind origin",
  "webhook.test": "Test",
  "summary": "Summary",
};
// Opt-in events: a new webhook doesn't send them until ticked.
const OPT_IN = ["checkout.behind", "issue.new"];
export const WEBHOOK_FORMATS = { json: "JSON", slack: "Slack", ntfy: "ntfy" };
// A scope is one list of webhooks: where it shows, and where it's read and added.
// prefix: the computer its webhooks live on. /api/webhooks/{id} isn't hub-only,
// so a personal webhook's calls must name the hub (""), not the open project's computer.
const hookScopes = {
  project: { list: [], info: null, el: "#settings-webhooks", hint: "#settings-webhooks-hint", secret: "#webhook-secret",
    // owner by key: state.project is a new object after each settings save or reload.
    path: () => `/api/projects/${state.project.id}/webhooks`, owner: () => projectKey(state.project), prefix: here },
  personal: { list: [], info: null, el: "#me-webhooks", hint: "#me-webhooks-hint", secret: "#me-webhook-secret",
    path: () => "/api/me/webhooks", owner: () => "me", personal: true, prefix: () => "" },
};
// editing: the webhook in the edit sheet (null: a new one), in scope;
// history: webhook id → its deliveries, for the rows showing them.
const hooks = { editing: null, scope: hookScopes.project, history: new Map() };
const webhookHost = (u) => { try { return new URL(u).host; } catch { return u; } };

export async function loadWebhooks(sc = hookScopes.project) {
  const owner = sc.owner();
  let res;
  try {
    res = await api("GET", sc.path(), undefined, sc.prefix());
  } catch (e) {
    if (sc.personal) throw e;
    if (sc.owner() !== owner) return;
    if (e?.status === 404 || e?.status === 405) {
      $("#settings-webhooks-field").hidden = true; // an older Dash on another computer, without webhooks
      return;
    }
    // Anything else (a 502, a dropped connection) may pass: say so, rather
    // than hide the section or show "No webhooks yet" as if they were gone.
    sc.list = [];
    sc.info = null;
    sc.failed = true;
    $("#settings-webhooks-field").hidden = false;
    $(sc.hint).hidden = true;
    $(sc.el).replaceChildren(h("li", { class: "hint err-text" }, `Couldn't load the webhooks: ${e?.message || e}. `,
      h("button", { class: "btn small", type: "button", onclick: () => loadWebhooks(sc).catch(fail) }, "Try again")));
    return;
  }
  if (sc.owner() !== owner) return;
  sc.list = res.webhooks;
  sc.info = res;
  sc.failed = false;
  if (!sc.personal) $("#settings-webhooks-field").hidden = false;
  renderWebhooks(sc);
}

// The personal webhooks are part of Account → Notifications.
accountSection("notifications", loadMyWebhooks);
async function loadMyWebhooks() {
  await loadWebhooks(hookScopes.personal);
}
// A signing secret is shown once: it goes when its sheet closes, not when
// its section loads again (switching sections mustn't lose it).
const dropSecret = (sc) => () => { $(sc.secret).hidden = true; $(sc.secret).replaceChildren(); };
$("#settings-sheet").addEventListener("close", dropSecret(hookScopes.project));
$("#account-sheet").addEventListener("close", dropSecret(hookScopes.personal));
// changedHooks tells Notifications (the summary's Send it to) that the personal webhooks changed.
const changedHooks = (sc) => { if (sc.personal) document.dispatchEvent(new Event("dash:mywebhooks")); };

export function webhookStatus(w) {
  if (!w.last_at) return h("span", { class: "item-sub hint" }, "Nothing sent yet");
  const what = WEBHOOK_EVENTS[w.last_event] || w.last_event;
  if (w.last_error) return h("span", { class: "item-sub hint err-text", title: w.last_error }, `${what} failed ${agoText(w.last_at)}: ${w.last_error}`);
  return h("span", { class: "item-sub hint" }, `${what} delivered ${agoText(w.last_at)}`);
}

// webhookHistory is a webhook's recent deliveries, newest first, under its row.
function webhookHistory(w, sc) {
  const ds = hooks.history.get(w.id);
  if (!ds) return h("li", { class: "webhook-history hint" }, "Loading…");
  if (!ds.length) return h("li", { class: "webhook-history hint" }, "Nothing sent yet.");
  return h("li", { class: "webhook-history", "aria-label": `Deliveries to ${w.name || webhookHost(w.url)}` },
    h("ol", {}, ...ds.map((d) => {
      const about = [sc.personal || !d.project_id || d.project_id !== state.project?.id ? d.project : "", d.subject].filter(Boolean).join(" · ");
      const result = [d.error ? "Failed" : "Delivered", d.status ? `HTTP ${d.status}` : "", d.attempts > 1 ? `${d.attempts} tries` : "", `${d.duration_ms} ms`].filter(Boolean).join(" · ");
      return h("li", {},
        h("time", { class: "wh-when", datetime: d.at, title: dateTimeText(d.at) }, agoText(d.at)),
        h("span", { class: "wh-what" }, WEBHOOK_EVENTS[d.event] || d.event, about ? h("span", { class: "hint" }, ` · ${about}`) : null),
        h("span", { class: `wh-result ${d.error ? "err-text" : "hint"}` }, result),
        d.error ? h("span", { class: "wh-error hint err-text" }, d.error) : null);
    })));
}

async function loadWebhookHistory(w, sc) {
  let res;
  try {
    res = await api("GET", `/api/webhooks/${w.id}/deliveries`, undefined, sc.prefix());
  } catch (e) {
    // Not left on "Loading…": the row closes, and History opens it again.
    if (hooks.history.get(w.id) === null) { hooks.history.delete(w.id); renderWebhooks(sc); }
    throw e;
  }
  if (!hooks.history.has(w.id)) return; // closed meanwhile
  hooks.history.set(w.id, res.deliveries);
  renderWebhooks(sc);
}

function renderWebhooks(sc = hookScopes.project) {
  const hint = $(sc.hint);
  const notes = [];
  if (sc.info && !sc.info.enabled) notes.push("This Dash doesn't send notifications (a runner: its hub does).");
  if (sc.info && sc.info.enabled && !sc.info.links) notes.push("Set -public-url so notifications link back to the task.");
  hint.hidden = !notes.length;
  hint.textContent = notes.join(" ");
  const owner = sc.owner();
  const done = (w) => {
    sc.list = sc.list.map((x) => (x.id === w.id ? w : x));
    if (hooks.history.has(w.id)) loadWebhookHistory(w, sc).catch(fail);
    renderWebhooks(sc);
    changedHooks(sc);
  };
  const rows = [];
  for (const w of sc.list) {
    const open = hooks.history.has(w.id);
    rows.push(h("li", { class: "item-row webhook-row" },
      h("input", { type: "checkbox", checked: w.enabled, title: w.enabled ? "On: click to pause" : "Paused: click to turn on", "aria-label": `${w.name || webhookHost(w.url)} on`,
        onchange: attempt(async (e) => {
          const box = e.target;
          try { done(await api("PATCH", `/api/webhooks/${w.id}`, { enabled: box.checked }, sc.prefix())); } catch (err) { box.checked = !box.checked; throw err; }
        }) }),
      h("span", { class: "runner-name" }, w.name || webhookHost(w.url), h("span", { class: "hint" }, ` · ${WEBHOOK_FORMATS[w.format] || w.format}${w.enabled ? "" : " · paused"}`)),
      webhookStatus(w),
      h("span", { class: "webhook-actions" },
        h("button", { class: "btn small", type: "button", onclick: attempt((e) => busy(e.currentTarget, async () => {
          const res = await api("POST", `/api/webhooks/${w.id}/test`, undefined, sc.prefix());
          if (res.webhook) done(res.webhook);
          if (res.ok) toast("Test notification delivered", { tone: "ok" });
          else throw new Error(`Test failed: ${res.error}`);
        })) }, "Send test"),
        h("button", { class: "btn small", type: "button", "aria-expanded": String(open), onclick: attempt(async () => {
          if (open) { hooks.history.delete(w.id); renderWebhooks(sc); return; }
          hooks.history.set(w.id, null);
          renderWebhooks(sc);
          await loadWebhookHistory(w, sc);
        }) }, open ? "Hide history" : "History"),
        h("button", { class: "btn small", type: "button", onclick: () => editWebhook(w, sc) }, "Edit…"),
        w.format === "json" ? h("button", { class: "btn small", type: "button", onclick: attempt(async () => {
          if (!await ask({ title: "Rotate the signing secret?", body: "The current secret stops working at once: update your receiver with the new one.", ok: "Rotate" })) return;
          const res = await api("POST", `/api/webhooks/${w.id}/rotate`, undefined, sc.prefix());
          showWebhookSecret(res.secret, sc);
        }) }, "Rotate secret…") : null,
        h("button", { class: "btn small danger", type: "button", onclick: attempt(async () => {
          if (!await ask({ title: `Delete ${w.name || webhookHost(w.url)}?`, body: "Dash stops sending notifications to it, and forgets its history.", ok: "Delete", danger: true })) return;
          await api("DELETE", `/api/webhooks/${w.id}`, undefined, sc.prefix());
          sc.list = sc.list.filter((x) => x.id !== w.id);
          hooks.history.delete(w.id);
          if (sc.owner() === owner) renderWebhooks(sc);
          changedHooks(sc);
        }) }, "Delete…"))));
    if (open) rows.push(webhookHistory(w, sc));
  }
  $(sc.el).replaceChildren(...(rows.length ? rows : [h("li", { class: "hint" }, "No webhooks yet.")]));
}

function showWebhookSecret(secret, sc = hookScopes.project) {
  const el = $(sc.secret);
  el.replaceChildren(
    h("p", {}, "Copy the signing secret now: Dash doesn't show it again."),
    copyBlock(secret, "Secret copied", { pre: true }),
    h("p", { class: "hint" }, "Each delivery has a ", h("code", {}, "Dash-Signature: t=<unix time>,v1=<signature>"),
      " header: the hex HMAC-SHA256 of ", h("code", {}, "<t>.<body>"), " with this secret. Check it, and that t is recent, before trusting the request."));
  el.hidden = false;
}

function editWebhook(w = null, sc = hookScopes.project) {
  hooks.editing = w;
  hooks.scope = sc;
  const f = $("#webhook-form");
  $("#webhook-title").textContent = `${w ? "Edit" : "Add"}${sc.personal ? " personal" : ""} webhook`;
  f.format.value = w?.format || "slack";
  f.url.value = w?.url || "";
  f.name.value = w?.name || "";
  f.token.value = "";
  f.token_clear.checked = false;
  f.enabled.checked = w ? w.enabled : true;
  // A runner's checkout left behind origin is opt-in: it matters to whoever sits at that runner.
  // So are new issues: a scan can find many at once.
  const on = new Set(w ? w.events : Object.keys(WEBHOOK_EVENTS).filter((e) => !OPT_IN.includes(e)));
  $("#webhook-events").replaceChildren(...(sc.info?.events || Object.keys(WEBHOOK_EVENTS).filter((e) => e !== "webhook.test" && e !== "summary")).map((e) =>
    h("label", { class: "toggle" }, h("input", { type: "checkbox", name: "event", value: e, checked: on.has(e) }), h("span", {}, WEBHOOK_EVENTS[e] || e))));
  syncWebhookForm();
  webhookFormWas = webhookFormValues(f);
  $("#webhook-sheet").returnValue = "";
  $("#webhook-sheet").showModal();
  // Its name is kept in this browser until saved; never the URL (for Slack it is
  // itself the secret) nor the token.
  webhookDraft.open(`${sc.personal ? "me" : state.project ? state.project.id : ""}/${w?.id || "new"}`);
}
$("#webhook-form").url.dataset.nodraft = "";
const webhookDraft = sheetDraft($("#webhook-sheet"), { keep: true });

// Save keeps the sheet open, busy, until the webhook is saved: it closes only
// then, and stays with what was typed if saving fails. Meanwhile it can't be
// closed, so no other webhook is opened in it before the answer comes.
// (Registered before guardDiscard, so it stops its handlers while saving.)
let webhookSaving = false;
$("#webhook-form").addEventListener("submit", (e) => {
  if (webhookSaving) { e.preventDefault(); e.stopImmediatePropagation(); return; }
  if (e.submitter?.value !== "save") return;
  e.preventDefault();
  attempt(saveWebhook)(e.submitter);
});
$("#webhook-sheet").addEventListener("cancel", (e) => {
  if (webhookSaving) { e.preventDefault(); e.stopImmediatePropagation(); }
});

// The sheet asks before it drops what was typed (Esc, its backdrop, ×): a
// pasted Slack URL or token isn't kept anywhere else.
let webhookFormWas = "";
const webhookFormValues = (f) => JSON.stringify([...new FormData(f)]);
guardDiscard($("#webhook-sheet"), $("#webhook-form"), () => webhookFormValues($("#webhook-form")) !== webhookFormWas,
  () => (hooks.editing ? `Discard your changes to ${hooks.editing.name || webhookHost(hooks.editing.url)}?` : "Discard this webhook?"));

// jsonHint says how to get the signing secret: only adding a webhook shows it,
// so one that's edited (or switched to JSON) needs Rotate secret….
function jsonHint(w) {
  if (!w) return "Dash shows the signing secret once, after you save.";
  if (w.format !== "json") return "To get the signing secret, save, then choose Rotate secret… in the webhook's row.";
  return "Saving keeps the signing secret. For a new one, choose Rotate secret… in the webhook's row.";
}

function syncWebhookForm() {
  const f = $("#webhook-form");
  const fmt = f.format.value;
  const w = hooks.editing;
  const info = hooks.scope.info;
  $("#webhook-token-row").hidden = fmt !== "ntfy" && !w?.has_token;
  $("#webhook-token-clear-row").hidden = !w?.has_token;
  f.token.placeholder = w?.has_token ? "Saved: type a new one to replace it" : "";
  f.url.placeholder = { slack: "https://hooks.slack.com/services/…", ntfy: "https://ntfy.sh/my-dash-topic", json: "https://example.com/dash-webhook" }[fmt];
  const priv = info && !info.allow_private ? " Private and local network addresses aren't allowed on this Dash." : "";
  const hint = $("#webhook-format-hint");
  hint.textContent = ({
    slack: "",
    ntfy: "Approval requests get Approve and Deny buttons that work for 15 minutes.",
    json: jsonHint(w),
  }[fmt] + priv).trim();
  hint.hidden = !hint.textContent;
}
$("#webhook-form").addEventListener("change", (e) => { if (e.target.name === "format") syncWebhookForm(); });
$("#webhook-add").addEventListener("click", () => editWebhook(null, hookScopes.project));
$("#me-webhook-add").addEventListener("click", () => editWebhook(null, hookScopes.personal));
// The token isn't kept once the sheet closes, saved or not.
$("#webhook-sheet").addEventListener("close", () => { $("#webhook-form").token.value = ""; });

async function saveWebhook(btn) {
  const f = $("#webhook-form");
  const w = hooks.editing;
  const sc = hooks.scope;
  const body = {
    format: f.format.value,
    url: f.url.value.trim(),
    name: f.name.value.trim(),
    enabled: f.enabled.checked,
    events: [...f.querySelectorAll('input[name="event"]:checked')].map((x) => x.value),
  };
  if (f.token.value.trim()) body.token = f.token.value.trim();
  else if (f.token_clear.checked) body.token = "";
  // What was typed stays in the open sheet if this fails: Save tries again.
  webhookSaving = true;
  try {
    await busy(btn, async () => {
      if (w) {
        const saved = await api("PATCH", `/api/webhooks/${w.id}`, body, sc.prefix());
        sc.list = sc.list.map((x) => (x.id === saved.id ? saved : x));
        toast("Webhook saved");
      } else {
        const res = await api("POST", sc.path(), body, sc.prefix());
        sc.list = [...sc.list, res.webhook];
        if (res.webhook.format === "json") showWebhookSecret(res.secret, sc);
        toast("Webhook added: try Send test", { tone: "ok" });
      }
    }, { label: "Saving…" });
  } finally {
    webhookSaving = false;
  }
  webhookDraft.done();
  $("#webhook-sheet").close("save");
  // After a failed load sc.list is only what was added since: load it all.
  if (sc.failed) loadWebhooks(sc).catch(fail);
  else renderWebhooks(sc);
  changedHooks(sc);
}
