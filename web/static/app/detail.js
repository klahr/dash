import { shortSHA } from "../commitnav.js";
import { renderMarkdown } from "../editor.js";
import { isParent, showParent } from "./parents.js";
import { $, $$, dateText, dateTimeText, h, ib, ico, keepFocus, money, plural, webURL, whenText } from "./dom.js";
import { desktop } from "./viewport.js";
import "./detailpane.js"; // fills and names #d-close, a .pane-close
import { api } from "./api.js";
import { ask, attempt, copy, fail, leave, toast } from "./dialogs.js";
import { attachThumb } from "./attachments.js";
import { statusLabel, state } from "./state.js";
import { BUSY, approvable, autoTag, buildsOnMeta, busyTodos, closable, closeTodo, closedNoChanges, canMergePR, whileBusy, doneMeta, conflictMeta, mergePR, mergeStepMeta, depMeta, hasPriority, prChecksEl, prChecksTitle, prReviewTag, prStatus, prTone, waitsOnGitHub } from "./branches.js";
import { goalChip } from "./goals.js";
import { editable, openTodoForm } from "./todos.js";
import { editPrompt, endInline, inlineEdits, renderInline } from "./inlineedit.js";
import { canPreview, hidePreview, previewButton, previewOf, pv, renderPreview, stopPreview } from "./preview.js";
import { canRework, popMenu, refreshPane, renderPane, renderReworkBox, revertTodo, reviewTodo, reworkTodo } from "./drawmode.js";
import { runnerName } from "./runners.js";
import { fetchChanges, renderChecks, renderPerms } from "./review.js";
import { renderTodoChatMode, todoChat } from "./chat.js";
import { renderRunStats } from "./runstats.js";
import { renderHints } from "./hints.js";
import { loadTodoChat, renderChatPane } from "./chatpane.js";
import { allProject } from "./allboard.js";
import { renderTryButton } from "./try.js";
import { shellBlocked, startProc } from "./terminal.js";
import { closeCommit } from "./history.js";
import { PRIORITY_LEVELS, clearPriority, priorityLevel } from "./dnd.js";
import { linkToCard } from "./planning.js";
import { agentCan, agentTitle, cantSay } from "./agents.js";
import { projectAgent } from "../groups.js";
import { creator } from "./people.js";
import { avatar } from "./avatar.js";
import { changed, linkTo } from "./routes.js";
import { projectKey } from "./events.js";
import { selectProject } from "./projects.js";
import { deleteBody, renderDetailTags, renderFinding } from "./tags.js";
import { cap, sentence } from "../textcase.js";

// ------------------------------------------------------------------ detail
// On a desktop's Board the panel lies beside the board, as a list's detail
// pane does (.detail-beside): the board narrows to keep the card opened in
// sight, marked as selected, and another card swaps the pane. Elsewhere (over
// another page) it is modal, with a scrim, and on a phone full screen: the
// rest of the app is inert while it is open. Closing it returns focus to what
// opened it.
let detailOpener = null;
// A toast's action that opens a task. A toast outlives a switch of project:
// Open goes back to the task's project (the one shown when the toast came) first.
export function openTodo(id) {
  const p = state.all ? allProject(state.todos.get(id)?.project_id) : state.project;
  return { label: "Open", run: async () => {
    if (!state.todos.has(id) && p && (state.all || projectKey(p) !== projectKey(state.project))) await selectProject(p);
    return openDetail(id);
  } };
}
export const detailBackground = () => [".topbar", ".sidebar", ".nav", "main", "#chat-pane"].map((s) => $(s)).filter(Boolean);
const setDetailModal = (on) => detailBackground().forEach((el) => { el.inert = on; });

// syncDetailMode lays the open panel out for where it is: beside the board or
// modal. nav.js calls it on every view change, and it runs on crossing the
// desktop breakpoint.
export function syncDetailMode() {
  const open = !!state.detail;
  const beside = open && desktop.matches && state.view === "board";
  $(".app").classList.toggle("detail-beside", beside);
  setDetailModal(open && !beside);
  $("#scrim").hidden = !open || !desktop.matches || beside;
  if (beside) requestAnimationFrame(showSelectedCard);
}

