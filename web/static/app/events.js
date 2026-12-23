import { $, debounce, webURL } from "./dom.js";
import { setStatus } from "./status.js";
import { wsURL } from "./viewport.js";
import { api, here, on } from "./api.js";
import { liveSocket, onReturn, stale } from "./livesocket.js";
import { fail, toast } from "./dialogs.js";
import { staleTodo, state } from "./state.js";
import { grouped, loadProjects, projectWhere, refreshProject, renderSideProjects, selectProject } from "./projects.js";
import { loadUnpushed } from "./board.js";
import { closedNoChanges, renderBoard, scheduleBoard, setMergePending, title, updateLiveLine } from "./branches.js";
import { trackActivity } from "./activity.js";
import { activityAfterStatus } from "../activityclear.js";
import { closeDetail, forgetLive, loadDiff, openDetail, openTodo, renderActions, renderDetail } from "./detail.js";
import { connectLog, connectTerm, loadPreviews, previewEvent, previewOf, pv } from "./preview.js";
import { loadRunners, refreshRunnerLinks, renderRunners } from "./runners.js";
import { syncSettingsRunners } from "./settings.js";
import { notify, notifyGoal } from "./notifications.js";
import { renderPerms } from "./review.js";
import { describePerm, isQuestion, permHead } from "./chatparts.js";
import { cap } from "../textcase.js";
import { stripAnsi } from "./ansi.js";
import { speakApproval, speakStatus } from "./speech.js";

// permNote is the title of a desktop notification about request p.
const permNote = (p) => isQuestion(p) ? permHead(p) : `Claude wants to ${describePerm(p).title}`;
// permTag is that notification's tag: the one the hub's push of it has (webpush.go).
const permTag = (p) => `dash-perm-${p.id}`;
// permLine is what a toast says request p asks: its first question, or what it would do.
// The title is worded to follow "Claude wants to": at the start of a toast, a capital.
const permLine = (p) => isQuestion(p) ? describePerm(p).detail.split("\n")[0] || "Claude has a question" : cap(describePerm(p).title);
import { loadUsage, setUsage } from "./usage.js";
import { loadCI, releaseNews, renderCI } from "./actions.js";
import { onReleasesEvent } from "./releasesview.js";
import { loadCheckouts, renderCheckouts, renderRemote } from "./origin.js";
import { chatRunner, chatTaskEvent, loadChat, loadChatRunners, todoChat } from "./chat.js";
import { loadTodoChat } from "./chatpane.js";
import { addWorkerEvent } from "./timeline.js";
import { attach, attached, termWS } from "./terminal.js";
import { loadProcs, procsChanged } from "./try.js";
import { refreshGraph } from "./history.js";
import { loadScans, onScanRun, scanFinished, scanTasksChanged, scans } from "./scans.js";
import { checkForUpdate } from "./updates.js";
import { onPlanningEvent } from "./planning.js";
import { loadClaudeStatus, onClaudeStatus } from "./claudestatus.js";
import { goalTaskChanged, onAllEvent, onGoalDeleted, onGoalEvent, showGoal, shownStatus } from "./goals.js";
import { onDeployEvent } from "./deploys.js";
import { goalChatEvent, goalChatGone, projectChatEvent, reloadProjectChats } from "./chatpane.js";
import { loadNeeds, onNeedsEvent, renderNeeds } from "./needs.js";
import { allProject, loadAllTodos, onAllBoard } from "./allboard.js";

// ------------------------------------------------------------------ live events
// One live connection per computer, so notifications arrive from all of them.
const sockets = new Map(); // machine name → { ws, live }
export async function connectAll() {
  state.machines = await api("GET", "/api/machines");
  for (const m of state.machines) if (m.ok && !sockets.has(m.name)) connectEvents(m);
  await loadProjects();
}

function connectEvents(m) {
  const sock = liveSocket(wsURL(on(m.prefix, "/ws/events")), {
    retryMs: m.local ? 1500 : 5000,
    revive: false, // the onReturn below does, with the computers that have none
    onOpen: () => opened(m),
    onMessage: (ev) => onEvent(ev, m),
    onDown: () => {
      refreshLive();
      // A runner that went offline or was revoked is reconnected by
      // refreshMachines when the hub says it's back.
      if (m.runner) {
        const now = (state.machines || []).find((x) => x.name === m.name);
        if (!now || !now.ok) { sockets.delete(m.name); return false; }
      }
    },
  });
  sockets.set(m.name, sock);
}

