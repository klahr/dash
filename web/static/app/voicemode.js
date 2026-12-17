import { $, atEnd, h } from "./dom.js";
import { api } from "./api.js";
import { state, statusLabel } from "./state.js";
import { afterBoardRender, byPriority, title, todoRow } from "./branches.js";
import { cursorTodo, keys } from "./vim.js";
import { stopDictation } from "./dictation.js";
import { hands, hasReadAll, readAll, sayLine, stopSpeaking } from "./speech.js";
import { commandOf, describeCommand, runVoiceCommand, stopCommands } from "./voice.js";
import { todoChat } from "./chat.js";
import { projectChatFor, toggleChatPane } from "./chatpane.js";
import { showNewTasks } from "./todos.js";
import { desktop } from "./viewport.js";
import { renderMarkdown } from "../editor.js";
import { Recognition, afterEnd, backoff, classify, hints, initial, micErrorText, modeWord, newRecognition, statusLine, step } from "../voiceloop.js";

// ------------------------------------------------------------------ voice mode (docs/dictation.md#voice-mode)
// A full-screen view for working hands-free. Starting it (⋯ → Start voice
// mode, or g v) is the user's consent to listening all the time: it listens
// until it is left (Leave, Esc, or "exit voice mode"), and nothing else.
//
// What is said moves one state machine (voiceloop.js: listening, dictating,
// confirming, speaking, paused); this module carries out its effects. The
// app's voice commands (voice.js) work too, and what changes something
// (queueing, sending, approving) is read back and done only on "yes".
// Anything else of a few words is a question: it goes to the chat at once
// (asking), and the answer is read in short.
//
// Turn-taking: while Dash speaks (speech.js, with hands.on everything is read
// in short), only "stop", "pause" and "exit voice mode" are heard, so Dash
// doesn't obey its own voice; when it is quiet again, recognition restarts,
// which drops what it heard of Dash. A key press cuts speech off too.
//
// The browser ends a listen on its own (after silence, a minute, or a network
// error): voice mode listens again, at once after a normal end, with backoff
// after failures (voiceloop.js: afterEnd, backoff). Only errors that listening
// again can't fix (no microphone permission, no recognition) are shown and said.
//
// On a wide screen, a data pane beside it shows what the conversation is
// about (renderPane): the open task, the project's tasks, an answer, a
// read-back. It follows the app's own renders, not a timer.

const dlg = $("#voice-mode");
const LABEL = { listening: "Listening", asking: "Asking…", dictating: "Dictating", confirming: "Say yes or no", speaking: "Speaking", paused: "Paused", off: "Not listening" };

// vm is voice mode while it is on: { m (the machine), rec, run (the current
// listen), timer, bo (backoff), fatal, interim, audio, off, ticker, asked
// (the chat a question went to, until its answer is done), queued (that
// question's text while it waits behind another reply), view (what the
// data pane shows, see paneView) }.
let vm = null;

// What the machine asks of the app (voiceloop.js step's ctx).
const openTask = () => (state.detail && state.todos.get(state.detail)) || null;
const ctx = {
  project: () => state.project?.name || "",
  to: () => {
    const t = openTask();
    if (t) return `the chat of ${title(t)}`;
    return state.project ? `${state.project.name}'s chat` : "";
  },
  describe: describeCommand,
};

