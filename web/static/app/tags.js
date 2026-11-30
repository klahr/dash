import { $, h, ico, plural } from "./dom.js";
import { api } from "./api.js";
import { attempt, toast } from "./dialogs.js";
import { state } from "./state.js";
import { isTyping } from "./vim.js";
import { laneItems, renderBoard, title } from "./branches.js";
import { openDetail } from "./detail.js";
import { goalHue } from "./goals.js";
import { MAX_TAG_LEN, addTag, cleanTag } from "../tagtext.js";
import { popMenu } from "./drawmode.js";
import { groupAndCombine } from "./groupcombine.js";

// ------------------------------------------------------------------ tags
// Tasks carry short tags. A draft made from a reported issue (a scan's
// finding, Claude's report_issue) has its type, severity and source as tags,
// and its issues in t.finding. Here: the tags on cards and in a task's pane,
// the Board's filters (From scans (N): only what scans added; the tags filtered to),
// and picking drafts to Combine.

export const SEVERITIES = ["critical", "high", "medium", "low", "info"];
const sevRank = (s) => { const i = SEVERITIES.indexOf(s); return i < 0 ? SEVERITIES.length : i; };

// worstSeverity is the most severe of t's issues ("" for a task without any).
export function worstSeverity(t) {
  let w = "";
  for (const i of t.finding?.issues || []) if (!w || sevRank(i.severity) < sevRank(w)) w = i.severity;
  return w;
}

// reportCount is how many times t's issues were reported, all together.
export const reportCount = (t) => (t.finding?.issues || []).reduce((n, i) => n + Math.max(i.reports || 0, 1), 0);

// tagLook is a tag chip's colour: a severity's own colour, or else a hue
// from the tag's name, the same for the same name (in any case) everywhere.
function tagLook(x) {
  const k = x.toLowerCase();
  return SEVERITIES.includes(k) ? { cls: ` sev sev-${k}`, style: null } : { cls: " hued", style: `--tag-h: ${goalHue(k)}` };
}

const hasTag = (t, tag) => (t.tags || []).some((x) => x.toLowerCase() === tag.toLowerCase());
const fromScan = (t) => (t.tags || []).some((x) => x.toLowerCase().startsWith("scan:"));

// quietDraft: a draft a scan added for an issue below high. The Board shows
// those only under From scans, so a scan's volume doesn't bury the rest.
export const quietDraft = (t) => t.status === "draft" && !!t.finding && fromScan(t) && sevRank(worstSeverity(t)) > 1;

// boardFilter is the Board's tag filter (the tags picked: a task with any of
// them shows) and whether it shows only the tasks scans added (From scans,
// quiet drafts included), for the project open (both reset when another
// project opens). q is what the board's search holds (also reset with the project).
export const boardFilter = { project: null, tags: [], showScans: false, q: "" };

function sameProject() {
  // On the all-projects board, opening a task (its project) keeps the filters.
  const id = state.all ? "*all" : state.project?.id ?? null;
  if (boardFilter.project === id) return;
  boardFilter.project = id;
  boardFilter.tags = [];
  boardFilter.showScans = false;
  boardFilter.q = "";
  picked.clear();
}

// matchesSearch: whether every word of the board's search is in t's title or instructions.
function matchesSearch(t) {
  const words = boardFilter.q.toLowerCase().split(/\s+/).filter(Boolean);
  if (!words.length) return true;
  const text = `${t.title || ""}\n${t.prompt || ""}`.toLowerCase();
  return words.every((w) => text.includes(w));
}

// setSearch filters the board to the tasks matching q.
export function setSearch(q) {
  sameProject();
  if (boardFilter.q === q) return;
  boardFilter.q = q;
  renderBoard();
}

// onBoard reports whether the Board shows t under its filters.
export function onBoard(t) {
  sameProject();
  if (!tagged(t)) return false;
  if (!matchesSearch(t)) return false;
  return boardFilter.showScans ? fromScan(t) : !quietDraft(t);
}

// setScanFilter turns From scans on or off (on: true, off: false, else the other way).
export function setScanFilter(on = !boardFilter.showScans) {
  sameProject();
  boardFilter.showScans = on;
  state.lane = null;
  renderBoard();
}

// tagged: whether t has one of the tags picked (or none is picked).
const tagged = (t) => !boardFilter.tags.length || boardFilter.tags.some((x) => hasTag(t, x));
const tagOn = (tag) => boardFilter.tags.some((x) => x.toLowerCase() === tag.toLowerCase());

