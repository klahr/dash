import { $, enterSubmits, h, ib, ico, rovingKey, setLabel } from "./dom.js";
import { attachBox } from "./attachments.js";
import { draftHash, sheetDraft } from "./sheetdraft.js";
import { sentence } from "../textcase.js";

// ------------------------------------------------------------------ toasts & dialogs
export const reduceMotion = matchMedia("(prefers-reduced-motion: reduce)");
export const EASE = "cubic-bezier(.2, .8, .2, 1)";

// leave() plays an exit animation (CSS class) before running done.
export function leave(el, cls, done, ms = 180) {
  if (reduceMotion.matches) return done();
  el.classList.add(cls);
  setTimeout(() => { el.classList.remove(cls); done(); }, ms);
}

// toast(msg) for info, toast(msg, true) for errors, or toast(msg, { tone, head, where, action: { label, run } }).
// where names the project the toast is about, on a small line above its head.
// Hovering or focusing a toast pauses its countdown.
const TOAST_ICONS = { info: "bell", ok: "check", error: "x", review: "eye", approval: "flag", pr: "merge" };
export function toast(msg, opts = {}) {
  if (typeof opts === "boolean") opts = { tone: opts ? "error" : "info" };
  // action is its button ({ label, run }); actions, several.
  const { tone = "info", head, where, action, icon = TOAST_ICONS[tone] || "bell", onClose } = opts;
  const actions = (opts.actions || [action]).filter(Boolean);
  const ms = opts.ms ?? (tone === "error" || actions.length ? 7000 : 3500);
  let timer, start, left = ms, held = 0, gone = false;
  // onClose(acted) runs once the toast goes, however it goes; acted: its action was clicked.
  const close = (acted = false) => {
    if (gone) return;
    gone = true;
    clearTimeout(timer);
    leave(t, "leaving", () => t.remove());
    onClose?.(acted);
  };
  const t = h("div", { class: `toast ${tone}`, role: tone === "error" ? "alert" : "status", style: `--ms: ${ms}ms` },
    h("span", { class: "toast-icon" }, ico(icon)),
    h("div", { class: "toast-body" }, where ? h("small", { class: "toast-where" }, where) : null, head ? h("strong", {}, head) : null, msg ? h("span", {}, msg) : null),
    ...actions.map((a) => h("button", { class: "toast-action", type: "button", onclick: () => { if (gone) return; close(true); attempt(a.run)(); } }, a.label)),
    ib({ class: "toast-close", type: "button", "aria-label": "Dismiss", title: "Dismiss", onclick: () => close() }, "x"),
    h("span", { class: "toast-bar" }));
  const run = () => { start = Date.now(); timer = setTimeout(close, left); };
  const hold = () => { if (held++) return; clearTimeout(timer); left -= Date.now() - start; t.classList.add("held"); };
  const release = () => { if (--held) return; t.classList.remove("held"); run(); };
  t.dismiss = () => close();
  t.addEventListener("pointerenter", hold);
  t.addEventListener("pointerleave", release);
  t.addEventListener("focusin", hold);
  t.addEventListener("focusout", release);
  const box = $("#toasts");
  box.append(t);
  // At most 4 toasts: the oldest plain ones go. A toast with onClose stays
  // until its own time is up, as closing it acts (deferWithUndo's commits).
  // Voice commands' listening bar (voice.js) lives here too, and stays.
  if (onClose) t.keep = true;
  const ts = [...box.querySelectorAll(":scope > .toast:not(.voice-bar, .leaving)")];
  for (let extra = ts.length - 4, i = 0; extra > 0 && i < ts.length; i++) {
    if (ts[i].keep || ts[i] === t) continue;
    ts[i].dismiss?.();
    ts[i].remove();
    extra--;
  }
  run();
  raiseToasts();
  return t; // t.dismiss() takes it away
}