export function startVoiceMode() {
  if (vm) return;
  $("#project-menu").open = false;
  stopCommands();
  stopDictation();
  stopSpeaking();
  const s = vm = { m: initial(), rec: null, run: null, timer: 0, bo: backoff(), fatal: "", interim: "", audio: null, off: new AbortController(), ticker: 0, shown: "", asked: null, queued: null, view: null };
  // Made on the click or key that starts voice mode: browsers allow sound then.
  try { s.audio = new (window.AudioContext || window.webkitAudioContext)(); } catch { /* no sounds */ }
  hands.on = true;
  hands.onSpeak = (text) => { if (vm === s) { showSaid(text); dispatch({ type: "speaking" }); } };
  hands.onQuiet = () => { if (vm === s) { dispatch({ type: "quiet" }); relisten(); } };

  const signal = s.off.signal;
  // On window, before the app's own keys (vim.js, palette.js) see them: in
  // voice mode Esc leaves and any other key cuts speech off; buttons still work.
  addEventListener("keydown", (e) => {
    if (vm !== s || e.isComposing) return;
    e.stopPropagation();
    if (e.key === "Escape") { e.preventDefault(); stopVoiceMode(); return; }
    if (!["Shift", "Control", "Alt", "Meta"].includes(e.key)) dispatch({ type: "key" });
  }, { capture: true, signal });
  dlg.addEventListener("cancel", (e) => { e.preventDefault(); stopVoiceMode(); }, { signal });
  // Hidden, it keeps listening where the browser lets it; seen again, it
  // listens at once instead of waiting out a backoff.
  document.addEventListener("visibilitychange", () => {
    if (!document.hidden && vm === s && !s.rec && !s.fatal) listen();
  }, { signal });
  addEventListener("pagehide", stopVoiceMode, { signal });
  desktop.addEventListener("change", schedulePane, { signal });
  afterBoardRender.add(schedulePane);
  s.ticker = setInterval(() => { renderWhere(); checkAnswered(); }, 1000);

  $("#vm-error").hidden = true;
  showSaid("");
  note("");
  dlg.showModal();
  $("#vm-leave").focus();
  render();
  tone(s, "listening");
  if (!Recognition) return fatal("This browser can't recognise speech. Use Chrome, Edge or Safari for voice mode.");
  speak("Voice mode on. Say help to hear what you can say.");
  listen();
}

export function stopVoiceMode() {
  const s = vm;
  if (!s) return;
  vm = null;
  s.off.abort();
  clearTimeout(s.timer);
  clearInterval(s.ticker);
  afterBoardRender.delete(schedulePane);
  closePane();
  try { s.rec?.abort(); } catch { /* already ended */ }
  hands.on = false;
  hands.onSpeak = hands.onQuiet = null;
  stopSpeaking();
  tone(s, "exit");
  setTimeout(() => s.audio?.close?.().catch(() => {}), 600);
  if (dlg.open) dlg.close();
}

// ---- the machine
function dispatch(ev) {
  const s = vm;
  if (!s) return;
  const before = s.m.state;
  const { m, out } = step(s.m, ev, ctx);
  s.m = m;
  if (m.state !== before) { tone(s, m.state); if (m.state !== "dictating") s.interim = ""; }
  render();
  for (const e of out) {
    if (vm !== s) return;
    effect(e);
  }
}

function effect(e) {
  switch (e.do) {
    case "say": return speak(e.text);
    case "stopSpeaking": return stopSpeaking();
    case "note": return note(e.text);
    case "readAll": return hasReadAll() ? readAll() : speak("Nothing was said in short yet.");
    case "exit": return stopVoiceMode();
    case "run": return run(e.id);
    case "act": return act(e.action);
    case "ask": return ask(e.text);
    case "cancelAsk": return cancelAsk();
    case "status": showPane({ kind: "list" }); return status();
  }
}

// speak says text, and shows it (also where the browser can't speak).
function speak(text) {
  showSaid(text);
  sayLine(text);
}

// run runs an app command that needs no read-back, and says how it went.
async function run(id) {
  const r = await runVoiceCommand(id);
  if (!vm) return;
  if (!r.ok) return speak(r.text);
  if (r.text) return speak(r.text);
  if (id === "next" || id === "previous") {
    const t = openTask() || (keys.active && state.view === "board" ? cursorTodo() : null);
    showPane(t ? { kind: "task", id: t.id } : null);
    if (t) speak(`${title(t)}. ${statusLabel(t)}.`);
    return;
  }
  showPane(null);
  note(`Done: ${id.replace(/^open-/, "opened ")}.`);
}

// act carries out what was confirmed with "yes".
async function act(a) {
  try {
    if (a.kind === "task") {
      const p = state.project;
      if (!p) throw new Error("Open a project first.");
      const t = await api("POST", `/api/projects/${p.id}/todos`, { title: "", prompt: a.text, enqueue: true }, p.prefix || "");
      if (t?.id && state.project === p) showNewTasks("queued", [t.id]);
      speak("Queued.");
    } else if (a.kind === "message") {
      speak(sendMessage(a.text) === "queued" ? "Queued." : "Sent.");
    } else {
      const r = await runVoiceCommand(a.id, a.ref);
      speak(r.ok ? r.text || "Done." : r.text);
    }
  } catch (e) {
    speak(`That didn't work. ${e.message || e}`);
  }
}

