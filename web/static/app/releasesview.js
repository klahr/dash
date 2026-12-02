import { BUILD_LABEL, ENV_TONE, buildText, envColumns, envStateText, envSummary, nextLabel, nextTitle, unreleasedText } from "../releaselogic.js";
import { stepCommit } from "../commitnav.js";
import { $, $$, dateTimeText, debounce, factRow, fill, h, ib, ico, webURL } from "./dom.js";
import { api, coalesce } from "./api.js";
import { attempt, busy, fail } from "./dialogs.js";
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
import { decide, promoteIn } from "./deploys.js";
import { openRelease } from "./releases.js";

// ------------------------------------------------------------------ releases
// The Releases page: a row per project with its default branch's build, the
// commits not released yet, and what is live on each environment (a column
// each, in promote-chain order, of every environment the rows have), and one
// button for what to do next (GET /api/releases: next_action), the rest in
// its … menu. Those reuse the Builds sheet's (actions.js), History →
// Deploys' (deploys.js) and Tag release's (releases.js) own.
//
// /releases is every project's, with the All projects board's Projects
// filter (allboard.js: the same choice); /p/{project}/releases is one
// project's (rl.one: the open project's). A row opens a pane beside the list
// (full screen on a phone, with Back): the project's pipeline, a summary for
// now. CI, deploy and releases.updated events read the list again.
//
// Only this Dash's projects are listed, as on Needs you. The state is a
// function's, so that nav.js can show and close the page before this module
// has run.
var relState;
function rl() {
  return relState ??= { list: [], loaded: false, error: "", one: false, open: null, sel: null, stale: false };
}

// projectOf is row r's project, as the project list has it.
const projectOf = (r) => (state.projects || []).find((p) => p.id === r.project_id && !p.prefix) || null;

// relOne says the page shows one project's row: the open project's.
const relOne = () => rl().one && !!state.project && !state.all;

// The route's part (router.js): one project's page, and the open row.
export const releasesRoute = () => ({ relOne: relOne(), relOpen: rl().open });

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
  if (rl().open && !shownRows().some((r) => r.project_id === rl().open)) closeReleaseRow();
  else renderReleasePane();
});

// The events after which a row may read differently. The summary is cheap to
// read (the server keeps what it needs), so the whole list is read again,
// once for a burst of them; while the page is hidden, once it shows.
const RELOAD_ON = new Set(["ci.updated", "deploy.updated", "releases.updated", "project.updated", "project.deleted"]);
const reloadSoon = debounce(() => {
  if (state.view === "releases" && !document.hidden) loadReleases().catch(() => {});
  else rl().stale = true;
}, 400);
export function onReleasesEvent(ev) {
  if (rl().loaded && RELOAD_ON.has(ev.type)) reloadSoon();
}
document.addEventListener("visibilitychange", () => {
  if (!document.hidden && state.view === "releases" && rl().stale) loadReleases().catch(() => {});
});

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
setInterval(() => { if (state.view === "releases" && !document.hidden) { renderReleases(); renderReleasePane(); } }, 30000);

// ---- the list

