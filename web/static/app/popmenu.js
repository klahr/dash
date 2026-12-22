import { $$, h, ico, rovingKey } from "./dom.js";
import { attempt } from "./dialogs.js";

// ------------------------------------------------------------------ pop-up menu
// Its own module, with no imports from the app, so planning.html (app/planning.js)
// can use it too.

// popMenu drops a menu down from anchor (a button), looking like the project
// menu (.foot-menu-list). groups are lists of choices, separated by a line
// (empty ones are skipped); a group with a heading property shows it above
// its choices. A choice is [icon, label, fn] or
// [icon, label, fn, { disabled, note, danger, title, keys, tone, checked, box, keep }]: icon is an
// icon's name or an element; checked makes it a menuitemcheckbox, ticked or not (box: a
// checkbox before it, ticked or empty, instead of a check mark after it); a disabled one shows why
// (note, or title as its tooltip); keys is its keyboard shortcut, shown at the end;
// tone ("running", "ok" or "bad") colors its icon and note with how it last went;
// keep runs fn with the menu left open, to pick more than one (filters): groups
// is then a function, called again after fn to show the choices as they are now.
// Arrow keys move, Enter picks, Esc or a click outside closes it and
// focus returns to anchor. Resolves once the picked choice has run.
let popOpen = null; // the open menu's close function

// closePopMenu closes the open menu, if there is one, without moving the focus:
// for something that opens over it (the command palette), which its key
// handler on document would otherwise keep the keys from.
export function closePopMenu() {
  popOpen?.(false);
}

export function popMenu(anchor, groups, { heading = "" } = {}) {
  const wasOpen = popOpen?.anchor === anchor;
  popOpen?.(false);
  if (wasOpen) return Promise.resolve(); // a second click on the button closes it
  const groupsNow = () => (typeof groups === "function" ? groups() : groups).filter((g) => g?.length);
  if (!groupsNow().length) return Promise.resolve();
  let picked = null, done, quiet = false;
  const rows = () => groupsNow().flatMap((g, i) => [
    i ? h("hr", { class: "menu-sep", role: "separator" }) : null,
    g.heading ? h("div", { class: "pop-menu-head", role: "presentation" }, g.heading) : null,
    ...g.map(([icon, label, fn, { disabled = false, note = "", danger = false, title = "", keys = "", tone = "", checked, box = false, keep = false } = {}]) => h("button", {
      type: "button", role: checked === undefined ? "menuitem" : "menuitemcheckbox", "aria-checked": checked === undefined ? null : String(!!checked),
      class: [danger && "danger", tone && `tone-${tone}`].filter(Boolean).join(" ") || null,
      disabled, title: title || note || null, tabindex: -1,
      onclick: keep ? (e) => pickKept(fn, e.currentTarget) : () => { picked = fn; close(true); },
    }, box ? h("span", { class: `menu-box${checked ? " on" : ""}`, "aria-hidden": "true" }, checked ? ico("check") : null) : null,
    typeof icon === "string" ? ico(icon) : icon, h("span", { class: "menu-label" }, label), note ? h("em", { class: "menu-note" }, note) : null,
    checked && !box ? ico("check") : null,
    keys ? h("kbd", { class: "menu-key", "aria-hidden": "true" }, keys) : null)),
  ]);
  const el = h("div", { class: "foot-menu-list pop-menu", role: "menu", popover: "manual", "aria-label": heading || anchor.getAttribute("aria-label") || "Actions" },
    heading ? h("div", { class: "pop-menu-head", "aria-hidden": "true" }, heading) : null, ...rows());
  // pickKept runs a keep choice and shows the choices again, the focus on the
  // same row. What fn redraws behind the menu may scroll the page: that doesn't close it.
  async function pickKept(fn, row) {
    const at = items().indexOf(row);
    quiet = true;
    try {
      await attempt(fn)();
      if (popOpen !== close) return;
      const head = heading ? el.firstElementChild : null;
      el.replaceChildren(...[head, ...rows()].filter(Boolean));
      const list = items();
      list[Math.min(Math.max(at, 0), list.length - 1)]?.focus();
    } finally {
      requestAnimationFrame(() => requestAnimationFrame(() => { quiet = false; }));
    }
  }
  const items = () => $$("button:not(:disabled)", el);
  const onKey = (e) => {
    e.stopPropagation(); // no app shortcuts while it's open (Enter and Space still pick the focused row)
    if (e.key === "Escape") { e.preventDefault(); e.stopPropagation(); close(true); return; }
    if (e.key === "Tab") { e.preventDefault(); close(true); return; }
    if (!LIST_KEYS.includes(e.key)) return;
    e.preventDefault();
    listKey(e.key, items())?.focus();
  };
  const onDown = (e) => { if (!el.contains(e.target) && !anchor.contains(e.target)) close(true); };
  // Only a scroll that moves anchor closes the menu: not a chat or a log that
  // follows its own output. The boxes around anchor are noted now, as a live
  // update may replace anchor itself while the menu is open.
  const around = new Set();
  for (let n = anchor; n; n = n.parentNode) around.add(n);
  const onScroll = (e) => { if (!quiet && around.has(e.target)) close(false); };
  const onResize = () => close(false);
  function close(refocus) {
    if (popOpen !== close) return;
    popOpen = null;
    document.removeEventListener("keydown", onKey, true);
    document.removeEventListener("pointerdown", onDown, true);
    document.removeEventListener("scroll", onScroll, true);
    window.removeEventListener("resize", onResize);
    anchor.setAttribute("aria-expanded", "false");
    el.remove();
    if (refocus && anchor.isConnected) anchor.focus();
    done();
  }
  close.anchor = anchor;
  popOpen = close;
  // Inside the anchor's modal dialog, if it is in one: everything outside an
  // open modal is inert, so a menu in <body> would let clicks through to the sheet.
  const modal = anchor.closest("dialog");
  (modal?.matches(":modal") ? modal : document.body).append(el);
  el.showPopover?.(); // the top layer: above the task sheet, the preview and open dialogs
  // Under the button, right-aligned to it; above it when there's more room there.
  // A button near the left edge (a filter on a phone) would push a wider menu off
  // the screen: it then moves right, to keep its left side on the screen.
  const r = anchor.getBoundingClientRect(), vh = window.innerHeight, vw = document.documentElement.clientWidth, gap = 4, edge = 8;
  const below = vh - r.bottom - gap - edge, above = r.top - gap - edge;
  const up = el.offsetHeight > below && above > below;
  el.style.maxHeight = `${Math.max(120, up ? above : below)}px`;
  el.style.right = `${edge}px`; // measured with the whole width to grow into
  el.style.right = `${Math.max(edge, Math.min(vw - r.right, vw - edge - el.offsetWidth))}px`;
  if (up) el.style.bottom = `${vh - r.top + gap}px`; else el.style.top = `${r.bottom + gap}px`;
  anchor.setAttribute("aria-expanded", "true");
  document.addEventListener("keydown", onKey, true);
  document.addEventListener("pointerdown", onDown, true);
  document.addEventListener("scroll", onScroll, true);
  window.addEventListener("resize", onResize);
  items()[0]?.focus();
  // Run the choice only after the menu closed: it may open another (a submenu).
  return new Promise((r) => { done = r; }).then(() => picked && attempt(picked)());
}

