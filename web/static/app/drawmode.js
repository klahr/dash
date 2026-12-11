import { shortSHA } from "../commitnav.js";
import { COLORS, drawSurface } from "../draw.js";
import { renderMarkdown } from "../editor.js";
import { $, $$, dateTimeText, h, ib, ico, plural } from "./dom.js";
import * as store from "./store.js";
import { setStatus } from "./status.js";
import { desktop } from "./viewport.js";
import { api, here, on } from "./api.js";
import { ask, attempt, busy, fail, openSheet, toast } from "./dialogs.js";
import { attachThumb, uploadFile } from "./attachments.js";
import { state, taskProject } from "./state.js";
import { baseBranch, multi, projectKey } from "./events.js";
import { selectProject } from "./projects.js";
import { closable, title } from "./branches.js";
import { agoText, byTime } from "../time.js";
import { loadDiff, renderActions } from "./detail.js";
import { PV_LABEL, commitShown, hidePreview, isTermPreview, paneIn, previewOf, previewTodo, pv, renderPreview, shownPreview } from "./preview.js";
import { canEditDiff, openDiffEdit } from "./diffedit.js";
import { canComment, commentRow, commentsBar, commentsFor, keepCommentBoxes, progressBar, restoreDrafts, reviewProgress, sentComments, sentRow, sinceBar, viewedBox, viewedFiles } from "./review.js";
import { setTodoChatMode, todoChat } from "./chat.js";
import { isTyping, openDialog } from "./vim.js";
import { popMenu } from "./popmenu.js";
import { askChat } from "./palette.js";
import { shotsView } from "./screenshots.js";
import { renderHints } from "./hints.js";
import { addPicture, canEditLive } from "./liveedit.js";

// The chat pane (Attach to chat), loaded when first used: it draws itself as
// it loads, so importing it here would change the order the modules start in.
const chatPane = () => import("./chatpane.js");

export { popMenu }; // from popmenu.js, where planning.js finds it too

// ------------------------------------------------------------------ preview draw mode
// Draw (P) freezes the preview: the page in the iframe renders itself to a
// PNG (the proxy adds a small capture script to every page it serves, see
// internal/preview/capture.go), which replaces the live page. Marks and the
// crop are drawn on a canvas in Dash's page, so they can't drift. On a task's
// preview, Add to rework notes uploads the result as a picture for the rework
// notes; on a commit's (History, Run), Attach to chat puts it in a chat's composer.
// draw.src is what the picture is of (drawSource's).
export const draw = { on: false, busy: false, src: null, meta: null, surface: null };
// Pictures and notes waiting to be sent back, per task: { items: [upload], text, prefix }.
const shots = new Map();

function captureFrame(frame, origin) {
  return new Promise((resolve, reject) => {
    const id = Math.random().toString(36).slice(2);
    let acked = false;
    const finish = (fn, v) => { clearTimeout(noAck); clearTimeout(tooLong); removeEventListener("message", onMsg); fn(v); };
    const onMsg = (e) => {
      if (e.source !== frame.contentWindow || e.origin !== origin || e.data?.id !== id) return;
      if (e.data.type === "dash:capture-ack") acked = true;
      else if (e.data.type === "dash:captured") e.data.error ? finish(reject, new Error(`The page couldn't draw itself: ${e.data.error}`)) : finish(resolve, e.data);
    };
    addEventListener("message", onMsg);
    const noAck = setTimeout(() => acked || finish(reject, new Error("The page didn't answer. It may still be loading, or it isn't a page from the preview: reload it and try again.")), 2500);
    const tooLong = setTimeout(() => finish(reject, new Error("Taking the snapshot took too long.")), 30000);
    try { frame.contentWindow.postMessage({ type: "dash:capture", id }, origin); } catch (e) { finish(reject, e); }
  });
}

// askFrame sends the preview's capture script a quick question (where the
// page is, which elements are under some points) and resolves to its answer,
// or null when it doesn't answer in time (an old page, or one still loading).
export function askFrame(frame, origin, msg, answer, ms = 1500) {
  return new Promise((resolve) => {
    const id = Math.random().toString(36).slice(2);
    const finish = (v) => { clearTimeout(timer); removeEventListener("message", onMsg); resolve(v); };
    const onMsg = (e) => {
      if (e.source === frame.contentWindow && e.origin === origin && e.data?.id === id && e.data.type === answer) finish(e.data);
    };
    addEventListener("message", onMsg);
    const timer = setTimeout(() => finish(null), ms);
    try { frame.contentWindow.postMessage({ ...msg, id }, origin); } catch { finish(null); }
  });
}

// Exact capture (desktop Chrome and Edge): the browser's own tab capture,
// cropped to the preview, for pages a DOM rendering gets wrong (WebGL, video,
// some CSS). It asks for permission each time, so it's an option, not the default.
const exactCapture = {
  // preferCurrentTab and Region Capture (cropTo) are Chromium's, on desktop:
  // not on phones (iOS has no screen capture at all), Firefox or Safari.
  supported: () => !!navigator.mediaDevices?.getDisplayMedia && "CropTarget" in window && !!window.BrowserCaptureMediaStreamTrack?.prototype.cropTo && desktop.matches,
  get on() { return store.flag("dash.drawExact"); },
  set on(v) { store.setFlag("dash.drawExact", v); },
};

// grabTab captures one frame of this tab, cropped to frame, as a picture of
// frame's CSS size. Resolves to null when the user says no.
async function grabTab(frame) {
  let stream;
  try {
    stream = await navigator.mediaDevices.getDisplayMedia({
      video: { displaySurface: "browser", frameRate: 30 }, audio: false,
      preferCurrentTab: true, selfBrowserSurface: "include", surfaceSwitching: "exclude", monitorTypeSurfaces: "exclude",
    });
  } catch (e) {
    if (e.name === "NotAllowedError" || e.name === "AbortError") return null;
    throw e;
  }
  const [track] = stream.getVideoTracks();
  const video = document.createElement("video");
  try {
    try {
      await track.cropTo(await CropTarget.fromElement(frame)); // fails unless this tab is the one shared
    } catch {
      throw new Error("Share this tab (not another tab or window) to capture the preview exactly.");
    }
    video.muted = true;
    video.playsInline = true;
    video.srcObject = stream;
    await video.play();
    // Wait for frames of the cropped area: sharing may also show a bar that
    // makes the page (and the preview) a little shorter.
    const nextFrame = () => new Promise((ok) => { video.requestVideoFrameCallback?.(() => ok()); setTimeout(ok, 100); });
    const until = performance.now() + 3000;
    let fresh = 0;
    for (;;) {
      await nextFrame();
      const w = frame.clientWidth, h = frame.clientHeight;
      const fits = video.readyState >= 2 && video.videoWidth && Math.abs(video.videoWidth / video.videoHeight - w / h) < 0.02;
      if ((fits && ++fresh >= 3) || performance.now() > until) break;
    }
    const w = frame.clientWidth, h = frame.clientHeight;
    const canvas = document.createElement("canvas");
    canvas.width = video.videoWidth;
    canvas.height = Math.round(h * (video.videoWidth / w));
    canvas.getContext("2d").drawImage(video, 0, 0, canvas.width, canvas.height);
    return { bitmap: await createImageBitmap(canvas), width: w, height: h };
  } finally {
    track.stop();
    video.srcObject = null;
  }
}

