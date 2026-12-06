import { $, h, ib, ico, isTyping } from "./dom.js";
import { api } from "./api.js";
import { ask, attempt, busy, fail, openSheet, toast } from "./dialogs.js";
import { state } from "./state.js";
import { desktop } from "./viewport.js";
import { pv, previewOf, shownPreview } from "./preview.js";
import { cappedLines, lazyFile, parseDiff } from "./drawmode.js";
import { attachThumb } from "./attachments.js";
import { openDetail } from "./detail.js";

// ------------------------------------------------------------------ live edits
// Change… in the preview's bar (and Change it live in Draw): the user says
// what to change, maybe with a drawing, and a short Claude Code run makes
// it in the worktree the preview serves (api/liveedit.go). The dev server's
// hot reload shows it. Uncommitted edits show as "N files changed · Diff ·
// Undo · Commit… · Discard all": a commit preview's Commit… makes a task in
// Review, a task preview's adds a commit to the task's branch. One run per
// preview at a time; while it runs the status line says what it does.

const lv = {
  key: "",      // the preview the state is for: "commit:<project>" or "todo:<id>"
  st: null,     // its status (GET …/live)
  timer: 0,
  seq: 0,
  pics: [],     // the drawings for the next request: uploaded attachments
  diffOpen: false,
  dismissed: "", // the reply the user closed
};

// source is the preview the pane shows, if it can be edited live: where its
// routes are, and what Commit… makes of it.
function source() {
  const p = shownPreview();
  if (!p || p.kind === "terminal" || !state.project) return null;
  if (pv.commit) return { key: `commit:${state.project.id}`, base: `/api/projects/${state.project.id}/try/live`, commit: true, p };
  const t = state.todos.get(pv.todo);
  if (!t || t.status !== "review") return null;
  return { key: `todo:${t.id}`, base: `/api/todos/${t.id}/live`, commit: false, t, p: previewOf(t.id) };
}

const files = () => lv.st?.files || [];
const running = () => !!lv.st?.running;

// load reads the shown preview's live edits, then looks again: often while
// an edit runs, now and then otherwise (another tab may edit too). Not
// while the page is hidden: it reads again when it shows (visibilitychange).
async function load() {
  clearTimeout(lv.timer);
  const src = source();
  if (!src || document.hidden) return;
  const n = ++lv.seq;
  try {
    const st = await api("GET", src.base);
    if (n !== lv.seq || source()?.key !== src.key) return;
    const was = lv.st;
    lv.st = st;
    if (was?.running && !st.running && st.last) lv.dismissed = "";
  } catch (e) {
    if (n !== lv.seq) return;
    // A refusal (the preview isn't ours, or is gone) clears the state; a
    // network blip or a server error keeps the last one, and looks again soon.
    if (e.status >= 400 && e.status < 500 && e.status !== 408 && e.status !== 429) lv.st = null;
    else {
      lv.timer = setTimeout(load, 3000);
      return;
    }
  }
  render();
  lv.timer = setTimeout(load, running() ? 1200 : 15000);
}

// renderLive is the preview pane redrawn (preview.js): the live-edit parts
// follow the preview it shows.
export function renderLive() {
  const src = source();
  if (!src) {
    if (lv.key) { lv.key = ""; lv.st = null; lv.pics = []; clearTimeout(lv.timer); closeDiff(); }
    return render();
  }
  if (src.key !== lv.key) {
    lv.key = src.key;
    lv.st = null;
    lv.pics = [];
    lv.dismissed = "";
    closeDiff();
    load();
  }
  render();
}

