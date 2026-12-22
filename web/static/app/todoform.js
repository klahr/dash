import { mdEditor } from "../editor.js";
import { sentence } from "../textcase.js";
import { drafts } from "./sheetdraft.js";
import { $, $$, h, ib, plural, setModelField, setProjectField } from "./dom.js";
import { api, here } from "./api.js";
import { ask, attempt, busy, guardDiscard, toast } from "./dialogs.js";
import { attachBox } from "./attachments.js";
import { projectFirst, statusLabel, state } from "./state.js";
import { projectKey } from "./events.js";
import { byPriority, title } from "./branches.js";
import { agoText } from "../time.js";
import { editing, openTodoForm, pickProject, showNewTasks } from "./todos.js";
import { PRIORITY_LEVELS, levelPriority, priorityLevel } from "./dnd.js";
import { servesProject } from "../groups.js";
import { agentCan, cantSay } from "./agents.js";
import { dictation } from "./dictation.js";
import { tagInput } from "./tags.js";
import { addTag } from "../tagtext.js";
import { myID, people } from "./people.js";

// ------------------------------------------------------------------ the task form
export const promptEditor = mdEditor($("#todo-form").prompt);
export const todoAttach = attachBox($("#todo-attach"), promptEditor.el, () => draft.changed());
dictation({ ed: promptEditor }, { place: (b) => $("#todo-refine").before(b), text: true, cls: "btn small attach-btn" });

// formProject is the project the form files a new task into: the one picked
// in it (null while it asks for one), else the open one.
export const formProject = () => (pickProject ? state.projects.find((x) => projectKey(x) === $("#todo-form").project.value) || null : state.project);
// forOpenProject reports whether that is the open project, whose tasks and
// runners the form's pickers list.
const forOpenProject = () => !pickProject || (!!state.project && projectKey(state.project) === $("#todo-form").project.value);

// formProjectID is the id of the project the form's task t is in: t's own
// when editing, else the one picked in the form, else the open one. On the
// all-projects board state.todos holds every project's tasks, and a task can
// only depend on or build on one of its own project's (the server refuses others).
function formProjectID(t) {
  if (t?.project_id) return t.project_id;
  return (formProject() || state.project)?.id || "";
}
const sameProject = (x, pid) => !pid || !x.project_id || x.project_id === pid;

// The task form's "Depends on" picker: the project's unmerged tasks other
// than the one being edited. Ticked tasks must be merged before it starts.
// depOptions lists the tasks t can depend on as checkboxes (name "dep"),
// those in ids ticked. Tasks already chosen stay listed (and kept) even once merged.
export function depOptions(t, ids = []) {
  const sel = new Set(ids);
  const pid = formProjectID(t);
  return [...state.todos.values()]
    .filter((x) => x.id !== t?.id && sameProject(x, pid) && (x.status !== "merged" || sel.has(x.id)))
    .sort(byPriority)
    .map((x) => h("label", { class: `dep-option s-${x.status}` },
      h("input", { type: "checkbox", name: "dep", value: x.id, checked: sel.has(x.id) }),
      h("span", { class: "dep-title" }, title(x)),
      h("span", { class: "dep-status" }, statusLabel(x))));
}

export const depPicker = (() => {
  const field = $("#todo-deps-field"), list = $("#todo-deps");
  let self = null;
  const reset = (t, ids = []) => {
    self = t;
    const opts = depOptions(t, ids);
    // The list is of the open project; a form picking another one can't use it.
    const usable = forOpenProject();
    field.hidden = !usable || !opts.length;
    list.replaceChildren(...opts);
  };
  $("#todo-form").project.addEventListener("change", () => reset(self, []));
  return {
    reset,
    // undefined while the field is hidden, as the other pickers: the task
    // keeps the dependencies it has (they aren't listed here to untick).
    ids: () => field.hidden ? undefined : $$("input[name=dep]:checked", list).map((i) => i.value),
  };
})();