// chatFor is where a message goes: the open task's side chat (Ask: the
// agent doesn't see it), or else the project's chat (shown).
function chatFor() {
  if (openTask()) return todoChat;
  if (!state.project) throw new Error("Open a project first.");
  toggleChatPane(true, "project");
  return projectChatFor(state.project).chat;
}

// sendMessage sends text to chatFor(). What is written in the composer and
// its mode stay. It returns "sent" or "queued" (a reply runs).
const sendMessage = (text) => chatFor().post(text);

// ask sends a question heard to chatFor(), as a dictated message goes but
// without a read-back: it changes nothing. The chat reads the answer in
// short (speech.js, hands.on); checkAnswered sees it end.
// While a reply streams the question is queued behind it (s.queued): if that
// reply stops or fails, the chat puts the question in its composer, and voice
// mode says so and stops asking.
function ask(text) {
  const s = vm;
  try {
    const chat = chatFor(), t = openTask();
    const onComposer = () => {
      if (vm !== s || s.asked !== chat || s.queued !== text) return;
      s.asked = s.queued = null;
      dispatch({ type: "answered" });
      speak("The reply before your question stopped, so the question wasn't asked. It's in the chat's message box.");
    };
    const queued = chat.post(text, { onComposer }) === "queued";
    s.asked = chat;
    s.queued = queued ? text : null;
    if (queued) speak("A reply is still running. Your question is asked after it.");
    // The answer shows as it streams: in the task's chat, or the project's.
    showPane(t ? { kind: "task", id: t.id } : { kind: "chat", log: projectChatFor(state.project).panel.querySelector(".chat-log") });
  } catch (e) {
    s.asked = s.queued = null;
    dispatch({ type: "answered" });
    speak(`That didn't work. ${e.message || e}`);
  }
}

// checkAnswered ends asking once the chat's reply (and what was queued
// after it) is done, failed or stopped.
function checkAnswered() {
  const s = vm;
  if (!s?.asked || s.asked.busy) return;
  s.asked = s.queued = null;
  dispatch({ type: "answered" });
}

// cancelAsk stops the reply to the question ("cancel" while asking). A
// question still queued behind another reply is taken out of the queue:
// that reply isn't the question's, so it runs on.
function cancelAsk() {
  const s = vm, chat = s?.asked, queued = s?.queued;
  if (!chat) return;
  s.asked = s.queued = null;
  stopSpeaking();
  if (queued != null && chat.withdraw(queued)) return;
  chat.stop();
}

// status says the project's running and queued tasks, from the board
// Dash already has: no call to Claude.
function status() {
  const p = state.project;
  if (!p) return speak("Open a project first.");
  const todos = [...state.todos.values()].filter((t) => !t.project_id || t.project_id === p.id);
  speak(statusLine(p.name, todos.map((t) => ({ title: title(t), status: t.status }))));
}

// ---- listening
// listen starts a listen; its end starts the next (after the backoff).
function listen() {
  const s = vm;
  if (!s || s.fatal || s.rec) return;
  clearTimeout(s.timer);
  const rec = newRecognition({ alternatives: 3 });
  const run = { startedAt: Date.now(), heard: false, error: "", restart: false };
  const mine = () => vm === s && s.run === run;
  s.rec = rec;
  s.run = run;
  rec.onresult = (e) => {
    if (!mine() || run.restart) return;
    run.heard = true;
    s.bo.ok();
    let interim = "";
    for (let i = e.resultIndex; i < e.results.length; i++) {
      const r = e.results[i];
      if (!r.isFinal) { interim += r[0].transcript; continue; }
      // A mode word in any alternative wins ("done" heard as "Dunn").
      const alts = Array.from(r, (a) => a.transcript);
      const text = alts.find((t) => modeWord(t)) ?? alts[0];
      s.interim = "";
      dispatch({ type: "heard", text, cmd: commandOf(r) });
      if (vm !== s) return;
    }
    setInterim(interim);
  };
  rec.onerror = (e) => {
    if (!mine()) return;
    run.error = e.error;
    if (classify(e.error) === "fatal") fatal(micErrorText(e.error, "Voice mode", { retryHint: true }));
  };
  rec.onend = () => {
    if (!mine()) return;
    s.rec = null;
    if (s.fatal) return;
    if (!run.restart) {
      const r = afterEnd({ startedAt: run.startedAt, endedAt: Date.now(), heard: run.heard, error: run.error });
      if (r === "fail") s.bo.fail(); else if (r === "ok") s.bo.ok();
    }
    if (s.bo.failures >= 4) note(`Trouble listening${run.error ? ` (${run.error})` : ""}. Trying again…`);
    schedule(run.restart ? 0 : s.bo.delay());
  };
  try {
    rec.start();
  } catch {
    s.rec = null;
    s.bo.fail();
    schedule(s.bo.delay());
  }
}