// showSelectedCard scrolls the board to the opened card, once it has narrowed.
function showSelectedCard() {
  $(".todo.selected")?.scrollIntoView({ block: "nearest", inline: "nearest" });
}

// pane: "diff" opens it on the changes (the card's Review chip) instead of the timeline.
export async function openDetail(id, { pane = "timeline" } = {}) {
  // A task that isn't on this board (another project's, or deleted): the
  // pane would keep the last task's content, with its buttons acting on it.
  if (!state.todos.has(id)) {
    toast("That task isn't on this board: open its project to see it", { tone: "error" });
    return;
  }
  // A parent has no pane: it opens on the board instead (parents.js).
  if (isParent(state.todos.get(id))) { showParent(id); return; }
  closeCommit();
  focusTaskProject(state.todos.get(id));
  // Opening another task from inside the panel keeps the original opener.
  const a = document.activeElement;
  if (a && a !== document.body && !$("#detail").contains(a)) detailOpener = a;
  if (state.detail !== id) hidePreview();
  state.detail = id;
  // On a desktop the task's running preview opens beside it.
  if (desktop.matches && previewOf(id)) pv.todo = id;
  state.pane = pane;
  state.diff = "";
  state.diffOpen = new Set();
  $("#detail").hidden = false;
  syncDetailMode();
  renderDetail();
  // On a phone, focus in the composer would raise the keyboard and hide the
  // action bar (Approve, Close…): focus Back there instead.
  if (state.pane === "timeline") (desktop.matches ? todoChat.input : $("#d-close")).focus();
  else $("#d-diff")?.focus({ preventScroll: true });
  $$(".todo.selected").forEach((e) => e.classList.remove("selected"));
  $(`.todo[data-id="${id}"]`)?.classList.add("selected");
  $$(".todo[aria-current]").forEach((e) => e.removeAttribute("aria-current"));
  $(`.todo[data-id="${id}"]`)?.setAttribute("aria-current", "true");
  changed("push");
  await Promise.all([loadDiff(), loadTodoChat()]).catch(fail);
}

export function closeDetail() {
  endInline();
  // Only the task's preview: a commit's (the Run's window, History's) isn't
  // the task's to close, and closing it here would undo a Run that opened it
  // and then left the Board.
  if (pv.todo) hidePreview();
  const id = state.detail;
  const wasOpen = id && !$("#detail").hidden;
  state.detail = null;
  focusTaskProject(null);
  if (id) changed("close");
  const hide = () => { if (!state.detail) { $("#detail").hidden = true; $("#scrim").hidden = true; } };
  if (wasOpen) leave($("#detail"), "closing", hide); else hide();
  $$(".todo.selected").forEach((e) => e.classList.remove("selected"));
  $$(".todo[aria-current]").forEach((e) => e.removeAttribute("aria-current"));
  syncDetailMode();
  const opener = detailOpener;
  detailOpener = null;
  // Only take focus back if it was in the panel (or lost); a close caused by
  // something else (switching project, a dialog) leaves focus where it is.
  if (!wasOpen) return;
  const a = document.activeElement;
  if (a && a !== document.body && !$("#detail").contains(a)) return;
  const back = opener?.isConnected && !opener.closest("[hidden]") ? opener : $(`.todo[data-id="${id}"]`);
  back?.focus({ preventScroll: false });
}
$("#d-close").addEventListener("click", closeDetail);

// focusTaskProject: on the all-projects board, the open task's project is
// state.project while its pane is open (t; null when it closes), so the
// pane, its actions and the chat act in the task's own project.
function focusTaskProject(t) {
  if (!state.all) return;
  const p = t ? allProject(t.project_id) : null;
  if (p === state.project) return;
  state.project = p;
  renderChatPane(); // the project chat follows the open task
  renderTryButton();
}
// Copy link: the task's URL (routes.js), which opens it for anyone who can see the project.
export const taskLink = (id) => linkTo({ view: "board", task: id }, state.project);
$("#d-link").addEventListener("click", () => { if (state.detail) copy(taskLink(state.detail), "Link copied"); });
$("#scrim").addEventListener("click", closeDetail);
// Inline editing (desktop) and the phone's task form differ: redraw on crossing the breakpoint.
desktop.addEventListener("change", () => { if (state.detail) { syncDetailMode(); renderDetail(); } });
// Esc closes the panel in palette.js: not in a field (but the empty composer),
// where it only leaves the field, nor while it cancels an IME composition.

