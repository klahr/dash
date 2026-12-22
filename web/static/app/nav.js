import { $, $$ } from "./dom.js";
import * as store from "./store.js";
import { chatBeside, desktop } from "./viewport.js";
import { fail, reduceMotion } from "./dialogs.js";
import { state } from "./state.js";
import { applyBrand, leaveAll } from "./projects.js";
import { setMenu } from "./menudrawer.js";
import { pane, renderTryBack, toggleChatPane } from "./chatpane.js";
import { ensureShell, fitTerm, shellEnded } from "./terminal.js";
import { enterTry, leaveTry } from "./try.js";
import { closeCommit, loadGraph } from "./history.js";
import { loadFiles } from "./files.js";
import { openScans } from "./scans.js";
import { closeGoal, loadGoals } from "./goals.js";
import { closeCard, planningShown } from "./planning.js";
import { closeNeed, needsShown } from "./needs.js";
import { closeReleaseRow, releasesShown } from "./releasesview.js";
import { changed, initial } from "./routes.js";
import { boardSeen } from "./branches.js";
import { closeDetail, syncDetailMode } from "./detail.js";
import { closeCommitPreview, enterPreview, renderPreviewNav } from "./commitpreview.js";
import { projectKey } from "./events.js";

// ------------------------------------------------------------------ navigation
// The nav's pages: Board, Goals, History, Code, Preview (only while a web
// project's preview runs: commitpreview.js) and Needs you, Releases and
// Planning, across projects (Releases also of one project: releasesview.js).
// Some have tabs, each a view of its own (state.view, its URL in routes.js):
//   Code     Files ("files") and Shell; the Shell tab has two places, main
//            ("run") and a commit ("try", Try's old name and link), both
//            #view-run
// Scans, once a page, are the Scans sheet (scans.js), each run's drafts
// grouped under a parent task on the Board; "scans" still opens there, for old links and keys.
// History's Deploys tab ("deploys") is the projects' pipelines on Releases now.
// (Function declarations: modules in an import cycle call into nav.js before it runs.)
export function navView(name) {
  if (name === "files" || name === "run" || name === "try") return "code";
  return name;
}
// tabOf is the page tab view name shows under (the Shell tab for both its places).
export function tabOf(name) { return name === "try" ? "run" : name; }
// sectionOf is the view's <section> (#view-…).
function sectionOf(name) { return name === "try" ? "run" : name; }

// Code opens on the tab it showed last (Files at first).
const CODE_TAB = "dash.codeTab";
function codeTab() { return store.get(CODE_TAB) === "run" ? "run" : "files"; }

// resolve is the view a name opens: a page (code) opens its tab, an old
// page (scans) the place it moved to.
function resolve(name) {
  if (name === "code") return codeTab();
  if (name === "scans") return "board";
  if (name === "deploys") return "releases";
  return name;
}

// now: at once, without the transition (Back and Forward: router.js).
// replace: the address bar's entry becomes the view, rather than a new one
// (Preview's fallback when nothing runs, so Back doesn't land on it again).
export function showView(name, { now = false, replace = false } = {}) {
  if (name === "scans") { showView("board", { now }); openScans().catch(fail); return; }
  name = resolve(name);
  const apply = () => applyView(name, replace ? "replace" : "push");
  if (!now && name !== state.view && document.startViewTransition && !reduceMotion.matches) {
    document.startViewTransition(apply);
    return;
  }
  apply();
}

// The views a project can open in (projectView), and the pages the nav has.
const PROJECT_VIEWS_OK = ["board", "goals", "history", "files", "run"];

// Each project remembers the view it was last shown in (localStorage), so
// switching projects returns to it (projects.js: selectProject). Planning is
// the organization's, across projects, so it isn't one of them; nor is
// Preview, which only shows while a preview runs (the view under it is kept); a commit in
// Shell (try) is that project's, so it is kept as Shell. A view Dash no
// longer has (scans) opens where it moved to.
const PROJECT_VIEWS = "dash.projectViews";
export function projectView(p) {
  const v = p && store.getJSON(PROJECT_VIEWS, {})[projectKey(p)];
  const r = v && resolve(v);
  return r && PROJECT_VIEWS_OK.includes(r) ? r : null;
}
function rememberView(name) {
  if (!state.project || across(name) || name === "preview") return;
  const views = store.getJSON(PROJECT_VIEWS, {});
  views[projectKey(state.project)] = tabOf(name);
  store.setJSON(PROJECT_VIEWS, views);
}

// across says whether view name is of no one project: Planning (the org's),
// Needs you and Releases (every project's; Releases may show one).
function across(name) { return name === "planning" || name === "needs" || name === "releases"; }