function drawSurfaceOnce() {
  draw.surface ||= drawSurface($("#draw-stage"), { onChange: renderDrawBar });
  return draw.surface;
}

// snapshot takes the picture to draw on: the page's own rendering, or with
// exact, the tab's real pixels. Resolves to { bitmap, width, height, path,
// scroll, … }, or null when the user turned down the screen capture.
async function snapshot(frame, origin, exact) {
  if (!exact) {
    $("#draw-wait").hidden = false;
    try {
      const shot = await captureFrame(frame, origin);
      return { ...shot, bitmap: await createImageBitmap(shot.blob), exact: false };
    } finally {
      $("#draw-wait").hidden = true;
    }
  }
  // Nothing of Dash's may cover the preview while the tab is captured.
  const where = await askFrame(frame, origin, { type: "dash:where" }, "dash:here");
  const shot = await grabTab(frame);
  return shot && { ...where, ...shot, exact: true };
}

// drawSource is what the preview pane shows, to draw on: a task's preview
// ({ key: its id, todo }) or a commit's ({ key: "commit:<sha>", todo: null }),
// with the preview p and where it is from (about: a branch, a commit).
function drawSource() {
  if (pv.commit) {
    const c = commitShown();
    return { key: `commit:${pv.commit.sha}`, todo: null, p: shownPreview(), about: c?.short || shortSHA(pv.commit.sha) };
  }
  const t = state.todos.get(pv.todo);
  return t ? { key: t.id, todo: t, p: previewOf(t.id), about: t.worktree?.branch } : null;
}
// The source the picture was taken of, while the pane still shows it.
const drawnSource = () => { const s = drawSource(); return s && s.key === draw.src?.key ? s : null; };

export async function startDraw() {
  if (draw.on || draw.busy) return;
  const src = drawSource();
  const p = src?.p;
  if (src?.todo && isTermPreview(p)) return; // nothing to draw on: Rework with transcript instead
  if (!p || p.state !== "live" || !pv.shown) throw new Error("Start the preview first: draw mode works on the live page.");
  if (!p.url) throw new Error("Drawing needs a preview domain (-preview-domain): the snapshot is taken through Dash's preview proxy.");
  draw.busy = true;
  try {
    const shot = await snapshot($("#pv-iframe"), new URL(p.url).origin, exactCapture.supported() && exactCapture.on);
    if (!shot) return;
    if (drawSource()?.key !== src.key) return shot.bitmap.close(); // closed meanwhile
    draw.on = true;
    draw.src = src;
    draw.meta = shot;
    $("#d-preview").classList.add("drawing");
    $("#draw-stage").hidden = false;
    $("#draw-bar").hidden = false;
    // A task's picture goes to its rework notes, a commit's to a chat.
    $("#draw-add").hidden = !src.todo;
    $("#draw-attach").hidden = !!src.todo;
    $("#draw-live").hidden = !canEditLive();
    drawSurfaceOnce().open(shot.bitmap, shot.width, shot.height);
    renderPreview();
  } finally {
    draw.busy = false;
  }
}

// retakeDraw swaps the picture for one taken the other way (exact or not),
// keeping the marks; the choice is remembered for the next time.
async function retakeDraw(exact) {
  const p = drawnSource()?.p;
  if (!draw.on || draw.busy || !p?.url) return;
  draw.busy = true;
  const preview = $("#d-preview");
  // Show the live page for a moment: that's what a screen capture sees.
  if (exact) { preview.classList.remove("drawing"); $("#draw-stage").hidden = true; }
  try {
    const shot = await snapshot($("#pv-iframe"), new URL(p.url).origin, exact);
    if (!shot) return;
    exactCapture.on = exact;
    if (!draw.on) return shot.bitmap.close();
    draw.meta = shot;
    draw.surface.replace(shot.bitmap, shot.width, shot.height);
    if (exact) toast("Exact capture: real pixels from the screen");
  } finally {
    draw.busy = false;
    if (draw.on) { preview.classList.add("drawing"); $("#draw-stage").hidden = false; }
    renderDrawBar();
  }
}

export function endDraw() {
  if (!draw.on) return;
  const shot = draw.src?.shot;
  draw.on = false;
  draw.src = null;
  draw.surface?.close();
  $("#d-preview").classList.remove("drawing");
  $("#draw-stage").hidden = true;
  $("#draw-bar").hidden = true;
  // A screenshot opened the pane only to draw on: it goes with the drawing.
  if (shot?.opened && pv.todo && !previewOf(pv.todo)) return hidePreview();
  if (pv.todo || pv.commit) renderPreview();
}

// drawScreenshot opens one of a task's before/after screenshots (src, see
// screenshots.js) in Draw, in the preview's pane: its marks go to the task's
// rework notes as a preview's picture does. meta: { path, scale, about }.
export async function drawScreenshot(t, src, meta) {
  if (draw.on || draw.busy || !canRework(t)) return;
  draw.busy = true;
  try {
    const res = await fetch(src, { credentials: "same-origin" });
    if (!res.ok) throw new Error("The screenshot couldn't be loaded.");
    const bitmap = await createImageBitmap(await res.blob());
    if (state.detail !== t.id) return bitmap.close(); // closed meanwhile
    const opened = pv.todo !== t.id;
    if (opened) {
      if (pv.commit) hidePreview();
      paneIn($("#detail"));
      pv.todo = t.id;
    }
    const scale = meta.scale || 1, width = Math.round(bitmap.width / scale), height = Math.round(bitmap.height / scale);
    draw.on = true;
    draw.src = { key: t.id, todo: t, p: previewOf(t.id), about: t.worktree?.branch, shot: { opened, about: meta.about } };
    draw.meta = { path: meta.path, width, height, exact: false };
    $("#d-preview").classList.add("drawing");
    $("#draw-stage").hidden = false;
    $("#draw-bar").hidden = false;
    $("#draw-add").hidden = false;
    $("#draw-attach").hidden = true;
    drawSurfaceOnce().open(bitmap, width, height);
    renderPreview();
    renderActions(t);
  } finally {
    draw.busy = false;
  }
}

