// ------------------------------------------------------------------ routes
// The app's URLs, as paths a person can read, copy and share. This module
// only turns a URL into a route and a route into a URL; router.js reads the
// app's state into a route and applies a route to the app. It imports
// nothing, so any module may use it as it loads.
//
// The scheme (the server serves the app at each path: internal/applink):
//
//   /                              no place named: the last view and project (localStorage)
//   /p/{project}/{view}            a project's page: board, goals, history, code (Code's
//                                  Files tab), shell (Code's Shell tab, at main), try (the
//                                  Shell tab at a commit) and preview (a web project's running
//                                  preview: the project's page when none runs, commitpreview.js);
//                                  /p/{project} is its board. Older links still open, at the
//                                  new place: files (code), run (shell), scans (the board with
//                                  the Scans sheet: ?sheet=scans), checklist and issues (the
//                                  board), deploys (History's old Deploys tab: its deploys on
//                                  Releases)
//   /p/{project}/tasks/{id}        a task, open (over the board, after a reload)
//   /p/{project}/goals/{id}        a goal, open on Goals
//   /p/{project}/history/{sha}     a commit, open on History
//   /p/{project}/deploys/{id}      a deploy, open over its project on the project's Releases
//   /p/{project}/issues/{id}       the draft task an issue became (from before issues
//                                  were drafts), open over the board
//   /planning                      Planning (the org's, not one project's)
//   /planning/cards/{id}           a Planning card, open
//   /needs                         Needs you: what waits on you, across projects
//   /needs/{id}                    an item of it, open (a request's id, else its task's)
//   /all                           the board of every project's tasks (allboard.js)
//   /all/tasks/{id}                a task, open over it
//   /releases                      Releases: every project's builds, releases and
//                                  deploys (releasesview.js), with the Projects filter
//   /releases/{project}            a project, open in its pane beside it
//   /releases/{project}/deploys/{id} a deploy, open over that pane
//   /p/{project}/releases          Releases of that one project
//   /p/{project}/releases/pipeline the project, open in its pane beside it
//
// Query parameters, on any of them:
//   board=<id>, project=<id>, tag=<tag> (any number), target=<target>, mine=1
//                                  Planning's board (left out: the default one) and
//                                  filters (/planning only)
//   sheet=settings|account|org|runners|scans, section=<key>
//                                  a sheet open over the page, at a section of its rail
//                                  (Project settings → Board: ?sheet=settings&section=board)
//   preview=max                    the live preview maximized (a task's, or a History
//                                  commit's while its preview runs)
//
// {project} is the project's id for a project of this Dash, and {id}@{computer}
// for one on another computer of a hub (only platform admins see those). Not
// the project's name, which can change, nor projectKey ("computer/id"), whose
// slash would need escaping.
//
// Older links, /?project=<id>&task=<id> (also goal=, issue=), still open.

// VIEWS are the app's views (state.view), as router.js and nav.js name them.
// Code's tabs are views files and run (and try); their paths are in
// VIEW_PATH where they differ.
export const VIEWS = ["board", "run", "try", "history", "goals", "files", "preview", "planning", "needs", "releases"];
// ACROSS are the views of no one project: their URLs name none.
export const ACROSS = ["planning", "needs"];
export const SHEETS = ["settings", "account", "org", "runners", "scans"];
const VIEW_PATH = { files: "code", run: "shell" };
const PATH_VIEW = { code: "files", shell: "run" };
const ITEMS = { tasks: "task", goals: "goal", history: "sha", issues: "issue", deploys: "deploy" };
const ITEM_VIEW = { task: "board", goal: "goals", sha: "history", issue: "board", deploy: "releases" };
// OLD_VIEWS are views Dash no longer has, and the view their links open
// (with a sheet over it, for scans; the project's deploys on Releases, for deploys).
const OLD_VIEWS = { checklist: { view: "board" }, issues: { view: "board" }, scans: { view: "board", sheet: "scans" }, deploys: { view: "releases", pipeline: true } };

const dec = (s) => { try { return decodeURIComponent(s); } catch { return null; } };
const enc = encodeURIComponent;

// projectSegment is project p's part of a path: its id, with @computer for
// another computer's project.
export function projectSegment(p) {
  if (!p) return "";
  return p.prefix ? `${enc(p.id)}@${enc(p.machine)}` : enc(p.id);
}

