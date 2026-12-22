// A live socket: a WebSocket that is kept open. Used for /ws/events by the app
// (app/events.js, one per computer) and by the planners' page (planning-page.js).
import { signIn } from "./api.js";

// A phone suspends a page sent to the home screen (or a locked screen) and
// drops its sockets, often without telling it: on return a socket may be
// closed with its retry timer throttled, or still claim to be open with
// nothing behind it. So on return, connect again at once: sockets that are
// down right away, and after a longer absence open-looking ones too, since
// those can't be trusted (the server stops pinging after a minute).
let hiddenAt = document.hidden ? Date.now() : 0;
const returns = new Set();
function returned() {
  const away = hiddenAt ? Date.now() - hiddenAt : 0;
  hiddenAt = 0;
  for (const fn of returns) fn(away);
}
document.addEventListener("visibilitychange", () => {
  if (document.hidden) hiddenAt = Date.now();
  else returned();
});
window.addEventListener("pageshow", (e) => { if (e.persisted) returned(); });
window.addEventListener("online", returned);

// onReturn calls fn(away) when the page comes back (shown again, restored from
// the back/forward cache, back online), away being how long it was hidden in
// ms. It returns a function that stops it.
export function onReturn(fn) {
  returns.add(fn);
  return () => returns.delete(fn);
}

// everyWhileShown calls fn every ms while the page shows (a hidden page skips
// its turns; onReturn catches up). It returns the interval's id.
export const everyWhileShown = (ms, fn) => setInterval(() => { if (!document.hidden) fn(); }, ms);

// stale reports whether socket ws should be connected again on return after
// away ms: it's closing or closed, or it was away long enough that an open one
// can't be trusted.
export const stale = (ws, away) => ws.readyState > 1 || (away > 15000 && ws.readyState === 1);

// retryDelay is how long to wait before connecting again after fails failed
// attempts in a row: retryMs doubled per failure, capped at maxMs, the later
// ones jittered down by up to a half so that tabs don't retry in step.
export function retryDelay(retryMs, maxMs, fails, rand = Math.random) {
  const d = Math.min(maxMs, retryMs * 2 ** Math.min(fails, 16));
  return fails ? Math.round(d * (0.5 + rand() / 2)) : d;
}

// reattacher connects a process's socket again after it dropped: the terminals'
// (terminal.js, preview.js, try.js) and the preview log's. dropped(tries, …)
// is called when the socket closed by itself, tries being how many attempts in a row
// never attached. It asks running() whether the process still runs (it may
// have closed because that ended), calls lost(), to say so (returning false
// gives up), and after a delay that grows with tries calls connect(). stop()
// ends it: call it whenever the socket is replaced or closed.
export function reattacher({ retryMs = 1000, maxRetryMs = 15000 } = {}) {
  let gen = 0;
  const wait = (ms) => new Promise((ok) => setTimeout(ok, ms));
  return {
    stop() { gen++; },
    async dropped(tries, { running, lost, connect }) {
      const mine = ++gen;
      await wait(300); // the process's end is known a moment after its socket closes
      if (mine !== gen || !await running() || mine !== gen) return;
      if (lost() === false) return;
      await wait(retryDelay(retryMs, maxRetryMs, tries));
      if (mine === gen) connect();
    },
  };
}

// retryUnlessSignedOut is what to do after fails failed attempts in a row to
// reach the server: signed out (/api/me answers 401) goes to the login page
// and resolves false; otherwise it waits retryDelay(retryMs, maxMs, fails)
// and resolves true, for the caller to try again.
export async function retryUnlessSignedOut(fails, { retryMs, maxMs }) {
  const me = await fetch("/api/me").catch(() => null);
  if (me?.status === 401) { signIn(); return false; } // back here after signing in
  await new Promise((ok) => setTimeout(ok, retryDelay(retryMs, maxMs, fails)));
  return true;
}

// liveSocket opens a WebSocket to url and keeps it open. onOpen runs on each
// (re)connect, onMessage(data) with each message's parsed JSON. When it closes,
// onDown runs (returning false stops it for good); then signed out goes to the
// login page, and anything else (server down or restarting) connects again
// after retryMs, then after twice as long each time it fails again (with
// jitter, up to maxRetryMs), back to retryMs once it opens. It reconnects on its own when the page comes back, unless
// revive is false: the caller then calls revive(away) itself.
export function liveSocket(url, { onOpen, onMessage, onDown, retryMs = 2000, maxRetryMs = 30000, revive = true } = {}) {
  let gen = 0, closed = false, fails = 0;
  const sock = {
    ws: null,
    live: false, // open, and not closed since
    close() {
      closed = true;
      sock.live = false;
      stop();
      sock.ws?.close();
    },
    // revive connects again at once if the socket is stale after away ms.
    revive(away = 0) {
      if (closed || (sock.ws && !stale(sock.ws, away))) return;
      const old = sock.ws;
      connect();
      old?.close();
    },
  };
  const stop = revive ? onReturn((away) => sock.revive(away)) : () => {};
  function connect() {
    const mine = ++gen;
    const ws = new WebSocket(url);
    sock.ws = ws;
    sock.live = false;
    ws.onopen = () => {
      if (mine !== gen || closed) return ws.close();
      sock.live = true;
      fails = 0;
      onOpen?.();
    };
    ws.onmessage = (msg) => { if (mine === gen) onMessage?.(JSON.parse(msg.data)); };
    ws.onclose = async () => {
      if (mine !== gen || closed) return; // replaced: its successor is already connecting
      sock.live = false;
      if (onDown?.() === false) { sock.close(); return; }
      if (!await retryUnlessSignedOut(fails++, { retryMs, maxMs: maxRetryMs })) return;
      if (mine === gen && !closed) connect(); // else revived or closed meanwhile
    };
  }
  connect();
  return sock;
}
