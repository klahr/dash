import { $, h, ib, ico, plural } from "./dom.js";
import * as store from "./store.js";
import { api, coalesce } from "./api.js";
import { attempt, toast } from "./dialogs.js";
import { LANES, state, TodoMap } from "./state.js";
import { latest } from "./events.js";
import { renderBoard } from "./branches.js";
import { laneCount } from "./parents.js";
import { renderDetail } from "./detail.js";
import { projectIcon } from "./projects.js";
import { popMenu } from "./popmenu.js";
import { renderPerms } from "./review.js";
import { changed } from "./routes.js";
import { desktop } from "./viewport.js";
import { goTo } from "./teamsetup.js";

// ------------------------------------------------------------------ all projects
// The All projects board: the tasks of every project the user can see, in
// the board's usual columns, so a review in one project and a failure in
// another are on one screen. It is the Board with state.all on (the URL
// /all; routes.js): projects.js's selectAll opens it, selectProject leaves
// it. GET /api/todos reads every project's tasks in one request per computer
// (this Dash's, and on a hub each runner with projects of its own: never one
// per project), the merged ones of the last week only, and of a project's
// drafts and failed tasks the newest 50 of each: the rest are on each
// project's board. The event streams keep them current (events.js).
//
// While a task's pane is open, state.project is that task's project, so the
// pane, its actions and the chat act in it, with its settings; with none
// open it is null. A card's own calls (/api/todos/{id}…) go to its
// project's computer (api.js: here).
//
// Each card has a stripe in its project's color and a head with its icon
// and name, as two projects can have similar colors. Projects, a menu in the
// board's filters with a box per project, shows and hides projects, and Group by project
// splits the board into a row per project (a swimlane); both are kept in
// this browser.

export const ALL_KEY = "*all"; // dash.project's value while the board is this one
const HIDDEN = "dash.allHidden", GROUP = "dash.allGroup", FOLDED = "dash.allFolded", NEW = "dash.allNewProject", CHAT = "dash.allChat";

export const all = {
  older: 0, // merged tasks GET /api/todos left out (older than a week)
  drafts: 0, failed: 0, // drafts and failed tasks it left out (past the newest 50 of a project)
  leftOut: new Map(), // the three counts above, by computer name: { older, drafts, failed }
  hidden: new Set(arrayOf(store.getJSON(HIDDEN))), // project ids hidden by the Projects filter
  group: store.flag(GROUP), // Group by project
  folded: new Set(arrayOf(store.getJSON(FOLDED))), // project ids whose row (Group by project) is collapsed
};
function arrayOf(v) { return Array.isArray(v) ? v.filter((x) => typeof x === "string") : []; }

// The projects, by id, once per project list (state.projects is replaced as
// a whole when it changes), sorted by name.
let memo = { of: null, list: [], byId: new Map() };
function index() {
  if (memo.of !== state.projects) {
    const list = [...(state.projects || [])].sort((a, b) => a.name.localeCompare(b.name));
    memo = { of: state.projects, list, byId: new Map(list.map((p) => [p.id, p])) };
  }
  return memo;
}
// allProjects are the board's projects, by name.
export const allProjects = () => index().list;
// allProject is the board's project id (null: not one of them).
export const allProject = (id) => index().byId.get(id) || null;
// allShows reports whether the board shows project id's tasks (the Projects filter).
export const allShows = (id) => index().byId.has(id) && !all.hidden.has(id);
// shownProjects are the projects the Projects filter leaves shown.
export const shownProjects = () => allProjects().filter((p) => !all.hidden.has(p.id));
// grouping: Group by project is on (on the all-projects board).
export const grouping = () => state.all && all.group;

