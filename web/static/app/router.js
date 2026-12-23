import { $ } from "./dom.js";
import { cp, state } from "./state.js";
import { fail, railOf, toast } from "./dialogs.js";
import { SHEETS, findProject, href, initial, parse, place } from "./routes.js";
import { showView } from "./nav.js";
import { selectAll, selectProject } from "./projects.js";
import { projectKey } from "./events.js";
import { closeDetail, openDetail } from "./detail.js";
import { closeGoal, gp, loadGoals, openGoal } from "./goals.js";
import { closeDeploy, dp, loadDeploys, openDeploy } from "./deploys.js";
import { closeCommit, selectCommit } from "./history.js";
import { previewMaxed, pv, setPreviewMax } from "./preview.js";
import { reopenCommitPreview } from "./commitpreview.js";
import { cardError, cardId, closeCard, openCard, planningFilters, setPlanningFilters } from "./planning.js";
import { openSettings } from "./settings.js";
import { openAccount } from "./accountsheet.js";
import { openOrg } from "./account.js";
import { openRunners } from "./runners.js";
import { openScans } from "./scans.js";
import { closeNeed, loadNeeds, openNeed } from "./needs.js";
import { closeReleaseRow, openReleaseRow, releaseOpen, releasesRoute, setReleasesScope } from "./releasesview.js";

// ------------------------------------------------------------------ router
// Keeps the address bar on what the page shows, so Back and Forward step
// through it and a copied URL opens the same place for someone else. The
// URLs themselves are in routes.js (the scheme is written down there).
//
// Modules say that something changed with routes.js's changed(mode), an
// event this listens to:
//   "push"     somewhere Back should return from: another view or project,
//              a task, goal, commit, card or sheet opened
//   "replace"  a small change: a filter, the board shown, a sheet's section
//   "close"    a pane or sheet closed: back to the entry under it if that is
//              where it was opened from (so Back won't open it again), else
//              the entry becomes the page without it
// Several in one turn make one entry; a push to the same place (another
// task while one is open: see place()) replaces. Back and Forward (popstate)
// apply the URL without pushing again.

// var: other modules can send changes before this one has run (they are
// ignored until start).
var rt;
function R() { return rt ??= { ready: false, starting: false, applying: 0, gen: 0, push: false, close: false, timer: 0 }; }

document.addEventListener("dash:route", (e) => {
  const s = R();
  // While a URL is being applied, the changes are its own (or the user's
  // in the meantime: settled when it is done, in apply).
  if (!s.ready || s.applying) return;
  if (e.detail === "push") s.push = true;
  else if (e.detail === "close") s.close = true;
  if (!s.timer) s.timer = setTimeout(flush);
});

// current is the route of what the page shows now.
function current() {
  const r = { view: state.view, all: state.all && !["planning", "needs", "releases"].includes(state.view), task: null, goal: null, sha: null, issue: null, deploy: null, card: null, need: null, relOne: false, relOpen: null, plBoard: "", plProject: "", plTags: [], plTarget: "", plMine: false, sheet: null, section: null, pvMax: false };
  if (state.view === "needs") {
    r.need = state.needs.open;
  } else if (state.view === "releases") {
    Object.assign(r, releasesRoute());
  } else if (state.view === "planning") {
    r.card = cardId();
    const f = planningFilters();
    r.plBoard = f.board;
    r.plProject = f.project;
    r.plTags = f.tags;
    r.plTarget = f.target;
    r.plMine = f.mine;
  } else {
    if (state.detail) r.task = state.detail;
    else if (state.view === "goals" && gp.open) r.goal = gp.open;
    else if (state.view === "history" && cp.sha) r.sha = cp.sha;
    r.pvMax = previewMaxed();
  }
  // The sheet on top, if several are open (Runners can open over Settings).
  for (const k of [...SHEETS].reverse()) {
    const d = $(`#${k}-sheet`);
    if (!d?.open) continue;
    r.sheet = k;
    r.section = k === "runners" ? null : railOf(d.id)?.current || null;
    break;
  }
  return r;
}

