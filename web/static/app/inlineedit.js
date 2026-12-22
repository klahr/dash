import { mdEditor, vimNormal, vimOn } from "../editor.js";
import { $, $$, h, plural } from "./dom.js";
import { desktop } from "./viewport.js";
import { attempt, busy, toast } from "./dialogs.js";
import { attachBox } from "./attachments.js";
import { state } from "./state.js";
import { title } from "./branches.js";
import { changedFields, editable, keepMine, openTodoForm, updateTodo } from "./todos.js";
import { buildOnOptions, depOptions, draft, markRunOnChoices, promptEditor, runOnOptions, setModelField, todoAttach } from "./todoform.js";
import { levelPriority, priorityLevel } from "./dnd.js";
import { agentCan, cantSay } from "./agents.js";
import { openDetail, renderDetail } from "./detail.js";
import { dictation } from "./dictation.js";

// ------------------------------------------------------------------ inline editing (desktop)
// On a desktop the open task is edited in its detail pane: click the title to
// rename it, the instructions to edit them in the Markdown editor the task form
// uses, and priority, model, runner, dependencies and the task it builds on are
// controls under the title that save at once. Phones keep the task form (#todo-sheet); so does a new task,
// and "Edit in the full form" in ⋯ (clean up, split).
export const inlineEdits = (t) => desktop.matches && editable(t);

const cur = () => state.todos.get(state.detail);
const refresh = () => { if (state.detail) renderDetail(); };
const sameIds = (a = [], b = []) => a.length === b.length && a.every((x, i) => x === b[i]);

// ---- title: Enter (or leaving the field) saves, Esc cancels.
const titleEl = $("#d-title"), titleIn = $("#d-title-input");
let titleFor = null; // the task whose title is being edited

export function editTitle() {
  const t = cur();
  if (!inlineEdits(t)) return;
  titleFor = t.id;
  titleIn.value = t.title;
  titleIn.placeholder = t.title ? "Claude names it if empty" : title(t);
  titleEl.hidden = true;
  titleIn.hidden = false;
  titleIn.focus();
  titleIn.select();
}
function endTitle(refocus = false) {
  const had = document.activeElement === titleIn;
  titleFor = null;
  titleIn.hidden = true;
  titleEl.hidden = false;
  if (refocus && had) titleEl.querySelector(".title-edit")?.focus();
}
// One save at a time: the "run as yours" question takes focus, and the blur
// that causes must not ask again.
let titleSaving = false;
async function saveTitle(refocus) {
  if (titleSaving) return;
  const t = state.todos.get(titleFor);
  if (!t) return endTitle(refocus);
  const v = titleIn.value.trim();
  titleSaving = true;
  let saved = true;
  try {
    if (v !== t.title) saved = await updateTodo(t, { title: v });
  } finally { titleSaving = false; }
  if (titleFor !== t.id) return; // cancelled or another task meanwhile
  if (!saved) { titleIn.focus(); return; } // not run as yours: keep editing
  endTitle(refocus);
  refresh();
}
// While editable, the heading holds a real button (named by the title, described as
// "Rename"), so a screen reader hears a control rather than just a heading.
// A click anywhere on the heading (its padding too) renames; editTitle checks it is editable.
titleEl.addEventListener("click", editTitle);
titleEl.addEventListener("keydown", (e) => {
  if (e.key !== "Enter" && e.key !== " ") return;
  e.stopPropagation(); // not the app's keys; the button's own click opens the field
});
titleIn.addEventListener("keydown", (e) => {
  if (e.isComposing) return;
  const save = e.key === "Enter" || ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "s");
  if (!save && e.key !== "Escape") return;
  e.preventDefault();
  e.stopPropagation(); // not the pane's Esc (close) or the app's keys
  if (save) attempt(() => saveTitle(true))();
  else endTitle(true);
});
titleIn.addEventListener("blur", () => { if (titleFor) attempt(() => saveTitle(false))(); });

// ---- instructions: the task form's Markdown editor, with its attachments.
const promptBox = $("#d-prompt-edit"), promptIn = $("#d-prompt-input");
const ed = mdEditor(promptIn);
const attach = attachBox($("#d-prompt-attach"), ed.el, () => {}, { zone: promptBox });
dictation({ ed }, { place: (b) => $("#d-prompt-full").before(b), text: true, cls: "btn small" });
let promptFor = null; // the task whose instructions are being edited
let promptBase = null; // that task as the editor opened with it

