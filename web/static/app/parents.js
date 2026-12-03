import { h, ib, ico, plural } from "./dom.js";
import { api } from "./api.js";
import { ask, attempt, openSheet, toast } from "./dialogs.js";
import { LANES, state, taskProject } from "./state.js";
import * as store from "./store.js";
import { renderBoard, title } from "./branches.js";
import { popMenu } from "./popmenu.js";
import { groupAndCombine } from "./groupcombine.js";
import { SEVERITIES } from "./tags.js";

// ------------------------------------------------------------------ parent tasks
// A parent task (kind "parent") groups related tasks on the Board under one
// card in Drafts that opens and closes. It never runs: its status is its
// children's ("3 drafts · 1 running · 2 done"), and it closes on its own
// once they are all merged or deleted (the server does: store/parents.go).
// Open, its draft children show in place under it, indented; a child that
// leaves Drafts is a card of its own in its lane, labelled "in <parent>".
// A parent queued as one (Queue all) is held (held: true): its tasks stay
// under it whatever their status, and its card follows them (parentLane):
// it is in the lane of the least advanced of them, so in Running once they
// all run, and in Done once they are all merged. Whether a parent is open is
// remembered in this browser; a new one starts closed.

export const isParent = (t) => t?.kind === "parent";

// parentOf is t's parent, while it is open (a draft) and on the board; else null.
export function parentOf(t) {
  const p = t?.parent_id ? state.todos.get(t.parent_id) : null;
  return isParent(p) && p.status === "draft" ? p : null;
}

// holderOf is the parent whose card t shows under on the board, or null:
// an open parent, for a draft or for any task of a held one; a held
// parent closed with all its tasks merged, in Done.
export function holderOf(t) {
  const p = t?.parent_id && !isParent(t) ? state.todos.get(t.parent_id) : null;
  if (!isParent(p)) return null;
  if (p.status === "draft") return t.status === "draft" || p.held ? p : null;
  return p.held && p.status === "merged" ? p : null;
}

// parentLane is the key of the lane parent p's card is in: Drafts, but for
// a held one, whose card follows its tasks: the lane of the least advanced
// of them (all running: Running; one in review, the rest merged: Review),
// Done once it has closed.
export function parentLane(p) {
  if (p.status === "merged") return "done";
  if (!p.held) return "draft";
  let i = -1;
  for (const k of childrenOf(p.id)) {
    const j = LANES.findIndex((l) => l.statuses.includes(k.status));
    if (j >= 0 && (i < 0 || j < i)) i = j;
  }
  return i < 0 ? "draft" : LANES[i].key;
}

// nested reports whether t shows inside its parent's card list (holderOf).
export const nested = (t) => !!holderOf(t);

// childrenOf are parent id's children on the board, any status.
export const childrenOf = (id) => [...state.todos.values()].filter((t) => t.parent_id === id && !isParent(t));

// ---- open or closed, per parent, in this browser
const OPEN_KEY = "dash.parentsOpen";
const openSet = new Set(store.getJSON(OPEN_KEY, []));
export const parentOpen = (id) => openSet.has(id) || state.revealed.has(id);
export function setParentOpen(id, on) {
  if (on) openSet.add(id); else { openSet.delete(id); state.revealed.delete(id); }
  // Forget parents that are gone, so the list doesn't grow for ever.
  for (const x of openSet) if (state.todos.size && !state.todos.has(x) && state.todosOf) openSet.delete(x);
  store.setJSON(OPEN_KEY, [...openSet]);
}
export function toggleParent(id) {
  setParentOpen(id, !parentOpen(id));
  renderBoard();
}
// state.revealed are parents opened for the moment (a scan run's drafts
// picked), not remembered.

// ---- status from the children
const STATUS_WORDS = [
  ["draft", "draft", "drafts"], ["queued", "queued", "queued"], ["in_progress", "running", "running"],
  ["review", "in review", "in review"], ["merging", "merging", "merging"], ["failed", "failed", "failed"], ["merged", "done", "done"],
];

// childSeverity is t's severity: its issues' worst, else a severity tag ("" for none).
function childSeverity(t) {
  let w = "";
  const rank = (s) => { const i = SEVERITIES.indexOf(s); return i < 0 ? 99 : i; };
  for (const i of t.finding?.issues || []) if (!w || rank(i.severity) < rank(w)) w = i.severity;
  if (w) return w;
  for (const x of t.tags || []) { const s = x.toLowerCase(); if (SEVERITIES.includes(s) && (!w || rank(s) < rank(w))) w = s; }
  return w;
}

// rollup is a parent's status from its children kids (as model.ParentRollup).
export function rollup(kids) {
  const counts = {};
  let sev = "";
  for (const k of kids) {
    counts[k.status] = (counts[k.status] || 0) + 1;
    const s = childSeverity(k);
    if (s && (!sev || SEVERITIES.indexOf(s) < SEVERITIES.indexOf(sev))) sev = s;
  }
  const parts = STATUS_WORDS.filter(([s]) => counts[s]).map(([s, one, many]) => `${counts[s]} ${counts[s] === 1 ? one : many}`);
  return { counts, severity: sev, summary: parts.join(" · ") || "No tasks yet" };
}

// ---- the parent's card
// renaming is the parent whose title is being edited on its card (a new
// one, just made by dropping a draft onto another): it stays an input
// however often the board is drawn meanwhile.
let renaming = null;
export function renameOnCard(id) {
  renaming = { id, value: state.todos.get(id)?.title || "" };
  renderBoard();
}

