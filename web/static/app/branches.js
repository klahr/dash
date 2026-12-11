import { setStatus } from "./status.js";
import { cap, sentence } from "../textcase.js";
import { $, $$, avatar, dateTimeText, focusName, h, ib, ico, keepFocus, plural, rovingKey, searchBox, webURL } from "./dom.js";
import { ago, agoText, byTime, clockText } from "../time.js";
import * as store from "./store.js";
import { api, here, on } from "./api.js";
import { EASE, art, ask, attempt, busy, deferWithUndo, disableGroup, pendingUndo, reduceMotion, toast } from "./dialogs.js";
import { clip } from "./attachments.js";
import { DAY, LANES, state, taskProject } from "./state.js";
import { baseBranch, projectKey } from "./events.js";
import { openNewProject, renderProjectHeader, renderProjectList } from "./projects.js";
import { landsOnGitHub, loadUnpushed, pushBar } from "./board.js";
import { activityNodes } from "./activity.js";
import { canStartNow, closeDetail, goesAfter, openDetail, pacing, preferWaitText, prefersWait, renderActions, renderDetail, startNow } from "./detail.js";
import { canPreview, previewOf, previewTag, previewTodo } from "./preview.js";
import { shotThumb } from "./screenshots.js";
import { plusMinus, reviewTodo } from "./drawmode.js";
import { cardProgress } from "./review.js";
import { renderRunnerStatus, runnerName, welcomeScreen } from "./runners.js";
import { updateNeedsYou } from "./notifications.js";
import { loadRemote } from "./origin.js";
import { loadGraph } from "./history.js";
import { loadFiles } from "./files.js";
import { PRIORITY_LEVELS, drag, priorityLevel } from "./dnd.js";
import { hoverCard } from "./hovercard.js";
import { openQuickAdd } from "./todos.js";
import { tokenTag } from "./runstats.js";
import { keys, laneHidden, todoKey } from "./vim.js";
import { desktop } from "./viewport.js";
import { wireLaneSwipe } from "./swipe.js";
import { chatPage } from "./nav.js";
import { goalChip, renderGoalFilter, showAllGoals, waitingGoals } from "./goals.js";
import { creator, mineOn, multiMember, myID, people, setMine } from "./people.js";
import { isQuestion } from "./chatparts.js";
import { groupAllBtn } from "./groupcombine.js";
import { boardFilter, filtering, onBoard, pickBox, picked, renderCombineBar, renderTagFilter, setSearch, startPicking, tagRow } from "./tags.js";
import { groupOf, groupOpen, headLanes, isParent, laneCount, nested, parentCard, setForcedOpen, setHeads } from "./parents.js";
import { groupColor, nestLane } from "../grouplogic.js";
import { plainText } from "../markdown.js";
import { servesProject } from "../groups.js";
import { ALL_KEY, allEmpty, allProjects, allShows, cardClass, grouping, olderNote, projectHead, projectLabel, renderAllBar, rowFolded, shownProjects, swimHead, swimRows } from "./allboard.js";

// ------------------------------------------------------------------ branches
// The open switcher's GET /branches answer, for the project it was opened on.
let branchSheet = null;

async function openBranches() {
  const p = state.project;
  if (!p) return;
  branchSheet = { p, res: null, fetching: !!p.remote_url };
  $("#branch-filter").value = "";
  renderBranches();
  $("#branch-sheet").showModal();
  $("#branch-filter").focus();
  await loadBranches(false); // the refs as they are, at once
  if (p.remote_url) await loadBranches(true); // then with origin's latest
}

async function loadBranches(fetch) {
  const s = branchSheet;
  if (!s) return;
  let ok = false;
  try {
    const res = await api("GET", `/api/projects/${s.p.id}/branches${fetch ? "?fetch=1" : ""}`, null, s.p.prefix || "");
    ok = true;
    if (branchSheet !== s) return;
    s.res = res;
  } finally {
    // The fetch is over when it ran, or when the first load failed (the fetch won't follow).
    if (branchSheet === s && (fetch || !ok)) s.fetching = false;
    if (branchSheet === s) renderBranches();
  }
}

function renderBranches() {
  const s = branchSheet;
  if (!s) return;
  const p = state.project?.id === s.p.id ? state.project : s.p, res = s.res;
  const cur = res?.current || baseBranch(p), def = res?.default || p.default_branch;
  const off = cur !== def;
  $("#branch-intro").replaceChildren("New tasks start from ", h("code", {}, cur), " and land on it",
    ...(off ? [" instead of the default branch ", h("code", {}, def), ". Tasks already started keep the branch they started from."] : [", the default branch."]));
  $("#branch-loading").hidden = !s.fetching;
  $("#branch-loading").textContent = res?.fetch_error ? `Couldn't fetch from origin: ${res.fetch_error}` : "Fetching branches from origin…";
  if (res?.fetch_error) $("#branch-loading").hidden = false;

  // The current branch's standing against the default one, and its pull request.
  const box = $("#branch-current");
  box.hidden = !off;
  if (off) {
    const parts = [];
    if (res) parts.push(res.ahead ? `${plural(res.ahead, "commit")} ahead of ${def}` : `Nothing ${def} doesn't have yet`);
    if (res?.behind) parts.push(`${res.behind} behind`);
    let action;
    if (res?.pr) {
      action = h("a", { class: "btn primary", href: webURL(res.pr.url) || null, target: "_blank", rel: "noopener" }, ico("external"), `Pull request #${res.pr.number}`);
    } else {
      const why = !p.remote_url ? "The project has no GitHub repository" : res && !res.ahead ? `${cur} has nothing to merge into ${def} yet` : "";
      action = ib({ type: "button", class: "btn primary", id: "branch-pr", disabled: !!why || !res, title: why || `Push ${cur} and open a pull request into ${def}`,
        onclick: attempt((e) => createBranchPR(e.currentTarget)) }, "pr", `Create pull request into ${def}`);
    }
    box.replaceChildren(
      h("div", { class: "branch-current-head" }, ico("branch"), h("code", {}, cur), h("span", { class: "hint" }, parts.join(", "))),
      h("div", { class: "branch-current-actions" }, action,
        ib({ type: "button", class: "btn", onclick: attempt(() => switchBranch(def)) }, "undo", `Back to ${def}`)));
  }

  // Every branch, filtered by what's typed; a name that isn't one offers to create it.
  const q = $("#branch-filter").value.trim();
  const list = branchList(s, cur);
  const shown = list.filter((b) => !q || b.name.toLowerCase().includes(q.toLowerCase()));
  const items = shown.map((b) => {
    const tags = [b.name === def && "default", b.name === cur && "current", !b.local && "on origin"].filter(Boolean);
    return h("li", {}, h("button", {
      type: "button", class: "branch-item", "aria-current": b.name === cur ? "true" : "false",
      onclick: attempt(() => b.name !== cur && switchBranch(b.name)),
    }, ico(b.name === cur ? "check" : "branch"), h("span", { class: "branch-item-name" }, b.name),
    ...tags.map((t) => h("span", { class: `branch-tag ${t.replace(/ /g, "-")}` }, cap(t)))));
  });
  if (q && res && !list.some((b) => b.name === q)) {
    items.push(h("li", {}, ib({ type: "button", class: "branch-item branch-create", onclick: attempt(() => switchBranch(q, true)) },
      "plus", h("span", {}, "Create branch ", h("code", {}, q), " from ", h("code", {}, cur)))));
  }
  if (!items.length) items.push(h("li", { class: "hint" }, "No branches match."));
  $("#branch-list").replaceChildren(...items);
}

// The switcher's branches: GET /branches' answer, or just the current branch
// until it comes (or when it failed).
const branchList = (s, cur) => s.res?.branches || [{ name: cur, local: true }];

// Point new tasks at another branch (creating it from the current one with create).
// One at a time: while a switch is sent, the list's buttons are locked and
// another switch (a double click, Enter in the filter) does nothing.
let switching = false;
async function switchBranch(name, create = false) {
  if (switching) return;
  const old = branchSheet?.p || state.project;
  switching = true;
  let saved;
  try {
    saved = await busy($$("#branch-list button, #branch-current button:not(#branch-pr)"),
      () => api("PUT", `/api/projects/${old.id}/branch`, { branch: name, create }, old.prefix || ""));
  } finally {
    switching = false;
  }
  const p = { ...saved, machine: old.machine, prefix: old.prefix };
  if (projectKey(state.project) === projectKey(old)) state.project = p;
  state.projects = state.projects.map((x) => (projectKey(x) === projectKey(old) ? p : x));
  $("#branch-sheet").close();
  renderProjectHeader();
  renderProjectList();
  toast(create ? `Created ${name}` : "", { head: `New tasks land on ${baseBranch(p)}`, icon: "branch" });
  if (projectKey(state.project) !== projectKey(p)) return;
  state.unpushed = 0;
  state.unpushedTodos = null;
  await Promise.all([loadUnpushed(), loadRemote(true), state.view === "history" && loadGraph(), state.view === "files" && loadFiles()]);
}

// Push the working branch and open its pull request into the default branch.
async function createBranchPR(btn) {
  const s = branchSheet;
  if (!s) return;
  await busy(btn, async () => {
    const pr = await api("POST", `/api/projects/${s.p.id}/branch/pr`, {}, s.p.prefix || "");
    if (branchSheet === s && s.res) { s.res.pr = pr; renderBranches(); }
    toast(`Pull request #${pr.number} is open`, { head: "Pull request created", icon: "pr", action: webURL(pr.url) ? { label: "Open", run: () => window.open(pr.url, "_blank", "noopener") } : null });
  });
}

$("#pm-branch").addEventListener("click", attempt(openBranches));
$("#branch-filter").addEventListener("input", renderBranches);
$("#branch-filter").addEventListener("keydown", (e) => {
  if (e.key !== "Enter" || e.isComposing) return;
  e.preventDefault();
  const q = e.currentTarget.value.trim(), s = branchSheet;
  if (!q || !s) return;
  const cur = s.res?.current || baseBranch(s.p);
  const names = branchList(s, cur).map((b) => b.name);
  const match = names.includes(q) ? q : names.filter((n) => n.toLowerCase().includes(q.toLowerCase()));
  if (typeof match === "string") { if (match !== cur) attempt(() => switchBranch(match))(); }
  else if (match.length === 1) attempt(() => switchBranch(match[0]))();
  // Until the branches are known, a name that matches none may still be one: don't offer to create it.
  else if (!match.length && s.res) attempt(async () => {
    // Enter on a name that matches no branch would make one: ask first.
    if (await ask({ title: `Create the branch ${q}?`, body: `It starts from ${cur || "the current branch"}, and new tasks land on it.`, ok: "Create branch" })) await switchBranch(q, true);
  })();
});
$("#branch-sheet").addEventListener("close", () => { branchSheet = null; });