function schedule(ms) {
  const s = vm;
  if (!s) return;
  clearTimeout(s.timer);
  s.timer = setTimeout(listen, ms);
}

// relisten restarts the listen once Dash is quiet: what it heard of Dash's
// own voice is dropped. The next listen starts when this one has ended.
function relisten() {
  const s = vm;
  if (!s?.rec || s.fatal) return;
  s.run.restart = true;
  try { s.rec.abort(); } catch { s.rec = null; schedule(0); }
}

// fatal shows and says why voice mode can't listen, and stops listening.
function fatal(msg) {
  const s = vm;
  if (!s) return;
  s.fatal = msg || "Voice mode can't listen.";
  try { s.rec?.abort(); } catch { /* already ended */ }
  s.rec = null;
  clearTimeout(s.timer);
  const el = $("#vm-error");
  el.textContent = s.fatal;
  el.hidden = false;
  tone(s, "off");
  render();
  speak(s.fatal);
}

// ---- the view
function render() {
  const s = vm;
  if (!s) return;
  const st = s.fatal ? "off" : s.m.state;
  dlg.dataset.state = st;
  // Set only on a change: the live region reads each new text.
  const label = LABEL[st];
  if ($("#vm-state").textContent !== label) $("#vm-state").textContent = label;
  const paused = st === "paused";
  const pause = $("#vm-pause");
  // The label names the action (as the spoken commands do), so this is a
  // plain button, not a toggle: aria-pressed would read "Resume, pressed".
  pause.textContent = paused ? "Resume" : "Pause";
  pause.disabled = !!s.fatal;
  renderWhere();
  renderDraft();
  const list = s.fatal ? ["exit voice mode"] : hints(s.m);
  const key = list.join("|");
  if (s.shown !== key) {
    s.shown = key;
    $("#vm-hints").replaceChildren(...list.map((x) => h("li", {}, `“${x}”`)));
  }
  schedulePane();
}

// renderWhere shows the project and the open task, and its state.
function renderWhere() {
  const el = $("#vm-where"), t = openTask();
  const parts = state.project ? ["Project ", h("strong", {}, state.project.name)] : ["No project open"];
  if (t) parts.push(" · Task ", h("strong", {}, title(t)), ` · ${statusLabel(t)}`);
  const text = parts.map((p) => typeof p === "string" ? p : p.textContent).join("");
  if (el.textContent !== text) el.replaceChildren(...parts);
}

// renderDraft shows what is dictated, with the words being heard.
function renderDraft() {
  const s = vm, m = s.m;
  const show = m.state === "dictating" || m.state === "confirming" || (m.state === "paused" && m.draft.length > 0);
  $("#vm-heard-box").hidden = !show;
  if (!show) return;
  $("#vm-heard-h").textContent = m.target === "task" ? "New task" : m.target === "message" ? `Message to ${ctx.to()}` : "Dictated";
  const body = m.pending?.text || m.draft.join(" ");
  $("#vm-heard").replaceChildren(body, s.interim ? h("span", { class: "vm-interim" }, `${body ? " " : ""}${s.interim}`) : "");
}

function setInterim(text) {
  const s = vm;
  if (!s) return;
  text = text.trim();
  // Words heard while Dash speaks are most likely Dash: not shown.
  if (s.m.state === "speaking") return;
  if (s.m.state === "dictating") { s.interim = text; renderDraft(); } else if (text) note(`“${text}”`);
}

const showSaid = (text) => { $("#vm-said").textContent = text || "Nothing yet."; };
const note = (text) => { $("#vm-note").textContent = text; };

$("#vm-leave").addEventListener("click", stopVoiceMode);
$("#vm-pause").addEventListener("click", () => dispatch({ type: "heard", text: vm?.m.state === "paused" ? "resume" : "pause" }));
$("#voicemode-open").addEventListener("click", startVoiceMode);

