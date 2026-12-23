import { buildsTotal, changesText, foldReasons, groupRows, nextLabel, nextTitle, paneStatus, rowStatus, rowStep } from "../releaselogic.js";
import { shortSHA, stepCommit } from "../commitnav.js";
import { $, $$, dateTimeText, debounce, fill, h, ib, ico, webURL } from "./dom.js";
import { api, coalesce } from "./api.js";
import { attempt, busy, fail, toast } from "./dialogs.js";
import { state } from "./state.js";
import { all, projectFilterChip, showEvery } from "./allboard.js";
import { projectIcon } from "./projects.js";
import { detailBackground } from "./detail.js";
import { detailPane } from "./detailpane.js";
import { changed, href } from "./routes.js";
import { go } from "./router.js";
import { showView } from "./nav.js";
import { popMenu } from "./popmenu.js";
import { investigateBuild, retryBuild } from "./actions.js";
import { decide, deployIn, deploysPane, dp, loadDeploys } from "./deploys.js";
import { hidePipeline, onPipelineEvent, pl, releaseEdited, reloadPipelineCI, showPipeline } from "./pipeline.js";
import { shipRelease } from "./releases.js";
import { projectKey } from "./events.js";
import { sentence } from "../textcase.js";
import { everyWhileShown, onReturn } from "./livesocket.js";
import { agoText } from "../time.js";

// ------------------------------------------------------------------ releases
// The Releases page: a row per project with one plain sentence (what needs
// doing, else what is running, else what is live: releaselogic.js's
// rowStatus) and at most one button, for what to do next (GET
// /api/releases: next_action); the rest is in its … menu. Rows that need
// the user come first, then those with something running, then the rest.
//
// /releases is every project's, with the All projects board's Projects
// filter (allboard.js: the same choice); /p/{project}/releases is one
// project's (rl.one: the open project's). A row opens the project in a pane
// beside the list (full screen on a phone, with Back): what is live, the
// changes waiting, the next step, then folded sections (deploys.js,
// pipeline.js); a deploy opens over it. CI, deploy and
// releases.updated events read the list again, wherever the app is: the
// top bar counts the builds that fail or run across projects from it.
//
// Only this Dash's projects are listed, as on Needs you. The state is a
// function's, so that nav.js can show and close the page before this module
// has run.
var relState;
function rl() {
  return relState ??= { list: [], loaded: false, error: "", one: false, open: null, sel: null, stale: false, shipping: new Set() };
}

// projectOf is row r's project, as the project list has it.
const projectOf = (r) => (state.projects || []).find((p) => p.id === r.project_id && !p.prefix) || null;

// relOne says the page shows one project's row: the open project's.
const relOne = () => rl().one && !!state.project && !state.all;

// The route's part (router.js): one project's page, and the open row.
export const releasesRoute = () => ({ relOne: relOne(), relOpen: rl().open, deploy: rl().open && dp.open || null });

// shownRows are the rows the page shows: the open project's, else those the
// Projects filter shows.
function shownRows() {
  if (relOne()) return rl().list.filter((r) => r.project_id === state.project.id);
  return rl().list.filter((r) => !all.hidden.has(r.project_id));
}

// ---- reading the list

// loadReleases reads every project's summary; calls while one is on its
// way share one more read after it.
export const loadReleases = coalesce(async () => {
  try {
    const d = await api("GET", "/api/releases", null, "");
    rl().list = d?.projects || [];
    rl().error = "";
  } catch (e) {
    rl().error = e.message;
  }
  rl().loaded = true;
  rl().stale = false;
  renderReleases();
  renderTopBuilds();
  if (rl().open && !shownRows().some((r) => r.project_id === rl().open)) closeReleaseRow();
  else renderReleasePane();
});

// startReleases reads the list once the app is signed in (projects.js),
// for the top bar's count of builds.
export function startReleases() {
  if (!rl().loaded) loadReleases().catch(() => {});
}