// The task form's "Build on" choice: a finished task (merged or failed) of
// the project whose Claude session the task's first run continues. The most
// recently finished come first; the one chosen stays listed whatever it is.
const FINISHED = new Set(["merged", "failed"]);
const finishedAt = (x) => new Date(x.finished_at || x.updated_at || 0).getTime();
// buildOnOptions lists the tasks t can build on as <option>s, id (the one
// chosen) included; null when there is none to pick from.
export function buildOnOptions(t, id = "") {
  const cur = id ? state.todos.get(id) : null;
  const pid = formProjectID(t);
  const recent = [...state.todos.values()]
    .filter((x) => x.id !== t?.id && x.id !== id && sameProject(x, pid) && FINISHED.has(x.status))
    .sort((a, b) => finishedAt(b) - finishedAt(a))
    .slice(0, 20);
  if (!recent.length && !id) return null;
  const opt = (x) => h("option", { value: x.id }, `#${x.id} ${title(x)} · ${statusLabel(x)}`);
  return [
    h("option", { value: "" }, "Nothing: start fresh"),
    ...(cur ? [opt(cur)] : id ? [h("option", { value: id }, `#${id}`)] : []),
    ...recent.map(opt)];
}

export const buildOnPicker = (() => {
  const field = $("#todo-buildon-field"), sel = $("#todo-form").builds_on;
  let self = null;
  const reset = (t, id = "") => {
    self = t;
    const opts = buildOnOptions(t, id);
    sel.replaceChildren(...(opts || []));
    sel.value = id || "";
    const usable = forOpenProject();
    // Building on a task continues its session: not offered for an agent that can't resume one.
    field.hidden = !usable || !opts || (!id && !agentCan(state.project, "resume"));
    field.title = agentCan(state.project, "resume") ? "" : cantSay(state.project, "resume");
  };
  $("#todo-form").project.addEventListener("change", () => reset(self, ""));
  return { reset, value: () => field.hidden ? "" : sel.value };
})();

// The task form's "Runner" choice, on a hub: the one of the project's
// runners the task must run on, or any of them. It is shown when the project
// has more than one runner, or the task already has one set.
// runOnOptions lists the runners of p as <option>s, id (the one chosen)
// included; null when there is nothing to choose. A runner that wouldn't
// take task t (null: a new task, the viewer's) is listed disabled, with why.
export function runOnOptions(p, id = "", t = null) {
  const ids = p && !p.prefix && Array.isArray(state.runners) ? state.runners.filter((r) => servesProject(r, p)).map((r) => r.id) : [];
  if (ids.length < 2 && !id) return null;
  const runner = (x) => state.runners?.find((r) => r.id === x);
  const name = (x) => runner(x)?.name || x;
  const users = taskUsers(t);
  const opt = (x) => {
    const why = runner(x) ? refuses(runner(x), users) : "";
    return h("option", { value: x, disabled: !!why && x !== id, title: sentence(why) }, why ? `${name(x)} (${why})` : name(x));
  };
  return [
    h("option", { value: "" }, "Any: the least busy"),
    ...(id && !ids.includes(id) ? [h("option", { value: id }, `${name(id)} (lacks the project's labels)`)] : []),
    ...ids.map(opt)];
}

// taskUsers are the members task t's work is for once the viewer picks its
// runner (model.Todo.WorkFor): its creator and whoever started its run. A
// task nobody owns yet (Dash made it, nobody queued it) becomes the
// viewer's when they pick a runner for it, as a new task is theirs.
function taskUsers(t) {
  const me = myID();
  const c = t?.created_by || 0, r = t?.run_by || 0;
  if (!t || (!c && !r)) return me ? [me] : [0];
  const creator = c || r;
  return r && r !== creator ? [creator, r] : [creator];
}

// refuses guesses why runner r wouldn't take work for users ("" when it
// would), as the hub does (tunnel.Runner.WorksFor): only its owner's work,
// unless it takes other members' tasks. markRunOnChoices then puts the
// hub's own answer in its place.
function refuses(r, users) {
  if (r.claude_only) return "a planner's runner: it runs no tasks";
  if (r.takes_others) return "";
  const owner = r.owner?.user_id || 0;
  if (owner > 0 && users.length && users.every((u) => u === owner)) return "";
  if (r.shared) return r.sign_in && r.sign_in !== "unknown" && r.sign_in !== "an API key" ? `shared, but signs in with ${r.sign_in}, not an API key` : "shared, but can't take other members' tasks now";
  const whose = owner === myID() ? "yours" : `${r.owner?.username || "another member"}'s`;
  const task = users.length === 1 && users[0] === myID() ? "your" : users.length === 1 && users[0] > 0 ? `${creatorName(users[0])}'s` : "this";
  return `${whose}: it doesn't take ${task} task`;
}