// hrefNow is the URL of what the page shows now.
export const hrefNow = () => href(current(), state.project);

function flush() {
  const s = R();
  const { push, close } = s;
  s.timer = 0;
  s.push = s.close = false;
  if (!s.ready || s.applying) return;
  const url = hrefNow();
  const here = location.pathname + location.search;
  if (url === here) return;
  const st = history.state;
  if (!push && close && st?.dash && st.back === url) { history.back(); return; }
  if (!push || place(url) === place(here)) history.replaceState(st ? { ...st, view: state.view } : st, "", url);
  else history.pushState({ dash: 1, back: here, view: state.view }, "", url);
}

// start applies the URL the page was opened at, once the first project list
// is in (projects.js), and from then on keeps the URL current. A plain /
// keeps the last view and project (localStorage) and shows their URL.
// moved says the user picked another project while the page loaded: the
// URL is out of date then, and applying it would switch back to its project.
export async function start({ moved = false } = {}) {
  const s = R();
  if (s.ready || s.starting) return;
  s.starting = true;
  const named = initial.named && !moved;
  const shut = { task: null, goal: null, sha: null, card: null, need: null, relOpen: null, deploy: null, sheet: null, section: null, pvMax: false };
  // A link to something open (a task, goal, commit, card, sheet): its page
  // without it goes under it, so Back (a phone's too) closes it in Dash.
  // Before it opens: a Back while it loads must not leave Dash.
  const p = initial.project ? findProject(state.projects, initial.project) : state.project;
  let pushed = false;
  if (named && (p || !initial.project)) {
    const under = href({ ...initial, ...shut }, p), url = href(initial, p);
    if (under !== url) {
      history.replaceState({ dash: 1 }, "", under);
      history.pushState({ dash: 1, back: under }, "", url);
      pushed = true;
    }
  }
  try {
    if (named) await apply(initial, { startup: true });
    // A plain / with a sheet (an MCP server's sign-in comes back to
    // /?sheet=account&section=mcp): the saved place, with the sheet over it.
    else if (initial.sheet && !moved) await openSheet(initial.sheet, initial.section);
  } catch (e) {
    fail(e);
  } finally {
    s.ready = true;
  }
  // Back (or Forward) while the link opened: show where that went.
  if (s.popped) { s.popped = false; const r = parse(location); if (r.named) await apply(r).catch(fail); return; }
  const url = hrefNow();
  const under = href({ ...current(), ...shut }, state.project);
  if (pushed) {
    // Its URL as the page has it now (what couldn't open drops out).
    if (url === history.state?.back) history.back();
    else history.replaceState(history.state, "", url);
  } else if (under !== url) {
    history.replaceState({ dash: 1 }, "", under);
    history.pushState({ dash: 1, back: under }, "", url);
  } else history.replaceState({ dash: 1 }, "", url);
}

window.addEventListener("popstate", () => {
  const s = R();
  if (!s.ready) { s.popped = s.starting; return; }
  const r = parse(location);
  // A task's URL doesn't name the view it was open over: its entry keeps it.
  if (r.named) apply(r, { taskView: history.state?.view, pop: true }).catch(fail);
});

// go opens url (a link into the app, as a notification's) in this page,
// as a new entry.
export async function go(url) {
  const r = parse(new URL(url, location.origin));
  if (!r.named) return;
  if (!await apply(r, { settle: false })) return; // another route took over
  const s = R();
  s.push = true;
  flush();
}

const SHEET_ID = (k) => `${k}-sheet`;

