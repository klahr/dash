// The wall view's decisions, apart from its drawing (wall.js and wallviews/dashboard.js), so Node tests
// can check them: when its data is stale, how a running task compares with
// its typical time, when to switch the running list to compact rows, the
// burn-in drift, off hours, and how figures and the overall status are
// worded. It imports only eta.js and time.js, which a TV with a wall token
// and no session may load too (auth.go's public files).
import { typicalOf } from "./eta.js";
import { MIN, HOUR, durationText } from "./time.js";

export const pad = (n) => String(n).padStart(2, "0");

// hhmm is a Date's local time: "09:05".
export const hhmm = (d) => pad(d.getHours()) + ":" + pad(d.getMinutes());

// setText writes el's text if it differs, and says whether it did. A wall
// runs for days on a TV, so it touches the DOM only when it must.
export function setText(el, s) {
  if (el.textContent === s) return false;
  el.textContent = s;
  return true;
}

// age: "2 h 14", "48 min", "now", "3 d". With {long: true} the minutes
// carry their unit and under a minute reads "0 min": "2 h 05 min".
export function age(ms, { long = false } = {}) {
  const m = Math.max(0, Math.floor(ms / MIN));
  if (m < 1) return long ? "0 min" : "now";
  if (m < 60) return m + " min";
  const hrs = Math.floor(m / 60);
  if (hrs < 48) return hrs + " h " + pad(m % 60) + (long ? " min" : "");
  return Math.floor(hrs / 24) + " d";
}

// ---- stale data ----

// isStale says whether the wall's data can no longer be taken as current:
// the last poll failed, or the last good one is older than about two poll
// intervals (a hung request, a sleeping TV).
export function isStale({ failures, lastOk, now, pollMs }) {
  if (!lastOk) return false; // nothing shown yet: "Loading…" says so
  return failures > 0 || now - lastOk > 2 * pollMs + 2000;
}

// staleText is the notice over a stale wall: "Last updated 4 min ago · retrying".
export function staleText(lastOk, now) {
  const s = Math.max(0, Math.floor((now - lastOk) / 1000));
  const ago = s < 60 ? s + " s" : age(now - lastOk);
  return "Last updated " + ago + " ago · retrying";
}

// ---- running tasks ----

// progress compares a running task's elapsed time with the typical time of
// comparable runs (took: their seconds, newest first, from /api/wall), the
// median eta.js takes. null without an estimate. level is "" while within
// the typical time, "over" past it, "late" at twice it or more; text says
// so in words too: "8m / ~12m", "14m / ~12m · over usual", "25m / ~12m · 2× usual".
export function progress(elapsedMs, took) {
  const typ = typicalOf(took || [], (s) => s * 1000).ms;
  if (!typ) return null;
  const ratio = elapsedMs / typ;
  const level = ratio >= 2 ? "late" : ratio > 1 ? "over" : "";
  let text = durationText(elapsedMs) + " / ~" + durationText(typ);
  if (level === "late") text += " · " + Math.floor(ratio * 10) / 10 + "× usual";
  else if (level === "over") text += " · over usual";
  return { fraction: Math.min(1, ratio), level, text };
}

// How long a running task's activity line may stay the same before the
// wall says it's stuck.
export const STUCK_MS = 3 * MIN;

// stuckText is "Stuck on go test for 6 min" when the activity hasn't changed
// for STUCK_MS, else "".
export function stuckText(activity, at, now) {
  if (!activity || !at) return "";
  const ms = now - new Date(at);
  if (ms < STUCK_MS) return "";
  return "Stuck on " + activity + " for " + durationText(ms);
}

// runningSplit words the running count when it says more than the count:
// "5 working · 2 checking" when some tasks run their checks (Claude is done,
// so they don't take a place in the project's Max parallel), "5/5 working"
// when the wall shows one project with a limit; else "".
export function runningSplit(s) {
  const working = s.working ?? s.running ?? 0, checking = s.checking || 0;
  if (!checking && !s.limit) return "";
  const parts = [(s.limit ? working + "/" + s.limit : working) + " working"];
  if (checking) parts.push(checking + " checking");
  return parts.join(" · ");
}

// nextCompact says whether the running list should be compact rows: when
// more tasks run than full cards fit (fits), and back to cards only once
// one fewer than that runs, so a count going up and down by one doesn't
// switch the layout on every poll.
export function nextCompact(compact, count, fits) {
  return compact ? count >= fits : count > fits;
}