// Each loadDiff takes a number: only the latest one's answer is shown, so an
// older diff that comes back last doesn't replace a newer one.
let diffSeq = 0;
export async function loadDiff() {
  const seq = ++diffSeq;
  const id = state.detail;
  const t = state.todos.get(id);
  if (!t?.worktree) { state.diff = ""; state.diffSince = null; renderPane(); return; }
  const { text, since } = await fetchChanges(t).catch((e) => ({ text: `Error: ${e.message}`, since: null }));
  if (seq !== diffSeq || state.detail !== id) return;
  state.diff = text;
  state.diffSince = since && { ...since, todo: id };
  renderPane();
}

// createdBy names who created task t in its pane: "Created by Dash" for one
// Dash made, nothing when their account was deleted or they left the org
// (nor without an org, where there are no people to name).
function createdBy(t) {
  if (!state.me?.org) return null;
  if (!t.created_by) return h("span", { class: "created-by" }, "Created by Dash");
  const u = creator(t);
  if (!u) return null;
  return h("span", { class: "created-by" }, avatar(u), `Created by ${u.username}`);
}

// ------------------------------------------------------------------ live in
// A merged task of a project with environments says where it is live:
// "Live in production since 4 Nov 2026", from the project's deploy records
// (GET /deploys/live, read at most every 30s per project).
const liveCache = new Map(); // project id → { at, tasks, loading }
const LIVE_FOR = 30000;

function liveMeta(t) {
  if (t.status !== "merged") return null;
  const p = state.projects.find((x) => x.id === t.project_id);
  if (!p?.environments?.length) return null;
  const c = liveCache.get(p.id);
  if (!c || (Date.now() - c.at > LIVE_FOR && !c.loading)) {
    const next = { at: Date.now(), tasks: c?.tasks || {}, loading: true };
    liveCache.set(p.id, next);
    api("GET", `/api/projects/${p.id}/deploys/live`, null, p.prefix || "")
      .then((res) => { next.tasks = res?.tasks || {}; })
      .catch(() => {})
      .finally(() => { next.loading = false; if (state.detail === t.id) renderDetail(); });
  }
  const lives = liveCache.get(p.id).tasks[t.id] || [];
  if (!lives.length) return null;
  // Production if it is live there, else the environment furthest along.
  const l = lives.find((x) => x.environment === "production" || x.environment === "prod") || lives.at(-1);
  const all = lives.map((x) => `${x.environment} since ${dateTimeText(x.since)}`).join("\n");
  return h("span", { class: "live-tag", title: `Live in ${all}` }, `Live in ${l.environment} since ${dateText(l.since)}`);
}

// A deploy going live changes where tasks are live: read it again.
export function forgetLive(projectID) { liveCache.delete(projectID); }

// agentMeta says which agent task t ran with (model.Todo.Agent), when its
// project falls back to other agents or it isn't the project's own.
function agentMeta(t) {
  const p = state.project;
  if (!t.agent || (!p?.agent_fallback?.length && t.agent === projectAgent(p))) return null;
  const verb = t.status === "in_progress" ? "Running" : "Ran";
  const fellBack = t.agent !== projectAgent(p);
  return h("span", {
    class: fellBack ? "agent-tag fallback" : "agent-tag",
    title: fellBack ? `${agentTitle(projectAgent(p))}, this project's agent, wasn't ready on any runner, so this run used the next agent in the project's agent order.` : "This project's own agent",
  }, `${verb} with ${agentTitle(t.agent)}`);
}

