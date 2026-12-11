import { fill, h, ib, plural } from "./dom.js";
import { api } from "./api.js";
import { attempt, busy, guardDiscard, openSheet, toast } from "./dialogs.js";
import { state, taskProject } from "./state.js";
import { renderBoard, title } from "./branches.js";
import { picked, worstSeverity } from "./tags.js";

// ------------------------------------------------------------------ Group & combine
// Many drafts (a scan's, often dozens) become a few tasks: Dash proposes
// groups of related drafts (POST …/todos/group: Claude, or rules by file and
// rule when it can't), the sheet shows them to move drafts between, out of
// all groups, or drop a group, and Combine N groups combines each into one
// task, the most severe draft kept (POST …/todos/combine-groups). Nothing is
// combined before that click: combining can't be undone.

// GROUP_MANY is how many drafts the Board's Drafts has before it offers to
// group them all.
export const GROUP_MANY = 8;

// groupAndCombine asks how to group drafts ids (of one project: the open
// one, or on the all-projects board the drafts' own),
// with btn showing it's busy, and shows the proposal. before runs once the
// proposal is in, before the sheet opens (e.g. to close the sheet btn is in).
export async function groupAndCombine(ids, btn = null, { before } = {}) {
  ids = [...new Set(ids)].filter((id) => state.todos.get(id)?.status === "draft");
  if (ids.length < 2) throw new Error("Pick two or more drafts to group.");
  const drafts = ids.map((id) => state.todos.get(id));
  const pid = drafts[0].project_id;
  if (drafts.some((t) => t.project_id !== pid)) throw new Error("Pick drafts of one project to group.");
  const prefix = taskProject(drafts[0])?.prefix || "";
  const shown = () => (state.all ? "*all" : state.project?.id);
  const at = shown();
  const ask = () => api("POST", `/api/projects/${pid}/todos/group`, { ids }, prefix);
  const p = btn ? await busy(btn, ask, { label: "Grouping…" }) : await ask();
  if (shown() !== at) return; // another project opened meanwhile
  before?.();
  openProposal(p, ids, pid, prefix);
}

