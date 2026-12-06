// The wall: a read-only TV page (wall.html) that hosts one wall view, a
// module in wallviews/ that draws the data (the Dashboard by default). The
// host does what every view needs: it polls /api/wall every few seconds,
// keeps the server's clock, tells the view when the data goes stale and
// shows the notice for it, and says when the link doesn't work. The view
// only draws. See wallviews/index.js for the views and docs/wall.md for
// what a view gets.
//
// Options come from the page's own URL: ?view= (which view), ?token= (a
// wall link, no sign-in), ?project= (one project), ?privacy=1 (public mode:
// only what anyone may see; a public wall token always has it), ?nospend=1
// (no costs). A view may read options of its own (the Dashboard's ?hours=,
// ?days=).
//
// A module that imports only time.js, walllogic.js (and its eta.js) and
// wallviews/, which, like this file, a TV with a wall token and no session
// may load.
import { isStale, setText, staleText } from "./walllogic.js";
import { DEFAULT_VIEW, viewID } from "./wallviews/index.js";

const params = new URLSearchParams(location.search);
const POLL_MS = 5000;
const $ = (id) => document.getElementById(id);

// assetURL is the URL of a file in wallviews/.
const assetURL = (path) => new URL(path, new URL("/wallviews/", location.href)).pathname;

// stylesheet adds a view's stylesheet from wallviews/ and resolves with its
// <link> once it has loaded (or failed to), so the view's first draw
// measures with its styles. The view removes the link on unmount.
function stylesheet(name) {
  return new Promise((resolve) => {
    const link = document.createElement("link");
    link.rel = "stylesheet";
    link.href = assetURL(name);
    link.addEventListener("load", () => resolve(link), { once: true });
    link.addEventListener("error", () => resolve(link), { once: true });
    document.head.append(link);
  });
}

// ---- the view ----

const calm = matchMedia("(prefers-reduced-motion: reduce)");
let view = null; // the mounted view (its module's default export)

// withToken is a wall image's URL (/api/wall/icon, /api/wall/avatar) with
// the wall's token, which it needs too.
const withToken = (url) => url + (params.get("token") ? (url.includes("?") ? "&" : "?") + "token=" + encodeURIComponent(params.get("token")) : "");

// ctx is what a view's mount gets.
const ctx = {
  params, // the page's options
  brand: document.querySelector('meta[name="dash-name"]')?.content || "Dash",
  // reducedMotion: the screen asks for no animations.
  get reducedMotion() { return calm.matches; },
  // assetURL is the URL of a file in wallviews/ (a view's stylesheet,
  // images): anyone may load them, a TV with no session too.
  assetURL,
  // stylesheet loads a stylesheet from wallviews/ ("dashboard.css") and
  // resolves with its <link>, for the view to remove on unmount.
  stylesheet,
  withToken,
  // now is the server's time (ms) to draw the data at; while the data is
  // stale, the time it was last good, so nothing counts on.
  now: () => (stale ? okNow : Date.now() + skew),
  // liveNow is the server's time, stale or not: for a clock.
  liveNow: () => Date.now() + skew,
};

// load imports the view the link asks for (?view=), from wallviews/ only,
// and only a view wallviews/index.js lists; an unknown one is the default.
async function load() {
  const id = viewID(params.get("view"));
  try {
    return (await import(`./wallviews/${id}.js`)).default;
  } catch (e) {
    if (id === DEFAULT_VIEW) throw e;
    console.error(`wall view ${id}:`, e);
    return (await import(`./wallviews/${DEFAULT_VIEW}.js`)).default;
  }
}

// ---- stale data ----
//
// When polling fails (or the last good answer is older than about two
// polls), the view must not look live: html.is-stale greys it out (each
// view's own styles), the view hears of it (stale), and a notice over it
// says how old the data is. The next good poll clears it all.

let lastOk = 0; // when the last good poll answered (local time)
let okNow = 0; // the server's time then
let stale = false;
let skew = 0; // server time − local time, so timers agree with the server

function checkStale() {
  const now = Date.now();
  const was = stale;
  stale = isStale({ failures, lastOk, now, pollMs: POLL_MS });
  const text = stale ? staleText(lastOk, now) : "";
  if (stale) setText($("stale"), text);
  if (stale === was) return;
  document.documentElement.classList.toggle("is-stale", stale);
  view?.stale?.({ stale, lastOk: lastOk ? lastOk + skew : null, text });
}

