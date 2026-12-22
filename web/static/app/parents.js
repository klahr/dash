import { h, ib, ico, plural } from "./dom.js";
import { api } from "./api.js";
import { ask, attempt, openSheet, toast } from "./dialogs.js";
import { LANES, state, taskProject } from "./state.js";
import * as store from "./store.js";
import { renderBoard, title } from "./branches.js";
import { cardClass, projectHead, projectLabel } from "./allboard.js";
import { countLane, foldKey, foldOpen, groupColor, headCount, statusBar } from "../grouplogic.js";
import { popMenu } from "./popmenu.js";
import { groupAndCombine } from "./groupcombine.js";
import { SEVERITIES } from "./tags.js";
import { cap } from "../textcase.js";

// ------------------------------------------------------------------ parent tasks
// A parent task (kind "parent") groups related tasks on the Board. It never
// runs, and it closes on its own once its tasks are all merged or deleted
// (the server does: store/parents.go). A group shows in every column it has
// tasks in (grouplogic.js): a compact header there, its title and how many
// of its tasks are in that column ("2 of 5"), with those tasks under it.
// Every task stays in its own column. The header's status bar has a segment
// per status; a press on one shows the group's header in that column. A
// press on the header opens or closes it in its column, remembered in this
// browser per group and column: closed at first.
// A group with no tasks yet shows in Drafts.

export const isParent = (t) => t?.kind === "parent";

// parentOf is t's parent, while it is open (a draft) and on the board; else null.
export function parentOf(t) {
  const p = t?.parent_id ? state.todos.get(t.parent_id) : null;
  return isParent(p) && p.status === "draft" ? p : null;
}

// groupOf is the group whose header t shows under on the board, or null.
export function groupOf(t) {
  const p = t?.parent_id && !isParent(t) ? state.todos.get(t.parent_id) : null;
  return isParent(p) ? p : null;
}

// nested reports whether t shows under a group's header.
export const nested = (t) => !!groupOf(t);

// childrenOf are parent id's children on the board, any status.
export const childrenOf = (id) => [...state.todos.values()].filter((t) => t.parent_id === id && !isParent(t));

// ---- open or closed, per group and column, in this browser
const FOLD_KEY = "dash.groupFold";
// Before, a group was open or closed in Drafts only (dash.parentsOpen).
const fold = store.getJSON(FOLD_KEY, null)
  || Object.fromEntries(store.getJSON("dash.parentsOpen", []).map((id) => [foldKey(id, "draft"), true]));
// state.revealed are groups opened for the moment (a scan run's drafts
// picked), not remembered; forced those opened by a filter matching a task
// in them (set by the board, laneItems).
let forced = new Set();
export const setForcedOpen = (ids) => { forced = ids; };
export const groupOpen = (id, lane) => forced.has(id) || state.revealed.has(id) || foldOpen(fold, id, lane);

function saveFold() {
  // Forget groups that are gone, so the list doesn't grow for ever.
  if (state.todos.size && state.todosOf) {
    for (const k of Object.keys(fold)) if (!state.todos.has(k.slice(0, k.lastIndexOf(":")))) delete fold[k];
  }
  store.setJSON(FOLD_KEY, fold);
}
export function setGroupOpen(id, lane, on) {
  fold[foldKey(id, lane)] = on;
  if (!on) state.revealed.delete(id);
  saveFold();
}
function forgetGroup(id) {
  for (const k of Object.keys(fold)) if (k.startsWith(`${id}:`)) delete fold[k];
  state.revealed.delete(id);
  saveFold();
}
export function toggleGroup(id, lane) {
  setGroupOpen(id, lane, !groupOpen(id, lane));
  renderBoard();
}

// ---- the headers on the board, as laneItems last drew them
// heads: by column key, nestLane's headers (group id → { n, open }).
let heads = {};
export const setHeads = (h) => { heads = h; };
// laneCount is how many tasks column key's items hold, as its head counts them.
export const laneCount = (key, items) => countLane(items, heads[key]);
// headLanes are the columns group id has a header in, in the board's order.
export const headLanes = (id) => LANES.map((l) => l.key).filter((k) => heads[k]?.has(id));

// childSeverity is t's severity: its issues' worst, else a severity tag ("" for none).
function childSeverity(t) {
  let w = "";
  const rank = (s) => { const i = SEVERITIES.indexOf(s); return i < 0 ? 99 : i; };
  for (const i of t.finding?.issues || []) if (!w || rank(i.severity) < rank(w)) w = i.severity;
  if (w) return w;
  for (const x of t.tags || []) { const s = x.toLowerCase(); if (SEVERITIES.includes(s) && (!w || rank(s) < rank(w))) w = s; }
  return w;
}