// Sheets are modal <dialog>s in the top layer, above any z-index, and they make
// everything outside them inert. So while a modal is open, #toasts moves into
// the topmost one, and as a popover="manual" it's (re)shown after it so it is
// drawn above its blurred ::backdrop. Without popover support, toasts stay as before.
const toastBox = $("#toasts");
const toastHome = document.createComment("toasts");
toastBox.before(toastHome);
const modals = []; // open modal dialogs, oldest first
export function raiseToasts() {
  if (!toastBox.showPopover) return;
  for (let i = modals.length - 1; i >= 0; i--) if (!modals[i].isConnected || !modals[i].matches(":modal")) modals.splice(i, 1);
  const host = modals.at(-1);
  if (host ? toastBox.parentNode !== host : toastBox.previousSibling !== toastHome) {
    if (host) host.append(toastBox); else toastHome.after(toastBox); // moving hides the popover
  }
  // Re-adding puts it last in the top layer. With no modal open it stays out of
  // the top layer (a hidden popover still renders, as .toasts sets display).
  if (toastBox.matches(":popover-open")) toastBox.hidePopover();
  if (host && toastBox.children.length) toastBox.showPopover();
}
if (toastBox.showPopover) {
  toastBox.popover = "manual";
  new MutationObserver((records) => {
    for (const { target: d } of records) {
      if (d.localName !== "dialog") continue;
      const i = modals.indexOf(d);
      if (i >= 0) modals.splice(i, 1);
      if (d.open && d.matches(":modal")) modals.push(d);
    }
    raiseToasts();
  }).observe(document.body, { subtree: true, attributes: true, attributeFilter: ["open"] });
  // Hide the empty popover once its last toast is gone.
  new MutationObserver(() => { if (!toastBox.children.length) raiseToasts(); }).observe(toastBox, { childList: true });
}
export const fail = (e) => toast(sentence(e.message || String(e)), true);
export const attempt = (fn) => async (...a) => { try { await fn(...a); } catch (e) { fail(e); } };

// ------------------------------------------------------------------ requests that wait on Undo
// deferWithUndo holds a request that is hard to take back while toast msg
// (with toastOpts) shows Undo. Once the toast has gone without Undo, commit()
// sends it; at once, with a plain fetch to url (method), when the page is left.
// still() says whether it should still be sent (the thing it acts on may have
// moved on meanwhile); it is asked before commit and before the plain fetch.
// settle() runs after commit, or after Undo, to redraw. Meanwhile
// pendingUndo(key) returns it, with data, so the page can show it as done.
// It returns the entry: entry.flush() takes its toast away and commits now
// (errors show as a toast); it resolves once that is done.
export const UNDO_MS = 5000;
const deferred = new Map(); // key → entry
export const pendingUndo = (key) => deferred.get(key);
export function deferWithUndo(key, { url, method = "POST", data = {}, msg, toastOpts = {}, commit, still = () => true, settle = () => {} }) {
  const entry = {
    data,
    done: null, // set once it has been sent or undone, so it is only ever sent once
    // finish commits it (or, undone, drops it), then settles.
    finish: (undone) => entry.done ??= attempt(async () => {
      try {
        if (!undone && still()) await commit();
      } finally {
        if (deferred.get(key) === entry) deferred.delete(key);
        settle();
      }
    })(),
    // send is for a page being left: there is no time to wait for commit.
    send() {
      if (entry.done) return;
      entry.done = Promise.resolve();
      if (still()) fetch(url, { method, keepalive: true });
    },
    flush() {
      entry.toast?.dismiss(); // its onClose finishes it
      return entry.finish(false);
    },
  };
  deferred.set(key, entry);
  entry.toast = toast(msg, {
    ...toastOpts, ms: UNDO_MS, action: { label: "Undo", run: () => {} },
    onClose: (undone) => entry.finish(undone),
  });
  return entry;
}
addEventListener("pagehide", () => {
  for (const entry of deferred.values()) entry.send();
  deferred.clear();
});
const lock = (b) => { b.disabled = true; b.setAttribute("aria-busy", "true"); };
const unlock = (b) => { b.disabled = false; b.removeAttribute("aria-busy"); };

