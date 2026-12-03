// Swiping between a board's columns on a phone, where one column shows at a
// time: a clear sideways swipe moves to the next column (left) or the previous
// one (right), as the tabs do. The task board (branches.js) and Planning
// (planning.js) both use it.
//
// Passive listeners, so vertical scrolling is never held up. Not from the
// screen's edges (iOS's back gesture), nor in a field, nor in anything that
// scrolls sideways itself, nor while blocked() (a long press dragging a card).
import { EASE, reduceMotion } from "./dialogs.js";
import { desktop } from "./viewport.js";

const SWIPE = { min: 50, edge: 20 };
const FIELD = "input, textarea, select, [contenteditable]:not([contenteditable=false])";

// Whether el, or an ancestor inside board, scrolls sideways.
function inSideScroller(el, board) {
  for (; el && el !== board; el = el.parentElement) {
    const ox = getComputedStyle(el).overflowX;
    if ((ox === "auto" || ox === "scroll") && el.scrollWidth > el.clientWidth) return true;
  }
  return false;
}

// wireLaneSwipe listens for swipes on board.
//   blocked()   true while a swipe mustn't count (a card is being dragged)
//   next(d)     the column beside the current one in direction d (+1/-1), or null
//   go(col)     shows that column (re-renders the board)
//   activeCol() the column element shown after go, which slides in
export function wireLaneSwipe(board, { blocked, next, go, activeCol }) {
  let swipe = null;
  // A touch's moves and end go to the element it started on, even once a
  // re-render has taken that element out of the board, and then they no
  // longer bubble up to it: so they are listened for on that element.
  let unlistenSwipe = null;

  const move = (e) => {
    if (!swipe) return;
    if (blocked() || e.touches.length !== 1) { swipe = null; return; }
    const t = e.touches[0];
    swipe.dx = t.clientX - swipe.x;
    swipe.dy = t.clientY - swipe.y;
  };

  const end = (e) => {
    const s = swipe;
    swipe = null;
    if (!s || blocked() || desktop.matches) return;
    const t = e.changedTouches[0];
    if (t) { s.dx = t.clientX - s.x; s.dy = t.clientY - s.y; }
    // Clearly sideways: well past the threshold and mostly horizontal.
    if (Math.abs(s.dx) <= SWIPE.min || Math.abs(s.dx) < 2 * Math.abs(s.dy)) return;
    const d = s.dx < 0 ? 1 : -1;
    const col = next(d);
    if (col == null) return;
    go(col);
    if (reduceMotion.matches) return;
    activeCol()?.animate(
      [{ transform: `translateX(${d * 48}px)`, opacity: 0.4 }, { transform: "none", opacity: 1 }],
      { duration: 220, easing: EASE });
  };

  board.addEventListener("touchstart", (e) => {
    swipe = null;
    unlistenSwipe?.();
    unlistenSwipe = null;
    if (desktop.matches || e.touches.length !== 1 || blocked()) return;
    const t = e.touches[0];
    if (t.clientX < SWIPE.edge || t.clientX > innerWidth - SWIPE.edge) return;
    const el = e.target;
    if (el.closest?.(FIELD) || inSideScroller(el, board)) return;
    swipe = { x: t.clientX, y: t.clientY, dx: 0, dy: 0 };
    const opts = { passive: true };
    const cancel = () => { swipe = null; unlisten(); };
    const done = (ev) => { unlisten(); end(ev); };
    const unlisten = () => {
      el.removeEventListener("touchmove", move, opts);
      el.removeEventListener("touchend", done, opts);
      el.removeEventListener("touchcancel", cancel, opts);
      if (unlistenSwipe === unlisten) unlistenSwipe = null;
    };
    el.addEventListener("touchmove", move, opts);
    el.addEventListener("touchend", done, opts);
    el.addEventListener("touchcancel", cancel, opts);
    unlistenSwipe = unlisten;
  }, { passive: true });
}