export const title = (t) => t.title || t.prompt.split("\n")[0];
// Queue order: prioritised tasks first, lower before higher, oldest first
// among equals; then those without a priority (null), oldest first.
export const hasPriority = (t) => t.priority != null;
export const byPriority = (a, b) => (hasPriority(b) - hasPriority(a)) || (a.priority ?? 0) - (b.priority ?? 0) || byTime(a.created_at, b.created_at);

const isOld = (t) => t.status === "merged" && Date.now() - new Date(t.finished_at || t.updated_at) > DAY;

// laneItems is the board's tasks by lane, as shown: only the goal filtered
// to, if any, only the user's own with Mine on, and only those the tag
// filter and search let through. A group (parents.js) shows in every lane
// it has tasks in: its header where its first task there would be, followed
// by its tasks there while it is open (nestLane), so a task is a row of its
// own for the keyboard and the drag. A group with no tasks to show is a
// header in Drafts.
// all: every task, as the review count and priorities need, without groups.
export function laneItems(all = false) {
  const out = Object.fromEntries(LANES.map((l) => [l.key, []]));
  const mine = mineOn() && myID();
  const passes = (t) => {
    if (!state.showOld && isOld(t)) return false;
    if (!all && state.all && !allShows(t.project_id)) return false; // the Projects filter (allboard.js)
    if (!all && state.goalFilter && t.goal_id !== state.goalFilter) return false;
    if (!all && mine && t.created_by !== mine) return false;
    return true;
  };
  const shown = new Set(); // groups with a task shown
  const opened = new Set(); // groups a filter match inside opens
  const parents = [];
  for (const x of state.todos.values()) {
    const t = shownTodo(x);
    if (isParent(t)) {
      if (!all && t.status === "draft") parents.push(t);
      continue;
    }
    if (!passes(t)) continue;
    const p = all ? null : groupOf(t);
    if (p) {
      // A task in a group shows when it matches the filters, or its group does.
      const hit = onBoard(t);
      if (!hit && !onBoard(p)) continue;
      shown.add(p.id);
      if (hit && filtering()) opened.add(p.id);
    } else if (!all && !onBoard(t)) continue;
    const lane = LANES.find((l) => l.statuses.includes(t.status));
    if (lane) out[lane.key].push(t);
  }
  // A group with no task shown is a header in Drafts, only while it matches
  // the filters itself (and nothing filters to a goal or the user's own tasks).
  for (const p of parents) {
    if (!shown.has(p.id) && onBoard(p) && !state.goalFilter && !mine && !(state.all && !allShows(p.project_id))) out.draft.push(p);
  }
  for (const k in out) {
    out[k].sort(k === "done" ? (a, b) => byTime(b.updated_at, a.updated_at) : k === "merging" ? byMergeQueue : byPriority);
  }
  if (all) return out;
  setForcedOpen(opened);
  const heads = {};
  for (const k in out) ({ items: out[k], heads: heads[k] } = nestLane(out[k], groupOf, (p) => groupOpen(p.id, k)));
  setHeads(heads);
  return out;
}

export function renderBoard() {
  if (drag.active) return; // don't rebuild under the user's finger; we re-render on drop
  cancelAnimationFrame(boardFrame);
  boardFrame = 0;
  const before = flipFirst();
  renderBoardNow();
  syncBoardEdges();
  syncRunClocks();
  flipPlay(before);
  hoverCard.sync();
  for (const f of afterBoardRender) f();
}

// afterBoardRender: what to run after each render of the board, which follows
// every change to the tasks and their permission requests (voice mode's data
// pane, voicemode.js).
export const afterBoardRender = new Set();

// scheduleBoard is renderBoard for live events: the board is drawn once in
// the next frame, however many tasks changed before it (on the all-projects
// board, saves from every project arrive one after another).
let boardFrame = 0;
export function scheduleBoard() {
  if (!boardFrame) boardFrame = requestAnimationFrame(() => { boardFrame = 0; renderBoard(); });
}

// On a desktop the columns scroll sideways when they don't fit: the board's
// edges are shaded where there is more of it (.more-left, .more-right).
function syncBoardEdges() {
  const b = $("#board");
  const room = b.scrollWidth - b.clientWidth;
  b.classList.toggle("more-left", desktop.matches && b.scrollLeft > 1);
  b.classList.toggle("more-right", desktop.matches && b.scrollLeft < room - 1);
}
$("#board").addEventListener("scroll", syncBoardEdges, { passive: true });
new ResizeObserver(syncBoardEdges).observe($("#board"));

// FLIP: cards glide from where they were to where they are now, so a live
// status change reads as movement instead of a jump. New cards fade in.
// Only cards on screen move; on a board of more than FLIP_MAX cards none
// do, as measuring them all would cost more than the motion is worth.
const FLIP_MAX = 150;
const onScreen = (r) => r.width > 0 && r.bottom > 0 && r.right > 0 && r.top < innerHeight && r.left < innerWidth;
// flipFirst is where each card is now: its rect, or null when off screen
// (nothing, when there is nothing to animate).
function flipFirst() {
  const els = $$(".todo[data-id]");
  if (!boardRendered || reduceMotion.matches || els.length > FLIP_MAX) return null;
  const m = new Map();
  for (const el of els) {
    const r = el.getBoundingClientRect();
    m.set(flipKey(el), !r.width || onScreen(r) ? r : null); // width 0: in a hidden lane (mobile)
  }
  return m;
}
// flipKey names a card across renders: a task's id; a group's header, which
// shows in several columns, its id and column (data-flip).
const flipKey = (el) => el.dataset.flip || el.dataset.id;
let boardRendered = false;
function flipPlay(before) {
  boardRendered = true;
  if (!before) return;
  const els = $$(".todo[data-id]");
  if (els.length > FLIP_MAX) return;
  for (const el of els) {
    const was = before.get(flipKey(el));
    if (was === null) continue; // off screen before
    const now = el.getBoundingClientRect();
    if (!onScreen(now)) continue; // off screen, or in a hidden lane (mobile)
    if (!was || !was.width) {
      el.animate([{ opacity: 0, transform: "scale(.97)" }, { opacity: 1, transform: "none" }], { duration: 240, easing: EASE });
      continue;
    }
    const dx = was.left - now.left, dy = was.top - now.top;
    if (Math.abs(dx) + Math.abs(dy) < 1) continue;
    el.animate([{ transform: `translate(${dx}px, ${dy}px)` }, { transform: "none" }], { duration: 320, easing: EASE });
  }
}

// Example tasks for a project's first: generic and safe on any repository.
// A click opens New task with the text filled in, to edit before queueing.
const FIRST_TASKS = [
  "Add a README section on how to build, run and test this project.",
  "Run the tests and fix any that fail.",
  "Add tests for the code that has the fewest.",
  "Fix typos and broken links in the docs.",
];

// The board of a project with no tasks yet (compare welcomeScreen).
function firstTaskScreen() {
  return [
    h("p", { class: "empty-title" }, "Add your first task"),
    h("p", {}, "Say what Claude should do, in plain words. Or start from one of these:"),
    h("ul", { class: "first-tasks" }, ...FIRST_TASKS.map((text) => h("li", {},
      h("button", { type: "button", class: "first-task", onclick: () => openQuickAdd([text]) }, text)))),
    h("div", { class: "empty-actions" },
      ib({ class: "btn primary", onclick: () => openQuickAdd() }, "plus", "New task")),
    h("ol", { class: "steps welcome-steps" },
      h("li", {}, h("strong", {}, "It runs in its own worktree, "), "so several tasks can run at once."),
      h("li", {}, h("strong", {}, "It lands in Review. "), "Read the diff and click a line to comment on it."),
      h("li", {}, h("strong", {}, "Rework… or Approve. "), "Rework sends it back with your comments; Approve merges it.")),
  ];
}

// mixedIndex: in Group by project, each card's place in its lane across
// every project (laneItems' order), which the keyboard's cursor counts in.
let mixedIndex = null;

function renderBoardNow() {
  const items = laneItems();
  renderMergeStatus();
  // The hub doesn't run tasks itself: with no runners yet it can't do
  // anything with a board, and its home is the welcome screen, projects or not.
  if ((!state.project && !state.all) || (state.all && !allProjects().length) || state.runners?.length === 0 || state.runners === undefined) { renderNoBoard(); return; }
  renderBoardChrome();
  // A project with no tasks at all, once they are in: how to start and what
  // comes after, instead of empty columns. The header (New task) stays. On
  // the all-projects board: none in any project shown, or every one hidden.
  if (state.all) {
    if (state.todosOf === ALL_KEY && (!shownProjects().length || ![...state.todos.values()].some((t) => allShows(t.project_id)))) { renderAllEmpty(); return; }
  } else if (!state.todos.size && state.todosOf === projectKey(state.project)) { renderFirstTask(); return; }
  followNewTask(items);
  // Mobile opens on whatever needs attention first.
  if (!state.lane || laneHidden(state.lane)) {
    state.lane = ["review", "in_progress", "queued", "draft"].find((k) => items[k].length) || "queued";
  }
  const board = $("#board");
  const scrolled = colScrolls(board), sizes = cardSizes(board);
  const anchor = pageAnchor(board);
  board.style.minHeight = ""; // keepPageAnchor holds it again, as far as it is still needed
  board.classList.toggle("swim", grouping());
  if (grouping()) {
    // Group by project: a row per project (a swimlane), each with the columns.
    const rows = swimRows(items, state.lane);
    mixedIndex = new Map(Object.values(items).flatMap((list) => list.map((t, i) => [t.id, i])));
    renderLaneTabs(items, rows.length);
    // A collapsed row is its head only: no columns, so no cards to drop on.
    keepFocus(board, boardKey, () => board.replaceChildren(...rows.map((r, gi) => {
      const folded = rowFolded(r.p.id), cols = `swim-cols-${gi}`;
      return h("section", {
        class: `swimlane${folded ? " folded" : ""}`, "data-project": r.p.id, style: r.p.color ? `--project: ${r.p.color}` : null, "aria-label": r.p.name,
      }, swimHead(r, cols, (p) => openQuickAdd([], p)),
      h("div", { class: "swim-cols", id: cols, hidden: folded }, folded ? null : LANES.map((l, li) => laneColumn(l, li, r.items[l.key], gi))));
    })), boardFallback);
    if (!rows.length) board.append(h("p", { class: "empty-lane hint" }, `Nothing in ${LANES.find((l) => l.key === state.lane)?.label || "this lane"}.`));
  } else {
    mixedIndex = null;
    renderLaneTabs(items);
    // Desktop: a minimized column stays in its place as a thin strip with its
    // name and count (.col-strip), which expands it again.
    keepFocus(board, boardKey, () => board.replaceChildren(...LANES.map((l, li) => laneColumn(l, li, items[l.key]))), boardFallback);
  }
  keepCardSizes(board, sizes);
  restoreColScrolls(board, scrolled);
  showLaneTab($(".lane-tab[aria-selected=true]"));
  keepPageAnchor(board, anchor);
  renderReviewBadge();
}