function render() {
  const src = source();
  const live = src?.p?.state === "live";
  const why = lv.st?.why || "";
  const btn = $("#pv-ask-btn");
  btn.hidden = !src;
  btn.disabled = !live || !!why || !lv.st;
  btn.title = why || (live ? "Ask for a change, made live in this preview (C)" : "Start the preview to change it live");
  if (!src || !lv.st || why) $("#pv-ask").hidden = true;
  btn.setAttribute("aria-expanded", String(!$("#pv-ask").hidden));
  renderPics();
  const send = $("#pv-ask-send");
  send.disabled = running();
  send.title = running() ? "An edit is running: wait for it, or cancel it" : `Claude${lv.st?.model ? ` (${lv.st.model})` : ""} changes it in the preview's worktree (Enter)`;
  renderStatus(src);
  renderPending(src);
  if (lv.diffOpen && !files().length) closeDiff();
}

// The drawings going with the next request, with ✕ to drop one.
function renderPics() {
  $("#pv-ask-pics").replaceChildren(...lv.pics.map((a) => attachThumb(a, () => { lv.pics = lv.pics.filter((x) => x !== a); renderPics(); })));
  $("#pv-ask-pics").hidden = !lv.pics.length;
}

// The status line: what the running edit does (with Cancel), or the last
// one's reply (with ✕).
function renderStatus(src) {
  const el = $("#pv-live-status"), st = lv.st;
  if (!src || !st) { el.hidden = true; return; }
  if (st.running) {
    el.hidden = false;
    el.className = "pv-live-status running";
    const step = st.progress?.at(-1);
    el.replaceChildren(h("span", { class: "spinner", "aria-hidden": "true" }),
      h("span", { class: "pv-live-text" }, h("strong", {}, "Changing: "), st.instruction, step ? h("span", { class: "pv-live-step" }, ` · ${step}`) : null),
      ib({ class: "btn small", type: "button", onclick: attempt(() => act("cancel")) }, "stop", "Cancel"));
    return;
  }
  const last = st.last;
  const id = last ? `${last.at}` : "";
  if (!last || lv.dismissed === id) { el.hidden = true; return; }
  el.hidden = false;
  el.className = `pv-live-status${last.error ? " error" : ""}`;
  const said = last.error ? `${last.reply ? `${last.reply} ` : ""}${last.error}` : last.reply || (last.files?.length ? "Done." : "Nothing changed.");
  el.replaceChildren(ico(last.error ? "alert" : "spark"),
    h("span", { class: "pv-live-text" }, said),
    h("button", { class: "icon-btn", type: "button", "aria-label": "Dismiss", title: "Dismiss", onclick: () => { lv.dismissed = id; render(); } }, ico("x")));
}

// The pending changes bar.
function renderPending(src) {
  const el = $("#pv-pending"), n = files().length;
  if (!src || !n || lv.st?.why) { el.hidden = true; return; }
  el.hidden = false;
  const kept = src.commit && src.p?.kept_until ? `Kept until ${new Date(src.p.kept_until).toLocaleString([], { weekday: "short", hour: "2-digit", minute: "2-digit" })} for these changes` : "";
  const dis = running();
  el.replaceChildren(...[
    h("span", { class: "pv-pending-count", title: files().join("\n") }, ico("edit"), `${n} file${n === 1 ? "" : "s"}`, h("span", { class: "pv-label" }, " changed")),
    kept ? h("span", { class: "pv-kept", title: "A commit preview with uncommitted live edits isn't stopped after 30 idle minutes: it is kept for 24 hours without traffic, then stopped and its worktree removed" }, ico("clock"), h("span", { class: "pv-label" }, kept)) : null,
    h("span", { class: "pv-spacer" }),
    ib({ class: "btn small", type: "button", id: "pv-diff-btn", "aria-pressed": String(lv.diffOpen), "aria-controls": "pv-diff", onclick: attempt(toggleDiff) }, "diff", h("span", { class: "pv-label" }, "Diff")),
    ib({ class: "btn small", type: "button", disabled: dis, title: "Undo the last change (the worktree as it was before it)", onclick: attempt((e) => busy(e.currentTarget, () => act("undo"))) }, "undo", h("span", { class: "pv-label" }, "Undo")),
    ib({ class: "btn small primary", type: "button", disabled: dis, title: src.commit ? "Make a task in Review of these changes, rebased onto the latest default branch" : "Commit these changes to the task's branch", onclick: attempt((e) => busy(e.currentTarget, () => commitLive())) }, "check", "Commit…"),
    ib({ class: "btn small pv-discard", type: "button", disabled: dis, title: "Discard every live edit", onclick: attempt((e) => busy(e.currentTarget, () => discardLive())) }, "trash", h("span", { class: "pv-label" }, "Discard all")),
  ].filter(Boolean));
}