// renderReleases draws the page, when it shows.
export function renderReleases() {
  if (state.view !== "releases" || !$("#releases-table")) return;
  const s = rl(), one = relOne(), rows = shownRows(), now = Date.now();
  fill($("#releases-tools"), one
    ? ib({ type: "button", class: "filter-chip", title: "Show every project's releases", onclick: () => setReleasesScope(false) }, "grid", "All projects")
    : projectFilterChip({ onChange: () => { renderReleases(); if (rl().open && !shownRows().some((r) => r.project_id === rl().open)) closeReleaseRow(); } }));
  $("#releases-title").textContent = one ? `Releases · ${state.project.name}` : "Releases";
  $("#releases-state").textContent = s.loaded ? "" : "Loading…";
  const empty = $("#releases-empty");
  empty.hidden = !s.loaded || rows.length > 0;
  if (!empty.hidden) fill(empty, ...emptyText(one));
  const table = $("#releases-table");
  table.hidden = !rows.length;
  if (!rows.length) { table.replaceChildren(); return; }
  // A redraw keeps the focus on the same button.
  const focused = table.contains(document.activeElement) ? document.activeElement.dataset.focus : "";
  const envs = envColumns(rows);
  const branches = new Set(rows.filter((r) => r.build).map((r) => r.branch).filter(Boolean));
  table.replaceChildren(
    h("thead", {}, h("tr", {},
      h("th", { scope: "col", class: "rel-project" }, "Project"),
      h("th", { scope: "col", class: "rel-build" }, branches.size === 1 ? `Build (${[...branches][0]})` : "Build"),
      h("th", { scope: "col", class: "rel-unreleased" }, "Unreleased"),
      ...envs.map((n) => h("th", { scope: "col", class: "rel-env" }, n)),
      h("th", { scope: "col", class: "rel-envs-short" }, "Environments"),
      h("th", { scope: "col", class: "rel-action" }, h("span", { class: "sr-only" }, "Next step")))),
    h("tbody", {}, ...rows.map((r) => rowEl(r, envs, now))));
  if (focused) table.querySelector(`[data-focus="${CSS.escape(focused)}"]`)?.focus({ preventScroll: true });
}

function emptyText(one) {
  const s = rl();
  if (s.error) return [h("p", { class: "empty-title" }, "Couldn't read the releases"), h("p", {}, s.error)];
  if (one) return [h("p", { class: "empty-title" }, "Nothing to release here yet"), h("p", {}, "A project shows here once it has a GitHub repository whose builds Dash follows, or environments (Project settings → Deploy).")];
  if (s.list.length && !shownRows().length) {
    return [h("p", { class: "empty-title" }, "Every project is hidden"), h("p", {}, "Tick a project under Projects above to show it."),
      h("div", { class: "empty-actions" }, ib({ class: "btn primary", onclick: () => showEvery(renderReleases) }, "eye", "Show every project"))];
  }
  return [h("p", { class: "empty-title" }, "No releases yet"), h("p", {}, "Projects with a GitHub repository or environments (Project settings → Deploy) show here: their build, what isn't released yet and what is live where.")];
}

// rowEl is row r's table row: envs are the page's environment columns. A
// phone shows the project, the build, the environments in one line and
// the button (style.css).
function rowEl(r, envs, now) {
  const p = projectOf(r), key = r.project_id, name = p?.name || r.name, s = rl();
  const sel = key === (s.open || s.sel);
  const byName = new Map(r.environments.map((e) => [e.name, e]));
  return h("tr", {
    class: `rel-row${sel ? " selected" : ""}`, "data-key": key, style: p?.color ? `--project: ${p.color}` : null,
    // The whole row opens the pane; its buttons and links do their own thing.
    onclick: (e) => { if (!e.target.closest("button, a")) openReleaseRow(key).catch(fail); },
  },
  h("th", { scope: "row", class: "rel-project" },
    h("button", {
      type: "button", class: "rel-open", "data-focus": `${key}:open`, "aria-controls": "release-detail",
      "aria-current": s.open === key ? "true" : null, title: `Open ${name}'s pipeline`, onclick: () => openReleaseRow(key).catch(fail),
    }, p ? projectIcon(p, h("span", { class: "side-project-icon rel-icon", "aria-hidden": "true" })) : null, h("span", { class: "rel-name" }, name))),
  h("td", { class: "rel-build" }, buildCell(r, now)),
  h("td", { class: "rel-unreleased" }, unreleasedCell(r)),
  ...envs.map((n) => h("td", { class: "rel-env" }, envCell(byName.get(n), now))),
  // A phone's line of every environment, in place of the columns (and the
  // list's beside an open pane).
  h("td", { class: "rel-envs-short" }, r.environments.length ? envSummary(r, now) : null),
  h("td", { class: "rel-action" }, actionsEl(r, p, "row")));
}