// setTagFilter puts tag in the filter, or takes it out (on: true puts it in,
// false takes it out, else the other way). "" clears the filter.
export function setTagFilter(tag, on = !tagOn(tag || "")) {
  sameProject();
  const others = tag ? boardFilter.tags.filter((x) => x.toLowerCase() !== tag.toLowerCase()) : [];
  boardFilter.tags = tag && on ? [...others, tag] : others;
  state.lane = null; // an empty lane gives way to one with tasks, as with the other filters
  renderBoard();
}

// tagMenu drops down the project's tags with a box each, ticked for those
// picked; a pick leaves the menu open, to pick more.
function tagMenu(anchor) {
  return popMenu(anchor, () => {
    const list = projectTags();
    // A tag picked that no task has any more stays in the list, to take it off.
    for (const x of boardFilter.tags) if (!list.some((y) => y.name.toLowerCase() === x.toLowerCase())) list.push({ name: x, n: 0 });
    const keep = { keep: true, box: true };
    return [list.map((x) => ["tag", x.name, () => setTagFilter(x.name), { ...keep, checked: tagOn(x.name), note: String(x.n) }]),
      boardFilter.tags.length ? [["x", "Clear tags", () => setTagFilter(""), { keep: true }]] : []];
  }, { heading: "Tags" });
}

// renderTagFilter fills the filter bar's tag part: From scans (N), while
// scans added drafts (or it is on); then each tag filtered to, which a press
// takes off; and Tags, a menu of the project's tags with a box each. It
// reports whether there is anything to show.
export function renderTagFilter() {
  sameProject();
  const el = $("#tag-filter");
  const all = [...state.todos.values()];
  const drafts = all.filter((t) => t.status === "draft" && fromScan(t) && tagged(t)).length;
  const kids = [];
  if (state.project && (drafts || boardFilter.showScans)) {
    kids.push(h("button", {
      type: "button", class: "filter-chip scan-filter", "aria-pressed": String(boardFilter.showScans),
      onclick: () => setScanFilter(),
    }, ico("bug"), `From scans (${drafts})`));
  }
  for (const x of boardFilter.tags) {
    const look = tagLook(x);
    kids.push(h("button", { type: "button", class: `filter-chip tag-active${look.style ? " hued" : ""}`, style: look.style, "aria-pressed": "true", "aria-label": `Tag ${x}: take it off the filter`, onclick: () => setTagFilter(x, false) },
      ico("tag"), x, h("span", { class: "x", "aria-hidden": "true" }, "×")));
  }
  if (boardFilter.tags.length || projectTags().length) {
    const n = boardFilter.tags.length;
    kids.push(h("button", {
      type: "button", class: "filter-chip tag-filter-pick", "aria-haspopup": "menu", "aria-expanded": "false",
      "aria-label": n ? `Tags: ${n} picked` : "Filter by tags",
      onclick: (e) => tagMenu(e.currentTarget),
    }, ico("tag"), n ? "Tags" : "Tag", n ? h("span", { class: "n" }, String(n)) : null, ico("down")));
  }
  el.replaceChildren(...kids);
  el.hidden = !kids.length;
  return !el.hidden;
}

// projectTags are the project's tags, each once whatever its case, with how
// many tasks have it: the most used first.
function projectTags() {
  const counts = new Map();
  for (const t of state.todos.values()) for (const x of t.tags || []) {
    const k = x.toLowerCase();
    counts.set(k, { name: counts.get(k)?.name || x, n: (counts.get(k)?.n || 0) + 1 });
  }
  return [...counts.values()].sort((a, b) => b.n - a.n || a.name.localeCompare(b.name));
}

// sevText is a severity chip's words: the severity, and how many times
// the issues were reported when more than once ("low · 4 reports").
const sevText = (sev, n) => (n > 1 ? `${sev} · ${n} reports` : sev);