function renderDrawBar() {
  const s = draw.surface;
  if (!s) return;
  for (const b of $$("#draw-bar [data-tool]")) b.setAttribute("aria-pressed", String(b.dataset.tool === s.tool));
  for (const b of $$("#draw-bar [data-color]")) b.setAttribute("aria-pressed", String(COLORS[b.dataset.color] === s.color));
  $("#draw-undo").disabled = !s.canUndo;
  $("#draw-clear").disabled = s.empty;
  const { w, h } = s.size;
  $("#draw-size").textContent = s.crop ? `${Math.round(w)}×${Math.round(h)}` : "";
  const ex = $("#draw-exact");
  ex.hidden = !exactCapture.supported() || !!draw.src?.shot; // a screenshot has no live page to take again
  ex.setAttribute("aria-pressed", String(!!draw.meta?.exact));
}

// markHints asks the page which element is under each mark (an arrow's tip,
// the middle of a circle, box or pen stroke), for the notes: "circle → button.primary ("Save webhook")". The page is
// still there behind the picture, at the same scroll. Empty when it can't tell.
async function markHints(origin) {
  const marks = draw.surface.marks();
  if (!marks.length) return [];
  const res = await askFrame($("#pv-iframe"), origin, { type: "dash:inspect", points: marks.map(({ x, y }) => ({ x, y })), scroll: draw.meta.scroll }, "dash:inspected");
  if (!res || !Array.isArray(res.hints)) return [];
  if (draw.meta.path && res.path !== draw.meta.path) return []; // another page by now
  const colours = new Set(marks.map((m) => m.color)).size > 1;
  return marks.map((m, i) => {
    const h = res.hints[i];
    if (!h?.selector) return null;
    const what = colours && m.color ? `${m.color} ${m.t}` : m.t;
    return `${what} → ${h.selector}${h.text ? ` (${JSON.stringify(h.text)})` : ""}`;
  }).filter(Boolean);
}

// "/settings · 390×844 · dash/todo-3f9a" for the notes: where the picture is
// from (a task's branch, or the commit).
function shotContext(src) {
  const m = draw.meta;
  return [m.path || "/", `${m.width}×${m.height}`, draw.src?.shot?.about || src.about].filter(Boolean).join(" · ");
}

// shotPicture flattens the picture (marks and crop) to a PNG, and asks the
// page which elements are under its marks.
async function shotPicture(src) {
  const p = src.p;
  const [blob, hints] = await Promise.all([
    draw.surface.flatten(),
    p?.url && !draw.src?.shot ? markHints(new URL(p.url).origin).catch(() => []) : [], // a screenshot's page isn't in the preview
  ]);
  return { blob, hints };
}

const shotName = (path) => `preview${(path || "/").split(/[?#]/)[0].replace(/[^a-z0-9]+/gi, "-").replace(/-+$/, "") || ""}.png`;

async function addShot() {
  const src = drawnSource();
  if (!src?.todo) return attachShot();
  const t = src.todo, p = src.p;
  if (draw.busy) return;
  draw.busy = true;
  await busy($("#draw-add"), async () => {
    const { blob, hints } = await shotPicture(src);
    const prefix = p?.prefix ?? here();
    const a = await uploadFile(new File([blob], shotName(draw.meta.path), { type: "image/png" }), prefix);
    const entry = shots.get(t.id) || { items: [], text: "", prefix };
    entry.items.push(a);
    // The marks' elements go with the picture, one per line, and the note after them.
    const about = hints.length ? `${shotContext(src)}\n${hints.map((x) => `- ${x}`).join("\n")}\n` : `${shotContext(src)}: `;
    entry.text = `${entry.text.trimEnd()}${entry.text.trim() ? "\n\n" : ""}${about}`;
    shots.set(t.id, entry);
    endDraw();
    renderReworkBox();
    if (desktop.matches) {
      const ta = $("#d-rework textarea");
      ta?.focus();
      ta?.setSelectionRange(ta.value.length, ta.value.length);
    } else if (await reworkTodo(t)) {
      hidePreview();
    }
  }).finally(() => { draw.busy = false; });
}

// attachShot is a commit preview's Draw → Attach to chat: the picture goes
// into the composer of the chat tab names (chatTargets'; the first by
// default), with where it is from and the elements under its marks.
async function attachShot(tab) {
  const src = drawnSource();
  if (!src || src.todo || draw.busy) return;
  draw.busy = true;
  await busy($$("#draw-attach button"), async () => {
    const { attachToChat, chatTargets } = await chatPane();
    tab ||= chatTargets()[0].tab;
    const { blob, hints } = await shotPicture(src);
    const text = `${shotContext(src)}${hints.length ? `\n${hints.map((x) => `- ${x}`).join("\n")}` : ""}\n`;
    const file = new File([blob], shotName(draw.meta.path), { type: "image/png" });
    endDraw();
    attachToChat(tab, [file], text);
    toast("Picture added to the chat: say what to change, and send");
  }).finally(() => { draw.busy = false; });
}

// liveShot is Draw → Change it live: the picture goes with the next live
// edit request (liveedit.js), with where it is from and the elements under
// its marks put in the request's box to say what to change about them.
async function liveShot() {
  const src = drawnSource();
  if (!src || draw.busy || !canEditLive()) return;
  draw.busy = true;
  await busy($("#draw-live"), async () => {
    const { blob, hints } = await shotPicture(src);
    const a = await uploadFile(new File([blob], shotName(draw.meta.path), { type: "image/png" }), src.p?.prefix ?? here());
    endDraw();
    const ta = $("#pv-ask-text");
    if (hints.length && !ta.value.trim()) ta.value = `${hints.map((x) => `- ${x}`).join("\n")}\n`;
    addPicture(a);
  }).finally(() => { draw.busy = false; });
}

// The ▾ beside Attach to chat: which chat the picture goes to.
async function pickChat(anchor) {
  if (!drawnSource() || draw.busy) return;
  const list = (await chatPane()).chatTargets();
  return popMenu(anchor, [list.map((c) => [c.icon, c.label, () => attachShot(c.tab), { checked: c.current ? true : undefined }])], { heading: "Attach to chat" });
}

async function copyShot() {
  const s = draw.surface;
  if (!s || !draw.on) return;
  const png = s.flatten();
  try {
    if (!window.ClipboardItem || !navigator.clipboard?.write) throw new Error("no image clipboard");
    await navigator.clipboard.write([new ClipboardItem({ "image/png": png })]); // a promise keeps Safari's user gesture
    toast("Picture copied");
  } catch {
    copyThis(await png); // clipboard needs https or localhost
  }
}