// loadAllTodos reads every project's tasks and requests (GET /api/todos, on
// each computer with projects), replaying the events that came while it was
// on its way (latest). A computer that can't answer (offline, or an older
// Dash without it) is left out, and said so. Calls while it runs share one
// more read after it. With machine, only that computer's tasks are read
// again (its socket reconnected), in place of the ones the board has.
let loadEvery = null;
export function loadAllTodos({ machine = "" } = {}) {
  return machine && state.todosOf === ALL_KEY ? readAll(machine) : (loadEvery ||= coalesce(() => readAll()))();
}
async function readAll(machine = "") {
  if (!state.all) return;
  const machines = (state.machines || []).filter((m) => m.ok && (!machine || m.name === machine) && allProjects().some((p) => p.machine === m.name));
  if (machine && !machines.length) return;
  const { data: answers, seen } = await latest(() => Promise.all(machines.map((m) =>
    api("GET", "/api/todos", null, m.prefix || "").then((d) => ({ m, d }), (e) => ({ m, e })))));
  if (!state.all) return; // a project opened meanwhile
  const on = (x, name) => allProject(x.project_id)?.machine === name;
  // One computer read again: the others' tasks stay as the board has them
  // (their events kept them current); if it couldn't answer, its own do too.
  if (machine && (state.todosOf !== ALL_KEY || answers[0].e)) {
    if (answers[0].e) toast(`Couldn't read ${machine}'s tasks: ${answers[0].e.message}`, { tone: "error" });
    return;
  }
  const todos = machine ? new TodoMap([...state.todos].filter(([, t]) => !on(t, machine))) : new TodoMap();
  let perms = machine ? state.perms.filter((x) => !on(x, machine)) : [];
  if (!machine) all.leftOut.clear();
  for (const { m, d, e } of answers) {
    if (e) { toast(`Couldn't read ${m.name}'s tasks: ${e.message}`, { tone: "error" }); continue; }
    const ours = (t) => on(t, m.name);
    for (const t of d.todos || []) if (ours(t)) todos.set(t.id, t);
    perms = perms.concat((d.perms || []).filter(ours));
    all.leftOut.set(m.name, { older: d.older_merged || 0, drafts: d.more_drafts || 0, failed: d.more_failed || 0 });
  }
  all.older = all.drafts = all.failed = 0;
  for (const n of all.leftOut.values()) {
    all.older += n.older;
    all.drafts += n.drafts;
    all.failed += n.failed;
  }
  for (const { ev, m } of seen) {
    if (!onAllBoard(ev, m) || (machine && m.name !== machine)) continue;
    if (ev.type === "todo.updated") todos.set(ev.todo_id, ev.data);
    else if (ev.type === "todo.deleted") todos.delete(ev.todo_id);
    else if (ev.type === "permission.updated") {
      perms = perms.filter((x) => x.id !== ev.data.id);
      if (!ev.data.decision) perms.push(ev.data);
    }
  }
  if (state.todosOf !== ALL_KEY) state.lane = null; // the first load: a phone opens on what needs attention
  else todos.keepNewer(state.todos); // a save's reply that came while the lists were read is newer
  state.todos = todos;
  state.todosOf = ALL_KEY;
  state.perms = perms;
  renderPerms(); // draws the board too
  if (state.detail) renderDetail();
}

// onAllBoard reports whether event ev from computer m is about a task the
// all-projects board has: one of its projects', shown or not (a hidden
// project's tasks stay current, for when it is shown again).
export const onAllBoard = (ev, m) => state.all && allProject(ev.project_id)?.machine === m.name;

// ---- the project filter and Group by project

function saveHidden() { store.setJSON(HIDDEN, [...all.hidden]); }

// toggleProject shows or hides project id (the Projects filter), then
// draws what it filters again (onChange).
function toggleProject(id, onChange) {
  if (!all.hidden.delete(id)) all.hidden.add(id);
  saveHidden();
  onChange();
}

// showEvery clears the Projects filter (also a page's empty state's button).
export function showEvery(onChange = boardChanged) {
  all.hidden.clear();
  saveHidden();
  onChange();
}

// boardChanged draws the board again after the Projects filter changed: an
// empty lane gives way to one with tasks, as with the other filters.
function boardChanged() {
  state.lane = null;
  renderBoard();
}

export function setGrouping(on = !all.group) {
  all.group = on;
  store.setFlag(GROUP, on);
  renderBoard();
  changed("replace");
}

// counts are the tasks the board has of each project, by id, as its
// columns would show them (without the Projects filter).
function counts(items) {
  const n = new Map();
  for (const list of Object.values(items)) for (const t of list) n.set(t.project_id, (n.get(t.project_id) || 0) + 1);
  return n;
}