// tagRow is a card's chips: lead first (the card's priority, model, runner),
// then the severity of its issues with how many times they were reported,
// then its tags, each a button that filters the Board by it.
export function tagRow(t, lead = []) {
  lead = lead.filter(Boolean);
  const sev = worstSeverity(t);
  const n = reportCount(t);
  // The severity's own tag is the severity chip, not a chip of its own.
  const tags = (t.tags || []).filter((x) => x.toLowerCase() !== sev);
  const sevTag = sev && (t.tags || []).find((x) => x.toLowerCase() === sev);
  if (!lead.length && !tags.length && !sev) return null;
  const shown = tags.slice(0, 5);
  const on = tagOn;
  const chip = (x, label = x) => {
    const look = tagLook(x);
    return h("button", {
      type: "button", class: `tag-chip${look.cls}${on(x) ? " on" : ""}`, style: look.style,
      onpointerdown: (e) => e.stopPropagation(),
      onclick: (e) => { e.stopPropagation(); setTagFilter(x); },
    }, label);
  };
  return h("span", { class: "todo-tags" },
    ...lead,
    sev ? (sevTag ? chip(sevTag, sevText(sev, n)) : h("span", { class: `tag-chip sev sev-${sev}` }, sevText(sev, n))) : null,
    ...shown.map((x) => chip(x)),
    tags.length > shown.length ? h("span", { class: "tag-chip more-tags", title: tags.slice(shown.length).join(", ") }, `+${tags.length - shown.length}`) : null);
}

// ------------------------------------------------------------------ picking drafts
// picked are the drafts chosen on the Board, in the order they were chosen:
// the bar queues them, or combines them into one task, the first. A draft's
// box shows on hover or focus, and on every draft once picking has started:
// a box ticked, or Select at the foot of Drafts (a phone has no hover).
export const picked = new Set();
let selecting = false;

export function pickBox(t) {
  if (t.status !== "draft") return null;
  const on = picked.has(t.id);
  return h("label", { class: "todo-pick", onclick: (e) => e.stopPropagation(), onpointerdown: (e) => e.stopPropagation() },
    h("input", { type: "checkbox", checked: on, "aria-label": `Select ${title(t)}`, onchange: (e) => { if (e.target.checked) picked.add(t.id); else picked.delete(t.id); renderBoard(); } }));
}

// startPicking shows every draft's box, with the bar, before any is ticked.
export function startPicking() {
  selecting = true;
  renderBoard();
}

export function clearPicked() {
  if (!picked.size && !selecting) return;
  picked.clear();
  selecting = false;
  renderBoard();
}

// renderCombineBar shows "N selected · Select all · Queue · Combine · Group &
// combine · Clear" while picking (only drafts that are still drafts count);
// Combine from two on, Group & combine (groupcombine.js) from three.
export function renderCombineBar() {
  sameProject();
  for (const id of [...picked]) if (state.todos.get(id)?.status !== "draft") picked.delete(id);
  const bar = $("#combine-bar");
  const n = picked.size;
  if (n) selecting = false; // the ticks keep it going; none left ends it
  const on = n > 0 || selecting;
  document.body.classList.toggle("picking", on);
  bar.hidden = !on;
  if (!on) { bar.replaceChildren(); return; }
  const drafts = laneItems().draft;
  bar.replaceChildren(...[h("span", { class: "combine-count" }, `${n} selected`),
    drafts.some((t) => !picked.has(t.id)) ? h("button", { type: "button", class: "link select-all", onclick: () => { for (const t of drafts) picked.add(t.id); renderBoard(); } }, "Select all") : null,
    n ? h("button", { type: "button", class: `btn small${n > 1 ? "" : " primary"} queue-picked`, onclick: attempt(queuePicked) }, ico("queue"), "Queue") : null,
    n > 1 ? h("button", { type: "button", class: `btn small${n > 2 ? "" : " primary"} combine`, onclick: attempt(combinePicked) }, ico("box"), "Combine") : null,
    n > 2 ? h("button", { type: "button", class: "btn small primary group-combine", title: "Dash sorts them into groups of related drafts; you check the groups, then each becomes one task", onclick: (e) => attempt(() => groupAndCombine([...picked], e.currentTarget))() }, ico("box"), "Group & combine…") : null,
    h("button", { type: "button", class: "link clear-picks", onclick: clearPicked }, "Clear")].filter(Boolean));
}

// queuePicked queues the picked drafts in the Board's order, so they keep
// their order in the queue.
async function queuePicked() {
  const ids = laneItems(true).draft.map((t) => t.id).filter((id) => picked.has(id));
  if (!ids.length) return;
  picked.clear();
  renderBoard();
  let bad = 0;
  for (const id of ids) {
    try { await api("POST", `/api/todos/${id}/enqueue`); } catch { bad++; }
  }
  toast(bad ? `Queued ${ids.length - bad}, ${bad} failed` : `Queued ${plural(ids.length, "task")}`);
}