// refreshPipeline reads the list and the open project again: the live
// socket reconnected (projects.js), and the events it missed are gone.
export function refreshPipeline() {
  const p = rl().open && dp.pane ? dp.project : null;
  return Promise.all([
    loadReleases().catch(() => {}),
    p && loadDeploys(p).catch(() => {}),
    p && reloadPipelineCI(),
  ]);
}

// The events after which a row may read differently. The summary is cheap to
// read (the server keeps what it needs), so the whole list is read again,
// once for a burst of them; while the tab is hidden, once it shows. The
// open project takes its own project's CI events as they come (deploys.js
// its deploy events).
const RELOAD_ON = new Set(["ci.updated", "deploy.updated", "releases.updated", "project.updated", "project.deleted"]);
const reloadSoon = debounce(() => {
  if (!document.hidden) loadReleases().catch(() => {});
  else rl().stale = true;
}, 400);
export function onReleasesEvent(ev, m) {
  onPipelineEvent(ev, m);
  if (rl().loaded && RELOAD_ON.has(ev.type)) reloadSoon();
}
onReturn(() => { if (rl().stale) loadReleases().catch(() => {}); });

// ---- the top bar's builds: how many fail or run, across projects

function renderTopBuilds() {
  const b = $("#top-builds");
  const t = buildsTotal(rl().list);
  b.hidden = !t.text;
  if (b.hidden) return;
  b.dataset.tone = t.failing ? "bad" : "running";
  $(".top-builds-text", b).textContent = t.text;
  const what = `Builds on the default branch: ${t.text}. Open Releases`;
  b.title = what;
  b.setAttribute("aria-label", what);
}
$("#top-builds").addEventListener("click", () => showReleases());

// releasesShown draws the page as nav.js shows it, which may be at startup,
// before this module has run: so once every module has.
export function releasesShown() {
  queueMicrotask(() => {
    renderReleases();
    if (!rl().loaded || rl().stale) loadReleases().catch(fail);
  });
}

// setReleasesScope shows one project's row (the open project's), or every
// project's.
export function setReleasesScope(one) {
  if (rl().one === !!one) return;
  rl().one = !!one;
  renderReleases();
  if (rl().open && !shownRows().some((r) => r.project_id === rl().open)) closeReleaseRow();
  changed("replace");
}

// The sidebar's Releases (and gr) open every project's.
export function showReleases() {
  setReleasesScope(false);
  showView("releases");
}
$$('.nav [data-view="releases"]').forEach((b) => b.addEventListener("click", () => setReleasesScope(false)));

// The times in the rows count on while the page shows.
everyWhileShown(30000, () => { if (state.view === "releases") { renderReleases(); renderReleasePane(); } });

// openPipeline opens project p on Releases: on its own Releases page when it
// is the open project, else on every project's. at opens and scrolls to a
// section (openFold: "next", "deploys", "build", "envs", "release"); deploy
// opens one of its deploys. :ci, gd, Run ▾'s Builds…, History's Releases,
// Needs you's deploys.
export async function openPipeline(p, { at = "", deploy = null } = {}) {
  const one = !state.all && projectKey(state.project) === projectKey(p);
  if (state.view === "releases" && rl().open === p.id && relOne() === one && !deploy) {
    openFold(at, { scroll: true });
    return;
  }
  await go(href({ view: "releases", relOne: one, relOpen: p.id, deploy }, p));
  if (at && rl().open === p.id) openFold(at, { scroll: true });
}

// ---- the list