// pageAnchor is the cards on screen from the top, under the board's header,
// and where each is, while the page itself is scrolled down a lane (a phone,
// where the page scrolls and not .col-body). Redrawing the lane tabs and the
// cards moves the page (the browser's scroll anchoring loses its anchor in
// them), so keepPageAnchor puts the first of them that is still there back
// where it was (the top one may be the card just approved, now in another
// lane). Near the end of a lane a card that leaves makes the page shorter
// than where it is scrolled to, and the cards above would move down: the
// board then keeps the height that takes (min-height), until the page is
// scrolled back up (trimPageHold) or a redraw no longer needs it.
function pageAnchor(board) {
  if (scrollY < 1) return null;
  const head = $("#board-head").getBoundingClientRect().bottom, x = board.getBoundingClientRect().left + board.clientWidth / 2;
  const cards = new Map();
  for (let y = head + 1; y < innerHeight; y += 24) {
    const card = document.elementFromPoint(x, y)?.closest("#board .todo[data-id]");
    if (card && !cards.has(flipKey(card))) cards.set(flipKey(card), card.getBoundingClientRect().top);
  }
  return cards.size ? cards : null;
}
function keepPageAnchor(board, anchor) {
  if (!anchor) return;
  const now = new Map($$(".todo[data-id]", board).map((el) => [flipKey(el), el]));
  for (const [key, top] of anchor) {
    const el = now.get(key);
    if (!el?.getBoundingClientRect().width) continue; // gone, or in a lane now hidden
    // Scroll it back; where the page is too short for that, hold the board
    // taller by what is missing and scroll again (the sizes are rounded, so
    // what is missing is measured, not worked out).
    for (let i = 0; i < 4; i++) {
      const dy = el.getBoundingClientRect().top - top;
      if (Math.abs(dy) < 1) return;
      if (i) board.style.minHeight = `${Math.ceil(board.getBoundingClientRect().height + dy)}px`;
      scrollBy(0, dy);
    }
    return;
  }
}
// trimPageHold gives back the height keepPageAnchor holds, as the page is
// scrolled up from it.
function trimPageHold() {
  const board = $("#board"), held = parseFloat(board?.style.minHeight);
  if (!held) return;
  const page = document.scrollingElement, spare = page.scrollHeight - page.clientHeight - scrollY;
  if (spare <= 8) return; // not by the last pixels: the sizes are rounded, and trimming those would move the page
  const keep = held - (spare - 4);
  board.style.minHeight = `${Math.max(0, keep)}px`;
  if (keep <= 0 || board.getBoundingClientRect().height > keep + 1) board.style.minHeight = ""; // its cards are taller than that
}
addEventListener("scroll", trimPageHold, { passive: true });

// showLaneTab scrolls the lane tabs sideways to the chosen one. Only
// sideways: scrollIntoView would also scroll the page, as the tabs are sticky.
function showLaneTab(tab) {
  const strip = tab?.parentElement;
  if (!strip) return;
  const r = tab.getBoundingClientRect(), s = strip.getBoundingClientRect();
  if (!r.width) return; // hidden (a desktop shows columns, not tabs)
  if (r.left < s.left) strip.scrollLeft -= s.left - r.left;
  else if (r.right > s.right) strip.scrollLeft += r.right - s.right;
}

// colScrolls is how far each column on the board is scrolled, by its id, so
// a redraw (a task queued, any live change) leaves the columns where they
// were instead of back at the top (restoreColScrolls). A column scrolled to
// its end that a card left (approved, say) is shorter than that: it is padded
// by what is missing, so its cards stay where they were, and gives the
// padding back as it is scrolled up.
function colScrolls(board) {
  const m = new Map();
  for (const b of board.querySelectorAll("section[data-lane] > .col-body")) if (b.scrollTop) m.set(b.parentElement.id, b.scrollTop);
  return m;
}
function restoreColScrolls(board, m) {
  for (const [id, top] of m) {
    const b = board.querySelector(`#${CSS.escape(id)} > .col-body`);
    if (!b) continue;
    b.scrollTop = top;
    const base = parseFloat(getComputedStyle(b).paddingBottom) || 0;
    let pad = top - b.scrollTop;
    if (pad < 1) continue;
    b.style.paddingBottom = `${base + pad}px`;
    b.scrollTop = top;
    b.addEventListener("scroll", () => {
      const spare = b.scrollHeight - b.clientHeight - b.scrollTop;
      if (!pad || spare < 1) return;
      pad = Math.max(0, pad - spare);
      b.style.paddingBottom = pad ? `${base + pad}px` : "";
    }, { passive: true });
  }
}

// cardSizes is each card's height before a redraw, by flipKey. A card off
// screen isn't laid out (content-visibility, style.css): until it has been
// shown it is as tall as a typical card, and a redraw makes every card anew.
// keepCardSizes gives each new card its old one's height for that, so the
// columns keep their heights and restoreColScrolls the cards in view. The
// height kept is the content's (contain-intrinsic-size's box), without the
// padding and borders.
function cardSizes(board) {
  const m = new Map();
  for (const el of board.querySelectorAll(".todo[data-id]")) {
    const hgt = el.getBoundingClientRect().height; // not offsetHeight: rounded, many cards add up
    if (!hgt) continue; // in a hidden lane (mobile)
    const cs = getComputedStyle(el);
    const box = parseFloat(cs.paddingTop) + parseFloat(cs.paddingBottom) + parseFloat(cs.borderTopWidth) + parseFloat(cs.borderBottomWidth);
    m.set(flipKey(el), Math.max(0, hgt - box));
  }
  return m;
}
function keepCardSizes(board, m) {
  if (!m.size) return;
  for (const el of board.querySelectorAll(".todo[data-id]")) {
    const hgt = m.get(flipKey(el));
    if (hgt != null) el.style.containIntrinsicBlockSize = `auto ${hgt}px`;
  }
}

// boardKey names a focused control on the board across redraws (keepFocus):
// a card's by the card's id, the rest by their row (Group by project) and lane.
function boardKey(el) {
  const card = el.closest(".todo[data-id]");
  if (card) return `card:${card.dataset.id}:${el === card ? "" : focusName(el)}`;
  return `${el.closest(".swimlane")?.dataset.project || ""}:${el.closest("[data-lane]")?.dataset.lane || ""}:${focusName(el)}`;
}
// boardFallback: a card's control that is gone (Approve, once merging) passes
// the focus to the card's title, which opens it.
function boardFallback(key) {
  const id = /^card:([^:]*):/.exec(key)?.[1];
  return id == null ? null : $(`#board .todo[data-id="${CSS.escape(id)}"] .todo-open`);
}

// renderAllEmpty: the all-projects board with no task to show (allEmpty).
function renderAllEmpty() {
  const empty = $("#board-empty");
  $("#board").replaceChildren();
  $("#board").style.minHeight = "";
  $("#board").classList.remove("swim");
  $("#lane-tabs").replaceChildren();
  empty.replaceChildren(...allEmpty(() => openQuickAdd()));
  empty.hidden = false;
  renderReviewBadge();
}

// renderNoBoard puts the board away, for no project or a hub with no
// runners yet, and says what to do first.
function renderNoBoard() {
  const empty = $("#board-empty");
  $("#board").replaceChildren();
  $("#board").style.minHeight = "";
  $("#lane-tabs").replaceChildren();
  $("#board-head").hidden = true;
  $("#board-filters").hidden = true;
  $("#combine-bar").hidden = true;
  $("#project-filter").hidden = $("#all-group").hidden = true;
  $("#runner-banner").hidden = true;
  // Until the projects and runners are in, don't flash a welcome, a board
  // or "create your first project" that one of the others then replaces.
  empty.hidden = !state.projectsLoaded || state.runners === undefined;
  if (empty.hidden) return;
  // A hub with no runners yet: welcome, and explain how to add one first.
  if (state.runners?.length === 0) { empty.replaceChildren(...welcomeScreen()); return; }
  empty.replaceChildren(
    // Optional illustration: save as web/static/img/empty-board.webp, 960x720 (4:3). Hidden if missing.
    // Convert: magick in.png -resize 960x720^ -gravity center -extent 960x720 -quality 85 web/static/img/empty-board.webp
    // Files are embedded in the binary: rebuild and restart dash afterwards.
    art("/img/empty-board.webp", 480, 360),
    h("p", { class: "empty-title" }, "Create your first project"),
    h("p", {}, "A project is a git repository. Every task runs in its own worktree, so several can run at once."),
    h("div", { class: "empty-actions" },
      ib({ class: "btn primary", onclick: () => openNewProject() }, "plus", "Add project")));
}

// renderBoardChrome draws what sits above the columns: the runner status,
// the filters, the search and the combine bar.
function renderBoardChrome() {
  $("#board-empty").hidden = true;
  $("#board-head").hidden = false;
  renderRunnerStatus();
  renderGoalFilter();
  renderMineFilter();
  const tagged = renderTagFilter();
  const projects = renderAllBar(laneItems(true));
  // The filters show only while there is something to filter.
  $("#board-filters").hidden = $("#goal-filter").hidden && $("#mine-filter").hidden && !tagged && !projects;
  renderBoardSearch();
  renderCombineBar();
}

// renderFirstTask shows a project with no tasks how to add its first.
function renderFirstTask() {
  const empty = $("#board-empty");
  $("#board").replaceChildren();
  $("#board").style.minHeight = "";
  $("#lane-tabs").replaceChildren();
  empty.replaceChildren(...firstTaskScreen());
  empty.hidden = false;
  renderReviewBadge(); // goals and questions can wait for you with no tasks
}

// followNewTask: a task just added may already have moved on (a queued task
// picked up at once is Running): follow it rather than show its old lane empty.
function followNewTask(items) {
  const f = state.follow;
  if (f && (Date.now() > f.until || state.lane !== f.lane)) state.follow = null;
  else if (f && !items[state.lane]?.length) {
    const t = f.ids.map((id) => state.todos.get(id)).find(Boolean);
    const lane = t && LANES.find((l) => l.statuses.includes(t.status))?.key;
    if (lane && lane !== state.lane) state.lane = f.lane = lane;
  }
}

