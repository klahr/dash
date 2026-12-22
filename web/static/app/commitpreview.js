import { isHash, shortSHA } from "../commitnav.js";
import { $, fill, h, ib } from "./dom.js";
import { api } from "./api.js";
import * as store from "./store.js";
import { ask, attempt, fail, toast } from "./dialogs.js";
import { cp, hist, state, tryState } from "./state.js";
import { hidePreview, paneClosed, paneIn, pv, renderLog, renderPreview, setCommitSource } from "./preview.js";
import { chooseRunner, configureRun, loadTry, rememberRunner, renderTryButton, runLatestPreview, runRunnerName } from "./try.js";
import { latestCommit, loadGraph, selectCommit } from "./history.js";
import { endDraw, previewRow } from "./drawmode.js";
import { href } from "./routes.js";
import { byTime } from "../time.js";
import { sentence } from "../textcase.js"; // the server's reasons start in lower case, for joining to its error
import { keepLiveEdits } from "./liveedit.js";
import { projectView, showView } from "./nav.js";
import { onReturn, retryDelay } from "./livesocket.js";

// ------------------------------------------------------------------ commit preview
// History's Preview: a web project's app as it was at a commit of the default
// branch. It is the project's Try session with kind "web" (api/try.go): the
// commit checked out in a throwaway worktree on a runner, its setup command
// and start server command run there, served through the preview proxy at
// <project>--<runner>.<preview domain>. One per project (it replaces a Try
// terminal or a preview at another commit, after asking), stopped after 30
// minutes without traffic, its worktree removed when it stops.
//
// The pane is the task preview's (preview.js), moved into the commit pane while
// it shows a commit. Try sessions send no events: while it starts it is looked
// at every 1.5 seconds, with its log, so a slow first install shows progress.
//
// A web project's header Run is the same preview, of the latest commit of the
// default branch (previewOnRunner, from try.js), in a window of its own
// (#run-preview) over the Preview page (the nav's Preview, view "preview",
// /p/{project}/preview): History and its diff aren't opened. Another page
// hides the window, and Preview brings it back as it was (the same path, on the
// same runner): hiding never stops the server, only Terminate (this Stop)
// does. The nav always shows Preview for an open project, with a dot while
// its preview starts, runs or crashed, whether Run started it or History's
// commit pane did: it is one session per project. With none running, the
// page says what can run (renderPreviewPage). When a newer
// commit lands on that branch (History's graph redraws on merges and fetches),
// its bar offers New commit abc1234 · Update: the same Run, on the same runner.
// Only when pressed: a checkout and setup take a while, and would wipe the
// page or a drawing in progress.

// changed tells the commit pane (history.js) to redraw its Preview button,
// the Run's window its head, and the header's Run (try.js) to follow the session.
const changed = () => { document.dispatchEvent(new Event("dash:commitpreview")); renderWindowHead(); renderTryButton(); };

// follows is the commit a Run started (the latest, then): "" for a picked one.
// alone: the pane is the Run's window (#run-preview), not History's commit pane.
// kept: the page the preview showed when it was hidden ({ pid, sha, path }),
// for when it shows again. before: the page Preview was opened from.
// fails: checks in a row that failed (poll waits longer after each).
const cpv = { pid: null, sha: "", short: "", runner: "", checkingOut: false, timer: 0, seq: 0, fails: 0, follows: "", alone: false, kept: null, before: "" };
// pg is the Preview page's, with nothing running (renderPreviewPage). tried:
// the project whose Try state the page asked for (once per visit: a failure
// shows Try again). graph: the project History's graph was loaded for here,
// for the latest commit's subject.
const pg = { tried: null, error: "", graph: null };
const warnKey = (pid) => `dash.commitPreview.warned.${pid}`;

// The web session, if the project's Try session is one.
// (tryState is the open project's: it starts afresh on another project.)
const webSession = () => (tryState.pid === state.project?.id && tryState.session?.kind === "web" ? tryState.session : null);