let promptFold = ""; // the task the prompt was last folded for

// firstLine is the prompt's first line with text, as plain words: without a
// heading's #, a list's bullet, a quote's > or emphasis marks.
function firstLine(md) {
  const line = (md || "").split("\n").map((l) => l.trim()).find((l) => l && !/^(```|~~~|---+$|\*\*\*+$)/.test(l)) || "";
  return line.replace(/^(#{1,6}\s+|>\s*|[-*+]\s+(\[[ xX]\]\s+)?|\d+[.)]\s+)/, "")
    .replace(/!?\[([^\]]*)\]\([^)]*\)/g, "$1").replace(/[*_`~]+/g, "").trim();
}
export function renderDetail() {
  const t = state.todos.get(state.detail);
  if (!t) return;
  $("#d-meta").replaceChildren(...[
    h("span", { class: `status s-${t.status}` }, statusLabel(t)),
    t.worktree ? h("span", { class: "branch" }, t.worktree.branch) : null,
    mergeStepMeta(t),
    doneMeta(t),
    goalChip(t),
    createdBy(t),
    hasPriority(t) && !inlineEdits(t) ? h("span", {}, `${PRIORITY_LEVELS[priorityLevel(t.priority)]} priority`) : null, // else an editable field below
    depMeta(t),
    buildsOnMeta(t),
    conflictMeta(t),
    agentMeta(t),
    t.prefers?.length ? h("span", { class: "meta-chip prefer-chip", title: `Prefers a runner with ${t.prefers.join(", ")}: it waits up to ${preferWaitMinutes(t)} min for a free one, then runs on any runner` }, ico("computer"), `Prefers ${t.prefers.join(", ")}`) : null,
    t.runs ? h("span", {}, `${plural(t.runs, "run")}${t.cost_usd ? ` · ≈${money(t.cost_usd)}` : ""}`) : null,
    t.auto_fixes ? h("span", {}, `Fixed automatically ${t.auto_fixes}×`) : null,
    t.status === "queued" && t.start_now ? h("span", { class: "start-now-tag", title: "It starts as soon as a lane is free, while the queue waits for the weekly pace. A usage limit or a paused queue still holds it back." }, "Starts now, despite the pace") : null,
    t.status === "in_progress" && t.started_now ? h("span", { class: "start-now-tag", title: "This run counts toward usage, so the queue may wait a little longer for the pace afterwards." }, "Started now, despite the pace") : null,
    t.pr ? h("a", { class: "pr-link", href: webURL(t.pr.url) || null, target: "_blank", rel: "noopener" }, `Pull request #${t.pr.number}${t.pr.state === "OPEN" ? "" : ` · ${t.pr.state.toLowerCase()}`}`) : null,
    waitsOnGitHub(t) ? prReviewTag(t.pr) : null,
    waitsOnGitHub(t) ? h("span", { class: `pr-status ${prTone(prStatus(t.pr))}`, title: prChecksTitle(t.pr) }, prStatus(t.pr)) : null,
    waitsOnGitHub(t) ? prChecksEl(t.pr) : null,
    t.merged_commit ? h("span", { class: "branch", title: t.merged_commit }, shortSHA(t.merged_commit)) : null,
    autoTag(t),
    liveMeta(t),
    t.revert ? (webURL(t.revert.pr_url)
      ? h("a", { class: "revert-tag", href: t.revert.pr_url, target: "_blank", rel: "noopener" }, "Revert pull request")
      : h("span", { class: "revert-tag", title: t.revert.commit }, "Reverted")) : null,
  ].filter(Boolean));
  renderDetailTags(t);
  renderFinding(t);
  const gallery = $("#d-attach");
  gallery.hidden = !t.attachments?.length;
  gallery.replaceChildren(...(t.attachments || []).map((a) => attachThumb(a)));
  renderRunStats(t);
  renderChecks(t); // after the run stats: it shows or hides the fold they share
  renderPerms();
  $("#d-prompt").replaceChildren(
    ib({ type: "button", class: "btn small copy-prompt", title: "Copy the raw markdown", onclick: attempt(() => copy(t.prompt, "Prompt copied")) }, "copy", "Copy"),
    ...(inlineEdits(t) ? [ib({ type: "button", class: "btn small copy-prompt edit-prompt", title: "Edit the instructions here (or click them; e)", onclick: () => editPrompt() }, "edit", "Edit")] : []),
    h("div", { class: "md", innerHTML: renderMarkdown(t.prompt) }),
    ...(t.feedback?.length ? [h("ol", { class: "feedback-list" }, t.feedback.map((f) => h("li", { class: "md", innerHTML: renderMarkdown(f) })))] : []));
  $("#d-prompt-first").textContent = firstLine(t.prompt);
  // Folded to its first line each time a task opens; Show unfolds it.
  if (promptFold !== t.id) { promptFold = t.id; $("#d-prompt-wrap").open = false; }
  const why = t.error ? cap(t.error) + (t.resumable && t.runner && agentCan(state.project, "resume") ? ` — retry to continue on ${runnerName(t.runner)}, where its session is kept.` : "")
    : prefersWait(t) ? `${preferWaitText(t)}. It runs on any runner after ${preferWaitMinutes(t)} min, or now with Start now.`
    : t.status === "queued" && t.waiting ? sentence(t.waiting) : "";
  $("#d-error").hidden = !why;
  $("#d-error").textContent = why;
  // Dash set its runner back to Any when its owners changed: say so until a runner is picked again.
  $("#d-runon-note").hidden = !t.run_on_note;
  $("#d-runon-note").textContent = t.run_on_note || "";
  renderActions(t);
  renderTodoChatMode(t);
  refreshPane();
  renderPreview();
  renderReworkBox();
  renderInline(t);
}