// renderReleases draws the page, when it shows.
export function renderReleases() {
  if (state.view !== "releases" || !$("#releases-list")) return;
  const s = rl(), one = relOne(), rows = shownRows(), now = Date.now();
  fill($("#releases-tools"), one
    ? ib({ type: "button", class: "filter-chip", title: "Show every project's releases", onclick: () => setReleasesScope(false) }, "grid", "All projects")
    : projectFilterChip({ onChange: () => { renderReleases(); if (rl().open && !shownRows().some((r) => r.project_id === rl().open)) closeReleaseRow(); } }));
  $("#releases-title").textContent = one ? `Releases · ${state.project.name}` : "Releases";
  $("#releases-state").textContent = s.loaded ? "" : "Loading…";
  const empty = $("#releases-empty");
  empty.hidden = !s.loaded || rows.length > 0;
  if (!empty.hidden) fill(empty, ...emptyText(one));
  const list = $("#releases-list");
  list.hidden = !rows.length;
  redraw(list, ...groupRows(rows, now).map((g) => h("section", { class: "rel-group", "data-group": g.key, "aria-labelledby": `rel-group-${g.key}` },
    h("h3", { class: "rel-group-head", id: `rel-group-${g.key}` }, g.title),
    h("ul", { class: "rel-rows" }, ...g.rows.map((r) => rowEl(r, now))))));
}

// redraw fills el with kids, and gives back the focus to the control it was
// on (by its data-focus).
function redraw(el, ...kids) {
  const focused = el.contains(document.activeElement) ? document.activeElement.dataset.focus : "";
  fill(el, ...kids);
  if (focused) el.querySelector(`[data-focus="${CSS.escape(focused)}"]`)?.focus({ preventScroll: true });
}

function emptyText(one) {
  const s = rl();
  if (s.error) return [h("p", { class: "empty-title" }, "Couldn't read the releases"), h("p", {}, sentence(s.error))];
  if (one) return [h("p", { class: "empty-title" }, "Nothing to release here yet"), h("p", {}, "A project shows here once it has a GitHub repository whose builds Dash follows, or environments (Project settings → Deploy).")];
  if (s.list.length && !shownRows().length) {
    return [h("p", { class: "empty-title" }, "Every project is hidden"), h("p", {}, "Tick a project under Projects above to show it."),
      h("div", { class: "empty-actions" }, ib({ class: "btn primary", onclick: () => showEvery(renderReleases) }, "eye", "Show every project"))];
  }
  return [h("p", { class: "empty-title" }, "No releases yet"), h("p", {}, "Projects with a GitHub repository or environments (Project settings → Deploy) show here: what is live, what waits and what to do next.")];
}

// rowEl is row r in the list: the project, its sentence and its button.
function rowEl(r, now) {
  const p = projectOf(r), key = r.project_id, name = p?.name || r.name, s = rl();
  const st = rowStatus(r, now);
  return h("li", {
    class: `rel-row${key === (s.open || s.sel) ? " selected" : ""}`, "data-key": key, style: p?.color ? `--project: ${p.color}` : null,
    // The whole row opens the pane; its buttons do their own thing.
    onclick: (e) => { if (!e.target.closest("button, a")) openReleaseRow(key).catch(fail); },
  },
  h("button", {
    type: "button", class: "rel-open", "data-focus": `${key}:open`, "aria-controls": "release-detail",
    "aria-current": s.open === key ? "true" : null, title: `Open ${name}`, onclick: () => openReleaseRow(key).catch(fail),
  }, p ? projectIcon(p, h("span", { class: "side-project-icon rel-icon", "aria-hidden": "true" })) : null, h("span", { class: "rel-name" }, name)),
  h("p", { class: `rel-text${st.tone ? ` t-${st.tone}` : ""}`, title: r.build?.note || null }, h("span", { class: "rel-dot", "aria-hidden": "true" }), h("span", {}, st.text)),
  actionsEl(r, p, "row"));
}

// ---- the actions

const NEXT_ICON = { fix_build: "wand", see_deploy: "eye", approve: "check", deploy: "rocket", promote: "push", ship: "rocket", release: "tag" };