// late: uploads still under way (attachBox's hold()), which join once done.
export function editPrompt(text, atts, late = null) {
  const t = cur();
  if (!inlineEdits(t)) return;
  promptFor = t.id;
  promptBase = t;
  promptIn.value = text ?? t.prompt;
  attach.reset(atts ?? t.attachments ?? []);
  if (late) attach.join(late.files, late.n);
  refresh();
  ed.view.focus();
  ed.view.dispatch({ selection: { anchor: ed.view.state.doc.length }, scrollIntoView: true });
}

// A file still uploading counts as a change.
const promptChanged = (t) => !!t && (attach.pending() > 0 || promptIn.value.trim() !== t.prompt.trim() || !sameIds(attach.ids(), (t.attachments || []).map((a) => a.id)));

// inlineDirty: a rename or an instructions edit here that isn't saved yet.
function inlineDirty() {
  const tt = titleFor && state.todos.get(titleFor);
  if (tt && titleIn.value.trim() !== tt.title) return true;
  return !!promptFor && promptChanged(state.todos.get(promptFor));
}
// Reloading or closing the tab asks first rather than losing it.
addEventListener("beforeunload", (e) => { if (inlineDirty()) e.preventDefault(); });

function endPrompt() {
  const had = promptBox.contains(document.activeElement);
  promptFor = null;
  promptBox.hidden = true;
  $("#d-prompt").hidden = false;
  return had;
}

// Cancel keeps what was typed for a few seconds, files still uploading too:
// Undo brings it back.
function cancelPrompt() {
  const id = promptFor, t = state.todos.get(id);
  const text = promptIn.value, atts = attach.items();
  const dirty = promptChanged(t);
  const late = dirty ? attach.hold() : null;
  const had = endPrompt();
  if (dirty) {
    toast("Your edit of the instructions was discarded", { action: { label: "Undo", run: async () => {
      if (state.detail !== id) await openDetail(id);
      if (state.detail !== id) return; // not on this board any more (openDetail said so)
      editPrompt(text, atts, late);
    } } });
  }
  return had;
}

// One save at a time: Ctrl+Enter held down, or pressed while the button saves.
let promptSaving = false;
async function savePrompt() {
  if (promptSaving) return;
  promptSaving = true;
  try { await savePromptNow(); } finally { promptSaving = false; }
}
async function savePromptNow() {
  const t = state.todos.get(promptFor);
  if (!t) return endPrompt();
  if (!editable(t)) throw new Error("This task has started, so its instructions can't be changed now. Copy your text before cancelling.");
  await attach.settled();
  // Only what was changed here: compared with the task as the editor opened
  // with it, so a change made elsewhere meanwhile isn't undone.
  const base = promptBase?.id === t.id ? promptBase : t;
  const changes = changedFields(base, { prompt: promptIn.value.trim(), attachments: attach.ids() });
  if (Object.keys(changes).length) {
    if (!await keepMine(base, changes)) return; // keep editing
    if (!await busy($("#d-prompt-save"), () => updateTodo(t, changes), { label: "Saving…" })) return; // cancelled: keep editing
    toast("Instructions saved", { tone: "ok" });
  }
  if (promptFor !== t.id) return;
  const had = endPrompt();
  refresh();
  if (had) $("#d-prompt .edit-prompt")?.focus();
}

function cancelAndRefocus() {
  const had = cancelPrompt();
  refresh();
  if (had) $("#d-prompt .edit-prompt")?.focus();
}

// "Full editor…": the task form, with what was typed here (and the files still
// uploading), for clean up and split.
function openFull() {
  const t = state.todos.get(promptFor);
  if (!t) return;
  const text = promptIn.value, atts = attach.items(), late = attach.hold();
  endPrompt();
  refresh();
  openTodoForm(t);
  $("#todo-form").prompt.value = text;
  todoAttach.reset(atts);
  if (late) todoAttach.join(late.files, late.n);
  promptEditor.render();
  draft.changed();
}

$("#d-prompt-save").addEventListener("click", attempt(savePrompt));
$("#d-prompt-cancel").addEventListener("click", cancelAndRefocus);
$("#d-prompt-full").addEventListener("click", openFull);
// Before the editor sees them: Ctrl+Enter / Ctrl+S save, Esc cancels (in vim,
// Esc first leaves insert mode). None of these reach the pane (Esc closes it)
// or the app's vim keys.
promptBox.addEventListener("keydown", (e) => {
  if (e.isComposing) return;
  const mod = (e.ctrlKey || e.metaKey) && !e.altKey;
  if (mod && (e.key === "Enter" || e.key.toLowerCase() === "s")) {
    e.preventDefault();
    e.stopPropagation();
    if (!e.repeat) attempt(savePrompt)();
  } else if (e.key === "Escape") {
    if (vimOn() && e.target === ed.view.contentDOM && !vimNormal(ed.view)) return;
    e.preventDefault();
    e.stopPropagation();
    cancelAndRefocus();
  }
}, true);
promptBox.addEventListener("keydown", (e) => { if (e.key === "Escape") e.stopPropagation(); });