// worstSeverity is the worst severity of tasks kids ("" for none).
function worstSeverity(kids) {
  let sev = "";
  for (const k of kids) {
    const s = childSeverity(k);
    if (s && (!sev || SEVERITIES.indexOf(s) < SEVERITIES.indexOf(sev))) sev = s;
  }
  return sev;
}

// ---- the group's header
// renaming is the group whose title is being edited on its header (a new
// one, just made by dropping a draft onto another), in column lane (unset:
// its first header): it stays an input however often the board is drawn
// meanwhile.
let renaming = null;
export function renameOnCard(id, lane = "") {
  renaming = { id, lane, value: state.todos.get(id)?.title || "" };
  renderBoard();
}

function titleInput() {
  const r = renaming;
  // The board is redrawn while the name is typed (live events): the input
  // drawn last time keeps the caret and selection, which this one takes over.
  const prev = r.input;
  if (prev?.dataset.focused && prev.selectionStart != null) r.sel = [prev.selectionStart, prev.selectionEnd, prev.selectionDirection];
  const input = r.input = h("input", {
    class: "parent-title-input", value: r.value, "aria-label": "Name of the group", maxlength: 200,
    onpointerdown: (e) => e.stopPropagation(), onclick: (e) => e.stopPropagation(),
    oninput: (e) => { r.value = e.target.value; },
    onkeydown: (e) => {
      if (e.isComposing) return;
      e.stopPropagation(); // not the board's keys
      if (e.key === "Enter") { e.preventDefault(); finishRename(true); }
      else if (e.key === "Escape") { e.preventDefault(); finishRename(false); }
    },
    onfocus: () => { input.dataset.focused = "1"; },
    // A blur from a redraw taking this input off the page is not the user leaving it.
    onblur: () => {
      if (!input.isConnected) return;
      setTimeout(() => { if (renaming === r && document.activeElement !== input) finishRename(true); });
    },
  });
  // Focused once it is on the page (the board is drawn after this returns,
  // so before the next key): all of the name selected when the rename
  // starts, else the caret and selection where they were.
  const place = () => {
    if (renaming !== r || !input.isConnected || document.activeElement === input) return;
    input.focus();
    if (r.sel) input.setSelectionRange(...r.sel); else input.select();
  };
  queueMicrotask(() => { if (input.isConnected) place(); else requestAnimationFrame(place); });
  return input;
}

const finishRename = attempt(async (save) => {
  const r = renaming;
  if (!r) return;
  renaming = null;
  const t = state.todos.get(r.id);
  const v = r.value.trim();
  if (save && t && v && v !== t.title) await saveParent(t, { title: v });
  renderBoard();
  document.querySelector(`${r.lane ? `.col[data-lane="${r.lane}"] ` : ""}.todo[data-id="${CSS.escape(r.id)}"] .todo-open`)?.focus();
});

async function saveParent(t, changes) {
  const saved = await api("PATCH", `/api/todos/${t.id}`, changes);
  if (saved?.id && state.todos.has(saved.id)) { state.todos.set(saved.id, saved); renderBoard(); }
}

// parentCard is group t's header in column lane: a chevron and its title
// (a press opens or closes it in this column), how many of its tasks are in
// the column of all of them, its status bar, their worst severity, and ⋯
// with its actions. cls are the card's classes the board gives every card
// (cursor, selected); edit: whether this is the group's first header, where
// a new name is typed unless Rename was picked on another.
export function parentCard(t, lane, cls = "", edit = false) {
  const kids = childrenOf(t.id);
  const open = groupOpen(t.id, lane);
  const n = heads[lane]?.get(t.id)?.n ?? 0;
  const editing = renaming?.id === t.id && (renaming.lane ? renaming.lane === lane : edit);
  const sev = worstSeverity(kids);
  // On the all-projects board: its project's stripe and head line, as a task's card has.
  const own = cardClass(t);
  // Its own colour (a stripe at its left, and its tasks' line: style.css), the same in every column.
  const style = [own.style, groupColor(t.id)].filter(Boolean).join("; ");
  return h("div", {
    class: `todo parent-card s-${lane === "done" ? "merged" : lane}${open ? " open" : ""}${cls}${own.cls}`,
    style, "data-id": t.id, "data-project": t.project_id, "data-flip": `${t.id}:${lane}`,
    onclick: (e) => { if (!e.target.closest("a, button:not(.todo-open), label, input")) toggleGroup(t.id, lane); },
  },
  h("span", { class: "node", "aria-hidden": "true" }),
  h("span", { class: "todo-main" },
    projectHead(t),
    editing ? titleInput() : h("button", {
      type: "button", class: "todo-open parent-toggle", "aria-expanded": String(open),
      title: `${open ? "Collapse" : "Expand"} the group here${t.prompt ? `\n${t.prompt.split("\n")[0]}` : ""}`,
    }, h("span", { class: "parent-chevron", "aria-hidden": "true" }, ico("chevron-right")),
    h("span", { class: "todo-title" }, title(t)),
    h("span", { class: "parent-of" }, headCount(n, kids.length)), projectLabel(t)),
    groupBar(t, kids)),
  h("span", { class: "todo-side" },
    sev ? h("span", { class: `tag-chip sev sev-${sev}` }, cap(sev)) : null,
    ib({ type: "button", class: "icon-btn parent-menu", "aria-label": `Actions for ${title(t)}`, title: "Group actions", "aria-haspopup": "menu",
      onpointerdown: (e) => e.stopPropagation(),
      onclick: (e) => { e.stopPropagation(); parentMenu(t, e.currentTarget, lane); } }, "more")));
}