// actionsEl is row r's main button (its next step) and its … menu. where
// names them apart for the focus across redraws (the row's, the pane's).
// Ship in the row only opens the pane, at the button that says what it does.
function actionsEl(r, p, where) {
  if (!p) return null;
  const next = rowStep(r), key = r.project_id;
  const ships = next.kind === "ship" || next.kind === "release", row = where === "row";
  const busyNow = ships && !row && rl().shipping.has(key);
  const label = busyNow ? `${next.kind === "ship" ? "Shipping" : "Tagging"} ${next.version}…` : nextLabel(next, { short: row });
  const main = label ? ib({
    type: "button", class: "btn small primary rel-main", title: nextTitle(next, r.unreleased?.commits), "data-focus": `${key}:${where}:main`,
    disabled: busyNow || ships && !row && next.blocked ? true : null, "aria-describedby": ships && !row ? "rd-next-why" : null,
    onclick: attempt((e) => (ships && row ? openReleaseRow(key, { at: "next" }) : busy(e.currentTarget, () => runNext(r, p, next)))),
  }, NEXT_ICON[next.kind], label) : null;
  const groups = menuGroups(r, p);
  const more = groups.some((g) => g.length) ? h("button", {
    type: "button", class: "icon-btn rel-more", "aria-haspopup": "menu", "aria-expanded": "false", "aria-label": `More for ${p.name}`, title: "More",
    "data-focus": `${key}:${where}:more`, onclick: (e) => popMenu(e.currentTarget, groups, { heading: p.name }),
  }, ico("more")) : null;
  return h("div", { class: "rel-actions" }, main, more);
}

function runNext(r, p, next) {
  switch (next.kind) {
    case "fix_build": return investigateBuild(p);
    case "approve": return approve(p, r.environments.find((e) => e.deploy === next.deploy) || { name: next.environment, deploy: next.deploy, deploy_version: next.version });
    case "see_deploy": return openPipeline(p, { deploy: next.deploy });
    case "deploy": return deployFrom(p, next.environment, next.version);
    case "promote": return deployFrom(p, next.environment, "@promote");
    case "ship": case "release": return ship(p, next);
  }
}

// ship tags what the button says, next's commit and version, and deploys it
// (kind "release": only tags). The server checks that they still hold, and
// makes one release of a double click. Edited notes or another version in
// the form aren't passed by: it opens instead.
async function ship(p, next) {
  if (rl().shipping.has(p.id)) return;
  if (releaseEdited(p)) {
    openFold("release", { scroll: true });
    toast("You changed the version or the notes below. Ship from there.");
    return;
  }
  rl().shipping.add(p.id);
  renderReleasePane();
  try {
    await shipRelease(p, { sha: next.commit, version: next.version, to: next.kind === "ship" ? next.environment : "" });
  } finally {
    // Refused, too: what the button said may no longer hold.
    await loadReleases().catch(() => {});
    rl().shipping.delete(p.id);
    renderReleasePane();
  }
}

// shipNotes go under the pane's Ship: why it can't, who must approve the
// deploy, and the way to the whole form.
function shipNotes(r, p) {
  const next = rowStep(r);
  if (!p || next.kind !== "ship" && next.kind !== "release") return [];
  const why = next.blocked ? sentence(next.blocked) : next.approvers ? `Needs approval from ${next.approvers} before it deploys to ${next.environment}.` : "";
  return [
    h("p", { class: `hint${next.blocked ? " err-text" : ""}`, id: "rd-next-why", hidden: !why }, why),
    h("button", { type: "button", class: "link", "data-focus": `${r.project_id}:pane:edit`, onclick: () => openFold("release", { scroll: true }) }, "Edit version and notes"),
  ];
}

// deployFrom is the row's Deploy to X and Promote to Y: the one place to
// deploy, environment env's Deploy… in the project's pane, opens with want (a
// release tag, or "@promote") chosen.
async function deployFrom(p, env, want) {
  if (!await openReleaseRow(p.id, { at: `env:${env}` })) return;
  await deployIn(p, env, { want });
}