// Clicking the rendered instructions edits them (not a link, nor text being selected).
$("#d-prompt").addEventListener("click", (e) => {
  if (!inlineEdits(cur()) || e.target.closest("a, button, .feedback-list")) return;
  if (!document.getSelection()?.isCollapsed) return;
  editPrompt();
});

// ---- priority, model and dependencies: each saves as soon as it changes.
const metaBox = $("#d-meta-edit");
let metaFor = null, deps = null; // deps: the open dependency list, { wrap, pop, btn }

function closeDeps(refocus = false) {
  if (!deps) return;
  const { pop, btn } = deps;
  deps = null;
  pop.hidden = true;
  btn.setAttribute("aria-expanded", "false");
  if (refocus) btn.focus();
  renderMeta(cur());
}
document.addEventListener("pointerdown", (e) => { if (deps && !deps.wrap.contains(e.target)) closeDeps(); });

// save runs a change of the open task, putting the control back as it was if
// it fails or is cancelled (fn resolves to null, as updateTodo does).
const save = (fn, undo) => attempt(async () => {
  const t = cur();
  if (!t) return;
  const putBack = () => undo(state.todos.get(t.id) || t);
  let saved;
  try { saved = await fn(t); } catch (e) { putBack(); throw e; }
  if (saved === null) putBack();
  refresh();
});

function renderMeta(t) {
  const on = inlineEdits(t);
  metaBox.hidden = !on;
  if (!on) { if (deps) closeDeps(); metaBox.replaceChildren(); metaFor = null; return; }
  // Leave the controls alone while one is in use (the board re-renders on every event).
  if (metaFor === t.id && (deps || metaBox.contains(document.activeElement))) return;
  if (deps) closeDeps();
  metaFor = t.id;

  // The task form's choices: None, High or Urgent.
  const prio = h("select", { class: "meta-select", "aria-label": "Priority", title: "Urgent tasks run first, then High, then those without a priority" },
    [...$("#todo-form").priority.options].map((o) => o.cloneNode(true)));
  prio.value = priorityLevel(t.priority);
  prio.addEventListener("change", save(async (t) => {
    const p = levelPriority(prio.value, t.priority ?? null);
    if (p !== (t.priority ?? null)) return updateTodo(t, { priority: p });
  }, (t) => { prio.value = priorityLevel(t.priority); }));

  const model = h("select", { class: "meta-select", "aria-label": "Model", title: "The Claude model the task runs on, from its next run" },
    [...$("#todo-form").model.options].filter((o) => !o.hasAttribute("data-custom")).map((o) => o.cloneNode(true)));
  setModelField({ model }, t.model || "");
  model.addEventListener("change", save((t) => updateTodo(t, { model: model.value }), (t) => setModelField({ model }, t.model || "")));

  const kids = [
    h("label", { class: "meta-ctl" }, h("span", {}, "Priority"), prio),
    h("label", { class: "meta-ctl" }, h("span", {}, "Model"), model),
  ];

  const runOn = runOnOptions(state.project, t.run_on || "", t);
  if (runOn) {
    const sel = h("select", { class: "meta-select", "aria-label": "Runner", title: "The runner the task runs on; it waits queued while that one is offline or busy" }, runOn);
    sel.value = t.run_on || "";
    sel.addEventListener("change", save((t) => updateTodo(t, { run_on: sel.value }), (t) => { sel.value = t.run_on || ""; }));
    kids.push(h("label", { class: "meta-ctl" }, h("span", {}, "Runner"), sel));
    markRunOnChoices(sel, state.project, t);
  }

  const opts = depOptions(t, t.depends_on || []);
  if (opts.length) {
    const n = (t.depends_on || []).length;
    const btn = h("button", { type: "button", class: "meta-btn", "aria-haspopup": "true", "aria-expanded": "false", title: "Tasks that must be merged before this one starts" },
      n ? `Depends on ${plural(n, "task")}` : "No dependencies");
    const pop = h("div", { class: "dep-pop", hidden: true, role: "group", "aria-label": "Depends on" },
      h("p", { class: "hint" }, "Starts once these are merged"),
      h("div", { class: "dep-picker" }, opts));
    const wrap = h("span", { class: "meta-deps" }, btn, pop);
    btn.addEventListener("click", () => {
      if (deps) return closeDeps();
      deps = { wrap, pop, btn };
      pop.hidden = false;
      btn.setAttribute("aria-expanded", "true");
      pop.querySelector("input")?.focus();
    });
    // The saves go one after another, each with the list as it is then, so
    // the last one sent is what the checkboxes show.
    const label = (ids) => { btn.textContent = ids.length ? `Depends on ${plural(ids.length, "task")}` : "No dependencies"; };
    const putBack = (t) => {
      const sel = new Set(t?.depends_on || []);
      $$("input[name=dep]", pop).forEach((i) => { i.checked = sel.has(i.value); });
      label([...sel]);
    };
    let saving = false;
    pop.addEventListener("change", attempt(async () => {
      if (saving) return; // the running save sends the newest list next
      const id = t.id;
      saving = true;
      let sent = null;
      try {
        for (;;) {
          const ids = $$("input[name=dep]:checked", pop).map((i) => i.value);
          const now = state.todos.get(id);
          if (!now || sameIds(ids, sent ?? now.depends_on ?? [])) break;
          sent = ids;
          label(ids);
          if (!await updateTodo(now, { depends_on: ids })) { putBack(state.todos.get(id)); break; }
        }
      } catch (e) {
        putBack(state.todos.get(id));
        throw e;
      } finally { saving = false; }
      refresh();
    }));
    kids.push(wrap);
  }

  const bopts = buildOnOptions(t, t.builds_on || "");
  if (bopts) {
    const base = h("select", { class: "meta-select meta-buildon", "aria-label": "Build on", title: "A finished task whose Claude session this task's first run continues" }, bopts);
    base.value = t.builds_on || "";
    if (!agentCan(state.project, "resume")) {
      // Building on a task is continuing its session: left to clear, not to pick.
      base.disabled = !t.builds_on;
      base.title = `${cantSay(state.project, "resume")}: a task can't build on another's session`;
    }
    base.addEventListener("change", save((t) => updateTodo(t, { builds_on: base.value }), (t) => { base.value = t.builds_on || ""; }));
    kids.push(h("label", { class: "meta-ctl" }, h("span", {}, "Build on"), base));
  }
  metaBox.replaceChildren(...kids);
}
// Esc in a control puts it back and leaves it, or closes the dependency list; the pane stays open.
metaBox.addEventListener("keydown", (e) => {
  if (e.key !== "Escape") return;
  e.preventDefault();
  e.stopPropagation();
  if (deps) return closeDeps(true);
  metaFor = null; // rebuilt from the task: drops a half-typed priority
  e.target.blur?.();
  renderMeta(cur());
});

