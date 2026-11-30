import { desktop } from "./viewport.js";
import { leave } from "./dialogs.js";

// ------------------------------------------------------------------ a pane's close button
// One rule for every pane (CLAUDE.md, "UI"): on a desktop, where a pane lies beside
// what it opened from, its button is an X at the right of its head ("Close"); on a
// phone, where the pane is full screen, it is a back arrow at the left ("Back").
// A .pane-close button holds both icons; style.css shows one and places the button,
// and this names it to match. Static buttons are filled here; built ones call paneClose.
const PANE_CLOSE_ICONS =
  '<svg class="pc-back" viewBox="0 0 24 24" aria-hidden="true"><path d="m15 6-6 6 6 6" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"/></svg>' +
  '<svg class="pc-x" viewBox="0 0 24 24" aria-hidden="true"><path d="M6 6l12 12M18 6 6 18" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round"/></svg>';
export function paneClose(b) {
  if (!b.querySelector(".pc-x")) b.insertAdjacentHTML("afterbegin", PANE_CLOSE_ICONS);
  const word = desktop.matches ? "Close" : "Back";
  b.setAttribute("aria-label", word);
  b.title = `${word} (Esc)`;
  return b;
}
const namePaneCloses = () => document.querySelectorAll(".pane-close").forEach(paneClose);
namePaneCloses();
desktop.addEventListener("change", namePaneCloses);

// ------------------------------------------------------------------ side detail pane
// A list's detail pane (a goal, a commit, a planning card): beside the list on a
// desktop (not modal), full screen on a phone (modal, its .pane-close button
// reads Back). Each pane loads and draws its own content; this keeps the steps they
// share: remembering what opened the pane, the modal state, hiding it with its
// closing animation and giving focus back.
//
//   pane()        the pane's element
//   background()  the elements a phone makes inert while it is open
//   isOpen()      whether it shows something (false once close has begun)
//   rowFor(id)    the list's row for id, which gets focus back on close
//   onHidden()    runs once the pane is hidden
//   onViewport()  redraws the open pane when crossing the desktop breakpoint
//   modal()       whether a phone's open pane is modal now (default: always)
export function detailPane({ pane, background, isOpen, rowFor, onHidden, onViewport, modal }) {
  let opener = null;
  const setModal = () => {
    const on = !pane().hidden && !desktop.matches && (modal?.() ?? true);
    (background() || []).forEach((el) => { el.inert = on; });
  };
  desktop.addEventListener("change", () => { if (isOpen()) { setModal(); onViewport?.(); } });
  const shown = (el) => el?.isConnected && !el.closest("[hidden]") ? el : null;
  return {
    setModal,
    // open shows the pane; the first open remembers what had focus.
    open() {
      const el = pane();
      if (el.hidden) {
        const a = document.activeElement;
        opener = a && a !== document.body ? a : null;
      }
      el.hidden = false;
      setModal();
    },
    // close hides the pane that showed id. Focus goes back to id's row (or what
    // opened the pane) only if it was in the pane or lost: a close caused by
    // something else leaves focus where it is.
    close(id) {
      const el = pane();
      const wasOpen = !el.hidden;
      const hide = () => { if (!isOpen()) { el.hidden = true; onHidden?.(); setModal(); } };
      if (wasOpen) leave(el, "closing", hide); else hide();
      (background() || []).forEach((b) => { b.inert = false; });
      const back = opener;
      opener = null;
      const a = document.activeElement;
      if (!wasOpen || (a && a !== document.body && !el.contains(a))) return;
      (shown(rowFor(id)) || shown(back))?.focus();
    },
  };
}
