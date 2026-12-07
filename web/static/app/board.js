import { $, ib, plural } from "./dom.js";
import { api } from "./api.js";
import { attempt, busy, fail, toast } from "./dialogs.js";
import { state, TodoMap } from "./state.js";
import { baseBranch, eventFor, latest, projectKey } from "./events.js";
import { renderBoard } from "./branches.js";
import { renderDetail } from "./detail.js";
import { scanTasksChanged } from "./scans.js";
import { renderTryButton } from "./try.js";
import { loadAllTodos } from "./allboard.js";

// ------------------------------------------------------------------ board
// todosSeq counts loadTodos's calls: only the latest one replaces the list.
let todosSeq = 0;
export async function loadTodos() {
  const seq = ++todosSeq;
  if (state.all) return loadAllTodos();
  const p = state.project;
  if (!p) return;
  const { data: list, seen } = await latest(() => api("GET", `/api/projects/${p.id}/todos`));
  // A newer load, another project's by now, or All projects (which opening a
  // task there doesn't leave, though it sets state.project).
  if (seq !== todosSeq || state.all || projectKey(state.project) !== projectKey(p)) return;
  const todos = new TodoMap(list.map((t) => [t.id, t]));
  for (const { ev, m } of seen) {
    if (!eventFor(p, ev, m)) continue;
    if (ev.type === "todo.updated") todos.set(ev.todo_id, ev.data);
    else if (ev.type === "todo.deleted") todos.delete(ev.todo_id);
  }
  // A save's reply that came while the list was read is newer than the list.
  if (state.todosOf === projectKey(p)) todos.keepNewer(state.todos);
  state.todos = todos;
  state.todosOf = projectKey(p); // loaded: an empty Map is a project with no tasks (firstTaskScreen)
  renderBoard();
  scanTasksChanged(); // Scans counts what became of its drafts from these
  if (state.detail) renderDetail();
  loadUnpushed().catch(fail);
}

// landsOnGitHub: approved work reaches GitHub as it merges, with nothing
// left to push from here: through pull requests, or pushed by the runners.
export const landsOnGitHub = (p) => p.merge_mode === "pr" || !!p.runs_on?.length;

// unpushedSeq counts loadUnpushed's calls: only the latest one's count is
// shown (an older one, asked before a push, would undo the push's).
let unpushedSeq = 0;
export async function loadUnpushed() {
  const p = state.project, seq = ++unpushedSeq;
  // The all-projects board has no Push: each project's board pushes its own.
  if (state.all) { state.unpushed = 0; state.unpushedTodos = null; return; }
  if (!p?.remote_url || landsOnGitHub(p)) { state.unpushed = 0; renderTryButton(); return; }
  const { count, todos = [] } = await api("GET", `/api/projects/${p.id}/unpushed`);
  const same = (a, b) => a && a.size === b.length && b.every((id) => a.has(id));
  if (seq !== unpushedSeq || state.all || projectKey(state.project) !== projectKey(p) || (count === state.unpushed && same(state.unpushedTodos, todos))) return;
  state.unpushed = count;
  state.unpushedTodos = new Set(todos);
  renderBoard();
  renderTryButton();
}

export async function pushDone() {
  const p = state.project;
  await api("POST", `/api/projects/${p.id}/push`);
  toast(`Pushed ${baseBranch(p)}`);
  await loadUnpushed();
}

// pushStatus is Push in the top bar's Run ▾ menu (try.js), for projects that push to
// GitHub directly, saying how many commits wait (or that there are none): null for others.
export function pushStatus() {
  const p = state.project, n = state.unpushed;
  if (!p?.remote_url || landsOnGitHub(p)) return null;
  return {
    n,
    label: n ? `Push ${plural(n, "commit")}` : "Pushed",
    title: n ? `Push ${plural(n, "commit")} to ${baseBranch(p)}` : `${baseBranch(p)} is up to date with GitHub`,
  };
}

export function pushBar() {
  const n = state.unpushed;
  if (!n) return null;
  return ib({ type: "button", class: "btn primary push-done", onclick: attempt((e) => busy(e.currentTarget, pushDone)) }, "push",
    `Push ${plural(n, "commit")} to ${baseBranch(state.project)}`);
}