const creatorName = (id) => people.byId.get(id)?.username || "another member";

// runOnChoices is the hub's answer for markRunOnChoices, kept a few
// seconds per version of the task: the board redraws the pane on every event.
const choicesCache = new Map();
function runOnChoices(p, t) {
  const key = `${p.id}/${t?.id || ""}/${t?.updated_at || ""}`;
  const hit = choicesCache.get(key);
  if (hit && Date.now() - hit.at < 15000) return hit.res;
  for (const [k, v] of choicesCache) if (Date.now() - v.at >= 15000) choicesCache.delete(k);
  const res = api("GET", `/api/projects/${encodeURIComponent(p.id)}/run-on${t?.id ? `?todo=${encodeURIComponent(t.id)}` : ""}`);
  choicesCache.set(key, { at: Date.now(), res });
  res.catch(() => choicesCache.delete(key));
  return res;
}

// markRunOnChoices asks the hub which of p's runners the viewer may pick
// for task t (null: a new task), and why not the others (GET
// /api/projects/{id}/run-on, the check picking one makes), and marks sel's
// options so. Where the runner can't be changed at all (a read-only board)
// it disables sel, saying why in note (an element, or null).
export async function markRunOnChoices(sel, p, t, note = null) {
  if (!sel || !p || p.prefix || !state.runners) return;
  const key = `${p.id}/${t?.id || ""}`;
  sel.dataset.choices = key;
  let res;
  try { res = await runOnChoices(p, t); } catch { return; } // the guess stays
  if (sel.dataset.choices !== key || !sel.isConnected) return; // another task's by now
  const by = new Map((res.runners || []).map((c) => [c.id, c]));
  for (const o of sel.options) {
    const c = by.get(o.value);
    if (!c) continue;
    o.disabled = !!c.why && o.value !== sel.value;
    o.title = c.why || "";
    o.textContent = c.short ? `${c.name} (${c.short})` : c.name;
  }
  sel.disabled = !!res.locked;
  if (res.locked) sel.title = res.locked;
  if (note) { note.hidden = !res.locked; note.textContent = res.locked || ""; }
}

export const runOnPicker = (() => {
  const field = $("#todo-runon-field"), sel = $("#todo-form").run_on;
  let self = null;
  const reset = (t, id = "") => {
    self = t;
    const usable = forOpenProject();
    const opts = usable ? runOnOptions(state.project, id, t) : null;
    sel.replaceChildren(...(opts || []));
    sel.value = id || "";
    sel.disabled = false;
    field.hidden = !opts;
    if (opts) markRunOnChoices(sel, state.project, t, note);
  };
  const note = h("span", { class: "hint runon-locked", hidden: true });
  field.append(note);
  $("#todo-form").project.addEventListener("change", () => reset(self, ""));
  // undefined (left out of the request) while hidden: the task's runner stays.
  return { reset, value: () => field.hidden ? undefined : sel.value };
})();

// preferLabels reads a list of runner labels typed with commas or spaces.
export const preferLabels = (s) => [...new Set((s || "").split(/[\s,]+/).map((x) => x.trim()).filter(Boolean))];

// The task form's Prefers runners (labels it would rather run on) and its
// wait for them, under Advanced: shown for a project on a hub's runners
// (or a task that has some); open when a task has some.
export const preferPicker = (() => {
  const field = $("#todo-prefer-field"), f = $("#todo-form");
  const reset = (prefers = [], wait = 0) => {
    const p = state.project;
    const usable = forOpenProject();
    field.hidden = !(usable && p && !p.prefix && Array.isArray(state.runners)) && !prefers?.length;
    f.prefers.value = (prefers || []).join(", ");
    f.prefer_wait.value = wait ? String(wait) : "";
    f.prefer_wait.placeholder = String(p?.prefer_wait || 15);
    if (prefers?.length && !field.hidden) $("#todo-advanced").open = true;
  };
  $("#todo-form").project.addEventListener("change", () => reset());
  // undefined (left out of the request) while hidden: the task's stay.
  return {
    reset,
    prefers: () => field.hidden ? undefined : preferLabels(f.prefers.value),
    wait: () => field.hidden ? undefined : Math.max(0, Math.round(Number(f.prefer_wait.value) || 0)),
  };
})();

export { setModelField }; // in dom.js, as Scans use it too