// combinePicked makes the picked drafts one task: the first picked, with
// the others' issues, tags and report counts.
async function combinePicked() {
  const ids = [...picked];
  if (ids.length < 2) return;
  const t = await api("POST", `/api/projects/${state.project.id}/todos/merge`, { ids });
  picked.clear();
  renderBoard();
  toast(title(t), { tone: "ok", icon: "box", head: `Combined ${plural(ids.length, "draft")}`, action: { label: "Open", run: () => openDetail(t.id) } });
}

// pickDrafts picks the drafts among ids (a scan run's new ones), showing
// the quiet ones too, so they can be combined or looked through on the Board.
export function pickDrafts(ids) {
  sameProject();
  picked.clear();
  for (const id of ids) {
    const t = state.todos.get(id);
    if (t?.status !== "draft") continue;
    picked.add(id);
    if (quietDraft(t)) boardFilter.showScans = true;
  }
  boardFilter.tags = [];
  state.lane = "draft";
  renderBoard();
}

document.addEventListener("keydown", (e) => {
  if (e.key !== "Escape" || (!picked.size && !selecting) || e.defaultPrevented || state.detail || state.view !== "board") return;
  if (document.querySelector("dialog[open]") || isTyping(document.activeElement)) return;
  clearPicked();
});

// ------------------------------------------------------------------ the tag input
// tagInput makes el a task's tags, editable: a chip each with × to take it
// off, and a box where Enter or a comma adds what is typed and Backspace in
// the empty box takes the last one off. The project's other tags are offered
// as you type. tags() gives the tags shown; save(next) sets them (it may be
// async; render again once they change). bind(), if given, gives { tags, save }
// held to what is edited now, for an Undo that comes after another task opens.
// The task pane and the task form use it.
export function tagInput(el, { tags, save, bind = () => ({ tags, save }) }) {
  const input = h("input", { class: "tag-input", placeholder: "Add tag", "aria-label": "Add a tag", autocomplete: "off", maxlength: MAX_TAG_LEN, list: "task-tag-options" });
  const add = attempt(async () => {
    const v = input.value;
    if (!cleanTag(v)) { input.value = ""; return; }
    const cur = tags();
    const r = addTag(cur, v);
    if (r.error) throw new Error(r.error);
    input.value = "";
    if (r.tags.length !== cur.length) await save(r.tags);
  });
  input.addEventListener("keydown", (e) => {
    if ((e.key === "Enter" || e.key === ",") && !e.isComposing) { e.preventDefault(); add(); }
    else if (e.key === "Backspace" && !input.value && !e.repeat) {
      const cur = tags();
      if (!cur.length) return;
      const gone = cur.at(-1);
      const was = bind(); // the task the tag came off, whichever is open at Undo
      attempt(async () => {
        await was.save(cur.slice(0, -1));
        toast(`Removed the tag ${gone}`, { action: { label: "Undo", run: () => { const now = was.tags(); return now.includes(gone) ? null : was.save([...now, gone]); } } });
      })();
    }
  });
  // Nor does Enter submit a form the box is in (the task form).
  input.addEventListener("keypress", (e) => { if (e.key === "Enter") e.preventDefault(); });
  input.addEventListener("focus", tagOptions);
  // A suggestion picked from the list adds it at once.
  input.addEventListener("input", (e) => { if (e.inputType === "insertReplacementText" || !e.inputType) add(); });
  input.addEventListener("blur", () => { if (input.value.trim()) add(); });
  // The chips change around the box, which stays put so it keeps focus.
  const render = () => {
    const cur = tags();
    if (input.parentNode !== el) el.replaceChildren(input);
    for (const c of [...el.children]) if (c !== input) c.remove();
    input.before(...cur.map((x) => {
      const look = tagLook(x);
      return h("span", { class: `tag-chip editable${look.cls}`, style: look.style }, x,
        h("button", { type: "button", class: "tag-x", "aria-label": `Remove tag ${x}`, title: `Remove ${x}`,
          onclick: attempt(() => save(tags().filter((y) => y !== x))) }, "×"));
    }));
  };
  return { render, input };
}

// tagOptions fills the suggestions with the project's tags, the most used first.
function tagOptions() {
  $("#task-tag-options").replaceChildren(...projectTags().map((x) => h("option", { value: x.name })));
}

// tagChips is a read-only chip per tag, as the tag input shows them.
export const tagChips = (tags) => tags.map((x) => {
  const look = tagLook(x);
  return h("span", { class: `tag-chip${look.cls}`, style: look.style }, x);
});

