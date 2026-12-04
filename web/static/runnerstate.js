// A runner's state as every page shows it: the wall (wallviews/dashboard.js), the Runners
// sheet, the status popover and the Run ▾ menu (app/runners.js runnerTone,
// app/try.js). One mark everywhere, a shape as well as a colour, so a paused
// runner isn't taken for a busy one:
//   ● green   online, idle or busy
//   ◐ amber   paused, updating or on Claude limits: it takes no new work
//   ✕ red     offline (the runner's name and words are greyed beside it)
// The state is always in words too, next to the mark or in its label.
// No imports and no app state: a TV signed in with only a wall token loads it
// (auth.go's public paths).

// runnerState is a runner's tone (on, busy, paused or off) and its state in a
// word or two: "Idle", "Busy 2/3", "Paused", "Updating", "On limits" or
// "Offline". s says what the runner is doing: online, paused, updating (an
// update in progress, or waiting to start while it is online), limited
// (waiting on its owner's Claude limits), busy (tasks running) of slots.
export function runnerState({ online, paused, updating, limited, busy, slots }) {
  if (updating) return { tone: "paused", label: "Updating" };
  if (!online) return { tone: "off", label: "Offline" };
  if (paused) return { tone: "paused", label: "Paused" };
  if (limited) return { tone: "paused", label: "On limits" };
  if (busy) return { tone: "busy", label: `Busy ${busy}/${Math.max(slots || 0, busy)}` };
  return { tone: "on", label: "Idle" };
}

// MARKS is each tone's mark: its glyph, its colour (a variable both
// style.css and wall.html define) and its state in a word.
export const MARKS = {
  on: { glyph: "●", color: "var(--merged)", word: "Online" },
  busy: { glyph: "●", color: "var(--merged)", word: "Busy" },
  paused: { glyph: "◐", color: "var(--running)", word: "Paused" },
  off: { glyph: "✕", color: "var(--failed)", word: "Offline" },
};

// markOf is tone's mark (an unknown tone is offline's).
export const markOf = (tone) => MARKS[tone] || MARKS.off;

// runnerMark is the mark for tone as a span.runner-mark.tone-<tone>, its
// colour in --tone. With label (the state in words) it is an image named
// label, with label as its tooltip; without, hidden from screen readers, for
// a mark whose words are already beside it.
export function runnerMark(tone, label = "") {
  const m = markOf(tone);
  const el = document.createElement("span");
  el.className = `runner-mark tone-${MARKS[tone] ? tone : "off"}`;
  el.style.setProperty("--tone", m.color);
  el.textContent = m.glyph;
  if (label) {
    el.setAttribute("role", "img");
    el.setAttribute("aria-label", label);
    el.title = label;
  } else {
    el.setAttribute("aria-hidden", "true");
  }
  return el;
}