// The task form's tags: the chip input of the task pane (tagInput), kept
// in the form until it is saved. value() counts a tag still being typed.
export const tagPicker = (() => {
  let tags = [], field = null;
  const make = () => field ||= tagInput($("#todo-tags"), {
    tags: () => tags,
    save: (next) => { tags = next; field.render(); draft.changed(); },
  });
  return {
    reset(list = []) { tags = [...list]; make().render(); },
    list: () => tags, // without one being typed: for the draft
    value() {
      const typed = make().input.value;
      if (!typed.trim()) return tags;
      const r = addTag(tags, typed);
      if (r.error) throw new Error(r.error);
      return r.tags;
    },
  };
})();

// The todo form autosaves to this browser while you type; reopening the
// form (even after a reload or a crash) brings the draft back.
// On the all-projects board a new task's draft is the board's own, whichever
// task is open: it keeps the project picked for it (draftProject).
export const draftKey = (t) => `${state.all && !t ? "" : projectKey(state.project)}/${t?.id || "new"}`;
const draftProject = {
  read: () => (pickProject ? $("#todo-form").project.value : undefined),
  write(v) {
    if (!pickProject) return;
    const sel = $("#todo-form").project;
    setProjectField(sel, v);
    sel.dispatchEvent(new Event("change")); // the pickers follow; it doesn't bubble, so it's no edit
  },
};
// The form's fields as a draft holds them, and back.
function readForm() {
  const f = $("#todo-form");
  return { title: f.title.value, prompt: f.prompt.value, priority: f.priority.value, model: f.model.value, attachments: todoAttach.items(), depends_on: depPicker.ids(), builds_on: buildOnPicker.value(), run_on: runOnPicker.value(), tags: tagPicker.list(), prefers: preferPicker.prefers(), prefer_wait: preferPicker.wait() };
}
// moved: d was for another project than the one picked, whose tasks and
// runners mean nothing here.
function writeForm(d, moved = false) {
  if (moved) d = { ...d, depends_on: [], builds_on: "", run_on: "" };
  const f = $("#todo-form");
  f.title.value = d.title ?? "";
  f.prompt.value = d.prompt ?? "";
  const prio = d.priority ?? priorityLevel(editing?.priority);
  f.priority.value = prio in PRIORITY_LEVELS ? prio : priorityLevel(prio); // drafts from before the levels hold a number
  setFormModel(d.model ?? editing?.model ?? "");
  todoAttach.reset(d.attachments || []);
  depPicker.reset(editing, d.depends_on ?? editing?.depends_on ?? []); // drafts from before dependencies have none
  buildOnPicker.reset(editing, d.builds_on ?? editing?.builds_on ?? "");
  runOnPicker.reset(editing, d.run_on ?? editing?.run_on ?? "");
  preferPicker.reset(d.prefers ?? editing?.prefers ?? [], d.prefer_wait ?? editing?.prefer_wait ?? 0);
  tagPicker.reset(d.tags ?? editing?.tags ?? []); // drafts from before tags have none
  promptEditor.render();
}
// setFormModel sets the form's Model, under Advanced: open when one is set,
// so a task's model is never out of sight.
export function setFormModel(m) {
  setModelField($("#todo-form"), m);
  $("#todo-advanced").open = !!m;
}
export const draft = drafts({
  read: readForm,
  write: writeForm,
  project: draftProject,
  onStatus(st, at) {
    const el = $("#todo-draft");
    if (st === "typing") return;
    el.dataset.state = st;
    if (st === "saved") { el.replaceChildren("Draft saved on this device"); return; }
    if (st === "restored") {
      el.replaceChildren(`Restored your unsaved draft from ${agoText(at)}. `,
        ib({ type: "button", class: "link inline", onclick: discardDraft }, "trash", "Discard it"));
      return;
    }
    el.replaceChildren();
  },
});
// Files still uploading when the form closes unsaved belong to its draft: they
// join the form if it opens again before they are done, else the stored draft.
const lateUploads = new Map(); // draft key → { files, n }, as todoAttach.hold() answers
// holdUploads takes them from the form, before its draft is closed or taken. It
// answers a function that gives them to the draft; null when there are none.
export function holdUploads() {
  const key = draft.key(), late = key && todoAttach.hold();
  if (!late) return null;
  const form = draft.held();
  return () => {
    lateUploads.set(key, late);
    late.files.then((files) => {
      if (lateUploads.get(key) !== late) return; // the form opened again and has them
      lateUploads.delete(key);
      if (!files.length) return;
      const d = draft.get(key) || form; // none stored when the files are all that changed
      draft.put(key, { ...d, attachments: [...(d.attachments || []), ...files] });
    });
  };
}
// joinUploads gives the form just opened under key the uploads its draft waits for.
export function joinUploads(key) {
  const late = lateUploads.get(key);
  if (!late) return;
  lateUploads.delete(key);
  todoAttach.join(late.files, late.n);
}
function discardDraft() {
  draft.discard();
  const t = editing;
  const f = $("#todo-form");
  const project = f.project.value;
  f.reset();
  f.project.value = project;
  if (t) { f.title.value = t.title; f.prompt.value = t.prompt; f.priority.value = priorityLevel(t.priority); }
  setFormModel(t?.model || "");
  todoAttach.reset(t?.attachments || []);
  depPicker.reset(t, t?.depends_on || []);
  buildOnPicker.reset(t, t?.builds_on || "");
  runOnPicker.reset(t, t?.run_on || "");
  preferPicker.reset(t?.prefers || [], t?.prefer_wait || 0);
  tagPicker.reset(t?.tags || []);
  promptEditor.render();
  draft.open(draftKey(t));
  toast("Draft discarded");
}
// Clear empties a new task's form and deletes its draft; Undo in the toast
// brings it all back, files (those still uploading too) and tags too, into the
// form, opened again if it was closed meanwhile.
$("#todo-clear").addEventListener("click", () => {
  const f = $("#todo-form");
  const project = f.project.value;
  const before = readForm(), late = todoAttach.hold(), key = draftKey(null);
  draft.discard();
  f.reset();
  f.project.value = project;
  setFormModel("");
  todoAttach.reset([]);
  depPicker.reset(null, []);
  buildOnPicker.reset(null, "");
  runOnPicker.reset(null, "");
  preferPicker.reset();
  tagPicker.reset([]);
  promptEditor.render();
  draft.open(key);
  f.prompt.focus();
  toast("Cleared", { action: { label: "Undo", run: () => undoClear(before, late, key, project) } });
});
function undoClear(before, late, key, project) {
  if (draftKey(null) !== key) throw new Error("The cleared task was of another project.");
  if ($("#todo-sheet").open && editing) throw new Error("Close the task you are editing first.");
  if (!$("#todo-sheet").open) openTodoForm();
  draftProject.write(project);
  writeForm(before);
  if (late) todoAttach.join(late.files, late.n);
  draft.changed();
  $("#todo-form").prompt.focus();
  toast("Draft restored", { tone: "ok" });
}
// Clean up rewrites the instructions without the chatter around them (a pasted
// chat answer, say); Undo in the toast brings the original back.
$("#todo-refine").addEventListener("click", attempt(async () => {
  const f = $("#todo-form");
  const btn = $("#todo-refine");
  const before = f.prompt.value;
  if (!before.trim()) throw new Error("Write or paste instructions to clean up first.");
  const set = (v) => { f.prompt.value = v; promptEditor.render(); draft.changed(); };
  // The form cleaned up: Undo, which may come seconds later, is for it only.
  const was = editing, key = draftKey(editing);
  const sameForm = () => $("#todo-sheet").open && editing === was && draftKey(editing) === key;
  f.prompt.readOnly = true;
  try {
    await busy(btn, async () => {
      const { prompt } = await api("POST", "/api/refine", { prompt: before });
      if (f.prompt.value !== before || !sameForm()) return; // the form changed meanwhile
      set(prompt);
      toast("Instructions cleaned up", { tone: "ok", action: { label: "Undo", run: () => {
        if (!sameForm()) throw new Error("The form the instructions were cleaned up in is closed.");
        set(before);
      } } });
    }, { label: "Cleaning up…" });
  } finally {
    f.prompt.readOnly = false;
  }
}));
// Split asks Claude how to break a large task into smaller ones and shows
// them in a sheet over the form to edit, drop or add to. Saving them makes
// one task each, with the form's priority, model, tags, files, dependencies
// and the task they build on;
// a part Claude says builds on earlier ones starts after they are merged.
// The form's task itself isn't saved (an edited one is replaced).
export const split = {
  sheet: $("#split-sheet"),
  list: $("#split-parts"),
  parts: [],          // { title, prompt, after: Set of parts, id once created }
  splittable: (t) => !t || t.status === "draft" || t.status === "queued",
  goal: null,         // the goal whose coordinator's plan the sheet shows (openGoalPlan)
  project: null,      // that goal's project
};
$("#todo-split").addEventListener("click", attempt(async () => {
  const f = $("#todo-form");
  const btn = $("#todo-split");
  const before = f.prompt.value;
  if (!before.trim()) throw new Error("Write the instructions to split first.");
  if (!editing && !formProject()) { f.project.focus(); throw new Error(projectFirst()); }
  f.prompt.readOnly = true;
  try {
    await busy(btn, async () => {
      const { parts } = await api("POST", "/api/split", { prompt: before });
      if (f.prompt.value !== before || !$("#todo-sheet").open) return; // the form changed meanwhile
      const made = (parts || []).map((p) => ({ title: p.title || "", prompt: p.prompt || "", after: new Set() }));
      (parts || []).forEach((p, i) => (p.after || []).forEach((j) => { if (j < i) made[i].after.add(made[j]); }));
      openSplit(made);
    }, { label: "Splitting…" });
  } finally {
    f.prompt.readOnly = false;
  }
}));