// approve is the environment card's Approve of environment e's deploy awaiting
// approval (it asks first; the server checks the approver again).
function approve(p, e) {
  const d = { id: e.deploy, environment: e.name, tag: e.deploy_version || "", status: "awaiting_approval" };
  return decide(d, true, { prefix: p.prefix || "", onDecided: () => loadReleases().catch(() => {}) });
}

// newRelease is New release in p's pane: the form to ship, or only tag, the
// tip of p's default branch.
const newRelease = (p) => openReleaseRow(p.id, { at: "release" });

// openDeploys is Deploys and rollback in p's pane, where Deploy… is.
const openDeploys = (p) => openReleaseRow(p.id, { at: "deploys" });

// menuGroups are row r's … menu: the build's actions, each environment's
// approval, then a new release and the deploys (where Deploy… is, a
// promotion and Roll back too). The main button's own action isn't repeated.
function menuGroups(r, p) {
  const b = r.build, next = rowStep(r);
  const run = (fn) => attempt(fn);
  const build = [];
  if (b?.state === "failed" && next.kind !== "fix_build") build.push(["wand", "Ask Claude to fix it", run(() => investigateBuild(p))]);
  if (b?.state === "failed" || b?.state === "passed") build.push(["reload", b.state === "failed" ? "Retry failed jobs" : "Re-run build", run(() => retryBuild(p))]);
  if (webURL(b?.url)) build.push(["external", "Open the build on GitHub", () => window.open(b.url, "_blank", "noopener")]);
  const envs = [];
  for (const e of r.environments) {
    if (e.state === "awaiting_approval" && e.can_approve && !(next.kind === "approve" && next.deploy === e.deploy)) {
      envs.push(["check", `Approve ${e.deploy_version || "the deploy"} to ${e.name}`, run(() => approve(p, e))]);
    }
  }
  const more = [];
  if (p.remote_url) more.push(["tag", "New release…", run(() => newRelease(p))]);
  if (r.environments.length) more.push(["rocket", "Deploy…", run(() => openDeploys(p))]);
  return [build, envs, more];
}

// ---- the pane: one project

const relPane = detailPane({
  pane: () => $("#release-detail"),
  background: () => detailBackground(), // read when called: detail.js and this module are in an import cycle
  isOpen: () => !!rl().open,
  rowFor: (key) => $(`#releases-list [data-key="${CSS.escape(key)}"] .rel-open`),
  onHidden: () => $(".app").classList.remove("release-pane"),
  onViewport: () => renderReleasePane(),
});

// openedRow is the open row, as the list has it now.
const openedRow = () => rl().list.find((r) => r.project_id === rl().open) || null;

// releaseOpen is the project whose pane is open, if one is.
export const releaseOpen = () => relState?.open || null;

// openReleaseRow opens project key's pane. moved: j/k moved on to it,
// so focus goes along only if it was in the pane. at opens a
// folded section (openFold). False: the page doesn't show that project.
export async function openReleaseRow(key, { moved = false, at = "" } = {}) {
  if (!rl().loaded) await loadReleases();
  const row = shownRows().find((r) => r.project_id === key);
  const p = row && projectOf(row);
  if (!p) return false;
  const pane = $("#release-detail");
  const inPane = pane.contains(document.activeElement) || document.activeElement === document.body;
  const again = rl().open === key && !pane.hidden;
  rl().open = rl().sel = key;
  relPane.open();
  $(".app").classList.add("release-pane"); // the list narrows (style.css)
  renderReleases();
  if (!again) {
    resetFolds();
    showPipeline(p, row);
    deploysPane(p)?.catch(() => {});
  }
  renderReleasePane();
  if (!again) $("#rd-body").scrollTop = 0;
  $(`#releases-list [data-key="${CSS.escape(key)}"]`)?.scrollIntoView({ block: "nearest" });
  changed("push");
  // Close, not the main button: Enter again mustn't act (queue a fix, approve).
  if ((!moved || inPane) && !again) $("#rd-close").focus({ preventScroll: true });
  if (at) openFold(at, { scroll: true });
  return true;
}