// openProposal shows proposal p of drafts ids, of project pid on the computer
// at prefix, in a sheet to edit and confirm.
function openProposal(p, ids, pid, prefix) {
  const groups = (p.groups || []).map((g, i) => ({ name: g.name || `Group ${i + 1}`, ids: [...g.ids] }));
  let alone = [...(p.alone || [])];
  let edited = false;
  let seq = groups.length;
  const list = h("ol", { class: "group-list", "aria-label": "Proposed groups" });
  const hint = h("p", { class: "hint group-hint" });
  const go = h("button", { class: "btn primary group-go", value: "combine" }, "Combine");
  // Keep as groups: each group's drafts stay separate tasks, under one group (parents.js).
  const keep = h("button", { class: "btn group-keep", value: "keep", title: "Keep each group's drafts as separate tasks, in one group on the Board" }, "Keep as groups");
  const { dialog, form } = openSheet({
    title: "Group & combine", small: false, cls: "group-sheet",
    body: [hint, list],
    footer: [h("button", { class: "btn", value: "cancel", formnovalidate: true }, "Cancel"), keep, go],
  });
  guardDiscard(dialog, form, () => edited, "Drop these groups?");

  const ready = () => groups.filter((g) => g.ids.length > 1);
  // move puts draft id in group to (an index, "none", or "new").
  const move = (id, to) => {
    for (const g of groups) g.ids = g.ids.filter((x) => x !== id);
    alone = alone.filter((x) => x !== id);
    if (to === "none") alone.push(id);
    else if (to === "new") groups.push({ name: `Group ${++seq}`, ids: [id] });
    else groups[Number(to)].ids.push(id);
    edited = true;
    render();
    list.querySelector(`[data-id="${CSS.escape(id)}"] select`)?.focus();
  };
  const drop = (i) => {
    alone.push(...groups[i].ids);
    groups.splice(i, 1);
    edited = true;
    render();
    (list.querySelector(".group-drop") || go).focus();
  };
  const draftRow = (id, where) => {
    const t = state.todos.get(id);
    const name = t ? title(t) : id;
    const sev = t ? worstSeverity(t) : "";
    const sel = h("select", { class: "group-move", "aria-label": `Group of ${name}`, title: "Move to another group", onchange: () => move(id, sel.value) },
      ...groups.map((g, j) => h("option", { value: String(j) }, g.name)),
      h("option", { value: "none" }, "No group"),
      h("option", { value: "new" }, "New group"));
    sel.value = String(where);
    return h("li", { class: "group-draft", "data-id": id },
      sev ? h("span", { class: `tag-chip sev sev-${sev}` }, sev) : null,
      h("span", { class: "group-draft-title" }, name),
      sel);
  };
  const render = () => {
    // Drafts that stopped being drafts meanwhile (queued, deleted) drop out.
    const live = (id) => state.todos.get(id)?.status === "draft";
    for (const g of groups) g.ids = g.ids.filter(live);
    alone = alone.filter(live);
    // A group whose drafts all moved away goes.
    for (let i = groups.length - 1; i >= 0; i--) if (!groups[i].ids.length) groups.splice(i, 1);
    const n = ready().length;
    const into = ids.filter(live).length;
    hint.textContent = (p.by === "rules"
      ? `Sorted by file and rule (Claude wasn't available): ${plural(groups.length, "group")}.`
      : `Claude proposes ${plural(groups.length, "group")}.`) +
      ` ${plural(into, "draft")} would become ${plural(into - ready().reduce((s, g) => s + g.ids.length, 0) + n, "task")}. Move drafts or drop a group; nothing changes until you click Combine, or Keep as groups to keep each group's drafts as tasks under one parent.`;
    fill(list,
      ...groups.map((g, i) => h("li", { class: "group-card" },
        h("div", { class: "group-head" },
          h("strong", { class: "group-name" }, g.name),
          h("span", { class: "group-count" }, g.ids.length > 1 ? plural(g.ids.length, "draft") : "Needs two drafts to combine"),
          ib({ type: "button", class: "icon-btn group-drop", "aria-label": `Drop ${g.name}`, title: "Drop this group: its drafts stay as they are", onclick: () => drop(i) }, "x")),
        h("ul", { class: "group-drafts" }, ...g.ids.map((id) => draftRow(id, i))))),
      alone.length ? h("li", { class: "group-card alone" },
        h("div", { class: "group-head" },
          h("strong", { class: "group-name" }, "Not in a group"),
          h("span", { class: "group-count" }, `${plural(alone.length, "draft")}, left as they are`)),
        h("ul", { class: "group-drafts" }, ...alone.map((id) => draftRow(id, "none")))) : null);
    go.textContent = `Combine ${plural(n, "group")}`;
    go.disabled = !n;
    keep.textContent = `Keep ${plural(n, "group")}`;
    keep.disabled = !n;
  };
  render();
  go.focus();

  form.addEventListener("submit", (e) => {
    if (e.submitter === keep) {
      e.preventDefault();
      // One POST per group. Each group that goes through leaves the sheet at
      // once, so if a later one fails, a retry sends only what's left
      // (sending a done group again would make a second parent for it).
      let parents = 0, drafts = 0;
      attempt(async () => {
        try {
          // Combine is locked too: the two would act on the same drafts.
          await busy(go, () => busy(keep, async () => {
            for (const g of ready()) {
              await api("POST", `/api/projects/${pid}/todos/group-into`, { ids: g.ids, title: g.name }, prefix);
              groups.splice(groups.indexOf(g), 1);
              ids = ids.filter((id) => !g.ids.includes(id));
              for (const id of g.ids) picked.delete(id);
              parents++;
              drafts += g.ids.length;
            }
          }, { label: "Grouping…" }));
        } catch (err) {
          // After busy has put the buttons back, so the counts are right.
          if (parents && dialog.open) {
            renderBoard();
            render();
          }
          throw err;
        }
        edited = false;
        dialog.close("keep");
        renderBoard();
        toast(`Grouped ${plural(drafts, "draft")} under ${plural(parents, "parent")}`, { tone: "ok", icon: "box" });
      })();
      return;
    }
    if (e.submitter !== go) return;
    e.preventDefault(); // stays open until they are combined
    attempt(() => busy(keep, () => busy(go, async () => {
      const send = ready();
      if (!send.length) return;
      const total = ids.filter((id) => state.todos.get(id)?.status === "draft").length;
      const out = await api("POST", `/api/projects/${pid}/todos/combine-groups`, { groups: send.map((g) => ({ name: g.name, ids: g.ids })) }, prefix);
      for (const g of send) for (const id of g.ids) picked.delete(id);
      edited = false;
      dialog.close("combine");
      renderBoard();
      const tasks = total - out.drafts + out.tasks.length;
      toast(`${plural(total, "draft")} → ${plural(tasks, "task")}`, { tone: "ok", icon: "box", head: `Combined ${plural(out.tasks.length, "group")}` });
    }, { label: "Combining…" })))();
  });
}

// The Board's Drafts offers it for all its drafts once there are many.
export function groupAllBtn(drafts) {
  if (drafts.length < GROUP_MANY || document.body.classList.contains("picking")) return null;
  return ib({ class: "link older group-all", onclick: (e) => attempt(() => groupAndCombine(drafts.map((t) => t.id), e.currentTarget))() }, "box", `Group & combine all ${drafts.length}…`);
}
