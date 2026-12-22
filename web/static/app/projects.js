import { BG, DEFAULT as DEFAULT_BRAND, RAISED, SURFACE, brandColors, luminance } from "../brandcolor.js";
import { projectGroups as groupProjects, isShared, LABEL_ANY, parseLabels, projectRunnerNames, projectSubtitle, runnerBadge as badgeFor, servesProject, starKey, starSections, uniqueProjects } from "../groups.js";
import { $, $$, fillProjectIcon, h, ib, ico, plural, projectIconEl, resizeHandle, setLabel, sizeText } from "./dom.js";
import * as store from "./store.js";
import { desktop } from "./viewport.js";
import { setStatus } from "./status.js";
import { api, coalesce, on } from "./api.js";
import { changed, findProject, initial } from "./routes.js";
import { start as startRouter } from "./router.js";
import { attempt, busy, fail, railOf, reduceMotion, toast } from "./dialogs.js";
import { projectFirst, state, TodoMap } from "./state.js";
import { projectView, showView } from "./nav.js";
import { baseBranch, eventFor, latest, multi, projectKey, projectStatus, refreshLive } from "./events.js";
import { loadTodos } from "./board.js";
import { renderBoard } from "./branches.js";
import { ghMark, ghRepoHints, ghRepoLabel, ghRepoRows } from "./github.js";
import { closeDetail } from "./detail.js";
import { syncPrefs } from "./prefs.js";
import { loadRunners, openRunners, renderRunnersStatus, startRunner } from "./runners.js";
import { loadMe, renameOrg, sendInvite, setOrgName, setRequire2FA } from "./account.js";
import { askToPay, loadBilling, newOrg, openOrgFromMenu } from "./billing.js";
import { createToken } from "./tokens.js";
import { openAccount } from "./accountsheet.js";
import { notifyOn, renderTitle } from "./notifications.js";
import { renderPerms } from "./review.js";
import { loadUsage } from "./usage.js";
import { ciBuilding, loadCI, renderCI } from "./actions.js";
import { loadCheckouts, loadRemote, renderCheckouts, renderRemote } from "./origin.js";
import { deployRunners, openSettings } from "./settings.js";
import { renderSpendBanner } from "./spending.js";
import { labelPicker, matchList, setLabels } from "./labelpicker.js";
import { dropdownList } from "./popmenu.js";
import { renderChatPane } from "./chatpane.js";
import { enterTry, loadProcs, loadTry, renderProcs, renderTryButton } from "./try.js";
import { closeCommit, loadGraph, renderGraph } from "./history.js";
import { closeCommitPreview } from "./commitpreview.js";
import { loadFiles, renderFile, renderFileTree } from "./files.js";
import { loadScans, resetScans } from "./scans.js";
import { resetDeploys } from "./deploys.js";
import { gp, loadGoals, resetGoals, showGoal } from "./goals.js";
import { planner } from "./planner.js";
import { resetCursor } from "./vim.js";
import { agentReadyOn, agentSetup, agentTitle, loadAgents, signInState, suggestAgent, withCode } from "./agents.js";
import { followProject } from "./planning.js";
import { initMenuDrawer, setMenu, setSideCollapsed, sideCollapsed, wireFootMenu } from "./menudrawer.js";
import { ALL_KEY, allProject, loadAllTodos } from "./allboard.js";
import { loadPeople } from "./people.js";
import { isStarred, loadStars, othersOpen, setOthersOpen, setStar, starsOn } from "./stars.js";
import { refreshPipeline, renderReleases, startReleases } from "./releasesview.js";

// ------------------------------------------------------------------ projects
let allKeys = ""; // the projects the all-projects board was read for (loadProjects)
let starsLoading = null; // the first loadStars, shared by the page's first loads
// loadProjects reads every computer's projects. Calls while it runs share
// one more read after it (all sockets reopen together when Dash restarts).
let loadOnce = null;
export function loadProjects() { return (loadOnce ||= coalesce(readProjects))(); }
async function readProjects() {
  if (!state.machines) state.machines = await api("GET", "/api/machines");
  // The stars come with the first list, so it doesn't jump once drawn
  // (fetched once: the page's first loads overlap).
  if (!state.projectsLoaded) starsLoading ||= loadStars();
  const [lists] = await Promise.all([Promise.all(state.machines.map(async (m) => {
    if (!m.ok) return [];
    try {
      return (await api("GET", "/api/projects", null, m.prefix)).map((p) => ({ ...p, machine: m.name, prefix: m.prefix }));
    } catch (e) {
      m.ok = false;
      m.error = e.message;
      return [];
    }
  })), starsLoading]);
  state.projects = lists.flat();
  // Decided after the wait: on page load connectAll and the live socket's
  // open both load the projects, and only the one done first is the first
  // (it starts the router; a second start would close the linked task).
  const first = !state.projectsLoaded;
  state.projectsLoaded = true;
  const saved = store.get("dash.project");
  // The all-projects board stays on through a new project list (its open
  // task's project is the new copy); the first time, it opens for its link
  // (/all), or for a plain / when it was shown last.
  if (first ? initial.all || (!initial.named && saved === ALL_KEY) : state.all) {
    if (first) await selectAll({ show: false });
    else {
      if (state.project) state.project = allProject(state.project.id);
      // A computer came online, or a project came or went: read the board again.
      const keys = state.projects.map(projectKey).sort().join();
      if (keys !== allKeys) loadAllTodos().catch(fail);
    }
    allKeys = state.projects.map(projectKey).sort().join();
    renderProjectHeader();
    renderProjectList();
    if (first) { startRouter({ moved: !state.all }).catch(fail); startReleases(); }
    return;
  }
  // The first time, the project the page's URL names wins (routes.js); the
  // router opens the rest of what it names once the project is in.
  const linked = first ? findProject(state.projects, initial.project) : null;
  const want = projectKey(linked) || projectKey(state.project) || (saved === ALL_KEY ? store.get("dash.lastProject") : saved);
  const next = state.projects.find((p) => projectKey(p) === want || p.id === want) || state.projects[0] || null;
  // The first pick is the page loading, not a switch: Planning keeps its own
  // filter (the one saved, or All projects).
  if (projectKey(next) !== projectKey(state.project)) await selectProject(next, { follow: !first });
  else {
    state.project = next;
    renderProjectHeader();
    // No project from the start: selectProject didn't run, so the project
    // views draw their "No project" states here.
    if (first && !next) { renderBoard(); resetGoals(); renderProcs(); renderFileTree(); renderFile(); loadTry().catch(() => {}); }
  }
  renderProjectList();
  // Another project picked while selectProject loaded next: the router
  // mustn't switch back to the one the URL names.
  if (first) { startRouter({ moved: projectKey(state.project) !== projectKey(next) }).catch(fail); startReleases(); }
}


// selectProject shows project p. Planning follows the switch to a hub
// project unless follow is false (the first pick as the page loads).
// A switch shows the view p was last shown in (nav.js: projectView), unless
// restore is false (the first pick: the page's link or saved view stays) or
// Planning, which is across projects, is shown.
export async function selectProject(p, { follow = true, restore = follow } = {}) {
  // Sheets opened for the last project (Back/Forward can switch while one is
  // open) close, so they can't act on this one.
  if (projectKey(p) !== projectKey(state.project) || state.all) {
    closeProjectSheets();
  }
  const fromAll = state.all;
  state.all = false; // before closeDetail, which would let go of the open task's project
  state.project = p;
  state.todos = new TodoMap();
  state.lastLine.clear(); // the last project's tasks' live lines
  state.todosOf = null;
  state.goals = new Map();
  state.goalFilter = null;
  state.unpushed = 0;
  state.unpushedTodos = null;
  state.procs = []; // the last project's: its server running isn't this one's (Run would say Stop)
  state.lane = null;
  state.follow = null;
  resetCursor(); // the last board's position
  closeDetail();
  closeCommit();
  closeCommitPreview(); // the Run's window, which History leaves open
  changed("push");
  if (p) { store.set("dash.project", projectKey(p)); store.set("dash.lastProject", projectKey(p)); }
  renderProjectHeader();
  refreshLive();
  loadUsage().catch(() => {});
  renderProjectList();
  state.ci = null;
  renderCI();
  state.remote = null;
  renderRemote();
  loadRemote(true).catch(() => {});
  state.checkouts = [];
  renderCheckouts();
  loadCheckouts().catch(() => {});
  renderChatPane();
  resetScans();
  resetGoals();
  resetDeploys(); // the old project's deploys go, unless Releases shows their pipeline
  // A page opened at Try's link entered it before the project was in: enter it
  // again, so it starts or attaches. A later switch only looks, starting nothing.
  if (p && !follow && state.view === "try") enterTry().catch(fail);
  else loadTry().catch(() => {});
  // After the resets: a view shown here loads its own data for p (nav.js),
  // so History and Files aren't loaded twice below. (Goals are: a caller
  // may open a goal once this returns. Scans are, for what
  // the Board's scan drafts came from.)
  // Planning, Needs you and Releases are across projects: they stay (a task
  // opened from Needs you opens over it; Releases of one project shows p's).
  let view = restore && !fromAll && !["planning", "needs", "releases"].includes(state.view) ? projectView(p) : null;
  if (view === state.view) view = null;
  if (view) showView(view, { now: true });
  const shows = (v) => !view && state.view === v;
  // Planning is the hub's: it follows a hub project, not a runner's.
  if (follow && p && !p.prefix) followProject(p.id);
  if (!p) { state.perms = []; renderBoard(); renderProcs(); renderPerms(); renderGraph(null); renderFileTree(); renderFile(); return; }
  await Promise.all([loadTodos(), loadGoals(), loadProcs(), loadPerms(), loadCI(), shows("history") && loadGraph(), shows("files") && loadFiles(), loadScans().catch(() => {})]);
}

// The sheets of one project, which close when another (or All projects) opens.
// The forms among them (a task's, quick add's, a split's, a goal's) read the
// project as they save: left open, "New task in A" would save into B. The
// split sheet is over the task form, so it closes first.
const PROJECT_FORMS = ["#split-sheet", "#todo-sheet", "#quick-sheet", "#goal-sheet"];
const PROJECT_SHEETS = ["#delete-project-sheet", "#scan-sheet", "#settings-sheet", "#webhook-sheet", ...PROJECT_FORMS];
// closeProjectSheets closes them without saving. What was typed in a form
// stays as its draft in the project it was opened in (the close event comes
// later, but a draft keeps the key it was opened with).
function closeProjectSheets() {
  let form = false;
  for (const id of PROJECT_SHEETS) {
    const sheet = $(id);
    if (!sheet?.open) continue;
    const isForm = PROJECT_FORMS.includes(id);
    if (isForm) sheet.close(""); // never the value of an earlier save
    else sheet.close();
    form ||= isForm;
  }
  if (form) toast("The project changed, so the open form closed. Nothing was saved; what you typed is kept as a draft in the project it was for.", { ms: 9000 });
}