// planParts are a proposed plan's items as the sheet's parts: an item's
// after (indexes of earlier items) become references to those parts.
function planParts(items) {
  const made = (items || []).map((p) => ({ title: p.title || "", prompt: p.prompt || "", model: p.model || "", after: new Set() }));
  (items || []).forEach((p, i) => (p.after || []).forEach((j) => { if (j >= 0 && j < i) made[i].after.add(made[j]); }));
  return made;
}

// openGoalPlan shows the coordinator's plan for goal g (of project p) in
// the sheet, to edit (dependencies too) and save as drafts or queue. It is
// accepted as edited: the coordinator learns what changed.
export function openGoalPlan(g, p) {
  split.goal = g;
  split.project = p;
  openSplit(planParts(g.plan));
}

// For a goal's plan the sheet is the goal's: titled for it, and its buttons
// accept the plan, as drafts or queued.
function openSplit(parts) {
  split.parts = parts;
  split.was = splitShape();
  const one = parts.length === 1;
  const g = split.goal;
  $("#split-title").textContent = g ? `Plan for “${g.title}”` : "Split into tasks";
  $("#split-draft").lastChild.textContent = g ? "Accept as drafts" : "Save draft";
  $("#split-queue").lastChild.textContent = g ? "Accept and queue" : "Queue";
  $("#split-hint").hidden = !!g;
  $("#split-hint").textContent = g ? "" : (one
    ? "Claude thinks this is small enough for one task."
    : `Claude proposes ${parts.length} tasks. Nothing is saved until you do.`)
      + (editing ? ` They replace “${title(editing)}”.` : "");
  $("#split-replan").hidden = !g;
  renderSplit();
  split.sheet.returnValue = "";
  split.sheet.showModal();
  split.list.querySelector("input")?.focus();
}