function applyView(name, mode = "push") {
  // A view of one project (History, Code, Goals…) from the all-projects board
  // opens a project first: the open task's, else the last one (leaveAll sets
  // it before its first await, so the view below loads its data for it).
  if (state.all && name !== "board" && !across(name)) leaveAll().catch(fail);
  const prev = state.view;
  state.view = name;
  if (name !== "preview") store.set("dash.view", name);
  rememberView(name);
  if (across(prev) !== across(name)) applyBrand(); // across projects: the default brand
  if (navView(name) === "code") store.set(CODE_TAB, tabOf(name));
  renderNavActive();
  $$(".view").forEach((v) => v.classList.toggle("active", v.id === `view-${sectionOf(name)}`));
  $(".app").classList.toggle("on-goals", name === "goals"); // the chat lies beside the page there (style.css)
  $("#view-run").classList.toggle("at-commit", name === "try");
  $("#shell-at-main").setAttribute("aria-pressed", String(name === "run"));
  $("#shell-at-commit").setAttribute("aria-pressed", String(name === "try"));
  if (name === "run") {
    // Coming back to a shell that has ended opens another. (No processes yet: the page is still loading, terminal.js maybe too.)
    const replace = prev !== "run" && state.procs.length > 0 && shellEnded();
    requestAnimationFrame(() => { fitTerm(); ensureShell({ replace }); });
  }
  if (name === "history") loadGraph().catch(fail);
  else closeCommit();
  if (name === "goals") loadGoals().catch(fail);
  else closeGoal();
  if (name === "planning") planningShown();
  else closeCard();
  if (name === "needs") needsShown();
  else closeNeed();
  if (name === "releases") releasesShown();
  else closeReleaseRow();
  if (name === "files" && state.project) loadFiles().catch(fail); // at startup the project (and the files code below) isn't ready yet
  if (name === "try") requestAnimationFrame(() => enterTry().catch(fail));
  else leaveTry();
  // A task's pane goes with the page it was opened on; on the Board it lies beside the board.
  if (state.detail && prev !== name && name !== "board") closeDetail();
  else if (state.detail) syncDetailMode();
  // The Run's preview window shows on Preview only: another page hides it (the
  // server keeps running; Preview brings it back as it was). Read from the
  // page, not commitpreview.js's state: this runs as the modules load.
  if (name === "preview") enterPreview(prev);
  else if (!$("#run-preview").hidden) closeCommitPreview();
  if (prev === "preview" && name !== "preview") renderPreviewNav();
  renderTryBack();
  changed(mode);
}
// On a phone the chat is a page of its own (the nav's Chat tab): while it is
// open, Chat is the active section rather than the view under it. On a
// tablet it sits beside the view: both are lit.
// (.chat-open, not pane: applyView runs at startup before pane exists.)
export function chatPage() { return !chatBeside.matches && $(".app").classList.contains("chat-open"); }
export function renderNavActive() {
  const chatOn = chatPage();
  const mark = (b, on) => {
    b.classList.toggle("active", on);
    b.toggleAttribute("aria-current", on);
    if (on) b.setAttribute("aria-current", "page");
  };
  $$(".nav [data-view]").forEach((b) => mark(b, !chatOn && b.dataset.view === navView(state.view)));
  mark($("#nav-chat"), chatOn);
  const beside = !desktop.matches && chatBeside.matches && $(".app").classList.contains("chat-open");
  if (!chatOn) $("#nav-chat").classList.toggle("active", beside);
  $("#nav-chat").setAttribute("aria-expanded", String(chatOn || beside));
  // The page tabs (History's, Code's): the one shown.
  $$(".page-tabs [data-tab]").forEach((b) => {
    const on = b.dataset.tab === tabOf(state.view);
    b.classList.toggle("active", on);
    if (on) b.setAttribute("aria-current", "page"); else b.removeAttribute("aria-current");
  });
  boardSeen();
}
desktop.addEventListener("change", () => renderNavActive());
chatBeside.addEventListener("change", () => renderNavActive());
// The nav's pages: the bottom nav's, and on mobile the menu drawer's (those that
// don't fit the bottom nav: History, Code), which are in the side rail on desktop.
// Picking one leaves the phone's chat page (a chat beside the view stays).
$$(".nav [data-view]").forEach((b) => b.addEventListener("click", () => {
  if (!chatBeside.matches && pane.open) toggleChatPane(false);
  if (b.closest(".menu")) setMenu(false);
  showView(b.dataset.view);
}));
// A page's tabs: each opens its view (the Shell tab, from Files: main).
$$(".page-tabs [data-tab]").forEach((b) => b.addEventListener("click", () => {
  if (b.dataset.tab !== tabOf(state.view)) showView(b.dataset.tab);
}));
// The view a link names (routes.js), else the one shown last (a view Dash
// no longer has opens where it moved to).
{
  const linked = initial.named && initial.view;
  const saved = linked || store.get("dash.view");
  const v = saved && resolve(saved);
  // Preview waits for its project (router.js opens it once that is in).
  if (v && v !== "preview" && (linked ? $(`#view-${sectionOf(v)}`) : across(v) || PROJECT_VIEWS_OK.includes(v))) applyView(v);
}