// commitPreviewWhy says why History can't preview commits of p ("" when it
// can, null when it shouldn't offer it at all: no runner works on the project).
export function commitPreviewWhy(p = state.project) {
  if (!p || p.prefix) return null;
  if (p.preview_kind === "terminal") return null; // a CLI project: Try at this commit
  if (tryState.pid === p.id && tryState.loaded && !tryState.candidates.length) return null;
  if (!p.run_command) return "Set a start server command in Project settings → Commands to preview commits.";
  if (p.commit_previews === false) return "Commit previews are off in Project settings → Commands.";
  if (tryState.pid === p.id && tryState.loaded && !tryState.runners.length) return tryState.disabled || "No runner can run this project.";
  if (tryState.pid === p.id && tryState.loaded && tryState.webDisabled) return sentence(tryState.webDisabled);
  return "";
}

// runPreviewWhy says why a web project's Run can't preview its latest commit
// ("" when it can): History's reasons, and no runner working on it at all.
export function runPreviewWhy(p = state.project) {
  const why = commitPreviewWhy(p);
  if (why !== null) return why;
  return tryState.pid === p?.id && tryState.loaded ? tryState.disabled || "No runner works on this project." : "";
}

// The preview as the pane shows it (preview.js's shape), when the session is
// at the commit the pane is for.
function preview() {
  const s = webSession();
  if (!s || s.commit !== cpv.sha) return null;
  return { ...s, todo_id: "", prefix: "", local_url: "" };
}

function paneState() {
  const s = webSession();
  const other = s && s.commit !== cpv.sha && s.state !== "crashed" ? shortSHA(s.commit) : "";
  return { preview: preview(), checkingOut: cpv.checkingOut, short: cpv.short, runner: cpv.runner || s?.runner || "", other, why: commitPreviewWhy() || "", newer: newerCommit() };
}

// newerCommit is the newest commit of the default branch when the pane shows
// a preview Run started and the branch has moved on since ("" otherwise).
// The graph must know the running commit: one the runner fetched past the
// graph would make the graph's newest an older one.
export function newerCommit() {
  const p = state.project, s = webSession();
  if (!p || !pv.commit || cpv.pid !== p.id || cpv.checkingOut || !cpv.follows) return "";
  if (pv.commit.sha !== cpv.follows || s?.commit !== cpv.follows || !hist.byHash?.has(cpv.follows)) return "";
  const newest = latestCommit();
  return newest && newest !== cpv.follows && isLatest(p, newest) ? newest : "";
}

// graphChanged is History's graph redrawn (a merge, a fetch, Refresh): the
// bar's New commit · Update may come, or name a newer commit.
export function graphChanged() {
  if (pv.commit) renderPreview();
  else renderPreviewPage(); // the Preview page names the latest commit
}

// updateCommitPreview is that button: Run again, on the runner the preview
// runs on, at the width the pane has (no warning: it is today's code).
export async function updateCommitPreview() {
  const p = state.project, sha = newerCommit(), runner = webSession()?.runner_id;
  if (!p || !sha || !runner) return;
  if (await keepLiveEdits(`Updating to ${shortSHA(sha)}`) === false) return;
  const alone = cpv.alone;
  open(p, sha, shortSHA(sha), { alone });
  if (!alone) selectCommit(sha).catch(fail);
  await start(p, runner, "", true);
}

// showCommitPreview opens the pane on the commit (sha, short), starting its
// preview unless it runs at that commit already.
export async function showCommitPreview({ sha, short }, anchor) {
  const p = state.project;
  if (!p) return;
  const why = commitPreviewWhy(p);
  if (why) throw new Error(why);
  await loadTry({ any: true });
  if (state.project?.id !== p.id) return;
  if (commitPreviewWhy(p)) throw new Error(commitPreviewWhy(p));
  open(p, sha, short);
  const s = webSession();
  if (s && s.commit === sha && s.state !== "crashed") { poll(); return; }
  await startCommitPreview(anchor);
}

