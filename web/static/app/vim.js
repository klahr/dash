import { $, $$, isApple, isTyping, webURL } from "./dom.js";
import { desktop } from "./viewport.js";
import { api } from "./api.js";
import { ask, attempt, railOf, toast } from "./dialogs.js";
import { LANES, projectFirst, state } from "./state.js";
import { showView } from "./nav.js";
import { allShows } from "./allboard.js";
import { openSelected, openedPerm, selectedPerm } from "./needs.js";
import { cleanup, isHub, loadProjects, openNewProject, openProjects, selectProject } from "./projects.js";
import { pushDone } from "./board.js";
import { closable, closeTodo, hasPriority, laneItems, renderBoard, shownTodo, title, toggleMine } from "./branches.js";
import { multiMember } from "./people.js";
import { openTodoForm } from "./todos.js";
import { editTodo } from "./inlineedit.js";
import { closeDetail } from "./detail.js";
import { previewTodo } from "./preview.js";
import { revertTodo, reworkTodo } from "./drawmode.js";
import { toggleInvisibles, toggleVim } from "./diffedit.js";
import { openPrefs, showTipsAgain } from "./prefs.js";
import { openOrg } from "./account.js";
import { logout } from "./myaccount.js";
import { openAccount } from "./accountsheet.js";
import { openRunners } from "./runners.js";
import { openConnector } from "./wallview.js";
import { toggleNotifications } from "./notifications.js";
import { openUsage, renderUsage } from "./usage.js";
import { openStatus } from "./status.js";
import { openBuilds } from "./actions.js";
import { openSettings } from "./settings.js";
import { activeChat, toggleChatPane, togglePin } from "./chatpane.js";
import { openShell } from "./terminal.js";
import { openTry } from "./try.js";
import { clearPriority, nextPriority } from "./dnd.js";
import { isQuestion, isSettingsChange } from "./chatparts.js";
import { deleteBody } from "./tags.js";
import { deleteParent, isParent, queueAll, renameOnCard } from "./parents.js";

// ------------------------------------------------------------------ vim keys
// Normal mode is the default; typing in a field or the terminal is insert
// mode. Esc (Ctrl-] in the terminal) returns to normal mode.
// In the nav's order: the project's sections, then Needs you, Releases and Planning (across projects).
// The nav's pages, in its order, for gt and gT (a page with tabs opens its tab: nav.js).
export const VIEWS = ["board", "goals", "history", "code", "needs", "releases", "planning"];
export const keys = { active: false, count: 0, pending: "", cur: { lane: 0, row: 0 } };