// projectMenu drops down the projects with a box each, ticked for those
// shown, and a note of each (notes(): by id, as the menu opens or changes);
// a pick leaves the menu open, to pick more.
function projectMenu(anchor, { onChange, notes }) {
  return popMenu(anchor, () => {
    const n = notes?.(), list = allProjects();
    const keep = { keep: true, box: true };
    return [list.map((p) => [projectIcon(p, h("span", { class: "side-project-icon all-chip-icon", "aria-hidden": "true" })), p.name,
      () => toggleProject(p.id, onChange), { ...keep, checked: !all.hidden.has(p.id), note: n ? String(n.get(p.id) || 0) : undefined }]),
    all.hidden.size ? [["eye", `Show all ${list.length}`, () => showEvery(onChange), { keep: true }]] : []];
  }, { heading: "Projects" });
}

// projectFilterChip is the Projects filter's button: the All projects board
// and the Releases page (releasesview.js) share it, and what it hides. It
// names the project when only one shows, else how many show. onChange draws
// the page again after a change; notes, if given, are a number beside each
// project in the menu (the board's tasks).
export function projectFilterChip({ onChange, notes = null }) {
  const list = allProjects();
  const shown = list.filter((p) => !all.hidden.has(p.id));
  const label = shown.length === list.length ? "Projects" : shown.length === 1 ? shown[0].name : `${shown.length} of ${list.length} projects`;
  return h("button", {
    type: "button", class: "filter-chip project-filter-pick", "aria-haspopup": "menu", "aria-expanded": "false",
    "aria-pressed": String(shown.length !== list.length), "aria-label": `Projects shown: ${shown.length} of ${list.length}`,
    onclick: (e) => projectMenu(e.currentTarget, { onChange, notes }),
  }, ico("repo"), h("span", { class: "project-filter-name" }, label), ico("down"));
}

// openProjectSettings opens project p's settings: on its own board, as
// Project settings acts on the open project.
export const openProjectSettings = (p) => goTo("settings", undefined, p);

// settingsMenu drops down the board's projects, from the ⋮ menu's Project
// settings…: a pick opens that project's settings.
function settingsMenu() {
  const anchor = $("#project-menu > summary");
  return popMenu(anchor, [allProjects().map((p) => [projectIcon(p, h("span", { class: "side-project-icon all-chip-icon", "aria-hidden": "true" })), p.name,
    () => openProjectSettings(p)])], { heading: "Project settings" });
}
$("#pm-all-settings").addEventListener("click", attempt(settingsMenu));

// renderAllBar draws Projects (the project filter, in the board's filters)
// and Group by project, on the all-projects board only. items: laneItems(true)-like
// lists (every task the columns would show, the Projects filter aside). It
// reports whether Projects shows.
export function renderAllBar(items) {
  const el = $("#project-filter"), group = $("#all-group");
  el.hidden = group.hidden = !state.all;
  if (!state.all) { el.replaceChildren(); return false; }
  group.setAttribute("aria-pressed", String(all.group));
  group.title = all.group ? "Show every project's tasks together" : "Split the board into a row per project";
  el.replaceChildren(projectFilterChip({ onChange: boardChanged, notes: () => counts(items) }));
  return true;
}
$("#all-group").addEventListener("click", () => setGrouping());

// ---- the cards

// cardProject is task t's project on the all-projects board, or null.
export const cardProject = (t) => (state.all ? allProject(t.project_id) : null);

// cardStyle gives a card on the all-projects board its project's color, for its stripe.
export function cardClass(t) {
  const p = cardProject(t);
  return p ? { cls: " all-card", style: p.color ? `--project: ${p.color}` : null } : { cls: "", style: null };
}

// headProject is the project a card names in its head: on the all-projects
// board, not in Group by project, whose row says which project it is.
const headProject = (t) => (all.group ? null : cardProject(t));