// open shows the pane for commit sha: in History's commit pane, or alone in
// the Run's window (#run-preview), which leaves the page as it is.
function open(p, sha, short, { alone = false } = {}) {
  // Registered here, not when this module loads: preview.js may not have run
  // yet then (the modules import each other).
  setCommitSource({ preview, state: paneState, start: () => startCommitPreview(), update: updateCommitPreview, stop: stopCommitPreview, close: hideCommitPreview });
  if (pv.todo) hidePreview();
  endDraw(); // a picture of another commit
  Object.assign(cpv, { pid: p.id, sha, short: short || shortSHA(sha), alone });
  pv.commit = { pid: p.id, sha };
  pv.log = "";
  pv.logLost = false;
  // Back to the page it showed when it was hidden.
  const k = cpv.kept;
  pv.path = k?.pid === p.id && (!sha || !k.sha || k.sha === sha) ? k.path : "/";
  $("#pv-path").value = pv.path;
  const win = $("#run-preview");
  if (alone) {
    $("#commit-detail").classList.remove("previewing");
    paneIn(win);
    win.hidden = false;
  } else {
    win.hidden = true;
    paneIn($("#commit-detail"));
    $("#commit-detail").classList.add("previewing");
  }
  renderPreview();
  changed();
}

// renderWindowHead names what the Run's window shows: the commit, its subject
// and the runner it runs on.
function renderWindowHead() {
  if (!cpv.alone || !pv.commit) return;
  const s = webSession(), at = s && s.commit === cpv.sha ? s : null;
  const branch = state.project?.default_branch || "main";
  $("#rp-title").textContent = cpv.follows || !cpv.sha ? `Preview of ${branch}` : `Preview of ${cpv.short}`;
  const runner = cpv.runner || at?.runner || "";
  $("#rp-meta").textContent = [cpv.sha ? shortSHA(cpv.sha) : "", at?.subject || "", runner ? `on ${runner}` : ""].filter(Boolean).join(" · ");
}

// warned says whether the user knows an old commit shares the runner's state:
// it asks the first time, per project and browser.
async function warned(p) {
  if (store.flag(warnKey(p.id))) return true;
  const ok = await ask({
    title: "Preview an old commit?",
    body: "The commit runs in a throwaway worktree on a runner, but not in a sandbox: it shares that runner's dev database, services and the files copied into worktrees (such as .env). " +
      "Old code may run old migrations or write data in an old format there. Turn commit previews off in Project settings → Commands if that would hurt.",
    ok: "Preview it",
  });
  if (ok) store.setFlag(warnKey(p.id), true);
  return ok;
}

// isLatest says whether sha is the newest commit of p's default branch, as
// History's graph has it (today's code: no warning about old commits).
const isLatest = (p, sha) => !!sha && hist.branch === (p.default_branch || "main") && sha === latestCommit();

// previewOnRunner is a web project's Run (ref "": the latest commit of the
// default branch, as the runner fetches it) and its ▾ → Pick a commit… (any
// ref): it starts the preview on runner and shows it in the Run's window,
// over the page, which stays as it is (no History, no diff). Until the runner
// says which commit it checked out, the window names the ref.
export async function previewOnRunner(ref, runner) {
  const p = state.project;
  if (!p) return;
  const why = runPreviewWhy(p);
  if (why) throw new Error(why);
  const branch = p.default_branch || "main";
  const run = !ref || ref === branch || ref === `origin/${branch}`;
  const hash = isHash(ref) ?ref.toLowerCase() : "";
  // The latest commit is today's code: no warning. Another ref (a tag, an old
  // commit) may name an old one, so it warns.
  const tip = hist.branch === branch ? latestCommit() : "";
  if (!run && !(hash && tip?.startsWith(hash)) && !await warned(p)) return;
  if (state.project?.id !== p.id) return;
  if (webSession() && await keepLiveEdits("Starting a new preview") === false) return;
  cpv.kept = null; // a new preview starts at its home page
  open(p, hash.length === 40 ? hash : "", !ref ? `the latest ${branch}` : hash ? shortSHA(hash) : ref, { alone: true });
  showView("preview"); // after open: the window shows over the page
  if (run) loadGraph().catch(() => {}); // the graph says when a newer commit lands: New commit · Update
  await start(p, runner, ref, run);
}

