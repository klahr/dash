import { renderMarkdown } from "../editor.js";
import { shortSHA, stepCommit } from "../commitnav.js";
import { KIND_LABEL, applyEvent, deployToCheck, needKey, nextKey, sortNeeds, waitedText } from "../needslogic.js";
import { $, dateTimeText, factRow, fill, h, webURL } from "./dom.js";
import { api } from "./api.js";
import { fail } from "./dialogs.js";
import { statusLabel, state } from "./state.js";
import { latest, projectName } from "./events.js";
import { projectDot } from "./projects.js";
import { title } from "./branches.js";
import { describePerm, isQuestion } from "./chatparts.js";
import { detailBackground, fillActions } from "./detail.js";
import { forgetQuestionCards, permCard } from "./review.js";
import { cappedLines, diffImages, isDiffImage, lazyFile, parseDiff } from "./drawmode.js";
import { detailPane } from "./detailpane.js";
import { changed, href } from "./routes.js";
import { go } from "./router.js";
import { showView } from "./nav.js";
import { approveButtons, commitLabel, startedBy } from "./deploys.js";
import { openPipeline } from "./releasesview.js";
import { ROLE_WORD } from "../deploypick.js";
import { agoText } from "../time.js";

// ------------------------------------------------------------------ needs you
// One list of what waits on the user across every project: tasks in Review,
// Claude's questions and permission requests, failed tasks, and deploys
// awaiting the user's approval, oldest first (GET /api/needs, kept current
// by the event stream: onNeedsEvent).
// Its nav entry counts them. j/k move between the rows and Enter opens one
// in a pane beside the list (full screen on a phone, with Back), where the
// task pane's own buttons act on it (detail.js fillActions) and the board's
// cards answer a request (review.js permCard), and a deploy has History →
// Deploys' Approve and Reject (deploys.js approveButtons). Once the open item is dealt
// with, here or anywhere, the pane moves on to the next row.
//
// Only this Dash's projects are listed: on a hub that is every project its
// people see (a project on another computer of the hub, which only platform
// admins see, is not). Its state is state.needs, and nd a function
// declaration, so that nav.js can show and close the view before this
// module has run.
function nd() { return state.needs; }

// project is need n's project, as the project list has it.
const projectOf = (n) => (state.projects || []).find((p) => p.id === n.project_id && !p.prefix) || null;

// deployTitle is what a deploy need is called: "Deploy v1.4.0 (a1b2c3d) to
// production".
const deployTitle = (d) => `${d.rollback ? "Roll back" : "Deploy"} ${commitLabel(d) || "the tip"} to ${d.environment}`;

// needTitle is what a row and the pane call need n: its deploy, else its
// task's title, else what the request asks.
function needTitle(n) {
  if (n.deploy) return deployTitle(n.deploy);
  if (n.todo) return title(n.todo);
  if (isQuestion(n.perm)) return describePerm(n.perm).detail.split("\n")[0] || "Claude has a question";
  return `Claude wants to ${describePerm(n.perm).title}`;
}

// What a request asks, under its task's title.
const askLine = (n) => (n.perm ? (isQuestion(n.perm) ? "Claude has a question" : `Claude wants to ${describePerm(n.perm).title}`) : "");

// loadNeeds reads the list; events seen while it was on its way are replayed
// over it (events.js latest).
export async function loadNeeds() {
  const { data, seen } = await latest(() => api("GET", "/api/needs", null, ""));
  let list = sortNeeds(data || []);
  const check = [];
  for (const { ev, m } of seen) {
    if (!m.local) continue;
    list = applyEvent(list, ev, { approvable });
    track(ev);
    if (deployToCheck(list, ev)) check.push(ev.data.id);
  }
  setNeeds(list);
  nd().loaded = true;
  renderNeeds();
  for (const id of check) checkDeploy(id);
}

// onNeedsEvent keeps the list current from this Dash's events.
export function onNeedsEvent(ev) {
  if (!nd().loaded) return;
  track(ev);
  const check = deployToCheck(nd().list, ev);
  if (check) checkDeploy(check);
  let list = applyEvent(nd().list, ev, { approvable });
  if (list === nd().list) return;
  if (ev.type === "permission.updated" && !ev.data.decision && ev.data.todo_id) list = withTask(list, ev.data);
  setNeeds(list);
}

