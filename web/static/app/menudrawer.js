// The sidebar (desktop) and the menu drawer (phone), shared by the app
// (app/projects.js) and the planners' page (planning-page.js). The top bar's
// menu button (#menu-open) collapses the sidebar to its icons on desktop and
// opens the drawer (#menu) on a phone, where the drawer is modal.
import { $ } from "./dom.js";
import * as store from "./store.js";
import { desktop } from "./viewport.js";

let opts = { background: () => [], keepInert: () => false, onSync: () => {}, onMenu: () => {} };

export const menuOpen = () => $(".app").classList.contains("menu-open");
export const sideCollapsed = () => $(".app").classList.contains("side-collapsed");

// initMenuDrawer sets up the page's drawer and restores the collapsed sidebar.
//   background: the elements behind the open drawer's scrim, made inert while it is open.
//   keepInert(el): true for one of those that must stay inert when the drawer closes.
//   onSync(): after the menu button's label and state are updated.
//   onMenu(open): when the drawer is opened or closed.
export function initMenuDrawer(o) {
  opts = { ...opts, ...o };
  $(".app").classList.toggle("side-collapsed", store.flag("dash.sideCollapsed"));
  syncMenuBtn();
}

function syncMenuBtn() {
  const btn = $("#menu-open");
  const label = !desktop.matches ? "Menu" : sideCollapsed() ? "Expand sidebar" : "Collapse sidebar";
  btn.setAttribute("aria-expanded", String(desktop.matches ? !sideCollapsed() : menuOpen()));
  btn.setAttribute("aria-label", label);
  btn.title = desktop.matches ? `${label} ([)` : "";
  opts.onSync();
}

export function setSideCollapsed(on) {
  $(".app").classList.toggle("side-collapsed", on);
  store.setFlag("dash.sideCollapsed", on);
  syncMenuBtn();
}

// wireFootMenu makes a <details class="foot-menu"> close on picking an item,
// a click outside it or Esc (which returns focus to its summary).
export function wireFootMenu(menu) {
  menu.querySelector(".foot-menu-list").addEventListener("click", () => { menu.open = false; });
  document.addEventListener("click", (e) => { if (!menu.contains(e.target)) menu.open = false; });
  menu.addEventListener("keydown", (e) => {
    if (e.key !== "Escape" || !menu.open) return;
    e.stopPropagation(); menu.open = false; menu.querySelector("summary").focus();
  });
}

let menuClosing = 0;
export function setMenu(open) {
  open = open && !desktop.matches;
  const wasOpen = menuOpen();
  const menu = $("#menu"), app = $(".app");
  app.classList.toggle("menu-open", open);
  if (open !== wasOpen) {
    // style.css: the drawer slides out only while this class is on.
    clearTimeout(menuClosing);
    app.classList.toggle("menu-closing", !open);
    if (!open) menuClosing = setTimeout(() => app.classList.remove("menu-closing"), 300);
  }
  $("#menu-scrim").hidden = !open;
  opts.onMenu(open);
  if (open !== wasOpen) {
    for (const el of opts.background()) el.inert = open || opts.keepInert(el);
    if (open) { menu.setAttribute("role", "dialog"); menu.setAttribute("aria-modal", "true"); menu.setAttribute("aria-label", "Menu"); }
    else { menu.removeAttribute("role"); menu.removeAttribute("aria-modal"); menu.removeAttribute("aria-label"); }
    // Closing returns focus to the menu button, unless the caller already moved it
    // somewhere outside the drawer (a section button, the palette).
    const a = document.activeElement;
    if (!open && (!a || a === document.body || menu.contains(a))) $("#menu-open").focus();
  }
  syncMenuBtn();
}