// startCommitPreview starts the open commit's preview: after the first-time
// warning about shared state, and asking before it replaces another session.
export async function startCommitPreview(anchor = $("#pv-status")) {
  const p = state.project;
  if (!p || !pv.commit) return;
  if (!isLatest(p, cpv.sha) && !await warned(p)) return closeCommitPreview();
  const s = tryState.session;
  const kept = s && s.commit !== cpv.sha && s.kind === "web" ? await keepLiveEdits(`Previewing ${cpv.short}`) : null;
  if (kept === false) return renderPreview();
  if (kept === null && s && s.commit !== cpv.sha && s.state === "live" &&
    !await ask({ title: `Preview ${cpv.short} instead?`, body: `${s.kind === "web" ? "A preview" : "A Try terminal"} runs at ${shortSHA(s.commit)} on ${s.runner}. One runs per project: it stops, and its worktree is removed.`, ok: "Replace it" })) {
    return renderPreview();
  }
  // Start again on a preview Run started (it crashed, say) keeps it Run's.
  const run = !!cpv.follows && cpv.follows === cpv.sha;
  await chooseRunner(anchor, (runner) => start(p, runner, cpv.sha, run));
}

// start starts the preview at ref (the open commit's, by default) on runner;
// run says it is the default branch's latest commit, to follow (cpv.follows).
// While it checks out, the header's Run is Terminate (tryState.starting); one
// pressed then stops it once it has started.
async function start(p, runner, ref = cpv.sha, run = false) {
  const sha = cpv.sha;
  cpv.follows = "";
  rememberRunner(p.id, runner);
  cpv.runner = tryState.runners.find((r) => r.id === runner)?.name || "";
  cpv.checkingOut = true;
  tryState.starting = `${cpv.short} on ${cpv.runner || "a runner"}`;
  pv.log = "";
  renderLog();
  renderPreview();
  changed();
  let ok = false;
  try {
    const s = await api("POST", `/api/projects/${p.id}/try`, { runner, ref, kind: "web" });
    if (state.project?.id !== p.id) return;
    tryState.session = s;
    tryState.runner = s.runner_id;
    cpv.fails = 0;
    ok = true;
    if (run) cpv.follows = s.commit;
    // Run and a picked ref: the pane moves to the commit the runner checked out.
    if (pv.commit && cpv.sha === sha && s.commit !== sha) {
      Object.assign(cpv, { sha: s.commit, short: shortSHA(s.commit) });
      pv.commit.sha = s.commit;
      if (!cpv.alone) selectCommit(s.commit).catch(fail);
    }
  } finally {
    tryState.starting = "";
    if (!ok) tryState.stopAsked = false;
    if (cpv.sha === sha || ok) cpv.checkingOut = false;
    if (pv.commit) renderPreview();
    changed();
  }
  if (tryState.stopAsked && state.project?.id === p.id) return stopCommitPreview();
  poll();
}

// poll looks at the session and its log: often while it starts, now and
// then while it runs (it may crash, or stop as idle), not once it's gone.
// Not while the page is hidden: it looks again when the page shows.
// A hidden preview is looked at too, more slowly, so the nav's Preview follows it.
// Only the server's "no session" (404) means it stopped: a check that fails
// otherwise (a tunnel timeout, a 5xx) keeps the session and tries again later.
function poll() {
  clearTimeout(cpv.timer);
  if (document.hidden || !cpv.pid || cpv.pid !== state.project?.id || (!pv.commit && !runState())) return;
  const n = ++cpv.seq, pid = cpv.pid;
  const again = () => {
    if (n !== cpv.seq || pid !== state.project?.id) return;
    const st = webSession()?.state, shown = !!pv.commit;
    const wait = (ms) => { cpv.timer = setTimeout(poll, retryDelay(ms, 60000, cpv.fails)); };
    if (st === "starting") wait(shown ? 1500 : 4000);
    else if (st === "live") wait(shown ? 10000 : 20000);
  };
  api("GET", `/api/projects/${pid}/try/log?lines=200`).then((out) => {
    if (n !== cpv.seq || tryState.pid !== pid) return;
    cpv.fails = 0;
    const was = tryState.session;
    tryState.session = out.session;
    if (pv.commit && out.session?.commit === cpv.sha) { pv.log = out.text || ""; renderLog(); }
    if (was?.state === "live" && out.session?.state === "crashed" && pv.commit) $("#pv-log").open = true;
  }, (err) => {
    if (n !== cpv.seq || tryState.pid !== pid) return;
    if (err.status === 404) { cpv.fails = 0; tryState.session = null; } // not running (any more)
    else cpv.fails++;
  }).finally(() => {
    if (n !== cpv.seq) return;
    if (pv.commit) renderPreview();
    changed();
    again();
  });
}