function renderSplit() {
  const parts = split.parts;
  const focus = document.activeElement?.closest?.(".split-dep") && [$$(".split-part", split.list).indexOf(document.activeElement.closest(".split-part")), document.activeElement.textContent];
  const num = (p) => parts.indexOf(p) + 1;
  split.list.replaceChildren(...parts.map((p, i) => {
    const titleIn = h("input", { class: "split-title", value: p.title, readOnly: !!p.id, placeholder: "Title", autocomplete: "off", "aria-label": `Title of task ${i + 1}`, oninput: () => { p.title = titleIn.value; } });
    const promptIn = h("textarea", { class: "split-prompt", rows: 4, readOnly: !!p.id, placeholder: "Instructions", "aria-label": `Instructions for task ${i + 1}`, oninput: () => { p.prompt = promptIn.value; } });
    promptIn.value = p.prompt;
    // The earlier tasks this one waits for: a toggle each (it starts once they are merged).
    const earlier = parts.slice(0, i);
    const deps = !p.id && earlier.length ? h("div", { class: "split-deps", role: "group", "aria-label": `Task ${i + 1} starts after` },
      h("span", { class: "hint" }, "After"),
      ...earlier.map((x) => h("button", {
        type: "button", class: "split-dep", "aria-pressed": String(p.after.has(x)),
        "aria-label": `Task ${num(x)}${x.title ? `: ${x.title}` : ""}`,
        onclick: () => { p.after.has(x) ? p.after.delete(x) : p.after.add(x); renderSplit(); },
      }, String(num(x))))) : null;
    const after = [...p.after].map(num).sort((a, b) => a - b);
    return h("li", { class: `split-part${p.id ? " saved" : ""}` },
      h("div", { class: "split-head" },
        h("span", { class: "split-num", "aria-hidden": "true" }, String(i + 1)),
        titleIn,
        p.id ? h("span", { class: "split-saved" }, "Saved") :
          ib({ type: "button", class: "icon-btn", "aria-label": `Remove task ${i + 1}`, title: "Remove", onclick: () => removeSplitPart(p) }, "x")),
      promptIn,
      deps || (after.length ? h("p", { class: "hint split-after" }, `Builds on ${after.length > 1 ? "tasks" : "task"} ${after.join(", ")}`) : null));
  }));
  if (focus) $$(".split-dep", $$(".split-part", split.list)[focus[0]]).find((b) => b.textContent === focus[1])?.focus();
  $("#split-order-row").hidden = !!split.goal || !parts.some((p) => p.after.size);
}