// The "Copy this" fallback for a picture: shown big, to copy or save by hand.
function copyThis(blob) {
  const url = URL.createObjectURL(blob);
  openSheet({
    title: "Copy this", cls: "copy-sheet",
    body: [
      h("img", { class: "copy-img", src: url, alt: "The picture from the preview" }),
      h("p", { class: "hint" }, "This browser can't put pictures on the clipboard here. Right-click or long-press the picture to copy or save it."),
    ],
    footer: [
      h("a", { class: "btn", href: url, download: shotName(draw.meta?.path) }, ico("down"), "Download"),
      ib({ class: "btn primary", value: "ok" }, "check", "Done"),
    ],
    onClose: () => URL.revokeObjectURL(url),
  });
}

// The rework box sits beside the preview (above the task's action bar): the
// pictures added so far and the notes that go with them.
export function renderReworkBox() {
  const box = $("#d-rework");
  const t = state.todos.get(state.detail);
  const entry = t && shots.get(t.id);
  // Notes with no picture left go with the last picture: hidden, they would
  // still be unsent (reworkDirty) with no way to see or discard them.
  if (entry && !entry.items.length) shots.delete(t.id);
  if (!entry?.items.length || !canRework(t)) { box.hidden = true; box.replaceChildren(); return; }
  if (box.dataset.todo === t.id && !box.hidden && box.querySelectorAll(".chip").length === entry.items.length) return; // keep focus and caret
  box.dataset.todo = t.id;
  const n = entry.items.length;
  const ta = h("textarea", { rows: 3, placeholder: "What should change?", "aria-label": "Rework notes", value: entry.text,
    oninput: () => { entry.text = ta.value; },
    onkeydown: (e) => { if (e.key === "Enter" && (e.ctrlKey || e.metaKey)) { e.preventDefault(); attempt(() => sendShots(t))(); } } });
  ta.value = entry.text;
  const discard = async () => {
    if (!await ask({ title: `Discard ${plural(entry.items.length, "picture")} and the notes?`, ok: "Discard", danger: true })) return;
    if (shots.get(t.id) !== entry) return;
    shots.delete(t.id);
    renderReworkBox();
  };
  box.replaceChildren(
    h("div", { class: "rework-head" },
      h("strong", {}, "Rework notes"),
      h("span", { class: "hint" }, `${plural(n, "picture")} from the preview`),
      h("span", { class: "pv-spacer" }),
      ib({ class: "link", type: "button", onclick: discard, title: "Throw these pictures and notes away" }, "x", "Discard")),
    h("div", { class: "attach" }, entry.items.map((a) => attachThumb(a, attempt(async () => {
      // The last picture takes the box, and so the notes typed, with it.
      if (entry.items.length === 1 && entry.items[0] === a && entry.text.trim()) return discard();
      entry.items = entry.items.filter((x) => x !== a);
      renderReworkBox();
    }), { prefix: entry.prefix }))),
    ta,
    h("div", { class: "rework-actions" },
      h("span", { class: "hint" }, pv.todo === t.id ? "Draw (P) to add more" : ""),
      ib({ class: "btn small primary rework-send", type: "button", disabled: sending.has(t.id), title: "Rework with these notes (Ctrl+Enter)", onclick: attempt(() => sendShots(t)) }, "redo", "Rework")));
  box.hidden = false;
}

// reworkDirty: rework pictures or notes not sent yet. Reloading or closing
// the tab asks first rather than losing them.
const reworkDirty = () => [...shots.values()].some((e) => e.items.length || e.text.trim());
addEventListener("beforeunload", (e) => { if (reworkDirty()) e.preventDefault(); });

// The tasks whose rework notes are being sent: a second Rework waits for none.
const sending = new Set();

async function sendShots(t) {
  const entry = shots.get(t.id);
  if (!entry || sending.has(t.id)) return;
  sending.add(t.id);
  const sendBtn = (on) => { const b = $("#d-rework").dataset.todo === t.id && $("#d-rework .rework-send"); if (b) b.disabled = on; };
  sendBtn(true);
  try {
    await api("POST", `/api/todos/${t.id}/rework`, { feedback: entry.text.trim(), attachments: entry.items.map((a) => a.id),
      comments: ((state.todos.get(t.id) || t).comments?.length || 0) > 0 }, entry.prefix);
  } finally {
    sending.delete(t.id);
    sendBtn(false);
  }
  shots.delete(t.id);
  renderReworkBox();
  toast("Sent for rework");
  hidePreview();
}

$("#pv-draw-btn").addEventListener("click", attempt(() => (draw.on ? endDraw() : startDraw())));
$("#draw-done").addEventListener("click", endDraw);
$("#draw-exact").addEventListener("click", attempt(() => retakeDraw(!draw.meta?.exact)));
$("#draw-add").addEventListener("click", attempt(addShot));
$("#draw-live").addEventListener("click", attempt(liveShot));
$("#draw-chat").addEventListener("click", attempt(() => attachShot()));
$("#draw-chat-pick").addEventListener("click", attempt((e) => pickChat(e.currentTarget)));
$("#draw-copy").addEventListener("click", attempt(copyShot));
$("#draw-undo").addEventListener("click", () => draw.surface?.undo());
$("#draw-clear").addEventListener("click", () => draw.surface?.clear());
$$("#draw-bar [data-tool]").forEach((b) => b.addEventListener("click", () => { drawSurfaceOnce().tool = b.dataset.tool; }));
$$("#draw-bar [data-color]").forEach((b) => {
  b.style.setProperty("--swatch", COLORS[b.dataset.color]);
  b.addEventListener("click", () => { drawSurfaceOnce().color = COLORS[b.dataset.color]; });
});
// Draw mode's keys come before the app's (Esc would close the task).
const DRAW_KEYS = { p: "pen", a: "arrow", o: "circle", b: "box", c: "crop" };
addEventListener("keydown", (e) => {
  if (!draw.on || e.altKey || e.isComposing || openDialog() || isTyping(e.target) || $(".pop-menu")) return; // an open menu has its own keys
  const k = e.key.length === 1 ? e.key.toLowerCase() : e.key;
  if ((k === "Enter" || k === " ") && e.target.closest?.("button, a, [role=button], select")) return; // the focused control's own
  const s = draw.surface;
  if (k === "Shift" || k === "Control" || k === "Meta") return;
  e.stopImmediatePropagation();
  if ((e.ctrlKey || e.metaKey) && k === "z") { e.preventDefault(); return s.undo(); }
  if (e.ctrlKey || e.metaKey) return; // the browser's own (copy, zoom, …)
  if (k === "Escape") { e.preventDefault(); return endDraw(); }
  if (k === "Enter") { e.preventDefault(); return attempt(addShot)(); }
  if (k === "l" && canEditLive()) { e.preventDefault(); return attempt(liveShot)(); }
  if (DRAW_KEYS[k]) { s.tool = DRAW_KEYS[k]; return; }
  if (k === "x" && exactCapture.supported() && !draw.src?.shot) { attempt(() => retakeDraw(!draw.meta?.exact))(); return; }
  if (["1", "2", "3"].includes(k)) { s.color = Object.values(COLORS)[k - 1]; return; }
}, true);