// stopCommitPreview stops the preview: the pane's Stop, and the header's Terminate.
export async function stopCommitPreview() {
  const p = state.project;
  if (!p) return;
  if (await keepLiveEdits("Stopping the preview") === false) return;
  tryState.stopAsked = false;
  // A check already asked would put the stopped session back on screen.
  cpv.seq++;
  clearTimeout(cpv.timer);
  try {
    await api("DELETE", `/api/projects/${p.id}/try`);
  } catch (err) {
    poll(); // still running, as far as this page knows: keep following it
    throw err;
  }
  tryState.session = null;
  cpv.follows = "";
  cpv.kept = null;
  cpv.seq++; // and one asked while it stopped
  clearTimeout(cpv.timer);
  if (pv.commit) renderPreview();
  changed();
  toast("Preview stopped", { icon: "stop" });
  // Stopped from its window: the window closes, and the Preview page says what can run.
  if (state.project?.id === p.id && runWindowOpen() && state.view === "preview") closeCommitPreview();
}

// showRunningPreview opens the running preview on the Preview page (the
// nav's Preview, gw, the header's "abc1234 on laptop" beside Terminate, and
// Run while it runs). One open in History's commit pane moves there.
export function showRunningPreview() {
  if (!state.project || !runState()) return;
  showView("preview");
}

// showWindow shows the preview of p in the Run's window, as it was hidden.
function showWindow(p) {
  if (pv.commit && cpv.alone) return;
  if (pv.commit) closeCommitPreview(); // History's commit pane's: it moves
  const s = webSession();
  if (s) open(p, s.commit, shortSHA(s.commit), { alone: true });
  else open(p, cpv.sha, cpv.short, { alone: true }); // still checking out
  poll();
}

// ---- Preview: the nav's way back to the running preview
// runState is the open project's web preview as the nav's Preview shows it:
// "starting" (checking out too), "live" or "crashed"; "" when none runs (or
// a CLI project's: it has Code → Shell).
function runState() {
  const p = state.project;
  if (!p || p.prefix || p.preview_kind === "terminal" || !p.run_command) return "";
  if (cpv.checkingOut && cpv.pid === p.id) return "starting";
  const st = webSession()?.state;
  return ["starting", "live", "crashed"].includes(st) ? st : "";
}

const RUN_LABEL = { starting: "starting", live: "live", crashed: "crashed" };

// renderPreviewNav shows the nav's Preview whenever a project is open, and on
// the all-projects board as History and Code are there (it opens a project
// first: nav.js's applyView), its dot in the run's state while a preview
// starts, runs or crashed, and keeps the page on what runs (syncPreviewView).
// try.js's renderTryButton calls it on every change.
export function renderPreviewNav() {
  const b = $("#nav-preview"), st = runState();
  b.hidden = !state.project && !state.all;
  const dot = $("#nav-preview-dot");
  dot.className = `pv-dot nav-pv-dot ${st}`;
  dot.hidden = !st;
  b.title = st ? `Preview: the running preview, ${RUN_LABEL[st]} (gw)` : "Preview (gw)";
  b.setAttribute("aria-label", st ? `Preview, ${RUN_LABEL[st]}` : "Preview");
  syncPreviewView();
}

// syncPreviewView keeps the Preview page on what runs: the window while a
// preview runs, else the page's own content (renderPreviewPage).
function syncPreviewView() {
  if (state.view !== "preview" || runWindowOpen()) return;
  const p = state.project;
  if (p && runState()) return showWindow(p);
  renderPreviewPage();
}