// projectHead is the small line at the top of the card with its project's
// icon and name: color isn't enough to tell projects apart. Screen readers
// hear it with the title instead (projectLabel).
export function projectHead(t) {
  const p = headProject(t);
  if (!p) return null;
  return h("span", { class: "all-card-head", title: `In ${p.name}`, "aria-hidden": "true" },
    projectIcon(p, h("span", { class: "side-project-icon all-head-icon", "aria-hidden": "true" })),
    h("span", { class: "all-head-name" }, p.name));
}

// projectLabel is the project in the card title's accessible name.
export function projectLabel(t) {
  const p = headProject(t);
  return p ? h("span", { class: "sr-only" }, `, in ${p.name}`) : null;
}

// rowFolded reports whether project id's row (Group by project) is collapsed:
// its head only, with its count in each column. Kept in this browser.
export const rowFolded = (id) => all.folded.has(id);

// toggleRow collapses project id's row, or opens it again.
export function toggleRow(id) {
  if (!all.folded.delete(id)) all.folded.add(id);
  store.setJSON(FOLDED, [...all.folded]);
  renderBoard();
}

// laneCounts is a collapsed row's tasks in each column, in the board's order
// and words ("Drafts 2 · Queued 3"), leaving out the empty ones.
export function laneCounts(items) {
  const parts = LANES.map((l) => [l, laneCount(l.key, items[l.key] || [])]).filter(([, n]) => n).map(([l, n]) => `${l.label} ${n}`);
  return parts.length ? parts.join(" · ") : "No tasks";
}

// swimHead is the head of project p's row in Group by project (r: a swimRows
// row): its icon, name and color, how many tasks it has, its settings, and
// New task in it.
// The whole head collapses the row and opens it again; its button (in the
// heading, controls: the id of the row's columns) is the one keys reach. A
// collapsed row's head counts its tasks in each column instead of in all.
export function swimHead(r, controls, newTask) {
  const { p } = r, folded = rowFolded(p.id);
  const add = attempt(() => newTask(p));
  return h("header", { class: "swim-head", onclick: () => toggleRow(p.id) },
    h("h3", { class: "swim-title" }, h("button", {
      type: "button", class: "swim-toggle", "aria-expanded": String(!folded), "aria-controls": controls,
      title: folded ? `Show ${p.name}'s tasks` : `Collapse ${p.name}`,
    }, ico("down"), // the chevron: turns while the row is collapsed
    projectIcon(p, h("span", { class: "side-project-icon swim-icon", "aria-hidden": "true" })),
    h("span", { class: "swim-name" }, p.name),
    h("span", { class: "n" }, folded ? laneCounts(r.items) : plural(r.n, "task")))),
    // Its own actions, not the head's.
    ib({ type: "button", class: "icon-btn swim-settings", title: `${p.name}: Project settings`, "aria-label": `${p.name}: Project settings`, onclick: (e) => { e.stopPropagation(); attempt(() => openProjectSettings(p))(e); } }, "settings"),
    ib({ type: "button", class: "icon-btn swim-new", title: `New task in ${p.name}`, "aria-label": `New task in ${p.name}`, onclick: (e) => { e.stopPropagation(); add(e); } }, "plus"));
}

// swimRows splits the lanes' items into one per project, in name order:
// [{ p, items, n }] (n: its tasks, as the columns count them), only the
// projects shown that have a task (or a group). On a phone, which shows one
// lane, only those with a task in it (lane), or collapsed (its head counts
// every column's).
export function swimRows(items, lane) {
  const rows = new Map(shownProjects().map((p) => [p.id, { p, items: Object.fromEntries(Object.keys(items).map((k) => [k, []])), n: 0 }]));
  for (const [k, list] of Object.entries(items)) {
    for (const t of list) rows.get(t.project_id)?.items[k].push(t);
  }
  for (const r of rows.values()) r.n = Object.entries(r.items).reduce((n, [k, list]) => n + laneCount(k, list), 0);
  return [...rows.values()].filter((r) => Object.values(r.items).some((l) => l.length) && (desktop.matches || rowFolded(r.p.id) || r.items[lane]?.length));
}

// crossDrop says, as a toast, that a card can't be dropped in another
// project's row: a task stays in its project.
export function crossDrop(t, pid) {
  const from = allProject(t.project_id), to = allProject(pid);
  toast(`“${t.title || "This task"}” is in ${from?.name || "another project"}: drag it within its own row.`,
    { head: `A task can't move to ${to?.name || "another project"}`, tone: "error", icon: "alert" });
}