// A deploy that starts waiting for an approval is listed once the server
// says the user may give it (GET /api/needs?deploy=id: the event doesn't say
// who may). waiting is the latest of each deploy the events said awaits an
// approval, so an answer that comes after it was decided adds nothing;
// approved, the server's needs of the deploys checked.
const waiting = new Map(), approved = new Map(), checking = new Set();
const approvable = (d) => approved.get(d.id) || null;
function track(ev) {
  const d = ev.type === "deploy.updated" ? ev.data : null;
  if (!d?.id) return;
  if (d.status === "awaiting_approval") waiting.set(d.id, d);
  else { waiting.delete(d.id); approved.delete(d.id); }
}
function checkDeploy(id) {
  if (checking.has(id)) return;
  checking.add(id);
  api("GET", `/api/needs?deploy=${encodeURIComponent(id)}`, null, "").then((got) => {
    const n = (got || []).find((x) => x.deploy?.id === id);
    if (!n || !waiting.has(id)) return;
    approved.set(id, n);
    const list = applyEvent(nd().list, { type: "deploy.updated", data: waiting.get(id) }, { approvable });
    if (list !== nd().list) setNeeds(list);
  }).catch(() => {}).finally(() => checking.delete(id));
}

// withTask gives request p's need its task, which a live request doesn't
// carry, when the list doesn't know it: the board's copy, else read.
function withTask(list, p) {
  const n = list.find((x) => x.perm?.id === p.id);
  if (!n || n.todo) return list;
  const t = state.todos.get(p.todo_id);
  if (t) return list.map((x) => (x === n ? { ...x, todo: t } : x));
  api("GET", `/api/todos/${encodeURIComponent(p.todo_id)}`, null, "").then((got) => {
    if (got?.id) setNeeds(nd().list.map((x) => (x.perm?.id === p.id && !x.todo ? { ...x, todo: got } : x)));
  }).catch(() => {});
  return list;
}

// setNeeds takes list as the new list: the open item, dealt with, gives way
// to the next row; it and the list are drawn again.
function setNeeds(list) {
  const before = nd().list, open = nd().open;
  nd().list = list;
  forgetQuestionCards("needs", list.filter((n) => n.perm).map((n) => n.perm.id));
  if (nd().sel && !list.some((n) => needKey(n) === nd().sel)) nd().sel = nextKey(before, list, nd().sel);
  renderNeeds();
  if (!open) return;
  const next = nextKey(before, list, open);
  if (next === open) renderNeed();
  else if (next && state.view === "needs") openNeed(next, { moved: true });
  else closeNeed();
}

// ---- the list

// renderNeeds draws the list (when its page shows) and the nav's count.
export function renderNeeds() {
  const list = nd().list;
  const badge = $("#needs-badge");
  if (badge) {
    badge.hidden = !list.length;
    badge.textContent = list.length > 99 ? "99+" : String(list.length);
  }
  const nav = $('.nav [data-view="needs"]');
  nav?.setAttribute("aria-label", list.length ? `Needs you: ${list.length} waiting` : "Needs you");
  const ul = $("#needs-list");
  if (!ul || state.view !== "needs") return;
  $("#needs-empty").hidden = !nd().loaded || list.length > 0;
  $("#needs-state").textContent = !nd().loaded ? "Loading…" : list.length ? `${list.length} waiting` : "";
  const focused = document.activeElement?.closest?.("#needs-list li")?.dataset.key;
  const now = Date.now();
  ul.replaceChildren(...list.map((n) => {
    const key = needKey(n), p = projectOf(n), on = key === nd().open, sel = key === (nd().open || nd().sel);
    return h("li", { class: `need k-${n.kind}${sel ? " selected" : ""}`, "data-key": key },
      h("button", { type: "button", class: "need-open", "aria-controls": "need-detail", "aria-current": on ? "true" : null, onclick: () => openNeed(key).catch(fail) },
        h("span", { class: "need-kind" }, KIND_LABEL[n.kind]),
        h("span", { class: "need-main" },
          h("span", { class: "need-title" }, needTitle(n)),
          h("span", { class: "need-sub" },
            p ? h("span", { class: "need-project" }, projectDot(p), projectName(p)) : null,
            n.todo && n.perm ? h("span", { class: "need-ask" }, askLine(n)) : null,
            n.deploy && startedBy(n.deploy) ? h("span", { class: "need-ask" }, `Asked ${startedBy(n.deploy)}`) : null)),
        h("span", { class: "need-age", title: `Waiting since ${dateTimeText(n.since)}` }, waitedText(n.since, now))));
  }));
  if (focused) $(`#needs-list li[data-key="${CSS.escape(focused)}"] .need-open`)?.focus({ preventScroll: true });
}