// disableGroup disables a row of actions (els, in box) while a request for
// them is in flight: buttons are disabled, links marked aria-disabled, taken
// out of the tab order and given .is-disabled (which stops clicks on them).
// The main one (a button) shows label; box gets aria-busy. The row is drawn
// again when the request ends, so nothing here is undone.
export function disableGroup(box, els, label, main = els.at(-1)) {
  for (const el of els) {
    if (el.tagName === "A") { el.setAttribute("aria-disabled", "true"); el.tabIndex = -1; el.classList.add("is-disabled"); }
    else el.disabled = true;
  }
  if (main?.tagName === "BUTTON" && main.lastChild) main.lastChild.textContent = label;
  box.setAttribute("aria-busy", "true");
}

// Runs fn with btn (a button or a list of them) disabled and aria-busy (and,
// given a label, showing it in place of each button's text, its last child)
// so a double click doesn't run it twice. Buttons still in the page are
// enabled again after. Pass e.currentTarget, not e.target: a click on the
// button's icon targets the SVG.
export async function busy(btn, fn, { label } = {}) {
  const btns = [btn].flat();
  const texts = btns.map((b) => [b.lastChild, b.lastChild?.textContent]);
  btns.forEach(lock);
  if (label != null) for (const [text] of texts) if (text) text.textContent = label;
  try {
    return await fn();
  } finally {
    btns.forEach((b, i) => {
      if (!b.isConnected) return;
      unlock(b);
      const [text, before] = texts[i];
      if (label != null && text) text.textContent = before;
    });
  }
}

// lockUntilFail is busy for a button whose work, once done, ends what it is
// on (an answered question, a saved choice): the buttons stay disabled after
// fn succeeds, and are enabled again only if it throws (in the page or not:
// a kept card may be shown again).
export async function lockUntilFail(btn, fn) {
  const btns = [btn].flat();
  btns.forEach(lock);
  try {
    const res = await fn();
    for (const b of btns) b.removeAttribute("aria-busy");
    return res;
  } catch (e) {
    btns.forEach(unlock);
    throw e;
  }
}

// Optional illustration; disappears if the image file isn't there.
export function art(src, w, hgt) {
  const img = h("img", { class: "empty-art", src, alt: "", width: w, height: hgt, loading: "lazy", decoding: "async" });
  img.addEventListener("error", () => img.remove());
  return img;
}

export async function copy(text, msg) {
  try {
    await navigator.clipboard.writeText(text);
    toast(msg);
  } catch {
    await ask({ title: "Copy this", body: text, ok: "Done" }); // clipboard needs https or localhost
  }
}

// Copy button on rendered markdown code blocks (see renderMarkdown).
document.addEventListener("click", (e) => {
  const btn = e.target.closest?.(".code-copy");
  const code = btn?.closest(".code-block")?.querySelector("pre code");
  if (!code) return;
  e.preventDefault();
  e.stopPropagation();
  copy(code.textContent, "Copied");
});

// Code under an svg block's picture (see renderMarkdown) shows its source.
document.addEventListener("click", (e) => {
  const btn = e.target.closest?.(".md-svg-code");
  const code = btn?.closest(".md-svg")?.querySelector(".code-block");
  if (!code) return;
  code.hidden = !code.hidden;
  btn.setAttribute("aria-expanded", String(!code.hidden));
  btn.textContent = code.hidden ? "Code" : "Hide code";
});

