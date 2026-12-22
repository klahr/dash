import * as store from "./store.js";
import { webURL } from "../weburl.js";

// ------------------------------------------------------------------ DOM helpers, icons & clock format

export const $ = (s, el = document) => el.querySelector(s);
// Decorative pictures that fail to load go away (pagekit.js is a classic
// script that index.html loads first).
window.DashPage.optionalImages();
// On a Mac (or iPad with a keyboard) the shortcuts that take Ctrl also take ⌘,
// so key hints marked data-mod say ⌘ there.
export const isApple = /mac|iphone|ipad|ipod/i.test(navigator.userAgentData?.platform || navigator.platform || "");
if (isApple) for (const el of document.querySelectorAll("[data-mod]")) el.textContent = "⌘";
// isTyping says whether el takes keys as text: a text field, a select, an
// editable element (CodeMirror's too) or the terminal. Every shortcut asks it.
// A checkbox or a button-like input takes no text: focused (a draft's pick box,
// which keeps the focus through the board's redraws), Esc and the keys still work.
const NO_TEXT = /^(checkbox|radio|button|submit|reset|image|color|file)$/;
export const isTyping = (el) => !!el && !!(el.isContentEditable || /^(TEXTAREA|SELECT|OPTION)$/.test(el.tagName)
  || (el.tagName === "INPUT" && !NO_TEXT.test(el.type)) || el.closest?.(".xterm"));