// "Previews (n)" in the status popover: every running preview, on every
// computer; a crashed one lights the status icon's dot.
export let previewsSheet = null;
export function renderPreviewsStatus() {
  const list = [...state.previews.values()];
  if (!list.length) { setStatus("previews", null); return; }
  const crashed = list.filter((p) => p.state === "crashed").length;
  const starting = list.filter((p) => p.state !== "live" && p.state !== "crashed").length;
  setStatus("previews", {
    tone: crashed ? "warn" : "info", label: `Previews (${list.length})`,
    text: [plural(list.length, "running preview"), starting ? `${starting} starting` : "", crashed ? `${crashed} crashed` : ""].filter(Boolean).join(", "),
    action: { label: "Show", run: openPreviews },
  });
}

export function openPreviews() {
  const body = h("div", { class: "pv-list" });
  const { dialog: d } = openSheet({
    title: "Running previews", cls: "previews-sheet", body: [body],
    footer: ib({ class: "btn danger", type: "button", onclick: attempt(stopAllPreviews) }, "stop", "Stop all"),
    onClose: () => { previewsSheet = null; },
  });
  const render = () => {
    const list = [...state.previews.values()].sort((a, b) => byTime(b.started_at, a.started_at));
    if (!list.length) return d.close();
    body.replaceChildren(...list.map((p) => previewRow(p, { before: () => d.close() })));
  };
  previewsSheet = { render };
  render();
}

// previewProject is the project task preview p (a state.previews entry) is of.
export const previewProject = (p) => (state.projects || []).find((x) => x.id === p.project_id && x.machine === p.machine);

// previewRow is a row for task preview p, as the Running previews sheet and
// the Preview page (commitpreview.js) list it: its dot, its task (which opens
// the task's preview, in its project), and Stop. before runs first on a click.
export function previewRow(p, { before = () => {} } = {}) {
  const proj = previewProject(p);
  return h("div", { class: "pv-row" },
    h("span", { class: `pv-dot ${p.state}`, "aria-hidden": "true" }),
    h("button", { class: "pv-row-main", type: "button", onclick: attempt(async () => {
      before();
      if (proj && projectKey(proj) !== projectKey(state.project)) await selectProject(proj);
      const t = state.todos.get(p.todo_id) || await api("GET", `/api/todos/${p.todo_id}`, null, p.prefix);
      state.todos.set(t.id, t);
      await previewTodo(t);
    }) },
      h("span", { class: "pv-row-title" }, p.title || p.todo_id),
      h("span", { class: "pv-row-sub" }, [proj?.name, multi() ? p.machine : null, PV_LABEL[p.state] || p.state, p.kind === "terminal" ? "terminal" : `:${p.port}`].filter(Boolean).join(" · "))),
    ib({ class: "icon-btn", type: "button", title: "Stop", "aria-label": `Stop the preview of ${p.title}`, onclick: attempt(async () => {
      await api("DELETE", `/api/todos/${p.todo_id}/preview`, null, p.prefix);
    }) }, "stop"));
}

async function stopAllPreviews() {
  const all = [...state.previews.values()];
  const prefixes = new Set(all.map((p) => p.prefix));
  const where = prefixes.size > 1 ? ` on ${prefixes.size} computers` : "";
  if (!await ask({ title: `Stop all ${plural(all.length, "preview")}${where}?`, ok: "Stop all", danger: true })) return;
  // Every computer at once: one that's offline doesn't keep the others' previews running.
  const list = [...prefixes];
  const res = await Promise.allSettled(list.map((prefix) => api("DELETE", "/api/previews", null, prefix)));
  const n = res.reduce((sum, r) => sum + (r.status === "fulfilled" ? r.value?.stopped || 0 : 0), 0);
  const failed = list.filter((_, i) => res[i].status === "rejected");
  // Close the shown preview unless its computer is one that failed: that one is still running.
  const shown = shownPreview();
  if (!shown || !failed.includes(shown.prefix)) hidePreview();
  if (!failed.length) return toast(`Stopped ${plural(n, "preview")}`);
  const name = (prefix) => all.find((p) => p.prefix === prefix)?.machine || "This computer";
  toast(failed.map((prefix) => `${name(prefix)}: ${res[list.indexOf(prefix)].reason?.message || "failed"}`).join("; "),
    { tone: "error", head: `Stopped ${plural(n, "preview")}; failed on ${plural(failed.length, "computer")}` });
}

// The task chat already gives Claude the task's instructions and diff, and runs
// in its worktree; a project can replace this prompt in its settings.
// Keep it the same as model.DefaultReviewPrompt (internal/model/review.go),
// which the auto-approve rules' review asks.
export const DEFAULT_REVIEW_PROMPT = `Review this task's changes as a strict senior reviewer, before they are merged. Don't modify any files.

Check, in this order:
1. Correctness: does it fully do what the instructions ask? Bugs, unhandled edge cases, regressions, callers that break.
2. Security and data loss risks.
3. Tests: are the changes covered where the project has tests? Run the relevant ones if you can.
4. Scope: unrelated changes, leftover debug code, dead code, code that doesn't match the surrounding style.

Read the surrounding code where you need to. Start with a one-line verdict, "Ready to merge" or "Needs changes", then list each must-fix issue with file:line and a concrete fix, then optional nice-to-haves. Leave out praise and anything you haven't verified.`;

let reviewNext = false;
// takeReviewNext tells whether the turn being sent is the Review button's, once.
export function takeReviewNext() { const review = reviewNext; reviewNext = false; return review; }
export function reviewTodo() {
  if (todoChat.busy) return toast("Wait for Claude to finish answering");
  reviewNext = true;
  setTodoChatMode("chat"); // Claude reviews in the side chat
  const prompt = state.project?.review_prompt || DEFAULT_REVIEW_PROMPT;
  askChat(todoChat.input, $("#d-chat-form"), prompt, () => { state.pane = "timeline"; renderPane(); });
}