// opened runs each time computer m's event stream (re)connects.
const openedOnce = new Set(); // names of the computers whose stream has opened before
function opened(m) {
  refreshLive();
  const again = openedOnce.has(m.name);
  openedOnce.add(m.name);
  if (m.local) {
    checkForUpdate(); // a reconnect often means Dash restarted, maybe updated
    loadChat().catch(() => {});
    loadClaudeStatus().catch(() => {}); // what the page posted while this was away
  }
  // Dash restarted (a deploy of Dash itself does): its runners kept their processes.
  // Needs you is this Dash's: read again, in case events were missed meanwhile.
  // The server doesn't replay what was sent while this was down: on a reconnect,
  // the open project's tasks, goals, requests and CI are read again too (unless
  // loadProjects switched project, which loads them anyway).
  const before = projectKey(state.project);
  loadProjects().then(() => Promise.all([
    loadProcs(), m.local && loadNeeds(),
    // On the all-projects board, only this computer's tasks: the others' sockets stayed up.
    again && (state.all ? loadAllTodos({ machine: m.name }) : state.project?.machine === m.name && projectKey(state.project) === before && refreshProject()),
  ])).catch(fail);
  loadPreviews(m).catch(() => {});
  reloadProjectChats(m); // one loaded before this opened may have missed a turn begun or ended
}

// Back on the page (see onReturn): connect again the sockets that went stale,
// and those of computers that are up but have none.
onReturn((away) => {
  for (const m of state.machines || []) {
    if (!m.ok) continue;
    const sock = sockets.get(m.name);
    if (sock) sock.revive(away);
    else connectEvents(m);
  }
  refreshLive();
  // The open terminal and preview log reconnect too; both replay their scrollback.
  if (termWS && stale(termWS, away) && state.view === "run") {
    const p = state.procs.find((x) => x.id === attached && x.running);
    if (p) attach(p);
  }
  if (pv.ws && stale(pv.ws, away)) {
    const p = state.todos.get(pv.todo) && previewOf(pv.todo);
    if (p?.process_id === pv.proc) connectLog(p);
  }
  if (pv.term && stale(pv.term, away)) {
    const p = state.todos.get(pv.todo) && previewOf(pv.todo);
    if (p?.process_id === pv.termProc && p.state === "live") connectTerm(p);
  }
});

// A runner came online, went offline, registered or was revoked: list the
// computers again, connect to the ones that are up, reload their projects.
export async function refreshMachines() {
  state.machines = await api("GET", "/api/machines");
  for (const m of state.machines) if (m.ok && !sockets.has(m.name)) connectEvents(m);
  await loadProjects();
  loadProcs().catch(() => {}); // a runner back online lists its processes again
  if ($("#runners-sheet").open) await renderRunners({ background: true });
  else await loadRunners();
}

// waitsFor reports whether task t depends on, or builds on, task id.
function waitsFor(t, id) { return !!t && (t.depends_on?.includes(id) || t.builds_on === id); }

export function multi() { return (state.machines || []).length > 1; }
// The branch a project's tasks start from and land on: the one picked in the branch switcher,
// else its default branch.
export function baseBranch(p) { return p?.work_branch || p?.default_branch || ""; }
export function refreshLive() { setLive(!!sockets.get(state.project?.machine || state.machines?.[0]?.name)?.live); }
// The live connection is the status icon's first row: offline lights its dot.
function setLive(on) {
  setStatus("live", on
    ? { tone: "ok", label: "Live updates", text: "Connected" }
    : { tone: "bad", label: "Live updates", text: "Offline, reconnecting…", title: "The board doesn't update until Dash reconnects.", action: { label: "Reload", run: () => location.reload() } });
}

// A project's tasks and permission requests are fetched over REST and then
// kept current by live events. On a busy computer or a slow network the
// fetch's answer can arrive after newer events (a task created, a request
// made just after it was read), and would undo them: the events seen while
// a fetch is on its way are kept, to replay over its answer (latest).
const inflight = new Set();
export async function latest(fetchIt) {
  const seen = [];
  inflight.add(seen);
  try {
    return { data: await fetchIt(), seen };
  } finally {
    inflight.delete(seen);
  }
}
export const eventFor = (p, ev, m) => !!p && ev.project_id === p.id && m.name === p.machine;