// renderLaneTabs draws the lane tabs (a phone's, one column at a time). They
// are a tablist: each tab controls its column, and only the chosen one is in
// the Tab order (the arrows move between them, laneTabsKey). A tab focused
// before this render keeps the focus in its new button.
function renderLaneTabs(items, rows = 1) {
  const tabFocus = document.activeElement?.closest?.("#lane-tabs .lane-tab")?.dataset.lane;
  $("#lane-tabs").replaceChildren(...LANES.map((l) => h("button", {
    type: "button", role: "tab", id: `lane-tab-${l.key}`, "aria-controls": Array.from({ length: Math.max(rows, 1) }, (_, gi) => laneId(l.key, gi)).join(" "),
    class: `lane-tab s-${l.key === "done" ? "merged" : l.key}`, "data-lane": l.key, hidden: laneHidden(l.key),
    "aria-selected": String(state.lane === l.key), tabindex: state.lane === l.key ? "0" : "-1", "data-count": laneCount(l.key, items[l.key]),
    onclick: () => { state.lane = l.key; renderBoard(); },
  }, l.label, h("span", { class: "n" }, laneCount(l.key, items[l.key])))));
  if (tabFocus) $(`#lane-tab-${tabFocus}`)?.focus();
}

// laneId is the id of lane key's column in Group by project's gi-th row
// (the board's only one without it).
const laneId = (key, gi = 0) => (gi ? `lane-${key}-${gi}` : `lane-${key}`);

// laneColumn is lane l's column (the li-th) with its tasks, items; in Group
// by project, in the gi-th project's row.
function laneColumn(l, li, items, gi = 0) {
  const collapsed = state.collapsed.has(l.key);
  // Drafts' Select and Group, and Delete merged, act in one project.
  const one = !state.all;
  const n = laneCount(l.key, items);
  // What Select and Group & combine take: the lane's tasks shown (not the
  // groups' headers).
  const tasks = items.filter((t) => !isParent(t) && l.statuses.includes(t.status));
  return h("section", {
    "data-lane": l.key, hidden: laneHidden(l.key), id: laneId(l.key, gi), role: "tabpanel", "aria-labelledby": `lane-tab-${l.key}`,
    class: `col s-${l.key === "done" ? "merged" : l.key}${state.lane === l.key ? " active" : ""}${keys.active && keys.cur.lane === li ? " cursor" : ""}${collapsed ? " collapsed" : ""}`,
  },
  collapsed ? h("button", {
    type: "button", class: "col-strip", "aria-expanded": "false", "aria-label": `${l.label}, ${n}: expand`,
    title: `Expand ${l.label}`, onclick: () => toggleCollapsed(l.key),
  }, h("span", { class: "n" }, n), h("span", { class: "col-label" }, l.label)) : null,
  h("header", { class: "col-head" },
    h("span", { class: "col-label" }, l.label), h("span", { class: "n" }, n),
    ib({ class: "icon-btn col-toggle", title: `Minimize ${l.label}`, "aria-label": `Minimize ${l.label}`, onclick: () => toggleCollapsed(l.key) }, "minimize")),
  h("div", { class: "col-body" },
    l.key === "done" ? pushBar() : null,
    items.length ? h("ol", { class: "cards" }, items.map((t, ri) => cardItem(t, li, mixedIndex?.get(t.id) ?? ri, items[ri + 1]))) : null,
    l.key === "draft" && one ? selectBtn(tasks) : null,
    l.key === "draft" && one ? groupAllBtn(tasks) : null,
    l.key === "done" && !gi ? oldToggle() : null,
    l.key === "done" && !gi ? olderNote() : null,
    l.key === "done" && one ? clearDoneBtn() : null));
}

// cardItem is the list item of task t's card, the ri-th of lane li: a
// group's header (open: data-open, its tasks' items following with
// data-parent, the last one with .last), or a task's. next is the item
// after it, to mark the last task under a header.
function cardItem(t, li, ri, next) {
  const atCursor = keys.active && keys.cur.lane === li && keys.cur.row === ri;
  if (isParent(t)) {
    const lane = LANES[li].key;
    const cls = atCursor ? " cursor" : "";
    // A new name is typed in one header: the group's first.
    const edit = headLanes(t.id)[0] === lane;
    return h("li", { class: "parent-item", "data-id": t.id, "data-open": groupOpen(t.id, lane) ? "true" : null }, parentCard(t, lane, cls, edit));
  }
  if (nested(t)) {
    const last = !next || next.parent_id !== t.parent_id || isParent(next);
    // The line it hangs off is in its group's colour (style.css); its card isn't.
    return h("li", { class: `child-item${last ? " last" : ""}`, style: groupColor(t.parent_id), "data-id": t.id, "data-parent": t.parent_id }, todoRow(t, li, ri));
  }
  return h("li", { "data-id": t.id }, todoRow(t, li, ri));
}

// The Board's badge: what waits on you, and Needs you's count.
function renderReviewBadge() {
  // What needs you counts every task, whatever the board is filtered to.
  const every = laneItems(true);
  updateNeedsYou(every);

  const goals = waitingGoals().length;
  const review = every.review.length + state.perms.length + goals;
  const badge = $("#review-badge");
  if (String(review) !== badge.dataset.n && review && !reduceMotion.matches) {
    badge.animate([{ transform: "scale(1.35)" }, { transform: "scale(1)" }], { duration: 260, easing: EASE });
  }
  badge.hidden = !review;
  badge.dataset.n = review;
  // The count on a phone (and a folded sidebar); on a desktop the breakdown in words.
  const questions = state.perms.filter(isQuestion).length, approvals = state.perms.length - questions;
  const parts = [every.review.length && `${every.review.length} review`, approvals && plural(approvals, "approval"),
    questions && plural(questions, "question")].filter(Boolean);
  badge.replaceChildren(h("span", { class: "rb-n", "aria-hidden": "true" }, String(review)),
    h("span", { class: "rb-text" }, parts.join(" · ")));
  // The words leave the goals to the row under Board (a button of its own, so
  // keys reach it): with only goals waiting the desktop's badge has no words.
  badge.classList.toggle("goals-only", !parts.length);
  const goalsRow = $("#review-goals");
  goalsRow.hidden = !goals;
  goalsRow.textContent = goals ? `${plural(goals, "goal")} waiting for you` : "";
  badge.title = [every.review.length && `${every.review.length} to review`, approvals && `${approvals} waiting for approval`,
    questions && `${plural(questions, "question")} for you`,
    goals && `${plural(goals, "goal")} waiting for you`].filter(Boolean).join(" · ");
  renderBoardDot(review);
}

// Lane tabs: Left/Right move to the next shown lane and pick it, Home/End to
// the first and last. Stopped here, so the board's own h/l keys don't move too.
function laneTabsKey(e) {
  const t = rovingKey(e, $$("#lane-tabs .lane-tab").filter((x) => !x.hidden));
  if (!t) return;
  e.stopPropagation();
  state.lane = t.dataset.lane;
  t.focus();
  renderBoard();
}
$("#lane-tabs").addEventListener("keydown", laneTabsKey);

// The row under Board, "2 goals waiting for you", opens Goals with every project's goals.
$("#review-goals").addEventListener("click", showAllGoals);

// The Board button's dot when nothing waits on you: yellow while tasks run or
// merge, green once every task that ran this session has landed in Done.
// Waiting work wins: the review-coloured count above replaces the dot.
// The green dot goes once the board has been looked at, until the next round.
// (Only in memory: after a reload the round is empty, so no dot comes back.)
const boardRun = { project: null, ids: new Set(), seen: false };
function renderBoardDot(waiting) {
  const pid = state.all ? ALL_KEY : state.project?.id ?? null;
  if (boardRun.project !== pid) { boardRun.project = pid; boardRun.ids.clear(); boardRun.seen = false; }
  const active = [...state.todos.values()].filter((t) => t.status === "in_progress" || t.status === "merging");
  // A new run after everything settled starts a fresh round.
  if (active.length && !active.some((t) => boardRun.ids.has(t.id))) { boardRun.ids.clear(); boardRun.seen = false; }
  for (const t of active) boardRun.ids.add(t.id);
  const tracked = [...boardRun.ids].map((id) => state.todos.get(id)).filter(Boolean);
  const done = !active.length && tracked.length > 0 && tracked.every((t) => t.status === "merged");
  if (done && boardShown()) boardRun.seen = true;
  const dot = $("#board-dot");
  dot.hidden = !!waiting || (!active.length && (!done || boardRun.seen));
  dot.classList.toggle("done", !active.length && done);
  // A dot everywhere; its word is for screen readers ("Board running"), hidden visually.
  dot.replaceChildren(h("span", { class: "sr-only" }, active.length ? "running" : "all merged"));
  dot.title = active.length ? `${plural(active.length, "task")} running or merging` : "Every task that ran has merged";
}
// Whether the board is in front of the user: its view, not under the phone's
// chat page, in a tab that isn't hidden.
function boardShown() { return state.view === "board" && !chatPage() && !document.hidden; }
// boardSeen hides a green dot once the board is shown (nav.js calls it on every
// view change). The DOM check first: at startup this module may not have run yet.
export function boardSeen() {
  const dot = $("#board-dot");
  if (!dot || !dot.classList.contains("done") || !boardShown()) return;
  boardRun.seen = true;
  dot.hidden = true;
}
document.addEventListener("visibilitychange", boardSeen);

// ------------------------------------------------------------------ swipe between lanes (phones)
// On a phone the board shows one lane at a time: a horizontal swipe on it
// moves to the next lane (left) or the previous one (right), as the tabs do
// (swipe.js).

// The next shown lane from the current one in direction d (+1/-1), or null
// at the first or last.
function swipeLane(d) {
  const shown = LANES.map((l) => l.key).filter((k) => !laneHidden(k));
  const i = shown.indexOf(state.lane);
  return i < 0 ? null : shown[i + d] ?? null;
}

wireLaneSwipe($("#board"), {
  blocked: () => drag.active,
  next: swipeLane,
  go: (lane) => { state.lane = lane; renderBoard(); },
  activeCol: () => $("#board .col.active"),
});

// ------------------------------------------------------------------ Mine filter
// Only the tasks the signed-in user created; in an org of one it is hidden.
// Like the goal filter, a lane it leaves empty gives way to one with tasks.
export function toggleMine(on = !mineOn()) {
  if (!multiMember() || !myID()) return;
  setMine(on);
  state.lane = null;
  renderBoard();
}