export const canRework = (t) => !!t?.worktree && ["review", "failed"].includes(t.status);
// reworkLabel: for a task that changed no files Rework is asking for changes.
export const reworkLabel = (t) => closable(t) ? "Ask for changes…" : "Rework…";
// text prefills the notes, e.g. from the task chat. Pictures added from the
// preview's draw mode (and their notes) come along. Resolves true once sent.
// The task's comments on its diff (Changes) go with them, before the notes.
// p is t's project (Needs you sends rework to tasks of any project).
export async function reworkTodo(t, text = "", p = taskProject(t)) {
  const shot = shots.get(t.id);
  const value = [shot?.text.trim(), text].filter(Boolean).join("\n\n");
  const n = (state.todos.get(t.id) || t).comments?.length || 0;
  // The notes and files stay as a draft until the rework is sent.
  const send = (res) => api("POST", `/api/todos/${t.id}/rework`, { feedback: res.text, attachments: res.attachments, comments: n > 0 }, p?.prefix || "");
  const res = n
    ? await ask({ title: `Send rework with ${plural(n, "comment")}`, body: "Claude continues in the same worktree and addresses each of your comments on the changes. Add a note for all of them if you like.", input: true, value, placeholder: "Anything else? (optional)", ok: "Send rework", attach: true, attachments: shot?.items || [], send })
    : closable(t)
    ? await ask({ title: "Ask for changes", body: "Claude continues in the same worktree with your message and runs again. Paste or attach a screenshot if it helps.", input: true, value, placeholder: "What should Claude do?", ok: "Send", attach: true, attachments: shot?.items || [], send })
    : await ask({ title: "Rework", body: "Claude continues in the same worktree with your rework notes. Paste or attach a screenshot to show what's wrong.", input: true, value, placeholder: "What should change?", ok: "Rework", attach: true, attachments: shot?.items || [], send });
  if (res === null) return false;
  shots.delete(t.id);
  renderReworkBox();
  toast(closable(t) ? "Sent to Claude" : "Sent for rework");
  return true;
}

export async function revertTodo(t) {
  if (t.status !== "merged" || t.revert) throw new Error("Only merged tasks can be reverted.");
  const p = taskProject(t); // on the all-projects board, the task's own
  const pr = p?.merge_mode === "pr";
  const pushes = p?.auto_push || !!p?.runs_on?.length;
  const ok = await ask({
    title: `Revert "${title(t)}"?`,
    body: pr ? `Opens a pull request that undoes this change on ${baseBranch(p)}.`
      : `Adds a commit that undoes this change on ${baseBranch(p) || "the default branch"}${pushes ? " and pushes it" : ""}. If later work conflicts, Claude gets a task to undo it by hand.`,
    ok: pr ? "Open revert PR" : "Revert", danger: true,
  });
  if (!ok) return;
  await api("POST", `/api/todos/${t.id}/revert`);
  toast("Reverting…");
}

$$(".pane-tabs .segmented button").forEach((b) => b.addEventListener("click", () => { state.pane = b.dataset.pane; renderPane(); }));

// refreshPane is renderPane for an update of the open task: the diff is
// built again only when something it shows changed (the task updates often
// while in review, a 5,000-line diff is tens of thousands of nodes).
export function refreshPane() {
  if (drawn.text !== state.diff || drawn.key !== diffKey(state.todos.get(state.detail))) return renderPane();
  renderViewed();
  renderHints();
}

export function renderPane() {
  $$(".pane-tabs .segmented button").forEach((b) => b.setAttribute("aria-selected", String(b.dataset.pane === state.pane)));
  $("#d-diff").hidden = state.pane !== "diff";
  const chatShown = $("#d-chat").hidden && state.pane === "timeline";
  $("#d-chat").hidden = state.pane !== "timeline";
  renderDiff(state.diff);
  renderHints();
  if (chatShown) todoChat.toEnd();
}

// A patch (git diff/show output) as its files: path, the lines after the
// header, and +/- counts.
export function parseDiff(text) {
  const files = [];
  let cur = null;
  for (const line of text.split("\n")) {
    if (line.startsWith("diff --git")) {
      const path = line.replace(/^diff --git a\/(.*) b\/.*$/, "$1");
      // to: the path after the change (a rename's new name).
      cur = { path, to: line.replace(/^diff --git a\/.* b\/(.*)$/, "$1") || path, lines: [], add: 0, del: 0, deleted: false, added: false, binary: false };
      files.push(cur);
    } else if (cur) {
      if (line.startsWith("deleted file")) cur.deleted = true;
      if (line.startsWith("new file")) cur.added = true;
      const idx = /^index ([0-9a-f]+)\.\.([0-9a-f]+)/.exec(line);
      if (idx) cur.blobs = [idx[1], idx[2]]; // which image each side is, for the browser's cache
      if (line.startsWith("Binary files ")) cur.binary = true;
      if (/^(index |new file|deleted file|similarity|rename |old mode|new mode|--- |\+\+\+ )/.test(line)) continue;
      if (line.startsWith("+")) cur.add++;
      else if (line.startsWith("-")) cur.del++;
      cur.lines.push(line);
    }
  }
  return files;
}

// The goal coordinator's review note on the task's changes, above them,
// styled like Claude's review in the chat (Ask Claude). It only advises:
// Approve and Merge stay yours.
function goalNote(t) {
  const n = t?.goal_note;
  if (!n?.text) return null;
  const g = state.goals.get(n.goal);
  return h("div", { class: "msg assistant goal-review" },
    h("div", { class: "msg-from" }, ico("target"), `Coordinator${g ? ` · goal ${g.title}` : ""}`,
      n.at ? h("time", { datetime: n.at, title: dateTimeText(n.at) }, ` · ${agoText(n.at)}`) : null),
    h("div", { class: "reply", innerHTML: renderMarkdown(n.text) }),
    h("p", { class: "hint goal-review-hint" }, "The coordinator's review. Approving and merging stay yours."));
}

// What the project's auto-approve rules made of the task, above its changes:
// the rules it met, or the one it missed (it then waits in Review as usual).
function autoNote(t) {
  const a = t?.auto_approval;
  if (!a) return null;
  return a.approved
    ? h("p", { class: "auto-note ok" }, h("strong", {}, "Approved automatically. "), `Rules met: ${(a.matched || []).join("; ")}.`)
    : h("p", { class: "auto-note" }, h("strong", {}, "Not approved automatically: "), `${a.failed}.`);
}

// The diff text last parsed for the pane, and its files: the pane is drawn
// again often (the task updates while in review) with the same diff.
let parsed = { text: null, files: [] };
function parsedDiff(text) {
  if (parsed.text !== text) parsed = { text, files: parseDiff(text) };
  return parsed.files;
}

// What the pane's diff was last drawn for: renderViewed changes it in place
// only while it still shows that, and refreshPane leaves it alone while key
// (diffKey) is the same.
let drawn = { todo: null, text: null, key: null };
// diffKey is what the diff pane draws from, but the diff text itself: the
// tab, the open task but its files marked viewed (renderViewed shows those)
// and the time it changed, and its goal's name (goalNote).
const diffKey = (t) => JSON.stringify([state.diffSince, state.pane, state.goals.get(t?.goal_note?.goal)?.title,
  t ? { ...t, viewed: undefined, updated_at: undefined } : null]);

