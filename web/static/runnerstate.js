// A runner's state as every page shows it: the wall (wallviews/dashboard.js), the Runners
// sheet, the status popover and the Run ▾ menu (app/runners.js runnerTone,
// app/try.js). One mark everywhere, a shape as well as a colour, so a paused
// runner isn't taken for a busy one:
//   ● green   online, idle or busy
//   ☾ amber   paused or on Claude limits: asleep, it takes no new work
//   ↻ amber   updating (the same amber and tone, its own shape)
//   ✕ red     offline (the runner's name and words are greyed beside it)
// The state is always in words too, next to the mark or in its label.
// No imports and no app state: a TV signed in with only a wall token loads it
// (auth.go's public paths).

// runnerState is a runner's tone (on, busy, paused or off), its mark (a key of
// MARKS: the tone, or "updating" for an update) and its state in a word or two: "Idle", "Busy 2/3", "Paused", "Updating", "On limits" or
// "Offline". s says what the runner is doing: online, paused, updating (an
// update in progress, or waiting to start while it is online), limited
// (waiting on its owner's Claude limits), busy (tasks running) of slots.
export function runnerState({ online, paused, updating, limited, busy, slots }) {
  if (updating) return { tone: "paused", mark: "updating", label: "Updating" };
  if (!online) return { tone: "off", mark: "off", label: "Offline" };
  if (paused) return { tone: "paused", mark: "paused", label: "Paused" };
  if (limited) return { tone: "paused", mark: "paused", label: "On limits" };
  if (busy) return { tone: "busy", mark: "busy", label: `Busy ${busy}/${Math.max(slots || 0, busy)}` };
  return { tone: "on", mark: "on", label: "Idle" };
}

// updateWaitText is what an online runner whose update waits to start is
// waiting for, in a few words. The runner's own answer comes first: why it
// last refused (blocked, its words: "waiting for 1 task: …"), as the hub's
// count may hold tasks the runner no longer has. Until it was asked, the
// hub's tasks it is running, then those in its merge queue
// (Dispatcher.Working). Only when none is left is the update about to start.
export function updateWaitText({ running = 0, merging = 0, blocked = "" }) {
  const n = (k) => `${k} task${k === 1 ? "" : "s"}`;
  if (blocked) {
    const why = blocked.replace(/[.…]+$/, "");
    return /^waiting\b/i.test(why) ? `${why[0].toUpperCase()}${why.slice(1)}…` : `Waiting: ${why}…`;
  }
  if (running) return `Waiting for ${n(running)} to finish…`;
  if (merging) return `Waiting for ${n(merging)} to merge…`;
  return "Updating soon…";
}

// MARKS is each mark: one per tone, and "updating", which is tone "paused" too
// (filters, counts and .tone-paused styles don't change). Its glyph, its colour (a variable both
// style.css and wall.html define) and its state in a word.
export const MARKS = {
  on: { glyph: "●", color: "var(--merged)", word: "Online" },
  busy: { glyph: "●", color: "var(--merged)", word: "Busy" },
  paused: { glyph: "☾", color: "var(--running)", word: "Paused" },
  updating: { glyph: "↻", color: "var(--running)", word: "Updating", tone: "paused" },
  off: { glyph: "✕", color: "var(--failed)", word: "Offline" },
};

// markOf is the mark for key, a tone or "updating" (an unknown one is offline's).
export const markOf = (tone) => MARKS[tone] || MARKS.off;

// runnerMark is the mark for key (runnerState's mark, or a tone) as a
// span.runner-mark.tone-<tone>, its
// colour in --tone. With label (the state in words) it is an image named
// label, with label as its tooltip; without, hidden from screen readers, for
// a mark whose words are already beside it.
export function runnerMark(key, label = "") {
  const m = markOf(key);
  const el = document.createElement("span");
  el.className = `runner-mark tone-${m.tone || (MARKS[key] ? key : "off")}`;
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