export function renderActions(t) {
  fillActions($("#d-actions"), t);
  renderHints();
}

// fillActions puts task t's buttons for where it stands (Approve, Rework…,
// Retry…) in box: the task pane's action bar, or Needs you's pane
// (needs.js), where project is t's project, not always the one open, and
// taskPane is false: Preview and Edit, which work in the task pane, are left out.
export function fillActions(box, t, { project = state.project, taskPane = true } = {}) {
  const prefix = project?.prefix || "";
  // The whole bar is disabled while a request is in flight (busyTodos), also
  // when the task's update redraws it first: a double click on Queue sends
  // Queue once, not Queue and then Move to drafts in the same spot.
  const post = (verb, body, msg) => attempt(async () => {
    if (await whileBusy(t, VERB_BUSY[verb] || "Working…", () => api("POST", `/api/todos/${t.id}/${verb}`, body, prefix)) === BUSY) return;
    toast(msg);
  });
  // data-focus: the button's name across redraws (keepFocus), without a count.
  const b = (icon, label, onclick, cls = "") => ib({ class: `btn ${cls}`, onclick, "data-focus": `${icon}:${label.replace(/ \(\d+\)/, "")}` }, icon, label);
  const rework = attempt(() => reworkTodo(t, "", project));
  // With comments on the diff waiting, Rework sends them: it says how many.
  const comments = ((state.todos.get(t.id) || t).comments || []).length;
  const reworkButton = () => comments ? b("redo", `Send rework (${comments})…`, rework, "primary") : b("redo", "Rework…", rework);
  // On a desktop the task is edited in the pane itself (⋯ has the full form).
  const edit = () => desktop.matches || !taskPane ? null : b("edit", "Edit", () => openTodoForm(t));
  const btns = [];
  switch (t.status) {
    case "draft":
      btns.push(edit(), b("queue", "Queue", post("enqueue", null, "Queued"), "primary grow"));
      break;
    case "queued":
      btns.push(edit(), b("inbox", "Move to drafts", post("cancel", null, "Moved to drafts"), "grow"));
      if (t.paused) btns.push(b("play", "Resume", post("resume", null, "Resumed"), "primary grow"));
      else if (canStartNow(t) && (pacing(t) || goesAfter(t) || prefersWait(t))) btns.push(startNowButton(t, post));
      break;
    case "in_progress":
      if (!t.paused) {
        // Pausing keeps the session to go on with: an agent that can't resume one would start over.
        const pause = b("pause", "Pause", post("pause", null, "Pausing"));
        if (!agentCan(project, "resume")) {
          pause.disabled = true;
          pause.title = `${cantSay(project, "resume")}, so a paused task would start over. Stop it instead.`;
        }
        btns.push(pause);
      }
      btns.push(b("stop", "Stop", post("cancel", null, "Stopping"), "danger grow"));
      break;
    case "review":
      if (t.reviewing) {
        btns.push(h("span", { class: "btn grow reviewing" }, ico("eye"), "Claude is reviewing…"));
        break;
      }
      // Changed no files: nothing to merge. Ask for changes · Close.
      if (closable(t)) {
        btns.push(b("redo", "Ask for changes…", rework));
        btns.push(b("check", "Close", attempt(() => closeTodo(t, project)), "review grow"));
        break;
      }
      // Preview · Rework · Approve (Claude's review is on the card and in ⋯)
      if (taskPane && canPreview(t)) btns.push(previewButton(t));
      btns.push(reworkButton());
      if (approvable(t)) {
        btns.push(b("check", "Approve", attempt(async () => {
          if (await whileBusy(t, waitsOnGitHub(t) ? "Pushing…" : "Merging…", () => api("POST", `/api/todos/${t.id}/approve`, null, prefix)) === BUSY) return;
          // Approved: the task pane it was approved in closes (if it still shows t).
          if (taskPane && state.detail === t.id) closeDetail();
          toast(waitsOnGitHub(t) ? "Pushing the pull request again" : "Approved — merging");
        }), "review grow"));
      } else if (canMergePR(t)) {
        btns.push(h("a", { class: "btn", href: webURL(t.pr.url) || null, target: "_blank", rel: "noopener", title: `Open pull request #${t.pr.number} on GitHub` }, ico("external"), "GitHub"));
        btns.push(b("merge", "Merge pull request", attempt(() => mergePR(t, project)), "review grow"));
      } else {
        // Reviewed on GitHub: a review asking for changes comes back to Claude.
        btns.push(h("a", { class: "btn primary grow", href: webURL(t.pr.url) || null, target: "_blank", rel: "noopener", title: "Review, approve or close it on GitHub" },
          ico("external"), `Review PR #${t.pr.number} on GitHub`));
      }
      break;
    case "merging":
      if (t.pr) btns.push(h("a", { class: "btn primary grow", href: webURL(t.pr.url) || null, target: "_blank", rel: "noopener" }, ico("external"), `Open pull request #${t.pr.number}`));
      break;
    case "failed":
      btns.push(t.worktree ? reworkButton() : edit());
      btns.push(t.worktree && t.error?.startsWith("merge:")
        ? b("merge", "Retry merge", post("approve", null, "Merging again"), "review grow")
        : retryButton(t, b, post, project));
      break;
    case "merged":
      if (!t.revert && !closedNoChanges(t)) btns.push(b("undo", "Revert…", attempt(() => revertTodo(t)), "grow"));
      break;
  }
  if (busyTodos.has(t.id)) disableWhileBusy(box, btns, busyTodos.get(t.id));
  else box.removeAttribute("aria-busy");
  // A button pressed from the keyboard keeps the focus through the busy
  // redraw and the task's update; one that is gone (Queue became Move to
  // drafts) passes it to the bar's main button, the last.
  keepFocus(box, barKey, () => box.replaceChildren(...btns.filter(Boolean)),
    () => [...box.querySelectorAll("button:not(:disabled), a[href]")].at(-1));
}
const barKey = (el) => el.dataset.focus || el.textContent.trim();