// lazyFile calls fill the first time details d (a file of a diff) opens, to
// build its rows: a folded file costs nothing until someone opens it. On the
// summary's click it fills before the browser opens it, so it never opens empty.
const fillers = new WeakMap();
export function lazyFile(d, fill) {
  let done = false;
  const once = () => { if (!done) { done = true; fill(); } };
  fillers.set(d, once);
  if (d.open) once();
  d.addEventListener("toggle", () => { if (d.open) once(); });
  d.addEventListener("click", (e) => { if (!d.open && e.target.closest("summary")?.parentElement === d) once(); });
  return d;
}
// setFileOpen opens (or folds) a file lazyFile set up, filled first.
function setFileOpen(d, open) {
  if (open) fillers.get(d)?.();
  if (d.open !== open) d.open = open;
}

// Above this many lines a file's diff shows its first part, and a button for the rest.
export const DIFF_LINES_SHOWN = 1500;
// cappedLines is diffLines(f, opts) for a file that may be very large: its
// first DIFF_LINES_SHOWN lines, then a button that shows them all.
export function cappedLines(f, opts) {
  if (f.lines.length <= DIFF_LINES_SHOWN) return diffLines(f, opts);
  const more = h("div", { class: "meta" }, ib({
    type: "button", class: "link", onclick: () => more.parentElement?.replaceChildren(...diffLines(f, opts)),
  }, "down", `Show ${plural(f.lines.length - DIFF_LINES_SHOWN, "more line")}`));
  return [...diffLines({ ...f, lines: f.lines.slice(0, DIFF_LINES_SHOWN) }, opts), more];
}

// The paths of files with comments in the open task's diff, saved or sent.
const commentedFiles = (t, sent) => new Set([...commentsFor(t?.id), ...sent].map((c) => c.file));

// paneProgress is the review progress bar above the diff of files: counted
// by lines changed over the task's whole diff (review_files) even when
// Changes shows only what changed since the last review.
function paneProgress(t, files, viewed) {
  const counted = t?.review_files?.length ? t.review_files : files.map((f) => ({ path: f.path, lines: f.add + f.del }));
  return canComment(t) && counted.length ? progressBar(reviewProgress(counted, viewed), "pane") : null;
}

// fileOpen: whether file path starts open: the user opened it, or it has
// comments and isn't viewed.
const fileOpen = (path, viewed, commented) => state.diffOpen.has(path) || (commented.has(path) && !viewed.has(path));

function renderDiff(text) {
  const files = parsedDiff(text);
  $("#d-diffstat").replaceChildren(...(files.length ? diffStat(files) : []));

  const t = state.todos.get(state.detail);
  drawn = { todo: t?.id ?? null, text, key: diffKey(t) };
  const reload = () => loadDiff().catch(fail);
  const sent = sentComments(t);
  // Files marked viewed fold, and say so; the bar above counts them.
  const viewed = viewedFiles(t);
  const progress = paneProgress(t, files, viewed);
  if (!files.length) {
    const since = state.diffSince?.todo === t?.id && !state.diffSince.full;
    const msg = text.startsWith("Error:") ? text : since ? "No changes since your last review." : t?.worktree ? "No changes compared to the default branch." : "Changes appear here once Claude has worked on this task.";
    $("#d-diff").replaceChildren(...[autoNote(t), goalNote(t), sinceBar(t, sent, reload), progress, h("p", { class: "pane-empty" }, msg)].filter(Boolean));
    return;
  }
  const commented = commentedFiles(t, sent);
  const editable = canEditDiff(t);
  const commentable = canComment(t);
  const comments = commentsFor(state.detail);
  // Which files are open is kept as the user opens and closes them: on the
  // header's click (or Enter), at once, since toggle comes later, maybe after
  // the diff was drawn again (Viewed folds a file the moment it is checked).
  const keep = (path, open) => state.diffOpen[open ? "add" : "delete"](path);
  const fileEls = files.map((f) => {
    // A file opened later gets its rows then, and the comments being typed on them back.
    let later = false;
    const d = diffFileFold(f, {
      imageURL: todoImageURL(t.id),
      attrs: {
        class: viewed.has(f.path) ? "viewed" : "",
        open: fileOpen(f.path, viewed, commented),
        onclick: (e) => {
          const d = e.currentTarget;
          if (e.target.closest("summary")?.parentElement === d && !e.target.closest("label, button")) keep(f.path, !d.open);
        },
        ontoggle: (e) => { if (e.target.isConnected) keep(f.path, e.target.open); },
      },
      extra: [
        viewedBox(t, f.path, viewed.has(f.path)),
        editable && !f.deleted && !f.binary ? ib({
          type: "button", class: "btn small diff-edit", title: `Edit ${f.to} before approving`, "aria-label": `Edit ${f.to}`,
          onclick: (e) => { e.preventDefault(); e.stopPropagation(); openDiffEdit(t.id, f.to).catch(fail); },
        }, "edit", "Edit") : null,
      ],
      fill: () => diffLines(f, {
        comments: comments.filter((c) => c.file === f.path),
        commentable,
        sent: sent.filter((c) => c.file === f.path),
      }),
      filled: () => { if (later) restoreDrafts(f.path); },
    });
    later = true;
    return d;
  });
  // Sent comments whose lines aren't in this diff are listed above it.
  const rest = sent.filter((c) => {
    const f = files.find((f) => f.path === c.file);
    if (!f) return true;
    const end = c.end_line || c.line;
    for (const l of numberedLines(f)) if (l.ln === end && l.side === c.side) return false;
    return true;
  });
  keepCommentBoxes(() => $("#d-diff").replaceChildren(...[autoNote(t), goalNote(t), sinceBar(t, rest, reload), shotsView(t), commentsBar(t), progress].filter(Boolean), ...fileEls));
}

// renderViewed shows a change to the open task's viewed files in its diff
// as drawn: each file's fold and Viewed box, and the progress bar, without
// building the diff again. It draws the pane again if it shows something else.
export function renderViewed() {
  const t = state.todos.get(state.detail);
  const pane = $("#d-diff");
  const els = [...pane.querySelectorAll(":scope > .diff-file")];
  if (!t || drawn.todo !== t.id || drawn.text !== state.diff || !els.length) return renderPane();
  const viewed = viewedFiles(t);
  const commented = commentedFiles(t, sentComments(t));
  for (const d of els) {
    const path = d.dataset.path;
    d.classList.toggle("viewed", viewed.has(path));
    const box = d.querySelector(":scope > summary .diff-viewed input");
    if (box) box.checked = viewed.has(path);
    setFileOpen(d, fileOpen(path, viewed, commented));
  }
  const progress = paneProgress(t, parsedDiff(state.diff), viewed);
  const old = pane.querySelector(":scope > .review-progress");
  if (old && progress) old.replaceWith(progress);
  else if (old || progress) renderPane();
}