function titleInput(t) {
  const r = renaming;
  const input = h("input", {
    class: "parent-title-input", value: r.value, "aria-label": "Name of the group", maxlength: 200,
    onpointerdown: (e) => e.stopPropagation(), onclick: (e) => e.stopPropagation(),
    oninput: (e) => { r.value = e.target.value; },
    onkeydown: (e) => {
      if (e.isComposing) return;
      e.stopPropagation(); // not the board's keys
      if (e.key === "Enter") { e.preventDefault(); finishRename(true); }
      else if (e.key === "Escape") { e.preventDefault(); finishRename(false); }
    },
    onblur: () => setTimeout(() => { if (renaming === r && document.activeElement !== input) finishRename(true); }),
  });
  // Focused once it is on the page (the board is drawn after this returns).
  requestAnimationFrame(() => { if (input.isConnected && document.activeElement !== input) { input.focus(); input.select(); } });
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
  document.querySelector(`.todo[data-id="${CSS.escape(r.id)}"] .todo-open`)?.focus();
});

async function saveParent(t, changes) {
  const saved = await api("PATCH", `/api/todos/${t.id}`, changes);
  if (saved?.id && state.todos.has(saved.id)) { state.todos.set(saved.id, saved); renderBoard(); }
}

// parentCard is parent t's card in Drafts: its title with a chevron (a
// press opens or closes it), how many tasks it has, their worst severity,
// their status in words, and ⋯ with its actions. cls are the card's
// classes the board gives every card (cursor, selected).
export function parentCard(t, cls = "", forced = false) {
  const kids = childrenOf(t.id);
  const r = rollup(kids);
  const open = forced || parentOpen(t.id);
  const lane = parentLane(t);
  const editing = renaming?.id === t.id;
  return h("div", {
    class: `todo parent-card s-${lane === "done" ? "merged" : lane}${t.held ? " held" : ""}${open ? " open" : ""}${cls}`, "data-id": t.id, "data-project": t.project_id,
    onclick: (e) => { if (!e.target.closest("a, button:not(.todo-open), label, input")) toggleParent(t.id); },
  },
  h("span", { class: "node", "aria-hidden": "true" }),
  h("span", { class: "todo-main" },
    editing ? titleInput(t) : h("button", {
      type: "button", class: "todo-open parent-toggle", "aria-expanded": String(open),
      title: open ? "Close the group" : "Open the group",
    }, h("span", { class: "parent-chevron", "aria-hidden": "true" }, ico("chevron-right")),
    h("span", { class: "todo-title" }, title(t))),
    h("span", { class: "todo-sub parent-summary" }, r.summary),
    t.prompt ? h("span", { class: "todo-sub parent-desc" }, t.prompt.split("\n")[0]) : null),
  h("span", { class: "todo-side" },
    t.held && t.status === "draft" ? h("span", { class: "meta-chip parent-held", title: "Queued as a group: its tasks stay together on its card, which moves with them" }, ico("queue"), "queued") : null,
    h("span", { class: "parent-count", title: plural(kids.length, "task") }, ico("box"), String(kids.length)),
    r.severity ? h("span", { class: `tag-chip sev sev-${r.severity}` }, r.severity) : null,
    ib({ type: "button", class: "icon-btn parent-menu", "aria-label": `Actions for ${title(t)}`, title: "Group actions", "aria-haspopup": "menu",
      onpointerdown: (e) => e.stopPropagation(),
      onclick: (e) => { e.stopPropagation(); parentMenu(t, e.currentTarget); } }, "more")));
}

// inParent is the small label on a child's card outside Drafts: which
// parent it is in (a press opens that parent on the board).
export function inParent(t) {
  if (nested(t)) return null;
  const p = t.parent_id ? state.todos.get(t.parent_id) : null;
  if (!isParent(p)) return null;
  return h("button", {
    type: "button", class: "in-parent", title: `In the group ${title(p)}`,
    onpointerdown: (e) => e.stopPropagation(),
    onclick: (e) => { e.stopPropagation(); showParent(p.id); },
  }, ico("box"), "in ", h("span", { class: "in-parent-name" }, title(p)));
}

// showParent opens parent id on the board, in its lane (parentLane), and
// scrolls to it.
export function showParent(id) {
  const p = state.todos.get(id);
  if (!isParent(p)) return;
  const done = p.held && p.status === "merged";
  if (p.status === "draft" || done) setParentOpen(id, true);
  state.lane = parentLane(p);
  renderBoard();
  document.querySelector(`.todo[data-id="${CSS.escape(id)}"]`)?.scrollIntoView({ block: "nearest" });
}

// ---- actions
function parentMenu(t, anchor) {
  const kids = childrenOf(t.id);
  const drafts = kids.filter((k) => k.status === "draft");
  return popMenu(anchor, [
    [["queue", drafts.length ? `Queue all ${drafts.length}` : "Queue all", attempt(() => queueAll(t)), { disabled: !drafts.length, note: drafts.length ? "" : "No drafts" }],
      ["box", "Combine…", attempt(() => groupAndCombine(drafts.map((k) => k.id), anchor)), { disabled: drafts.length < 2, note: drafts.length < 2 ? "Two drafts or more" : "", title: "Group & combine these drafts" }]],
    [["edit", "Rename", () => renameOnCard(t.id)],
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
  setParentOpen(t.id, false);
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
  setParentOpen(t.id, false);
  toast(`Deleted ${plural(kids.length, "task")} and the group`);
}

// ---- grouping, by dragging (dnd.js)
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
    setParentOpen(p.id, true);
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
  if (pid) setParentOpen(pid, true);
  renderBoard();
}

const prefixOf = (t) => taskProject(t)?.prefix || "";

// The parent key for Enter and Space on the board: open or close it.
export function parentKey(t) {
  if (!isParent(t)) return false;
  toggleParent(t.id);
  return true;
}