// selectAll opens the all-projects board (allboard.js): every project's
// tasks on the Board. show: switch to the Board (not as the page loads,
// whose link names the view).
export async function selectAll({ show = true } = {}) {
  closeProjectSheets();
  if (state.project && !state.all) store.set("dash.lastProject", projectKey(state.project));
  state.all = true;
  state.project = null;
  state.todos = new TodoMap();
  state.lastLine.clear();
  state.todosOf = null;
  state.goals = new Map();
  state.goalFilter = null;
  state.unpushed = 0;
  state.unpushedTodos = null;
  state.procs = [];
  state.lane = null;
  state.follow = null;
  state.perms = [];
  resetCursor();
  closeDetail();
  closeCommit();
  closeCommitPreview(); // the Run's window, which History leaves open
  changed("push");
  store.set("dash.project", ALL_KEY);
  renderProjectHeader();
  refreshLive();
  renderProjectList();
  state.ci = null;
  renderCI();
  state.remote = null;
  renderRemote();
  state.checkouts = [];
  renderCheckouts();
  renderChatPane();
  resetScans();
  resetGoals();
  resetDeploys();
  renderProcs();
  if (show && state.view !== "board") showView("board", { now: true });
  renderBoard();
  await loadAllTodos();
}

// leaveAll opens a project from the all-projects board, for a view of one
// project (History, Code, Goals…): the open task's, else the one shown
// before All projects, else the first. The view stays the one asked for.
export async function leaveAll() {
  if (!state.all) return;
  const last = store.get("dash.lastProject");
  const p = state.project || state.projects.find((x) => projectKey(x) === last) || state.projects[0] || null;
  await selectProject(p, { restore: false });
}

// refreshProject reads the open project's tasks, goals, permission requests and
// CI again, and the shown view's data: the server doesn't replay events, so a
// live socket that reconnects calls it for what it missed while it was down.
// Each load replays the events that arrive while it's on its way (latest).
export function refreshProject() {
  if (state.all) return loadAllTodos();
  if (!state.project) return Promise.resolve();
  const shows = (v) => state.view === v;
  return Promise.all([loadTodos(), loadGoals(), loadPerms(), loadCI(), loadScans().catch(() => {}),
    shows("history") && loadGraph(), refreshPipeline()]);
}

async function loadPerms() {
  const p = state.project;
  if (!p) return;
  const { data, seen } = await latest(() => api("GET", `/api/permissions?project=${p.id}`));
  if (projectKey(state.project) !== projectKey(p)) return; // another project's by now
  let perms = data;
  for (const { ev, m } of seen) {
    if (ev.type !== "permission.updated" || !eventFor(p, ev, m)) continue;
    perms = perms.filter((x) => x.id !== ev.data.id);
    if (!ev.data.decision) perms.push(ev.data);
  }
  state.perms = perms;
  renderPerms();
}

// With several computers, the project's computer only fits the header on wide screens; on
// phones it would crowd the project name, and the menu lists it anyway.
function renderProjectBranch() {
  const p = state.all ? null : state.project, el = $("#project-branch");
  el.textContent = p && desktop.matches && grouped() ? projectWhere(p) : "";
  el.hidden = !el.textContent;
}

export function renderProjectHeader() {
  // On the all-projects board the header names it, not the open task's project.
  const p = brandedProject();
  $("#project-name").replaceChildren(...(state.all ? [ico("grid"), "All projects"] : p ? [p.name] : ["No project"]));
  renderBrand();
  renderTitle();
  // The project's own color marks the top bar (and the phone's browser chrome).
  const app = $(".app");
  if (p?.color) app.style.setProperty("--project", p.color);
  else app.style.removeProperty("--project");
  app.classList.toggle("has-project-color", !!p?.color);
  $('meta[name="theme-color"]').content = p?.color || "#101722";
  applyBrand();
  renderProjectBranch();
  $("#pm-project").hidden = !p; // the ⋮ menu's project items; Chat and Voice stay
  $("#pm-all").hidden = !state.all || !state.projects?.length; // All projects: Project settings… picks one
  renderTryButton(); // Run, and its ▾ menu's Run tests, Push and Builds…
  renderPaused(p);
  renderSpendBanner(p);
  // Syncing the base branch with GitHub failed: a row in the status popover,
  // with the Shell (which runs in the project's checkout) to fix it in.
  setStatus("sync", p?.sync_error ? {
    tone: "warn", label: "GitHub sync", text: `Can't sync ${baseBranch(p)}`,
    detail: h("div", {}, h("p", { class: "status-err" }, p.sync_error),
      h("p", { class: "hint" }, `Fix it in ${p.path}; Dash retries on the next merge.`)),
    action: { label: "Shell", run: () => showView("run") },
  } : null);
}

// applyBrand gives buttons, links, focus rings and the selected item
// (style.css: --brand, --brand-hover, --on-brand) the open project's color,
// made readable on the page (brandcolor.js), unless its settings turn that
// off (color_buttons). No project, a project without a color, and Planning,
// which is across projects, keep the stylesheet's. Set on <html>, so sheets
// and menus outside .app take them too. Status colours never change.
// (A function declaration with nothing at the top level: nav.js calls it
// while the modules' import cycle still loads.)
export function applyBrand() {
  const p = ["planning", "needs"].includes(state.view) ? null : brandedProject();
  setBrandVars(document.documentElement, projectBrand(p));
  document.dispatchEvent(new Event("dash:brand"));
}

// brandedProject is the project whose color the page wears (applyBrand and
// the top bar's --project): none on the all-projects board.
export function brandedProject() {
  return state.all ? null : state.project;
}

// projectBrand is p's brand colours (brandColors), made readable on the page's
// background, or null when it keeps the stylesheet's: no project, no color,
// buttons not colored (color_buttons), or Blue, which is the stylesheet's.
export function projectBrand(p) {
  if (!p?.color || p.color_buttons === false) return null;
  const css = getComputedStyle(document.documentElement);
  const v = (name, def) => css.getPropertyValue(name).trim() || def;
  const bg = v("--bg", BG), surface = v("--surface", SURFACE), raised = v("--raised", RAISED);
  const c = brandColors(p.color, { bg, surface, raised, dark: luminance(bg) < 0.5 });
  return c?.brand === DEFAULT_BRAND ? null : c;
}

// setBrandVars sets --brand, --brand-hover and --on-brand on el from c
// (projectBrand), or clears them for null so el inherits them. "base" sets
// the stylesheet's own (style.css: --brand-base), whatever el would inherit.
export function setBrandVars(el, c) {
  const vars = { brand: "--brand", hover: "--brand-hover", on: "--on-brand" };
  for (const [k, name] of Object.entries(vars)) {
    if (c === "base") el.style.setProperty(name, `var(${name}-base)`);
    else if (c) el.style.setProperty(name, c[k]);
    else el.style.removeProperty(name);
  }
}

// A paused project says so above the board, and its menu offers Resume.
function renderPaused(p) {
  const pm = $("#pm-pause");
  setLabel(pm, p?.paused ? "play" : "pause", p?.paused ? "Resume this project" : "Pause this project");
  pm.title = p?.paused ? "Let this project's tasks run again" : "Pause this project's running tasks, keeping their work; none of its tasks starts until you resume it";
  const el = $("#paused-banner");
  el.hidden = !p?.paused;
  if (p?.paused) {
    el.replaceChildren(h("strong", {}, "Project paused"),
      h("span", {}, "Its running tasks are paused, keeping their work, and no task starts. "),
      h("button", { type: "button", class: "btn small", onclick: attempt(toggleProjectPause) }, "Resume project"));
  }
}

// toggleProjectPause pauses the open project (every queued and running task
// waits, keeping its worktree and Claude session) or resumes it.
export async function toggleProjectPause() {
  const p = state.project;
  if (!p) throw new Error(projectFirst(" (p)"));
  if (p.paused) {
    await api("POST", `/api/projects/${p.id}/resume`);
    toast("Project resumed");
    return;
  }
  const res = await api("POST", `/api/projects/${p.id}/pause`);
  if (res.missed) toast(`Project paused, but ${plural(res.missed, "task")} on a runner out of reach ${res.missed === 1 ? "keeps" : "keep"} running`, { tone: "paused", ms: 9000 });
  else toast("Project paused");
}

export function renderProjectList() {
  renderSideProjects();
  renderChatPane();
  syncPrefs();
  renderReleases(); // its rows' names and colours, and on one project's page that project
}

export const notifyLabel = () => notifyOn() ? "Turn off notifications" : "Turn on notifications";

// openNewProject opens the Add project sheet. Every project belongs to a
// runner: the sheet picks one (the hub keeps no projects itself).
export function openNewProject() {
  const f = $("#new-project"), d = $("#new-project-sheet");
  if (!isHub()) {
    fail(new Error("Projects are added from the hub's dashboard: Add project there, on this runner."));
    return;
  }
  // Closed while it was adding one: show how that is going.
  if (np.run && !np.run.done) { d.showModal(); return; }
  const runners = projectRunners();
  if (!runners.length) {
    fail(new Error(!state.runners.length ? `Add a runner first: ${startRunner}.`
      : state.runners.some((r) => r.online) ? "None of the online runners is yours, and only a runner's owner or an admin of the organization can send projects' work to it. Start your own with `dash runner`."
        : noRunnerOnline));
    return;
  }
  const keep = f.machine.value, pick = runners.some((r) => r.name === keep) ? keep : defaultRunner(runners);
  f.machine.replaceChildren(...runners.map((r) => h("option", { value: r.name, selected: r.name === pick },
    `${r.name}${r.mine ? " (yours)" : ""}`)));
  f.machine.value = pick;
  $("#new-project-runner").hidden = runners.length < 2;
  fillAgents();
  if (!state.agents) loadAgents().then(() => { if (d.open) { fillAgents(); syncHubMode(); } });
  showProgress(false);
  d.showModal();
  setHubMode(hubMode());
  focusSource();
}