// ---- the data pane (a wide screen only)
// It shows copies of what the app already renders (the board's cards,
// todoRow; the chat's messages and permission cards, from their logs), so
// they look the same. The copies are still: no handlers, no ids, no live
// regions (the state is already read out), out of the tab order, and a press
// on them doesn't take focus. Voice mode's keys stay on window (startVoiceMode).
const pane = $("#vm-data"), paneHead = $("#vm-data-h"), paneBody = $("#vm-data-body");
// What the pane follows besides the board (afterBoardRender): the open task's
// chat, permission requests and title, or the project chat an answer streams in.
const paneObs = new MutationObserver(() => schedulePane());
let paneFrame = 0;
// The groups "status" talks about, in the order they are shown.
const GROUPS = [["in_progress", "Running"], ["review", "Needs review"], ["queued", "Queued"], ["failed", "Failed"]];
const GROUP_MAX = 8; // cards shown per group
const TAIL = 12;     // messages and events shown at a chat's end

// showPane sets what the pane shows after a command or question: { kind:
// "list" } the project's tasks, { kind: "task", id }, { kind: "chat", log }
// a project chat's end; null: whatever is open (paneView).
function showPane(view) {
  if (!vm) return;
  vm.view = view;
  schedulePane();
}

function schedulePane() {
  if (vm && !paneFrame) paneFrame = requestAnimationFrame(() => { paneFrame = 0; renderPane(); });
}

function closePane() {
  cancelAnimationFrame(paneFrame);
  paneFrame = 0;
  paneObs.disconnect();
  pane.hidden = true;
  paneBody.replaceChildren();
  delete paneBody.dataset.key;
}

// paneView is what the pane shows now: a read-back while it waits for yes
// or no, else what the last command or question was about, else the open
// task, else the project's tasks.
function paneView(s) {
  const m = s.m, v = s.view;
  if (!s.fatal && m.state === "confirming" && m.pending) return { kind: "draft", pending: m.pending };
  if (v?.kind === "chat" && v.log?.isConnected) return v;
  if (v?.kind === "list") return v;
  if (v?.kind === "task" && state.todos.has(v.id)) return v;
  const t = openTask();
  return t ? { kind: "task", id: t.id } : { kind: "list" };
}

function renderPane() {
  const s = vm;
  if (!s || !desktop.matches) return closePane();
  pane.hidden = false;
  const v = paneView(s);
  const key = v.kind === "task" ? `task:${v.id}` : v.kind;
  const same = paneBody.dataset.key === key;
  // Where the reader was: a chat keeps to its end while they are there.
  const top = paneBody.scrollTop, end = atEnd(paneBody, 80);
  paneObs.disconnect();
  paneObs.observe($("#detail"), { attributes: true, attributeFilter: ["hidden"] });
  paneObs.observe($("#d-title"), { childList: true, characterData: true, subtree: true });
  let kids, tail = false;
  if (v.kind === "draft") {
    paneHead.textContent = "Read back";
    const p = v.pending;
    kids = [
      h("p", { class: "vm-group" }, h("strong", {}, p.kind === "task" ? "New task" : p.kind === "message" ? `Message to ${p.to || "the chat"}` : "Command")),
      h("p", { class: "vm-draft" }, p.text || ""),
    ];
  } else if (v.kind === "chat") {
    paneHead.textContent = state.project ? `${state.project.name}'s chat` : "Chat";
    kids = [logTail(v.log)];
    paneObs.observe(v.log, { childList: true, characterData: true, subtree: true, attributes: true, attributeFilter: ["hidden", "class"] });
    tail = true;
  } else if (v.kind === "task") {
    paneHead.textContent = "Task";
    kids = taskPane(state.todos.get(v.id));
    tail = v.id === state.detail;
  } else {
    paneHead.textContent = state.project ? `Tasks in ${state.project.name}` : "Tasks";
    kids = taskGroups();
  }
  paneBody.replaceChildren(...kids);
  paneBody.dataset.key = key;
  paneBody.scrollTop = tail && (!same || end) ? paneBody.scrollHeight : same ? top : 0;
}