// groupBar is group t's status bar: a segment per status its tasks kids
// have, as wide as its share, in that status's colour. A press on one shows
// the group's header in that status's column. The counts are in words under
// it, so no status is told by its colour alone (hidden from screen readers,
// which get them from the bar's name).
function groupBar(t, kids) {
  const bar = statusBar(kids);
  if (!bar.segments.length) return null;
  return [h("span", { class: "group-bar", role: "group", "aria-label": bar.text, title: bar.text },
    bar.segments.map((s) => h("button", {
      type: "button", class: `group-seg s-${s.status}`, style: `flex-grow: ${s.n}`,
      "aria-label": `${s.words}: show them`, title: s.words,
      onpointerdown: (e) => e.stopPropagation(),
      onclick: (e) => { e.stopPropagation(); showGroup(t.id, s.lane); },
    }))),
  h("span", { class: "group-bar-text", "aria-hidden": "true" }, bar.text)];
}

// showGroup shows group id's header in column lane (on a phone, that
// column), scrolled to and briefly highlighted.
export function showGroup(id, lane) {
  state.lane = lane;
  renderBoard();
  const el = document.querySelector(`#board .col[data-lane="${CSS.escape(lane)}"] .parent-item[data-id="${CSS.escape(id)}"] .parent-card`);
  if (!el) return;
  el.scrollIntoView({ block: "nearest", inline: "nearest" });
  el.classList.remove("flash");
  void el.offsetWidth; // restart the highlight
  el.classList.add("flash");
  el.addEventListener("animationend", () => el.classList.remove("flash"), { once: true });
}

// showParent shows group id on the board (from a link to it): its header in
// the column shown, if it has one there, else in its first, opened.
export function showParent(id) {
  const p = state.todos.get(id);
  if (!isParent(p)) return;
  renderBoard(); // heads as the board is now
  const lanes = headLanes(id);
  const lane = lanes.includes(state.lane) ? state.lane : lanes[0];
  if (!lane) return;
  setGroupOpen(id, lane, true);
  showGroup(id, lane);
}

// ---- actions
function parentMenu(t, anchor, lane) {
  const kids = childrenOf(t.id);
  const drafts = kids.filter((k) => k.status === "draft");
  return popMenu(anchor, [
    [["queue", drafts.length ? `Queue all ${drafts.length}` : "Queue all", attempt(() => queueAll(t)), { disabled: !drafts.length, note: drafts.length ? "" : "No drafts" }],
      ["box", "Combine…", attempt(() => groupAndCombine(drafts.map((k) => k.id), anchor)), { disabled: drafts.length < 2, note: drafts.length < 2 ? "Two drafts or more" : "", title: "Group & combine these drafts" }]],
    [["edit", "Rename", () => renameOnCard(t.id, lane)],
      ["comment", t.prompt ? "Edit description…" : "Add description…", attempt(() => describe(t))]],
    [["redo", "Ungroup", attempt(() => ungroup(t)), { title: "Its tasks stand on their own again; the group goes" }],
      ["trash", "Delete all…", attempt(() => deleteParent(t)), { danger: true }]],
  ], { heading: title(t) });
}

export async function queueAll(t) {
  const r = await api("POST", `/api/todos/${t.id}/queue-all`);
  const n = r?.queued?.length || 0;
  if (r?.errors?.length) toast(`Queued ${n}; ${r.errors.length} couldn't be: ${r.errors[0]}`, true);
  else toast(n ? `Queued ${plural(n, "task")}` : "Nothing to queue");
}

