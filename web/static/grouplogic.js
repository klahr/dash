// The Board's groups (parent tasks, app/parents.js), kept free of the DOM so
// web/grouplogic_test.mjs can test them: which of a column's tasks go under
// which group's header, how many a header counts, and its status bar.
//
// A group shows in every column it has tasks in: a header there, with the
// group's tasks of that column under it (while the header is open). Every
// task stays in its own column.

// BAR are the status bar's segments, in order: a task's status, the key of
// the column it is in, and the words for one and for many.
export const BAR = [
  { status: "draft", lane: "draft", one: "draft", many: "drafts" },
  { status: "queued", lane: "queued", one: "queued", many: "queued" },
  { status: "in_progress", lane: "in_progress", one: "running", many: "running" },
  { status: "review", lane: "review", one: "in review", many: "in review" },
  { status: "merging", lane: "merging", one: "merging", many: "merging" },
  { status: "failed", lane: "review", one: "failed", many: "failed" },
  { status: "merged", lane: "done", one: "done", many: "done" },
];

const isGroup = (t) => t?.kind === "parent";

// statusBar is a group's status bar from its tasks kids: a segment per
// status that has tasks ({ status, lane, n, words }, in BAR's order), and
// the counts in words ("3 drafts, 1 running, 2 done"; "No tasks yet").
export function statusBar(kids) {
  const counts = {};
  for (const k of kids) counts[k.status] = (counts[k.status] || 0) + 1;
  const segments = BAR.filter((b) => counts[b.status]).map((b) => {
    const n = counts[b.status];
    return { status: b.status, lane: b.lane, n, words: `${n} ${n === 1 ? b.one : b.many}` };
  });
  return { segments, total: kids.length, text: segments.map((s) => s.words).join(", ") || "No tasks yet" };
}

// nestLane puts a column's tasks list (in the column's order) under their
// groups' headers. groupOf(t) is the group t shows under (a parent task), or
// null; open(p) says whether p's header is open in this column. A group's
// header goes where its first task in the column would be, followed by all
// its tasks in the column, in order, while it is open. A group in list
// itself (one with no tasks to show) is a header alone. It returns the
// column's items (headers are the groups themselves) and, by group id, its
// header's { n: its tasks in the column, open }.
export function nestLane(list, groupOf, open) {
  const members = new Map(); // group id → its tasks in the column
  for (const t of list) {
    const p = isGroup(t) ? null : groupOf(t);
    if (!p) continue;
    if (!members.has(p.id)) members.set(p.id, []);
    members.get(p.id).push(t);
  }
  const items = [];
  const heads = new Map();
  for (const t of list) {
    const p = isGroup(t) ? t : groupOf(t);
    if (!p) { items.push(t); continue; }
    if (heads.has(p.id)) continue;
    const kids = members.get(p.id) || [];
    const on = open(p);
    heads.set(p.id, { n: kids.length, open: on });
    items.push(p);
    if (on) items.push(...kids);
  }
  return { items, heads };
}

// countLane is how many tasks a column's items (nestLane's, or some of them,
// as one project's row shows) hold: the tasks shown, and those under a
// closed header.
export function countLane(items, heads) {
  let n = 0;
  for (const t of items) {
    if (!isGroup(t)) n++;
    else if (heads?.get(t.id) && !heads.get(t.id).open) n += heads.get(t.id).n;
  }
  return n;
}

// headCount is a header's count: its tasks in the column of all of them
// ("2 of 5"), or "No tasks yet".
export const headCount = (n, total) => (total ? `${n} of ${total}` : "No tasks yet");

// GROUP_HUES is how many colours style.css has for groups (--group-0 …).
export const GROUP_HUES = 8;

// groupHue is the number of group id's colour (0 to GROUP_HUES-1): a hash
// of its id (FNV-1a), so a group has the same colour everywhere, stored nowhere.
export function groupHue(id) {
  let h = 0x811c9dc5;
  for (const c of String(id ?? "")) h = Math.imul(h ^ c.codePointAt(0), 0x01000193);
  return (h >>> 0) % GROUP_HUES;
}

// groupColor is the inline style that gives group id's header and line its colour.
export const groupColor = (id) => `--group-color: var(--group-${groupHue(id)})`;

// foldKey is the key under which whether group id's header is open in
// column lane is remembered.
export const foldKey = (id, lane) => `${id}:${lane}`;

// foldOpen reports whether group id's header is open in column lane, as
// fold remembers it (foldKey → true or false). Unset, it is closed in
// Drafts, where a scan run's many drafts would fill the column, and open in
// the others, so each task shows where it is.
export function foldOpen(fold, id, lane) {
  const v = fold?.[foldKey(id, lane)];
  return typeof v === "boolean" ? v : lane !== "draft";
}
