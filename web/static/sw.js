// Dash service worker: makes Dash installable and opens it offline, but
// always prefers the network, so an online app is never an old cached copy.
// The page itself compares versions and offers a reload after an update.
importScripts("/projecticon.js"); // ProjectIcon: draws a pushed notification's icon
const { DASH_ICON, ICON_PX } = ProjectIcon;
const CACHE = "dash-shell-2"; // -2: drops a shell an older worker cached from another page
const SHELL = ["/", "/style.css", "/app.js", "/pagekit.js", "/twofactor.js", "/editor.js", "/codehl.js", "/markdown.js", "/draw.js", "/groups.js", "/graphlayout.js", "/commitnav.js", "/runnerversion.js", "/runnerstate.js", "/activityclear.js", "/todorev.js", "/usagetime.js", "/eta.js", "/deployeta.js", "/buildeta.js", "/deploypick.js", "/claudepill.js", "/tagtext.js", "/weburl.js","/textcase.js", "/time.js", "/voiceloop.js", "/billingstate.js", "/brandcolor.js", "/needslogic.js", "/grouplogic.js", "/releaselogic.js", "/goallog.js", "/projecticon.js", "/wallviews/index.js",
  // app.js's modules (web/static/app/)
  "/app/account.js", "/app/accountsheet.js", "/app/admin.js", "/app/actions.js", "/app/activity.js", "/app/agents.js", "/app/allboard.js", "/app/api.js", "/app/attachments.js", "/app/autosave.js", "/app/avatar.js", "/app/backend.js", "/app/billing.js", "/app/board.js", "/app/branches.js", "/app/carddrag.js", "/app/chat.js", "/app/chatpane.js", "/app/ansi.js", "/app/chatparts.js", "/app/claudefiles.js", "/app/claudestatus.js", "/app/commitpreview.js", "/app/deploys.js", "/app/detail.js", "/app/detailpane.js", "/app/dialogs.js", "/app/dictation.js", "/app/diffedit.js", "/app/dnd.js", "/app/dom.js", "/app/drawmode.js", "/app/events.js", "/app/files.js", "/app/github.js", "/app/glide.js", "/app/goals.js", "/app/groupcombine.js", "/app/hints.js", "/app/history.js", "/app/hovercard.js", "/app/inlineedit.js", "/app/install.js", "/app/labelpicker.js", "/app/lightbox.js", "/app/liveedit.js", "/app/livesocket.js", "/app/lockdown.js", "/app/mcpservers.js", "/app/menudrawer.js", "/app/myaccount.js", "/app/nav.js", "/app/needs.js", "/app/notice.js", "/app/notifications.js", "/app/notifysettings.js", "/app/origin.js", "/app/palette.js", "/app/parents.js", "/app/people.js", "/app/pipeline.js", "/app/planner.js", "/app/plannerclaude.js", "/app/planning.js", "/app/planningview.js", "/app/popmenu.js", "/app/prefs.js", "/app/pushsub.js", "/app/preview.js", "/app/projects.js", "/app/releaseform.js", "/app/releases.js", "/app/releasesview.js", "/app/review.js", "/app/roles.js", "/app/router.js", "/app/routes.js", "/app/runners.js", "/app/runstats.js", "/app/scans.js", "/app/screenshots.js", "/app/settings.js", "/app/sheetdraft.js", "/app/spending.js", "/app/speech.js", "/app/stars.js", "/app/swipe.js", "/app/state.js", "/app/status.js", "/app/store.js", "/app/tags.js", "/app/teamsetup.js", "/app/teamusage.js", "/app/terminal.js", "/app/timeline.js", "/app/todoform.js", "/app/todos.js", "/app/tokens.js", "/app/try.js", "/app/updates.js", "/app/usage.js", "/app/viewport.js", "/app/vim.js", "/app/voice.js", "/app/voicemode.js", "/app/wallview.js", "/app/webhooks.js",
  "/vendor/codemirror.js", "/vendor/xterm/xterm.js", "/vendor/xterm/addon-fit.js", "/vendor/xterm/xterm.css", "/vendor/fonts/fonts.css", "/favicon.svg", "/manifest.webmanifest", "/img/icon-192.png"];
// isShell: res is the app's page (internal/api/static.go marks it).
const isShell = (res) => res.headers.get("X-Dash-App-Shell") === "1";
const LIVE = /^\/(api|ws|peer|mcp)\//; // never cache data, sockets or other computers

self.addEventListener("install", (e) => {
  e.waitUntil(caches.open(CACHE).then((c) => Promise.all(SHELL.map((u) =>
    fetch(u, { cache: "no-store" }).then((r) => (r.ok && !r.redirected && (u !== "/" || isShell(r)) ? c.put(u, r) : null)).catch(() => null)))));
  self.skipWaiting();
});

self.addEventListener("activate", (e) => {
  e.waitUntil(caches.keys().then((ks) => Promise.all(ks.filter((k) => k !== CACHE).map((k) => caches.delete(k))))
    .then(() => self.clients.claim()));
});

self.addEventListener("fetch", (e) => {
  const req = e.request;
  const url = new URL(req.url);
  // The wall view and a planner's Planning page aren't the app: caching them as "/" would replace the app's shell.
  if (req.method !== "GET" || url.origin !== location.origin || LIVE.test(url.pathname) || url.pathname === "/wall" || url.pathname === "/planning.html") return;
  e.respondWith((async () => {
    try {
      const res = await fetch(req, { cache: "no-cache" });
      // A page is cached as the shell only if it's the app's own: sign-in,
      // landing, legal and invite pages would replace it.
      const nav = req.mode === "navigate";
      if (res.ok && !res.redirected && (!nav || isShell(res))) {
        const copy = res.clone();
        caches.open(CACHE).then((c) => c.put(nav ? "/" : req, copy));
      }
      return res;
    } catch (err) {
      const hit = await caches.match(req.mode === "navigate" ? "/" : req);
      if (hit) return hit;
      throw err;
    }
  })());
});