// ---- burn-in ----

export const DRIFT_MS = 3 * MIN;
const DRIFT = [[0, 0], [3, 1], [5, 4], [2, 6], [-2, 5], [-5, 3], [-4, -1], [-1, -4], [3, -3]];

// drift is where the whole board sits at now: a few pixels off, moving to
// the next spot every DRIFT_MS, so an OLED screen's pixels don't hold the
// same picture for days.
export function drift(now) {
  const [x, y] = DRIFT[Math.floor(now / DRIFT_MS) % DRIFT.length];
  return { x, y };
}

// ---- off hours ----

// workHours reads ?hours=8-18 (default; "all" for always) and ?days=1-5
// (0 is Sunday; default Monday to Friday) from params.
export function workHours(params) {
  const cfg = { from: 8, to: 18, days: [1, 2, 3, 4, 5], always: false };
  const hours = params.get("hours");
  if (hours === "all") cfg.always = true;
  const m = /^(\d{1,2})-(\d{1,2})$/.exec(hours || "");
  if (m && +m[1] <= 24 && +m[2] <= 24 && +m[1] !== +m[2]) [cfg.from, cfg.to] = [+m[1], +m[2]];
  const d = /^([0-6])-([0-6])$/.exec(params.get("days") || "");
  if (d) {
    cfg.days = [];
    for (let i = +d[1]; ; i = (i + 1) % 7) {
      cfg.days.push(i);
      if (i === +d[2]) break;
    }
  }
  return cfg;
}

// offHours says whether date is outside cfg's work hours. Hours may wrap
// past midnight (22-6).
export function offHours(date, cfg) {
  if (cfg.always) return false;
  if (!cfg.days.includes(date.getDay())) return true;
  const h = date.getHours();
  const working = cfg.from < cfg.to ? h >= cfg.from && h < cfg.to : h >= cfg.from || h < cfg.to;
  return !working;
}

// quiet says whether the board has nothing to show: nothing runs and nothing
// waits on a person.
export const quiet = (d) => !d.running.length && !d.needs.length && !(d.status && d.status.waiting);

// weekText is the off-hours summary: "This week: 84 merged · 91% first try".
export function weekText(w) {
  let s = "This week: " + w.merged + " merged";
  if (w.first_try != null) s += " · " + Math.round(w.first_try * 100) + "% first try";
  return s;
}

// ---- figures ----

// deltaText compares today's figure with the average day's at the same
// time, with an arrow and a word: "▲ Above avg 9", "▼ Below avg 9",
// "= Avg 9". fmt words a value. "" without an average.
export function deltaText(now, avg, fmt = String) {
  if (avg == null || now == null) return "";
  const close = Math.abs(now - avg) <= Math.max(Math.abs(avg) * 0.05, 1e-9);
  if (close || fmt(now) === fmt(avg)) return "= Avg " + fmt(avg);
  return (now > avg ? "▲ Above" : "▼ Below") + " avg " + fmt(avg);
}

// oneDecimal is 9, 2.4, 0.3.
export const oneDecimal = (v) => String(Math.round(v * 10) / 10);

// ---- the overall status ----

export const STATUS_SYMBOL = { ok: "●", warn: "▲", bad: "✕" };

// headline words the overall status for the header: its symbol, a line
// ("All good · 5 running", "Needs action · 3 running · 2 waiting on
// people") and, below it, why it isn't all good ("queue paused · 1 open
// issue").
export function headline(st) {
  if (!st) return { symbol: "", text: "Loading…", why: "" };
  const parts = [st.label, st.running + " running"];
  if (st.waiting) parts.push(st.waiting + " waiting on people");
  return { symbol: STATUS_SYMBOL[st.level] || "", text: parts.join(" · "), why: (st.reasons || []).join(" · ") };
}

// fullText words a usage window heading to 100% before it resets
// (full_at, from /api/wall), "" otherwise: "100% in ~2h at this rate".
export function fullText(w, now, short = false) {
  if (!w || !w.runs_out || !w.full_at) return "";
  const left = new Date(w.full_at) - now;
  if (left < MIN) return "at the limit";
  return "100% in ~" + durationText(left < HOUR ? left : Math.round(left / HOUR) * HOUR) + (short ? "" : " at this rate");
}