// What the main button says while post's request for a verb is in flight.
const VERB_BUSY = { enqueue: "Queueing…", cancel: "Moving…", resume: "Resuming…", pause: "Pausing…", approve: "Merging…", "start-now": "Starting…" };

// disableWhileBusy disables the pane's buttons (in box) while a request for
// the task is in flight (busyTodos), with label on the main one (the last).
function disableWhileBusy(box, btns, label) {
  const els = btns.filter(Boolean);
  for (const el of els) {
    if (el.tagName === "A") { el.setAttribute("aria-disabled", "true"); el.tabIndex = -1; el.classList.add("is-disabled"); }
    else el.disabled = true;
  }
  const main = els.at(-1);
  if (main?.tagName === "BUTTON") main.lastChild.textContent = label;
  box.setAttribute("aria-busy", "true");
}

// retryButton queues failed task t again. One its runner can resume
// continues there, in the session that runner kept.
function retryButton(t, b, post, project) {
  if (t.cap_hit) {
    // Stopped at its spending cap: Retry raises the cap for this task, once.
    const step = project?.spending?.task_usd || t.cap_hit;
    const next = Math.max(t.cost_usd || 0, t.cap_hit) + step;
    const btn = b("redo", "Retry", post("enqueue", null, `Queued again, with a ${money(next)} cap`), "primary grow");
    btn.title = `Raises this task's spending cap to ${money(next)}, once, and queues it again`;
    return btn;
  }
  const btn = b("redo", "Retry", post("enqueue", null, "Queued again"), "primary grow");
  if (!agentCan(project, "resume")) btn.title = `Starts over with the full task: ${cantSay(project, "resume")}`;
  else if (t.resumable && t.runner) btn.title = `Continues on ${runnerName(t.runner)}, where its session is kept`;
  return btn;
}