// ------------------------------------------------------------------ a task's pane
// The tags, editable; a change shows at once and is saved right away.
let detailTask = null, detailTags = null;

// A task's tag saves from the pane go one at a time, in order. Until the last
// is done, the pane shows (and the next edit builds on) the tags as last
// edited, not the task's, which only catch up when its update comes: typing
// "bug,ui," quickly keeps both, and two Backspaces take off two tags.
const tagSaves = new Map(); // task id → { tags, chain, left }

function paneTags(id) {
  const s = tagSaves.get(id);
  if (s) return s.tags;
  return (detailTask?.id === id ? detailTask : state.todos.get(id))?.tags || [];
}

function saveTags(id, tags) {
  let s = tagSaves.get(id);
  if (!s) tagSaves.set(id, s = { tags, chain: Promise.resolve(), left: 0 });
  s.tags = tags;
  s.left++;
  if (detailTask?.id === id) detailTags?.render();
  const run = s.chain.then(async () => {
    const saved = await api("PATCH", `/api/todos/${id}`, { tags });
    // The saved task, as updateTodo keeps it, so the pane doesn't wait for its event.
    if (saved?.id === id && state.todos.has(id)) {
      state.todos.set(id, saved);
      if (detailTask?.id === id) detailTask = saved;
      renderBoard();
    }
  });
  s.chain = run.catch(() => {});
  return run.finally(() => {
    if (--s.left) return;
    tagSaves.delete(id); // the task's own tags again: the server's
    if (detailTask?.id === id) detailTags?.render();
  });
}

export function renderDetailTags(t) {
  detailTask = t;
  detailTags ||= tagInput($("#d-tags"), {
    tags: () => detailTask ? paneTags(detailTask.id) : [],
    save: (tags) => detailTask ? saveTags(detailTask.id, tags) : null,
    bind: () => {
      const id = detailTask?.id;
      return {
        tags: () => id != null ? paneTags(id) : [],
        save: (tags) => id != null ? saveTags(id, tags) : null,
      };
    },
  });
  detailTags.render();
}

// deleteBody is the body of the dialog that asks before deleting t, from the
// task pane's menu or the dd key: what goes with it, its open pull request too.
export const deleteBody = (t) => {
  const pr = t.pr?.state === "OPEN" ? ` Its pull request #${t.pr.number} is closed on GitHub: the task is rejected.` : "";
  return `Its worktree and branch are removed too.${pr} This can't be undone.`;
};

// renderFinding shows what a task made from reported issues knows about
// them: each one's severity, type, place, and who reported it how often.
export function renderFinding(t) {
  const el = $("#d-finding");
  const issues = t.finding?.issues || [];
  el.hidden = !issues.length;
  if (!issues.length) { el.replaceChildren(); return; }
  const who = (src) => src === "manual" ? "by hand" : src === "agent:chat" ? "the chat" : src?.startsWith("agent:") ? `task ${src.slice(6)}` : src;
  const earlier = t.finding.earlier && state.todos.get(t.finding.earlier);
  el.replaceChildren(
    h("p", { class: "finding-head" }, issues.length > 1 ? `${issues.length} reported issues` : "Reported issue",
      reportCount(t) > 1 ? ` · reported ${reportCount(t)} times` : ""),
    t.finding.earlier ? h("p", { class: "finding-back" }, "Came back after ",
      earlier ? h("button", { type: "button", class: "link", onclick: () => openDetail(earlier.id) }, title(earlier)) : `task ${t.finding.earlier}`,
      " fixed it and was merged.") : null,
    h("ul", { class: "finding-list" }, ...issues.map((i) => h("li", {},
      h("span", { class: `tag-chip sev sev-${i.severity}` }, i.severity),
      h("span", { class: "finding-type" }, { vuln: "security", bug: "bug" }[i.type] || "issue"),
      i.file ? h("code", { class: "finding-loc" }, i.line ? `${i.file}:${i.line}` : i.file) : null,
      issues.length > 1 ? h("span", { class: "finding-title" }, i.title) : null,
      h("span", { class: "finding-src", title: (i.sources || [i.source]).filter(Boolean).map(who).join(", ") },
        `${Math.max(i.reports || 0, 1) > 1 ? `${Math.max(i.reports, 1)}× · ` : ""}${(i.sources?.length ? i.sources : [i.source]).filter(Boolean).map(who).join(", ")}`)))));
}