// The ages count up while the page shows.
setInterval(() => { if (state.view === "needs" && !document.hidden) renderNeeds(); }, 30000);

// needsShown draws the page as nav.js shows it, which may be at startup,
// before this module has run: so once every module has.
export function needsShown() {
  queueMicrotask(() => {
    renderNeeds();
    if (!nd().loaded) loadNeeds().catch(fail);
  });
}

// stepNeed moves the selection n rows on (back, if negative; Infinity is
// the last): the pane follows while it is open, as History's does.
export function stepNeed(n) {
  const keys = nd().list.map(needKey);
  const cur = nd().open || nd().sel;
  const next = n === -Infinity ? keys[0] : stepCommit(keys, cur, n);
  if (!next) return;
  if (nd().open) { openNeed(next, { moved: true }).catch(fail); return; }
  nd().sel = next;
  renderNeeds();
  const btn = $(`#needs-list li[data-key="${CSS.escape(next)}"] .need-open`);
  btn?.focus({ preventScroll: true });
  btn?.closest("li").scrollIntoView({ block: "nearest" });
}

// openSelected opens the row the selection is on (Enter).
export function openSelected() {
  const key = nd().sel || needKey(nd().list[0] || {});
  if (key) openNeed(key).catch(fail);
}

// ---- the pane

const needPane = detailPane({
  pane: () => $("#need-detail"),
  background: () => detailBackground(), // detail.js imports this module: read it when called
  isOpen: () => !!nd().open,
  rowFor: (key) => $(`#needs-list li[data-key="${CSS.escape(key)}"] .need-open`),
  onHidden: () => $(".app").classList.remove("need-pane"),
  onViewport: () => renderNeed(),
});

// openedNeed is the open item, as the list has it now.
export const openedNeed = () => nd().list.find((n) => needKey(n) === nd().open) || null;

// openNeed opens item key in the pane. moved: the list moved on to it (j/k,
// or the open one was dealt with), so focus goes along if it was in the pane.
export async function openNeed(key, { moved = false } = {}) {
  const pane = $("#need-detail");
  if (!nd().list.some((n) => needKey(n) === key)) return false;
  const inPane = pane.contains(document.activeElement) || document.activeElement === document.body;
  nd().open = nd().sel = key;
  needPane.open();
  $(".app").classList.add("need-pane"); // the list narrows (style.css)
  renderNeeds();
  renderNeed();
  $("#nd-body").scrollTop = 0;
  $(`#needs-list li[data-key="${CSS.escape(key)}"]`)?.scrollIntoView({ block: "nearest" });
  changed("push");
  if (!moved || inPane) focusPane();
  return true;
}

// focusPane puts focus where the open item is acted on: its question's first
// answer, else its main button, else Close (Back).
function focusPane() {
  const el = $("#nd-body .perm :is(input, textarea)") || $("#nd-body .perm .btn") || $("#nd-actions .btn.grow:not([disabled])")
    || $('#nd-actions [data-act="approve"]:not([disabled])') || $("#nd-close");
  el?.focus({ preventScroll: true });
}

export function closeNeed() {
  const key = nd().open;
  if (!key) return;
  nd().open = null;
  changed("close");
  needPane.close(key);
  renderNeeds();
}
$("#nd-close").addEventListener("click", closeNeed);
$("#nd-open").addEventListener("click", () => {
  const n = openedNeed(), p = n && projectOf(n);
  // A deploy: over its project's pipeline on Releases.
  if (n?.deploy && p) { openPipeline(p, { deploy: n.deploy.id }).catch(fail); return; }
  if (!n?.todo || !p) return;
  // On the Board: a task opened from here would open over this page.
  showView("board", { now: true });
  go(href({ view: "board", task: n.todo.id }, p)).catch(fail);
});

// A task's buttons are busy while it is approved or closed (branches.js whileBusy).
document.addEventListener("dash:busy", (e) => { if (openedNeed()?.todo?.id === e.detail) renderNeed(); });