// apply makes the page show route r, without adding history entries:
// the URL is already r (Back, Forward), or the caller writes it (settle false).
// taskView is the view a task was open over (Back, Forward), if known; pop
// says it is Back or Forward.
// A newer apply (Back twice while the first still loads) takes over: the
// older one stops at its next step and answers false.
async function apply(r, { startup = false, settle = !startup, taskView = null, pop = false } = {}) {
  const s = R();
  const gen = ++s.gen, stale = () => gen !== s.gen;
  s.applying++;
  const missing = [];
  try {
    if (r.all) {
      if (!state.all) {
        for (const k of SHEETS) {
          const d = $(`#${SHEET_ID(k)}`);
          if (d?.open && (k !== r.sheet || k === "settings" || k === "scans")) d.close();
        }
        await selectAll({ show: false });
        if (stale()) return false;
      }
    } else if (r.project) {
      const p = findProject(state.projects, r.project);
      if (!p) {
        toast("That project isn't on this dashboard, or you can't see it.", { tone: "error" });
        if (r.view !== "planning") r = { ...r, view: startup ? state.view : r.view, task: null, goal: null, sha: null, issue: null, deploy: null, sheet: null };
      } else if (projectKey(p) !== projectKey(state.project) || state.all) {
        // Sheets close before the switch: what the last project's settings
        // still had to save goes to it (settings.js), not to p. A project's
        // sheet the route names opens again below, for p.
        for (const k of SHEETS) {
          const d = $(`#${SHEET_ID(k)}`);
          if (d?.open && (k !== r.sheet || k === "settings" || k === "scans")) d.close();
        }
        await selectProject(p);
        if (stale()) return false;
      }
    }
    for (const k of SHEETS) {
      const d = $(`#${SHEET_ID(k)}`);
      if (d?.open && k !== r.sheet) d.close();
    }
    // A task opens over the view it was opened on (Back and Forward return
    // to that one); a link to one, over the board.
    let view = r.view;
    if (r.task && !startup && taskView && taskView !== "planning") view = taskView;
    else if (r.task && !startup && state.view !== "planning") view = state.view;
    if (view && view !== state.view) showView(view, { now: true });
    if (view === "releases") setReleasesScope(r.relOne);
    if (view === "planning") setPlanningFilters(r.plProject || "", r.plTags || [], r.plTarget || "", !!r.plMine, r.plBoard || "");

    // What r doesn't name closes, except at startup: nothing is left over from
    // another place then, so what is open the user opened while the page
    // loaded. It stays, and start() writes its URL.
    if (r.task) {
      if (state.detail !== r.task) {
        if (state.todos.has(r.task)) { await openDetail(r.task); if (stale()) return false; }
        else { closeDetail(); missing.push("task"); }
      }
    } else if (!startup && state.detail) closeDetail();

    if (r.goal) {
      if (gp.open !== r.goal) {
        if (!state.goals.has(r.goal)) await loadGoals().catch(() => {});
        if (stale()) return false;
        if (state.goals.has(r.goal)) { await openGoal(r.goal); if (stale()) return false; }
        else missing.push("goal");
      }
    } else if (!startup && gp.open) closeGoal();

    if (r.sha) {
      if (cp.sha !== r.sha) {
        await selectCommit(r.sha);
        if (stale()) return false;
        if (cp.error) { closeCommit(); missing.push("commit"); }
      }
    } else if (!startup && cp.sha) closeCommit();

    // An old link to an issue opens the task it became, if there is one;
    // else the board.
    if (r.issue) {
      const t = [...state.todos.values()].find((x) => x.id === r.issue || x.finding?.legacy_ids?.includes(r.issue));
      if (t && state.detail !== t.id) { await openDetail(t.id); if (stale()) return false; }
    }

    if (r.need) {
      if (state.needs.open !== r.need) {
        if (!state.needs.loaded) await loadNeeds().catch(() => {});
        if (stale()) return false;
        const opened = await openNeed(r.need);
        if (stale()) return false;
        if (!opened) { closeNeed(); missing.push("item"); }
      }
    } else if (!startup && state.needs.open) closeNeed();

    if (r.relOpen) {
      if (releaseOpen() !== r.relOpen) {
        const opened = await openReleaseRow(r.relOpen, { at: r.relAt || "" });
        if (stale()) return false;
        // One project's page says why it has none (nothing to release).
        if (!opened) { closeReleaseRow(); if (!r.relOne) missing.push("project"); }
      }
    } else if (!startup && releaseOpen()) closeReleaseRow();

    // A deploy opens over its project's pane (deploys.js reads them for it).
    if (r.deploy && releaseOpen()) {
      if (dp.open !== r.deploy) {
        if (!dp.loaded) await loadDeploys(dp.project).catch(() => {});
        if (stale()) return false;
        if (dp.list.some((d) => d.id === r.deploy)) { await openDeploy(r.deploy); if (stale()) return false; }
        else missing.push("deploy");
      }
    } else if (!startup && dp.open) closeDeploy();

    if (r.card) {
      if (cardId() !== r.card) {
        await openCard(r.card);
        if (stale()) return false;
        if (cardError()) { closeCard(); missing.push("card"); }
      }
    } else if (!startup && cardId()) closeCard();

    // A maximized preview: kept as the choice, for the pane when it opens (a
    // task's opens on its own beside it, once its preview is known; a
    // commit's again while it runs). Back from it restores the pane.
    if (r.pvMax) {
      if (r.sha && !pv.commit) { await reopenCommitPreview(r.sha); if (stale()) return false; }
      setPreviewMax(true);
    } else if (pop && previewMaxed()) setPreviewMax(false);

    if (r.sheet) { await openSheet(r.sheet, r.section); if (stale()) return false; }
  } finally {
    s.applying--;
  }
  if (missing.length) toast(`That ${missing[0]} isn't here any more, or you can't see it.`, { tone: "error" });
  if (!settle || s.applying) return true; // start() and go() write the URL
  // What couldn't open drops out of the URL; something closed while it
  // loaded (Esc on a card still coming in) goes back, as a close does.
  const url = hrefNow();
  if (url === location.pathname + location.search) return true;
  if (!missing.length && history.state?.dash && history.state.back === url) history.back();
  else history.replaceState(history.state, "", url);
  return true;
}