async function act(op, body = {}) {
  const src = source();
  if (!src) return;
  lv.st = { ...(await api("POST", `${src.base}/${op}`, body)), why: lv.st?.why || "" };
  if (op === "undo") toast("Last change undone", { icon: "undo" });
  await load();
  if (lv.diffOpen) loadDiff();
}

// ---- asking
export function openAsk() {
  const src = source();
  if (!src || $("#pv-ask-btn").disabled) return false;
  $("#pv-ask").hidden = false;
  render();
  const ta = $("#pv-ask-text");
  ta.focus();
  ta.setSelectionRange(ta.value.length, ta.value.length);
  return true;
}

function closeAsk() {
  $("#pv-ask").hidden = true;
  render();
}

// sending is true while a request's POST is on its way: a second Enter
// (requestSubmit submits even with the send button disabled) waits for it.
let sending = false;
async function send() {
  const src = source();
  const ta = $("#pv-ask-text");
  const text = ta.value.trim();
  if (sending) return;
  if (!src || !text) return ta.focus();
  if (running()) throw new Error("An edit is running in this preview: wait for it to finish, or cancel it.");
  sending = true;
  try {
    await busy($("#pv-ask-send"), async () => {
      const st = await api("POST", `${src.base}/ask`, { instruction: text, attachments: lv.pics.map((a) => a.id), path: pv.path });
      lv.st = { ...st, why: "" };
      ta.value = "";
      fitText();
      lv.pics = [];
      lv.dismissed = "";
      render();
      load();
    });
  } finally {
    sending = false;
  }
}

// addPicture adds a Draw picture (an uploaded attachment) to the next request.
export function addPicture(a) {
  lv.pics.push(a);
  openAsk();
}

// canEditLive says whether the pane's preview takes live edits now (Draw's Change it live).
export const canEditLive = () => !!source() && source().p?.state === "live" && !!lv.st && !lv.st.why;

function fitText() {
  const ta = $("#pv-ask-text");
  ta.style.height = "";
  if (ta.value) ta.style.height = `${Math.min(ta.scrollHeight + 2, 160)}px`; // empty: one line, whatever the placeholder
}

// ---- committing and discarding
async function commitLive() {
  const src = source();
  if (!src) return;
  const first = lv.st?.turns?.[0]?.instruction || "";
  const title = await ask({
    title: src.commit ? "Commit these changes for review?" : "Commit these changes to the task?",
    body: src.commit
      ? `They become a task in Review, rebased onto the latest ${state.project?.default_branch || "main"}, with your requests and drawings. Approve merges it through the merge queue and CI as usual. If ${state.project?.default_branch || "main"} changed the same lines, the task shows the conflict.`
      : "They are committed to the task's branch, and its Changes show them.",
    input: true, line: true, value: first.split("\n")[0].slice(0, 80), placeholder: "Title", ok: "Commit",
  });
  if (title === null) return;
  const t = await api("POST", `${src.base}/commit`, { title });
  if (lv.diffOpen) closeDiff();
  await load();
  if (src.commit) {
    if (t?.id) state.todos.set(t.id, t);
    toast(t?.title || title, { head: "Task made: it is in Review once it is set up", icon: "check", action: t?.id ? { label: "Open", run: () => openDetail(t.id) } : null });
  } else {
    toast("Changes committed to the task", { icon: "check" });
  }
  return t;
}