// onEvent handles live event ev from computer m: the parts every event shares
// here, then its type's handler (HANDLERS).
function onEvent(ev, m = { name: "" }) {
  for (const seen of inflight) seen.push({ ev, m });
  const sameMachine = !state.project || m.name === state.project.machine;
  // On the all-projects board (allboard.js) no one project is open: its
  // tasks' and requests' events are every project's (cards), the rest of a
  // project's (goals, CI, deploys…) none of them (mine). where names the
  // task's project (proj) in a toast.
  const mine = !state.all && eventFor(state.project, ev, m);
  const cards = mine || onAllBoard(ev, m);
  const proj = state.all ? allProject(ev.project_id) : state.project;
  const where = projectName(proj);
  const before = lastStatus(ev, m); // whichever project it's in: another may be open by its next change
  if (!mine) elsewhere(ev, m, before, cards);
  if (m.local) onNeedsEvent(ev); // Needs you: tasks to review, failures and requests of every project
  if (m.local) onReleasesEvent(ev, m); // Releases: every project's builds and deploys, the top bar's count
  if (ev.type === "todo.updated" || ev.type === "todo.deleted") { trackActive(ev, m); chatTaskEvent(ev); }
  if (ev.type.startsWith("planning.")) { if (m.local) onPlanningEvent(ev); return; }
  if (Object.hasOwn(HANDLERS, ev.type)) HANDLERS[ev.type]({ ev, m, mine, cards, sameMachine, proj, where });
}

// The handlers of onEvent, by event type. Each gets the event, its computer
// and what onEvent worked out about it: ({ ev, m, mine, cards, sameMachine, proj, where }).
const HANDLERS = {
  "runners": onRunners,
  "project.updated": onProjectUpdated,
  "project.deleted": onProjectUpdated,
  "todo.updated": onTodoUpdated,
  "todo.deleted": onTodoDeleted,
  "todo.output": onTodoOutput,
  "todo.event": onTodoEvent,
  "project.chat": ({ ev, m }) => projectChatEvent(ev, m), // the user's own chat, changed on this device or another
  "goal.updated": onGoalUpdated,
  "goal.deleted": onGoalDeletedEvent,
  "deploy.updated": onDeployUpdated,
  "scan.run": ({ ev, mine }) => { if (mine) onScanRun(ev); },
  "scan.settings": onScanSettings,
  "scan.template": onScanSettings,
  "git.op": ({ mine }) => { if (mine) refreshGraph(); }, // and a Run's preview: New commit · Update
  "merge.queue": ({ ev, sameMachine }) => { if (sameMachine) setMergePending(ev.data.pending); }, // the row says more from the tasks' own merge steps
  "process.updated": ({ mine }) => { if (mine) procsChanged(); }, // the processes, and a CLI project's run (it has no event of its own)
  "preview.updated": ({ ev, m }) => previewEvent(ev.data, m),
  "permission.updated": onPermission,
  "usage.updated": onUsageUpdated,
  "claude.status": ({ ev, m }) => { if (m.local) onClaudeStatus(ev.data); },
  "ci.updated": onCiUpdated,
  "remote.updated": onRemoteUpdated,
  "checkouts.updated": onCheckoutsUpdated,
};

function onRunners({ m }) {
  if (m.local) { refreshMachines().catch(fail); loadChatRunners(); }
}

// A runner linked or unlinked here, in another browser or on the runner's
// Projects screen shows on both sides.
function onProjectUpdated() {
  loadProjects().then(async () => {
    syncSettingsRunners();
    renderNeeds(); // its projects' names
    loadChatRunners({ general: false }); // its runs-on labels may have changed which runners its chat can pick
    if ($("#runners-sheet").open) { await renderRunners({ background: true }); await refreshRunnerLinks(); }
  }).catch(fail);
}