if (isApple) for (const el of document.querySelectorAll("[data-alt]")) el.textContent = "⌥"; // Alt is Option there
// The server's LC_TIME, since browsers format times by their UI language instead.
const serverTimeLocale = (() => {
  const l = document.querySelector('meta[name="dash-time-locale"]')?.content;
  try { return l && Intl.DateTimeFormat.supportedLocalesOf(l).length ? [l] : []; } catch { return []; }
})();
// The "Suggest what to say next" preference (Account → General): on unless turned off.
export const chatSuggestOn = () => store.get("dash.chatSuggest") !== "0";
// The "Time format" preference: "24", "12" or "" (the locale decides).
export const clockPref = () => store.get("dash.clock", "");
// timeLocale is what clock times are formatted with: the server's locale,
// with the hour cycle the preference asks for.
export let timeLocale = serverTimeLocale;
export function applyClockPref() {
  const hourCycle = { 24: "h23", 12: "h12" }[clockPref()];
  if (!hourCycle) { timeLocale = serverTimeLocale; return; }
  try {
    const base = serverTimeLocale[0] || new Intl.DateTimeFormat().resolvedOptions().locale;
    timeLocale = [new Intl.Locale(base, { hourCycle }).toString()];
  } catch { timeLocale = serverTimeLocale; }
}
applyClockPref();
// browserZone is the browser's IANA time zone, "UTC" when it has none.
export const browserZone = () => { try { return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC"; } catch { return "UTC"; } };
// Times and dates as the UI shows them. All use timeLocale, so they follow
// the server's locale and the "Time format" setting.
export const clockTime = (iso) => new Date(iso).toLocaleTimeString(timeLocale, { hour: "2-digit", minute: "2-digit" });
export const dateText = (iso) => new Date(iso).toLocaleDateString(timeLocale, { year: "numeric", month: "short", day: "numeric" });
// dayText is dateText without the year when it is this year's: "2 Dec" (in
// the locale's order), for a short label such as the account menu's badge.
export const dayText = (iso) => {
  const d = new Date(iso);
  return d.toLocaleDateString(timeLocale, { month: "short", day: "numeric", ...(d.getFullYear() === new Date().getFullYear() ? {} : { year: "numeric" }) });
};
// whenText is a moment as short as stays clear: the clock today ("14:32"),
// with the weekday within six days either way ("Mon 14:32"), otherwise with
// the date ("3 Nov 14:32", the year added when it isn't this year's).
export const whenText = (iso) => {
  const d = new Date(iso), now = new Date();
  if (d.toDateString() === now.toDateString()) return clockTime(d);
  const day = Math.abs(d - now) < 6 * 864e5 ? { weekday: "short" }
    : { month: "short", day: "numeric", ...(d.getFullYear() === now.getFullYear() ? {} : { year: "numeric" }) };
  return d.toLocaleString(timeLocale, { ...day, hour: "2-digit", minute: "2-digit" });
};
export const dateTimeText = (iso) => new Date(iso).toLocaleString(timeLocale, { dateStyle: "medium", timeStyle: "short" });
// plural counts a noun: "1 task", "3 tasks"; many is for nouns that don't just add an s.
export const plural = (n, one, many = `${one}s`) => `${n} ${n === 1 ? one : many}`;
// sizeText is a size in bytes for people: "512 B", "12 KB", "3.4 MB", "250 GB".
export function sizeText(n) {
  if (!(n >= 0)) return "";
  if (n < 1024) return `${Math.round(n)} B`;
  if (n < 2 ** 20) return `${Math.round(n / 1024)} KB`;
  const [v, unit] = n < 2 ** 30 ? [n / 2 ** 20, "MB"] : [n / 2 ** 30, "GB"];
  return `${v >= 100 ? Math.round(v) : v.toFixed(1)} ${unit}`;
}
// money writes dollars short: $0.42, $12.50, $1,240.
export const money = (n) => `$${n >= 1000 ? Math.round(n).toLocaleString(timeLocale) : n.toFixed(2)}`;
// debounce calls fn once calls to the function it returns stop for ms.
export function debounce(fn, ms = 200) {
  let t;
  return (...a) => { clearTimeout(t); t = setTimeout(() => fn(...a), ms); };
}
export const $$ = (s, el = document) => [...el.querySelectorAll(s)];

// rovingKey moves along a strip of tabs (or a rail's entries): Left and Right
// (and Up and Down when vertical) to the next one, Home and End to the first
// and last. It returns the tab to go to, having stopped the key's default, or
// null for any other key, a key with Alt, Ctrl or Meta held, or focus that
// isn't on one of tabs. The arrows wrap at the ends unless wrap is false.
// The caller picks the tab and focuses it.
export function rovingKey(e, tabs, { wrap = true, vertical = false } = {}) {
  const i = tabs.indexOf(document.activeElement);
  if (i < 0 || e.altKey || e.ctrlKey || e.metaKey) return null;
  const n = tabs.length;
  const step = { ArrowRight: 1, ArrowLeft: -1, ...(vertical ? { ArrowDown: 1, ArrowUp: -1 } : {}) }[e.key];
  let to;
  if (e.key === "Home") to = 0;
  else if (e.key === "End") to = n - 1;
  else if (step !== undefined) to = wrap ? (i + step + n) % n : Math.max(0, Math.min(n - 1, i + step));
  else return null;
  e.preventDefault();
  return tabs[to];
}

// searchBox wires a header's magnifier and the search field it opens, which
// filters as you type. Esc clears and closes it; left empty, it folds back to
// the magnifier. It stays open while it holds text. input, head and button are
// selectors, looked up each time (the page may be built again: call
// wire(root) after building it in root). getQ gives the query, setQ sets it (and draws the page).
export function searchBox({ input, head, button, getQ, setQ }) {
  let open = false;
  const render = () => {
    const el = $(input);
    if (!el) return;
    const q = getQ();
    if (document.activeElement !== el && el.value !== q) el.value = q; // cleared elsewhere
    const on = open || !!q;
    el.hidden = !on;
    $(head).classList.toggle("searching", on);
    $(button).setAttribute("aria-expanded", String(on));
  };
  const show = () => { open = true; render(); $(input).focus(); };
  const close = () => { open = false; $(input).value = ""; setQ(""); render(); };
  const wire = (root = document) => {
    const el = $(input, root);
    $(button, root).addEventListener("click", () => (open || getQ() ? close() : show()));
    el.addEventListener("input", () => setQ(el.value));
    el.addEventListener("keydown", (e) => {
      if (e.key !== "Escape" || e.isComposing) return;
      e.preventDefault();
      e.stopPropagation(); // not the pane behind
      close();
      $(button).focus();
    });
    el.addEventListener("blur", () => {
      if (getQ() || !open) return;
      open = false;
      render();
    });
  };
  return { render, open: show, close, wire };
}
export const h = (tag, props = {}, ...kids) => {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(props)) {
    if (v == null || v === false) continue;
    if (k === "class") el.className = v;
    else if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
    else if (k in el && k !== "list") el[k] = v;
    else el.setAttribute(k, v === true ? "" : v);
  }
  el.append(...kids.flat().filter((k) => k != null && k !== false));
  return el;
};
// factRow is one fact of a dl: its dt label and a dd holding value. It
// returns the pair, for spreading (or flattening) into the dl.
export const factRow = (label, ...value) => [h("dt", {}, label), h("dd", {}, ...value)];
// fill replaces el's children like replaceChildren, but skips null/false kids
// the way h() does (replaceChildren would print them as "null"/"false").
export const fill = (el, ...kids) => el.replaceChildren(...kids.flat().filter((k) => k != null && k !== false));
// webURL (in weburl.js) is href if it is an http(s) link, else "". extLink
// is a link only for such an href, else a span with the same text.
export { webURL };
export const extLink = (href, ...kids) => webURL(href) ? h("a", { href, target: "_blank", rel: "noopener" }, ...kids) : h("span", {}, ...kids);

// docsURL is the address of a page in docs/ ("releases.md#secrets").
export const docsURL = (page) => `https://github.com/klahr/dash/blob/main/docs/${page}`;
// docsLink is a "Learn more" style link to a page in docs/.
export const docsLink = (page, text = "Learn more") => h("a", { href: docsURL(page), target: "_blank", rel: "noopener" }, text);
// The page's own docs links name their page in data-docs: index.html
// links to no other site itself.
for (const a of document.querySelectorAll("a[data-docs]")) a.href = docsURL(a.dataset.docs);
// entering marks a node just arriving (not one redrawn from history) so it
// animates in once; the class goes when its animation ends, so showing a
// hidden pane again doesn't replay it.
export const entering = (el) => { el?.classList?.add("enter"); return el; };
// atEnd says whether a scrolled box is within slack pixels of its end, so new
// content should keep it there.
export const atEnd = (el, slack = 24) => el.scrollHeight - el.scrollTop - el.clientHeight < slack;
// STICK_SLACK is how near its end a chat's log counts as at the end, so a
// reply that grows keeps it there.
export const STICK_SLACK = 120;
// fitHeight grows (or shrinks) a textarea to its text. The box is border-box,
// so the height takes the border on top of scrollHeight; without it the text
// overflows by the border's width and a scrollbar shows.
export function fitHeight(ta) {
  ta.style.height = "auto";
  ta.style.height = `${ta.scrollHeight + ta.offsetHeight - ta.clientHeight}px`;
}
// enterSubmits makes Enter in input call submit(e); Shift+Enter (and
// Alt+Enter) add a line, and Ctrl/⌘+Enter submits too. Enter that confirms an
// IME composition (Japanese, Chinese, Korean) only confirms it. With
// touchNewline, a plain Enter on a touch keyboard adds a line (the page has a
// Send button). modOnly: only Ctrl/⌘+Enter submits, a plain Enter adds a line.
// oneLine: the text has no lines, so Shift/Alt+Enter add none and a plain
// Enter submits even on a touch keyboard. Either may be a function, asked
// on each key.
// The Enter that submitted (or a one-line Shift+Enter) mustn't add a line
// to the box: an Enter delivered as a key and a separate character (as
// automation and some IMEs do) types its line break after the keydown's
// preventDefault. Add it after any keydown handler of input's own that may
// take Enter first.
export function enterSubmits(input, submit, { touchNewline = true, modOnly = false, oneLine = false } = {}) {
  const now = (v) => (typeof v === "function" ? v() : v);
  let noBreak = false;
  input.addEventListener("keydown", (e) => {
    if (e.key !== "Enter" || e.isComposing || e.keyCode === 229 || e.defaultPrevented) return;
    const line = now(oneLine);
    if (e.shiftKey || e.altKey) {
      if (line) { e.preventDefault(); noBreak = true; } // no line to add
      return;
    }
    const mod = e.ctrlKey || e.metaKey;
    if (!mod && !line && (now(modOnly) || (touchNewline && matchMedia("(pointer: coarse)").matches))) return;
    e.preventDefault();
    noBreak = true;
    submit(e);
  });
  input.addEventListener("beforeinput", (e) => {
    if (noBreak && (e.inputType === "insertLineBreak" || e.inputType === "insertParagraph")) e.preventDefault();
    noBreak = false;
  });
  input.addEventListener("keyup", (e) => { if (e.key === "Enter") noBreak = false; });
}
// followTail shows text in a live log: when it only grew, just the new tail is
// added, so a selection in it stays; otherwise it's replaced. A log that was
// at its end stays there.
export function followTail(el, text, { slack = 24 } = {}) {
  const end = atEnd(el, slack), node = el.firstChild;
  if (node?.nodeType === Node.TEXT_NODE && !node.nextSibling && text.startsWith(node.data)) {
    if (text.length > node.data.length) node.appendData(text.slice(node.data.length));
  } else if (el.textContent !== text) el.textContent = text;
  if (end) el.scrollTop = el.scrollHeight;
}
const entered = (e) => { if (e.target.classList?.contains("enter") && e.animationName.startsWith("enter-")) e.target.classList.remove("enter"); };
document.addEventListener("animationend", entered);
document.addEventListener("animationcancel", entered);
// Line icons for buttons on a 24px grid. Static buttons name theirs with data-icon.
const ICONS = {
  plus: "M12 5v14M5 12h14",
  star: "M12 3.5l2.6 5.3 5.9.9-4.3 4.1 1 5.8-5.2-2.8-5.2 2.8 1-5.8-4.3-4.1 5.9-.9z",
  check: "m5 12.5 4.5 4.5L19 7.5",
  checks: "m2 12.5 4.5 4.5L16 7.5M11 16l1 1 9-9.5",
  x: "M6 6l12 12M18 6 6 18",
  edit: "M4 20h4L18.5 9.5a2.8 2.8 0 0 0-4-4L4 16v4zM13.5 6.5l4 4",
  copy: "M9 9h11v11H9zM5 15H4V4h11v1",
  trash: "M4 7h16M10 11v6M14 11v6M6 7l1 13h10l1-13M9 7V4h6v3",
  broom: "M20 4l-8.5 8.5M9 11l4 4-1.5 5.5c-3.5-.5-7.5-4.5-8-8zM7.5 15.5 5 18M10 18l-1.5 2",
  play: "M8 5.5v13l10.5-6.5z",
  pause: "M8 5v14M16 5v14",
  stop: "M6 6h12v12H6z",
  send: "M4 12 20 4l-6 16-3-7zM11 13l9-9",
  queue: "M4 6h12M4 12h12M4 18h7M18 14v7M14.5 17.5h7",
  draft: "M6 3h8l4 4v14H6zM14 3v4h4M9 13h6M9 17h4",
  inbox: "M4 13h4l2 3h4l2-3h4M4 13l2-8h12l2 8v6H4z",
  redo: "M20 12a8 8 0 1 1-2.3-5.7M20 4v4h-4",
  undo: "M9 14 4 9l5-5M4 9h10a6 6 0 0 1 0 12h-3",
  merge: "M7 4v16M7 8c0 4 4 6 10 6M17 11l3 3-3 3",
  branch: "M6 3.5v11M6 14.5a3 3 0 1 0 0 6 3 3 0 0 0 0-6zM18 3.5a3 3 0 1 0 0 6 3 3 0 0 0 0-6zM18 9.5c0 4-4 5-9.5 6.5",
  pr: "M6 7.5v9M6 2.5a2.5 2.5 0 1 0 0 5 2.5 2.5 0 0 0 0-5zM6 16.5a2.5 2.5 0 1 0 0 5 2.5 2.5 0 0 0 0-5zM18 16.5a2.5 2.5 0 1 0 0 5 2.5 2.5 0 0 0 0-5zM18 16.5V9a3 3 0 0 0-3-3h-3M14.5 3.5 12 6l2.5 2.5",
  external: "M14 4h6v6M20 4l-9 9M18 14v5H5V6h5",
  push: "M12 15V3.5m0 0-4.5 4.5m4.5-4.5 4.5 4.5M12 15a3 3 0 1 0 0 6 3 3 0 0 0 0-6z",
  rocket: "M12 2.5c3 2.2 4.5 5.5 4.5 9.5l-1.5 4h-6L7.5 12c0-4 1.5-7.3 4.5-9.5zM7.8 13.5 5 16.5V20l4-2.5M16.2 13.5l2.8 3V20l-4-2.5M12 9v.01M10.5 19.5 12 21.5l1.5-2",
  repo: "M7 18a4 4 0 0 1-.5-8A6 6 0 0 1 18 9a4 4 0 0 1-1 9M12 12v7M9 15l3-3 3 3",
  settings: "M4 6h9M17 6h3M4 12h3M11 12h9M4 18h11M19 18h1M15 4v4M9 10v4M17 16v4",
  eye: "M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12zM12 9a3 3 0 1 0 0 6 3 3 0 0 0 0-6z",
  bell: "M6 16v-5a6 6 0 0 1 12 0v5l2 2H4zM10 21h4",
  "bell-off": "M6 16v-5a6 6 0 0 1 12 0v5l2 2H4zM10 21h4M3 3l18 18",
  logout: "M15 4h4v16h-4M10 8l-4 4 4 4M6 12h10",
  lock: "M6 11h12v10H6zM8 11V7a4 4 0 0 1 8 0v4M12 15v2",
  prefs: "M7 7h10a5 5 0 0 1 0 10H7A5 5 0 0 1 7 7zM16 9.5a2.5 2.5 0 1 0 0 5 2.5 2.5 0 0 0 0-5z",
  terminal: "m5 8 4 4-4 4M12 17h7",
  code: "m8 8-4 4 4 4M16 8l4 4-4 4",
  comment: "M5 5h14v10H10l-5 4z",
  speaker: "M4 9h4l5-4v14l-5-4H4zM16.5 8.5a5 5 0 0 1 0 7M19 6a8.5 8.5 0 0 1 0 12",
  mic: "M12 3a3 3 0 0 0-3 3v6a3 3 0 0 0 6 0V6a3 3 0 0 0-3-3zM5.5 11.5a6.5 6.5 0 0 0 13 0M12 18v3",
  search: "M11 4a7 7 0 1 0 0 14 7 7 0 0 0 0-14zM16 16l4.5 4.5",
  filter: "M4 5h16l-6 7.5V19l-4-2v-4.5z",
  palette: "M4 5h16v14H4zM8 10l2 2-2 2M13 14h3",
  diff: "M12 4v8M8 8h8M8 18h8",
  log: "M4 6h16M4 12h16M4 18h10",
  flag: "M5 21V4h12l-2 4 2 4H5",
  scan: "M4 8V5a1 1 0 0 1 1-1h3M16 4h3a1 1 0 0 1 1 1v3M20 16v3a1 1 0 0 1-1 1h-3M8 20H5a1 1 0 0 1-1-1v-3M4 12h16",
  bug: "M8 10a4 4 0 0 1 8 0v4a4 4 0 0 1-8 0zM12 10v8M4 13h4M16 13h4M5 8l3 2M19 8l-3 2M5 19l3-2M19 19l-3-2M9.5 6.5 8 4M14.5 6.5 16 4",
  plug: "M9 3v5M15 3v5M6 8h12v3a6 6 0 0 1-12 0zM12 17v4",
  computer: "M4 5h16v10H4zM9 19h6M12 15v4",
  tv: "M3 6h18v12H3zM8 21h8M9 2l3 4 3-4",
  user: "M12 11a4 4 0 1 0 0-8 4 4 0 0 0 0 8zM5 21v-1a6 6 0 0 1 6-6h2a6 6 0 0 1 6 6v1",
  users: "M9 11a4 4 0 1 0 0-8 4 4 0 0 0 0 8zM2 21v-1a6 6 0 0 1 6-6h2a6 6 0 0 1 6 6v1M16 3.5a4 4 0 0 1 0 7.5M19 14a5 5 0 0 1 3 5v2",
  down: "m7 10 5 5 5-5",
  up: "m7 14 5-5 5 5",
  wand: "M4 20 15 9M13 7l4 4M17 3v4M15 5h4M7 4v2M6 5h2M19 15v2M18 16h2",
  split: "M3 12h6l4-6h8M9 12l4 6h8M18 3l3 3-3 3M18 15l3 3-3 3",
  plan: "M4 4h4v16H4zM10 4h4v10h-4zM16 4h4v6h-4z",
  target: "M12 3a9 9 0 1 0 0 18 9 9 0 1 0 0-18M12 7.5a4.5 4.5 0 1 0 0 9 4.5 4.5 0 1 0 0-9M12 11.5v1",
  right: "M5 12h14m-5-5 5 5-5 5",
  left: "M19 12H5m5-5-5 5 5 5",
  "chevron-right": "m9 6 6 6-6 6",
  alert: "M12 4 2.5 20h19zM12 10v4M12 17v.01",
  minimize: "M15 6l-6 6 6 6",
  clock: "M12 7v5l3 2M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0z",
  stopwatch: "M10 2h4M12 2v3M12 9v4l2 2M19.5 13a7.5 7.5 0 1 1-15 0 7.5 7.5 0 0 1 15 0zM18 5.5l1.5 1.5",
  spark: "M12 3v5M12 16v5M3 12h5M16 12h5M6 6l2.5 2.5M15.5 15.5 18 18M6 18l2.5-2.5M15.5 8.5 18 6",
  pin: "M9 4h6l-1 6 3 3H7l3-3zM12 13v7",
  tag: "M3.5 12.5V4h8.5l9 9-8.5 8.5zM8 8v.01",
  reload: "M4 12a8 8 0 0 1 14-5.3M20 4v4h-4M20 12a8 8 0 0 1-14 5.3M4 20v-4h4",
  qr: "M4 4h6v6H4zM14 4h6v6h-6zM4 14h6v6H4zM14 14h2v2h-2zM18 18h2v2h-2zM14 20h2M20 14v2",
  phone: "M8 3h8a1 1 0 0 1 1 1v16a1 1 0 0 1-1 1H8a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1zM11 18h2",
  tablet: "M6 3h12a1 1 0 0 1 1 1v16a1 1 0 0 1-1 1H6a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1zM11 18h2",
  monitor: "M3 5h18v11H3zM8 20h8M12 16v4",
  window: "M3 5h18v14H3zM3 9h18M6 7h.01M8.5 7h.01",
  maximize: "M4 9V4h5M15 4h5v5M20 15v5h-5M9 20H4v-5",
  restore: "M9 4v5H4M20 9h-5V4M15 20v-5h5M4 15h5v5",
  more: "M5 12h.01M12 12h.01M19 12h.01",
  grip: "M9 6h.01M15 6h.01M9 12h.01M15 12h.01M9 18h.01M15 18h.01",
  arrow: "M5 19 19 5M10 5h9v9",
  circle: "M12 4a8 8 0 1 0 0 16 8 8 0 0 0 0-16z",
  box: "M5 6h14v12H5z",
  crop: "M7 3v14h14M3 7h14v14",
  key: "M15 13a4 4 0 1 0 0-8 4 4 0 0 0 0 8zM12.2 11.8 4 20M7 17l2 2M5 19l2 2",
  link: "M10 14a4 4 0 0 0 5.7 0l3-3a4 4 0 0 0-5.7-5.7l-1 1M14 10a4 4 0 0 0-5.7 0l-3 3a4 4 0 0 0 5.7 5.7l1-1",
  // The all-projects board (allboard.js): every project, and Group by project's rows.
  grid: "M4 4h7v7H4zM13 4h7v7h-7zM4 13h7v7H4zM13 13h7v7h-7z",
  rows: "M4 5h16v5H4zM4 14h16v5H4z",
};
// Technology logos from devicon (MIT, see img/README.md) on a 128px grid: [brand colour, or null when too dark for the dark UI, paths, fill rule ("evenodd" for a logo with holes; default nonzero)].
const TECH_ICONS = {
  android: ["#A4C439", ["M21.005 43.003c-4.053-.002-7.338 3.291-7.339 7.341l.005 30.736a7.338 7.338 0 007.342 7.343 7.33 7.33 0 007.338-7.342V50.34a7.345 7.345 0 00-7.346-7.337m59.193-27.602l5.123-9.355a1.023 1.023 0 00-.401-1.388 1.022 1.022 0 00-1.382.407l-5.175 9.453c-4.354-1.938-9.227-3.024-14.383-3.019-5.142-.005-10.013 1.078-14.349 3.005L44.45 5.075a1.01 1.01 0 00-1.378-.406 1.007 1.007 0 00-.404 1.38l5.125 9.349c-10.07 5.193-16.874 15.083-16.868 26.438l66.118-.008c.002-11.351-6.79-21.221-16.845-26.427M48.942 29.858a2.772 2.772 0 01.003-5.545 2.78 2.78 0 012.775 2.774 2.776 2.776 0 01-2.778 2.771m30.106-.005a2.77 2.77 0 01-2.772-2.771 2.793 2.793 0 012.773-2.778 2.79 2.79 0 012.767 2.779 2.767 2.767 0 01-2.768 2.77M31.195 44.39l.011 47.635a7.822 7.822 0 007.832 7.831l5.333.002.006 16.264c-.001 4.05 3.291 7.342 7.335 7.342 4.056 0 7.342-3.295 7.343-7.347l-.004-16.26 9.909-.003.004 16.263c0 4.047 3.293 7.346 7.338 7.338 4.056.003 7.344-3.292 7.343-7.344l-.005-16.259 5.352-.004a7.835 7.835 0 007.836-7.834l-.009-47.635-65.624.011zm83.134 5.943a7.338 7.338 0 00-7.341-7.339c-4.053-.004-7.337 3.287-7.337 7.342l.006 30.738a7.334 7.334 0 007.339 7.339 7.337 7.337 0 007.338-7.343l-.005-30.737z"]],
  apple: [null, ["M97.905 67.885c.174 18.8 16.494 25.057 16.674 25.137-.138.44-2.607 8.916-8.597 17.669-5.178 7.568-10.553 15.108-19.018 15.266-8.318.152-10.993-4.934-20.504-4.934-9.508 0-12.479 4.776-20.354 5.086-8.172.31-14.395-8.185-19.616-15.724C15.822 94.961 7.669 66.8 18.616 47.791c5.438-9.44 15.158-15.417 25.707-15.571 8.024-.153 15.598 5.398 20.503 5.398 4.902 0 14.106-6.676 23.782-5.696 4.051.169 15.421 1.636 22.722 12.324-.587.365-13.566 7.921-13.425 23.639M82.272 21.719c4.338-5.251 7.258-12.563 6.462-19.836-6.254.251-13.816 4.167-18.301 9.416-4.02 4.647-7.54 12.087-6.591 19.216 6.971.54 14.091-3.542 18.43-8.796"]],
  flutter: ["#3FB6D3", ["M12.3 64.2L76.3 0h39.4L32.1 83.6zM76.3 128h39.4L81.6 93.9l34.1-34.8H76.3L42.2 93.5z"]],
  docker: ["#019bc6", ["M124.8 52.1c-4.3-2.5-10-2.8-14.8-1.4-.6-5.2-4-9.7-8-12.9l-1.6-1.3-1.4 1.6c-2.7 3.1-3.5 8.3-3.1 12.3.3 2.9 1.2 5.9 3 8.3-1.4.8-2.9 1.9-4.3 2.4-2.8 1-5.9 2-8.9 2H79V49H66V24H51v12H26v13H13v14H1.8l-.2 1.5c-.5 6.4.3 12.6 3 18.5l1.1 2.2.1.2c7.9 13.4 21.7 19 36.8 19 29.2 0 53.3-13.1 64.3-40.6 7.4.4 15-1.8 18.6-8.9l.9-1.8-1.6-1zM28 39h10v11H28V39zm13.1 44.2c0 1.7-1.4 3.1-3.1 3.1-1.7 0-3.1-1.4-3.1-3.1 0-1.7 1.4-3.1 3.1-3.1 1.7.1 3.1 1.4 3.1 3.1zM28 52h10v11H28V52zm-13 0h11v11H15V52zm27.7 50.2c-15.8-.1-24.3-5.4-31.3-12.4 2.1.1 4.1.2 5.9.2 1.6 0 3.2 0 4.7-.1 3.9-.2 7.3-.7 10.1-1.5 2.3 5.3 6.5 10.2 14 13.8h-3.4zM51 63H40V52h11v11zm0-13H40V39h11v11zm13 13H53V52h11v11zm0-13H53V39h11v11zm0-13H53V26h11v11zm13 26H66V52h11v11zM38.8 81.2c-.2-.1-.5-.2-.8-.2-1.2 0-2.2 1-2.2 2.2 0 1.2 1 2.2 2.2 2.2s2.2-1 2.2-2.2c0-.3-.1-.6-.2-.8-.2.3-.4.5-.8.5-.5 0-.9-.4-.9-.9.1-.4.3-.7.5-.8z"]],
  nodejs: ["#5fa04e", ["m64.36 0.005859c-1.045 0-2.091 0.2701-3.027 0.8125l-49.82 28.75 53.63 98.38c0.7789-0.1012 1.542-0.3539 2.244-0.7578l50.17-28.97c1.21-0.7006 2.114-1.787 2.607-3.049l-55.23-95.13c-0.1908-0.01819-0.3808-0.03711-0.5723-0.03711zm1.9 0.3203 35.65 61.39 16.86-31.02c-0.3597-0.3535-0.7631-0.6666-1.211-0.9258l-50.17-28.95c-0.3597-0.2085-0.7391-0.3638-1.125-0.4922zm-55.6 29.79c-1.566 1.133-2.518 2.949-2.518 4.9v57.95c0 1.292 0.4194 2.521 1.15 3.537l19.36-33.38-18-33.01zm108.8 1.408-16.97 31.21 18.03 31.06c0.03737-0.2716 0.05859-0.5456 0.05859-0.8242v-57.95c0-1.275-0.4097-2.488-1.123-3.496zm-90.25 32.63-19.23 33.15c0.3538 0.344 0.7477 0.6527 1.186 0.9062l50.16 28.97c0.8345 0.4788 1.753 0.7317 2.682 0.7852l-34.79-63.82z"]],
  bun: ["#FBF0DF", ["M64 10.222c-5.234 0-10.394 2.325-16.36 5.734a357.702 357.702 0 0 0-6.1 3.58c-3.879 2.303-8.218 4.922-13.276 7.523h-.002v.002C10.607 36.257 0 51.657 0 68.204c0 13.707 7.219 26.122 18.814 35.082 11.595 8.96 27.574 14.492 45.186 14.492 17.611 0 33.589-5.532 45.184-14.492C120.778 94.326 128 81.911 128 68.204c0-16.563-10.61-31.946-28.264-41.141v-.004c-6.246-3.24-10.989-6.067-15.203-8.58l-.002-.003c-1.81-1.108-3.506-2.124-5.207-3.058l-.008-.004C73.744 12.236 69.211 10.222 64 10.222Zm0 1.058c4.942 0 9.273 1.905 14.802 5.058l.002.002.004.002c1.68.923 3.368 1.93 5.175 3.04l.003.001h.002c4.214 2.514 8.983 5.363 15.26 8.618 17.38 9.052 27.694 24.092 27.694 40.203 0 13.336-7.015 25.444-18.405 34.245C97.148 111.251 81.39 116.72 64 116.72c-17.391 0-33.15-5.468-44.54-14.27C8.07 93.65 1.059 81.54 1.059 68.204c0-16.095 10.31-31.15 27.69-40.203 5.097-2.621 9.46-5.256 13.333-7.556a357.414 357.414 0 0 1 6.084-3.57C54.082 13.495 59.08 11.28 64 11.28zm0 3.025c-4.27 0-8.705 2.096-14.223 5.173-1.921 1.084-3.906 2.277-6.002 3.517v.002h-.002C39.83 25.345 35.32 28 30.258 30.654v-.002C14.011 39.127 4.231 53.155 4.231 68.203c0 12.586 6.75 23.98 17.579 32.2 10.83 8.22 25.748 13.294 42.19 13.294 16.442 0 31.359-5.074 42.188-13.293 10.83-8.22 17.58-19.615 17.58-32.2 0-15.05-9.781-29.075-26.047-37.52l-.002-.001c-6.378-3.254-11.355-6.314-15.405-8.734h-.002c-1.844-1.092-3.537-2.104-5.08-3.004h-.005c-5.152-2.951-8.992-4.64-13.227-4.64Zm3.957 3.256c.074 0 .155.015.24.047 12.812 5.043 13.693 14.755 12.136 20.45a.537.537 0 0 1-.234.33.572.572 0 0 1-.76-.123.524.524 0 0 1-.106-.386 26.138 26.138 0 0 0-3.638-10.81 27.191 27.191 0 0 0-7.957-8.384v-.066c-.488-.343-.212-1.058.319-1.058zm-4.474.4a.532.532 0 0 1 .397.137c9.68 9.793 6.449 18.866 2.742 23.436-.406.474-1.132-.018-.93-.589a25.605 25.605 0 0 0 1.132-11.279 25.897 25.897 0 0 0-3.857-10.704v-.064c-.254-.429.11-.902.516-.934zm-3.843.41c.267-.041.55.094.618.46 3.25 12.91-4.45 19.309-10.155 21.447-.61.228-.982-.556-.508-.963a26.883 26.883 0 0 0 7.07-9.173 25.972 25.972 0 0 0 2.459-11.18c0-.335.25-.551.516-.591zm-4.795 2.28c.26.066.463.287.386.612-2.928 13.057-12.727 15.784-18.82 15.424-.643.017-.628-.851-.019-1.031a29.003 29.003 0 0 0 10.484-5.52 27.782 27.782 0 0 0 7.238-9.166.639.639 0 0 1 .731-.318zM42.971 55.28a9.663 9.663 0 0 1 2.052.17 9.435 9.435 0 0 1 4.774 2.464 8.9 8.9 0 0 1 2.55 4.612 8.692 8.692 0 0 1-.54 5.196 9.075 9.075 0 0 1-3.441 4.033 9.577 9.577 0 0 1-5.186 1.508c-2.47-.004-4.837-.954-6.583-2.64-1.745-1.686-2.725-3.971-2.725-6.353a8.759 8.759 0 0 1 1.572-4.998 9.261 9.261 0 0 1 4.188-3.312 9.62 9.62 0 0 1 3.339-.68zm41.994 0a9.659 9.659 0 0 1 2.054.176 9.43 9.43 0 0 1 4.772 2.479 8.897 8.897 0 0 1 2.537 4.622 8.693 8.693 0 0 1-.557 5.2 9.08 9.08 0 0 1-3.465 4.023 9.581 9.581 0 0 1-5.2 1.483c-2.463-.012-4.822-.968-6.556-2.655-1.735-1.685-2.708-3.962-2.703-6.338 0-1.782.55-3.523 1.576-5.002a9.264 9.264 0 0 1 4.197-3.312 9.626 9.626 0 0 1 3.345-.676zm-44.47 2.808a3.617 3.617 0 0 0-1.512.252 3.476 3.476 0 0 0-1.574 1.244 3.293 3.293 0 0 0-.593 1.878c0 .893.368 1.75 1.02 2.384a3.571 3.571 0 0 0 2.468.994 3.596 3.596 0 0 0 1.95-.56 3.412 3.412 0 0 0 1.298-1.512 3.27 3.27 0 0 0 .206-1.955 3.34 3.34 0 0 0-.954-1.733 3.545 3.545 0 0 0-2.308-.992Zm41.926 0a3.617 3.617 0 0 0-1.512.252 3.482 3.482 0 0 0-1.576 1.244 3.291 3.291 0 0 0-.591 1.878c0 .888.363 1.74 1.008 2.372a3.565 3.565 0 0 0 2.444 1.006h.033a3.602 3.602 0 0 0 1.953-.56 3.419 3.419 0 0 0 1.297-1.512 3.27 3.27 0 0 0 .207-1.955 3.34 3.34 0 0 0-.955-1.733 3.551 3.551 0 0 0-2.308-.992ZM53.81 79.618l20.68.032a.363.363 0 0 1 .334.146 13.205 13.205 0 0 1-2.357 4.81l-.072-.06c-2.132-1.957-4.952-3.072-7.895-3.12a10.98 10.98 0 0 0-4.54 1.023 10.61 10.61 0 0 0-3.617 2.752 13.23 13.23 0 0 1-2.884-5.438c.016-.032.083-.144.35-.144zm10.775 3.44c2.51.072 4.9 1.047 6.702 2.732l.083.068c-.348.351-.717.686-1.106 1a10.685 10.685 0 0 1-6.115 2.794 10.597 10.597 0 0 1-6.116-2.827c-.163-.13-.32-.267-.475-.405h.006a8.913 8.913 0 0 1 3.11-2.456 9.257 9.257 0 0 1 3.91-.905z"]],
  vitejs: ["#ffdd35", ["M91.557 1.92 49.05 10.248a1.057 1.057 0 0 0-.856.977l-2.617 44.168a1.05 1.05 0 0 0 1.299 1.097l11.836-2.736c1.444-.332 2.78.972 2.482 2.424l-3.517 17.218a1.047 1.047 0 0 0 1.35 1.227l7.308-2.223c1.475-.447 2.929.881 2.62 2.391l-5.59 27.047c-.128.62.192 1.014.638 1.197.446.183.95.127 1.293-.404l.61-.945 34.626-69.106c.41-.818-.254-1.692-1.146-1.52L87.2 33.413c-1.49.29-2.792-1.136-2.369-2.594l7.951-27.562A1.046 1.046 0 0 0 91.56 1.92h-.002zM6.086 14.86a3.123 3.123 0 0 0-.463.02c-2.106.254-3.467 2.637-2.318 4.651l58.582 102.73c1.203 2.11 4.25 2.098 5.437-.023L124.766 19.52c1.289-2.305-.688-5.067-3.286-4.594l-32.744 5.969-2.943 10.2v.003a1.043 1.043 0 0 0 1.217 1.334h.002l12.183-2.354v.002c1.646-.319 2.986 1.446 2.233 2.947l-34.653 69.155-.638.992a2.055 2.055 0 0 1-2.512.787 2.057 2.057 0 0 1-1.238-2.324l5.59-27.047a1.05 1.05 0 0 0-1.35-1.233l-7.309 2.223c-1.472.448-2.927-.875-2.62-2.383l3.517-17.218a1.049 1.049 0 0 0-1.278-1.25l-11.835 2.736c-1.328.304-2.6-.771-2.522-2.131l1.973-33.277L6.566 14.91a3.279 3.279 0 0 0-.48-.05z"]],
  nextjs: [null, ["M64 0A64 64 0 0 0 0 64a64 64 0 0 0 64 64 64 64 0 0 0 35.508-10.838L47.014 49.34v40.238H38.4V38.4h10.768l57.125 73.584A64 64 0 0 0 128 64 64 64 0 0 0 64 0Zm17.777 38.4h8.534v48.776L81.777 75.97Zm24.18 73.92-.111.096a64 64 0 0 0 .111-.096z"]],
  go: ["#00acd7", ["M108.2 64.8c-.1-.1-.2-.2-.4-.2l-.1-.1c-.1-.1-.2-.1-.2-.2l-.1-.1c-.1 0-.2-.1-.2-.1l-.2-.1c-.1 0-.2-.1-.2-.1l-.2-.1c-.1 0-.2-.1-.2-.1-.1 0-.1 0-.2-.1l-.3-.1c-.1 0-.1 0-.2-.1l-.3-.1h-.1l-.4-.1h-.2c-.1 0-.2 0-.3-.1h-2.3c-.6-13.3.6-26.8-2.8-39.6 12.9-4.6 2.8-22.3-8.4-14.4-7.4-6.4-17.6-7.8-28.3-7.8-10.5.7-20.4 2.9-27.4 8.4-2.8-1.4-5.5-1.8-7.9-1.1v.1c-.1 0-.3.1-.4.2-.1 0-.3.1-.4.2h-.1c-.1 0-.2.1-.4.2h-.1l-.3.2h-.1l-.3.2h-.1l-.3.2s-.1 0-.1.1l-.3.2s-.1 0-.1.1l-.3.2s-.1 0-.1.1l-.3.2-.1.1c-.1.1-.2.1-.2.2l-.1.1-.2.2-.1.1c-.1.1-.1.2-.2.2l-.1.1c-.1.1-.1.2-.2.2l-.1.1c-.1.1-.1.2-.2.2l-.1.1c-.1.1-.1.2-.2.2l-.1.1c-.1.1-.1.2-.2.2l-.1.1-.1.3s0 .1-.1.1l-.1.3s0 .1-.1.1l-.1.3s0 .1-.1.1l-.1.3s0 .1-.1.1c.4.3.4.4.4.4v.1l-.1.3v.1c0 .1 0 .2-.1.3v3.1c0 .1 0 .2.1.3v.1l.1.3v.1l.1.3s0 .1.1.1l.1.3s0 .1.1.1l.1.3s0 .1.1.1l.2.3s0 .1.1.1l.2.3s0 .1.1.1l.2.3.1.1.3.3.3.3h.1c1 .9 2 1.6 4 2.2v-.2C23 37.3 26.5 50 26.7 63c-.6 0-.7.4-1.7.5h-.5c-.1 0-.3 0-.5.1-.1 0-.3 0-.4.1l-.4.1h-.1l-.4.1h-.1l-.3.1h-.1l-.3.1s-.1 0-.1.1l-.3.1-.2.1c-.1 0-.2.1-.2.1l-.2.1-.2.1c-.1 0-.2.1-.2.1l-.2.1-.4.3c-.1.1-.2.2-.3.2l-.4.4-.1.1c-.1.2-.3.4-.4.5l-.2.3-.3.6-.1.3v.3c0 .5.2.9.9 1.2.2 3.7 3.9 2 5.6.8l.1-.1c.2-.2.5-.3.6-.3h.1l.2-.1c.1 0 .1 0 .2-.1.2-.1.4-.1.5-.2.1 0 .1-.1.1-.2l.1-.1c.1-.2.2-.6.2-1.2l.1-1.3v1.8c-.5 13.1-4 30.7 3.3 42.5 1.3 2.1 2.9 3.9 4.7 5.4h-.5c-.2.2-.5.4-.8.6l-.9.6-.3.2-.6.4-.9.7-1.1 1c-.2.2-.3.4-.4.5l-.4.6-.2.3c-.1.2-.2.4-.2.6l-.1.3c-.2.8 0 1.7.6 2.7l.4.4h.2c.1 0 .2 0 .4.1.2.4 1.2 2.5 3.9.9 2.8-1.5 4.7-4.6 8.1-5.1l-.5-.6c5.9 2.8 12.8 4 19 4.2 8.7.3 18.6-.9 26.5-5.2 2.2.7 3.9 3.9 5.8 5.4l.1.1.1.1.1.1.1.1s.1 0 .1.1c0 0 .1 0 .1.1 0 0 .1 0 .1.1h2.1s.1 0 .1-.1h.1s.1 0 .1-.1h.1s.1 0 .1-.1c0 0 .1 0 .1-.1l.1-.1s.1 0 .1-.1l.1-.1h.1l.2-.2.2-.1h.1l.1-.1h.1l.1-.1.1-.1.1-.1.1-.1.1-.1.1-.1.1-.1v-.1s0-.1.1-.1v-.1s0-.1.1-.1v-.1s0-.1.1-.1v-1.4s-.3 0-.3-.1l-.3-.1v-.1l.3-.1s.2 0 .2-.1l.1-.1v-2.1s0-.1-.1-.1v-.1s0-.1-.1-.1v-.1s0-.1-.1-.1c0 0 0-.1-.1-.1 0 0 0-.1-.1-.1 0 0 0-.1-.1-.1 0 0 0-.1-.1-.1 0 0 0-.1-.1-.1 0 0 0-.1-.1-.1 0 0 0-.1-.1-.1 0 0 0-.1-.1-.1 0 0 0-.1-.1-.1 0 0 0-.1-.1-.1 0 0 0-.1-.1-.1 0 0 0-.1-.1-.1 0 0 0-.1-.1-.1l-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1v-.1l-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1-.1c2-1.9 3.8-4.2 5.1-6.9 5.9-11.8 4.9-26.2 4.1-39.2h.1c.1 0 .2.1.2.1h.3s.1 0 .1.1h.1s.1 0 .1.1l.2.1c1.7 1.2 5.4 2.9 5.6-.8 1.6.6-.3-1.8-1.3-2.5zM36 23C32.8 7 58.4 4 59.3 19.6c.8 13-20 16.3-23.3 3.4zm36.1 15c-1.3 1.4-2.7 1.2-4.1.7 0 1.9.4 3.9.1 5.9-.5.9-1.5 1-2.3 1.4-1.2-.2-2.1-.9-2.6-2l-.2-.1c-3.9 5.2-6.3-1.1-5.2-5-1.2.1-2.2-.2-3-1.5-1.4-2.6.7-5.8 3.4-6.3.7 3 8.7 2.6 10.1-.2 3.1 1.5 6.5 4.3 3.8 7.1zm-7-17.5c-.9-13.8 20.3-17.5 23.4-4 3.5 15-20.8 18.9-23.4 4zM41.7 17c-1.9 0-3.5 1.7-3.5 3.8 0 2.1 1.6 3.8 3.5 3.8s3.5-1.7 3.5-3.8c0-2.1-1.5-3.8-3.5-3.8zm1.6 5.7c-.5 0-.8-.4-.8-1 0-.5.4-1 .8-1 .5 0 .8.4.8 1 0 .5-.3 1-.8 1zm27.8-6.6c-1.9 0-3.4 1.7-3.4 3.8 0 2.1 1.5 3.8 3.4 3.8s3.4-1.7 3.4-3.8c0-2.1-1.5-3.8-3.4-3.8zm1.6 5.6c-.4 0-.8-.4-.8-1 0-.5.4-1 .8-1s.8.4.8 1-.4 1-.8 1z"]],
  rust: [null, ["M62.96.242c-.232.135-1.203 1.528-2.16 3.097-2.4 3.94-2.426 3.942-5.65.55-2.098-2.208-2.605-2.612-3.28-2.607-.44.002-.995.152-1.235.332-.24.18-.916 1.612-1.504 3.183-1.346 3.6-1.41 3.715-2.156 3.86-.46.086-1.343-.407-3.463-1.929-1.565-1.125-3.1-2.045-3.411-2.045-1.291 0-1.655.706-2.27 4.4-.78 4.697-.754 4.681-4.988 2.758-1.71-.776-3.33-1.41-3.603-1.41-.274 0-.792.293-1.15.652-.652.652-.653.655-.475 4.246l.178 3.595-.68.364c-.602.322-1.017.283-3.684-.348-3.48-.822-4.216-.8-4.92.15l-.516.693.692 2.964c.38 1.63.745 3.2.814 3.487.067.287-.05.746-.26 1.02-.348.448-.717.49-3.94.44-5.452-.086-5.761.382-3.51 5.3.718 1.56 1.305 2.98 1.305 3.15 0 .898-.717 1.224-3.794 1.727-1.722.28-3.218.51-3.326.51-.107 0-.43.235-.717.522-.937.936-.671 1.816 1.453 4.814 2.646 3.735 2.642 3.75-1.73 5.421-4.971 1.902-5.072 2.37-1.287 5.96 3.525 3.344 3.53 3.295-.461 5.804C.208 62.8.162 62.846.085 63.876c-.093 1.253-.071 1.275 3.538 3.48 3.57 2.18 3.57 2.246.067 5.56C-.078 76.48.038 77 5.013 78.877c4.347 1.64 4.353 1.66 1.702 5.394-1.502 2.117-1.981 3-1.981 3.653 0 1.223.637 1.535 4.44 2.174 3.206.54 3.92.857 3.92 1.741 0 .182-.588 1.612-1.307 3.177-2.236 4.87-1.981 5.275 3.31 5.275 4.93 0 4.799-.15 3.737 4.294-.8 3.35-.813 3.992-.088 4.715.554.556 1.6.494 4.87-.289 2.499-.596 2.937-.637 3.516-.328l.66.354-.177 3.594c-.178 3.593-.177 3.595.475 4.248.358.36.884.652 1.165.652.282 0 1.903-.63 3.604-1.404 4.22-1.916 4.194-1.932 4.973 2.75.617 3.711.977 4.4 2.294 4.4.327 0 1.83-.88 3.34-1.958 2.654-1.893 3.342-2.19 4.049-1.74.182.115.89 1.67 1.572 3.455 1.003 2.625 1.37 3.31 1.929 3.576 1.062.51 1.72.1 4.218-2.62 3.016-3.286 3.14-3.27 5.602.72 2.72 4.406 3.424 4.396 6.212-.089 2.402-3.864 2.374-3.862 5.621-.47 2.157 2.25 2.616 2.61 3.343 2.61.464 0 1.019-.175 1.23-.388.214-.213.92-1.786 1.568-3.496.649-1.71 1.321-3.2 1.495-3.31.687-.436 1.398-.13 4.048 1.752 1.56 1.108 3.028 1.96 3.377 1.96 1.296 0 1.764-.92 2.302-4.535.46-3.082.554-3.378 1.16-3.685.596-.302.954-.2 3.75 1.07 1.701.77 3.323 1.402 3.604 1.402.282 0 .816-.302 1.184-.672l.672-.67-.184-3.448c-.177-3.29-.16-3.468.364-3.943.54-.488.596-.486 3.615.204 3.656.835 4.338.857 5.025.17.671-.67.664-.818-.254-4.69-1.03-4.346-1.168-4.19 3.78-4.19 3.374 0 3.75-.049 4.18-.523.718-.793.547-1.702-.896-4.779-.729-1.55-1.32-2.96-1.315-3.135.024-.914.743-1.227 4.065-1.767 2.033-.329 3.553-.71 3.829-.96.923-.833.584-1.918-1.523-4.873-2.642-3.703-2.63-3.738 1.599-5.297 5.064-1.866 5.209-2.488 1.419-6.09-3.51-3.335-3.512-3.317.333-5.677 4.648-2.853 4.655-3.496.082-6.335-3.933-2.44-3.93-2.406-.405-5.753 3.78-3.593 3.678-4.063-1.295-5.965-4.388-1.679-4.402-1.72-1.735-5.38 1.588-2.18 1.982-2.903 1.982-3.65 0-1.306-.586-1.598-4.436-2.22-3.216-.52-3.924-.835-3.924-1.75 0-.174.588-1.574 1.307-3.113 1.406-3.013 1.604-4.22.808-4.94-.428-.387-1-.443-4.067-.392-3.208.054-3.618.008-4.063-.439-.486-.488-.48-.557.278-3.725.931-3.88.935-3.975.17-4.694-.777-.73-1.262-.718-4.826.121-2.597.612-3.027.653-3.617.337l-.67-.36.185-3.582.186-3.58-.67-.67c-.369-.37-.891-.67-1.163-.67-.27 0-1.884.64-3.583 1.421-2.838 1.306-3.143 1.393-3.757 1.072-.612-.32-.714-.637-1.237-3.829-.603-3.693-.977-4.412-2.288-4.412-.311 0-1.853.925-3.426 2.055-2.584 1.856-2.93 2.032-3.574 1.807-.533-.186-.843-.59-1.221-1.599-.28-.742-.817-2.172-1.194-3.177-.762-2.028-1.187-2.482-2.328-2.482-.637 0-1.213.458-3.28 2.604-3.25 3.375-3.261 3.374-5.65-.545C66.073 1.78 65.075.382 64.81.24c-.597-.32-1.3-.32-1.85.002m2.96 11.798c2.83 2.014 1.326 6.75-2.144 6.75-3.368 0-5.064-4.057-2.66-6.36 1.358-1.3 3.304-1.459 4.805-.39m-3.558 12.507c1.855.705 2.616.282 6.852-3.8l3.182-3.07 1.347.18c4.225.56 12.627 4.25 17.455 7.666 4.436 3.14 10.332 9.534 12.845 13.93l.537.942-2.38 5.364c-1.31 2.95-2.382 5.673-2.382 6.053 0 .878.576 2.267 1.13 2.726.234.195 2.457 1.265 4.939 2.378l4.51 2.025.178 1.148c.23 1.495.26 5.167.052 6.21l-.163.816h-2.575c-2.987 0-2.756-.267-2.918 3.396-.118 2.656-.76 4.124-2.22 5.075-2.377 1.551-6.304 1.27-7.97-.57-.255-.284-.752-1.705-1.105-3.16-1.03-4.254-2.413-6.64-5.193-8.965-.878-.733-1.595-1.418-1.595-1.522 0-.102.965-.915 2.145-1.803 4.298-3.24 6.77-7.012 7.04-10.747.519-7.126-5.158-13.767-13.602-15.92-2.002-.51-2.857-.526-27.624-.526-14.057 0-25.56-.092-25.56-.204 0-.263 3.125-3.295 4.965-4.816 5.054-4.178 11.618-7.465 18.417-9.22l2.35-.61 3.34 3.387c1.839 1.863 3.64 3.5 4.003 3.637M20.3 46.34c1.539 1.008 2.17 3.54 1.26 5.062-1.405 2.356-4.966 2.455-6.373.178-2.046-3.309 1.895-7.349 5.113-5.24m90.672.13c4.026 2.454.906 8.493-3.404 6.586-2.877-1.273-2.97-5.206-.155-6.64 1.174-.6 2.523-.579 3.56.053M32.163 61.5v15.02h-13.28l-.526-2.285c-1.036-4.5-1.472-9.156-1.211-12.969l.182-2.679 4.565-2.047c2.864-1.283 4.706-2.262 4.943-2.625 1.038-1.584.94-2.715-.518-5.933l-.68-1.502h6.523V61.5M70.39 47.132c2.843.74 4.345 2.245 4.349 4.355.002 1.55-.765 2.52-2.67 3.38-1.348.61-1.562.625-10.063.708l-8.686.084v-8.92h7.782c6.078 0 8.112.086 9.288.393m-2.934 21.554c1.41.392 3.076 1.616 3.93 2.888.898 1.337 1.423 3.076 2.667 8.836 1.05 4.87 1.727 6.46 3.62 8.532 2.345 2.566 1.8 2.466 13.514 2.466 5.61 0 10.198.09 10.198.2 0 .197-3.863 4.764-4.03 4.764-.048 0-2.066-.422-4.484-.939-6.829-1.458-7.075-1.287-8.642 6.032l-1.008 4.702-.91.448c-1.518.75-6.453 2.292-9.01 2.82-4.228.87-8.828 1.162-12.871.821-6.893-.585-16.02-3.259-16.377-4.8-.075-.327-.535-2.443-1.018-4.704-.485-2.26-1.074-4.404-1.31-4.764-1.13-1.724-2.318-1.83-7.547-.674-1.98.44-3.708.796-3.84.796-.248 0-3.923-4.249-3.923-4.535 0-.09 8.728-.194 19.396-.23l19.395-.066.07-6.89c.05-4.865-.018-6.997-.23-7.25-.234-.284-1.485-.358-6.011-.358H53.32v-8.36l6.597.001c3.626.002 7.02.12 7.539.264M37.57 100.02c3.084 1.88 1.605 6.804-2.043 6.8-3.74 0-5.127-4.88-1.94-6.826 1.055-.643 2.908-.63 3.983.026m56.48.206c1.512 1.108 2.015 3.413 1.079 4.95-2.46 4.034-8.612.827-6.557-3.419 1.01-2.085 3.695-2.837 5.478-1.53"]],
  dotnetcore: ["#623697", ["M61.195 0h4.953c12.918.535 25.688 4.89 36.043 12.676 9.809 7.289 17.473 17.437 21.727 28.906 2.441 6.387 3.664 13.18 4.082 19.992v4.211c-.414 11.293-3.664 22.52-9.73 32.082-6.801 10.895-16.922 19.73-28.727 24.828A64.399 64.399 0 0165.082 128h-2.144c-11.735-.191-23.41-3.66-33.297-9.992-11.196-7.113-20.114-17.785-25.028-30.117C1.891 81.19.441 74.02 0 66.812v-4.957c.504-14.39 5.953-28.609 15.41-39.496C23.168 13.31 33.5 6.48 44.887 2.937 50.172 1.27 55.676.41 61.195 0M25.191 37.523c-.03 12.153-.011 24.305-.011 36.454 1.43.011 2.86.011 4.293.011-.075-10.433.101-20.863-.106-31.293.48.907.918 1.84 1.465 2.707C37.035 54.91 43.105 64.5 49.309 74c1.738-.023 3.476-.023 5.214.004-.003-12.16-.007-24.32.004-36.48a308.076 308.076 0 00-4.25-.012c.075 10.32-.136 20.64.125 30.949-6.507-10.352-13.101-20.645-19.695-30.945a370.85 370.85 0 00-5.516.007m38.844-.011c-.129 12.16-.004 24.32-.047 36.476 6.469-.015 12.938.024 19.41-.02a83.36 83.36 0 01.024-3.952c-5.012-.016-10.027.007-15.043-.02-.074-4.21-.004-8.426-.04-12.637 4.395-.078 8.79.012 13.18-.047-.011-1.277-.011-2.554-.019-3.832-4.387.141-8.773-.054-13.164.012.012-4.023.02-8.05.02-12.078 4.699 0 9.398-.02 14.093.012-.008-1.301 0-2.606.016-3.906-6.145-.016-12.29-.008-18.43-.008m22.602.054c.004 1.266.004 2.528.008 3.79 3.488-.04 6.972.109 10.46.035-.023 10.863.004 21.718-.011 32.574 1.46.043 2.93.035 4.39-.09-.12-5.992.118-11.988-.156-17.977.067-2.699-.07-5.394.117-8.09.106-2.14-.277-4.277-.035-6.417 3.516.047 7.035.015 10.55.015a59.774 59.774 0 01.075-3.832c-8.469-.105-16.937-.094-25.398-.008M13.55 69.094c-1.977.91-2.106 4.023-.149 5.027 1.72 1.18 4.305-.371 4.227-2.41.133-2.004-2.29-3.688-4.078-2.617m29.23 15.289c-4.277 3.469-4.226 11.195.5 14.25 2.668 1.695 6.102 1.344 8.922.215.012-.621.027-1.239.05-1.86-2.671 1.395-6.41 1.68-8.675-.61-2.965-3.237-2.297-9.269 1.613-11.476 2.211-1.164 4.907-.824 7.086.239-.007-.66-.004-1.32 0-1.98-3.097-1.099-6.922-1.04-9.496 1.222m17.207 2.71c-1.89.22-3.758 1.22-4.633 2.966-1.253 2.496-1.109 5.867.864 7.96 2.035 2.297 5.945 2.32 8.18.297 2.425-2.308 2.699-6.468.757-9.164-1.148-1.629-3.273-2.183-5.168-2.058m17.887 2.722c-1.66 2.883-1.332 7.25 1.598 9.211 2.183 1.22 4.933.832 7.074-.308-.004-.617.004-1.235.031-1.848-1.687 1.07-3.937 1.856-5.812.777-1.309-.722-1.704-2.257-1.914-3.625 2.875-.039 5.746-.082 8.625-.074-.075-1.828-.118-3.894-1.45-5.308-2.199-2.43-6.644-1.657-8.152 1.175m-8.414-2.336v12.008c.652 0 1.312 0 1.973.004.023-2.195-.04-4.394.023-6.594.016-1.27.527-2.558 1.484-3.414.801-.605 1.883-.27 2.801-.246-.012-.636-.02-1.27-.023-1.902-1.793-.398-3.336.652-4.242 2.117-.02-.633-.04-1.266-.051-1.894-.656-.024-1.313-.051-1.965-.079zm0 0", "M58.758 89.223c1.652-.805 4.023-.41 4.945 1.3 1.05 1.887 1.027 4.383-.137 6.211-1.52 2.286-5.527 1.786-6.523-.742-1.008-2.258-.617-5.484 1.715-6.77zm0 0M79.04 92.414c.046-1.574 1.144-3.137 2.726-3.48.976-.164 2.097.007 2.773.793.672.714.813 1.714.98 2.64-2.16.012-4.32-.031-6.48.047zm0 0"]],
  django: [null, ["M59.448 0h20.93v96.88c-10.737 2.04-18.62 2.855-27.181 2.855-25.551-.001-38.87-11.551-38.87-33.705 0-21.338 14.135-35.2 36.015-35.2 3.398 0 5.98.272 9.106 1.087zm0 48.765c-2.446-.815-4.485-1.086-7.067-1.086-10.6 0-16.717 6.523-16.717 17.939 0 11.145 5.845 17.26 16.582 17.26 2.309 0 4.212-.136 7.202-.542z", "M113.672 32.321V80.84c0 16.717-1.224 24.735-4.893 31.666-3.398 6.661-7.883 10.873-17.124 15.494l-19.435-9.241c9.242-4.35 13.726-8.153 16.58-14 2.99-5.979 3.943-12.91 3.943-31.122V32.321zM92.742.111h20.93v21.474h-20.93z"]],
  vercel: [null, ["M64.002 8.576 128 119.424H0Zm0 0"]],
  netlify: ["#05BDBA", ["M58.942 119.902v-26.33l.733-.734h8.797l.733.733v26.331l-.733.733h-8.796zm0-84.838V8.734L59.675 8h8.797l.733.733v26.331l-.733.733h-8.796zm68.335 34.385H92.169l-.733-.733V59.92l.733-.733h35.108l.733.733v8.797zm-91.436 0H.733L0 68.716V59.92l.733-.733h35.108l.733.733v8.797zM80.46 82.605h-8.777l-.733-.733V61.326c0-3.656-1.436-6.489-5.844-6.588-2.269-.06-4.864 0-7.638.11l-.416.425v26.589l-.733.733H47.54l-.733-.733V46.764l.733-.734h19.753c7.677 0 13.899 6.222 13.899 13.9v21.942Zm-53.107-48.79v-1.208l6.033-6.033h1.208l9.223 9.223v6.39l-.852.852h-6.39zm7.241 68.236h-1.208l-6.033-6.033v-1.209l9.223-9.222h6.39l.851.851v6.39z"]],
  firebase: ["#ffa000", ["M34.872 0a1.94 1.94 0 0 0-.307.028A1.933 1.933 0 0 0 32.97 1.64L17.911 98l9.911-18.867 25.066-47.724L36.6 1.028l-.002-.002A1.935 1.935 0 0 0 34.872 0Zm28.387 18.294c-.722 0-1.38.396-1.716 1.035l-7.459 14.203-.008-.014-34.1 64.922 10.75-10.767 34.46-34.52 11.503-11.524-11.712-22.3a1.938 1.938 0 0 0-1.718-1.035zm32.175 8.301a1.907 1.907 0 0 0-.52.054 1.938 1.938 0 0 0-.913.514L79.18 42.006 66.623 54.589l-48.994 49.078 41.613 23.337h.002a7.846 7.846 0 0 0 7.653 0l42.532-23.647-12.145-75.153v.008a1.937 1.937 0 0 0-1.324-1.524 1.957 1.957 0 0 0-.526-.093Zm14.938 77.4-.6.049.249.146z"]],
  cloudflare: ["#F38020", ["M87.295 89.022c.763-2.617.472-5.015-.8-6.796-1.163-1.635-3.125-2.58-5.488-2.689l-44.737-.581c-.291 0-.545-.145-.691-.363s-.182-.509-.109-.8c.145-.436.581-.763 1.054-.8l45.137-.581c5.342-.254 11.157-4.579 13.192-9.885l2.58-6.723c.109-.291.145-.581.073-.872-2.906-13.158-14.644-22.97-28.672-22.97-12.938 0-23.913 8.359-27.838 19.952a13.35 13.35 0 0 0-9.267-2.58c-6.215.618-11.193 5.597-11.811 11.811-.145 1.599-.036 3.162.327 4.615C10.104 70.051 2 78.337 2 88.549c0 .909.073 1.817.182 2.726a.895.895 0 0 0 .872.763h82.57c.472 0 .909-.327 1.054-.8l.617-2.216z", "M101.542 60.275c-.4 0-.836 0-1.236.036-.291 0-.545.218-.654.509l-1.744 6.069c-.763 2.617-.472 5.015.8 6.796 1.163 1.635 3.125 2.58 5.488 2.689l9.522.581c.291 0 .545.145.691.363.145.218.182.545.109.8-.145.436-.581.763-1.054.8l-9.924.582c-5.379.254-11.157 4.579-13.192 9.885l-.727 1.853c-.145.363.109.727.509.727h34.089c.4 0 .763-.254.872-.654.581-2.108.909-4.325.909-6.614 0-13.447-10.975-24.422-24.458-24.422"]],
  heroku: ["#6762a6", ["M102.1 2H25.9C19.3 2 14 7.3 14 13.9v100.3c0 6.6 5.3 11.9 11.9 11.9h76.3c6.6 0 11.9-5.3 11.9-11.9V13.9C114 7.3 108.7 2 102.1 2zM37 108.7V80.5l14.1 14.1L37 108.7zm53 .3H76.9l.1-.2V59.4s3.1-11.8-39.7 4.8c-.1.2-.2-45.7-.2-45.7l13.9-.1v29.4s39-15.4 39 11.7V109zm-5.2-73H70c5.3-6 10.2-17 10.2-17h15.3s-2.6 7-10.7 17z"]],
  kubernetes: ["#326ce5", ["M63.556 1.911a8.51 8.44 0 0 0-3.26.826L15.794 24a8.51 8.44 0 0 0-4.603 5.725L.214 77.484a8.51 8.44 0 0 0 1.154 6.47 8.51 8.44 0 0 0 .485.673l30.799 38.297a8.51 8.44 0 0 0 6.654 3.175l49.393-.011a8.51 8.44 0 0 0 6.654-3.17l30.79-38.303a8.51 8.44 0 0 0 1.644-7.14l-10.996-47.76a8.51 8.44 0 0 0-4.604-5.727L67.681 2.738a8.51 8.44 0 0 0-4.125-.827Zm.44 16.252c1.47 0 2.664 1.327 2.664 2.961 0 .232.014.544.006.758-.034.943-.24 1.662-.364 2.531-.224 1.858-.417 3.4-.3 4.832.105.717.522 1 .869 1.332a63.624 63.624 0 0 0 .062 1.19c8.468.751 16.335 4.625 22.112 10.682l1.011-.723c.343.021 1.1.124 1.618-.176 1.19-.802 2.276-1.915 3.59-3.25.601-.638 1.044-1.245 1.76-1.861.162-.14.409-.328.59-.473 1.278-1.018 3.057-.912 3.974.238.917 1.15.622 2.908-.655 3.928-.18.145-.416.346-.588.473-.758.56-1.456.846-2.212 1.29-1.593.984-2.913 1.8-3.961 2.784-.494.53-.457 1.03-.5 1.508-.148.136-.67.598-.946.848a34.478 34.478 0 0 1 4.99 11.537 34.398 34.398 0 0 1 .56 12.435l1.073.313c.194.274.592.94 1.15 1.156 1.372.431 2.914.59 4.776.785.875.073 1.628.03 2.555.205.222.042.545.13.773.182 1.57.379 2.578 1.822 2.254 3.244-.324 1.422-1.857 2.286-3.437 1.946l-.04-.006c-.016-.004-.033-.012-.05-.016-.221-.048-.497-.098-.69-.148-.91-.245-1.57-.61-2.388-.922-1.763-.632-3.224-1.16-4.647-1.366-.72-.058-1.09.287-1.49.551a39.835 39.835 0 0 0-1.139-.199c-2.552 8.02-7.985 14.966-15.353 19.317.127.306.342.958.443 1.074-.17.449-.421.88-.205 1.572.517 1.34 1.354 2.652 2.363 4.229.488.728.988 1.288 1.428 2.122.105.2.244.507.346.717.685 1.465.183 3.151-1.131 3.785-1.326.639-2.974-.037-3.684-1.51-.1-.208-.244-.485-.33-.683-.377-.864-.507-1.604-.773-2.44-.604-1.772-1.102-3.24-1.827-4.48-.406-.6-.903-.676-1.359-.824-.085-.146-.4-.724-.57-1.024a34.56 34.56 0 0 1-4.57 1.377 34.413 34.413 0 0 1-20.01-1.44l-.604 1.09c-.449.12-.882.244-1.148.561-.97 1.157-1.356 3.016-2.061 4.786-.265.836-.393 1.577-.77 2.441-.086.196-.229.468-.33.676v.008l-.006.006c-.71 1.468-2.352 2.139-3.675 1.502-1.315-.633-1.818-2.32-1.133-3.785.102-.211.236-.517.342-.717.44-.834.94-1.398 1.427-2.127 1.008-1.578 1.895-2.994 2.413-4.334.13-.446-.063-1.057-.237-1.508l.483-1.159c-7.09-4.2-12.688-10.897-15.36-19.181l-1.162.199c-.31-.174-.937-.586-1.531-.539-1.422.206-2.88.733-4.643 1.365-.82.314-1.48.672-2.39.916-.193.052-.47.105-.69.154-.017.004-.034.014-.05.018l-.04.004c-1.58.341-3.112-.523-3.437-1.945-.325-1.422.684-2.865 2.254-3.245l.039-.011.021-.006c.224-.052.51-.125.713-.164.927-.175 1.68-.132 2.555-.205 1.862-.195 3.405-.354 4.775-.785.434-.18.85-.775 1.145-1.155l1.115-.326c-1.25-8.655.864-17.15 5.434-24.027l-.852-.762c-.055-.333-.127-1.101-.537-1.537-1.047-.983-2.366-1.8-3.959-2.783-.756-.445-1.449-.733-2.209-1.293-.16-.12-.376-.3-.55-.444l-.042-.027c-1.278-1.019-1.571-2.778-.654-3.928.516-.647 1.304-.967 2.123-.94a3.168 3.168 0 0 1 1.854.702c.182.143.431.333.593.473.715.614 1.15 1.221 1.752 1.859 1.314 1.334 2.4 2.442 3.592 3.244.626.364 1.107.218 1.582.154.153.113.667.483.961.684a34.262 34.262 0 0 1 17.404-9.943 34.663 34.663 0 0 1 4.815-.74l.062-1.128c.355-.344.753-.837.866-1.377.116-1.43-.073-2.974-.297-4.832-.124-.869-.329-1.588-.364-2.53-.007-.194.004-.462.006-.684 0-.025-.006-.05-.006-.075 0-1.634 1.193-2.959 2.663-2.959zm-3.334 20.66a28.076 28.076 0 0 0-2.84.489 27.438 27.438 0 0 0-13.215 7.201l11.457 8.121.021-.011a2.334 2.334 0 0 0 1.383.449 2.348 2.348 0 0 0 2.346-2.248l.057-.028zm6.675 0 .791 13.95.012.006a2.35 2.35 0 0 0 3.733 1.793l.04.017 11.383-8.07a27.668 27.668 0 0 0-15.959-7.695ZM40.452 51.73a27.432 27.432 0 0 0-3.892 17.365l13.408-3.87.012-.046a2.348 2.348 0 0 0 1.217-.803 2.345 2.345 0 0 0-.295-3.232l.01-.057zm47.014.008-10.402 9.308.006.03a2.329 2.329 0 0 0-.746 1.246 2.35 2.35 0 0 0 1.668 2.789l.011.056L91.48 69.05a27.703 27.703 0 0 0-.58-8.931 27.774 27.774 0 0 0-3.434-8.381ZM61.853 61.81l-2.67 3.324.957 4.153 3.857 1.857 3.848-1.85.957-4.154-2.664-3.33zm13.736 11.395a2.333 2.333 0 0 0-.898.232 2.351 2.351 0 0 0-1.139 3.045l-.017.023L78.92 89.51a27.466 27.466 0 0 0 11.102-13.95l-13.871-2.344-.021.028a2.276 2.276 0 0 0-.542-.04zm-23.293.056a2.378 2.378 0 0 0-.46.04l-.024-.028-13.75 2.332a27.58 27.58 0 0 0 11.07 13.854l5.326-12.873-.039-.053a2.326 2.326 0 0 0 .131-1.446 2.349 2.349 0 0 0-2.254-1.826zm11.616 5.64a2.351 2.351 0 0 0-1.987 1.241h-.012l-6.761 12.225a27.542 27.542 0 0 0 15.031.773 28.056 28.056 0 0 0 2.71-.756l-6.78-12.248h-.051a2.337 2.337 0 0 0-1.053-1.002 2.32 2.32 0 0 0-1.097-.232z"]],
  googlecloud: ["#557ebf", ["M80.6 40.3h.4l-.2-.2 14-14v-.3c-11.8-10.4-28.1-14-43.2-9.5C36.5 20.8 24.9 32.8 20.7 48c.2-.1.5-.2.8-.2 5.2-3.4 11.4-5.4 17.9-5.4 2.2 0 4.3.2 6.4.6.1-.1.2-.1.3-.1 9-9.9 24.2-11.1 34.6-2.6h-.1z", "M108.1 47.8c-2.3-8.5-7.1-16.2-13.8-22.1L80 39.9c6 4.9 9.5 12.3 9.3 20v2.5c16.9 0 16.9 25.2 0 25.2H63.9v20h-.1l.1.2h25.4c14.6.1 27.5-9.3 31.8-23.1 4.3-13.8-1-28.8-13-36.9z", "M39 107.9h26.3V87.7H39c-1.9 0-3.7-.4-5.4-1.1l-15.2 14.6v.2c6 4.3 13.2 6.6 20.7 6.6z", "M40.2 41.9c-14.9.1-28.1 9.3-32.9 22.8-4.8 13.6 0 28.5 11.8 37.3l15.6-14.9c-8.6-3.7-10.6-14.5-4-20.8 6.6-6.4 17.8-4.4 21.7 3.8L68 55.2C61.4 46.9 51.1 42 40.2 42.1z"]],
  amazonwebservices: ["#f90", ["M108.59 26.148c-1.852 0-3.622.211-5.305.715-1.684.504-3.117 1.223-4.379 2.188a10.829 10.829 0 0 0-3.031 3.453c-.757 1.348-1.137 2.906-1.137 4.676 0 2.187.716 4.25 2.106 6.105 1.386 1.895 3.66 3.324 6.734 4.293l6.106 1.895c2.062.675 3.496 1.391 4.254 2.191.757.801 1.136 1.765 1.136 2.945 0 1.726-.758 3.074-2.191 4-1.43.925-3.492 1.391-6.145 1.391-1.687 0-3.328-.168-5.011-.504a23.102 23.102 0 0 1-4.633-1.476c-.421-.168-.801-.336-1.051-.418a2.357 2.357 0 0 0-.758-.13c-.634 0-.969.423-.969 1.305v2.149a2.919 2.919 0 0 0 .254 1.18c.168.38.629.8 1.305 1.18 1.094.628 2.734 1.179 4.84 1.683 2.105.504 4.297.758 6.484.758 2.15 0 4.129-.297 6.024-.883 1.808-.551 3.367-1.309 4.672-2.36 1.304-1.01 2.316-2.273 3.074-3.707.714-1.429 1.094-3.07 1.094-4.882 0-2.188-.633-4.168-1.938-5.895-1.304-1.727-3.491-3.074-6.523-4.043l-5.98-1.895c-2.23-.713-3.79-1.516-4.634-2.316-.84-.797-1.261-1.808-1.261-2.988 0-1.726.671-2.95 1.98-3.746 1.305-.801 3.199-1.18 5.598-1.18 2.988 0 5.683.547 8.086 1.64.714.337 1.261.508 1.597.508.633 0 .969-.463.969-1.347v-1.98c0-.59-.125-1.051-.379-1.391-.25-.378-.672-.715-1.262-1.051-.422-.254-1.011-.504-1.77-.758a32.528 32.528 0 0 0-2.398-.676c-.886-.168-1.769-.336-2.738-.46a21.347 21.347 0 0 0-2.82-.169zm-86.822.082c-2.316 0-4.508.254-6.57.801-2.063.505-3.831 1.137-5.303 1.895-.59.297-.97.59-1.18.883-.211.296-.293.8-.293 1.476v2.063c0 .882.293 1.304.883 1.304.168 0 .378-.043.674-.125.293-.086.796-.254 1.472-.547a33.416 33.416 0 0 1 4.547-1.433A19.176 19.176 0 0 1 20.547 32c3.242 0 5.513.633 6.863 1.938 1.304 1.303 1.98 3.534 1.98 6.734v3.074c-1.683-.379-3.283-.715-4.843-.926-1.558-.21-3.031-.336-4.461-.336-4.34 0-7.75 1.094-10.316 3.286-2.571 2.187-3.832 5.093-3.832 8.671 0 3.368 1.05 6.063 3.113 8.086 2.066 2.02 4.887 3.032 8.422 3.032 4.97 0 9.097-1.938 12.379-5.813a34.153 34.153 0 0 0 1.304 2.484 13.28 13.28 0 0 0 1.516 1.98c.422.38.844.59 1.266.59.334 0 .714-.128 1.093-.378l2.653-1.77c.546-.42.8-.843.8-1.261a1.86 1.86 0 0 0-.293-.97 22.469 22.469 0 0 1-1.347-3.03c-.297-.925-.465-2.19-.465-3.75h-.086V40c0-4.633-1.176-8.086-3.492-10.36-2.36-2.273-6.025-3.41-11.033-3.41zm19.58 1.012c-.676 0-1.012.379-1.012 1.051 0 .297.129.844.379 1.687l9.894 32.547c.254.8.547 1.387.887 1.641.336.297.84.422 1.598.422h3.62c.759 0 1.347-.125 1.684-.422.34-.293.591-.84.801-1.684l6.485-27.117 6.527 27.16c.168.84.46 1.387.8 1.684.337.292.883.422 1.684.422h3.621c.715 0 1.262-.167 1.598-.422.34-.253.633-.8.887-1.64L90.949 30.02c.168-.46.25-.797.293-1.051.043-.254.086-.466.086-.676 0-.715-.379-1.05-1.055-1.05H86.36c-.757 0-1.308.166-1.644.421-.293.25-.59.8-.84 1.64L76.59 57.517l-6.653-28.211c-.166-.8-.464-1.39-.8-1.64-.336-.298-.884-.423-1.684-.423h-3.367c-.758 0-1.348.167-1.688.422-.335.25-.588.8-.796 1.64l-6.57 27.876-7.075-27.875c-.25-.8-.504-1.39-.84-1.64-.297-.298-.844-.423-1.644-.423h-4.125zM21.64 47.496a31.816 31.816 0 0 1 3.96.25 34.401 34.401 0 0 1 3.872.719v1.765c0 1.435-.168 2.653-.422 3.665-.25 1.01-.758 1.895-1.43 2.695-1.137 1.262-2.484 2.187-4 2.695-1.516.504-2.949.758-4.336.758-1.937 0-3.41-.508-4.422-1.559-1.054-1.01-1.558-2.484-1.558-4.464 0-2.106.675-3.704 2.062-4.84 1.391-1.137 3.454-1.684 6.274-1.684zM118 73.348c-4.432.063-9.664 1.052-13.621 3.832-1.223.883-1.012 2.062.336 1.894 4.508-.547 14.44-1.726 16.21.547 1.77 2.23-1.976 11.62-3.663 15.79-.504 1.26.59 1.769 1.726.8 7.41-6.231 9.348-19.242 7.832-21.137-.757-.925-4.388-1.79-8.82-1.726zM1.63 75.859c-.926.116-1.347 1.236-.368 2.121 16.508 14.902 38.359 23.872 62.613 23.872 17.305 0 37.43-5.43 51.281-15.66 2.273-1.689.298-4.254-2.02-3.204-15.533 6.57-32.421 9.77-47.788 9.77-22.778 0-44.8-6.273-62.653-16.633-.39-.231-.755-.304-1.064-.266z"]],
  linux: [null, ["M113.823 104.595c-1.795-1.478-3.629-2.921-5.308-4.525-1.87-1.785-3.045-3.944-2.789-6.678.147-1.573-.216-2.926-2.113-3.452.446-1.154.864-1.928 1.033-2.753.188-.92.178-1.887.204-2.834.264-9.96-3.334-18.691-8.663-26.835-2.454-3.748-5.017-7.429-7.633-11.066-4.092-5.688-5.559-12.078-5.633-18.981a47.564 47.564 0 00-1.081-9.475C80.527 11.956 77.291 7.233 71.422 4.7c-4.497-1.942-9.152-2.327-13.901-1.084-6.901 1.805-11.074 6.934-10.996 14.088.074 6.885.417 13.779.922 20.648.288 3.893-.312 7.252-2.895 10.34-2.484 2.969-4.706 6.172-6.858 9.397-1.229 1.844-2.317 3.853-3.077 5.931-2.07 5.663-3.973 11.373-7.276 16.5-1.224 1.9-1.363 4.026-.494 6.199.225.563.363 1.429.089 1.882-2.354 3.907-5.011 7.345-10.066 8.095-3.976.591-4.172 1.314-4.051 5.413.1 3.337.061 6.705-.28 10.021-.363 3.555.008 4.521 3.442 5.373 7.924 1.968 15.913 3.647 23.492 6.854 3.227 1.365 6.465.891 9.064-1.763 2.713-2.771 6.141-3.855 9.844-3.859 6.285-.005 12.572.298 18.86.369 1.702.02 2.679.653 3.364 2.199.84 1.893 2.26 3.284 4.445 3.526 4.193.462 8.013-.16 11.19-3.359 3.918-3.948 8.436-7.066 13.615-9.227 1.482-.619 2.878-1.592 4.103-2.648 2.231-1.922 2.113-3.146-.135-5zM62.426 24.12c.758-2.601 2.537-4.289 5.243-4.801 2.276-.43 4.203.688 5.639 3.246 1.546 2.758 2.054 5.64.734 8.658-1.083 2.474-1.591 2.707-4.123 1.868-.474-.157-.937-.343-1.777-.652.708-.594 1.154-1.035 1.664-1.382 1.134-.772 1.452-1.858 1.346-3.148-.139-1.694-1.471-3.194-2.837-3.175-1.225.017-2.262 1.167-2.4 2.915-.086 1.089.095 2.199.173 3.589-3.446-1.023-4.711-3.525-3.662-7.118zm-12.75-2.251c1.274-1.928 3.197-2.314 5.101-1.024 2.029 1.376 3.547 5.256 2.763 7.576-.285.844-1.127 1.5-1.716 2.241l-.604-.374c-.23-1.253-.276-2.585-.757-3.733-.304-.728-1.257-1.184-1.919-1.762-.622.739-1.693 1.443-1.757 2.228-.088 1.084.477 2.28.969 3.331.311.661 1.001 1.145 1.713 1.916l-1.922 1.51c-3.018-2.7-3.915-8.82-1.871-11.909zM87.34 86.075c-.203 2.604-.5 2.713-3.118 3.098-1.859.272-2.359.756-2.453 2.964a101.744 101.744 0 00-.012 7.753c.061 1.77-.537 3.158-1.755 4.393-6.764 6.856-14.845 10.105-24.512 8.926-4.17-.509-6.896-3.047-9.097-6.639.98-.363 1.705-.607 2.412-.894 3.122-1.27 3.706-3.955 1.213-6.277-1.884-1.757-3.986-3.283-6.007-4.892-1.954-1.555-3.934-3.078-5.891-4.629-1.668-1.323-2.305-3.028-2.345-5.188-.094-5.182.972-10.03 3.138-14.747 1.932-4.209 3.429-8.617 5.239-12.885.935-2.202 1.906-4.455 3.278-6.388 1.319-1.854 2.134-3.669 1.988-5.94-.084-1.276-.016-2.562-.016-3.843l.707-.352c1.141.985 2.302 1.949 3.423 2.959 4.045 3.646 7.892 3.813 12.319.67 1.888-1.341 3.93-2.47 5.927-3.652.497-.294 1.092-.423 1.934-.738 2.151 5.066 4.262 10.033 6.375 15 1.072 2.524 1.932 5.167 3.264 7.547 2.671 4.775 4.092 9.813 4.07 15.272-.012 2.83.137 5.67-.081 8.482z"], "evenodd"],
  windows11: ["#0078d4", ["M67.328 67.331h60.669V128H67.328zm-67.325 0h60.669V128H.003zM67.328 0h60.669v60.669H67.328zM.003 0h60.669v60.669H.003z"]],
  azure: ["#0089D6", ["M43.983 4.653a5.911 5.911 0 015.6 4.022l35.91 106.396a5.911 5.911 0 01-5.603 7.802h41.38a5.917 5.917 0 004.8-2.465 5.909 5.909 0 00.798-5.34L90.961 8.672a5.91 5.91 0 00-5.602-4.022zm-1.336.478a5.92 5.92 0 00-5.61 4.029L1.132 115.55a5.91 5.91 0 005.6 7.8h28.893c1.239 0 2.446-.41 3.452-1.113a5.923 5.923 0 002.157-2.916l7.019-20.71-13.411-12.857c-.246-.273-1.353-2.274-.369-4.002 1.108-1.659 2.955-1.659 2.955-1.659h17.285l9.074-26.145L48.274 8.321c-.042-.205-.914-1.365-2.281-2.28-1.37-.915-3.345-.909-3.345-.909zm-4.88 75.74a2.724 2.724 0 00-1.86 4.718l37.83 35.31c1.101 1.03 2.502 1.631 4.007 1.631 0 0 1.282.068 2.055-.033 1.817-.273 3.525-1.768 4.09-2.39 1.457-1.939.794-4.95.794-4.95l-11.45-34.28z"]],
};
export const ico = (name) => {
  const t = document.createElement("template");
  const tech = TECH_ICONS[name];
  t.innerHTML = tech
    ? `<svg class="ico tech${tech[0] ? " tech-color" : ""}" viewBox="-12 -12 152 152" aria-hidden="true" data-tech="${name}"${tech[0] ? ` style="--tech:${tech[0]}"` : ""}>${tech[1].map((d) => `<path d="${d}" fill="currentColor"${tech[2] ? ` fill-rule="${tech[2]}"` : ""}/>`).join("")}</svg>`
    : `<svg class="ico" viewBox="0 0 24 24" aria-hidden="true"><path d="${ICONS[name]}" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/></svg>`;
  return t.content.firstChild;
};
export const setLabel = (el, name, text) => el.replaceChildren(ico(name), text);
export const ib = (props, name, ...kids) => h("button", props, ico(name), ...kids);

// keepFocus runs build, which rebuilds what is in box, without losing the
// keyboard's place: the control focused in box before is focused again in
// the new content, found by keyOf(el), a key that stays the same across
// redraws (a card's data-id and the control's name). One that is gone
// focuses fallback(key), if given. One that comes back disabled (its request
// in flight) gets the focus back on a later rebuild, once it is enabled,
// if focus hasn't gone elsewhere meanwhile.
const FOCUSABLE = "button, a[href], input, select, textarea, summary, [tabindex]";
const focusWanted = new WeakMap(); // box → { key, at }
export function keepFocus(box, keyOf, build, fallback = null) {
  const a = document.activeElement;
  let key = null;
  if (a && a !== box && box.contains(a)) key = keyOf(a);
  else if (!a || a === document.body) {
    const w = focusWanted.get(box);
    if (w && Date.now() - w.at < 30000) key = w.key;
  }
  focusWanted.delete(box);
  build();
  if (key == null || !box.isConnected || !box.getClientRects().length) return;
  const now = document.activeElement;
  if (now && now !== document.body && !box.contains(now)) return; // build moved it on purpose
  const el = [...box.querySelectorAll(FOCUSABLE)].find((e) => keyOf(e) === key) || fallback?.(key);
  if (!el) return;
  if (el.disabled || el.getAttribute("aria-disabled") === "true") focusWanted.set(box, { key, at: Date.now() });
  else el.focus({ preventScroll: true });
}

// focusName names a control for keepFocus within its card or bar: its
// data-focus, else its tag and first class, and its label for a plain one.
export const focusName = (el) => el.dataset?.focus
  || `${el.tagName}.${el.classList[0] || ""}${el.classList.length ? "" : `:${el.getAttribute("aria-label") || el.textContent.trim()}`}`;

// ---- profile pictures (here, not in avatar.js, so planning.html has them)
// A user's avatar is their picture's version (0 or missing: none). Its URL
// carries the version, so the browser may keep it for good.
export const avatarURL = (u) => u?.avatar ? `/api/users/${u.id}/avatar?v=${u.avatar}` : "";

// fillAvatar shows u's picture in el, or their initial when they have none
// (or it doesn't load). letters(u) gives other text than the initial.
export function fillAvatar(el, u, { letters = (u) => [...(u?.username || "?")][0].toUpperCase() } = {}) {
  const initial = () => el.replaceChildren(letters(u));
  const url = avatarURL(u);
  if (!url) { initial(); return el; }
  const img = h("img", { src: url, alt: "", decoding: "async", draggable: false });
  img.addEventListener("error", () => { if (img.parentNode === el) initial(); }, { once: true });
  el.replaceChildren(img);
  return el;
}

// ---- project icons
// fillProjectIcon shows project p's icon in el, its image at src, or its
// initial on its colour when it has none or the image doesn't load (an
// upload since deleted).
export function fillProjectIcon(el, p, src) {
  el.style.setProperty("--project", p.color || "");
  const initial = () => el.replaceChildren([...(p.name || "")][0]?.toUpperCase() || "?");
  if (!src) { initial(); return el; }
  const img = h("img", { src, alt: "" });
  img.addEventListener("error", () => { if (img.parentNode === el) initial(); }, { once: true });
  el.replaceChildren(img);
  return el;
}

// projectIconEl is a new project icon, as the sidebar shows it (style.css:
// .side-project-icon); cls adds classes.
export const projectIconEl = (p, src, cls = "") =>
  fillProjectIcon(h("span", { class: `side-project-icon${cls ? ` ${cls}` : ""}`, "aria-hidden": "true" }), p, src);

// nameHue is a name's colour, as a hue: the same every time, on every
// computer, and different names mostly far apart (goals, tags, faces).
export function nameHue(name) {
  let x = 2166136261; // FNV-1a
  for (let i = 0; i < name.length; i++) x = Math.imul(x ^ name.charCodeAt(i), 16777619);
  return (x >>> 0) % 360;
}

// avatar is a small round picture (or initial) of u.
export const avatar = (u, cls = "") => fillAvatar(h("span", { class: `avatar${cls ? ` ${cls}` : ""}`, "aria-hidden": "true" }), u);

// setModelField selects a model in a form's model select (a task's, a
// scan's): Default, Opus, Sonnet or Haiku, adding an option for a model id
// that isn't one of them (set through the API, MCP or a scan template).
export function setModelField(f, m) {
  const sel = f.model;
  $$("option[data-custom]", sel).forEach((o) => o.remove());
  if (m && ![...sel.options].some((o) => o.value === m)) sel.append(h("option", { value: m, "data-custom": "" }, m));
  sel.value = m;
}
// setProjectField picks value in a task form's project select. When it isn't
// one of the options (a draft's project that is gone), the select asks for
// one instead: nothing is picked until the person does.
export function setProjectField(sel, value) {
  sel.querySelector("option[data-ask]")?.remove();
  const known = !!value && [...sel.options].some((o) => o.value === value);
  if (!known) sel.prepend(h("option", { value: "", disabled: true, "data-ask": "" }, "Pick a project…"));
  sel.value = known ? value : "";
}
// resizeHandle makes handle (a focusable role="separator") resize panel: drag
// it, press the arrow keys (Shift for bigger steps) or double-click to reset.
// edge is the side of panel the handle sits on, "left" or "right". apply(w,
// save) sets the width, null for the default, and saves it when save is true;
// w is already rounded and kept within min and max. The returned function
// sets the width the same way, so callers can restore a saved one.
// max may be a function, for a limit that follows the window. centred is for
// a panel centred on the page, which grows on both sides: the width changes
// by twice the pointer's travel, so the dragged edge stays under the pointer.
export function resizeHandle(handle, panel, { edge, min, max = Infinity, centred = false, apply }) {
  const hi = () => Math.max(min, typeof max === "function" ? max() : max);
  handle.setAttribute("aria-valuemin", min);
  // A screen reader hears where the separator is: the panel's width.
  const value = () => {
    const w = Math.round(panel.getBoundingClientRect().width);
    if (w) handle.setAttribute("aria-valuenow", w);
    const top = hi();
    if (top < Infinity) handle.setAttribute("aria-valuemax", Math.round(top));
  };
  const set = (w, save = true) => {
    apply(w == null ? null : Math.min(hi(), Math.max(min, Math.round(w))), save);
    value();
  };
  const width = () => panel.getBoundingClientRect().width;
  handle.addEventListener("pointerdown", (e) => {
    if (e.button !== 0) return;
    e.preventDefault();
    handle.setPointerCapture(e.pointerId);
    handle.classList.add("dragging");
    const r = panel.getBoundingClientRect(), x0 = e.clientX;
    // Centred: both edges move by the pointer's travel, so the grabbed edge stays under it.
    const from = (x) => centred ? r.width + 2 * (edge === "left" ? x0 - x : x - x0) : edge === "left" ? r.right - x : x - r.left;
    const move = (ev) => set(from(ev.clientX), false);
    const up = () => {
      handle.removeEventListener("pointermove", move);
      handle.classList.remove("dragging");
      set(width());
    };
    handle.addEventListener("pointermove", move);
    handle.addEventListener("pointerup", up, { once: true });
    handle.addEventListener("pointercancel", up, { once: true });
  });
  handle.addEventListener("dblclick", () => set(null));
  handle.addEventListener("focus", value);
  const grow = edge === "left" ? "ArrowLeft" : "ArrowRight", shrink = edge === "left" ? "ArrowRight" : "ArrowLeft";
  handle.addEventListener("keydown", (e) => {
    const step = e.shiftKey ? 64 : 16;
    const d = e.key === grow ? step : e.key === shrink ? -step : 0;
    if (!d) return;
    e.preventDefault();
    e.stopPropagation();
    set(width() + (centred ? 2 * d : d)); // a centred panel's edge moves by the step
  });
  return set;
}

for (const el of $$("[data-icon]")) el.prepend(ico(el.dataset.icon));