// Shown while it can filter something: someone else made a task here (or it is on).
function renderMineFilter() {
  const btn = $("#mine-filter");
  const on = mineOn();
  const others = [...state.todos.values()].some((t) => t.created_by && t.created_by !== myID());
  btn.hidden = !multiMember() || !myID() || (!on && !others);
  if (btn.hidden) return;
  btn.setAttribute("aria-pressed", String(on));
  const me = people.byId.get(myID()) || { id: myID(), username: state.me?.username, avatar: state.me?.user?.avatar };
  btn.replaceChildren(avatar(me), "Mine");
}
$("#mine-filter").addEventListener("click", () => toggleMine());

// ------------------------------------------------------------------ search
// The magnifier in the board's header opens a field that filters the cards by
// their title and instructions as you type (onBoard in tags.js); Esc clears it.
// It stays open while it holds text.
const boardSearch = searchBox({ input: "#board-search-input", head: "#board-head", button: "#board-search-open", getQ: () => boardFilter.q, setQ: setSearch });
boardSearch.wire();
const renderBoardSearch = boardSearch.render;
// The people arrive after the board's first drawing: draw it again with them.
people.onChange = () => { renderBoard(); if (state.detail) renderDetail(); };

// creatorEl is the face of who created task t, on its card: only in an org
// of several, and not for tasks Dash made or whose creator left.
function creatorEl(t) {
  if (!multiMember()) return null;
  const u = creator(t);
  if (!u) return null;
  return h("span", { class: "todo-creator", title: `Created by ${u.username}` },
    avatar(u), h("span", { class: "sr-only" }, `Created by ${u.username}`));
}

function toggleCollapsed(key) {
  if (!state.collapsed.delete(key)) state.collapsed.add(key);
  store.setJSON("dash.collapsed", [...state.collapsed]);
  renderBoard();
}

function oldToggle() {
  const hidden = [...state.todos.values()].filter(isOld).length;
  if (!hidden && !state.showOld) return null;
  return ib({ class: "link older", onclick: () => { state.showOld = !state.showOld; renderBoard(); } }, state.showOld ? "up" : "down",
    state.showOld ? "Hide merged tasks older than a day" : `Show ${plural(hidden, "older merged task")}`);
}

// Select, at the foot of Drafts: shows every draft's box and the bar, which
// queues or combines the drafts picked (a phone has no hover to show a box).
function selectBtn(drafts) {
  if (drafts.length < 2 || document.body.classList.contains("picking")) return null;
  return ib({ class: "link older select-drafts", onclick: startPicking }, "checks", "Select");
}

// Failed tasks wait in Review to be retried, reworked or deleted, so Delete merged leaves them.
const doneTodos = () => [...state.todos.values()].filter((t) => t.status === "merged");

function clearDoneBtn() {
  if (!doneTodos().length) return null;
  return ib({ class: "link older", onclick: attempt(clearDone) }, "trash", "Delete merged…");
}

async function clearDone() {
  const list = doneTodos();
  if (!list.length) return;
  const unpushed = list.filter((t) => t.status === "merged" && state.unpushedTodos?.has(t.id)).length;
  const n = list.length;
  if (!await ask({ title: unpushed ? `Not all merged tasks are pushed — delete ${n} anyway?` : `Delete ${plural(n, "merged task")}?`,
    body: "Deletes every merged task in this project. This can't be undone." +
      (unpushed ? ` ${unpushed} merged ${unpushed === 1 ? "task hasn't" : "tasks haven't"} been pushed yet. Their changes are not discarded: the commits stay on the local default branch and can still be pushed.` : ""),
    ok: "Delete", danger: true })) return;
  const res = await Promise.allSettled(list.map((t) => api("DELETE", `/api/todos/${t.id}`)));
  if (list.some((t) => t.id === state.detail)) closeDetail();
  const bad = res.filter((r) => r.status === "rejected").length;
  toast(bad ? `Deleted ${n - bad}, ${bad} failed` : `Deleted ${plural(n, "task")}`);
}

// runClock is a running task's stopwatch on its card. One timer ticks every
// clock on the board (syncRunClocks), and stops when none is shown.
function runClock(iso) {
  return h("span", { class: "run-clock", title: runTitle(iso), "data-started": iso },
    ico("stopwatch"), h("span", { class: "run-clock-t" }, clockText(iso)));
}
const runTitle = (iso) => { const a = ago(iso); return `Running for ${a === "now" ? "under a minute" : a}, since ${dateTimeText(iso)}`; };
let runTimer = 0;
function tickRunClocks() {
  const els = $$(".run-clock[data-started]");
  if (!els.length) { clearInterval(runTimer); runTimer = 0; return; }
  if (document.hidden) return;
  for (const el of els) {
    if (!el.offsetParent) continue; // on a hidden lane or view
    el.lastChild.textContent = clockText(el.dataset.started);
    el.title = runTitle(el.dataset.started);
  }
}
function syncRunClocks() {
  const any = !!$(".run-clock[data-started]");
  if (any && !runTimer) runTimer = setInterval(tickRunClocks, 1000);
  else if (!any && runTimer) { clearInterval(runTimer); runTimer = 0; }
}

// doneAt is when a merged or failed task finished: finished_at, or updated_at
// for one that has none (a task synced in from elsewhere).
export const doneAt = (t) => (t.status === "merged" || t.status === "failed") ? (t.finished_at || t.updated_at || "") : "";

// doneMeta is "Merged 3d ago" / "Failed 2h ago" for the task pane; older
// than a week it gives the date itself.
export function doneMeta(t) {
  const at = doneAt(t);
  if (!at || isNaN(new Date(at))) return null;
  const word = closedNoChanges(t) ? "Closed" : t.status === "merged" ? "Merged" : "Failed";
  const text = Date.now() - new Date(at) > 7 * DAY ? dateTimeText(at) : agoText(at);
  return h("time", { datetime: at, title: dateTimeText(at) }, `${word} ${text}`);
}

// A merged todo is pushed once origin has its commit (in "pr" mode, and on
// runners, merging is pushing).
function isPushed(t) {
  const p = taskProject(t);
  if (t.status !== "merged" || closedNoChanges(t) || !p?.remote_url) return false;
  if (landsOnGitHub(p)) return true;
  return !!state.unpushedTodos && !state.unpushedTodos.has(t.id);
}

// depWait tells what a queued todo is waiting for: its dependencies that
// aren't merged yet and the task it builds on while that isn't finished
// (merged or failed), and those of them that failed or are drafts, which
// hold it back until someone acts. Null when nothing holds it back.
function depWait(t) {
  if (t.status !== "queued" || (!t.depends_on?.length && !t.builds_on)) return null;
  const deps = (t.depends_on || []).map((id) => state.todos.get(id)).filter((d) => d && d.status !== "merged");
  const base = t.builds_on && !t.depends_on?.includes(t.builds_on) ? state.todos.get(t.builds_on) : null;
  if (base && base.status !== "merged" && base.status !== "failed") deps.push(base);
  if (!deps.length) return null;
  return { deps, failed: deps.filter((d) => d.status === "failed"), drafts: deps.filter((d) => d.status === "draft") };
}

// A dependency's title (or label) that opens it.
export function depLink(d, label = title(d)) {
  return h("button", {
    type: "button", class: "dep-link", title: `Open “${title(d)}”`,
    onpointerdown: (e) => e.stopPropagation(),
    onclick: (e) => { e.stopPropagation(); openDetail(d.id); },
  }, label);
}

// taskLink is depLink inside running text: a link, which wraps with the
// words around it where a button would drop to a line of its own.
export function taskLink(d, label = title(d)) {
  return h("a", {
    href: "#", class: "dep-link", title: `Open “${title(d)}”`,
    onpointerdown: (e) => e.stopPropagation(),
    onclick: (e) => { e.preventDefault(); e.stopPropagation(); openDetail(d.id); },
  }, label);
}

// "waits for A, B +2", or "waits for A, which failed" when a dependency
// failed (the only case shown as a problem). A draft it waits for has
// Queue both on the card; drafts marks them in the task's pane, which hasn't.
function depLine({ deps, failed }, max = 2, drafts = false) {
  const list = (xs) => [
    ...xs.slice(0, max).flatMap((d, i) => [i ? ", " : "", depLink(d), drafts && d.status === "draft" ? " (draft)" : ""]),
    xs.length > max ? ` +${xs.length - max}` : "",
  ];
  if (failed.length) return ["Waits for ", ...list(failed), ", which failed"];
  return ["Waits for ", ...list(deps)];
}

// queueDepsChip queues the drafts a queued task waits for.
function queueDepsChip(drafts) {
  return cardChip("enqueue-chip", "", "queue", drafts.length > 1 ? `Queue all ${drafts.length + 1}` : "Queue both", async () => {
    for (const d of drafts) await api("POST", `/api/todos/${d.id}/enqueue`);
    toast(`Queued ${drafts.length > 1 ? plural(drafts.length, "task") : title(drafts[0])}`);
  });
}

// The detail view's line about the task t builds on: "Builds on #id title".
export function buildsOnMeta(t) {
  if (!t.builds_on) return null;
  const d = state.todos.get(t.builds_on);
  return h("span", { class: "deps", title: "Its first run continues that task's Claude session" },
    "Builds on ", d ? depLink(d, `#${d.id} ${title(d)}`) : `#${t.builds_on}`);
}

// Conflicts found ahead of the merge queue (t.conflicts) show while the
// task's branch is in play: in progress, in review or merging.
function conflictsOf(t) {
  return ["in_progress", "review", "merging"].includes(t.status) && t.conflicts?.length ? t.conflicts : null;
}

// The other task a link, a conflict or a run log entry names: by its id
// here, or (a runner's record, seen on its hub) by the hub's id.
export function linkedTask(id, hubId) {
  return (id && state.todos.get(id)) || (hubId && state.todos.get(hubId)) || null;
}

const fileList = (fs) => (fs?.length ? fs.join(", ") : "");

// What task t had to do with other tasks, newest first: the conflicts it
// has now, then t.links (conflicts found earlier, conflict notes given and
// got, active_work calls). Each item's parts(who) words it around who, the
// other task (a string, or a link to it).
function interactions(t) {
  const items = [], live = new Set();
  for (const c of conflictsOf(t) || []) {
    if (c.base) continue;
    live.add(c.todo_id || c.name);
    items.push({ o: linkedTask(c.todo_id, c.hub_todo_id), id: c.todo_id, name: c.name, conflict: true,
      parts: (who) => [who, ` also changes ${fileList(c.files)}`] });
  }
  for (const l of [...(t.links || [])].reverse()) {
    if (l.kind === "conflict" && live.has(l.todo_id || l.name)) continue; // a conflict it has now: said above
    const fs = fileList(l.files);
    const parts = {
      conflict: (who) => ["Conflicted with ", who, fs ? ` in ${fs}` : "", ", earlier"],
      note: l.out
        ? (who) => ["Noted ", who, `, behind in the merge queue, of conflicts in ${fs}`]
        : (who) => ["From ", who, `, ahead in the merge queue: conflicts in ${fs}; ${l.delivered ? "sent to Claude" : "noted for Claude's next run"}`],
      active_work: l.out
        ? (who) => ["Checked ", who, `'s work${fs ? ` (${fs})` : ""}`]
        : (who) => [who, ` checked this task's work${fs ? ` (${fs})` : ""}`],
    }[l.kind];
    if (parts) items.push({ o: linkedTask(l.todo_id, l.hub_todo_id), id: l.todo_id, name: l.name, parts });
  }
  return items;
}