// The changes of the task open, as of its last update: { id, at, text }
// (text null while they load).
let diff = null;
// The changes #nd-diff shows: { id, text } (text null while they load).
let drawnDiff = null;

// diffOf is task t's changes, read again once t was updated since. A failed
// read is shown once and not kept: the next render reads them again (the
// error stays drawn while that read is under way).
function diffOf(t) {
  if (diff?.id === t.id && diff.at === t.updated_at) return diff.text;
  const mine = diff = { id: t.id, at: t.updated_at, text: null };
  let failed = false;
  api("GET", `/api/todos/${t.id}/diff`, null, "").catch((e) => {
    failed = true;
    return `Error: ${e.message}`;
  }).then((text) => {
    if (diff !== mine) return;
    mine.text = text;
    renderNeed();
    if (failed && diff === mine) diff = null;
  });
  return null;
}

// renderNeed draws the open item: what it is and where, what to do about it
// (the task pane's buttons, or the request's card), then what the task was
// asked, why it failed, its tests and its changes.
export function renderNeed() {
  const n = openedNeed();
  if (!n || $("#need-detail").hidden) return;
  if (n.deploy) return renderDeployNeed(n);
  $("#nd-deploy").hidden = true;
  $("#nd-open").setAttribute("aria-label", "Open task");
  $("#nd-open").title = "Open the task in its project";
  const t = n.todo, p = projectOf(n);
  $("#nd-title").textContent = needTitle(n);
  fill($("#nd-meta"),
    h("span", { class: `need-kind k-${n.kind}` }, KIND_LABEL[n.kind]),
    p ? h("span", { class: "need-project" }, projectDot(p), projectName(p)) : null,
    h("span", { title: dateTimeText(n.since) }, `waiting ${waitedText(n.since)}`),
    t && n.perm ? h("span", { class: `status s-${t.status}` }, statusLabel(t)) : null,
    t?.pr ? h("a", { class: "pr-link", href: webURL(t.pr.url) || null, target: "_blank", rel: "noopener" }, `Pull request #${t.pr.number}`) : null);
  $("#nd-open").hidden = !t || !p;
  const actions = $("#nd-actions");
  delete actions.dataset.deploy; // renderDeployNeed's
  if (t && !n.perm) fillActions(actions, t, { project: p, taskPane: false });
  else actions.replaceChildren();
  actions.hidden = !actions.children.length;

  // A request's card is kept across renders (a choice made in it stays), and
  // left in place while it is the same one, so focus in it stays too.
  const card = n.perm ? permCard(n.perm, "needs", "") : null;
  if ($("#nd-perm").firstChild !== card) fill($("#nd-perm"), card);
  $("#nd-perm").hidden = !card;
  const why = n.kind === "failed" ? t.error || "" : "";
  $("#nd-error").hidden = !why;
  $("#nd-error").textContent = why;
  fill($("#nd-checks"), t?.checks ? h("p", { class: `checks-state ${t.checks.passed ? "pass" : "fail"}` },
    t.checks.passed ? "Tests pass" : `Tests fail (exit ${t.checks.exit_code})`) : null);
  $("#nd-prompt-wrap").hidden = !t;
  if (t) $("#nd-prompt").innerHTML = renderMarkdown(t.prompt || "");
  // The changes of a task to review or retry (a running one's say little
  // yet), drawn again only when they change: files opened stay open. While
  // an update's changes load, the ones before stay.
  const changes = t?.worktree && !n.perm;
  $("#nd-diff-wrap").hidden = !changes;
  if (!changes) return;
  const text = diffOf(t);
  if (drawnDiff?.id === t.id && (text == null || text === drawnDiff.text)) return;
  drawnDiff = { id: t.id, text };
  $("#nd-diffstat").replaceChildren();
  fill($("#nd-diff"), diffView(t, text));
}