// openPlanner opens the Add project sheet on Write a project brief.
export function openPlanner() {
  openNewProject();
  if ($(`#${SHEET}`).open && !np.run) railOf(SHEET)?.show("plan", { focus: true });
}

// ---- Add project: on a runner, never on the hub. A shared project is a git
// remote its runners clone: the repository comes from the user's GitHub
// repositories (listed with the picked runner's gh), a new one (created with
// that gh), or a pasted URL. It runs on runner labels (Advanced; by default
// the picked runner's own, or any), and the picked runner, when it
// has them, clones it into its projects folder now, or adopts a clone of the
// same remote already there.
// A local-only project is the runner's own: a new repository in its projects
// folder (git init and an initial commit), with no remote, for throwaway
// work; deleting it deletes that folder too.
//
// The sheet's rail picks the source (railLayout); beside it only that
// source's fields, then the name and a collapsed Advanced section. Once
// submitted, the pane shows the steps ticking off (startAdd).
export const SHEET = "new-project-sheet";
const hubMode = () => railOf(SHEET)?.current || "gh";
const ghState = { cache: new Map(), pick: null, loading: "" };
// np is the sheet's own state: the name it filled in itself (replaced as the
// repository changes, until the user types their own), the GitHub repository
// it created (so trying again doesn't create it twice), and the run under way.
// agentAuto is the agent it picked itself (suggestAgent), replaced as the
// runners change until the user picks one.
const np = { nameAuto: "", runsOnAuto: "", agentAuto: "", created: null, run: null };
// defaultRunsOn is what a project added with runner r runs on: r's own
// labels, so it runs where its owner set them up, or "any" (any runner) while
// it has none.
const defaultRunsOn = (r) => r?.labels?.length ? r.labels : [LABEL_ANY];
// runsOnText names the runners a project with these labels runs on, for a
// hint: "any runner" for "any" alone, else "runners labelled gpu, linux".
function runsOnText(labels) {
  const named = labels.filter((l) => l.toLowerCase() !== LABEL_ANY);
  if (!labels.length) return "no runner";
  return named.length ? `runners labelled ${named.join(", ")}` : "any runner";
}
// The runner picked in the sheet, from state.runners.
function sheetRunner() {
  const name = $("#new-project").machine.value;
  return state.runners?.find((r) => r.name === name) || null;
}
const fromURL = (u) => (u || "").trim().replace(/\/+$/, "").replace(/\.git$/, "").split(/[/:]/).pop() || "";

// focusSource puts the focus where the chosen source starts: the filter, or its first field.
export function focusSource() {
  const mode = hubMode(), f = $("#new-project");
  if (mode === "plan") return planner.focus();
  ({ gh: $("#gh-filter"), create: f.github, url: f.remote_url, local: f.name }[mode])?.focus();
}

function setHubMode(mode) {
  const d = $(`#${SHEET}`);
  d.dataset.mode = mode;
  $("#new-project-clone-row").hidden = mode === "local";
  $("#new-project-clone-hint").hidden = mode === "local";
  syncHubMode();
  planner.shown(mode === "plan");
  if (mode === "gh") loadGitHubRepos().catch(fail);
  if (mode === "create") loadOwners().catch(fail);
}

// ---- for a plan: while one is open in the planner, the sources pick its
// repository. The name is filled in from the plan, the button says "Use for
// the brief", and the plan's Launch step adds the project with startAdd.

// planSource shows source mode for the open plan, its fields filled in
// from the plan's name where they are empty.
export function planSource(mode, name) {
  const f = $("#new-project");
  const slug = name.trim().toLowerCase().replace(/[^a-z0-9._-]+/g, "-").replace(/^-+|-+$/g, "");
  if (mode === "create" && !f.github.value.trim()) f.github.value = slug;
  if (!f.name.value.trim() || f.name.value === np.nameAuto) { f.name.value = name.trim(); np.nameAuto = ""; }
  railOf(SHEET).show(mode);
  syncHubMode();
  focusSource();
}

// planRepo describes the repository the sheet has picked for the plan, or
// says why it can't be used (as newProjectReady does).
export function planRepo() {
  const f = $("#new-project"), mode = hubMode(), r = sheetRunner();
  const { ready, why } = newProjectReady();
  const what = {
    gh: ghState.pick ? `From GitHub: ${ghState.pick.nameWithOwner}` : "",
    create: `New ${f.github_public.checked ? "public" : "private"} GitHub repository ${newRepo().full}`,
    url: `From ${f.remote_url.value.trim()}`,
    local: "Local only, no remote",
  }[mode] || "";
  return { mode, ready: ready && !!what, why, what, runner: r?.name || "", name: f.name.value.trim() };
}
$(`#${SHEET}`).addEventListener("railchange", (e) => { if (e.currentTarget.open) setHubMode(e.detail); });

// newProjectReady says whether the chosen source has what it needs, and if
// not, what blocks it (shown under the fields; a missing field just keeps
// the button disabled).
function newProjectReady(mode = hubMode()) {
  const f = $("#new-project"), r = sheetRunner();
  if (!r) return { ready: false, why: noRunnerOnline };
  if (!r.mine && (mode === "create" || mode === "local")) {
    return { ready: false, why: mode === "create" ? `Only ${r.name}'s owner can create repositories with its GitHub login. Pick one of your runners, or add it from a URL.`
      : `Only ${r.name}'s owner can make local-only projects on it. Pick one of your runners.` };
  }
  // A plan's goal starts on the new project, and a runner doesn't offer goals
  // on its own (local-only) projects to the hub (goalsOn).
  if (planner.open() && mode === "local") {
    return { ready: false, why: `Goals don't work on a local-only project on ${r.name} from this dashboard, so Launch couldn't start its goal there. Pick a GitHub repository or a URL.` };
  }
  if (mode === "create") {
    const { full, why } = newRepo();
    if (why) return { ready: false, why };
    if (!full) return { ready: false, why: "" };
  }
  const has = { gh: !!ghState.pick, create: true, url: !!f.remote_url.value.trim(), local: !!f.name.value.trim() }[mode];
  return { ready: has, why: "" };
}

// fillAgents offers the agents this Dash can run in the Agent field,
// keeping the one picked.
function fillAgents() {
  const sel = $("#new-project-agent"), keep = sel.value;
  const names = (state.agents || []).map((a) => a.name);
  if (!names.includes("claude")) names.unshift("claude");
  sel.replaceChildren(...names.map((n) => h("option", { value: n }, agentTitle(n))));
  sel.value = names.includes(keep) ? keep : np.agentAuto || "claude";
  sel.disabled = names.length < 2;
}