// The other task of an interaction, as text and as a link that opens it.
const whoText = (it) => (it.o ? `#${it.o.id} ${title(it.o)}` : it.id ? `#${it.id}${it.name ? ` ${it.name}` : ""}` : it.name || "another task");
const whoNode = (it) => (it.o ? taskLink(it.o, whoText(it)) : whoText(it));
const baseLine = (c) => `Conflicts with ${c.name} in ${fileList(c.files)}`;

// A card's link marker, while the task is active: "↔ Fix login +1" for the
// tasks it conflicts with, got or gave a note, or looked up or was looked
// up by (active_work), which opens the first; all of it on hover. With a
// conflict with the default branch only: "Conflicts with main in foo.go".
function linkTag(t) {
  if (!["queued", "in_progress", "review", "merging"].includes(t.status)) return null;
  const items = interactions(t), base = (conflictsOf(t) || []).filter((c) => c.base);
  if (!items.length && !base.length) return null;
  const hover = [...base.map(baseLine), ...items.map((it) => it.parts(whoText(it)).join(""))].join("\n");
  const cls = base.length || items.some((it) => it.conflict) ? "link-tag conflict-tag" : "link-tag";
  if (!items.length) {
    const c = base[0], fs = c.files || [];
    return h("span", { class: cls, title: `${hover}\nFound ahead of the merge queue` },
      `Conflicts with ${c.name} in ${fs[0] || "files"}${fs.length > 1 ? ` +${fs.length - 1}` : ""}`);
  }
  const others = new Set(items.map((it) => it.o?.id || it.id || it.name));
  const it = items[0], more = others.size > 1 ? ` +${others.size - 1}` : "";
  const label = `↔ ${it.o ? title(it.o) : it.name || `#${it.id}`}${more}`;
  const el = it.o ? depLink(it.o, label) : h("span", {}, label);
  el.classList.add(...cls.split(" "));
  el.title = it.o ? `${hover}\nClick to open “${title(it.o)}”` : hover;
  el.setAttribute("aria-label", `Linked tasks: ${hover}`);
  return el;
}

// The link marker on a row of its own under the card's title and line, so
// it takes no width from them.
function linkRow(t) {
  const tag = linkTag(t);
  return tag ? h("span", { class: "todo-links" }, tag) : null;
}

// The detail view's lines about other tasks: its conflicts with the default
// branch, then every interaction, each with a link to the other task.
export function conflictMeta(t) {
  const items = interactions(t), base = (conflictsOf(t) || []).filter((c) => c.base);
  if (!items.length && !base.length) return null;
  return h("span", { class: "links" },
    ...base.map((c) => h("span", { class: "conflicts", title: "Found ahead of the merge queue by merging the branches without a checkout" },
      "Conflicts with ", h("span", { class: "branch" }, c.name), ` in ${fileList(c.files)}`)),
    ...items.map((it) => h("span", { class: it.conflict ? "conflicts" : null }, "↔ ", ...it.parts(whoNode(it)),
      it.conflict && it.o?.status === "merging" ? " (ahead in the merge queue)" : "")));
}

// The detail view's line about dependencies.
export function depMeta(t) {
  const wait = depWait(t);
  if (wait) return h("span", { class: `deps${wait.failed.length ? " failed" : ""}` }, depLine(wait, 5, true));
  const deps = (t.depends_on || []).map((id) => state.todos.get(id)).filter(Boolean);
  if (!deps.length) return null;
  return h("span", { class: "deps" }, "Depends on ", deps.flatMap((d, i) => [i ? ", " : "", depLink(d)]));
}

// needsOwnRunner reports whether queued task t waits only because none of
// the runners with its project's labels does its people's work: they need a
// runner of their own, or a shared one (dispatch's "no runner of …'s").
export const needsOwnRunner = (t) => t.status === "queued" && !t.paused && /\bno runner of .+ has the labels /.test(t.waiting || "");
// needsOwnRunnerTag is the card's short label for that.
function needsOwnRunnerTag(t) {
  if (!needsOwnRunner(t)) return null;
  const me = myID();
  const mine = me > 0 && (t.created_by === me || t.run_by === me);
  return h("span", { class: "needs-runner-tag", title: sentence(t.waiting) }, mine ? "Needs your runner" : "Needs their runner");
}

// ------------------------------------------------------------------ the merge queue
// t.merge_step is where a merging task is in its project's merge queue (the
// server's model.MergeStep): waiting its turn, or a step of its merge.

const ordinal = (n) => `${n}${["th", "st", "nd", "rd"][(n % 100 >= 11 && n % 100 <= 13) || n % 10 > 3 ? 0 : n % 10]}`;

// mergeRunning reports whether merging task t is being processed by the
// merge queue now (not waiting its turn, for files, to test again, or on
// GitHub).
export function mergeRunning(t) {
  const s = t.status === "merging" && t.merge_step?.step;
  return !!s && s !== "waiting" && s !== "dirty" && s !== "retry" && !(s === "pr" && waitsOnGitHub(t));
}

// mergeStepLine is merging task t's place in the merge queue in words, with
// a link to the task ahead: { parts, cls }, or null when there is nothing
// to say (waiting for files, to test again or on GitHub say so themselves).
export function mergeStepLine(t) {
  const s = t.status === "merging" ? t.merge_step : null;
  if (!s) return null;
  const base = baseBranch(taskProject(t)) || "the default branch";
  if (s.step === "waiting") {
    const ahead = s.ahead ? linkedTask(s.ahead.id) : null;
    const who = ahead ? depLink(ahead) : s.ahead?.name ? h("em", {}, s.ahead.name) : null;
    const place = s.position > 1 ? `${ordinal(s.position)} in line` : "next in line";
    return { cls: "waiting-runner merge-wait", parts: ["Waiting to merge · ", place, ...(who ? [", after ", who] : [])] };
  }
  const words = {
    syncing: "Merging · syncing with origin",
    merging: `Merging · bringing in ${base}`,
    testing: "Merging · running the tests",
    batch: `Merging · tested in a batch of ${s.batch || 2}`,
    landing: `Landing on ${base}`,
    pushing: `Landing on ${base} · pushing to origin`,
    pr: waitsOnGitHub(t) ? "" : "Merging · opening the pull request",
  }[s.step];
  return words ? { cls: "progress merge-now", parts: [words] } : null;
}

// mergeStepMeta is the detail view's line about t's place in the merge queue.
export function mergeStepMeta(t) {
  const l = mergeStepLine(t);
  return l ? h("span", { class: `merge-step ${l.cls}` }, ...l.parts) : null;
}

// byMergeQueue orders the Merging lane as the merge queue goes: the tasks
// being merged now, then those waiting by their place in line, then the
// rest (on GitHub, waiting for files) in queue order.
const mergeRank = (t) => (mergeRunning(t) ? 0 : t.merge_step?.step === "waiting" ? 1 : 2);
const byMergeQueue = (a, b) => (mergeRank(a) - mergeRank(b)) || ((a.merge_step?.position || 0) - (b.merge_step?.position || 0)) || byPriority(a, b);

// mergePending is the merge.queue event's count: the merges queued on this
// machine, in every project (and every org) together.
let mergePending = 0;
export function setMergePending(n) { mergePending = n || 0; renderMergeStatus(); }

// renderMergeStatus is the status menu's Merge queue row: how many of the
// tasks shown here wait to merge, and which one is merging now, from their
// own merge steps; else the machine's count.
function renderMergeStatus() {
  const merging = [...state.todos.values()].filter((t) => t.status === "merging" && (!state.all || allShows(t.project_id)));
  const now = merging.filter(mergeRunning), waiting = merging.filter((t) => t.merge_step?.step === "waiting");
  if (!now.length && !waiting.length && !mergePending) { setStatus("merge", null); return; }
  const where = state.all ? "" : " in this project";
  let text = waiting.length ? `${waiting.length} waiting${where}` : now.length ? `None waiting${where}` : `${mergePending} waiting to land`;
  if (now.length) text += ` · merging “${title(now[0])}”${now.length > 1 ? ` +${now.length - 1}` : ""}`;
  setStatus("merge", { tone: "info", label: "Merge queue", text,
    title: mergePending ? `${plural(mergePending, "merge")} queued on this machine, in all projects` : null,
    action: now.length ? { label: "Open", run: () => openDetail(now[0].id) } : { label: "Board", run: () => $('.nav > button[data-view="board"]').click() } });
}

// autoTag marks a task the project's auto-approve rules approved (merging or
// merged), or, in Review, one they didn't: the rule it missed on hover.
export function autoTag(t) {
  const a = t.auto_approval;
  if (!a) return null;
  if (a.approved && ["merging", "merged"].includes(t.status)) {
    return h("span", { class: "auto-tag ok", title: `Approved automatically: ${(a.matched || []).join("; ")}` }, "Auto-approved");
  }
  if (!a.approved && t.status === "review") {
    return h("span", { class: "auto-tag", title: `Not approved automatically: ${a.failed}` }, "Not auto-approved");
  }
  return null;
}

// subLine is the line under a task card's title and its class: the first of
// these that applies, most pressing first. c holds what todoRow worked out
// (see cardState). A failed task's error keeps the look of the line it
// replaces, with " err" added.
function subLine(t, c) {
  if (c.preferring) return { sub: h("span", { title: `${preferWaitText(t)}; then it runs on any runner. Start now runs it now.` }, preferWaitText(t, true)), cls: "todo-sub waiting-runner" };
  if (c.paced) return { sub: "Waiting for weekly pace", cls: "todo-sub waiting-runner" };
  if (c.wait) return { sub: depLine(c.wait), cls: `todo-sub deps${c.wait.failed.length ? " failed" : ""}` };
  if (c.asks.length) return { sub: c.asks.every(isQuestion) ? "Waiting for your answer" : "Waiting for your approval", cls: "todo-sub waiting" };
  if (t.reviewing) return { sub: "Claude is reviewing…", cls: "todo-sub progress" };
  if (t.error) return { sub: t.error, cls: `${runLine(t, c).cls} err` };
  return runLine(t, c);
}