// renderDeployNeed draws a deploy awaiting approval: where it goes, what it
// deploys, who asked, and Approve and Reject (the pipeline's own: the
// server listed it only for one who may approve it; it checks again). Why
// Approve is refused now (a freeze) shows above.
function renderDeployNeed(n) {
  const d = n.deploy, p = projectOf(n);
  $("#nd-title").textContent = needTitle(n);
  fill($("#nd-meta"),
    h("span", { class: "need-kind k-deploy" }, KIND_LABEL.deploy),
    p ? h("span", { class: "need-project" }, projectDot(p), projectName(p)) : null,
    h("span", { title: dateTimeText(n.since) }, `waiting ${waitedText(n.since)}`));
  $("#nd-open").hidden = !p;
  $("#nd-open").setAttribute("aria-label", "Open on Releases");
  $("#nd-open").title = "Open the deploy on its project's pipeline, on Releases";
  const actions = $("#nd-actions");
  // Rebuilt only when the deploy changes: a button busy() disabled stays so.
  const key = JSON.stringify([d.id, d.status, d.commit, d.tag]);
  if (actions.dataset.deploy !== key) {
    actions.dataset.deploy = key;
    fill(actions, ...approveButtons(d, { can_approve: true }, { prefix: p?.prefix || "", onDecided: (x) => setNeeds(applyEvent(nd().list, { type: "deploy.updated", data: x })) }));
  }
  actions.hidden = !actions.children.length;
  fill($("#nd-perm"));
  $("#nd-perm").hidden = true;
  const why = n.blocked?.length ? `Approve is refused for now: ${n.blocked.join("; ")}` : "";
  $("#nd-error").hidden = !why;
  $("#nd-error").textContent = why;
  fill($("#nd-checks"));
  $("#nd-prompt-wrap").hidden = $("#nd-diff-wrap").hidden = true;
  const role = ROLE_WORD[d.needs_approval];
  fill($("#nd-deploy"), ...[
    p ? factRow("Project", projectName(p)) : null,
    factRow("Environment", d.environment),
    p ? factRow("Pipeline", h("button", { type: "button", class: "link", onclick: () => openPipeline(p, { deploy: d.id }).catch(fail) }, "Open on Releases")) : null,
    factRow(d.tag ? "Release" : "Commit", h("code", { title: d.commit || d.ref || "" }, commitLabel(d) || "the tip of the branch"), d.subject ? ` ${d.subject}` : ""),
    d.promote ? factRow("Promoted from", d.promoted_env || "another environment") : null,
    d.prev_commit ? factRow("Replaces", h("code", {}, shortSHA(d.prev_commit))) : null,
    factRow("Requested", startedBy(d) || "by Dash", " ", h("span", { class: "hint", title: dateTimeText(d.created_at) }, agoText(d.created_at))),
    role ? factRow("Needs approval", `from one of the ${role}`) : null,
  ].filter(Boolean).flat());
  $("#nd-deploy").hidden = false;
}

// diffView is task t's changes: a fold per file, as in the task pane, each
// file's rows built when it is first opened.
function diffView(t, text) {
  if (text == null) return h("p", { class: "pane-empty" }, "Loading…");
  const files = parseDiff(text);
  if (!files.length) return h("p", { class: "pane-empty" }, text.startsWith("Error:") ? text : "No changes compared to the default branch.");
  const add = files.reduce((s, f) => s + f.add, 0), del = files.reduce((s, f) => s + f.del, 0);
  $("#nd-diffstat").replaceChildren(h("span", { class: "plus" }, `+${add}`), " ", h("span", { class: "minus" }, `−${del}`));
  return files.map((f) => {
    const images = f.binary && (isDiffImage(f.path) || isDiffImage(f.to));
    const body = images
      ? diffImages(f.added ? null : f.path, f.deleted ? null : f.to,
        (side, path) => `/api/todos/${t.id}/image?side=${side}&path=${encodeURIComponent(path)}&v=${f.blobs?.[side === "old" ? 0 : 1] || ""}`)
      : h("div", { class: "diff-lines" });
    const d = h("details", { class: "diff-file" },
      h("summary", {}, h("span", { class: "path" }, f.path),
        h("span", { class: "counts" }, f.binary ? "binary" : [h("span", { class: "plus" }, `+${f.add}`), " ", h("span", { class: "minus" }, `−${f.del}`)])),
      body);
    return images ? d : lazyFile(d, () => body.replaceChildren(...cappedLines(f)));
  });
}

// needsScroller is what Ctrl-d/u scroll on the page: the open item's pane.
export const needsScroller = () => (nd().open ? $("#nd-body") : null);

// For the keys: the open item's request, which y, A and X answer.
export const openedPerm = () => openedNeed()?.perm || null;