// parseProject splits a decoded {project} segment into { id, machine }.
function parseProject(s) {
  const at = s.lastIndexOf("@");
  return at > 0 ? { id: s.slice(0, at), machine: s.slice(at + 1) } : { id: s, machine: "" };
}

// findProject is the project a route's { id, machine } names in list.
export function findProject(list, ref) {
  if (!ref?.id) return null;
  return list.find((p) => p.id === ref.id && (ref.machine ? p.machine === ref.machine : !p.prefix)) ||
    (ref.machine ? null : list.find((p) => p.id === ref.id)) || null;
}

// parse turns a URL (a Location or URL) into a route:
//   { project: {id, machine} | null, all, view, task, goal, sha, issue, deploy, card, need,
//     relOne, relOpen, plBoard, plProject, plTags, plTarget, plMine, sheet, section, pvMax, named }
// all is the all-projects board (its project is null). relOne is Releases of
// one project (the route's), relOpen the project whose pane is open there
// (its id; with relOne, the route's project's), deploy a deploy open over it.
// named is false for a plain / (no place in it: the saved one applies). A
// path that isn't the app's parses as / with named false.
export function parse(loc) {
  const q = new URLSearchParams(loc.search);
  const r = { project: null, all: false, view: null, task: null, goal: null, sha: null, issue: null, deploy: null, card: null, need: null,
    relOne: false, relOpen: null, plBoard: "", plProject: null, plTags: [], plTarget: "", plMine: false, sheet: null, section: null, pvMax: false, named: false };
  const sheet = q.get("sheet");
  r.pvMax = q.get("preview") === "max";
  if (SHEETS.includes(sheet)) { r.sheet = sheet; r.section = q.get("section"); }
  const parts = loc.pathname.split("/").slice(1).map(dec);
  if (parts.some((s) => s === null)) return r;
  if (parts[0] === "planning" && (parts.length === 1 || (parts.length === 3 && parts[1] === "cards" && parts[2]))) {
    r.named = true;
    r.view = "planning";
    r.card = parts[2] || null;
    r.plBoard = q.get("board") || "";
    r.plProject = q.get("project") || "";
    r.plTags = q.getAll("tag").filter(Boolean);
    r.plTarget = q.get("target") || "";
    r.plMine = q.get("mine") === "1";
    return r;
  }
  if (parts[0] === "needs" && (parts.length === 1 || (parts.length === 2 && parts[1]))) {
    r.named = true;
    r.view = "needs";
    r.need = parts[1] || null;
    return r;
  }
  if (parts[0] === "releases" && (parts.length === 1 || (parts.length === 2 && parts[1]) || (parts.length === 4 && parts[1] && parts[2] === "deploys" && parts[3]))) {
    r.named = true;
    r.view = "releases";
    r.relOpen = parts[1] || null;
    r.deploy = parts[3] || null;
    return r;
  }
  if (parts[0] === "all" && (parts.length === 1 || (parts.length === 3 && parts[1] === "tasks" && parts[2]))) {
    r.named = true;
    r.all = true;
    r.view = "board";
    r.task = parts[2] || null;
    return r;
  }
  if (parts[0] === "p" && parts[1] && parts.length <= 4) {
    r.project = parseProject(parts[1]);
    r.named = true;
    if (parts.length === 2) r.view = "board";
    else if (parts[2] === "releases" && (parts.length === 3 || parts[3] === "pipeline")) {
      r.view = "releases";
      r.relOne = true;
      if (parts.length === 4) r.relOpen = r.project.id;
    }
    else if (parts.length === 3 && Object.hasOwn(PATH_VIEW, parts[2])) r.view = PATH_VIEW[parts[2]];
    else if (parts.length === 3 && VIEWS.includes(parts[2]) && !ACROSS.includes(parts[2])) r.view = parts[2];
    else if (parts.length === 3 && Object.hasOwn(OLD_VIEWS, parts[2])) {
      const old = OLD_VIEWS[parts[2]];
      r.view = old.view;
      if (old.sheet && !r.sheet) { r.sheet = old.sheet; r.section = null; }
      if (old.pipeline) { r.relOne = true; r.relOpen = r.project.id; r.relAt = "deploys"; }
    }
    else if (parts.length === 4 && ITEMS[parts[2]] && parts[3]) {
      const k = ITEMS[parts[2]];
      r[k] = parts[3];
      r.view = ITEM_VIEW[k];
      // A deploy opens over its project's pane.
      if (k === "deploy") { r.relOne = true; r.relOpen = r.project.id; }
    } else { r.project = null; r.named = false; }
    return r;
  }
  // An older link: /?project=<id>&task=<id> (goal=, issue=).
  if (loc.pathname === "/" && q.get("project")) {
    r.project = { id: q.get("project"), machine: "" };
    r.named = true;
    r.task = q.get("task");
    r.goal = !r.task && q.get("goal") || null;
    r.issue = !r.task && !r.goal && q.get("issue") || null;
    r.view = r.goal ? "goals" : "board";
  }
  return r;
}