async function discardLive() {
  const n = files().length;
  const ok = await ask({ title: `Discard ${n} changed file${n === 1 ? "" : "s"}?`, body: "Every live edit in this preview is undone. This can't be undone.", ok: "Discard all", danger: true });
  if (!ok) return;
  await act("discard");
  toast("Live edits discarded", { icon: "trash" });
}

// keepLiveEdits asks, before what (e.g. "Stopping the preview") throws a
// commit preview's worktree away, what to do with its uncommitted live
// edits: commit them first, discard them, or not go on. It says whether to
// go on, or null when there are none (the caller asks as it would).
export async function keepLiveEdits(what) {
  const p = state.project;
  if (!p) return null;
  let st = null;
  try { st = await api("GET", `/api/projects/${p.id}/try/live`); } catch { return null; }
  const n = st?.files?.length || 0;
  if (!n || st.why) return null;
  const { closed } = openSheet({
    title: `${n} file${n === 1 ? "" : "s"} changed live`,
    body: [h("p", {}, `${what} removes the preview's worktree, and with it the changes you asked for here. Commit them first to keep them as a task in Review.`)],
    footer: [
      h("button", { class: "btn", value: "cancel", type: "submit" }, "Cancel"),
      ib({ class: "btn danger", value: "discard", type: "submit" }, "trash", "Discard"),
      ib({ class: "btn primary", value: "commit", type: "submit" }, "check", "Commit…"),
    ],
  });
  const choice = await closed;
  if (choice === "discard") return true;
  if (choice !== "commit") return false;
  if (source()?.commit) return !!(await commitLive().catch((e) => { fail(e); return null; }));
  const title = await ask({ title: "Commit these changes for review?", body: "They become a task in Review, rebased onto the latest default branch.", input: true, line: true, value: st.turns?.[0]?.instruction?.split("\n")[0].slice(0, 80) || "", ok: "Commit" });
  if (title === null) return false;
  await api("POST", `/api/projects/${p.id}/try/live/commit`, { title });
  toast(title, { head: "Task made: it is in Review once it is set up", icon: "check" });
  return true;
}

// ---- the diff, in a pane beside the page (full screen on a phone)
async function toggleDiff() {
  if (lv.diffOpen) return closeDiff();
  lv.diffOpen = true;
  $("#pv-diff").hidden = false;
  $("#d-preview").classList.add("pv-diffing");
  $("#pv-diff-body").replaceChildren(h("p", { class: "hint" }, "Loading…"));
  render();
  await loadDiff();
  $("#pv-diff-close").focus();
}

// The diff text the pane last drew.
let shownDiff = null;
async function loadDiff() {
  const src = source();
  if (!src || !lv.diffOpen) return;
  const text = await api("GET", `${src.base}/diff`).catch((e) => `Error: ${e.message}`);
  if (!lv.diffOpen) return;
  // The same diff as drawn is left as it is (files folded stay folded).
  const body = $("#pv-diff-body");
  if (shownDiff === String(text) && body.querySelector(".diff-file")) return;
  shownDiff = String(text);
  const fs = parseDiff(String(text || ""));
  $("#pv-diff-title").textContent = `Live edits · ${fs.length} file${fs.length === 1 ? "" : "s"}`;
  if (!fs.length) {
    body.replaceChildren(h("p", { class: "hint" }, String(text).startsWith("Error:") ? text : "No changes."));
    return;
  }
  // Files open as before (all, the first time); each one's rows are built when it is opened.
  const was = new Map([...body.querySelectorAll(".diff-file")].map((d) => [d.dataset.path, d.open]));
  body.replaceChildren(...fs.map((f) => {
    const lines = f.binary ? null : h("div", { class: "diff-lines" });
    const d = h("details", { class: "diff-file", "data-path": f.path, open: was.get(f.path) ?? true },
      h("summary", {}, h("span", { class: "path" }, f.path), h("span", { class: "counts" }, f.binary ? "binary" : [h("span", { class: "plus" }, `+${f.add}`), " ", h("span", { class: "minus" }, `−${f.del}`)])),
      lines || h("p", { class: "hint" }, "A binary file."));
    return lines ? lazyFile(d, () => lines.replaceChildren(...cappedLines(f))) : d;
  }));
}