// buildCell is the build's dot and words, a link to the run on GitHub.
function buildCell(r, now) {
  const b = r.build;
  if (!b) return h("span", { class: "rel-none", title: "Dash doesn't follow this project's builds: it has no GitHub repository" }, "—");
  const kids = [h("span", { class: `rel-dot b-${b.state}`, "aria-hidden": "true" }), h("span", {}, buildText(b, now))];
  const title = `${BUILD_LABEL[b.state] || b.state} on ${r.branch || "the default branch"}${b.sha ? ` at ${b.sha.slice(0, 7)}` : ""}${b.at ? `, ${dateTimeText(b.at)}` : ""}`;
  return webURL(b.url)
    ? h("a", { class: "rel-build-state", href: b.url, target: "_blank", rel: "noopener", title, "data-focus": `${r.project_id}:build` }, ...kids)
    : h("span", { class: "rel-build-state", title }, ...kids);
}

function unreleasedCell(r) {
  const text = unreleasedText(r.unreleased);
  if (!text) return h("span", { class: "rel-none" }, "—");
  const tag = r.unreleased.tag;
  return h("span", { class: "rel-unreleased-n", title: tag ? `Since ${tag}` : "No release tag yet" }, text);
}

// envCell is what is live on environment e (bold) and, under it, its state.
function envCell(e, now) {
  if (!e) return null;
  return [
    h("strong", { class: "rel-version", title: e.commit ? `Commit ${e.commit.slice(0, 7)}` : null }, e.version || "—"),
    h("span", { class: `rel-state t-${ENV_TONE[e.state] || "none"}`, title: e.live_since ? `Live since ${dateTimeText(e.live_since)}` : null }, envStateText(e, now)),
  ];
}

// ---- the actions

const NEXT_ICON = { fix_build: "wand", approve: "check", promote: "push", release: "tag" };