const askAttach = attachBox($("#ask-attach"), $("#ask-input"));
// The ask sheet keeps its draft (text and attached files) past OK: an answer
// with a send keeps it until that send works, any other forgets it at once.
const askDraft = sheetDraft($("#ask-sheet"), { keep: true, extra: { read: () => askAttach.items(), write: (v) => askAttach.set(Array.isArray(v) ? v : []) } });
// ask() shows a confirmation or a text question as a sheet. Resolves to the
// entered text (or true), or null when cancelled.
// send(answer), if given, is awaited before ask resolves: the typed text
// and files stay as a draft (they come back when the same question opens
// again) until it works, and its error rejects ask.
// line: true asks for one line (a name, a path): Enter answers it, and line
// breaks (pasted) become spaces. Otherwise Enter adds a line and Ctrl/⌘+Enter
// answers.
let askLine = false;
enterSubmits($("#ask-input"), () => $("#ask-ok").click(), { modOnly: () => !askLine, oneLine: () => askLine });
const oneLine = (s) => s.replace(/\s*[\r\n]+\s*/g, " ");
// There is one ask sheet, so questions take turns: a question asked while
// another is open waits until that one closes, instead of overwriting it
// (and taking its answer).
let askFree = Promise.resolve();
export function ask(opts) {
  let release;
  const prev = askFree;
  askFree = new Promise((r) => { release = r; });
  return prev.then(() => {
    try {
      return showAsk(opts, release);
    } catch (e) {
      release();
      throw e;
    }
  });
}

function showAsk({ title, body = "", input = false, line = false, value = "", placeholder = "", ok = "OK", danger = false, attach = false, attachments = [], send = null }, release) {
  const d = $("#ask-sheet");
  $("#ask-attach").hidden = !attach;
  askAttach.reset(attachments);
  $("#ask-title").textContent = title;
  $("#ask-body").textContent = body;
  $("#ask-body").hidden = !body;
  const field = $("#ask-input");
  askLine = line;
  field.rows = line ? 1 : 4;
  field.classList.toggle("one-line", line);
  field.setAttribute("aria-multiline", String(!line));
  field.hidden = !input;
  field.value = value;
  field.placeholder = placeholder;
  const okBtn = $("#ask-ok");
  setLabel(okBtn, danger ? "trash" : "check", ok);
  okBtn.className = `btn ${danger ? "danger" : "primary"}`;
  d.returnValue = "";
  d.showModal();
  // A typed answer is kept in this browser until it is given: per question
  // and the text it starts from.
  if (input) askDraft.open(draftHash(`${title}\n${value}`));
  if (input) field.focus();
  return new Promise((resolve, reject) => {
    d.addEventListener("close", () => {
      if (d.returnValue !== "ok") {
        release();
        return resolve(null);
      }
      // Taken now, before the next question can open the sheet.
      const restore = send ? askDraft.take() : (askDraft.done(), null);
      const answer = attach
        ? askAttach.settled().then(() => ({ text: field.value.trim(), attachments: askAttach.ids() }))
        : Promise.resolve(input ? (line ? oneLine(field.value) : field.value).trim() : true);
      // The next question may open once the answer is read from the sheet;
      // send may ask one of its own, so it doesn't wait for send.
      answer.finally(release).catch(() => {});
      answer.then(async (a) => {
        if (send) await send(a);
        return a;
      }).then(resolve, (e) => { restore?.(); reject(e); });
    }, { once: true });
  });
}

// guardDiscard makes sheet ask before it drops unsaved input: on Esc, a click
// on its backdrop (palette.js sends "cancel" first) and its Cancel and ×
// buttons (value="cancel" in form). dirty says whether there is input to lose.
export function guardDiscard(sheet, form, dirty, title = "Discard your changes?") {
  let asking = false;
  const confirm = async () => {
    if (asking) return;
    asking = true;
    try {
      if (!await ask({ title: typeof title === "function" ? title() : title, ok: "Discard", danger: true })) return;
      sheet.dispatchEvent(new Event("discard")); // its draft, if any (sheetdraft.js), goes too
      sheet.close("cancel");
    } finally { asking = false; }
  };
  form.addEventListener("submit", (e) => {
    if (e.submitter?.value !== "cancel" || !dirty()) return;
    e.preventDefault();
    confirm().catch(fail);
  });
  sheet.addEventListener("cancel", (e) => {
    if (!dirty()) return;
    e.preventDefault();
    confirm().catch(fail);
  });
}