function onTodoUpdated({ ev, cards, proj, where }) {
  if (!cards) return;
  const t = ev.data, prev = state.todos.get(ev.todo_id);
  if (staleTodo(prev, t)) return; // the board has a newer copy already (a save's reply)
  const moved = prev?.status !== t.status;
  state.todos.set(ev.todo_id, t);
  // Drop an activity whose end we missed: nothing runs for a task in drafts, the queue or merged, and Claude's command is over once the task is in review, failed or merging. Dash's own phases (tests) stay.
  const cur = state.activity.get(ev.todo_id);
  if (cur && !activityAfterStatus(cur, t.status, prev?.status)) state.activity.delete(ev.todo_id);
  scheduleBoard(); // once a frame, however many tasks change at once
  if (moved) scanTasksChanged(ev.todo_id); // a run's draft merged, queued, …
  if (t.goal_id && moved) goalTaskChanged(t);
  if (state.detail === ev.todo_id) {
    renderDetail(); // its diff too, when something it shows changed (refreshPane)
    if (moved && t.worktree) loadDiff();
    // Dash explains the failure in the chat.
    if (prev && moved && t.status === "failed" && !todoChat.busy) loadTodoChat().catch(fail);
  } else if (moved && waitsFor(state.todos.get(state.detail), ev.todo_id)) {
    renderDetail(); // the open task's "waiting for" line
  }
  if (prev && moved) announceStatus(t, ev.todo_id, proj, where);
  if (prev && prev.revert?.commit !== t.revert?.commit) loadUnpushed().catch(fail);
  if (prev && !prev.revert && t.revert) {
    const url = webURL(t.revert.pr_url);
    toast(title(t), { tone: "pr", icon: "undo", where, head: url ? "Revert pull request opened" : "Reverted", action: url ? { label: "View", run: () => window.open(url, "_blank", "noopener") } : openTodo(ev.todo_id) });
  }
  if (prev && !prev.pr && t.pr) toast(title(t), { tone: "pr", where, head: `Pull request #${t.pr.number} opened`, action: webURL(t.pr.url) ? { label: "View", run: () => window.open(t.pr.url, "_blank", "noopener") } : openTodo(ev.todo_id) });
}

// STATUS_NEWS says how a task of the open project that moved to a status is
// announced: the toast, the desktop notification and the spoken line. A
// status without an entry isn't announced; news picks the entry for task t.
const STATUS_NEWS = {
  review: () => ({ head: "Ready for review", tone: "review", open: true, note: "Ready for review", kind: "task.review", say: "Ready for review" }),
  failed: (t) => ({ head: "Failed", tone: "error", open: true, note: "Failed", detail: t.error, kind: "task.failed", say: "Task failed" }),
  merged: (t) => closedNoChanges(t)
    ? { head: "Closed · no changes", tone: "ok", icon: "check", note: "Closed", say: "Task finished with no changes" }
    : { head: "Merged", tone: "ok", icon: "merge", note: "Merged", say: "Task finished and merged", unpushed: true },
};

// announceStatus tells the user task t (id) of project p, named where, moved
// to its status, as STATUS_NEWS says.
function announceStatus(t, id, p, where) {
  const n = STATUS_NEWS[t.status]?.(t);
  if (!n) return;
  toast(title(t), { tone: n.tone, where, head: n.head, ...(n.icon ? { icon: n.icon } : {}), ...(n.open ? { action: openTodo(id) } : {}) });
  notify(n.note, t, n.detail || "", n.kind ? !p?.prefix : false, n.kind || "", p, where);
  if (n.unpushed) loadUnpushed().catch(fail);
  speakStatus(n.say, t);
}

function onTodoDeleted({ ev, cards }) {
  if (!cards) return;
  state.todos.delete(ev.todo_id);
  state.lastLine.delete(ev.todo_id);
  if (state.detail === ev.todo_id) closeDetail();
  scheduleBoard();
  scanTasksChanged(ev.todo_id);
}

// Only the open project's cards show it; selectProject clears the map.
function onTodoOutput({ ev, cards }) {
  if (!cards) return;
  state.lastLine.set(ev.todo_id, stripAnsi(String(ev.data).split("\n").pop()));
  updateLiveLine(ev.todo_id);
}

function onTodoEvent({ ev, cards }) {
  if (cards) trackActivity(ev.todo_id, ev.data);
  if (state.detail === ev.todo_id) addWorkerEvent(ev.todo_id, ev.data);
}

function onGoalUpdated({ ev, m, mine }) {
  goalChatEvent(ev.data, m); // a wake-up added to the coordinator's conversation
  onAllEvent(ev, m); // Goals → All projects
  if (mine) onGoalEvent(ev);
}

function onGoalDeletedEvent({ ev, m, mine }) {
  goalChatGone(ev.data, m);
  onAllEvent(ev, m);
  if (mine) onGoalDeleted(ev.data?.id);
}

function onDeployUpdated({ ev, m, mine }) {
  onDeployEvent(ev, m); // the project Releases shows, or the open project's (History's markers)
  if (mine && ev.data?.status === "live") { refreshGraph(); forgetLive(ev.project_id); } // History's markers, tasks' "Live in"
}

function onScanSettings({ mine }) {
  if (mine && scans.loaded) loadScans().catch(() => {});
}