// Web Push: the hub pushes reviews, failures, approvals and failing builds
// (internal/notify/webpush.go), so they arrive while Dash is closed. An open,
// focused Dash shows them itself, so there the push shows only briefly and
// silently: a push must show a notification, or the browser shows its own.
self.addEventListener("push", (e) => {
  let p = {};
  try { p = e.data ? e.data.json() : {}; } catch { p = { title: e.data ? e.data.text() : "Dash" }; }
  e.waitUntil((async () => {
    const wins = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
    // Only the app's own pages show notifications: a focused wall, sign-in
    // or invitation page doesn't, so the push shows in full there.
    const brief = p.type !== "webhook.test" && wins.some((c) => isAppWindow(c) && c.visibilityState === "visible" && c.focused);
    const tag = p.tag || `dash-push-${Date.now()}`;
    const actions = (p.actions || []).slice(0, 2).map((a) => ({ action: a.action, title: a.title }));
    const icon = await projectIcon(p.icon || "", p.initial || "", p.color || "").catch(() => DASH_ICON);
    await self.registration.showNotification(p.title || "Dash", {
      body: p.body || "", tag, renotify: !!p.tag && !brief, silent: brief, icon, badge: DASH_ICON,
      requireInteraction: !brief && p.type === "permission.needed", actions,
      data: { url: p.url || "/", actions: p.actions || [] },
    });
    if (!brief) return;
    await new Promise((r) => setTimeout(r, 4000));
    for (const n of await self.registration.getNotifications({ tag })) n.close();
  })());
});

// A pushed notification about a project shows its icon (projecticon.js
// draws it, as the page does its own): its image (src, which needs the
// session the fetch sends), else its initial on its color. A worker can't
// decode an SVG: those get the initial.
function projectIcon(src, initial, color) {
  if (typeof OffscreenCanvas === "undefined") return Promise.resolve(DASH_ICON);
  return ProjectIcon.iconURL(src, initial, color, drawIcon);
}
async function drawIcon(src, initial, color) {
  const c = new OffscreenCanvas(ICON_PX, ICON_PX);
  const g = c.getContext("2d");
  ProjectIcon.clip(g);
  let drawn = false;
  if (src) {
    try {
      const res = await fetch(src, { credentials: "same-origin" });
      if (!res.ok) throw new Error(res.statusText);
      const img = await createImageBitmap(await res.blob());
      ProjectIcon.coverImage(g, img, img.width, img.height);
      drawn = true;
    } catch { /* gone, or an SVG: the initial */ }
  }
  if (!drawn) {
    if (!initial) return DASH_ICON;
    ProjectIcon.drawInitial(g, initial, color);
  }
  // A worker has no object URLs a notification could show: a data: URL.
  const bytes = new Uint8Array(await (await c.convertToBlob({ type: "image/png" })).arrayBuffer());
  let bin = "";
  for (let i = 0; i < bytes.length; i += 0x8000) bin += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  return `data:image/png;base64,${btoa(bin)}`;
}

// The pages that listen for dash.open: the app's (app/notifications.js; its
// paths are internal/applink's) and Planning's (planning-page.js).
const APP_PAGE = /^\/(index\.html|planning\.html|p\/.*|planning(\/.*)?|needs(\/.*)?|all(\/.*)?|releases(\/.*)?)?$/;
const isAppWindow = (c) => {
  const u = new URL(c.url);
  return u.origin === self.location.origin && APP_PAGE.test(u.pathname);
};

self.addEventListener("notificationclick", (e) => {
  const n = e.notification;
  const data = n.data || {};
  n.close();
  const act = (data.actions || []).find((a) => a.action === e.action);
  e.waitUntil((async () => {
    if (act) {
      // Approve / Deny: answer without opening Dash; say so if it didn't work.
      const res = await fetch(act.url, { method: "POST" }).catch(() => null);
      if (!res || !res.ok) {
        const why = res && res.status === 409 ? "It was already answered, or the run ended." : "Open Dash to answer it.";
        await self.registration.showNotification("Couldn't answer the request", { body: why, tag: n.tag });
      }
      return;
    }
    const url = new URL(data.url || "/", self.location.origin).href;
    const wins = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
    // Only a tab of the app (or Planning's page) handles dash.open: not the
    // wall, sign-in, an invitation or a preview, which would just be focused.
    const win = wins.find(isAppWindow);
    if (win) {
      win.postMessage({ type: "dash.open", url });
      return win.focus();
    }
    return self.clients.openWindow(url);
  })());
});

// The browser renewed the subscription: tell the hub (no page is open).
self.addEventListener("pushsubscriptionchange", (e) => {
  e.waitUntil((async () => {
    const info = await fetch("/api/push").then((r) => (r.ok ? r.json() : null)).catch(() => null);
    if (!info || !info.enabled) return;
    const key = Uint8Array.from(atob(info.key.replace(/-/g, "+").replace(/_/g, "/")), (c) => c.charCodeAt(0));
    const sub = e.newSubscription || await self.registration.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: key });
    await fetch("/api/push/subscription", { method: "PUT", headers: { "Content-Type": "application/json" }, body: JSON.stringify(sub) });
  })());
});