async function describe(t) {
  const v = await ask({ title: `Description of ${title(t)}`, input: true, value: t.prompt || "", placeholder: "What these tasks are about (optional)", ok: "Save" });
  if (v === null) return;
  await saveParent(state.todos.get(t.id) || t, { prompt: v });
}

export async function ungroup(t) {
  await api("POST", `/api/todos/${t.id}/ungroup`);
  forgetGroup(t.id);
  toast("Ungrouped");
}

// deleteParent asks whether to delete the parent's tasks too, or only the
// group (its tasks stand on their own again).
export async function deleteParent(t) {
  const kids = childrenOf(t.id).filter((k) => k.status !== "merged");
  if (!kids.length) {
    if (!await ask({ title: `Delete the group ${title(t)}?`, body: "It has no open tasks.", ok: "Delete", danger: true })) return;
    await api("DELETE", `/api/todos/${t.id}`);
    return toast("Group deleted");
  }
  const { closed } = openSheet({
    title: `Delete ${title(t)}?`,
    body: [h("p", { class: "hint" }, `It holds ${plural(kids.length, "open task")}. Delete them too, or only the group? `
      + "Deleted tasks lose their worktrees and branches; this can't be undone.")],
    footer: [h("button", { class: "btn", value: "ungroup" }, "Only the group"),
      ib({ class: "btn danger", value: "delete" }, "trash", `Delete ${plural(kids.length, "task")}`)],
  });
  const choice = await closed;
  if (choice === "ungroup") return ungroup(t);
  if (choice !== "delete") return;
  await api("DELETE", `/api/todos/${t.id}?children=delete`);
  forgetGroup(t.id);
  toast(`Deleted ${plural(kids.length, "task")} and the group`);
}

// groupChoices are draft t's choices in its own menu (detail.js), opened from
// anchor: the same moves as dragging it into a group, or out of its own.
// None for a task that isn't a draft, as only drafts are dragged so.
export function groupChoices(t, anchor) {
  if (t.status !== "draft" || isParent(t)) return [];
  const own = parentOf(t);
  const others = [...state.todos.values()]
    .filter((p) => isParent(p) && p.status === "draft" && p.project_id === t.project_id && p.id !== t.parent_id)
    .sort((a, b) => title(a).localeCompare(title(b)));
  const choices = [];
  if (others.length) {
    choices.push(["box", "Move to group…", () => popMenu(anchor,
      [others.map((p) => ["box", title(p), () => groupOnto(t, p), { title: title(p) }])], { heading: "Move to group" })]);
  }
  if (own) {
    choices.push(["x", "Take out of group", async () => {
      await moveToParent(t, "");
      toast(`Taken out of ${title(own)}`);
    }, { title: `Take it out of ${title(own)}` }]);
  }
  return choices;
}

// ---- grouping, by dragging (dnd.js) or from a draft's menu (groupChoices)
// groupOnto groups draft t with draft (or parent) onto: into onto's parent,
// or onto itself if it is one; else both go into a new parent named after
// onto, renamed on its card at once.
export async function groupOnto(t, onto) {
  const pid = t.project_id;
  const parent = isParent(onto) ? onto : parentOf(onto);
  const body = parent ? { ids: [t.id], parent_id: parent.id } : { ids: [onto.id, t.id], title: title(onto).slice(0, 80) };
  const p = await api("POST", `/api/projects/${pid}/todos/group-into`, body, prefixOf(t));
  if (!p?.id) return;
  state.todos.set(p.id, p);
  for (const id of body.ids) { const x = state.todos.get(id); if (x) state.todos.set(id, { ...x, parent_id: p.id }); }
  if (parent) {
    setGroupOpen(p.id, "draft", true);
    renderBoard();
    toast(`Added to ${title(p)}`);
  } else {
    renameOnCard(p.id);
  }
}

// moveToParent puts t under parent pid ("": out of its parent; one left
// alone there stands alone too, as the server does).
export async function moveToParent(t, pid) {
  const saved = await api("PUT", `/api/todos/${t.id}/parent`, { parent_id: pid }, prefixOf(t));
  if (saved?.id) state.todos.set(saved.id, saved);
  if (pid) setGroupOpen(pid, "draft", true);
  renderBoard();
}

const prefixOf = (t) => taskProject(t)?.prefix || "";

// The parent key for Enter and Space on the board: open or close its
// header in column lane.
export function parentKey(t, lane) {
  if (!isParent(t)) return false;
  toggleGroup(t.id, lane);
  return true;
}