// Sections that moved from Account to the Organization sheet (the wall view,
// Claude status). Sections merged into another in the same sheet are named in
// its rail entry's data-rail-also (dialogs.js), so their old links work too.
const ORG_MOVED = { wall: "wall", claudestatus: "claudestatus" };

// openSheet opens sheet k (one of SHEETS) at its section, if it names one.
async function openSheet(k, section) {
  const d = $(`#${SHEET_ID(k)}`);
  try {
    if (k === "settings") {
      if (!state.project) return;
      if (!d.open) openSettings();
      if (section) railOf(d.id)?.show(section);
    } else if (k === "account" && ORG_MOVED[section]) {
      // Moved to Organization: an old link opens it there.
      await openOrg();
      railOf("org-sheet")?.show(ORG_MOVED[section]);
    } else if (k === "account") {
      if (!d.open || (section && railOf(d.id)?.current !== railOf(d.id)?.key(section))) await openAccount(section || undefined);
    } else if (k === "org") {
      if (!d.open) await openOrg();
      if (section) railOf(d.id)?.show(section);
    } else if (k === "runners") {
      if (!d.open) await openRunners(section || undefined);
    } else if (k === "scans") {
      if (!d.open || section) await openScans(section || undefined);
    }
  } catch (e) {
    fail(e);
  }
}

// The sheets the URL names: opening one is a step Back returns from,
// another section in it is not, closing it goes back.
for (const k of SHEETS) {
  const d = $(`#${SHEET_ID(k)}`);
  if (!d) continue;
  // Not when it was opened again before the close event came (it comes a moment after close()).
  d.addEventListener("close", () => { if (!d.open) document.dispatchEvent(new CustomEvent("dash:route", { detail: "close" })); });
  d.addEventListener("railchange", () => document.dispatchEvent(new CustomEvent("dash:route", { detail: "replace" })));
}