// taskPane is task t: its title and state, its prompt, and, while it is the
// open task, its pending permission requests and the end of its chat (the
// agent's work and the side chat, as the task's pane shows them).
function taskPane(t) {
  const open = t.id === state.detail && !$("#detail").hidden;
  const kids = [
    h("p", { class: "vm-task-title" }, title(t), h("span", { class: "vm-task-state" }, statusLabel(t))),
    h("div", { class: "vm-prompt md", innerHTML: renderMarkdown(t.prompt || "") }),
  ];
  if (!open) return [...kids, cards([t])];
  const perms = $("#d-perms"), log = $("#d-chat-log");
  paneObs.observe(perms, { childList: true, subtree: true, attributes: true, attributeFilter: ["hidden"] });
  paneObs.observe(log, { childList: true, characterData: true, subtree: true, attributes: true, attributeFilter: ["hidden", "class"] });
  if (!perms.hidden && perms.children.length) kids.push(h("div", { class: "perm-list" }, ...[...perms.children].map(still)));
  kids.push(logTail(log));
  return kids;
}

// taskGroups is the project's tasks as "status" tells them: running, in
// review, queued and failed, each as the board's cards.
function taskGroups() {
  const p = state.project;
  const todos = [...state.todos.values()].filter((t) => !p || !t.project_id || t.project_id === p.id);
  const groups = GROUPS.map(([status, label]) => {
    const list = todos.filter((t) => t.status === status).sort(byPriority);
    if (!list.length) return null;
    return h("section", { class: "vm-group", "aria-label": label },
      h("h4", {}, `${label} · ${list.length}`),
      cards(list.slice(0, GROUP_MAX)),
      list.length > GROUP_MAX ? h("p", { class: "vm-more" }, `And ${list.length - GROUP_MAX} more`) : null);
  }).filter(Boolean);
  return groups.length ? groups : [h("p", { class: "vm-empty" }, p ? `Nothing is running, queued, in review or failed in ${p.name}.` : "Open a project to see its tasks.")];
}

const cards = (list) => h("ol", { class: "cards" }, ...list.map((t) => {
  const row = still(todoRow(t));
  row.classList.remove("cursor", "selected");
  row.removeAttribute("aria-current");
  row.removeAttribute("data-id"); // the board's code finds its cards by data-id: this isn't one
  return h("li", {}, row);
}));

// logTail is the end of a chat log: from its last question on (its whole
// answer), with what came before it up to TAIL items.
function logTail(log) {
  const items = [...log.children].filter((el) => !el.hidden && !el.matches(".pane-empty, .chat-empty"));
  let from = Math.max(0, items.length - TAIL);
  const asked = items.findLastIndex((el) => el.matches(".msg.user"));
  if (asked >= 0 && items.length - asked <= TAIL * 4) from = Math.min(from, asked);
  return h("div", { class: "chat-log" }, ...items.slice(from).map(still));
}

// still is a copy of el for the pane (see the top of this section).
function still(el) {
  const c = el.cloneNode(true);
  for (const x of [c, ...c.querySelectorAll("*")]) {
    x.removeAttribute("id");
    x.removeAttribute("aria-live");
    x.removeAttribute("contenteditable");
    if (["status", "alert", "log"].includes(x.getAttribute("role"))) x.removeAttribute("role");
    if (x.matches("a[href], button, input, select, textarea, summary, [tabindex]")) x.tabIndex = -1;
  }
  return c;
}

// A press in the pane doesn't take focus from Leave (links still open, and
// text can still be selected).
pane.addEventListener("mousedown", (e) => {
  if (e.target.closest("a[href], button, input, select, textarea, summary, [tabindex]")) e.preventDefault();
});

// ---- sounds
// A short tone on each change of state, so the state is known without
// looking: rising when listening, higher for dictating, a double beep for a
// question, falling for paused, low for an error or leaving.
const TONES = {
  listening: [660, 880], dictating: [880, 1320], confirming: [988, 0, 988], speaking: [523],
  paused: [660, 440], off: [330, 0, 220], exit: [523, 392, 262],
};
function tone(s, name) {
  const ac = s.audio, notes = TONES[name];
  if (!ac || !notes) return;
  try {
    if (ac.state === "suspended") ac.resume?.();
    let t = ac.currentTime + 0.02;
    for (const f of notes) {
      if (f) {
        const o = ac.createOscillator(), g = ac.createGain();
        o.type = "sine";
        o.frequency.value = f;
        g.gain.setValueAtTime(0.0001, t);
        g.gain.exponentialRampToValueAtTime(0.12, t + 0.015);
        g.gain.exponentialRampToValueAtTime(0.0001, t + 0.11);
        o.connect(g).connect(ac.destination);
        o.start(t);
        o.stop(t + 0.12);
      }
      t += 0.12;
    }
  } catch { /* no sound: the screen and the live region still say it */ }
}
