import { api } from "./api.js";
import { state } from "./state.js";
import * as store from "./store.js";

// ------------------------------------------------------------------ the notifications switch
// This browser's switch (Account → Notifications → Push to this browser),
// the same preference in the app and on a planner's Planning page.
const NOTIFY = "dash.notify";
export const notifyOn = () => store.flag(NOTIFY);

// setNotify turns this browser's notifications on or off, asking for the
// browser's permission and subscribing to pushes on the way on. It reports
// whether pushes are on. When subscribing fails (the browser or the hub
// can't), onPushFail runs: throw from it to turn notifications off again
// and fail with that error; return to keep them on without pushes.
export async function setNotify(on, { onPushFail } = {}) {
  if (!("Notification" in window)) throw new Error("This browser doesn't support notifications.");
  if (!on) {
    store.setFlag(NOTIFY, false);
    await pushUnsubscribe().catch(() => {});
    return false;
  }
  if (await Notification.requestPermission() !== "granted") throw new Error("Notifications are blocked for this site in your browser settings.");
  store.setFlag(NOTIFY, true);
  let pushed = false;
  try { pushed = await pushSubscribe(); } catch (e) { console.warn("web push", e); }
  if (!pushed && onPushFail) {
    try { await onPushFail(); } catch (e) { store.setFlag(NOTIFY, false); throw e; }
  }
  return pushed;
}

// onPushOpen calls open(url) when a pushed notification is clicked while
// the page is open (sw.js posts a dash.open message).
export function onPushOpen(open) {
  if (!("serviceWorker" in navigator)) return;
  navigator.serviceWorker.addEventListener("message", (e) => {
    if (e.data?.type === "dash.open") open(e.data.url);
  });
}

// ------------------------------------------------------------------ Web Push subscription
// This browser's subscription to the hub's pushes (sw.js shows them, even
// with Dash closed). The app (notifications.js) and a planner's Planning
// page (planning-page.js) both use it.
export const pushSupported = () => "serviceWorker" in navigator && "PushManager" in window && "Notification" in window;
const b64urlBytes = (s) => Uint8Array.from(atob(s.replace(/-/g, "+").replace(/_/g, "/")), (c) => c.charCodeAt(0));
// pushSubscribe subscribes this browser to the hub's pushes (permission
// must be granted) and reports whether it did: false where the browser or
// the hub can't (a runner, an old browser, iOS Safari outside the installed app).
export async function pushSubscribe() {
  state.pushOn = false;
  if (!pushSupported() || Notification.permission !== "granted") return false;
  const info = await api("GET", "/api/push");
  if (!info.enabled) return false;
  const reg = await navigator.serviceWorker.ready;
  const key = b64urlBytes(info.key);
  let sub = await reg.pushManager.getSubscription();
  if (sub && sub.options?.applicationServerKey) {
    const had = new Uint8Array(sub.options.applicationServerKey);
    if (had.length !== key.length || had.some((b, i) => b !== key[i])) { await sub.unsubscribe(); sub = null; } // another hub's key
  }
  if (!sub) sub = await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: key });
  await api("PUT", "/api/push/subscription", sub.toJSON());
  state.pushOn = true;
  return true;
}
export async function pushUnsubscribe() {
  state.pushOn = false;
  if (!pushSupported()) return;
  const reg = await navigator.serviceWorker.getRegistration();
  const sub = await reg?.pushManager.getSubscription();
  if (!sub) return;
  await api("DELETE", "/api/push/subscription", { endpoint: sub.endpoint }).catch(() => {});
  await sub.unsubscribe();
}
// pushTest pushes a test notification to this browser; push must be on. The
// browser can drop its subscription while state.pushOn is still true (it
// lapsed, or site data was cleared); then subscribe again before the test.
export async function pushTest() {
  if (!notifyOn() || !state.pushOn) throw new Error("Turn push on first (Account → Notifications → Push to this browser); this browser or Dash may not support pushes.");
  const reg = await navigator.serviceWorker.ready;
  let sub = await reg.pushManager.getSubscription();
  if (!sub && await pushSubscribe()) sub = await reg.pushManager.getSubscription();
  if (!sub) throw new Error("This browser is no longer subscribed to pushes. Turn push off and on again (Account → Notifications → Push to this browser).");
  const res = await api("POST", "/api/push/test", { endpoint: sub.endpoint });
  if (!res.ok) throw new Error(`The push didn't go through: ${res.error}`);
}