// actionsEl is row r's main button (its next_action) and its … menu. where
// names them apart for the focus across redraws (the row's, the pane's).
function actionsEl(r, p, where) {
  if (!p) return null;
  const next = r.next_action || { kind: "none" }, key = r.project_id;
  const label = nextLabel(next);
  const main = label ? ib({
    type: "button", class: `btn small${next.kind === "fix_build" ? " danger" : " primary"} rel-main`, title: nextTitle(next), "data-focus": `${key}:${where}:main`,
    onclick: attempt((e) => busy(e.currentTarget, () => runNext(r, p, next))),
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
    case "promote": return promoteIn(p, next.from, next.environment);
    case "release": return newRelease(p);
  }
}

// approve is History → Deploys' Approve of environment e's deploy awaiting
// approval (it asks first; the server checks the approver again).
function approve(p, e) {
  const d = { id: e.deploy, environment: e.name, tag: e.deploy_version || "", status: "awaiting_approval" };
  return decide(d, true, { prefix: p.prefix || "", onDecided: () => loadReleases().catch(() => {}) });
}

// newRelease is Tag release… on the tip of p's default branch.
const newRelease = (p) => openRelease({ sha: "", short: "", subject: "" }, { project: p });

// openDeploys opens p's History → Deploys, where Deploy… and Roll back are.
const openDeploys = (p) => go(href({ view: "deploys" }, p));

// menuGroups are row r's … menu: the build's actions, each environment's
// approval and promotion, then a new release and History → Deploys. The
// main button's own action isn't repeated.
function menuGroups(r, p) {
  const b = r.build, next = r.next_action || { kind: "none" };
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
    if (e.state === "behind" && e.from && !(next.kind === "promote" && next.environment === e.name)) {
      const v = r.environments.find((x) => x.name === e.from)?.version;
      envs.push(["push", `Promote ${v || `${e.from}'s version`} to ${e.name}`, run(() => promoteIn(p, e.from, e.name))]);
    }
  }
  const more = [];
  if (p.remote_url && next.kind !== "release") more.push(["tag", "New release…", run(() => newRelease(p))]);
  if (r.environments.length) more.push(["rocket", "Deploy…", run(() => openDeploys(p)), { note: "History → Deploys" }]);
  return [build, envs, more];
}

// ---- the pane: the project's pipeline (a summary of its row, for now)

const relPane = detailPane({
  pane: () => $("#release-detail"),
  background: () => detailBackground(), // read when called: detail.js and this module are in an import cycle
  isOpen: () => !!rl().open,
  rowFor: (key) => $(`#releases-table tr[data-key="${CSS.escape(key)}"] .rel-open`),
  onHidden: () => $(".app").classList.remove("release-pane"),
  onViewport: () => renderReleasePane(),
});

// openedRow is the open row, as the list has it now.
const openedRow = () => rl().list.find((r) => r.project_id === rl().open) || null;

// releaseOpen is the project whose pane is open, if one is.
export const releaseOpen = () => relState?.open || null;

// openReleaseRow opens project key's pane. moved: j/k moved on to it, so
// focus goes along only if it was in the pane. False: the page doesn't
// show that project.
export async function openReleaseRow(key, { moved = false } = {}) {
  if (!rl().loaded) await loadReleases();
  if (!shownRows().some((r) => r.project_id === key)) return false;
  const pane = $("#release-detail");
  const inPane = pane.contains(document.activeElement) || document.activeElement === document.body;
  rl().open = rl().sel = key;
  relPane.open();
  $(".app").classList.add("release-pane"); // the list narrows (style.css)
  renderReleases();
  renderReleasePane();
  $("#rd-body").scrollTop = 0;
  $(`#releases-table tr[data-key="${CSS.escape(key)}"]`)?.scrollIntoView({ block: "nearest" });
  changed("push");
  // Close, not the main button: Enter again mustn't act (queue a fix, approve).
  if (!moved || inPane) $("#rd-close").focus({ preventScroll: true });
  return true;
}

export function closeReleaseRow() {
  const key = relState?.open;
  if (!key) return;
  rl().open = null;
  changed("close");
  relPane.close(key);
  renderReleases();
}
$("#rd-close").addEventListener("click", closeReleaseRow);
$("#rd-deploys").addEventListener("click", () => { const p = openedRow() && projectOf(openedRow()); if (p) openDeploys(p).catch(fail); });

// renderReleasePane draws the open row: its build, what isn't released, and
// each environment, with the row's buttons.
function renderReleasePane() {
  const r = openedRow();
  if (!r || $("#release-detail").hidden) return;
  const p = projectOf(r), now = Date.now();
  $("#rd-title").textContent = p?.name || r.name;
  fill($("#rd-meta"), r.branch ? h("span", {}, "Default branch ", h("code", {}, r.branch)) : null);
  const actions = $("#rd-actions");
  const focused = actions.contains(document.activeElement) ? document.activeElement.dataset.focus : "";
  fill(actions, actionsEl(r, p, "pane"));
  actions.hidden = !actions.querySelector("button");
  if (focused) actions.querySelector(`[data-focus="${CSS.escape(focused)}"]`)?.focus({ preventScroll: true });
  const tag = r.unreleased?.tag;
  fill($("#rd-facts"),
    factRow("Build", r.build ? buildCell(r, now) : "Not followed: the project has no GitHub repository"),
    r.unreleased ? factRow("Unreleased", unreleasedText(r.unreleased), tag ? ` since ${tag}` : " (no release tag yet)") : null,
    ...r.environments.map((e) => factRow(e.name, h("span", { class: "rd-env" }, envCell(e, now)))));
  $("#rd-deploys").hidden = !r.environments.length || !p;
}

// ---- keys (palette.js)

// stepRelease moves the selection n rows on (back, if negative; Infinity is
// the last): the pane follows while it is open.
export function stepRelease(n) {
  const keys = shownRows().map((r) => r.project_id);
  const cur = rl().open || rl().sel;
  const next = n === -Infinity ? keys[0] : stepCommit(keys, cur, n);
  if (!next) return;
  if (rl().open) { openReleaseRow(next, { moved: true }).catch(fail); return; }
  rl().sel = next;
  renderReleases();
  const btn = $(`#releases-table tr[data-key="${CSS.escape(next)}"] .rel-open`);
  btn?.focus({ preventScroll: true });
  btn?.closest("tr").scrollIntoView({ block: "nearest" });
}

// openSelectedRelease opens the row the selection is on (Enter).
export function openSelectedRelease() {
  const key = rl().sel || shownRows()[0]?.project_id;
  if (key) openReleaseRow(key).catch(fail);
}

// releasesScroller is what Ctrl-d/u scroll on the page: the open pane.
export const releasesScroller = () => (relState?.open ? $("#rd-body") : null);