// href is the URL (path and query) of route r, with p the project it is in
// (a project object; null for none).
export function href(r, p) {
  const q = new URLSearchParams();
  let path = "/";
  if (r.view === "planning") {
    path = "/planning" + (r.card ? `/cards/${enc(r.card)}` : "");
    if (r.plBoard) q.set("board", r.plBoard);
    if (r.plProject) q.set("project", r.plProject);
    for (const t of r.plTags || []) q.append("tag", t);
    if (r.plTarget) q.set("target", r.plTarget);
    if (r.plMine) q.set("mine", "1");
  } else if (r.view === "needs") {
    path = "/needs" + (r.need ? `/${enc(r.need)}` : "");
  } else if (r.view === "releases") {
    if (r.relOne && p) path = r.relOpen && r.deploy ? `/p/${projectSegment(p)}/deploys/${enc(r.deploy)}` : `/p/${projectSegment(p)}/releases${r.relOpen ? "/pipeline" : ""}`;
    else path = "/releases" + (r.relOpen ? `/${enc(r.relOpen)}${r.deploy ? `/deploys/${enc(r.deploy)}` : ""}` : "");
  } else if (r.all) {
    path = "/all" + (r.task ? `/tasks/${enc(r.task)}` : "");
  } else if (p) {
    const base = `/p/${projectSegment(p)}`;
    if (r.task) path = `${base}/tasks/${enc(r.task)}`;
    else if (r.goal) path = `${base}/goals/${enc(r.goal)}`;
    else if (r.sha) path = `${base}/history/${enc(r.sha)}`;
    else if (r.issue) path = `${base}/issues/${enc(r.issue)}`;
    else if (r.deploy) path = `${base}/deploys/${enc(r.deploy)}`;
    else path = `${base}/${VIEW_PATH[r.view] || r.view || "board"}`;
  }
  if (r.sheet) {
    q.set("sheet", r.sheet);
    if (r.section) q.set("section", r.section);
  }
  if (r.pvMax && (r.task || r.sha)) q.set("preview", "max");
  const query = q.toString(); // not q.size: newer than some browsers Dash runs in
  return path + (query ? `?${query}` : "");
}

// place is what of a URL Back steps between: the page and which kind of
// thing is open on it, the sheet and a maximized preview; not which task,
// goal, commit or card it is (stepping from one to the next replaces), nor
// filters or a sheet's section.
export function place(url) {
  const u = new URL(url, "http://x");
  const parts = u.pathname.split("/");
  const item = (parts[1] === "p" && parts.length === 5) || (parts[1] === "planning" && parts.length === 4) || (parts[1] === "needs" && parts.length === 3) ||
    (parts[1] === "all" && parts.length === 4) || (parts[1] === "releases" && (parts.length === 3 || parts.length === 5));
  return (item ? parts.slice(0, -1).join("/") + "/*" : u.pathname) + "?" + (u.searchParams.get("sheet") || "") + (u.searchParams.get("preview") === "max" ? "&max" : "");
}

// The URL the page was opened at, as a route: read before anything changes it.
export const initial = parse(location);

// changed tells the router (router.js) that what the page shows changed:
// mode "push" (Back returns from it), "replace" (a small change) or
// "close" (a pane or sheet closed). An event, so modules that Planning's
// own page (planning-page.js) shares need not load the app's router.
export function changed(mode = "push") {
  document.dispatchEvent(new CustomEvent("dash:route", { detail: mode }));
}

// linkTo is the full URL of route r in project p, to copy and share.
export const linkTo = (r, p = null) => location.origin + href(r, p);