// ---- the detail pane's part
// renderInline brings the pane's edit state up to date; renderDetail calls it last.
export function renderInline(t) {
  const on = inlineEdits(t);
  // A task that starts running stops being editable here, but its title can
  // still be renamed: a half-typed new title stays to be saved or cancelled.
  if (titleFor && (titleFor !== t.id || (!on && titleIn.value.trim() === t.title))) endTitle();
  if (promptFor && promptFor !== t.id) cancelPrompt();
  titleEl.classList.toggle("editable", on);
  // The heading's text; while editable, inside the rename button (kept across renders so
  // it keeps focus after a save).
  let btn = titleEl.querySelector(".title-edit");
  if (on) {
    if (!btn) {
      btn = h("button", { type: "button", class: "title-edit", title: "Click to rename (Enter saves, Esc cancels)", "aria-describedby": "d-title-hint" });
      titleEl.replaceChildren(btn);
    }
    btn.textContent = title(t);
  } else titleEl.textContent = title(t);
  renderMeta(t);
  const editing = promptFor === t.id;
  $("#d-prompt").hidden = editing;
  $("#d-prompt").classList.toggle("editable", on);
  promptBox.hidden = !editing;
  if (editing) {
    $("#d-prompt-wrap").open = true;
    $("#d-attach").hidden = true; // they are in the editor
  }
}

// endInline stops editing when the pane closes; an unsaved edit can be brought back from the toast.
export function endInline() {
  if (titleFor) endTitle();
  if (promptFor) cancelPrompt();
  if (deps) closeDeps();
}

// editTodo is "e" (vim keys): in place for the open task on a desktop, else the task form.
export function editTodo(t) {
  if (state.detail === t.id && inlineEdits(t)) return editPrompt();
  return openTodoForm(t);
}