function removeSplitPart(p) {
  split.parts = split.parts.filter((x) => x !== p);
  for (const x of split.parts) x.after.delete(p);
  renderSplit();
}
$("#split-add").addEventListener("click", () => {
  split.parts.push({ title: "", prompt: "", after: new Set() });
  renderSplit();
  split.list.lastElementChild?.querySelector("input")?.focus();
});
// Enter in a title goes on to its instructions rather than submitting the
// sheet (whose first button is Close).
split.list.addEventListener("keydown", (e) => {
  if (e.key !== "Enter" || !e.target.matches(".split-title") || e.isComposing) return;
  e.preventDefault();
  e.target.closest(".split-part")?.querySelector(".split-prompt")?.focus();
});
$("#split-form").noValidate = true;

// splitShape is the sheet's parts as text, to tell whether they were edited
// since it opened.
const splitShape = () => JSON.stringify(split.parts.map((p) => [p.title, p.prompt, p.id || "", [...p.after].map((x) => split.parts.indexOf(x))]));
// Esc, × or the backdrop asks before dropping edited parts: getting them
// back costs another split, or another plan.
guardDiscard(split.sheet, $("#split-form"), () => splitShape() !== split.was);

// saveSplit makes the parts not saved yet as tasks of p, with the form's
// priority, model, tags, files and dependencies.
async function saveSplit(parts, p, enqueue) {
  const left = parts.filter((x) => !x.id);
  if (!left.length) throw new Error("Add a task to save.");
  if (left.some((x) => !x.prompt)) throw new Error("Each task needs instructions; remove the empty ones.");
  const f = $("#todo-form");
  await todoAttach.settled();
  const attachments = todoAttach.ids();
  if (attachments.length && p.prefix !== here()) throw new Error(`Attachments can't be sent to ${p.name} on ${p.machine}; remove them or pick a project on this computer.`);
  const common = { priority: levelPriority(f.priority.value, editing?.priority), model: f.model.value, attachments, builds_on: buildOnPicker.value(), run_on: runOnPicker.value(), tags: tagPicker.value(),
    prefers: preferPicker.prefers(), prefer_wait: preferPicker.wait() };
  const deps = depPicker.ids() ?? editing?.depends_on ?? [];
  const order = $("#split-order").checked;
  for (const part of left) {
    const depends_on = [...new Set([...deps, ...(order ? [...part.after].map((x) => x.id) : [])])].filter(Boolean);
    const t = await api("POST", `/api/projects/${p.id}/todos`, { ...common, title: part.title, prompt: part.prompt, depends_on, enqueue }, p.prefix || "");
    part.id = t.id;
  }
}