// Images a diff shows instead of "Binary files … differ" (the server's
// diffImageTypes).
export const isDiffImage = (path) => /\.(png|jpe?g|gif|webp|svg)$/i.test(path || "");

// plusMinus is a change's lines added and removed, as "+add −del".
export const plusMinus = (add, del) => [h("span", { class: "plus" }, `+${add || 0}`), " ", h("span", { class: "minus" }, `−${del || 0}`)];
// diffStat is the lines added and removed over files (each with add and del).
export const diffStat = (files) => plusMinus(files.reduce((n, f) => n + f.add, 0), files.reduce((n, f) => n + f.del, 0));
// diffCounts is a file's counts in its fold's summary: "Binary" for a binary file.
export const diffCounts = (f) => h("span", { class: "counts" }, f.binary ? "Binary" : plusMinus(f.add, f.del));
// binaryNote is the body of a binary file with no image to show.
export const binaryNote = () => h("div", { class: "meta" }, "Binary file: no text diff.");

// todoImageURL is where the server serves the images in task id's diff, for
// diffFileFold's imageURL.
export const todoImageURL = (id) => (side, path, f) =>
  `/api/todos/${id}/image?side=${side}&path=${encodeURIComponent(path)}&v=${f.blobs?.[side === "old" ? 0 : 1] || ""}`;

// diffFileFold is file f of a parsed diff (parseDiff) as a fold: its path and
// counts in the summary, then extra; its rows, fill(f) (cappedLines by
// default), are built when it first opens, and filled() called after. A
// changed image shows as it was and as it is instead, from
// imageURL(side, path, f), when there is one; another binary file says so.
// attrs go on the details (class adds to diff-file).
export function diffFileFold(f, { imageURL = null, attrs = {}, extra = [], fill = cappedLines, filled = null } = {}) {
  const images = !!imageURL && f.binary && (isDiffImage(f.path) || isDiffImage(f.to));
  const lines = !f.binary;
  const body = images ? diffImages(f.added ? null : f.path, f.deleted ? null : f.to, (side, path) => imageURL(side, path, f))
    : lines ? h("div", { class: "diff-lines" }) : binaryNote();
  const d = h("details", { ...attrs, class: `diff-file${attrs.class ? ` ${attrs.class}` : ""}`, "data-path": f.path },
    h("summary", {}, h("span", { class: "path" }, f.path), diffCounts(f), ...extra), body);
  return lines ? lazyFile(d, () => { body.replaceChildren(...fill(f)); filled?.(); }) : d;
}

// A changed image as it was and as it is: before and after are the paths
// on each side (null where the file didn't exist), url(side, path) where
// the server serves each.
export function diffImages(before, after, url) {
  const side = (label, side, path) => {
    const src = on(here(), url(side, path));
    const img = h("img", { src, alt: `${label}: ${path}`, loading: "lazy", decoding: "async" });
    const size = h("span", { class: "diff-image-size" });
    img.addEventListener("load", () => { size.textContent = `${img.naturalWidth} × ${img.naturalHeight}`; }, { once: true });
    img.addEventListener("error", () => img.closest("a")?.replaceWith(h("p", { class: "hint" }, "This image can't be shown.")), { once: true });
    return h("figure", { class: `diff-image ${side}` },
      h("figcaption", {}, label, " ", size),
      h("a", { href: src, target: "_blank", rel: "noopener", title: "Open the image" }, img));
  };
  return h("div", { class: "diff-images" },
    before ? side(after ? "Before" : "Deleted", "old", before) : null,
    after ? side(before ? "After" : "Added", "new", after) : null);
}

// Rows for one file, numbered like the new file (removed lines use old numbers),
// with a task's saved review comments under the last line they are on, and
// those lines marked; and those sent with its last rework (sent) likewise,
// marked as sent.
export function diffLines(f, { comments = [], commentable = false, sent = [] } = {}) {
  // The comments by the line they sit under, and the lines they cover.
  const key = (side, ln) => `${side}:${ln}`;
  const covered = new Set(), under = new Map();
  const put = (c, row) => {
    const end = c.end_line || c.line, k = key(c.side, end);
    if (!under.has(k)) under.set(k, []);
    under.get(k).push(row);
    return end;
  };
  for (const c of comments) {
    const end = put(c, () => commentRow(c));
    for (let i = c.line; i <= end; i++) covered.add(key(c.side, i));
  }
  for (const c of sent) put(c, () => sentRow(c));
  const rows = [];
  for (const { l, side, ln } of numberedLines(f)) {
    if (side === "hunk") { rows.push(h("div", { class: "hunk" }, l)); continue; }
    if (side === "meta") { rows.push(h("div", { class: "meta" }, l)); continue; }
    const kind = l.startsWith("+") ? "add" : l.startsWith("-") ? "del" : "";
    const k = key(side, ln);
    // The button gives keyboard and screen reader users a way to open the comment box.
    rows.push(h("div", { class: `${kind}${covered.has(k) ? " commented" : ""}`.trim(), "data-ln": ln, "data-side": side, "data-file": f.path, title: commentable ? "Click to comment, shift-click for a range" : null },
      commentable ? h("button", { type: "button", class: "ln-comment", "aria-label": `Comment on ${f.path} ${side === "old" ? "removed line" : "line"} ${ln}` }, "+") : null,
      h("span", { class: "code" }, l || " ")));
    for (const row of under.get(k) || []) rows.push(row());
  }
  return rows;
}

// numberedLines is file f's diff lines, each with its side ("old" for a
// removed line, "new" for the rest, "hunk" or "meta" for headers and notes)
// and its number on that side.
export function* numberedLines(f) {
  let oldLn = 0, newLn = 0;
  for (const l of f.lines) {
    const hunk = /^@@ -(\d+)(?:,\d+)? \+(\d+)/.exec(l);
    if (hunk) {
      oldLn = Number(hunk[1]); newLn = Number(hunk[2]);
      yield { l, side: "hunk" };
      continue;
    }
    if (l.startsWith("\\")) { yield { l, side: "meta" }; continue; }
    const side = l.startsWith("-") ? "old" : "new";
    const ln = side === "old" ? oldLn++ : newLn++;
    if (l.startsWith(" ") || l === "") oldLn++;
    yield { l, side, ln };
  }
}
