import { $, dateTimeText, fill, h } from "./dom.js";
import { api } from "./api.js";
import { attempt, busy, toast } from "./dialogs.js";
import { fieldError, saveField, saveQueue } from "./autosave.js";
import { state } from "./state.js";
import { accountSection, openAccount } from "./accountsheet.js";
import { WEBHOOK_EVENTS, WEBHOOK_FORMATS } from "./webhooks.js";

// ------------------------------------------------------------------ Account → Notifications
// All of the user's own notifications, in one section. Their settings in
// their org, kept by the hub (GET/PUT /api/me/notifications): a daily or
// weekly summary (when, of which projects, where it goes, what is in it),
// whose tasks they hear about and which events push to their browsers.
// Beside them: this browser's push switch (a preference, prefs.js) and
// their personal webhooks, which get each event as it happens
// (webhooks.js). Each change saves at once (the time on blur); while the
// summary isn't complete, what's missing shows under its field and the
// summary's when and where wait for it.
const PUSH_LABELS = {
  "task.review": "A task is ready for review",
  "task.failed": "A task failed",
  "permission.needed": "Claude needs your approval",
  "goal.attention": "A goal needs you, is done or out of budget",
  "build.failing": "The build starts failing",
  "deploy.failed": "A deploy fails",
  "runner.disk": "A runner's disk is nearly full",
  "spend.warning": "A task or project reaches 80% of a spending cap",
  "issue.new": "A scan or Claude adds a draft for a new issue",
};
// Card news (card.activity) is its own setting, not one of the push events.
const CARDS_LABEL = "Planning: you're mentioned or added to a card";
const INCLUDE = ["issues", "review", "failed", "merged", "goals", "builds"];
const browserZone = () => { try { return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC"; } catch { return "UTC"; } };
const hookName = (w) => w.name || (() => { try { return new URL(w.url).host; } catch { return w.url; } })();
const form = $("#notify-form");
let view = null; // the last GET/PUT answer

accountSection("notifications", loadNotify);
async function loadNotify() {
  view = await api("GET", "/api/me/notifications");
  for (const el of form.querySelectorAll(".field-error")) el.remove();
  renderNotify();
}

function renderNotify() {
  const s = view.settings;
  const org = state.me?.org?.name;
  $("#notify-intro").textContent = `Kept for you in ${org || "this organization"}, on every device.`;
  const off = $("#notify-off");
  off.hidden = view.enabled;
  off.textContent = view.enabled ? "" : "This Dash doesn't send summaries (a runner: its hub does).";
  form.summary.value = s.summary;
  form.weekday.value = String(s.weekday);
  form.time.value = s.time;
  form.scope.value = s.all_projects ? "all" : "some";
  form.tasks.value = s.tasks === "all" ? "all" : "mine";
  const picked = new Set(s.projects);
  fill($("#notify-projects"), view.projects.length
    ? view.projects.map((p) => h("label", { class: "toggle" }, h("input", { type: "checkbox", name: "project", value: p.id, checked: picked.has(p.id) }), h("span", {}, p.name)))
    : h("p", { class: "hint" }, "No projects yet."));
  // Email: greyed out when this Dash can't send it.
  form.email.checked = s.email && view.email_available;
  form.email.disabled = !view.email_available;
  $("#notify-email").textContent = view.email ? `to ${view.email}` : "";
  $("#notify-email-note").hidden = view.email_available;
  $("#notify-email-note").textContent = view.email_note || "";
  renderDests(new Set(s.webhooks));
  for (const k of INCLUDE) form[k].checked = !!s.include[k];
  form.min_severity.value = s.include.min_severity || "medium";
  const push = new Set(s.push);
  fill($("#notify-push"), [...view.push_choices.map((e) => h("label", { class: "toggle" },
    h("input", { type: "checkbox", name: "push", value: e, checked: push.has(e) }), h("span", {}, PUSH_LABELS[e] || WEBHOOK_EVENTS[e] || e))),
  h("label", { class: "toggle" }, h("input", { type: "checkbox", name: "cards", checked: s.cards !== false }), h("span", {}, CARDS_LABEL))]);
  renderAdmin();
  state.pushEvents = push; // the page's own notifications follow it too (notifications.js)
  state.pushTasks = form.tasks.value;
  syncNotify();
  renderState();
}

// renderAdmin shows a platform admin's admin notifications (view.admin:
// each event, its label and whether it is on); others don't get the group.
function renderAdmin() {
  const admin = view.admin || [];
  $("#notify-admin").hidden = !admin.length;
  fill($("#notify-admin-events"), admin.map((a) => h("label", { class: "toggle" },
    h("input", { type: "checkbox", name: "admin", value: a.event, checked: a.on }), h("span", {}, a.label))));
}

// renderDests lists the personal webhooks the summary can go to, those in dests ticked.
function renderDests(dests) {
  fill($("#notify-dests"), view.webhooks.length
    ? view.webhooks.map((w) => h("label", { class: "toggle notify-dest-hook" },
      h("input", { type: "checkbox", name: "dest", value: w.id, checked: dests.has(w.id) }),
      h("span", {}, hookName(w), h("em", {}, ` · ${WEBHOOK_FORMATS[w.format] || w.format}${w.enabled ? "" : " · paused"}`))))
    : null);
}
$("#notify-dest-add").addEventListener("click", () => $("#me-webhook-add").click());

// syncNotify shows what applies to the choices made so far.
function syncNotify() {
  const on = form.summary.value !== "off";
  $("#notify-on").hidden = !on;
  $("#notify-weekday-row").hidden = form.summary.value !== "weekly";
  $("#notify-projects").hidden = form.scope.value !== "some";
  form.min_severity.disabled = !form.issues.checked;
  $("#notify-test").hidden = !on && !form.email.checked && !form.querySelector('input[name="dest"]:checked');
  const zone = browserZone();
  const saved = view?.settings.time_zone;
  $("#notify-tz").textContent = saved && saved !== zone && view.settings.summary !== "off"
    ? `In your time zone, ${zone}. It was set in ${saved}: saving moves it to ${zone}.`
    : `In your time zone, ${zone} (from this browser).`;
}

function renderState() {
  const { settings: s, state: st } = view;
  const parts = [];
  if (s.summary !== "off" && st.next_at) parts.push(`Next summary: ${dateTimeText(st.next_at)}.`);
  if (st.last_sent) parts.push(`Last sent ${dateTimeText(st.last_sent)}.`);
  $("#notify-state").textContent = parts.join(" ");
  $("#notify-state").hidden = !parts.length;
}

function collect() {
  const picks = (name) => [...form.querySelectorAll(`input[name="${name}"]:checked`)].map((x) => x.value);
  const include = { min_severity: form.min_severity.value };
  for (const k of INCLUDE) include[k] = form[k].checked;
  return {
    summary: form.summary.value,
    time: form.time.value,
    weekday: Number(form.weekday.value),
    time_zone: browserZone(),
    all_projects: form.scope.value === "all",
    projects: picks("project"),
    email: form.email.checked && !form.email.disabled,
    webhooks: picks("dest"),
    include,
    push: picks("push"),
    cards: form.cards ? form.cards.checked : true,
    tasks: form.tasks.value || "mine",
    ...(view?.admin?.length ? { admin: Object.fromEntries([...form.querySelectorAll('input[name="admin"]')].map((x) => [x.value, x.checked])) } : {}),
  };
}

// problems lists what keeps the summary from being saved, each with the
// field it is about.
function problems(body) {
  const fs = (name) => form.querySelector(`[name="${name}"]`).closest("fieldset");
  const out = [
    [form.time, !body.time && "Choose the time the summary goes out."],
    [fs("email"), !body.email && !body.webhooks.length && "Choose where the summary goes: email or one of your webhooks."],
    [fs("scope"), !body.all_projects && !body.projects.length && "Pick the projects the summary covers, or All projects."],
  ];
  return body.summary === "off" ? out.map(([el]) => [el, ""]) : out;
}

// SUMMARY_FIELDS are the controls of when and where the summary goes, and
// of what it covers: the ones that can leave it incomplete.
const SUMMARY_FIELDS = ["summary", "time", "weekday", "time_zone", "all_projects", "projects", "email", "webhooks"];
const SUMMARY_CONTROLS = ["summary", "time", "weekday", "scope", "project", "email", "dest"];

// save saves the form as it is. With the summary incomplete, it says what is
// missing under its field and saves the rest without the summary's when and
// where (nothing, given a change to those; throws, given strict).
async function save({ strict = false, changed = "" } = {}) {
  const body = collect();
  const bad = problems(body);
  for (const [el, msg] of bad) fieldError(el, msg || "");
  const first = bad.find(([, msg]) => msg);
  if (first) {
    if (strict) throw new Error(first[1]);
    if (SUMMARY_CONTROLS.includes(changed)) return false;
    for (const k of SUMMARY_FIELDS) delete body[k]; // the server keeps what it has
  }
  view = await api("PUT", "/api/me/notifications", body);
  // Not redrawn: a box just ticked keeps its focus. Only what follows from it.
  state.pushEvents = new Set(view.settings.push);
  state.pushTasks = view.settings.tasks === "all" ? "all" : "mine";
  syncNotify();
  renderState();
  return true;
}
const queueSave = saveQueue();

form.addEventListener("change", (e) => {
  syncNotify();
  if (!e.target.name || e.target.form !== form) return; // this browser's push switch is a preference (prefs.js)
  queueSave(() => saveField(e.target, async () => {
    if (!(await save({ changed: e.target.name }))) return false;
  }));
});
// Enter in the time field doesn't submit the form: it saves on its own.
form.addEventListener("submit", (e) => e.preventDefault());
$("#notify-test").addEventListener("click", attempt((e) => busy(e.currentTarget, async () => {
  await queueSave(() => save({ strict: true })); // what's on the page is what goes out
  const res = await api("POST", "/api/me/notifications/test-summary");
  view = await api("GET", "/api/me/notifications");
  renderNotify();
  const failed = res.results.filter((r) => !r.ok);
  if (!failed.length) toast(`Summary sent to ${res.results.map((r) => r.name).join(", ")}`, { tone: "ok" });
  else throw new Error(`Not sent to ${failed.map((r) => `${r.name}: ${r.error}`).join("; ")}`);
})));
// The personal webhooks changed (added, renamed, paused, deleted): the
// summary's Send it to follows.
document.addEventListener("dash:mywebhooks", () => {
  if (!view || !$("#account-sheet").open) return;
  attempt(async () => {
    const ticked = new Set([...form.querySelectorAll('input[name="dest"]:checked')].map((x) => x.value));
    view = await api("GET", "/api/me/notifications");
    renderDests(ticked);
    syncNotify();
  })();
});
// Links between the Account sheet's sections: data-account="<section>".
document.addEventListener("click", (e) => {
  const b = e.target.closest?.("[data-account]");
  if (!b) return;
  e.preventDefault();
  attempt(() => openAccount(b.dataset.account))();
});