// enterPreview is the Preview page opened (nav.js), from page prev.
export function enterPreview(prev) {
  if (prev && prev !== "preview") cpv.before = prev;
  pg.tried = null; // a failed look at the runners is tried again
  renderPreviewNav();
}

// leavePreview goes back to the page Preview was opened from (or the
// project's page). At once (no transition): the page leaving hides the
// window (nav.js), and a caller may count on that.
function leavePreview() {
  if (state.view !== "preview") return;
  const to = cpv.before && cpv.before !== "preview" && cpv.before !== "try" ? cpv.before : projectView(state.project) || "board";
  showView(to, { now: true });
}

// ---- the Preview page with nothing running
// What the project can preview, and how: Run preview (the header's ▶ Run) with
// the commit and runner it would use, why it can't, a CLI project's way to
// Code → Shell, and the project's running task previews.
// (pg, its state, is declared with cpv, at the top.)

function ensureTry(p) {
  if ((tryState.pid === p.id && tryState.loaded) || pg.tried === p.id) return;
  pg.tried = p.id;
  pg.error = "";
  loadTry({ any: true }).catch((e) => { if (state.project?.id === p.id) pg.error = e?.message || "Couldn't load the project's runners."; })
    .finally(() => { if (state.project?.id === p.id) renderPreviewPage(); });
}

// latestShown is the default branch's newest commit as History's graph has
// it (null until the graph is in: it loads it once per project).
function latestShown(p) {
  const key = `${p.machine || ""}/${p.id}`;
  if (pg.graph !== key) {
    pg.graph = key;
    loadGraph().catch(() => {}).finally(() => { if (state.project?.id === p.id) renderPreviewPage(); });
    return null;
  }
  return hist.branch === (p.default_branch || "main") ? hist.byHash.get(latestCommit()) || null : null;
}

// settingsBtn opens Project settings → Commands, where the start server
// command and commit previews are set.
const settingsBtn = () => ib({ class: "btn", type: "button", onclick: attempt(configureRun) }, "settings", "Open Project settings → Commands");