// runLine is subLine for a task nothing more pressing is said about: what
// it waits for, or where its run is. Paused keeps the look of the line it
// replaces.
function runLine(t, c) {
  if (waitsOnGitHub(t)) { const sub = prStatus(t.pr); return { sub, cls: `todo-sub pr-status ${prTone(sub)}` }; }
  if (t.waiting && t.status === "queued" && !t.paused) return { sub: cap(t.waiting), cls: "todo-sub waiting-runner" };
  const line = workLine(t, c);
  return t.paused ? { sub: t.status === "in_progress" ? "Pausing…" : "Paused", cls: line.cls } : line;
}

// workLine is runLine's last resort: its merge step, the tests or setup
// running (in any state but draft), Claude's latest line, why it was sent
// back, what Claude did once it has run (its answer, for a task with no
// changes, so it can be closed unopened), else its prompt.
function workLine(t, c) {
  if (c.step) return { sub: c.step.parts, cls: `todo-sub ${c.step.cls}` };
  if (c.act && t.status !== "draft") return { sub: activityNodes(c.act), cls: "todo-sub progress activity" };
  if (t.status === "in_progress") return { sub: state.lastLine.get(t.id) || "Working…", cls: "todo-sub progress" };
  if (c.fixing && t.status === "queued") return { sub: `${/^review /.test(c.fixing) ? "Sent back from GitHub" : "Sent back from merge"}: ${c.fixing}`, cls: "todo-sub" };
  if (t.summary && ["review", "merging", "merged"].includes(t.status)) return { sub: plainText(t.summary), cls: "todo-sub" };
  return { sub: plainText(t.prompt), cls: "todo-sub" };
}

// cardState is what a task card's line and tags are worked out from.
function cardState(t) {
  const act = state.activity.get(t.id); // tests or setup running
  const fixing = t.sent_back && ["queued", "in_progress"].includes(t.status) ? t.sent_back : "";
  // Null, not false, when nothing is shown: sideTags reads wait?.drafts.
  const wait = !t.paused && !t.error ? depWait(t) : null;
  const asks = state.perms.filter((p) => p.todo_id === t.id);
  // Start now would run it: it waits only on something Start now skips.
  const startable = canStartNow(t) && !t.error && !wait;
  return {
    act, fixing, wait, asks,
    // Its place in the merge queue, when its tests' output isn't showing.
    step: !act ? mergeStepLine(t) : null,
    // Held back only by the weekly pace.
    paced: startable && pacing(t) && (!t.waiting || /to stay on pace/.test(t.waiting)) && !asks.length,
    // Waits for a task naming the same files to go first.
    after: startable && goesAfter(t),
    // Waits for a free runner with the labels it prefers: Start now runs it on any.
    preferring: startable && prefersWait(t),
  };
}

// sideTags are the tags down a task card's right side, and its Queue
// dependencies and Start now chips.
function sideTags(t, c) {
  const finished = ["review", "merging", "merged", "failed"].includes(t.status);
  return [
    t.checks && ["review", "merging", "failed"].includes(t.status)
      ? h("span", { class: `check-tag ${t.checks.passed ? "pass" : "fail"}` }, t.checks.passed ? "Tests pass" : "Tests fail")
      : null,
    t.status === "failed" ? h("span", { class: "failed-tag" }, "Failed") : null,
    t.no_changes && t.status === "review" ? h("span", { class: "nochange-tag" }, "No changes") : null,
    closedNoChanges(t) ? h("span", { class: "nochange-tag" }, "Closed · no changes") : null,
    t.paused ? h("span", { class: "paused-tag" }, "Paused") : null,
    needsOwnRunnerTag(t),
    t.runner && ["in_progress", "review", "merging", "failed"].includes(t.status) && severalRunners(t) ? h("span", { class: "runner-tag" }, runnerName(t.runner)) : null,
    t.reviewing ? h("span", { class: "reviewing-tag" }, "Reviewing") : null,
    t.pr && t.status !== "merged" ? prTag(t.pr) : null,
    waitsOnGitHub(t) ? prReviewTag(t.pr) : null,
    t.revert ? h("span", { class: "revert-tag" }, "Reverted") : null,
    autoTag(t),
    t.ci_run ? h("span", { class: "ci-tag" }, "Build fix") : null,
    c.fixing ? h("span", { class: "sentback-tag", title: `Sent back: ${c.fixing}` }, /^review /.test(c.fixing) ? "Review comments" : /conflict/.test(c.fixing) ? "Merge conflict" : "Failing checks") : null,
    t.attachments?.length ? h("span", { class: "attach-tag", title: `${t.attachments.length} attached` }, clip(), String(t.attachments.length)) : null,
    t.diff_files && finished
      ? h("span", { class: "diffsize", title: `${plural(t.diff_files, "file")} changed` }, ...plusMinus(t.diff_add, t.diff_del))
      : null,
    finished ? tokenTag(t) : null,
    t.status === "in_progress" && t.started_at ? runClock(t.started_at) : null,
    previewTag(t),
    shotThumb(t),
    t.status === "merged" && doneAt(t) ? h("span", { class: "done-ago", title: `${closedNoChanges(t) ? "Closed" : "Merged"} ${dateTimeText(doneAt(t))}` }, agoText(doneAt(t))) : null,
    unpushed(t) ? h("span", { class: "unpushed-tag" }, "Not pushed") : null,
    t.status === "review" && t.finished_at ? h("span", { class: "card-ago", title: dateTimeText(t.finished_at) }, agoText(t.finished_at)) : null,
    creatorEl(t),
    c.wait?.drafts?.length && !c.wait.failed?.length ? h("span", { class: "card-actions" }, queueDepsChip(c.wait.drafts)) : null,
    c.paced || c.after || c.preferring ? h("span", { class: "card-actions" }, startNowChip(t)) : null,
  ];
}

export function todoRow(t, li = -1, ri = -1) {
  const atCursor = keys.active && keys.cur.lane === li && keys.cur.row === ri;
  const c = cardState(t);
  const { sub, cls } = subLine(t, c);
  // The card is a container, not a button: its title is the button that opens
  // the task, and its actions (chips, PR link, dependency links) are sibling
  // controls, so each is focusable and announced on its own. A press anywhere
  // else on the card opens the task too.
  // On the all-projects board: a stripe in its project's color (allboard.js).
  const own = cardClass(t);
  return h("div", {
    class: `todo s-${t.status}${isPushed(t) ? " pushed" : ""}${t.reviewing ? " reviewing" : ""}${mergeRunning(t) ? " merging-now" : ""}${state.detail === t.id ? " selected" : ""}${atCursor ? " cursor" : ""}${picked.has(t.id) ? " picked" : ""}${own.cls}`,
    style: own.style, "data-id": t.id, "data-project": t.project_id, "aria-current": state.detail === t.id ? "true" : null,
    onclick: (e) => { if (!e.target.closest("a, button:not(.todo-open), label")) openDetail(t.id); },
  },
    h("span", { class: "node", "aria-hidden": "true" }),
    h("span", { class: "todo-main" },
      projectHead(t),
      h("button", { type: "button", class: "todo-open" }, h("span", { class: "todo-title" }, title(t)), projectLabel(t)),
      h("span", { class: cls }, sub),
      linkRow(t),
      tagRow(t, [prioChip(t), t.model ? h("span", { class: "meta-chip model-chip" }, t.model) : null, t.run_on ? runOnChip(t.run_on) : null, t.prefers?.length ? preferChip(t.prefers) : null]),
      goalChip(t)),
    // A draft's Queue and pick box: on hover or focus, the box on every draft while picking.
    t.status === "draft" ? h("span", { class: "card-actions draft-actions" }, enqueueChip(t), state.all ? null : pickBox(t)) : null,
    h("span", { class: "todo-side" }, ...sideTags(t, c)),
    t.status === "review" && !t.reviewing ? reviewActions(t) : null,
    // In Review: how much of its changes the user has viewed, along the bottom edge.
    cardProgress(t));
}

// The card's chips for its priority, and the runner it is set to run on.
function prioChip(t) {
  if (!hasPriority(t)) return null;
  const level = priorityLevel(t.priority);
  return h("span", { class: `meta-chip prio-chip prio-${level}` }, ico(level === "urgent" ? "alert" : "up"), PRIORITY_LEVELS[level]);
}

// preferChip shows the runner labels a task prefers (soft: it runs on any runner after a wait).
function preferChip(labels) {
  return h("span", { class: "meta-chip prefer-chip", title: `Prefers a runner with ${labels.join(", ")}` }, ico("computer"), `Prefers ${labels.join(", ")}`);
}

function runOnChip(id) {
  const name = state.runners?.find((r) => r.id === id)?.name || id;
  return h("span", { class: "meta-chip run-on-chip" }, ico("computer"), name);
}

// A card names the runner a task ran on only when the project has several.
function severalRunners(t) {
  const p = taskProject(t);
  return (state.runners || []).filter((r) => !p || p.prefix || servesProject(r, p)).length > 1;
}

// A merged task whose commit origin doesn't have yet (Push, at the top of Merged).
function unpushed(t) {
  const p = taskProject(t);
  return t.status === "merged" && !closedNoChanges(t) && !!p?.remote_url && !landsOnGitHub(p) && !!state.unpushedTodos?.has(t.id);
}

// A task whose pull request is open on GitHub: it is reviewed, and merged
// or closed, there (in pull request mode, from the moment Claude finishes it).
export function waitsOnGitHub(t) {
  return t.pr?.state === "OPEN" && ["review", "merging"].includes(t.status);
}

// Whether Approve applies: not to a task reviewed on GitHub, unless opening
// or pushing its pull request failed (its error says so) and approving retries.
export function approvable(t) {
  return t.status === "review" && (!waitsOnGitHub(t) || !!t.error);
}

// Whether Close applies instead of Approve: a task in review that changed
// no files has nothing to merge, only an answer to read.
export function closable(t) {
  return t.status === "review" && !!t.no_changes && !t.pr;
}

// A task closed without changes: Merged, but nothing was merged.
export function closedNoChanges(t) {
  return t.status === "merged" && !!t.no_changes && !t.merged_commit;
}

// closeTodo closes task t, in review without changes. p is t's project (on
// the all-projects board, its own: the call goes to its computer).
export async function closeTodo(t, p = taskProject(t)) {
  if (await whileBusy(t, "Closing…", () => api("POST", `/api/todos/${t.id}/close`, null, p?.prefix || "")) === BUSY) return;
  toast("Closed");
}