export function closeReleaseRow() {
  const key = relState?.open;
  if (!key) return;
  rl().open = null;
  deploysPane(null);
  hidePipeline();
  changed("close");
  relPane.close(key);
  renderReleases();
}
$("#rd-close").addEventListener("click", closeReleaseRow);

// renderReleasePane draws the open project's pane: what is live, the
// changes waiting, the next step; and tells the sections what changed.
function renderReleasePane() {
  const r = openedRow();
  if (!r || $("#release-detail").hidden) return;
  const p = projectOf(r), now = Date.now();
  $("#rd-title").textContent = p?.name || r.name;
  fill($("#rd-meta"), r.branch ? h("span", {}, "Default branch ", h("code", {}, r.branch)) : null);
  $("#rd-live").hidden = !r.environments.length;
  fill($("#rd-live-list"), ...r.environments.map((e) => h("li", { "data-env": e.name },
    h("span", { class: "rel-live-env" }, e.name),
    e.version ? h("strong", { class: "rel-live-version", title: e.commit ? `Commit ${shortSHA(e.commit)}` : null }, e.version) : h("span", { class: "hint" }, "nothing live yet"),
    e.version && e.live_since ? h("time", { class: "hint", datetime: e.live_since, title: dateTimeText(e.live_since) }, `since ${agoText(e.live_since, now)}`) : null)));
  const st = paneStatus(r, now);
  redraw($("#rd-next-body"),
    h("p", { class: `rel-text${st.tone ? ` t-${st.tone}` : ""}` }, st.tone ? h("span", { class: "rel-dot", "aria-hidden": "true" }) : null, h("span", {}, st.text)),
    actionsEl(r, p, "pane"), ...shipNotes(r, p));
  if (p) showPipeline(p, r);
  renderChanges();
  renderFolds();
}

// renderChanges draws the changes no release has yet: how many, and their
// subjects, the first few until the rest are asked for. The summary counts
// them; the release form's read lists them (pipeline.js: pl.changes), and
// counts them too when it knows a newer release than the summary.
const FIRST_CHANGES = 5;
export function renderChanges() {
  const r = openedRow(), p = r && projectOf(r);
  if (!r || $("#release-detail").hidden) return;
  const c = pl.changes, u = r.unreleased;
  const read = c && !c.error ? c : null;
  const n = u?.commits != null && (!read || read.previous === (u.tag || "")) ? u.commits : read?.since ?? null;
  const none = read ? !read.previous : !!u?.counted && !u.tag;
  $("#rd-changes").hidden = !p?.remote_url && !u || !!c?.error && n == null && !none;
  $("#rd-changes-head").textContent = none ? "No release yet" : n == null ? "Changes" : changesText(r, n) || "No changes waiting";
  const list = n ? read?.list || [] : [];
  const shown = pl.allChanges ? list : list.slice(0, FIRST_CHANGES);
  const more = Math.max(n || 0, list.length) - FIRST_CHANGES;
  const unlisted = pl.allChanges ? n - list.length : 0;
  redraw($("#rd-changes-body"),
    none ? h("p", { class: "hint" }, `The first release has everything on ${r.branch || "the default branch"}.`)
      : n == null || n && !c ? h("p", { class: "hint" }, "Reading the changes…") : null,
    shown.length ? h("ul", { class: "rel-changes" }, ...shown.map((x) => h("li", {}, h("span", {}, x.subject), " ", h("code", { class: "hint" }, shortSHA(x.sha))))) : null,
    unlisted > 0 && shown.length ? h("p", { class: "hint" }, `and ${unlisted} older`) : null,
    list.length > FIRST_CHANGES ? h("button", { type: "button", class: "link", "data-focus": "changes:more", "aria-expanded": String(!!pl.allChanges),
      onclick: () => { pl.allChanges = !pl.allChanges; renderChanges(); } }, pl.allChanges ? "Show fewer" : `${more} more`) : null);
}