// ---- New task's project

// newTaskProject is the project New task files into on the all-projects
// board: the only one shown, when the Projects filter leaves one; else the open task's;
// else chat's, the project the open chat pane shows (todos.js passes it in from
// chatpane.js's viewedChatProject, which imports this file); else the last one a
// task was added to from here; else the first.
export function newTaskProject(chat = null) {
  const shown = shownProjects();
  if (shown.length === 1) return shown[0];
  if (state.project && allProject(state.project.id)) return state.project;
  const viewed = chat && allProject(chat.id);
  if (viewed) return viewed;
  const last = allProject(store.get(NEW));
  return last || shown[0] || allProjects()[0] || null;
}
// usedForNewTask remembers p for the next New task here.
export function usedForNewTask(p) { if (p) store.set(NEW, p.id); }

// projectOptions fills select with the board's projects, sel picked.
export function projectOptions(select, sel) {
  select.replaceChildren(...allProjects().map((p) => h("option", { value: p.id }, p.name)));
  if (sel) select.value = sel.id;
}

// ---- the chat's project

// chatProject is the project the chat's project tab talks to on the
// all-projects board: the open task's, else the one picked for it.
export function chatProject() {
  if (!state.all) return state.project;
  return state.project || allProject(store.get(CHAT)) || newTaskProject();
}

// renderChatAllBar says, above the project chat on the all-projects board,
// which project it is in: the open task's (it follows the task), or the one
// picked here with none open.
export function renderChatAllBar(projectTab) {
  const bar = $("#chat-all-bar");
  bar.hidden = !state.all || !projectTab;
  if (bar.hidden) { bar.replaceChildren(); return; }
  const p = chatProject();
  if (state.project) {
    bar.replaceChildren(ico("repo"), h("span", {}, "Chatting in ", h("strong", {}, p.name), ", the open task's project"));
    return;
  }
  const sel = h("select", { id: "chat-all-pick", "aria-label": "The project this chat is in" });
  projectOptions(sel, p);
  sel.addEventListener("change", () => {
    store.set(CHAT, sel.value);
    document.dispatchEvent(new Event("dash:chat-project"));
  });
  bar.replaceChildren(h("label", { for: "chat-all-pick" }, "Chatting in"), sel,
    h("span", { class: "hint" }, "Open a task to chat in its project"));
}

// ---- the board's empty states

// allEmpty is what the all-projects board says instead of empty columns:
// no tasks in any project, or every project hidden.
export function allEmpty(newTask) {
  if (!shownProjects().length) {
    return [h("p", { class: "empty-title" }, "Every project is hidden"),
      h("p", {}, "Tick a project under Projects above to show its tasks."),
      h("div", { class: "empty-actions" }, ib({ class: "btn primary", onclick: () => showEvery() }, "eye", "Show every project"))];
  }
  return [h("p", { class: "empty-title" }, "No tasks yet"),
    h("p", {}, "None of the projects shown has a task. Add one, in the project you pick."),
    h("div", { class: "empty-actions" }, ib({ class: "btn primary", onclick: () => newTask() }, "plus", "New task"))];
}

// olderNote says where the tasks GET /api/todos leaves out are: merged
// tasks older than a week, and a project's drafts and failed tasks past its
// newest 50 of each. They are on each project's own board.
export function olderNote() {
  if (!state.all) return null;
  const parts = [];
  if (all.older) parts.push(plural(all.older, "older merged task"));
  if (all.drafts) parts.push(plural(all.drafts, "older draft"));
  if (all.failed) parts.push(plural(all.failed, "older failed task"));
  if (!parts.length) return null;
  const n = all.older + all.drafts + all.failed;
  const list = parts.length > 1 ? `${parts.slice(0, -1).join(", ")} and ${parts.at(-1)}` : parts[0];
  return h("p", { class: "hint all-older" }, `${list} ${n === 1 ? "is" : "are"} on ${n === 1 ? "its project's" : "each project's"} own board.`);
}