function renderPreviewPage() {
  if (state.view !== "preview") return;
  const box = $("#preview-empty"), p = state.project;
  const title = (s) => h("p", { class: "empty-title" }, s);
  if (!p) return box.replaceChildren(title("No project"), h("p", {}, "Pick a project to preview it."));
  const web = p.preview_kind !== "terminal";
  const tasks = [...state.previews.values()].filter((x) => x.project_id === p.id && x.machine === p.machine)
    .sort((a, b) => byTime(b.started_at, a.started_at));
  const list = tasks.length ? [h("p", { class: "pv-empty-head" }, "Task previews"), h("div", { class: "pv-list" }, ...tasks.map((x) => previewRow(x)))] : [];
  const hint = h("p", { class: "hint pv-empty-hint" }, "Press ", h("kbd", {}, "gw"), " to come back here. ",
    web ? "A preview stops after 30 minutes without traffic." : "A Try terminal stops after 30 minutes without typing.");
  const show = (...kids) => fill(box, ...kids, ...list, hint);

  if (p.prefix) return show(title("No preview running"), h("p", {}, "Previews of commits are for this Dash's projects. Run in the header starts the start server command in the project's checkout."));
  if (!web) {
    return show(title("Previews run in a terminal"),
      h("p", {}, `${p.name || "This project"} is a CLI project: Run tries the latest ${p.default_branch || "main"} in a terminal on a runner, on Code → Shell.`),
      h("a", { class: "btn", href: href({ view: "run" }, p), onclick: (e) => { if (e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return; e.preventDefault(); showView("run"); } }, "Open Code → Shell"));
  }
  const why = runPreviewWhy(p);
  if (why) {
    const fix = !p.run_command || p.commit_previews === false;
    return show(title("Can't run a preview"), h("p", {}, why), fix ? settingsBtn() : null);
  }
  ensureTry(p);
  if (!(tryState.pid === p.id && tryState.loaded)) {
    if (pg.error) {
      return show(title("Can't tell whether a preview runs"), h("p", {}, pg.error),
        ib({ class: "btn", type: "button", onclick: () => { pg.tried = null; renderPreviewPage(); } }, "reload", "Try again"));
    }
    return show(h("div", { class: "spinner big", "aria-hidden": "true" }), h("p", { class: "sr-only", role: "status" }, "Loading"));
  }
  const branch = p.default_branch || "main", c = latestShown(p), runner = runRunnerName();
  const run = ib({ class: "btn primary", type: "button" }, "play", "Run preview");
  run.addEventListener("click", attempt(() => runLatestPreview(run)));
  return show(title("No preview running"),
    h("p", {}, `Run preview starts the latest ${branch} on ${runner || "a runner you pick"}, in a throwaway worktree.`),
    h("p", { class: "pv-empty-commit" }, h("code", {}, c ? c.short : branch), " ", c ? h("span", {}, c.subject) : h("span", { class: "hint" }, `Latest ${branch}`), c?.when ? h("span", { class: "hint" }, ` · ${c.when}`) : null),
    h("p", { class: "pv-empty-cmd", title: "Start server command (Project settings → Commands)" }, h("span", { class: "sr-only" }, "Start server command: "), h("code", {}, p.run_command)),
    h("div", { class: "empty-actions" }, run));
}

document.addEventListener("dash:commitpreview", () => { if (!runWindowOpen()) renderPreviewPage(); });
document.addEventListener("dash:previews", () => { if (!runWindowOpen()) renderPreviewPage(); });

// hideCommitPreview is the pane's close (its X, Esc, the phone's Back): the
// Run's window leaves the Preview page; History's commit pane shows the
// commit again. Either way the preview keeps running: Preview brings it back.
// (On the Preview page it leaves first: the page itself would show the window
// again while the preview runs.)
export function hideCommitPreview() {
  if (cpv.alone && state.view === "preview") leavePreview();
  closeCommitPreview();
}

// closeCommitPreview hides the pane; the preview keeps running until it idles
// (or is stopped), and shows the same page when it opens again.
export function closeCommitPreview() {
  if (!pv.commit) return;
  endDraw();
  cpv.kept = { pid: cpv.pid, sha: cpv.sha, path: pv.path };
  pv.commit = null;
  cpv.alone = false;
  $("#run-preview").hidden = true;
  cpv.seq++;
  clearTimeout(cpv.timer);
  pv.shown = null;
  $("#pv-iframe").src = "about:blank";
  $("#pv-iframe").hidden = true;
  const el = $("#d-preview");
  el.hidden = true;
  delete el.dataset.of;
  $("#commit-detail").classList.remove("previewing");
  paneIn($("#detail"));
  paneClosed();
  changed();
  poll(); // still, for the nav's Preview
}

// reopenCommitPreview opens the pane again beside commit sha, open in
// History, when its preview still runs: a reload or a link of a maximized
// commit preview (?preview=max, router.js).
export async function reopenCommitPreview(sha) {
  const p = state.project;
  if (!p || pv.commit || commitPreviewWhy(p) !== "") return;
  await loadTry({ any: true }).catch(() => {});
  const s = webSession();
  if (state.project?.id !== p.id || cp.sha !== sha || pv.commit || !s || s.commit !== sha || s.state === "crashed") return;
  open(p, sha, shortSHA(sha));
  poll();
}

// previewingCommit says whether History's commit pane shows sha's preview
// (not the Run's window: History doesn't close that).
export const previewingCommit = (sha) => !!pv.commit && !cpv.alone && (!sha || pv.commit.sha === sha);

// runWindowOpen says whether the Run's window is open.
export const runWindowOpen = () => !!pv.commit && cpv.alone;

// The session's state for the commit pane's button: "live", "starting",
// "crashed" when it runs at sha, else "".
export function commitPreviewState(sha) {
  const s = webSession();
  return s && s.commit === sha ? s.state : "";
}

// Back on a page that was hidden: poll stopped meanwhile, so it looks again.
onReturn(() => poll());
$("#rp-close").addEventListener("click", hideCommitPreview);