export function closeDiff() {
  const was = lv.diffOpen;
  // Focus in the pane (its ×, a file) or on the Diff button, which render
  // rebuilds, would fall to <body>: it goes to the new Diff button instead.
  const a = document.activeElement;
  const refocus = was && !!a?.closest?.("#pv-diff, #pv-diff-btn");
  lv.diffOpen = false;
  $("#pv-diff").hidden = true;
  $("#d-preview").classList.remove("pv-diffing");
  if (was) render();
  if (refocus) {
    const to = [$("#pv-diff-btn"), $("#pv-ask-btn")].find((b) => b && !b.hidden && !b.disabled && b.offsetParent);
    to?.focus();
  }
}

// restartButton is a crashed commit preview's Restart the server (the start
// server command alone, keeping the worktree and its live edits), when
// there are any; null otherwise.
export function restartButton() {
  const src = source();
  if (!src?.commit || !files().length) return null;
  return ib({ class: "btn primary", type: "button", onclick: attempt((e) => busy(e.currentTarget, () => act("restart"))) }, "play", "Restart the server");
}

// The phone's actions menu: Change… and the pending changes.
export function liveMenuItems() {
  const src = source();
  if (!src || !lv.st || lv.st.why) return [];
  const items = [];
  if (src.p?.state === "live") items.push(["wand", "Ask for a change…", openAsk]);
  if (files().length) {
    items.push(["diff", `Diff · ${files().length} changed`, toggleDiff]);
    if (!running()) items.push(["undo", "Undo the last change", () => act("undo")], ["check", "Commit…", commitLive], ["trash", "Discard all", discardLive]);
  }
  return items;
}

$("#pv-ask-btn").addEventListener("click", () => ($("#pv-ask").hidden ? openAsk() : closeAsk()));
$("#pv-ask-close").addEventListener("click", closeAsk);
$("#pv-ask").addEventListener("submit", attempt(async (e) => { e.preventDefault(); await send(); }));
$("#pv-ask-text").addEventListener("input", fitText);
$("#pv-ask-text").addEventListener("keydown", (e) => {
  if (e.key === "Enter" && !e.shiftKey && !e.isComposing) { e.preventDefault(); if (!e.repeat) $("#pv-ask").requestSubmit(); }
  if (e.key === "Escape") { e.preventDefault(); e.stopPropagation(); closeAsk(); $("#pv-ask-btn").focus(); }
});
$("#pv-diff-close").addEventListener("click", () => { closeDiff(); });
// Esc closes the diff first (before the pane, the task or the commit), but
// not from a text field or editor outside the diff: that Esc is the field's.
addEventListener("keydown", (e) => {
  if (e.key !== "Escape" || !lv.diffOpen || document.querySelector("dialog[open]")) return;
  if (isTyping(e.target) && !e.target.closest?.("#pv-diff")) return;
  e.preventDefault();
  e.stopImmediatePropagation();
  closeDiff();
}, true);
// C opens Change… while the pane shows (desktop: its bar; a phone has the menu).
addEventListener("keydown", (e) => {
  if (e.key !== "C" || e.ctrlKey || e.metaKey || e.altKey || e.isComposing || $("#d-preview").hidden || !desktop.matches) return;
  if (isTyping(e.target) || document.querySelector("dialog[open], .pop-menu, #draw-bar:not([hidden])")) return;
  if (openAsk()) { e.preventDefault(); e.stopImmediatePropagation(); }
}, true);
document.addEventListener("visibilitychange", () => { if (!document.hidden && lv.key) load(); });