// pacing reports whether queued task t waits for the weekly pace: the
// queue's (or, on a hub, your account's), or its runners' as its waiting
// reason says.
export const pacing = (t) => !!state.usage?.pacing || /to stay on pace/.test(t.waiting || "");
// goesAfter reports whether queued task t waits for another task that names
// the same files to go first (the dispatcher's waiting reason says so).
export const goesAfter = (t) => t.status === "queued" && !t.paused && /\bto go first\b/.test(t.waiting || "");
// prefersWait reports whether queued task t waits for a free runner with
// the labels it prefers (t.prefers; the dispatcher's waiting reason says so).
export const prefersWait = (t) => t.status === "queued" && !t.paused && !t.start_now && /^waiting for a preferred runner\b/.test(t.waiting || "");
// preferWaitText says what queued task t waits for, and since when: "Waiting for a runner with gpu since 14:05";
// short, for a card: "Waiting for gpu since 14:05".
export const preferWaitText = (t, short = false) => `Waiting for ${short ? "" : "a runner with "}${(t.prefers || []).join(", ")}${t.queued_at ? ` since ${whenText(t.queued_at)}` : ""}`;
// preferWaitMinutes is how long task t waits for a runner it prefers: its own wait, else its project's, else 15.
const preferWaitMinutes = (t) => t.prefer_wait || state.projects?.find((p) => p.id === t.project_id)?.prefer_wait || state.project?.prefer_wait || 15;
export const startNowHelp = "Start this task as soon as a lane is free, despite the weekly pace; the other tasks keep following it. "
  + "Its run counts toward usage, so the queue may wait a little longer afterwards.";
// canStartNow: Start now is offered for a queued task that isn't paused or already started now.
export const canStartNow = (t) => t.status === "queued" && !t.paused && !t.start_now;
// startNow starts queued task t as soon as a lane is free, despite the pace.
export const startNow = (t) => api("POST", `/api/todos/${t.id}/start-now`)
  .then(() => toast(goesAfter(t) ? "Starting now, beside the task it waited for" : prefersWait(t) ? "Starting now, on any free runner" : "Starting now, despite the pace"));