// syncAgent picks the agent for the new project while the user hasn't
// (suggestAgent: Claude Code when a connected runner has it ready, else one
// that is), and says where the picked one is ready, or why not.
function syncAgent() {
  const sel = $("#new-project-agent"), r = sheetRunner();
  if (!np.agentAuto || sel.value === np.agentAuto || !sel.value) {
    np.agentAuto = suggestAgent(r, state.runners);
    sel.value = np.agentAuto;
  }
  const name = sel.value, title = agentTitle(name);
  const online = (state.runners || []).filter((x) => x.online);
  const ready = online.filter((x) => agentReadyOn(x, name));
  // Runners that have it but couldn't tell whether it is signed in: its
  // tasks still go there (they keep its label).
  const unsure = online.filter((x) => signInState((x.agents || []).find((a) => a.name === name)) === "unknown");
  const lines = [];
  if (ready.length) {
    const auto = name === np.agentAuto && name !== "claude";
    lines.push(`${auto ? `${agentTitle("claude")} isn't signed in on a connected runner. ` : ""}${title} is ready on ${ready.map((x) => x.name).join(", ")}.`);
  } else if (unsure.length) {
    lines.push(`${title} is on ${unsure.map((x) => x.name).join(", ")}, which couldn't tell whether it is signed in.`);
  } else {
    lines.push(`No connected runner has ${title} installed and signed in: its tasks wait until one does.`);
  }
  // The picked runner: how to get it ready there.
  const a = r?.online && !ready.includes(r) ? (r.agents || []).find((x) => x.name === name) : null;
  const st = signInState(a);
  const setup = agentSetup(name);
  const how = !a ? [] : !a.installed && a.checked_at ? [`Not on ${r.name}: ${setup.install}.`]
    : st === "signed-out" ? [`On ${r.name}, sign in with \`${setup.login}\`.`] : [];
  const hint = $("#new-project-agent-hint");
  hint.replaceChildren(...withCode([...lines, ...how].join(" ")));
  hint.classList.toggle("warn", !ready.length && !unsure.length);
  hint.hidden = false;
}
$("#new-project-agent").addEventListener("change", syncAgent);

// syncHubMode updates what depends on the fields: the name (shown once
// there is a repository, filled in from it), the hints, and the button,
// which says what it will do and stays disabled until it can.
function syncHubMode() {
  const f = $("#new-project");
  const mode = hubMode(), r = sheetRunner(), where = r?.name || "The runner";
  const nr = newRepo();
  const repo = { gh: ghState.pick?.nameWithOwner, create: nr.full, url: f.remote_url.value.trim() }[mode] || "";
  const suggested = mode === "gh" ? ghState.pick?.name || "" : mode === "local" ? "" : fromURL(repo);
  syncNameField(mode, repo, suggested);
  const runsOn = syncRunsOnHints(mode, r);
  syncPickedRepo(mode);
  const { ready, why } = newProjectReady();
  const hint = $("#new-project-where");
  hint.classList.toggle("warn", !!why);
  hint.textContent = whereHintText(mode, r, runsOn, why);
  hint.hidden = !hint.textContent || (mode === "gh" && !r?.mine);
  syncAgent();
  const vis = f.github_public.checked ? "public" : "private";
  $("#new-project-github-hint").replaceChildren(...(nr.owner ? [`An empty ${vis} repository in `, h("strong", {}, nr.owner), `, created with ${where}'s GitHub login.`]
    : [`An empty ${vis} repository, created with ${where}'s GitHub login.`]));
  $("#new-project-github-hint").hidden = !!why;
  $("#new-project-local-where").textContent = r?.name || "the runner";
  const forPlan = planner.open() && mode !== "plan";
  setLabel($("#new-project-go"), forPlan ? "right" : "plus", goLabel(mode, forPlan));
  $("#new-project-go").disabled = !ready || !!np.run;
  syncPlanNote(forPlan);
}
// syncNameField fills the name in from the repository while it's the one
// filled in before, and shows the field once there is a repository (always
// for a local project, which needs one).
function syncNameField(mode, repo, suggested) {
  const f = $("#new-project");
  if (f.name.value === np.nameAuto) f.name.value = np.nameAuto = suggested;
  $("#new-project-name-row").hidden = mode !== "local" && !repo;
  $("#new-project-name-label").replaceChildren(...(mode === "local" ? ["Name"] : ["Name ", h("em", {}, "optional, how Dash shows it")]));
  f.name.placeholder = mode === "local" ? "e.g. sandbox" : suggested;
}
// syncRunsOnHints fills Runs on in with the runner's labels while it's the
// one filled in before, and lists the runners it and Deploy runs on match (a
// local project has neither). It returns Runs on's labels.
function syncRunsOnHints(mode, r) {
  const f = $("#new-project");
  if (f.runs_on.value === np.runsOnAuto) {
    np.runsOnAuto = defaultRunsOn(r).join(", ");
    setLabels(f.runs_on, defaultRunsOn(r));
  }
  $("#new-project-runs-on-row").hidden = $("#new-project-runs-on-hint").hidden = mode === "local";
  $("#new-project-deploy-runs-on-row").hidden = $("#new-project-deploy-runs-on-hint").hidden = mode === "local";
  const runsOn = parseLabels(f.runs_on.value);
  if (mode !== "local") {
    matchList($("#new-project-runs-on-hint"), (state.runners || []).filter((x) => servesProject(x, { runs_on: runsOn })));
    matchList($("#new-project-deploy-runs-on-hint"), deployRunners(runsOn, parseLabels(f.deploy_runs_on.value).filter((l) => l.toLowerCase() !== LABEL_ANY)),
      { lead: "Deploys on", none: "No runner the project runs on has these labels: deploys fail." });
  }
  return runsOn;
}
// syncPickedRepo shows the GitHub repository picked from the list.
function syncPickedRepo(mode) {
  const picked = $("#new-project-picked");
  picked.hidden = mode !== "gh" || !ghState.pick;
  if (ghState.pick) {
    picked.replaceChildren(ghMark(), h("span", {}, h("span", { class: "gh-repo-owner" }, `${ghState.pick.owner}/`), h("strong", {}, ghState.pick.name)), h("em", {}, "selected"));
  }
}
// whereHintText says where the project is cloned and runs, or why (why) it
// can't be added yet.
function whereHintText(mode, r, runsOn, why) {
  if (why) return why;
  if (mode === "local") return "";
  const where = r?.name || "The runner";
  if (servesProject(r, { runs_on: runsOn })) return `${where} clones it into its projects folder. It runs on ${runsOnText(runsOn)} (Advanced).`;
  if (runsOn.length) return `It runs on ${runsOnText(runsOn)} (Advanced), which ${where} lacks: one of them clones it when it first gets work.`;
  return "It runs on no runner until you give it labels (Advanced).";
}
// goLabel is what the sheet's button says it will do.
function goLabel(mode, forPlan) {
  if (forPlan) return "Use for the brief";
  return {
    gh: ghState.pick ? `Add ${ghState.pick.nameWithOwner}` : "Pick a repository",
    create: "Create repository and add",
    url: "Add project",
    local: "Create local project",
  }[mode] || "Add project";
}
// syncPlanNote says which brief the repository is for, while the planner is open.
function syncPlanNote(forPlan) {
  const note = $("#new-project-plan-note");
  note.hidden = !forPlan;
  if (forPlan) {
    note.replaceChildren(ico("spark"), h("span", {}, "The repository for the brief ", h("strong", {}, planner.title())),
      h("button", { type: "button", class: "link inline", onclick: () => planner.backTo("repo") }, "Back to the brief"));
  }
}
labelPicker({ input: $("#new-project").runs_on, any: true, label: "Runs on" });
labelPicker({ input: $("#new-project").deploy_runs_on, label: "Deploy runs on", placeholder: "e.g. production" });
$("#new-project").github.addEventListener("input", takeOwner);
$("#new-project-owner").addEventListener("change", (e) => {
  const r = sheetRunner();
  if (r && e.target.value) store.set(ownerKey(r), e.target.value);
  syncHubMode();
});
for (const el of ["remote_url", "github", "name", "runs_on", "deploy_runs_on"]) {
  const input = $("#new-project")[el];
  input.addEventListener("input", syncHubMode);
}
$("#new-project").github_public.addEventListener("change", syncHubMode);
// Enter in a field adds the project when it can (the sheet's first button,
// which a plain Enter would press, is Close). Enter in the filter picks a repository.
$("#new-project").addEventListener("keydown", (e) => {
  if (e.key !== "Enter" || e.isComposing || e.target.localName !== "input" || e.target.type === "checkbox" || e.target.id === "gh-filter") return;
  if (e.target.closest(".rail-section[data-section=plan]")) return; // the planner's own (planner.js)
  e.preventDefault();
  if (!$("#new-project-go").disabled) $("#new-project-go").click();
});

// loadGitHubRepos lists the user's repositories with the picked runner's
// gh (once per runner while the page is open).
async function loadGitHubRepos(refresh = false) {
  const r = sheetRunner(), hint = $("#gh-hint");
  if (ghState.pick && (refresh || ghState.pick.runner !== r?.id)) ghState.pick = null;
  syncHubMode();
  // A message in the list's place, with a way on: from a URL, or trying again.
  const note = (msg, { retry = false, loading = false } = {}) => {
    hint.textContent = "";
    ghListbox(false);
    $("#gh-list").replaceChildren(h("div", { class: `gh-empty gh-note${loading ? " loading" : ""}`, role: loading ? "status" : retry ? "alert" : null },
      loading ? h("span", { class: "spinner", "aria-hidden": "true" }) : null,
      h("span", { class: "gh-note-text" }, msg),
      loading ? null : h("span", { class: "gh-note-actions" },
        retry ? ib({ type: "button", class: "btn small", onclick: () => loadGitHubRepos(true).catch(fail) }, "reload", "Try again") : null,
        h("button", { type: "button", class: "link", onclick: () => railOf(SHEET).show("url", { focus: true }) }, "Add it from a URL"))));
  };
  if (!r) return note(noRunnerOnline);
  if (!r.mine) return note(`Only ${r.name}'s owner can list repositories with its GitHub login. Pick one of your runners above.`);
  if (!refresh && ghState.cache.has(r.id)) { renderGitHubRepos(); return; }
  if (ghState.loading === r.id) return;
  ghState.loading = r.id;
  note(`Asking ${r.name}'s gh for your repositories…`, { loading: true });
  try {
    ghState.cache.set(r.id, await api("GET", `/api/runners/${encodeURIComponent(r.id)}/github-repos`));
  } catch (e) {
    if (sheetRunner()?.id === r.id && hubMode() === "gh") note(`Couldn't list your repositories: ${e.message || e}`, { retry: true });
    return;
  } finally {
    if (ghState.loading === r.id) ghState.loading = "";
  }
  if (sheetRunner()?.id === r.id && hubMode() === "gh") renderGitHubRepos();
}

// ---- New GitHub repository: the owner (gh's user, or one of their
// organizations, with no repositories too) is picked beside the name, from
// GET /api/runners/{id}/github-owners, once per runner while the page is
// open. The owner picked last is kept per runner. The name field holds just
// the repository's name: an owner/name typed or pasted there moves the
// owner to the picker when it is one of the list. When the owners can't be
// listed, the error shows and the name is sent as typed (owner/name for an
// organization).
const owners = { cache: new Map(), loading: new Set(), error: new Map() };
const ownerKey = (r) => `dash.newRepoOwner.${r.id}`;
const ownerList = () => { const r = sheetRunner(); return (r && owners.cache.get(r.id)) || null; };
// canCreateIn is false only where GitHub said the user's role, or the
// organization's policy, doesn't let them create repositories.
const canCreateIn = (o) => o?.canCreate !== false;
const findOwner = (list, login) => list.owners.find((o) => o.login.toLowerCase() === login.toLowerCase());
const validRepoName = (n) => /^[A-Za-z0-9._-]{1,100}$/.test(n) && n !== "." && n !== ".." && !n.startsWith("-");

async function loadOwners(refresh = false) {
  const r = sheetRunner();
  if (r?.mine && refresh) { owners.cache.delete(r.id); owners.error.delete(r.id); }
  if (!r?.mine || owners.cache.has(r.id) || owners.error.has(r.id) || owners.loading.has(r.id)) {
    renderOwners();
    takeOwner();
    syncHubMode();
    return;
  }
  owners.loading.add(r.id);
  renderOwners();
  syncHubMode();
  try {
    owners.cache.set(r.id, await api("GET", `/api/runners/${encodeURIComponent(r.id)}/github-owners`));
  } catch (e) {
    owners.error.set(r.id, e.message || String(e));
  } finally {
    owners.loading.delete(r.id);
  }
  if (sheetRunner()?.id !== r.id) return;
  renderOwners();
  takeOwner();
  syncHubMode();
}

// renderOwners fills the Owner picker for the picked runner, and the note
// under it: loading, or why the owners couldn't be listed.
function renderOwners() {
  const r = sheetRunner(), f = $("#new-project"), sel = $("#new-project-owner"), note = $("#new-project-owner-note");
  const list = ownerList(), err = r && owners.error.get(r.id), loading = r && owners.loading.has(r.id);
  const keep = sel.dataset.runner === r?.id ? sel.value : "";
  if (list) {
    sel.replaceChildren(...list.owners.map((o) => h("option", { value: o.login, disabled: !canCreateIn(o) },
      o.org ? canCreateIn(o) ? o.login : `${o.login} (can't create repositories)` : `${o.login} (you)`)));
    const ok = (v) => !!v && list.owners.some((o) => o.login === v && canCreateIn(o));
    const remembered = store.get(ownerKey(r));
    // The one kept first: the form's reset on closing puts the first back.
    sel.value = ok(remembered) ? remembered : ok(keep) ? keep : list.user;
  } else {
    sel.replaceChildren(h("option", { value: "" }, loading ? "Loading…" : ""));
  }
  sel.dataset.runner = r?.id || "";
  sel.disabled = !list;
  const off = !r?.mine || !!err;
  $(".np-owner").hidden = $(".np-slash").hidden = off;
  f.github.placeholder = err ? "Name, or owner/name for an organization" : "e.g. my-project";
  if (loading) {
    note.className = "np-owner-note";
    note.setAttribute("role", "status");
    note.replaceChildren(h("span", { class: "spinner", "aria-hidden": "true" }), h("span", {}, `Asking ${r.name}'s gh for your GitHub accounts…`));
  } else if (err && r?.mine) {
    note.className = "np-owner-note warn";
    note.setAttribute("role", "alert");
    note.replaceChildren(h("span", {}, `Couldn't list your GitHub accounts: ${err.replace(/\.?\s*$/, ".")} Type the name, or owner/name for an organization.`),
      ib({ type: "button", class: "btn small", onclick: () => loadOwners(true).catch(fail) }, "reload", "Try again"));
  }
  note.hidden = !r?.mine || (!loading && !err);
}

// takeOwner moves the owner of an owner/name in the name field to the
// picker, when it is one of the list the user can create in, and keeps
// just the name (newRepo says why when it isn't).
function takeOwner() {
  const f = $("#new-project"), list = ownerList(), v = f.github.value.trim();
  if (!list || !v.includes("/")) return;
  const [owner, ...rest] = v.split("/");
  const o = findOwner(list, owner);
  if (!o || !canCreateIn(o) || rest.length !== 1) return;
  $("#new-project-owner").value = o.login;
  store.set(ownerKey(sheetRunner()), o.login);
  f.github.value = rest[0];
}

// newRepo is the repository New GitHub repository creates: full is
// owner/name ("" while it can't be created yet), owner where it goes, and
// why says what's wrong with the name.
function newRepo() {
  const f = $("#new-project"), r = sheetRunner(), name = f.github.value.trim(), list = ownerList();
  if (!name) return { full: "", owner: list ? $("#new-project-owner").value : "", why: "" };
  if (list) {
    if (name.includes("/")) {
      const owner = name.split("/")[0], o = findOwner(list, owner);
      return { full: "", owner: "", why: !o ? `${owner} isn't ${list.user} or one of their organizations. Pick the owner, and type just the repository's name.`
        : !canCreateIn(o) ? `GitHub doesn't let ${list.user} create repositories in ${o.login} (their role, or the organization's settings).`
          : "Type just the repository's name: it can't have a /." };
    }
    if (!validRepoName(name)) return { full: "", owner: "", why: "A repository's name has only letters, digits, '.', '-' and '_'." };
    const owner = $("#new-project-owner").value || list.user;
    return { full: `${owner}/${name}`, owner, why: "" };
  }
  // The owners couldn't be listed: the name as typed.
  if (r && owners.error.has(r.id)) return { full: name, owner: name.includes("/") ? name.split("/")[0] : "", why: "" };
  return { full: "", owner: "", why: "" }; // still loading
}

// The list is a listbox only while it holds repositories: a message in its
// place, with its own buttons, isn't an option.
function ghListbox(on) {
  $("#gh-list").setAttribute("role", on ? "listbox" : "group");
}
// renderGitHubRepos shows the cached list, filtered, grouped by owner. A
// repository that already has a project is marked and can't be picked.
function renderGitHubRepos() {
  const r = sheetRunner(), res = r && ghState.cache.get(r.id);
  if (!res) return;
  const all = res.repos || [];
  const { rows, more } = ghRepoRows(all, { q: $("#gh-filter").value.trim().toLowerCase(), user: res.user, row: (x) => {
    const picked = ghState.pick?.nameWithOwner === x.nameWithOwner;
    return h("button", {
      type: "button", class: `gh-repo${x.linked ? " linked" : ""}`, role: "option", "aria-selected": String(picked), "aria-disabled": x.linked ? "true" : null,
      title: x.linked ? `Already the project ${x.linked}` : x.url || x.nameWithOwner,
      onclick: (e) => {
        if (x.linked) return;
        const focused = document.activeElement === e.currentTarget;
        ghState.pick = { ...x, runner: r.id };
        renderGitHubRepos();
        syncHubMode();
        if (focused) $(".gh-repo[aria-selected=true]", $("#gh-list"))?.focus(); // the row is redrawn
      },
    },
    ghMark(),
    h("span", { class: "gh-repo-text" },
      ghRepoLabel(x),
      x.description ? h("span", { class: "gh-repo-desc" }, x.description) : null,
      h("span", { class: "gh-repo-meta" }, ...ghRepoHints(x).map((t) => h("span", {}, t)), x.linked ? h("span", { class: "gh-linked" }, `Project: ${x.linked}`) : null)));
  } });
  ghListbox(rows.some((r) => r.getAttribute("role") === "option"));
  $("#gh-list").replaceChildren(...(rows.length ? rows : [h("div", { class: "gh-empty" }, all.length ? "No repository matches." : "No repositories on GitHub yet: create one instead.")]));
  $("#gh-hint").replaceChildren(more > 0 ? `${more} more; type to narrow the list. `
    : all.length ? `${plural(all.length, "repository", "repositories")} from ${r.name}'s gh, signed in as ${res.user}. ` : "",
  h("button", { type: "button", class: "link inline", onclick: () => loadGitHubRepos(true).catch(fail) }, "Refresh"));
}
$("#gh-filter").addEventListener("input", renderGitHubRepos);
$("#gh-filter").addEventListener("keydown", (e) => {
  if (e.key === "Enter" && !e.isComposing) { e.preventDefault(); $(".gh-repo:not(.linked)", $("#gh-list"))?.click(); }
});

// ---- Adding it: the pane shows the steps, each ticking off as it is done:
// creating the GitHub repository (for a new one), adding the project, and
// the runner's clone, which the hub has it make at once (POST
// /api/runners/{id}/links, as the Runners page does) so a remote it can't
// read says so here. A step that fails shows why, with Try again; what was
// entered stays. Done, the sheet closes on the new project; closed before
// that, the project shown stays and a toast offers to open the new one.
const CLONE_WAIT_MS = 45000; // then the clone carries on out of sight
const STEP_ICONS = { ok: "check", fail: "x", note: "clock" };

// startAdd reads the sheet and starts adding the project it describes (false
// when it can't: the source isn't filled in, or a run is under way). With a plan (from the planner's Launch: the plan, its source and what
// GET /api/plans/{id}/launch gave), the source is the one picked for it,
// and the steps go on to commit the brief and start the goal (planSteps).
export function startAdd(plan = null) {
  const f = $("#new-project"), r = sheetRunner(), mode = plan?.mode || hubMode();
  if (np.run || !r || !newProjectReady(mode).ready) return false;
  const body = Object.fromEntries(new FormData(f));
  // The project's settings both kinds send: the agent (Claude Code is the
  // default: a project on it names none) and the commands. The deploy
  // command is a script: its lines as the textarea has them.
  const fields = { agent: body.agent && body.agent !== "claude" ? body.agent : "",
    run_command: body.run_command, test_command: body.test_command, deploy_command: f.deploy_command.value };
  const run = { mode, r, name: (body.name || "").trim(), remote: "", project: null, made: null, done: false, steps: [], plan };
  const id = encodeURIComponent(r.id);
  const step = (label, fn) => run.steps.push({ label, fn, state: "wait", detail: "", actions: null });
  if (mode === "local") {
    localSteps(run, step, id, fields);
  } else {
    remoteSourceSteps(run, step, id, body);
    addProjectStep(run, step, body, fields);
    cloneStep(run, step, id);
  }
  if (plan) planSteps(run, step);
  np.run = run;
  if (plan) railOf(SHEET).show(mode);
  showProgress(true);
  $("#new-project-progress-title").focus(); // the button that had it is gone
  runAdd(run).catch(fail);
  return true;
}

// localSteps creates a local-only project on the runner itself.
function localSteps(run, step, id, fields) {
  const { r } = run;
  run.title = `Creating ${run.name}`;
  step(`Creating the repository on ${r.name}`, async (s) => {
    run.project = await api("POST", `/api/runners/${id}/projects`, { name: run.name, ...fields });
    s.label = `Created ${run.project.name} on ${r.name}, local only`;
  });
}

// remoteSourceSteps sets the remote the project is added from: the GitHub
// repository picked, the URL typed, or (a step) a new GitHub repository.
function remoteSourceSteps(run, step, id, body) {
  const { mode, r } = run;
  if (mode === "gh") {
    run.remote = `https://github.com/${ghState.pick.nameWithOwner}.git`;
    run.name ||= ghState.pick.name;
    run.title = `Adding ${ghState.pick.nameWithOwner}`;
    return;
  }
  if (mode === "url") {
    run.remote = body.remote_url.trim();
    run.name ||= fromURL(run.remote);
    run.title = `Adding ${fromURL(run.remote)}`;
    return;
  }
  // owner/name: the owner is part of what was created, so a try with
  // another owner creates that one.
  const want = { runner: r.id, name: newRepo().full, public: !!body.github_public };
  run.title = `Creating ${want.name}`;
  step("Creating GitHub repository", async (s) => {
    // Created already, by a try that failed later on: not again.
    const same = np.created && np.created.runner === want.runner && np.created.name === want.name;
    const repo = same ? np.created.repo : await api("POST", `/api/runners/${id}/github-repos`, { name: want.name, public: want.public });
    np.created = { ...want, repo };
    ghState.cache.delete(r.id);
    run.remote = `https://github.com/${repo.name}.git`;
    run.name ||= repo.name.split("/").pop();
    s.label = `Created ${repo.name} on GitHub`;
  });
}

// addProjectStep adds the project on the hub, from run.remote.
function addProjectStep(run, step, body, fields) {
  step("Adding project", async (s) => {
    const runsOn = parseLabels(body.runs_on);
    run.project = await api("POST", "/api/projects", { name: run.name, remote_url: run.remote, clone_url: (body.clone_url || "").trim(),
      runs_on: runsOn.length ? runsOn : defaultRunsOn(run.r), deploy_runs_on: parseLabels(body.deploy_runs_on), ...fields }, "");
    np.created = null;
    s.label = `Added ${run.project.name}`;
  });
}

// cloneStep has the runner clone the new project at once, waiting up to
// CLONE_WAIT_MS for it.
function cloneStep(run, step, id) {
  const { r } = run;
  step(`${r.name} cloning`, async (s) => {
    if (!servesProject(r, run.project)) {
      s.state = "note";
      s.label = `${r.name} lacks the labels ${run.project.name} runs on: a runner with them clones it when it first gets work`;
      return;
    }
    const call = api("POST", `/api/runners/${id}/links`, { project_id: run.project.id });
    call.catch(() => {});
    let res;
    try {
      res = await Promise.race([call, new Promise((ok) => setTimeout(() => ok(null), CLONE_WAIT_MS))]);
    } catch (e) {
      if (![403, 404, 405].includes(e.status)) throw e;
      res = null; // can't ask: it clones when it first gets work
    }
    if (res?.clone_error) throw new Error(res.clone_error);
    if (res?.cloned) { s.label = `Cloned on ${r.name}`; return; }
    s.state = "note";
    s.label = res ? `${r.name} is offline: it clones the project when it is back` : `Clone started on ${r.name}`;
  });
}

// planSteps adds a plan's steps after the project's: BRIEF.md and CLAUDE.md
// committed on its default branch (when that can't be done, the goal is
// asked to add them first), then the goal started from the brief, and the
// plan marked launched.
function planSteps(run, step) {
  const { plan, launch } = run.plan;
  run.title = `Launching ${plan.name || run.name || "the project"}`;
  // Where the project is: the hub's, or a runner's own local-only one.
  const where = () => run.mode === "local" ? (state.machines || []).find((m) => m.name === run.r.name)?.prefix || "" : "";
  step("Committing BRIEF.md and CLAUDE.md", async (s) => {
    try {
      const res = await api("POST", `/api/projects/${encodeURIComponent(run.project.id)}/brief`, { brief: launch.brief, claude_md: launch.claude_md }, where());
      run.committed = true;
      s.label = res.committed.length ? `Committed ${res.committed.join(" and ")}` : "BRIEF.md and CLAUDE.md were there already: kept them";
    } catch (e) {
      run.committed = false;
      s.state = "note";
      s.label = `Couldn't commit BRIEF.md and CLAUDE.md (${e.message || e}): the goal adds them first`;
    }
  });
  step("Starting the goal", async (s) => {
    run.goal ||= await api("POST", "/api/goals", {
      project: run.project.id, title: launch.goal.title, mode: "ask",
      description: run.committed ? launch.goal.description : launch.goal.description_no_files,
    }, where());
    await api("POST", `/api/plans/${encodeURIComponent(plan.id)}/launched`, { project_id: run.project.id, goal_id: run.goal.id }, "");
    s.label = `Started the goal ${run.goal.title}`;
  });
}

// runAdd does run's steps from the first not done yet: from the start, or
// from the one that failed, on Try again.
async function runAdd(run) {
  for (const s of run.steps) {
    if (s.state === "ok" || s.state === "note") continue;
    s.state = "run";
    s.detail = "";
    s.actions = null;
    renderRun(run);
    try {
      await s.fn(s);
      if (s.state === "run") s.state = "ok";
    } catch (e) {
      s.state = "fail";
      s.detail = e.message || String(e);
      s.actions = failActions(run);
      renderRun(run);
      $(".np-step.is-fail .btn.primary", $("#new-project-steps"))?.focus();
      if (!$(`#${SHEET}`).open) toast(`${run.title}: ${s.detail}`, { tone: "error", action: { label: "Show", run: openNewProject } });
      return;
    }
    renderRun(run);
  }
  await finishAdd(run);
}

// failActions: Try again, from the step that failed; and, before anything
// was made, Change details, back to the form as it was. Once the project is
// there (only its clone failed), Open project instead.
function failActions(run) {
  const again = ib({ type: "button", class: "btn small primary", onclick: () => runAdd(run).catch(fail) }, "reload", "Try again");
  const back = run.project
    ? ib({ type: "button", class: "btn small", onclick: () => finishAdd(run).catch(fail) }, "right", "Open project")
    : ib({ type: "button", class: "btn small", onclick: () => {
      np.run = null; showProgress(false); syncHubMode();
      if (run.plan) planner.backTo("launch"); else focusSource();
    } }, "edit", run.plan ? "Back to the brief" : "Change details");
  return [again, back];
}

// finishAdd opens the new project and closes the sheet, cleared for the next.
// With the sheet closed already, the user is back at work elsewhere: they stay
// there, and the toast has Open.
async function finishAdd(run) {
  if (run.done) return;
  run.done = true;
  const { r, mode } = run;
  const d = $(`#${SHEET}`), f = $("#new-project");
  renderRun(run);
  let made, away = false;
  try {
    await loadProjects();
    made = run.mode === "local" ? state.projects.find((x) => x.id === run.project.id && x.machine === r.name)
      : state.projects.find((x) => x.id === run.project.id && !x.prefix);
    away = !d.open;
    if (made && !away) await selectProject(made);
    if (!reduceMotion.matches && d.open) await new Promise((ok) => setTimeout(ok, 500)); // a moment to see it all ticked
  } finally {
    // The project is made either way: the sheet is cleared for the next one,
    // even when opening it failed (the caller shows why).
    np.run = null;
    f.reset();
    setLabels(f.runs_on, []);
    setLabels(f.deploy_runs_on, []);
    np.nameAuto = np.runsOnAuto = np.agentAuto = "";
    ghState.pick = null;
    if (d.open) d.close();
    showProgress(false);
  }
  if (run.plan) return finishPlan(run, made, away);
  const clone = run.steps.at(-1);
  const name = run.project.name;
  // Only platform admins see runners' own projects in this dashboard.
  toast(mode === "local" ? (made ? `Created ${name} on ${r.name}, local only` : `Created ${name} on ${r.name}, local only: open it from ${r.name}'s own dashboard`)
    : `${mode === "create" ? "Created" : "Added"} ${name}; ${clone.state === "ok" ? `cloned on ${r.name}` : clone.state === "fail" ? `${r.name} couldn't clone it yet` : `${r.name} clones it into its projects folder`}`,
  { tone: clone.state === "fail" ? "info" : "ok",
    // Not when it is the one shown: the first project opens by itself.
    action: away && made && projectKey(made) !== projectKey(state.project) ? { label: "Open", run: () => selectProject(made) } : null });
}

// finishPlan goes to the launched plan's goal, whose coordinator is reading
// the brief (away: its toast offers to), and leaves the planner ready for the
// next plan.
async function finishPlan(run, made, away) {
  planner.launched();
  const g = run.goal;
  if (!made || !g) {
    toast(`Launched ${run.project.name}: open it from ${run.r.name}'s own dashboard`, { tone: "ok" });
    return;
  }
  const open = async () => {
    if (away) await selectProject(made);
    gp.project = made;
    if (!state.goals.has(g.id)) state.goals.set(g.id, { ...g, log: undefined });
    await showGoal(g.id);
  };
  toast(g.title || made.name, { tone: "ok", head: `Launched ${made.name}`, icon: "rocket", action: away ? { label: "Open", run: open } : null });
  if (!away) await open();
}

// showProgress swaps the fields for the steps (or back), with the source,
// the runner and the button out of reach meanwhile.
function showProgress(on) {
  const f = $("#new-project");
  $("#new-project-fields").hidden = on;
  $("#new-project-progress").hidden = !on;
  $("#new-project-nav").inert = on;
  $(`#${SHEET}`).classList.toggle("np-busy", on);
  f.machine.disabled = on;
  $("#new-project-go").hidden = on;
  if (!on) syncHubMode();
}

function renderRun(run) {
  if (np.run !== run) return;
  const failed = run.steps.some((s) => s.state === "fail");
  $("#new-project-progress-title").textContent = failed ? `${run.title}: something went wrong` : run.done ? `${run.title}: done` : `${run.title}…`;
  $("#new-project-steps").replaceChildren(...run.steps.map((s) => h("li", { class: `np-step is-${s.state}` },
    h("span", { class: "np-step-icon", "aria-hidden": "true" }, s.state === "run" ? h("span", { class: "spinner" }) : STEP_ICONS[s.state] ? ico(STEP_ICONS[s.state]) : null),
    h("span", { class: "np-step-text" },
      h("span", { class: "np-step-label" }, s.label, h("span", { class: "sr-only" }, { run: " (in progress)", ok: " (done)", fail: " (failed)", wait: "", note: "" }[s.state])),
      s.detail ? h("span", { class: "np-step-error", role: "alert" }, s.detail) : null,
      s.actions ? h("span", { class: "np-step-actions" }, ...s.actions) : null))));
}

// isHub reports whether this dashboard is a hub: it has runners (or could),
// and keeps no projects on its own computer. Only a runner started with
// -addr serves a dashboard that isn't one; it makes no projects.
export const isHub = () => Array.isArray(state.runners);
const noRunnerOnline = "No runner is online. Start one with `dash runner`.";

// projectRunners are the runners a project can be made on: the org's online
// runners the user may link projects to (their own, or any as an admin).
// From state.runners, not state.machines: only platform admins see the
// runners among the machines.
const projectRunners = () => (state.runners || []).filter((r) => r.online && (r.mine || r.can_manage));

// defaultRunner picks where a new project goes: an online runner of the
// user's own, else the open project's computer, else the first.
function defaultRunner(runners) {
  const mine = runners.find((r) => r.mine);
  return (mine || runners.find((r) => r.name === state.project?.machine) || runners[0])?.name;
}
$("#new-project").machine.addEventListener("change", () => {
  if (hubMode() === "gh") loadGitHubRepos().catch(fail);
  else if (hubMode() === "create") loadOwners().catch(fail);
  else syncHubMode();
});

// A project's image icon, or its initial on its color (dom.js).
const iconSrc = (p) => p.icon ? on(p.prefix || "", `/api/uploads/${p.icon}`) : "";
export function projectIcon(p, el) {
  return el ? fillProjectIcon(el, p, iconSrc(p)) : projectIconEl(p, iconSrc(p));
}
// The top bar's brand: the active project's icon and name, or Dash's own without one.
// Phones show only the icon (CSS hides the name).
const dashBrand = { logo: $("#brand-logo"), name: $("#brand-name").textContent };
function renderBrand() {
  const p = state.all ? null : state.project, brand = $(".brand");
  brand.querySelector(".brand-icon, #brand-logo").replaceWith(p ? projectIcon(p, h("span", { class: "side-project-icon brand-icon", "aria-hidden": "true" })) : dashBrand.logo);
  $("#brand-name").textContent = p ? p.name : dashBrand.name;
  // Its name starts with the text it shows (WCAG's label in name).
  brand.setAttribute("aria-label", p ? `${p.name}, ${dashBrand.name} home` : `${dashBrand.name} home`);
  brand.classList.toggle("is-project", !!p);
}
// A project list's two-line label: the name line, and under it, smaller and
// muted, the project's owner/repo (projectSubtitle) when it has one.
const projectLabel = (nameLine, sub, cls) =>
  h("span", { class: `project-label ${cls}` }, nameLine, sub ? h("span", { class: "project-sub" }, sub) : null);
export const projectDot = (p) => (p.color ?h("span", { class: "project-dot", style: `--project: ${p.color}`, "aria-hidden": "true" }) : null);

// Desktop sidebar / phone menu: every project, once, one click away (see
// groups.js for its order). The current one shows its branch; its settings
// and actions live in the top bar's project menu. Runners show as a badge
// on a project whose runners need attention, and in the Runners block below
// the project buttons (runners.js).
//
// With projects starred (stars.js), the starred ones come first under
// Starred and the rest fold away under Other projects (N), in their groups;
// the current project shows under Starred while they are folded. Collapsed
// to icons, the fold is a "more" button between the two.
export function renderSideProjects() {
  const item = (p) => {
    const cur = !state.all && projectKey(state.project) === projectKey(p);
    const st = projectStatus(p);
    const stLabel = st === "running" ? "Claude is working" : st === "review" ? "Ready for review" : "";
    const icon = projectIcon(p);
    if (st) icon.append(h("span", { class: `side-project-status ${st}` }));
    const sub = projectSubtitle(p);
    const badge = runnerBadge(p);
    const starred = isStarred(p);
    return h("li", { class: [cur && "current", starred && "starred"].filter(Boolean).join(" ") },
      h("button", {
        type: "button", class: "side-project", title: [p.name, sub, p.path, stLabel].filter(Boolean).join("\n"), "aria-current": cur ? "true" : "false",
        onclick: attempt(async () => { await selectProject(p); setMenu(false); }),
      },
      icon,
      projectLabel(h("span", { class: "side-project-name" }, p.name), sub, "side-project-text"),
      sharedMark(p),
      badge ? badgeEl(badge, "side-project-branch") : cur && baseBranch(p) ? h("span", { class: "side-project-branch" }, baseBranch(p)) : null,
      stLabel ? h("span", { class: "sr-only" }, `, ${stLabel.toLowerCase()}`) : null),
      starsOn() ? h("button", {
        type: "button", class: "side-star", "data-star": starKey(p), "aria-pressed": String(starred),
        "aria-label": `Star ${p.name}`, title: starred ? "Unstar project" : "Star project",
        onclick: attempt(() => toggleStar(p)),
      }, ico("star")) : null,
      cur ? ciBuilding : null);
  };
  const groups = projectGroups();
  const head = (g) => h("li", { class: "side-machine", "data-group": g.key }, groupHead(g));
  const sections = starsOn() ? starSections(groups, state.stars) : null;
  let items;
  if (!sections) items = withHeadings(groups, head, item);
  else {
    const open = othersOpen();
    const others = uniqueProjects(sections.others);
    const pinned = !open && others.find((p) => projectKey(p) === projectKey(state.project));
    // A dot on the fold: something folded away is running or ready for review.
    const sts = others.map(projectStatus);
    const st = sts.includes("running") ? "running" : sts.includes("review") ? "review" : "";
    const stLabel = st === "running" ? "Claude is working in one of them" : st === "review" ? "one of them is ready for review" : "";
    const fold = sections.count ? h("li", { class: "side-others" },
      h("button", {
        type: "button", class: "side-fold side-others-fold", id: "side-others-fold", "aria-expanded": String(open), "aria-controls": "side-other-projects",
        // Named here too: collapsed to icons, its text is hidden.
        "aria-label": [`Other projects (${sections.count})`, !open && stLabel].filter(Boolean).join(", "),
        title: open ? "Fold the other projects" : "Show the other projects",
        onclick: () => { setOthersOpen(!open); renderSideProjects(); $("#side-others-fold")?.focus(); },
      },
      h("span", { class: "side-others-icon", "aria-hidden": "true" }, ico("more"), !open && st ? h("span", { class: `side-project-status ${st}` }) : null),
      h("span", { class: "side-others-name" }, `Other projects (${sections.count})`),
      ico("chevron-right")),
      // Unfolded only: folded, the list isn't drawn (so the current
      // project, shown under Starred, is in the list once).
      h("ul", { class: "side-other-list", id: "side-other-projects", hidden: !open },
        ...(open ? (groups.length > 1 ? sections.others.flatMap((g) => [head(g), ...g.projects.map(item)]) : others.map(item)) : []))) : null;
    items = [
      h("li", { class: "side-machine side-starred-head", "data-group": "starred" }, groupHead({ name: "Starred" })),
      ...sections.starred.map(item),
      pinned ? item(pinned) : null,
      fold,
    ].filter(Boolean);
  }
  $("#side-project-list").replaceChildren(...(items.length ? [allItem(), ...items] : [h("li", { class: "machine-empty" }, "No projects yet")]));
  syncStarMenu();
  renderRunnersStatus();
}

// allItem is All projects, at the top of the sidebar's list (and the phone's
// menu): the board of every project's tasks (allboard.js).
function allItem() {
  const cur = state.all;
  const icon = h("span", { class: "side-project-icon side-all-icon", "aria-hidden": "true" }, ico("grid"));
  return h("li", { class: cur ? "current side-all" : "side-all" },
    h("button", {
      type: "button", class: "side-project", title: "Every project's tasks on one board", "aria-current": cur ? "true" : "false",
      onclick: attempt(async () => { await selectAll(); setMenu(false); }),
    }, icon, projectLabel(h("span", { class: "side-project-name" }, "All projects"), null, "side-project-text")));
}

// toggleStar stars or unstars p (the current project without one), in the
// sidebar at once; focus stays on p's star if it had it.
export async function toggleStar(p = state.project) {
  if (!p) throw new Error(projectFirst(" (p)"));
  const had = document.activeElement?.dataset?.star;
  await setStar(p, !isStarred(p), () => {
    renderSideProjects();
    if (had) $(`.side-star[data-star="${CSS.escape(had)}"]`)?.focus();
  });
}

// The top bar's project menu stars and unstars the current project.
function syncStarMenu() {
  const btn = $("#pm-star");
  btn.hidden = !starsOn() || !state.project;
  if (btn.hidden) return;
  const on = isStarred(state.project);
  setLabel(btn, "star", on ? "Unstar project" : "Star project");
  btn.classList.toggle("on", on);
}

// sidebarOrder is the PROJECTS list's groups in the sidebar's order: with
// stars, Starred first (unfolded, for the picker and J/K).
function sidebarOrder() {
  const groups = projectGroups();
  const sections = starsOn() ? starSections(groups, state.stars) : null;
  return sections ? [{ key: "starred", name: "Starred", projects: sections.starred }, ...sections.others] : groups;
}

// projectGroups are the PROJECTS list's groups (see groups.js): on a hub,
// Shared and one per runner with local-only projects; elsewhere one per
// computer. Each project is in one group.
function projectGroups() { return groupProjects({ machines: state.machines || [], runners: state.runners ?? null, projects: state.projects || [] }); }
// withHeadings lists the groups' items, under their headings only when
// there is more than one group.
const withHeadings = (groups, head, item) => groups.length > 1
  ? groups.flatMap((g) => [head(g), ...g.projects.map(item)]) : groups.flatMap((g) => g.projects.map(item));
// The list is grouped on a hub (by runner) or with several computers.
export function grouped() { return isHub() || multi(); }
const groupHead = (g) => [h("span", { class: "side-machine-name" }, g.name)];
// runnerBadge is p's runner badge (see groups.js), or null when its runners are fine.
const runnerBadge = (p) => badgeFor(p, { machines: state.machines || [], runners: state.runners ?? null });
// badgeEl shows a runner badge; hovering it lists the runners and their status.
const badgeEl = (b, cls) => h("span", { class: `${cls} warn runner-badge ${b.kind}`, title: b.title }, b.label);
// A quiet mark on the hub's shared projects, to tell them from a runner's own.
export function sharedMark(p) {
  if (!isHub() || !isShared(p)) return null;
  const names = projectRunnerNames(p, state.runners);
  const title = names.length ? `Shared project, cloned on ${names.join(", ")}` : "Shared project";
  return h("span", { class: "shared-mark", title, "aria-label": "Shared" }, ico("users"));
}
// projectNameEl is a project's name in a picker's row: its dot, its name, and whether it's shared.
export const projectNameEl = (p) => h("span", { class: "project-name" }, projectDot(p), p.name, sharedMark(p));
// Where p is worked on, for labels: its runner, or a shared project's runners.
export function projectWhere(p) {
  if (!isHub() || !isShared(p)) return p.machine;
  const names = projectRunnerNames(p, state.runners);
  return names.length ? names.join(", ") : "needs a runner";
}

// needsRunner reports whether p is a hub project that runs on no runner
// labels (made on the hub before it stopped running anything itself), or on
// labels no runner has: its settings are where to change them.
export const needsRunner = (p) => isHub() && !!p && !p.prefix && !(state.runners || []).some((r) => servesProject(r, p));

// cleanup removes what finished tasks left behind (worktrees, branches, logs,
// uploads; never a task or its work) and then says what it removed, item by item.
export async function cleanup() {
  const p = state.project;
  if (!p) throw new Error(projectFirst(" (p)"));
  toast("Cleaning up…", { icon: "broom" });
  const res = await api("POST", `/api/projects/${p.id}/cleanup`);
  toast(cleanupText(res.report) || res.summary, { tone: "ok", icon: "broom", head: cleanupHead(res.report, p), ms: 10000 });
}
const cleanupHead = (r, p) => (r && !(r.worktrees + r.branches + r.logs + r.uploads) ? `Nothing to clean up in ${p.name}` : `Cleaned up ${p.name}`);
export function cleanupText(r) {
  if (!r) return "";
  const parts = [[r.worktrees, "worktree"], [r.branches, "branch", "branches"], [r.logs, "log"], [r.uploads, "upload"]]
    .filter(([n]) => n > 0).map(([n, one, many]) => plural(n, one, many));
  if (!parts.length) return "No leftover worktrees, branches, logs or uploads.";
  const list = parts.length > 1 ? `${parts.slice(0, -1).join(", ")} and ${parts.at(-1)}` : parts[0];
  return `Removed ${list}${r.bytes ? `, ${sizeText(r.bytes)} freed` : ""}.`;
}

// Delete project: from Dash only, with its folder, and/or its GitHub
// repository, after the password is typed again. deleteTarget is the
// project the sheet was opened for: it deletes that one, never another.
let deleteTarget = null;
export function openDeleteProject() {
  const p = state.project;
  if (!p) throw new Error(projectFirst(" (p)"));
  deleteTarget = p;
  const f = $("#delete-project");
  f.reset();
  $("#delete-project-title").textContent = `Delete ${p.name}`;
  $("#delete-project-path").textContent = p.path;
  // A hub project is only forgotten: its clones stay on the runners (and
  // any files from before the hub stopped keeping projects stay on disk).
  // A local-only project's folder always goes with it.
  const onHub = isHub() && !p.prefix;
  $("#delete-project .choice").hidden = onHub || !!p.local_only;
  $("#delete-local-only").hidden = !p.local_only;
  $("#delete-local-path").textContent = p.path;
  if (p.local_only) f.files.value = "delete";
  $("#delete-github-row").hidden = $("#delete-github-hint").hidden = !p.remote_url || onHub;
  $("#delete-github-hint").textContent = `Deletes ${p.remote_url} for good, with its issues and pull requests. gh needs the delete_repo scope.`;
  // A Google-only account has no password: a recent Google sign-in
  // confirms instead, and the server takes "".
  const noPassword = state.me?.has_password === false;
  $("#delete-password-row").hidden = noPassword;
  f.password.required = !noPassword;
  syncDeleteProject();
  $("#delete-project-sheet").showModal();
  (noPassword ? $("#delete-project-ok") : f.password).focus();
}
function syncDeleteProject() {
  const f = $("#delete-project");
  const what = [f.files.value === "delete" && "folder", f.github.checked && "GitHub repo"].filter(Boolean);
  setLabel($("#delete-project-ok"), "trash", what.length ? `Delete project and ${what.join(" and ")}` : "Delete project");
}
$("#delete-project").addEventListener("change", syncDeleteProject);
$("#delete-project-sheet").addEventListener("close", () => { $("#delete-project").password.value = ""; deleteTarget = null; });
$("#delete-project").addEventListener("submit", attempt(async (e) => {
  if (e.submitter?.value !== "ok") return;
  e.preventDefault();
  const f = e.target;
  const p = deleteTarget;
  if (!p || projectKey(p) !== projectKey(state.project)) {
    $("#delete-project-sheet").close();
    throw new Error("The project changed while this was open. Nothing was deleted.");
  }
  await busy($("#delete-project-ok"), async () => {
    try {
      const password = $("#delete-password-row").hidden ? "" : f.password.value;
      await api("DELETE", `/api/projects/${p.id}`, { password, delete_files: f.files.value === "delete", delete_github: !$("#delete-github-row").hidden && f.github.checked }, p.prefix);
    } catch (err) {
      if (!$("#delete-password-row").hidden) f.password.select();
      throw err;
    }
  });
  $("#delete-project-sheet").close();
  await loadProjects(); // moves on to another project
  toast(`${p.name} deleted`, { tone: "ok" });
}));

// Phones open the sidebar's projects, actions and status as a drawer from the
// top bar; on desktop the same button collapses the sidebar to its icons
// (app/menudrawer.js).
// While the phone drawer is open it is modal: everything behind the scrim
// (the top bar, main, the chat pane and the bottom nav's own buttons, which
// share #menu's parent) is inert. An open task panel keeps its own inert state:
// it makes the top bar, main and chat pane inert itself (and the whole .nav),
// so closing the drawer over it leaves those inert.
initMenuDrawer({
  background: () => [...[".topbar", "main", "#chat-pane"].map((s) => $(s)).filter(Boolean),
    ...$$(".nav > *").filter((el) => el.id !== "menu" && el.id !== "menu-scrim")],
  keepInert: (el) => !!state.detail && !el.closest(".nav"),
  // The project name opens the dropdown on desktop and the drawer on phones.
  onSync: () => $("#project-switch").setAttribute("aria-controls", desktop.matches ? "project-picker" : "menu"),
  onMenu: (open) => $("#project-switch").setAttribute("aria-expanded", String(open)),
});

// Desktop: drag the sidebar's right edge to resize it, like the chat pane. The
// width survives collapsing; CSS also caps it at 40vw so main stays usable.
const setSideWidth = resizeHandle($("#side-resize"), $(".sidebar"), {
  edge: "right",
  min: 180,
  max: 480,
  apply(w, save) {
    if (w) $(".app").style.setProperty("--side-w-set", `${w}px`);
    else $(".app").style.removeProperty("--side-w-set");
    if (save) store.set("dash.sideW", w || null);
  },
});
setSideWidth(Number(store.get("dash.sideW")) || null, false);
export function openProjects() {
  if (desktop.matches && sideCollapsed()) return setPicker(true);
  renderProjectList();
  setMenu(true);
  ($(".side-project[aria-current=true]") || $(".side-project"))?.focus();
}
// J/K: the next/previous project in sidebar order, wrapping around.
export function stepProject(d) {
  const list = uniqueProjects(sidebarOrder());
  if (!list.length) return;
  const i = list.findIndex((p) => projectKey(p) === projectKey(state.project));
  return selectProject(list[(((i + d) % list.length) + list.length) % list.length]);
}
// Desktop: the top bar's project name opens a dropdown of every project.
// Phones use the drawer instead.
export function setPicker(open) {
  const list = $("#project-picker");
  list.hidden = !open;
  $("#project-switch").setAttribute("aria-expanded", String(open));
  if (!open) return;
  const item = (p) => {
    const cur = !state.all && projectKey(state.project) === projectKey(p);
    const sub = projectSubtitle(p);
    return h("button", {
      type: "button", role: "menuitem", title: [p.name, sub, p.path].filter(Boolean).join("\n"), "aria-current": cur ? "true" : "false",
      "aria-label": [p.name, sub, baseBranch(p)].filter(Boolean).join(", "),
      onclick: attempt(async () => { setPicker(false); if (!cur) await selectProject(p); }),
    }, projectLabel(projectNameEl(p), sub, "picker-text"),
    runnerBadge(p) ? badgeEl(runnerBadge(p), "project-branch") : h("span", { class: "project-branch" }, baseBranch(p)));
  };
  const items = withHeadings(sidebarOrder(), (g) => h("div", { class: "side-machine", "data-group": g.key }, groupHead(g)), item);
  // All projects first: the board of every project's tasks.
  const allBtn = h("button", {
    type: "button", role: "menuitem", class: "picker-all", title: "Every project's tasks on one board", "aria-current": state.all ? "true" : "false",
    onclick: attempt(async () => { setPicker(false); if (!state.all) await selectAll(); }),
  }, h("span", { class: "project-name" }, ico("grid"), "All projects"));
  list.replaceChildren(...(state.projects.length ? [allBtn, ...items] : [h("div", { class: "machine-empty" }, "No projects yet")]),
    h("button", { type: "button", role: "menuitem", class: "picker-new", onclick: () => { setPicker(false); openNewProject(); } }, "+ Add project"));
  ($("button[aria-current=true]", list) || $("button", list))?.focus();
}
$("#project-switch").addEventListener("click", (e) => {
  if (!desktop.matches) return openProjects();
  e.stopPropagation();
  setPicker($("#project-picker").hidden);
});
dropdownList({ panel: $("#project-picker"), button: $("#project-switch"), close: () => setPicker(false), closeKeys: ["Escape", "q"] });
$("#menu-open").addEventListener("click", () => desktop.matches ? setSideCollapsed(!sideCollapsed()) : openProjects());
$("#menu-close").addEventListener("click", () => { setMenu(false); $("#menu-open").focus(); });
$("#menu-scrim").addEventListener("click", () => setMenu(false));
desktop.addEventListener("change", () => {
  // Crossing to a phone's width shows the closed drawer at once (style.css:
  // .menu-closing). This event comes on a frame after the new width's first
  // style, so it can come after the drawer was opened there: only crossing
  // to a desktop's width closes it (a desktop has no drawer to be open).
  if (desktop.matches) setMenu(false);
  $("#project-picker").hidden = true; renderProjectBranch();
});
$("#side-new-project").addEventListener("click", () => openNewProject());
$("#pm-settings").addEventListener("click", openSettings);
$("#pm-star").addEventListener("click", attempt(() => toggleStar()));
$("#pm-pause").addEventListener("click", attempt(toggleProjectPause));
// Project settings → General: the sheet is open for state.project, which cleanup cleans.
$("#settings-cleanup").addEventListener("click", attempt((e) => busy(e.currentTarget, cleanup, { label: "Cleaning up…" })));
$("#pm-delete").addEventListener("click", attempt(openDeleteProject));
// The account menu shows who is logged in, the org they work in and the
// others they can switch to.
loadMe().then(() => {
  // The org's people, for who created each task (none without an org).
  if (state.me?.org) loadPeople().catch(() => {});
  return loadBilling();
}).then(askToPay).catch(() => {});
loadRunners().catch(() => {});
$("#account-open").addEventListener("click", attempt(() => openAccount()));
$("#org-open").addEventListener("click", attempt(openOrgFromMenu)); // its billing badge opens Billing & usage
$("#runners-open").addEventListener("click", attempt(openRunners));
$("#settings-runners-manage").addEventListener("click", attempt(openRunners));
$("#token-create").addEventListener("click", attempt((e) => busy(e.currentTarget, createToken)));
$("#org-invite-send").addEventListener("click", attempt((e) => busy(e.currentTarget, sendInvite)));
$("#org-new").addEventListener("click", attempt(newOrg));
$("#org-require-2fa").addEventListener("change", attempt(setRequire2FA));
$("#org-name-save").addEventListener("click", attempt(setOrgName));
$("#org-name").addEventListener("keydown", (e) => { if (e.key === "Enter" && !e.isComposing) { e.preventDefault(); attempt(setOrgName)(); } });
$("#org-slug-save").addEventListener("click", attempt(renameOrg));
$("#org-slug").addEventListener("keydown", (e) => { if (e.key === "Enter" && !e.isComposing) { e.preventDefault(); attempt(renameOrg)(); } });
for (const menu of $$(".foot-menu")) wireFootMenu(menu);
$("#new-project").addEventListener("submit", (e) => {
  if (e.submitter?.value === "cancel") return;
  e.preventDefault();
  // With a plan open, a source picks the plan's repository.
  if (planner.open() && hubMode() !== "plan") planner.useRepo(planRepo());
  else if (hubMode() !== "plan") startAdd();
});
$(`#${SHEET}`).addEventListener("close", () => { if (!np.run) planner.closed(); });