function onPermission({ ev, cards, proj, where }) {
  if (!cards) return;
  const p = ev.data;
  state.perms = state.perms.filter((x) => x.id !== p.id);
  if (!p.decision) {
    state.perms.push(p);
    const t = state.todos.get(p.todo_id);
    toast(t ? `${permLine(p)} · ${title(t)}` : permLine(p), { tone: "approval", where, head: permHead(p), action: t ? { label: isQuestion(p) ? "Answer" : "Review", run: () => openDetail(t.id) } : null });
    if (t) notify(permNote(p), t, describePerm(p).detail, !proj?.prefix, "permission.needed", proj, where, permTag(p));
    speakApproval(p);
  }
  renderPerms();
}

function onUsageUpdated({ ev, sameMachine }) {
  if (!sameMachine) return;
  // On a hub that doesn't run Claude the usage shown is your runner's,
  // which only GET /api/usage gives.
  if (chatRunner.info?.local === false) loadUsage().then(paceChanged, () => {});
  else { setUsage(ev.data); paceChanged(); }
}

function onCiUpdated({ ev, mine }) {
  if (!mine) return;
  const ci = ev.data, was = state.ci;
  if (was?.state && was.state !== "failing" && ci.state === "failing") {
    toast(ci.todo_id ? "Claude is on it" : "", { tone: "error", where: projectName(state.project), head: `Build failing on ${ci.branch}`, action: ci.todo_id ? openTodo(ci.todo_id) : null });
    notify(`Build failing on ${ci.branch}`, { title: state.project.name, prompt: "" }, "", !here(), "build.failing", state.project, state.project.name, `dash-build-${state.project.id}`);
  }
  if (was?.state === "failing" && ci.state === "passing") toast("", { tone: "ok", where: projectName(state.project), head: `Build passing again on ${ci.branch}` });
  releaseNews(was?.release, ci.release);
  // The event leaves out the past release builds' runs (release_history,
  // the progress bars' history): keep those, and read them again once
  // a new release starts, as the one before it is now one of them.
  const prevTag = was?.release?.tag;
  state.ci = { ...ci, release_history: was?.release_history };
  renderCI();
  if (prevTag !== ci.release?.tag) loadCI().catch(() => {});
}

function onRemoteUpdated({ ev, mine }) {
  if (!mine) return;
  if (state.remote?.ahead !== ev.data.ahead || state.remote?.behind !== ev.data.behind) loadUnpushed().catch(() => {});
  state.remote = ev.data;
  renderRemote();
  refreshGraph(); // a fetch brought commits: History, and a Run's preview's Update
  loadCheckouts().catch(() => {});
}

function onCheckoutsUpdated({ ev, mine }) {
  if (!mine) return;
  state.checkouts = ev.data || [];
  renderCheckouts();
  // On a hub, a runner's fetch says origin moved only this way (no
  // remote.updated): History, and a Run's preview's Update.
  refreshGraph();
}

// Keeps each project's running / ready-for-review todos current for the sidebar dots.
function trackActive(ev, m) {
  const p = (state.projects || []).find((x) => x.id === ev.project_id && x.machine === m.name);
  if (!p) return;
  const active = { ...p.active };
  const st = ev.type === "todo.updated" ? ev.data.status : null;
  if ((active[ev.todo_id] === "in_progress") !== (st === "in_progress")) reloadRunnerCounts();
  if (st === "in_progress" || st === "review") active[ev.todo_id] = st;
  else delete active[ev.todo_id];
  if (projectStatus({ active }) === projectStatus(p)) { p.active = active; return; }
  p.active = active;
  renderSideProjects();
}

// A task started or stopped running: the runners' running counts changed.
// Reloaded once a burst of changes settles.
const reloadRunnerCountsSoon = debounce(() => ($("#runners-sheet").open ? renderRunners({ background: true }) : loadRunners()).catch(() => {}), 400);
function reloadRunnerCounts() {
  if (Array.isArray(state.runners)) reloadRunnerCountsSoon();
}

// Yellow while Claude works on something, green when work waits for review.
export const projectStatus = (p) => {
  const s = Object.values(p.active || {});
  return s.includes("in_progress") ? "running" : s.includes("review") ? "review" : "";
};

// Things that happen in projects you're not looking at, possibly on another
// computer: tell the user about the ones that need them.
const seen = new Map(); // "machine/todo" and "machine/goal/goal" → last status
// A task in one of these won't toast again; forgetting it keeps seen small.
const finalStatus = new Set(["done", "merged", "cancelled", "canceled"]);
const eventProject = (ev, m) => (state.projects || []).find((x) => x.id === ev.project_id && x.machine === m.name);