// listKey is the row a key moves to in a vertical list (a menu's rows): Up
// and Down to the next one, wrapping at the ends, Home and End to the first and
// last. With nothing in list focused, Down and Home go to the first, Up and End
// to the last. It returns null for any other key or an empty list.
const LIST_KEYS = ["ArrowDown", "ArrowUp", "Home", "End"];
function listKey(key, list) {
  if (!LIST_KEYS.includes(key) || !list.length) return null;
  if (!list.includes(document.activeElement)) return list[key === "ArrowUp" || key === "End" ? list.length - 1 : 0];
  return rovingKey({ key, preventDefault() {} }, list, { vertical: true });
}

// dropdownList wires the keys and the outside click of a list that drops down
// from button and stays in the page (panel, shown and hidden by close and its
// caller), unlike popMenu's. Up and Down (and j and k) move along items(),
// wrapping at the ends, Home and End to the first and last; in a text field
// among them (a search box) only Up and Down move. A click outside panel and
// button closes it; a key in closeKeys (Esc) closes it and puts the focus back
// on button. keys maps other keys to a handler, which returns false to leave
// the key alone. Keys held with Alt, Ctrl or Meta are left alone.
export function dropdownList({ panel, button, close, items = () => $$("button", panel), closeKeys = ["Escape"], keys = {} }) {
  document.addEventListener("click", (e) => {
    if (!panel.hidden && !panel.contains(e.target) && !button.contains(e.target)) close();
  });
  const move = (e) => {
    const typing = e.target.matches("input, textarea");
    const key = typing ? e.key : ({ j: "ArrowDown", k: "ArrowUp" }[e.key] || e.key);
    if (!(typing ? ["ArrowDown", "ArrowUp"] : LIST_KEYS).includes(key)) return false;
    listKey(key, items())?.focus();
    return true;
  };
  panel.addEventListener("keydown", (e) => {
    if (e.altKey || e.ctrlKey || e.metaKey) return;
    if (closeKeys.includes(e.key)) { close(); button.focus(); }
    else if (keys[e.key] ? keys[e.key](e) === false : !move(e)) return;
    e.preventDefault(); e.stopPropagation();
  });
}