// ---- the folded sections

// FOLDS are the pane's folded sections, by the name links use (openFold).
const FOLDS = { deploys: "#rd-deploys", build: "#rd-build", envs: "#rd-envs", release: "#rd-release" };
const foldEl = (name) => $(FOLDS[name]);
// The sections the user has opened or closed: renderFolds leaves them be.
const toggled = new Set();
for (const name of Object.keys(FOLDS)) $("summary", foldEl(name)).addEventListener("click", () => toggled.add(name));

// resetFolds closes them all: the pane opens on another project.
function resetFolds() {
  toggled.clear();
  for (const name of Object.keys(FOLDS)) foldEl(name).open = false;
}

// renderFolds opens the sections in which something failed or needs the
// user. It never closes one, nor touches one the user has toggled.
export function renderFolds() {
  const r = openedRow();
  if (!r) return;
  const why = { ...foldReasons(r), envs: dp.project?.id === r.project_id && dp.envs.some((e) => e.warning) };
  for (const [name, reason] of Object.entries(why)) if (reason && !toggled.has(name)) foldEl(name).open = true;
}

// openFold opens a section because a link or a button leads to it: a name of
// FOLDS, or "env:<name>", that environment's card under Deploys and
// rollback; or "next", the next step, which takes the focus (not its button:
// a second Enter mustn't ship). A project without deploys or environments has Environment
// details say so instead. scroll goes to it, and lights it up a moment.
export function openFold(at, { scroll = false } = {}) {
  if (!at || !releaseOpen()) return;
  const env = at.startsWith("env:") ? at.slice(4) : "";
  let el = at === "next" ? $("#rd-next") : foldEl(env ? "deploys" : at);
  if (!el || el.hidden) el = foldEl("envs");
  if (at === "next") el.focus({ preventScroll: true });
  else el.open = true;
  if (!scroll) return;
  const target = env && $(`#env-cards [data-env="${CSS.escape(env)}"]`) || el;
  target.scrollIntoView({ block: "start", behavior: matchMedia("(prefers-reduced-motion: reduce)").matches ? "auto" : "smooth" });
  target.classList.remove("rel-flash");
  void target.offsetWidth; // restart its highlight
  target.classList.add("rel-flash");
}

// ---- keys (palette.js)

// stepRelease moves the selection n rows on (back, if negative; Infinity is
// the last): the pane follows while it is open.
export function stepRelease(n) {
  const keys = listedKeys();
  const cur = rl().open || rl().sel;
  const next = n === -Infinity ? keys[0] : stepCommit(keys, cur, n);
  if (!next) return;
  if (rl().open) { openReleaseRow(next, { moved: true }).catch(fail); return; }
  rl().sel = next;
  renderReleases();
  const btn = $(`#releases-list [data-key="${CSS.escape(next)}"] .rel-open`);
  btn?.focus({ preventScroll: true });
  btn?.closest("li").scrollIntoView({ block: "nearest" });
}

// listedKeys are the rows' projects, in the order the page lists them.
const listedKeys = () => groupRows(shownRows()).flatMap((g) => g.rows.map((r) => r.project_id));

// openSelectedRelease opens the row the selection is on (Enter).
export function openSelectedRelease() {
  const key = rl().sel || listedKeys()[0];
  if (key) openReleaseRow(key).catch(fail);
}

// releasesScroller is what Ctrl-d/u scroll on the page: the open deploy,
// else the open project.
export const releasesScroller = () => (dp.open ? $("#dd-body") : relState?.open ? $("#rd-body") : null);