// lastStatus notes the status of the task or goal event ev is about, and
// returns the one it had before: as last seen, else (its first event since
// the page loaded) as its project was listed with. "" when neither knows it.
function lastStatus(ev, m) {
  const goal = ev.type.startsWith("goal.");
  const id = goal ? ev.data?.id : ev.todo_id;
  if (!id) return "";
  const key = goal ? `${m.name}/goal/${id}` : `${m.name}/${id}`;
  if (ev.type === "todo.deleted" || ev.type === "goal.deleted") { seen.delete(key); return ""; }
  if (ev.type !== "todo.updated" && ev.type !== "goal.updated") return "";
  const p = eventProject(ev, m);
  const prev = seen.get(key) || (goal ? p?.goals : p?.active)?.[id] || "";
  const status = goal ? shownStatus(ev.data) : ev.data.status;
  if (!goal && finalStatus.has(status)) seen.delete(key);
  else seen.set(key, status);
  return prev;
}

// elsewhere announces event ev; prev is the status its task or goal had
// before (lastStatus). The hub pushes its own projects' events, not those of
// the projects only another computer has (m.prefix). A project that computer
// doesn't list is its copy of one of the hub's: the hub's own event tells.
// cards: the all-projects board shows its tasks and requests, whose handlers
// announce them; its goals and scans are announced here all the same.
function elsewhere(ev, m, prev, cards) {
  const p = eventProject(ev, m);
  if (!p && m.prefix) return;
  const where = p ? projectName(p) : m.name;
  const pushed = !m.prefix;
  if (ev.type === "scan.run" && ev.data.trigger !== "manual") scanFinished(ev.data, p, where);
  if (ev.type === "goal.updated") goalElsewhere(ev.data, p, prev, where, pushed);
  if (cards) return;
  if (ev.type === "todo.updated") {
    if (!prev || prev === ev.data.status) return;
    const go = p ? { label: "Go", run: async () => { await selectProject(p); await openDetail(ev.todo_id); } } : null;
    if (ev.data.status === "review") { toast(title(ev.data), { tone: "review", where, head: "Ready for review", action: go }); notify("Ready for review", ev.data, "", pushed, "task.review", p || null, where); speakStatus("Ready for review", ev.data, where); }
    if (ev.data.status === "failed") { notify("Failed", ev.data, ev.data.error, pushed, "task.failed", p || null, where); speakStatus("Task failed", ev.data, where); }
  }
  if (ev.type === "permission.updated" && !ev.data.decision) {
    toast(permLine(ev.data), { tone: "approval", where, head: permHead(ev.data), action: p ? { label: "Go", run: async () => { await selectProject(p); await openDetail(ev.data.todo_id); } } : null });
    notify(permNote(ev.data), { id: ev.data.todo_id, title: where, prompt: "" }, describePerm(ev.data).detail, pushed, "permission.needed", p || null, where, permTag(ev.data));
    speakApproval(ev.data, where);
  }
}

// A goal in another project now waits for you, can't run (or ended): say so, with a
// way to go there.
function goalElsewhere(g, p, prev, where, pushed) {
  if (!g?.id) return;
  const status = shownStatus(g);
  if (!prev || prev === status) return;
  const head = { waiting_for_you: "Goal waits for you", blocked: "Goal can't run", done: "Goal done", out_of_budget: "Goal out of budget" }[status];
  if (!head) return;
  const go = p ? { label: "Go", run: async () => { await selectProject(p); await showGoal(g.id); } } : null;
  toast(g.title, { where, tone: status === "out_of_budget" || status === "blocked" ? "error" : status === "done" ? "ok" : "review", head, icon: "target", action: go });
  notifyGoal(head, g, "", p || null, where, pushed);
}

// projectName names project p in a toast: with its machine when the sidebar
// groups projects by machine.
export function projectName(p) {
  if (!p) return "";
  return grouped() ? `${p.name} on ${projectWhere(p)}` : p.name;
}

export function projectKey(p) { return p ? `${p.machine}/${p.id}` : ""; }

// paceChanged redraws an open queued task's actions, and the board once the
// queue starts or stops waiting for the weekly pace: Start now stands out
// while it waits, and queued cards say so.
let pacedBefore = false;
function paceChanged() {
  const t = state.detail && state.todos.get(state.detail);
  if (t?.status === "queued") renderActions(t);
  if (!!state.usage?.pacing !== pacedBefore) { pacedBefore = !!state.usage?.pacing; renderBoard(); }
}