// A sheet's form is method="dialog" with its header Close button first, so a
// plain Enter in a field would press Close and drop what was typed. Instead it
// presses the sheet's main button (or, with none, commits the field). Fields
// with their own Enter (which preventDefault) are left alone.
const SUBMITS = "button:not([type]), button[type=submit], input[type=submit], input[type=image]";
const NO_ENTER = new Set(["checkbox", "radio", "range", "color", "file", "button", "submit", "reset", "image", "hidden"]);
document.addEventListener("keydown", (e) => {
  if (e.key !== "Enter" || e.isComposing || e.defaultPrevented) return;
  const el = e.target;
  if (el.localName !== "input" || NO_ENTER.has(el.type)) return;
  const form = el.form;
  if (form?.method !== "dialog") return;
  const buttons = [...form.elements].filter((b) => b.matches(SUBMITS));
  const closer = (b) => b.value === "cancel" || !!b.closest(".sheet-head");
  if (!buttons[0] || !closer(buttons[0])) return;
  e.preventDefault();
  if (e.ctrlKey || e.metaKey || e.altKey) return; // a sheet's own shortcut, if any, ran already
  const usable = buttons.filter((b) => !closer(b) && !b.disabled && b.checkVisibility());
  const main = usable.find((b) => b.matches(".primary, .danger")) || usable[0];
  if (main) form.requestSubmit(main); else el.blur();
});

// openSheet builds a sheet on the fly (a header with the title and a close
// button, then body, then footer in .sheet-actions), shows it, and removes it
// when it closes, after onClose(returnValue). cls adds classes; small: false
// makes a wider sheet. closed resolves to the dialog's returnValue.
let sheetSeq = 0;
// draft (a key) keeps what is typed into its fields in this browser until
// it is submitted (sheetdraft.js).
export function openSheet({ title, cls = "", small = true, body = [], footer = null, onClose = null, draft = null }) {
  const id = `sheet-title-${++sheetSeq}`;
  const form = h("form", { method: "dialog" },
    h("header", { class: "sheet-head" }, h("h2", { id }, title),
      ib({ class: "icon-btn", value: "cancel", formnovalidate: true, "aria-label": "Close" }, "x")),
    body,
    footer ? h("footer", { class: "sheet-actions" }, footer) : null);
  const dialog = h("dialog", { class: ["sheet", small ? "small" : "", cls].filter(Boolean).join(" "), "aria-labelledby": id }, form);
  const closed = new Promise((resolve) => {
    dialog.addEventListener("close", () => {
      onClose?.(dialog.returnValue);
      dialog.remove();
      resolve(dialog.returnValue);
    }, { once: true });
  });
  document.body.append(dialog);
  dialog.showModal();
  if (draft) sheetDraft(dialog).open(draft);
  return { dialog, form, closed };
}