// The keys normal mode takes; any other key keeps the browser's behaviour.
// web/keys_test.go checks it against the Keyboard sheet.
export const BOUND = /^(:|\?|gt|gT|gg|gx|gb|gn|gc|gs|gh|go|gd|gf|gp|gi|gr|gv|gw|G|F|u|p|P|c|\[|q|Escape|y|Y|A|X|n|N|j|k|h|l|w|b|o|O|s|x|z|a|r|e|E|\+|-|_|K|J|\*|t|T|!|v|m|dd|i|I|R|D|\/|Enter| |Arrow(Up|Down|Left|Right)|ctrl\+[dufb])$/;
// The Ctrl keys that scroll. Off a Mac, Ctrl-f and Ctrl-b are the browser's
// Find and bookmarks, so they stay the browser's.
export const CTRL_KEYS = isApple ? ["d", "u", "f", "b"] : ["d", "u"];
export { isTyping }; // it lives in dom.js
export const openDialog = () => document.querySelector("dialog[open]");

export function setMode() {
  const el = $("#kbd-status");
  const typing = isTyping(document.activeElement);
  const mode = document.activeElement?.id === "cmd-input" ? "command" : typing ? "insert" : "normal";
  el.dataset.mode = mode;
  el.textContent = mode.toUpperCase() +(keys.count || keys.pending ? `  ${keys.count || ""}${keys.pending}` : "");
}
document.addEventListener("focusin", setMode);
document.addEventListener("focusout", () => setTimeout(setMode));
// Mouse or touch hides the keyboard cursor; a key brings it back. Only its
// class goes: drawing the board again here would replace the pressed card
// before its click, which would then be lost.
document.addEventListener("pointerdown", () => {
  if (!keys.active) return;
  keys.active = false;
  $$(".todo.cursor, .col.cursor").forEach((el) => el.classList.remove("cursor"));
});

// resetCursor puts the cursor back at the top of the first lane, hidden: a
// switch of project (or to All projects) leaves no position to act on.
export function resetCursor() {
  keys.active = false;
  keys.cur = { lane: 0, row: 0 };
}

export function laneCount() { return LANES.length; }
export function laneTodos(li) { return laneItems()[LANES[li].key] || []; }
export function cursorTodo() { return laneTodos(keys.cur.lane)[keys.cur.row] || null; }
// Minimized lanes (desktop only) and hidden ones are skipped by lane navigation.
export function laneSkipped(li) { return (desktop.matches && state.collapsed.has(LANES[li].key)) || laneHidden(LANES[li].key); }
// With auto approve, finished work skips Review; the lane only shows while
// something still waits there (failing tests, a merge that came back).
export function laneHidden(key) {
  if (key !== "review" || !state.project?.auto_approve) return false;
  return ![...state.todos.values()].some((t) => ["review", "failed"].includes(shownTodo(t).status));
}
export function stepLane(lane, d) {
  const step = Math.sign(d);
  for (let li = lane + step, left = Math.abs(d); li >= 0 && li < laneCount(); li += step) {
    if (!laneSkipped(li)) { lane = li; if (!--left) break; }
  }
  return lane;
}

export function moveCursor(lane, row) {
  lane = Math.max(0, Math.min(laneCount() - 1, lane));
  const n = laneTodos(lane).length;
  keys.cur = { lane, row: Math.max(0, Math.min(n - 1, row)) };
  keys.active = true;
  if (!desktop.matches) state.lane = LANES[lane].key; // mobile shows one lane
  renderBoard();
  ($(".todo.cursor") || $(".col.cursor"))?.scrollIntoView({ block: "nearest", inline: "nearest" });
}

// The element j/k and Ctrl-d/u scroll in the current context.
// On a wide board each lane scrolls on its own: the cursor's lane.
export function scroller() {
  if (state.detail) return $("#detail .detail-body");
  if (!desktop.matches) return document.scrollingElement;
  if (state.view === "board") return $(`#board .col[data-lane="${LANES[keys.cur.lane].key}"] .col-body`) || $(".view.active");
  return $(".view.active");
}

// Where Ctrl-d/u (and Ctrl-f/b on a Mac) scroll: an open task and the pages
// whose keys handle them (palette.js). Elsewhere they stay the browser's.
export const ctrlScrolls = () => !!state.detail || (state.view === "board" ? !!(state.project || state.all) : ["history", "goals", "needs", "releases"].includes(state.view));

export function scrollBy(el, how, n) {
  const page = el.clientHeight || innerHeight;
  const delta = { j: 48, k: -48, "ctrl+d": page / 2, "ctrl+u": -page / 2, "ctrl+f": page * 0.9, "ctrl+b": -page * 0.9 }[how];
  if (how === "gg") el.scrollTo({ top: 0 });
  else if (how === "G") el.scrollTo({ top: el.scrollHeight });
  else el.scrollBy({ top: delta * n });
}

// What Enter does to a task: approve one in review (or open its pull
// request, when it is reviewed on GitHub), enqueue a draft.
export function enterKey(t) {
  if (t.status === "review" && t.pr?.state === "OPEN" && !t.error) return "gx";
  return { review: "a", draft: "s" }[t.status];
}

// Actions on a todo; shared by the board cursor and the open detail view.
export async function todoKey(t, k) {
  // A parent never runs: s queues its drafts, e renames it, dd asks what to delete.
  if (isParent(t)) {
    const act = { s: () => queueAll(t), e: () => renameOnCard(t.id), dd: () => deleteParent(t) }[k];
    return act ? act() : false;
  }
  const post = (verb, body, msg) => api("POST", `/api/todos/${t.id}/${verb}`, body).then(() => toast(msg));
  switch (k) {
    case "s": return post("enqueue", null, "Added to queue");
    case "x": return post("cancel", null, t.status === "in_progress" ? "Stopping" : "Moved to drafts");
    case "z": return t.paused ? post("resume", null, "Resumed") : post("pause", null, t.status === "in_progress" ? "Pausing" : "Paused");
    case "a": return closable(t) ? closeTodo(t) : post("approve", null, "Approved — merging");
    case "r": return reworkTodo(t);
    case "u": return revertTodo(t);
    case "gx":
      if (!t.pr) throw new Error("This task has no pull request.");
      if (!webURL(t.pr.url)) throw new Error("This pull request has no web address.");
      return window.open(t.pr.url, "_blank", "noopener");
    case "e": return editTodo(t);
    case "+": return api("PATCH", `/api/todos/${t.id}`, { priority: hasPriority(t) ? t.priority - 1 : nextPriority(t) });
    case "-":
      if (!hasPriority(t)) throw new Error("This task has no priority to lower.");
      return api("PATCH", `/api/todos/${t.id}`, { priority: t.priority + 1 });
    case "_": return hasPriority(t) ? clearPriority(t) : undefined;
    case "t": return previewTodo(t);
    case "!": return openShell({ todo_id: t.id }, t.runner);
    case "dd":
      if (await ask({ title: `Delete "${title(t)}"?`, body: deleteBody(t), ok: "Delete", danger: true })) {
        await api("DELETE", `/api/todos/${t.id}`);
        if (state.detail === t.id) closeDetail();
        toast("Task deleted");
      }
      return;
  }
  if (k === "T") return api("POST", `/api/todos/${t.id}/test`).then(() => toast("Running tests…"));
  if (k === "Y") return api("POST", `/api/todos/${t.id}/duplicate`).then(() => toast("Duplicated as a draft"));
  if (k === "E") return api("POST", `/api/todos/${t.id}/open`).then(() => toast("Opening in your editor"));
  return false; // not a todo key
}

// permInView is the permission request on screen that y / A / X answer: the
// open task's, Needs you's open one, or the first in the board's banner
// (review.js renderPerms). { p, prefix }, prefix the computer p is on
// (undefined: its project's), or null when none shows.
function permInView() {
  let p, prefix;
  if (state.detail) p = state.perms.find((x) => x.todo_id === state.detail);
  else if (state.view === "needs") { p = openedPerm(); prefix = ""; }
  else if (state.view === "board") p = state.perms.find((x) => !state.all || allShows(x.project_id));
  return p ? { p, prefix } : null;
}

// permKey answers the request in view, or p when given. It returns true when
// it answered, false when no request is in view, and otherwise nothing: it
// said why it didn't. A request only selected on Needs you is opened first,
// as its row doesn't show the command.
export async function permKey(k, given = null) {
  const { p, prefix } = given ? { p: given } : permInView() || {};
  if (!p) {
    if (state.detail || state.view !== "needs" || !selectedPerm()) return false;
    openSelected();
    return toast("Read the request, then answer it");
  }
  const decision = { y: "allow", A: "always", X: "deny" }[k];
  if (isQuestion(p) && decision !== "deny") return toast("Answer Claude's question in its card");
  if (isSettingsChange(p) && decision === "always") return toast("Settings changes are allowed one at a time");
  await api("POST", `/api/permissions/${p.id}`, { decision }, prefix);
  toast(decision === "deny" ? "Denied" : decision === "always" ? `${p.tool} always allowed in this project` : "Allowed");
  return true; // answered
}

export async function runCommand(line) {
  line = line.trim().replace(/^:/, "");
  if (!line) return;
  if (/^\d+$/.test(line)) { moveCursor(keys.cur.lane, Number(line) - 1); return; }
  const [name, ...rest] = line.split(/\s+/);
  const arg = rest.join(" ");
  const need = () => { if (!state.project) throw new Error(projectFirst(" (p)")); return state.project; };
  switch (name) {
    case "q": case "q!": case "close": closeDetail(); openDialog()?.close(); return;
    case "b": case "board": return showView("board");
    case "mine":
      if (!multiMember()) throw new Error("Mine filters the board to your own tasks, in an organization of several people.");
      showView("board"); return toggleMine();
    case "c": case "chat": return toggleChatPane();
    case "pin": case "unpin": return togglePin();
    case "run": case "!": case "sh": case "shell":
      if (!arg) return showView("run");
      need(); return openShell({ command: arg });
    case "ps": case "procs": return showView("run");
    case "try": need(); return openTry();
    case "history": case "graph": case "tree": return showView("history");
    case "p": case "project": {
      if (!arg) return openProjects();
      const [pn, mn = ""] = arg.toLowerCase().split("@");
      const p = state.projects.find((x) => x.name.toLowerCase().startsWith(pn) && x.machine.toLowerCase().startsWith(mn));
      if (!p) throw new Error(`No project matching "${arg}".`);
      return selectProject(p);
    }
    // Projects are added on a runner, from the hub's Add project sheet (the
    // hub keeps none on its own disk): open it, with the name typed.
    case "np": case "newproject": {
      openNewProject();
      const f = $("#new-project");
      if (arg && $("#new-project-sheet").open && !f.name.value.trim()) f.name.value = arg;
      return;
    }
    // A clone already on a runner is added from that runner's page in Runners:
    // open yours, when you have one.
    case "ac": case "addclone": {
      if (!isHub()) throw new Error("Projects are added from the hub's dashboard.");
      const mine = state.runners.filter((r) => r.mine);
      await openRunners(mine.length === 1 ? mine[0].id : undefined);
      return toast(mine.length === 1 ? "Add from this runner… adds a repository already on it" : "Pick your runner, then Add from this runner…");
    }
    case "runners":
      if (!isHub()) throw new Error("Runners are on the hub's dashboard.");
      return openRunners();
    case "org": case "organization": return openOrg();
    case "account": return openAccount();
    case "new": case "o":
      need(); openTodoForm(null, { text: arg }); return;
    case "todo": case "task":
      if (!arg) throw new Error("Usage: :task <instructions>");
      await api("POST", `/api/projects/${need().id}/todos`, { prompt: arg, enqueue: true });
      return toast("Added to queue");
    case "cleanup": case "clean": need(); return cleanup();
    case "ci": case "builds": return openBuilds();
    case "push": need(); return pushDone();
    case "pause": case "resume":
      state.usage = await api("POST", `/api/queue/${name}`);
      renderUsage();
      return toast(name === "pause" ? "Queue paused" : "Queue resumed");
    case "usage": return openUsage();
    case "status": return openStatus();
    case "settings": need(); return openSettings();
    case "prefs": case "preferences": return openPrefs();
    case "tips": return showTipsAgain();
    case "connector": case "connect": return openConnector();
    case "perms": case "permissions":
      if (!state.perms.length) return toast("No permission requests waiting");
      showView("board"); closeDetail();
      return $("#perm-banner").scrollIntoView({ block: "nearest" });
    case "notify": case "notifications": return toggleNotifications();
    case "vim": return toggleVim();
    case "list": case "invisibles": return toggleInvisibles();
    case "clear": {
      const c = activeChat();
      if (!c) throw new Error("Pick a project first.");
      return c.clear();
    }
    case "help": case "h": return openKeys();
    case "logout": return logout();
    case "e": case "e!": case "refresh": return loadProjects();
  }
  throw new Error(`Not a command: ${name}. Press ? for help.`);
}

// openKeys opens the Keyboard sheet at the keys of what is shown: the open
// task, else the page (the Shell at a commit is the Shell; Files has no keys
// of its own, so it starts at Everywhere).
const KEY_AREA = { board: "board", run: "shell", try: "shell", history: "history", goals: "goals", needs: "needs", releases: "releases", planning: "planning" };
export function openKeys() {
  const d = $("#keys-sheet");
  d.showModal();
  railOf(d.id)?.show(state.detail ? "open" : KEY_AREA[state.view] || "everywhere");
}

export function openCommandLine() {
  const input = $("#cmd-input");
  input.value = "";
  input.focus();
}
$("#cmd-input").addEventListener("blur", (e) => { e.target.value = ""; });
$("#cmd-form").addEventListener("submit", (e) => {
  e.preventDefault();
  const line = $("#cmd-input").value;
  $("#cmd-input").blur();
  attempt(runCommand)(line);
});
