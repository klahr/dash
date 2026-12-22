import { api, on } from "./api.js";
import { fail, toast } from "./dialogs.js";
import { state } from "./state.js";
import { showView } from "./nav.js";
import { renderProjectList, selectProject } from "./projects.js";
import { title } from "./branches.js";
import { openDetail } from "./detail.js";
import { projectKey } from "./events.js";
import { showGoal } from "./goals.js";
import { go } from "./router.js";
import { notifyOn, onPushOpen, pushSubscribe, pushTest, setNotify } from "./pushsub.js";
import "../projecticon.js"; // sets ProjectIcon

// ------------------------------------------------------------------ notifications & tab title
export { notifyOn };
// pushed: a notification the hub also pushes to this browser (Web Push),
// which shows it even with Dash closed; the page leaves those to the push.
// kind: its event (task.review, …), shown only if the user wants it pushed
// (Account → Notifications). p is the project it's about (the current one
// by default), where how it's named: the body's first line, as the pushed
// ones have it, unless the title already names it. tag is the one the hub's
// push of it has (pushPayload in internal/notify/webpush.go), so one replaces
// the other where both show: by default the task's, whose newer notification
// replaces its last.
export function notify(what, t, detail = "", pushed = false, kind = "", p = state.project, where = p?.name, tag = `dash-${t.id}`) {
  if (!notifyOn() || !("Notification" in window) || Notification.permission !== "granted") return;
  if (!wanted(kind) || othersTask(kind, t)) return;
  if (document.visibilityState === "visible" && document.hasFocus()) return; // the page already shows it
  if (pushed && state.pushOn) return;
  show(`${what}: ${title(t)}`, where === title(t) ? "" : where, detail, tag, p, () => {
    window.focus();
    (async () => {
      if (p && projectKey(p) !== projectKey(state.project)) await selectProject(p);
      showView("board");
      if (t.id) await openDetail(t.id);
    })().catch(fail);
  });
}
// notifyGoal tells you about a goal (in project p, else the current one,
// named where) that waits for you, is done or out of budget. The hub pushes
// these too (pushed), except for a project only another computer has.
export function notifyGoal(what, g, detail = "", p = null, where = (p || state.project)?.name, pushed = true) {
  if (!notifyOn() || !("Notification" in window) || Notification.permission !== "granted") return;
  if (!wanted("goal.attention")) return;
  if (document.visibilityState === "visible" && document.hasFocus()) return;
  if (pushed && state.pushOn) return;
  // The project it's about, as it was when the notification came: the user
  // may switch projects before clicking it.
  const proj = p || state.project;
  show(`${what}: ${g.title}`, where, detail, `dash-goal-${g.id}`, proj, () => {
    window.focus();
    (async () => {
      // On the all-projects board an open task's project is state.project, its goals not loaded.
      if (proj && (state.all || projectKey(proj) !== projectKey(state.project))) await selectProject(proj);
      await showGoal(g.id);
    })().catch(fail);
  });
}
// show shows a notification about project p (none: Dash's own), with its
// icon, and where and detail on the body's lines.
function show(head, where, detail, tag, p, open) {
  projectIconURL(p).then((icon) => {
    const n = new Notification(head, { body: [where, detail].filter(Boolean).join("\n"), tag, icon, silent: false });
    n.onclick = () => { n.close(); open(); };
  }).catch((e) => console.warn("notification", e));
}

// A notification about project p shows its icon, which projecticon.js draws
// (as sw.js does the pushed ones'); Dash's own icon without a project.
function projectIconURL(p) {
  if (!p) return Promise.resolve(ProjectIcon.DASH_ICON);
  const src = p.icon ? on(p.prefix || "", `/api/uploads/${p.icon}`) : "";
  const initial = [...(p.name || "")][0]?.toUpperCase() || "";
  return ProjectIcon.iconURL(src, initial, p.color || "", drawIcon);
}
async function drawIcon(src, initial, color) {
  const c = document.createElement("canvas");
  c.width = c.height = ProjectIcon.ICON_PX;
  const g = c.getContext("2d");
  ProjectIcon.clip(g);
  if (src) {
    try {
      // The upload needs the session: an <img> of the same origin sends it.
      const img = new Image();
      img.src = src;
      await img.decode();
      ProjectIcon.coverImage(g, img, img.naturalWidth, img.naturalHeight);
      return c.toDataURL("image/png");
    } catch { /* gone, or not an image it can draw: the initial */ }
  }
  if (!initial) return ProjectIcon.DASH_ICON;
  ProjectIcon.drawInitial(g, initial, color);
  return c.toDataURL("image/png");
}
// The events the user wants pushed (Account → Notifications); null until
// known, or on an older hub: all of them.
function wanted(kind) { return !kind || !state.pushEvents || state.pushEvents.has(kind); }
// othersTask reports whether t's event is about another member's task
// while the user hears of their own only (Account → Notifications → Tasks).
// Tasks Dash made (created_by 0) or whose creator's account is gone (-1)
// are everyone's.
const TASK_EVENTS = new Set(["task.review", "task.failed", "task.merged", "permission.needed"]);
function othersTask(kind, t) {
  if (!TASK_EVENTS.has(kind) || state.pushTasks !== "mine") return false;
  const by = t?.created_by || 0;
  return by > 0 && by !== state.me?.user?.id;
}
async function loadPushEvents() {
  try {
    const v = await api("GET", "/api/me/notifications");
    state.pushEvents = new Set(v.settings.push);
    state.pushTasks = v.settings.tasks || null;
  } catch { state.pushEvents = state.pushTasks = null; }
}
export async function toggleNotifications() {
  if (notifyOn()) {
    await setNotify(false);
    toast("Notifications off");
  } else {
    // Without pushes, notifications stay on while Dash is open.
    const pushed = await setNotify(true);
    loadPushEvents();
    toast(pushed
      ? "Notifications on: you'll hear about what you chose in Account → Notifications, even with Dash closed"
      : "Notifications on: you'll hear about reviews, failures and approvals while Dash is in the background");
  }
  renderProjectList();
}

// ---- Web Push: notifications while Dash is closed (pushsub.js)
export async function testPush() {
  await pushTest();
  toast("Test notification sent", { tone: "ok" });
}
// Notifications on: keep this browser subscribed to pushes, in the org it's in now.
if (notifyOn()) {
  pushSubscribe().catch((e) => console.warn("web push", e));
  loadPushEvents();
}
// A click on a pushed notification while Dash is open: go to its task, by
// a link into the app (routes.js), older ones too.
onPushOpen((url) => go(url).catch(fail));
// renderTitle draws the tab title: how many things wait for you, in every
// project, as the Needs you badge counts them (needs.js renderNeeds), and
// the open project.
export function renderTitle() {
  const waiting = state.needs.list.length;
  const base = state.all ? "All projects | Dash" : state.project ? `${state.project.name} | Dash` : "Dash";
  document.title = waiting ? `(${waiting}) ${base}` : base;
}