// tick runs each second while the page is shown, and after each poll.
function tick() {
  checkStale();
  view?.tick?.();
}

// ---- polling ----

function apiURL() {
  const q = new URLSearchParams();
  for (const k of ["token", "project", "privacy", "nospend"]) if (params.get(k)) q.set(k, params.get(k));
  q.set("tz", String(new Date().getTimezoneOffset()));
  return "/api/wall?" + q;
}

let failures = 0;
let timer = 0, inflight = false;
let seen = ""; // the last response, without its "now", to skip drawing the same data again
let drawn = false; // the view has had data

// fetch, with the whole request (body included) given up after ms. Without
// this, a request that hangs (a network drop, a TV waking from sleep) keeps
// poll's inflight set and nothing schedules the next poll. A timer, not
// AbortSignal.timeout: TV browsers are often too old for that.
const FETCH_TIMEOUT_MS = 15000;
async function fetchText(url, ms = FETCH_TIMEOUT_MS) {
  const ctl = new AbortController();
  const t = setTimeout(() => ctl.abort(), ms);
  try {
    const res = await fetch(url, { credentials: "same-origin", cache: "no-store", signal: ctl.signal });
    return { res, text: await res.text() };
  } finally {
    clearTimeout(t);
  }
}

function schedule(ms) {
  clearTimeout(timer);
  timer = 0;
  // A hidden page doesn't poll; it polls at once when it's shown again.
  if (!document.hidden) timer = setTimeout(poll, ms);
}

async function poll() {
  if (inflight) return;
  inflight = true;
  let next = POLL_MS;
  try {
    const { res, text } = await fetchText(apiURL());
    if (res.status === 401 || res.status === 403) {
      $("error").textContent = params.get("token") ? "This wall link is invalid or was revoked." : "Sign in to see the wall.";
      $("error").classList.add("on");
      if (!params.get("token")) location.href = "/login.html?next=" + encodeURIComponent(location.pathname + location.search);
      next = 60000;
    } else {
      if (!res.ok) {
        let msg = "";
        try { msg = JSON.parse(text).error; } catch {}
        throw new Error(msg || res.statusText);
      }
      const d = JSON.parse(text);
      skew = new Date(d.now) - Date.now();
      // Good data: the view is live again.
      failures = 0;
      lastOk = Date.now();
      okNow = lastOk + skew;
      checkStale();
      // The server puts "now" first; everything after it is the data.
      const same = text.replace(/^\{"now":"[^"]*",?/, "{");
      if (same !== seen || !drawn) {
        seen = same;
        drawn = true;
        view.update(d);
      } else {
        tick();
      }
      $("error").classList.remove("on");
    }
  } catch (e) {
    failures++;
    // Before the first good answer there's no board to grey out: say what's
    // wrong (a mistyped ?project=, a server that's down), not just "Loading…".
    if (!lastOk) {
      $("error").textContent = e instanceof TypeError || e.name === "AbortError" ? "Can't reach the Dash server. Trying again…" : `${e.message}. Trying again…`;
      $("error").classList.add("on");
    }
    tick(); // grey out now, not at the next second
  } finally {
    inflight = false;
  }
  schedule(next);
}

// ---- starting ----

// The clock and timers tick only while the page is shown.
let ticking = 0;
function startTicking() {
  if (!ticking) ticking = setInterval(tick, 1000);
  tick();
}

// A hidden page neither polls nor ticks; it catches up as soon as it's shown.
document.addEventListener("visibilitychange", () => {
  if (!view) return;
  if (document.hidden) {
    clearInterval(ticking);
    ticking = 0;
    clearTimeout(timer);
    return;
  }
  startTicking();
  poll();
});

async function start() {
  try {
    const v = await load();
    await v.mount($("view"), ctx);
    view = v;
  } catch (e) {
    $("error").textContent = `The wall view didn't load: ${e.message}`;
    $("error").classList.add("on");
    return;
  }
  if (document.hidden) tick();
  else startTicking();
  poll();
}
start();

// A TV runs for days: reload now and then to pick up a new Dash version.
// Only when the server answers: a reload during a deploy or a network blip
// would leave the TV on the browser's error page, with no script to recover.
async function reloadWhenUp() {
  try {
    const { res } = await fetchText(location.href);
    if (res.ok) {
      location.reload();
      return;
    }
  } catch {}
  setTimeout(reloadWhenUp, 60000);
}
setTimeout(reloadWhenUp, 6 * 3600 * 1000);