// Saving the parts: they are made one by one, in order, so a part's
// dependencies already have ids. If one fails, the sheet stays with the
// saved ones marked, and saving again makes the rest.
split.sheet.addEventListener("close", attempt(async () => {
  const action = split.sheet.returnValue;
  if (split.goal) return acceptGoalPlan(action);
  if (action !== "draft" && action !== "queue") return;
  const parts = split.parts;
  for (const p of parts) { p.title = p.title.trim(); p.prompt = p.prompt.trim(); }
  const project = formProject();
  try {
    await saveSplit(parts, project, action === "queue");
  } catch (e) {
    // Esc keeps the previous close's value: clear it, or Esc would save again.
    if ($("#todo-sheet").open) { renderSplit(); split.sheet.returnValue = ""; split.sheet.showModal(); }
    throw e;
  }
  const enqueue = action === "queue";
  const replaced = editing;
  $("#todo-sheet").close("split");
  if (replaced && !await replaceSplit(replaced, project, parts)) {
    toast(`${enqueue ? `Queued ${plural(parts.length, "task")}` : `Saved ${plural(parts.length, "draft")}`}; kept “${title(replaced)}”`);
    return;
  }
  const n = parts.length;
  const other = projectKey(project) !== projectKey(state.project);
  toast(`${enqueue ? `Queued ${plural(n, "task")}` : `Saved ${plural(n, "draft")}`}${replaced ? ` in place of “${title(replaced)}”` : ""}${other ? ` in ${project.name}` : ""}`);
  if (!other) showNewTasks(enqueue ? "queued" : "draft", parts.map((x) => x.id));
}));
// replaceSplit deletes the task the parts were split from. Tasks in its
// project that depended on it depend on the last part instead; when deleting
// loses more than that (dependents in another project), it
// asks first. False: kept.
async function replaceSplit(t, project, parts) {
  const last = parts.at(-1).id;
  const same = projectKey(project) === projectKey(state.project) && t.project_id === project.id;
  const dependents = [...state.todos.values()].filter((o) => o.depends_on?.includes(t.id));
  const lost = same ? "" : dependents.length ? ` ${plural(dependents.length, "task")} that depended on it no longer wait for it.` : "";
  if (lost && !await ask({ title: `Delete “${title(t)}”?`, body: `The new tasks replace it.${lost}`, ok: "Delete", danger: true })) return false;
  if (same) {
    await Promise.all(dependents.map((o) => api("PATCH", `/api/todos/${o.id}`,
      { depends_on: [...new Set(o.depends_on.map((d) => d === t.id ? last : d))] })));
  }
  await api("DELETE", `/api/todos/${t.id}`);
  return true;
}

// acceptGoalPlan saves the goal's plan as the sheet has it: its tasks are
// made as drafts, or queued. If that fails the sheet opens again.
async function acceptGoalPlan(action) {
  const g = split.goal, p = split.project || state.project;
  if (action !== "draft" && action !== "queue") { split.goal = split.project = null; return; }
  const parts = split.parts;
  for (const x of parts) { x.title = x.title.trim(); x.prompt = x.prompt.trim(); }
  const reopen = () => { renderSplit(); split.sheet.returnValue = ""; split.sheet.showModal(); }; // so Esc doesn't save again
  if (!parts.length) { reopen(); throw new Error("Add a task to save, or ask the coordinator to plan again."); }
  if (parts.some((x) => !x.prompt && !x.title)) { reopen(); throw new Error("Each task needs instructions; remove the empty ones."); }
  const plan = parts.map((x) => ({ title: x.title, prompt: x.prompt || x.title, model: x.model || "", after: [...x.after].map((y) => parts.indexOf(y)).filter((j) => j >= 0).sort((a, b) => a - b) }));
  const queue = action === "queue";
  let res;
  try {
    res = await api("POST", `/api/goals/${g.id}/plan/accept`, { plan, queue }, p?.prefix || "");
  } catch (e) { reopen(); throw e; }
  split.goal = split.project = null;
  const ids = (res.created || []).map((t) => t.id);
  toast(`${queue ? `Queued ${plural(plan.length, "task")}` : `Saved ${plural(plan.length, "draft")}`} for “${g.title}”`, { tone: "ok", icon: "target" });
  if (projectKey(p) === projectKey(state.project) && ids.length) showNewTasks(queue ? "queued" : "draft", ids);
}

// Plan again: the coordinator is told what to change and proposes another plan.
$("#split-replan").addEventListener("click", attempt(async () => {
  const g = split.goal, p = split.project || state.project;
  if (!g) return;
  const feedback = await ask({ title: "What should change?", input: true, ok: "Plan again",
    send: (feedback) => api("POST", `/api/goals/${g.id}/plan/reject`, { feedback }, p?.prefix || "") });
  if (feedback === null) return;
  split.sheet.close("replan");
  toast("The coordinator plans again", { icon: "target" });
}));
$("#todo-form").addEventListener("input", () => draft.changed());
$("#todo-form").addEventListener("change", () => draft.changed());