// startNowButton starts a queued task now, while the queue waits for the
// weekly pace or the task waits for another to go first (it is shown only
// then; ⋯ always has it).
function startNowButton(t, post) {
  if (prefersWait(t)) {
    const why = `${preferWaitText(t)}. Start now runs it on any free runner for this run, without waiting for one with ${(t.prefers || []).join(", ")}.`;
    return ib({ class: "btn primary grow", title: why, onclick: attempt(() => whileBusy(t, VERB_BUSY["start-now"], () => startNow(t))) }, "play", "Start now");
  }
  if (goesAfter(t)) {
    const why = `${cap(t.waiting)}. Start now runs it beside that task anyway; they may then conflict when they merge, which Dash sends back to Claude to fix.`;
    return ib({ class: "btn primary grow", title: why, onclick: attempt(() => whileBusy(t, VERB_BUSY["start-now"], () => startNow(t))) }, "play", "Start now");
  }
  const why = `${cap(state.usage?.pacing && state.usage.reason ? state.usage.reason : t.waiting || "The queue waits for the weekly pace")}. ${startNowHelp}`;
  return ib({ class: "btn primary grow", title: why, onclick: attempt(() => whileBusy(t, VERB_BUSY["start-now"], () => startNow(t))) }, "play", "Start now");
}

$("#d-more").addEventListener("click", attempt(async (e) => {
  const t = state.todos.get(state.detail);
  if (!t) return;
  const btn = e.currentTarget;
  // A task of a runner's own project has its worktree on that runner, reached
  // through it like the project; a hub task's is on the runner that ran it.
  const here = !t.runner && !!state.project?.prefix;
  const settled = !["in_progress", "merging"].includes(t.status);
  const edit = [], worktree = [], organise = [], danger = [];
  if (desktop.matches && editable(t)) edit.push(["edit", "Edit in the full form", () => openTodoForm(t)]);
  if (canStartNow(t)) edit.push(["play", "Start now", () => startNow(t)]);
  if (t.status === "review" && !t.reviewing && here) edit.push(["eye", "Review with Claude", reviewTodo]);
  if (settled && t.worktree && here && state.project?.test_command) edit.push(["check", "Run the tests again", () => api("POST", `/api/todos/${t.id}/test`).then(() => toast("Running tests…"))]);
  if (settled && hasPriority(t)) edit.push(["x", "Clear priority", () => clearPriority(t)]);

  if (t.worktree && (here || (t.remote_id && !shellBlocked(state.project, t.runner))) && ["review", "failed"].includes(t.status)) {
    worktree.push(["terminal", "Open shell in this worktree", () => startProc({ kind: "pty", todo_id: t.id })]);
  }
  if (settled && t.worktree) {
    if (here) worktree.push(["code", "Open worktree in editor", () => api("POST", `/api/todos/${t.id}/open`).then(() => toast("Opening in your editor"))]);
    worktree.push(["copy", `Copy branch name (${t.worktree.branch})`, () => copy(t.worktree.branch, "Branch name copied")]);
    if (here) worktree.push(["copy", "Copy worktree path", () => copy(t.worktree.path, "Path copied")]);
  }
  if (previewOf(t.id)) worktree.push(["stop", "Stop the live preview", () => stopPreview(t.id)]);
  if (webURL(t.pr?.url)) worktree.push(["external", `Open pull request #${t.pr.number}`, () => window.open(t.pr.url, "_blank", "noopener")]);

  if (settled) organise.push(["copy", "Duplicate as a new draft", () => api("POST", `/api/todos/${t.id}/duplicate`).then(() => toast("Duplicated as a draft"))]);
  // Planning is the hub's: its cards link to the tasks it has.
  if (!state.project?.prefix) organise.push(["plan", "Link to a planning card…", () => linkToCard("task", t.id)]);
  if (todoChat.history.length && state.detail === t.id) danger.push(["x", "Clear this task's chat…", () => todoChat.clear(), { danger: true }]);

  if (t.status === "merged" && !t.revert && !closedNoChanges(t) && here) danger.push(["undo", "Revert…", () => revertTodo(t), { danger: true }]);
  if (settled) {
    danger.push(["trash", "Delete task…", async () => {
      if (await ask({ title: "Delete this task?", body: deleteBody(t), ok: "Delete", danger: true })) {
        await api("DELETE", `/api/todos/${t.id}`);
        closeDetail();
        toast("Task deleted");
      }
    }, { danger: true }]);
  }
  await popMenu(btn, [edit, worktree, organise, danger]);
}));