// railLayout wires a sheet's .rail-layout: its sections down a rail and the
// chosen one beside them; on a narrow screen the rail is a strip across the
// top. The chosen section stays while the sheet is open (a re-render or a
// sheet opened over it doesn't move it) and is the first again next time
// (or the one marked data-rail-first).
// A section whose every child is hidden drops out of the rail. Arrow keys,
// Home and End move along the rail; only the chosen entry is a tab stop, so
// Tab goes on into its section. railOf(id).show(key) picks one; the dialog
// gets a "railchange" event (detail: the key) when the shown section changes.
// A section merged into another keeps its old key working: the entry lists it
// in data-rail-also (space-separated), and show(old) shows the merged one;
// railOf(id).key(old) names it.
const railLayouts = new Map();
export const railOf = (id) => railLayouts.get(id);
function railLayout(dialog) {
  const nav = dialog.querySelector(".rail-nav");
  const main = dialog.querySelector(".rail-main");
  const items = [...nav.querySelectorAll(".rail-item")];
  const sectionOf = new Map(items.map((b) => [b, main.querySelector(`.rail-section[data-section="${b.dataset.rail}"]`)]));
  for (const [b, s] of sectionOf) {
    b.id ||= `${dialog.id}-rail-${b.dataset.rail}`;
    s.id ||= `${dialog.id}-section-${b.dataset.rail}`;
    b.setAttribute("aria-controls", s.id);
    s.setAttribute("aria-labelledby", b.id);
  }
  // The section shown first: the rail's first, or the one marked data-rail-first.
  const first = (items.find((b) => b.hasAttribute("data-rail-first")) || items[0]).dataset.rail;
  let wanted = first, shown = null;
  const refresh = () => {
    for (const [b, s] of sectionOf) {
      const empty = [...s.children].every((c) => c.hidden);
      if (b.hidden !== empty) b.hidden = empty;
    }
  };
  // apply shows the wanted section, or the first one left if it is empty.
  const apply = ({ focus = false } = {}) => {
    refresh();
    const b = items.find((x) => x.dataset.rail === wanted && !x.hidden) || items.find((x) => !x.hidden) || items[0];
    const changed = b !== shown;
    shown = b;
    for (const [x, s] of sectionOf) {
      const on = x === b;
      x.tabIndex = on ? 0 : -1;
      if (on) x.setAttribute("aria-current", "true"); else x.removeAttribute("aria-current");
      s.classList.toggle("current", on);
    }
    if (changed) main.scrollTop = 0;
    if (focus) b.focus();
    if (changed && dialog.open) b.scrollIntoView({ block: "nearest", inline: "nearest" }); // the strip on a narrow screen
    if (changed) dialog.dispatchEvent(new CustomEvent("railchange", { detail: b.dataset.rail }));
  };
  const also = new Map(items.flatMap((b) => (b.dataset.railAlso || "").split(/\s+/).filter(Boolean).map((k) => [k, b.dataset.rail])));
  const key = (k) => also.get(k) || k;
  const show = (k, opts) => { wanted = key(k); apply(opts); };
  nav.addEventListener("click", (e) => {
    const b = e.target.closest(".rail-item");
    if (b) show(b.dataset.rail);
  });
  nav.addEventListener("keydown", (e) => {
    const b = rovingKey(e, items.filter((x) => !x.hidden), { vertical: true });
    if (b) show(b.dataset.rail, { focus: true });
  });
  // Saving with a bad field in a section that isn't shown: show that section
  // first, so the browser can point at the field. Only the first bad field.
  let pointed = false;
  dialog.addEventListener("invalid", (e) => {
    if (pointed) return;
    const s = e.target.closest?.(".rail-section");
    if (!s) return;
    pointed = true;
    setTimeout(() => { pointed = false; });
    if (!s.classList.contains("current")) show(s.dataset.section);
  }, true);
  // Content showing or hiding (runners, webhooks, billing…) adds or drops sections.
  new MutationObserver(() => apply()).observe(main, { subtree: true, attributes: true, attributeFilter: ["hidden"] });
  // The close event comes a moment after close(): if the sheet was opened
  // again in between (at another section), it is that one's, not this.
  dialog.addEventListener("close", () => {
    if (dialog.open) return;
    wanted = first; apply(); nav.scrollLeft = 0;
  });
  apply();
  const rail = { show, key, get current() { return shown.dataset.rail; } };
  railLayouts.set(dialog.id, rail);
  return rail;
}
// A sheet whose rail is built at run time (Runners: one entry per runner)
// has none yet and wires its own.
for (const d of document.querySelectorAll("dialog.rail-sheet")) if (d.querySelector(".rail-item")) railLayout(d);