// The tasks being approved, merged or closed, each with what its main
// button says meanwhile ("Merging…"). Their buttons, on the card and in the
// task's pane, stay disabled until the request is done, also when the
// board is drawn again in between.
export const busyTodos = new Map();

// whileBusy runs run with task t's buttons disabled and label on its main one.
// It returns BUSY, running nothing, while t is busy already.
export const BUSY = Symbol("busy");
export async function whileBusy(t, label, run) {
  if (busyTodos.has(t.id)) return BUSY;
  busyTodos.set(t.id, label);
  redrawBusy(t.id);
  try {
    return await run();
  } finally {
    busyTodos.delete(t.id);
    redrawBusy(t.id);
  }
}

function redrawBusy(id) {
  renderBoard();
  const t = state.detail === id && state.todos.get(id);
  if (t) renderActions(t);
  document.dispatchEvent(new CustomEvent("dash:busy", { detail: id })); // Needs you's pane (needs.js)
}

// reviewActions is a card's row of buttons in review: Review first (Close,
// for a task that changed nothing), then Approve or Merge pull request,
// then Ask Claude and Preview as icons. All disabled while one runs.
function reviewActions(t) {
  const el = h("span", { class: "card-actions review-actions" },
    closable(t) ? closeChip(t) : reviewChip(t),
    closable(t) ? null : approvable(t) ? approveChip(t) : canMergePR(t) ? mergeChip(t) : null,
    closable(t) ? null : askClaudeChip(t),
    canPreview(t) ? previewChip(t) : null);
  const label = busyTodos.get(t.id);
  if (label == null) return el;
  el.classList.add("busy");
  disableGroup(el, [...el.querySelectorAll("button, a")], label,
    el.querySelector(closable(t) ? ".review-chip" : ".approve-chip"));
  return el;
}

// Whether Merge pull request applies: its pull request is open and ready
// to merge (approved and green, or approved automatically), or green and
// only waiting for an approval, which GitHub may not require. GitHub
// decides; when it refuses, its message is shown and nothing changes.
export function canMergePR(t) {
  return t.status === "review" && waitsOnGitHub(t) && !t.error && !t.pr.draft
    && ["merge", "review"].includes(t.pr.waits) && (t.pr.checks || []).every((c) => c.state === "passed");
}

const MERGE_METHODS = { squash: "squash and merge", merge: "a merge commit", rebase: "rebase and merge" };

// mergePR asks, then merges task t's pull request on GitHub, with the gh
// account of the computer that follows it (t's runner, or this Dash's).
export async function mergePR(t, p = state.project) {
  const method = p?.merge_method;
  const how = MERGE_METHODS[method] ? `with ${MERGE_METHODS[method]}` : "with the repository's default merge method";
  const where = t.runner ? `the runner ${runnerName(t.runner)}, which follows it` : "the computer running Dash";
  const ok = await ask({
    title: `Merge pull request #${t.pr.number}?`,
    body: `Merges "${title(t)}" into ${baseBranch(p) || "the default branch"} on GitHub ${how}. `
      + `It is done as the GitHub account gh is signed in with on ${where}. Branch protection applies: if GitHub can't merge it yet, it says why and nothing changes.`,
    ok: "Merge pull request",
  });
  if (!ok) return;
  const res = await whileBusy(t, "Merging…", () => api("POST", `/api/todos/${t.id}/merge-pr`, null, p?.prefix || ""));
  if (res === BUSY) return;
  const as = res?.as ? ` as ${res.as}` : "";
  toast(res?.queued ? `Queued to merge${as}` : `Pull request #${t.pr.number} merged${as}`, { tone: "ok", icon: "merge" });
}

// cardChip is an action button on a card: a click (or press) on it runs
// run, with its errors shown, and doesn't reach the card under it, which
// would open the task or start a drag. icon is an icon's name or a node.
// Without a label it is an icon button, named by its title.
function cardChip(cls, title, icon, label, run) {
  const stop = (e) => e.stopPropagation();
  return h("button", {
    type: "button", class: `${cls}${label ? "" : " icon-chip"}`, title: title || null, "aria-label": label ? null : title,
    onpointerdown: stop,
    onclick: (e) => { stop(e); attempt(run)(); },
  }, typeof icon === "string" ? ico(icon) : icon, label ? h("span", { class: "chip-label" }, label) : null);
}

function mergeChip(t) {
  return cardChip("approve-chip", `Merge pull request #${t.pr.number}`, "merge", "Merge PR", () => mergePR(t, taskProject(t)));
}

// What a task's pull request waits for, as Dash last saw it.
export function prStatus(pr) {
  return pr.status || `Waiting for GitHub on PR #${pr.number}…`;
}

export function prTone(line) {
  if (/^(Blocked|Checks? (failed|still)|Still conflicts)/.test(line)) return "err";
  if (/^(Waiting for (you|a review)|Approved|Changes requested)/.test(line)) return "waiting";
  return "progress";
}

// Where the review on GitHub stands, and whether it is still a draft.
export function prReviewTag(pr) {
  if (pr.draft) return h("span", { class: "pr-review draft", title: "A draft until its checks pass" }, "Draft");
  const label = { approved: "Approved", changes_requested: "Changes requested", pending: "Awaiting review" }[pr.review];
  return label ? h("span", { class: `pr-review ${pr.review}`, title: "Review on GitHub" }, label) : null;
}

// One line per check, for a tooltip.
const CHECK_MARK = { passed: "✓", failed: "✗", pending: "…" };
export function prChecksTitle(pr) {
  return (pr.checks || []).map((c) => `${CHECK_MARK[c.state] || "·"} ${c.name}`).join("\n");
}

// prChecksEl is the pull request's checks as visible text, each with its mark
// and result in words ("✗ lint failed"), not only a colour.
export function prChecksEl(pr) {
  const checks = pr.checks || [];
  if (!checks.length) return null;
  const word = { passed: "passed", failed: "failed", pending: "running" };
  return h("span", { class: "pr-checks", role: "list", "aria-label": "Checks" },
    ...checks.map((c) => h("span", { class: `pr-check ${c.state}`, role: "listitem" }, `${CHECK_MARK[c.state] || "·"} ${c.name} ${word[c.state] || c.state}`)));
}

// The card's "PR #N", opening the pull request.
function prTag(pr) {
  return h("a", {
    class: "pr-tag", href: webURL(pr.url) || null, target: "_blank", rel: "noopener", title: `Open pull request #${pr.number} on GitHub`,
    onpointerdown: (e) => e.stopPropagation(), onclick: (e) => e.stopPropagation(),
  }, `PR #${pr.number}`);
}

// You review it: on GitHub when it has a pull request, else in the task's diff,
// where line comments, Rework and Approve are.
function reviewChip(t) {
  const stop = (e) => e.stopPropagation();
  if (t.pr) {
    return h("a", {
      class: "review-chip", href: webURL(t.pr.url) || null, target: "_blank", rel: "noopener",
      title: `Pull request #${t.pr.number}`, onpointerdown: stop, onclick: stop,
    }, ico("eye"), h("span", { class: "chip-label" }, "Review"));
  }
  return cardChip("review-chip", "", "eye", "Review", () => openDetail(t.id, { pane: "diff" }));
}

// Claude reviews it (the task view's "Review with Claude").
function askClaudeChip(t) {
  return cardChip("ask-claude-chip", "Ask Claude", "spark", "", async () => { await openDetail(t.id); reviewTodo(); });
}

// Opens the task with its live preview, starting the server if needed.
function previewChip(t) {
  const p = previewOf(t.id);
  return cardChip("preview-chip", "Preview", p ? h("span", { class: `pv-dot ${p.state}`, "aria-hidden": "true" }) : "window", "", () => previewTodo(t));
}

function approveChip(t) {
  return cardChip("approve-chip", "Approve", "check", "Approve", () => approveWithUndo(t));
}

function closeChip(t) {
  return cardChip("review-chip", "", "check", "Close", () => closeTodo(t, taskProject(t)));
}

// approveWithUndo approves task t from the board: it shows in Merging at
// once, and the merge starts once its toast has gone without Undo.
export function approveWithUndo(t) {
  const retry = waitsOnGitHub(t);
  moveWithUndo(t, { verb: "approve", status: "merging", icon: retry ? "pr" : "merge", head: retry ? "Pushing the pull request again" : "Approved — merging" });
}

// ------------------------------------------------------------------ moves with Undo
// A move from the board that is hard to take back (approve: it merges;
// to drafts: it closes the pull request) waits while its toast shows Undo.
// Meanwhile the card shows where it goes; the request is sent once the toast
// has gone without Undo, or at once when the page is left.
const moveKey = (id) => `todo:${id}`;

// shownTodo is task t as the board shows it: with a move waiting, in the status it moves to.
export function shownTodo(t) {
  const status = pendingUndo(moveKey(t.id))?.data.status;
  return status && status !== t.status ? { ...t, status } : t;
}

// moveWithUndo moves task t: POST /api/todos/<id>/<verb>, which puts it in
// status, once the Undo in its toast (head) has passed. Not if the task has
// moved on meanwhile (approved in its pane, say).
export function moveWithUndo(t, { verb, status, head, icon }) {
  if (pendingUndo(moveKey(t.id)) || busyTodos.has(t.id)) return;
  const path = `/api/todos/${t.id}/${verb}`, prefix = here(path);
  deferWithUndo(moveKey(t.id), {
    url: on(prefix, path), data: { status },
    msg: title(t), toastOpts: { head, icon },
    still: () => {
      const now = state.todos.get(t.id);
      return !now || now.status === t.status;
    },
    commit: () => api("POST", path, null, prefix),
    settle: renderBoard,
  });
  renderBoard();
}

function enqueueChip(t) {
  return cardChip("enqueue-chip", "Queue", "queue", "", () => todoKey(t, "s"));
}

// startNowChip starts a queued card that waits for the weekly pace, or for
// another task to go first.
function startNowChip(t) {
  return cardChip("enqueue-chip start-now-chip", "", "play", "Start now", () => startNow(t));
}

export function updateLiveLine(id) {
  const el = $(`.todo[data-id="${id}"] .todo-sub.progress`);
  if (!el) return;
  const act = state.activity.get(id);
  if (act) {
    // Only the output line changes while the same activity runs; the timer keeps ticking.
    const line = el.querySelector(".act-line");
    if (el.dataset.act === act.key && line) line.textContent = act.line || act.cmd;
    else el.replaceChildren(...activityNodes(act));
    el.dataset.act = act.key;
    el.classList.add("activity"); // its spans laid out with gaps, as on a card rendered with the activity
    return;
  }
  delete el.dataset.act;
  el.classList.remove("activity");
  el.textContent = state.lastLine.get(id) || "Working…";
}
