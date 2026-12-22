import { renderMarkdown } from "../editor.js";
import { $, STICK_SLACK, atEnd, chatSuggestOn, dateTimeText, enterSubmits, entering, fitHeight, followTail, h, ib, ico, plural, whenText } from "./dom.js";
import * as store from "./store.js";
import { wsURL } from "./viewport.js";
import { api, on, request } from "./api.js";
import { retryUnlessSignedOut } from "./livesocket.js";
import { ask, attempt, copy, fail, lockUntilFail, toast } from "./dialogs.js";
import { attachBox, attachThumb, clip } from "./attachments.js";
import { isImage } from "./lightbox.js";
import { STATUS_LABEL, state } from "./state.js";
import { showView } from "./nav.js";
import { projectKey } from "./events.js";
import { CLEAR_COMMANDS, applyChatDelta, backInComposer, cancelTurn, chatCloseReason, duration, endPending, pendingReply, placeToolCall, savedToolCall, sendStopButton, sendWhenOpen, stopPressed, stoppedNote } from "./chatparts.js";
import { closeDetail } from "./detail.js";
import { canRework, reworkLabel, reworkTodo, takeReviewNext } from "./drawmode.js";
import { commentsFor } from "./review.js";
import { keepTodoDraft, loadTodoChat, noteTodoChat, renderChatBadge, renderChatDots, renderChatHead, renderChatPane, todoChatOwner, todoChatPrefix, viewingChat } from "./chatpane.js";
import { timeline } from "./timeline.js";
import { fmtTokens } from "./runstats.js";
import { cap, sentence } from "../textcase.js";
import { confirmRunAs } from "./people.js";
import { dictation } from "./dictation.js";
import { speakApproval, speakButton, speakReply, stopSpeaking } from "./speech.js";

// ------------------------------------------------------------------ chat
// msgStats is the small line in an answer's row: what it took (u: tokens
// in and out, time spent thinking and in all; none for answers saved before
// Dash recorded it) and when it ended (end: a time, or null).
function msgStats(u, end) {
  const parts = [];
  let title = "";
  if (u) {
    const cacheRead = u.cache_read_tokens || 0, cacheNew = u.cache_creation_tokens || 0;
    const input = (u.input_tokens || 0) + cacheRead + cacheNew;
    parts.push(`${fmtTokens(input)} in`, `${fmtTokens(u.output_tokens || 0)} out`);
    if (u.thinking_ms >= 500) parts.push(`thought ${duration(u.thinking_ms)}`);
    if (u.duration_ms) parts.push(duration(u.duration_ms));
    title = [
      `Input: ${(u.input_tokens || 0).toLocaleString()} tokens`,
      cacheRead ? `Read from cache: ${cacheRead.toLocaleString()}` : null,
      cacheNew ? `Written to cache: ${cacheNew.toLocaleString()}` : null,
      `Output: ${(u.output_tokens || 0).toLocaleString()} tokens (thinking included)`,
      u.thinking_ms ? `Thinking: ${duration(u.thinking_ms)}` : null,
      u.duration_ms ? `Total: ${duration(u.duration_ms)}` : null,
    ].filter(Boolean).join("\n");
  }
  const d = end ? new Date(end) : null, when = d && !isNaN(d) ? d : null;
  if (!parts.length && !when) return null;
  const clock = when && h("time", { dateTime: when.toISOString(), title: dateTimeText(when) }, whenText(when));
  return h("span", { class: "msg-stats" }, parts.length ? h("span", { title }, parts.join(" · ")) : null, parts.length && clock ? " · " : null, clock);
}
// savedEnd is when saved answer m ended: its start plus how long it took.
const savedEnd = (m) => (m.at && m.usage?.duration_ms ? Date.parse(m.at) + m.usage.duration_ms : m.at || null);

// NO_HOME is the home of a chat that is always the same one (see makeChat).
const NO_HOME = { owner: () => null, keep: () => {}, note: () => {} };

// makeChat drives one conversation UI: a log, its empty state and a composer.
// target() names where it runs ({prefix, ...fields sent with each turn});
// it is called once per turn sent, so it may hand out a one-time field (the
// task chat's review). prefix() is the Dash it runs on without taking that
// (attachment thumbnails and uploads ask it); it defaults to target().prefix.
// clear() deletes its saved conversation.
// The client sends the history in full each turn, with base: how many of its
// messages the server has saved (all but the new one); the server saves every
// finished turn. A project chat's server keeps the conversation itself and
// refuses a turn from an out-of-date copy ("stale": another device added to it
// or cleared it): the message goes back in the composer and stale() reloads. With resume, a turn cut off by a lost connection (Dash
// restarting, say) is sent again once Dash is back. labels ({user, assistant})
// head each message with who it's from; merge(nodes, saved) places a saved
// conversation's messages among other nodes. With shell (project and task
// chats), a message starting with "!" runs as a shell command where the
// chat runs instead of going to Claude (see shellRunner).
//
// After a reply, the server may suggest the user's next message (with the
// Account → General preference on): it shows as the empty composer's
// placeholder, Send (or Enter) sends it as it is, and Tab puts it in the
// composer to edit. Writing hides it and emptying the composer again brings
// it back; sending, a new turn or a new suggestion drops it.
//
// mode() (the task chat's switch) names where the composer sends: null for the
// chat itself, or {text, label, title, placeholder} for the send button's text
// and labels and the box's placeholder, reply: {text, label, title} for the
// button once Claude has answered, with send(q, files, owner) when the message
// goes elsewhere (Rework): it returns whether it was sent, which empties the
// composer. c.modeChanged() shows a new mode.
//
// home is for a chat shown for one thing after another (the task chat):
// owner() is the id of the one its composer and conversation belong to now,
// keep(owner, {q, files}) puts a message back in that one's draft,
// and note(owner, text, {head, tone}) tells the user about its chat, which
// they may have left.
//
// Its parts share c: the chat's state (history, the turn running as current,
// its socket, the waiting approvals and the queue), what the chat runs on
// (target) and the helpers they call one another through. Each is a function
// of c and of the options it uses: chatView (rendering), chatComposer (the
// composer: chatSendButton, chatSuggestion, chatRecall with its keys,
// chatQueue), chatTurns (sending and settling turns), shellRunner, and
// chatSocket with chatStreamHandler (the connection, and which runner the
// chat runs on), chatEdits (with edit: taking back the last turn to edit
// or retry it) and chatJump (the button to the end of the conversation).
export function makeChat({ log, empty, form, target, prefix = () => target().prefix || "", actions, clear, scroller = () => log, saved = () => {}, stale = () => {}, resume = false, labels = null, merge = (nodes) => nodes, onRunner = () => {}, onState = () => {}, shell = false, mode = () => null, home = NO_HOME, tasks = null, edit = false }) {
  // waiting: the permission requests the current turn waits on an answer to, by id.
  // queue: messages written while a reply streams ({q, files}), sent together
  // as one message once it's done.
  // turns numbers the turns sent (see chatSocket); answered is the number of the
  // last one completed in the conversation shown (0: none), which a suggestion must be for.
  // box counts the times the composer was given something else to hold (another
  // task's draft, an edit): a message waiting for its uploads isn't sent then.
  const c = { history: [], current: null, ws: null, prefix: "", waiting: new Map(), queue: [], target, resumeTries: 0, turns: 0, answered: 0, box: 0, home };
  chatView(c, { log, empty, labels, actions, scroller, merge, tasks, prefix });
  const composer = chatComposer(c, { form, mode, shell, clear });
  const turns = chatTurns(c, { stale, onState });
  shellRunner(c);
  chatEdits(c, edit, mode);
  chatJump(c);
  c.socket = chatSocket(c, { saved, resume, onRunner, onStream: chatStreamHandler(c) });
  // post sends q as a message without the composer (what is written or
  // attached there stays, and so does the mode): queued while a reply streams.
  // It returns "queued" or "sent". onComposer runs if a queued q is put back
  // in the composer instead of sent (the reply before it stopped or failed).
  const post = (q, { onComposer } = {}) => {
    if (c.current) { c.queued.push({ q, files: [], posted: true, onComposer }); return "queued"; }
    c.send(q, []);
    return "sent";
  };
  // withdraw drops q from the queue if post queued it and it still waits
  // there: true if it did.
  const withdraw = (q) => {
    const m = c.queue.findLast((x) => x.posted && x.q === q);
    if (!m) return false;
    c.unqueue(m);
    return true;
  };
  return { ...turns, ...composer, post, withdraw, toEnd: c.toEnd, get history() { return c.history; }, get busy() { return !!c.current; }, get waiting() { return c.waiting.size > 0; } };
}

// chatView renders the conversation in log (empty: what shows while it has
// no messages). It sets on c what the other parts render with: c.from(who)
// (the label heading a message, with labels), c.user(m) and c.assistant(m)
// (a message), c.cards(tasks) (the cards of the tasks an answer made, with
// tasks), c.actionRow(content) (the row under an answer: actions(content)
// and its speaker button), c.toEnd(smooth) (scrolls scroller() to the end),
// c.prefixOf() (the Dash the chat runs on), c.show(saved) (shows a saved
// conversation, its messages placed by merge) and c.nodes (each message's
// element). c.log, c.empty, c.labels, c.scroller and c.tasks are the
// options themselves.
function chatView(c, { log, empty, labels, actions, scroller, merge, tasks, prefix }) {
  Object.assign(c, { log, empty, labels, scroller, tasks });
  // smooth glides there when a new message arrives and the end is within a screen.
  const toEnd = c.toEnd = (smooth = false) => {
    if (!log.offsetParent) return;
    const sc = scroller(), near = atEnd(sc, sc.clientHeight);
    const glide = smooth && near && !matchMedia("(prefers-reduced-motion: reduce)").matches;
    sc.scrollTo({ top: sc.scrollHeight, behavior: glide ? "smooth" : "instant" });
  };
  const from = c.from = (who) => labels ? h("div", { class: "msg-from" }, labels[who]) : null;
  // The tasks the answer made show as cards under it (see taskCard).
  const cards = c.cards = (list) => (tasks ? (list || []).map((t) => taskCard(t, tasks)) : []);
  // The row under an answer, shown on hover (a tap on a touch screen):
  // actions(content), its speaker button (speech.js: shown while Spoken
  // replies is on), and what it took (usage) and when it ended (end).
  const actionRow = c.actionRow = (content, usage, end) => {
    const row = content ? actions(content) : null;
    const stats = msgStats(usage, end);
    if (!row && !stats) return null;
    const el = row || h("div", { class: "msg-actions" });
    if (content) el.append(speakButton(content));
    if (stats) el.append(stats);
    return el;
  };
  // On a touch screen, a tap on an answer shows its row (and hides it again).
  log.addEventListener("click", (e) => {
    if (!matchMedia("(hover: none)").matches || e.target.closest("a, button, summary, input, select, textarea, label, .tool, .perm, .chat-task")) return;
    if (getSelection()?.toString()) return;
    const msg = e.target.closest(".msg.assistant");
    if (!msg?.querySelector(":scope > .msg-actions")) return;
    for (const el of log.querySelectorAll(".msg.show-actions")) if (el !== msg) el.classList.remove("show-actions");
    msg.classList.toggle("show-actions");
  });
  const prefixOf = c.prefixOf = prefix;
  // The files an answer showed (show_image, show_file): images fit the reply's width, other files
  // are chips under them. A click opens the lightbox, with the answer's other files a step away.
  const nodes = c.nodes = new WeakMap();
  const addShown = c.addShown = (el, a) => {
    const row = el.querySelector(isImage(a) ? ":scope > .msg-images" : ":scope > .msg-files");
    row.hidden = el.hidden = false;
    const chip = attachThumb(a, null, { prefix: prefixOf() });
    row.append(chip);
    return chip;
  };
  const shown = c.shown = (list = []) => {
    const el = h("div", { class: "msg-shown", "data-preview-group": "", hidden: true },
      h("div", { class: "msg-images", hidden: true }),
      h("div", { class: "msg-attach msg-files", hidden: true }));
    for (const a of list) addShown(el, a);
    return el;
  };
  const assistant = c.assistant = (m) => {
    const el = h("div", { class: "msg assistant" }, from("assistant"));
    savedReply(el, m);
    el.append(...[m.attachments?.length ? shown(m.attachments) : null, ...cards(m.tasks), actionRow(m.content, m.usage, savedEnd(m))].filter(Boolean));
    nodes.set(m, el);
    return el;
  };
  const user = c.user = (m) => {
    const el = m.action ? actionNote(m) : m.shell ? c.shell.block(m, labels && from("user")).el : h("div", { class: "msg user" }, from("user"), h("div", { class: "md", innerHTML: renderMarkdown(m.content || "") }),
      m.attachments?.length ? h("div", { class: "msg-attach" }, ...m.attachments.map((a) => attachThumb(a, null, { prefix: prefixOf() }))) : null);
    nodes.set(m, el);
    return el;
  };
  c.show = (saved) => {
    const nodes = merge(saved.map((m) => m.role === "user" ? user(m) : assistant(m)), saved);
    empty.hidden = nodes.length > 0;
    log.replaceChildren(empty, ...nodes);
    toEnd();
    c.markLast();
  };
}

// savedReply puts saved answer m's text in el with its tool calls
// (m.tools) where they were, as the answer showed while it streamed (see
// chatStreamHandler's tool_use): text before a call is a reply of its own,
// and calls in a row share a line.
function savedReply(el, m) {
  let reply = h("div", { class: "reply" });
  el.append(reply);
  const tools = Array.isArray(m.tools) ? m.tools : [];
  if (!tools.length) {
    reply.innerHTML = renderMarkdown(m.content || "");
    return;
  }
  // A call's pos counts bytes of the answer's text (UTF-8, as the server saw it).
  const bytes = new TextEncoder().encode(m.content || ""), dec = new TextDecoder();
  let at = 0, since = 0;
  for (const call of tools) {
    const pos = Math.min(Math.max(Number(call.pos) || 0, at), bytes.length);
    const seg = dec.decode(bytes.subarray(at, pos));
    at = pos;
    if (seg) {
      reply.innerHTML = renderMarkdown(seg);
      const next = h("div", { class: "reply" });
      reply.after(next);
      reply = next;
    }
    const t = savedToolCall(call, since);
    since += call.duration_ms || 0;
    placeToolCall(t, reply);
  }
  reply.innerHTML = renderMarkdown(dec.decode(bytes.subarray(at)));
}

// wire is a message as sent with a turn: without its saved tool calls,
// which the server keeps (and Claude doesn't see).
const wire = ({ tools, ...m }) => m;

// chatComposer wires up the composer, form: its send button (mode() says
// where it sends, see makeChat), dictation, shell mode (with shell), the
// attachments, the suggested next message, the queue, the keys and the
// slash commands (/clear calls clear()), and sending. It sets c.form,
// c.input, c.composing(), c.att, c.shellOn(), c.isShell(q), c.autoGrow(),
// c.recall, c.queued (with c.unqueue) and c.modeChanged(), and returns what
// makeChat's caller uses of it.
function chatComposer(c, { form, mode, shell, clear }) {
  c.form = form;
  const input = c.input = form.q;
  const composing = c.composing = () => !!input.value.trim() || att.items().length > 0;
  const sendBtn = chatSendButton(c, form, mode, composing);
  // "send" (voice.js) is Enter: it sends, or queues while a reply streams.
  dictation(input, { place: (b) => sendBtn.before(b), send: () => composing() && (form.requestSubmit(), true) });

  // Images and files dropped onto the chat or pasted into its text field.
  const attachRow = h("div", { class: "attach", hidden: true });
  form.prepend(attachRow);
  const att = c.att = attachBox(attachRow, input, () => { c.busyButton(); suggestion.show(); }, { zone: form.parentElement, compact: true, prefix: c.prefixOf });
  input.before(h("button", { type: "button", class: "icon-btn attach-icon", "aria-label": "Attach files", title: "Attach files", onclick: () => att.pick() }, clip()));
  const shellMode = composerShellMode(c, form, input, shell, mode);
  const suggestion = chatSuggestion(c, input, form, att, mode);
  const queue = c.queued = chatQueue(c);
  c.unqueue = queue.unqueue;
  const commands = composerSlash(c, shell, clear);

  // While the composer is hidden (a task's page not open yet) the box measures
  // 0, and that 0 would stick as its height: it keeps its one row instead and
  // grows to its text once it shows.
  let grown = true;
  const autoGrow = c.autoGrow = () => {
    grown = input.getClientRects().length > 0;
    if (grown) fitHeight(input);
    else input.style.height = "auto";
    shellMode();
    suggestion.show();
  };
  new ResizeObserver(() => { if (!grown && input.getClientRects().length) autoGrow(); }).observe(input);
  const recall = c.recall = chatRecall(c, input, autoGrow);
  input.addEventListener("input", () => { recall.end(); autoGrow(); if (c.current) c.busyButton(); });
  const draft = composerDraft(c, input, att, recall, queue, autoGrow);
  let elsewhere = !!mode()?.send;
  c.modeChanged = () => {
    // A message sent elsewhere (Rework) replaces nothing in the chat: an edit
    // under way ends, its text kept in the composer after the draft from
    // before it, and the pencil goes.
    const now = !!mode()?.send;
    if (now) c.leaveEdit(true);
    if (now !== elsewhere) { elsewhere = now; c.markLast(); }
    c.busyButton(); suggestion.show(); shellMode();
  };
  composerSubmit(c, { form, input, att, mode, sendBtn, suggestion, queue, commands, draft });
  // attach adds files to the composer (uploaded to the chat's computer) and
  // text after what is written there: the preview's Draw → Attach to chat.
  const attach = (files, text = "") => {
    att.add(files);
    if (text) {
      recall.end();
      input.value = `${input.value.trimEnd()}${input.value.trim() ? "\n\n" : ""}${text}`;
      autoGrow();
    }
    c.busyButton();
  };
  return { input, modeChanged: c.modeChanged, clear: commands.clear, takeDraft: draft.take, putDraft: draft.put, addToDraft: draft.add, giveBack: draft.giveBack, attach };
}

// composerShellMode handles "!" commands: while its text starts with "!",
// the composer is in shell mode: a $ in place of the attach button and a
// field of another colour. A read-only chat (or a hub whose runners don't
// allow them) runs none: the text goes to Claude as it is, and the composer
// stays as it is. It sets c.shellOn() and c.isShell(q), and returns
// shellMode(), which shows the composer in shell mode or not.
function composerShellMode(c, form, input, shell, mode) {
  const shellOn = c.shellOn = () => shell && chatRunner.info?.commands !== false;
  const isShell = c.isShell = (q) => /^!\s*\S/.test(q || "");
  if (shell) input.before(h("span", { class: "shell-prompt", role: "img", "aria-label": "Shell mode" }, "$"));
  return () => {
    const on = shell && !mode()?.send && isShell(input.value.trimStart()) && shellOn();
    form.classList.toggle("shell-mode", on);
  };
}

// composerSlash sets up the slash commands, which run here instead of going
// to Claude (/clear calls clear()). Anything else starting with "/" (a path,
// say) is sent as a message. It sets c.command and returns the commands.
function composerSlash(c, shell, clear) {
  const commands = {
    // clear() returns false when the conversation stays (the user said no).
    clear: async () => { if (await clear() !== false) c.reset(); },
    help: () => toast(`/clear starts a new conversation. /help shows this.${shell ? " !command runs a shell command where the chat runs (no terminal); Claude sees it and its output next turn." : ""} Messages sent while Claude answers are queued and go once it's done; Up in an empty composer edits the last one; otherwise Up and Down step through the messages sent before. A suggested next message shows grayed out in the empty composer: Enter sends it, Tab puts it there to edit.`, { head: "Chat commands" }),
  };
  for (const name of CLEAR_COMMANDS) commands[name] = commands.clear;
  // c.command(m) is the slash command a message (queued: {q, files}) runs, if it is one.
  c.command = (m) => {
    const cmd = /^\/(\w+)$/.exec(m.q || "")?.[1].toLowerCase();
    return !m.files?.length && Object.hasOwn(commands, cmd) ? commands[cmd] : null;
  };
  return commands;
}

// composerDraft returns put, take, add and giveBack. put fills the composer with a draft
// ({q, files}; none empties it). take empties it and returns what it had,
// the queue folded in (null for nothing): a chat shown for one thing after
// another (the task chat) keeps each one's draft, and never sends one's
// queue to another. A turn still running is left to finish on its socket
// (reset follows), which notes what to give back if it fails (see leftTurn).
function composerDraft(c, input, att, recall, queue, autoGrow) {
  const put = ({ q = "", files = [] } = {}) => {
    recall.end();
    input.value = q;
    att.reset(files);
    autoGrow();
    c.busyButton();
  };
  // Uploads still under way when it takes the draft finish on their own:
  // late(files) gets the files they add, for the draft's owner.
  const take = (late) => {
    c.box++;
    const cur = c.current, m = c.history.at(-1);
    if (cur && !cur.stopping && c.ws && m?.role === "user") {
      c.ws.left = { cur, turn: cur.turn, owner: c.home.owner(), q: m.content || "", files: m.attachments || [], text: !!cur.content, kept: !!(cur.tasks?.length || cur.images?.length) };
    }
    c.leaveEdit(true);
    queue.restore();
    const d = { q: input.value, files: att.items() };
    att.carry()?.then((files) => { if (files.length) late?.(files); });
    put();
    return d.q.trim() || d.files.length ? d : null;
  };
  // add adds uploaded files to the composer's, as a draft put back has.
  const add = (files) => {
    att.set([...att.items(), ...files]);
    c.busyButton();
  };
  // giveBack puts an unanswered message back, ahead of what is written: in
  // the draft an edit under way will put back, if there is one.
  const giveBack = ({ q, files }) => {
    const e = c.editing;
    if (e) {
      e.draft = [q, e.draft.trim()].filter(Boolean).join("\n\n");
      e.files = [...files, ...e.files];
      return;
    }
    recall.end();
    queue.toComposer([{ q, files }]);
    c.busyButton();
  };
  return { put, take, add, giveBack };
}

// composerSubmit sends what the composer holds when form is submitted: to
// Claude, queued while a reply streams, as a slash or shell command, or
// through mode()'s own send (Rework).
function composerSubmit(c, { form, input, att, mode, sendBtn, suggestion, queue, commands, draft }) {
  // modeSending is the c.box whose message a mode's send (Rework) is sending
  // (null: none): a second Enter then does nothing, where it would find the
  // composer empty and send "" (which opens the Rework sheet) on top of the
  // rework already going. Another task's message doesn't wait for it.
  let modeSending = null;
  // uploaded waits for the uploads of the message submitted and answers
  // whether the composer still holds it. If not (another task was opened, or
  // an edit begun or ended), it isn't sent: it was kept with what the
  // composer held then, and the user is told.
  async function uploaded() {
    const box = c.box, owner = c.home.owner();
    await att.settled();
    if (c.box === box) return true;
    if (c.home.owner() !== owner) c.home.note(owner, "You left the task while its files were uploading. The message is kept in the task's box: send it from there.", { head: "Not sent" });
    else toast("The message box changed while files were uploading. Check it and send again.", { head: "Not sent" });
    return false;
  }
  form.addEventListener("submit", attempt(async (e) => {
    e.preventDefault();
    stopSpeaking(); // a new message stops what is read aloud
    const m = mode();
    if (m?.send) {
      const box = c.box;
      if (modeSending === box) return;
      modeSending = box;
      try { await sendInMode(m); } finally { if (modeSending === box) modeSending = null; }
      return;
    }
    // With nothing written, only a press of the button stops a reply: Enter in the text field doesn't.
    // A press just after the button turned into Stop is the second click of a
    // double-click on Send: it doesn't stop the reply that click asked for.
    if (c.current && !c.composing()) return stopPressed(e, sendBtn, c.stopSince) ? c.stop() : undefined;
    if (!await uploaded()) return;
    const files = att.items();
    // An empty composer sends the suggested message, if it shows.
    const q = input.value.trim() || (!c.current && suggestion.shown() ? c.suggestion : "");
    c.suggest();
    if (!q && !files.length) return;
    const command = c.command({ q, files });
    c.recall.end();
    input.value = "";
    c.autoGrow();
    att.reset();
    // While Claude answers, the message (or /clear, which starts a new chat) waits its turn.
    // A command sent while editing puts back what the composer had before the edit.
    if (command && (!c.current || command !== commands.clear)) { c.endEdit(true); return command(); }
    if (c.current) return queue.push({ q, files });
    if (!files.length && c.shellOn() && c.isShell(q)) { c.endEdit(true); return c.shell.run(q); }
    c.editing ? c.resend(q, files) : c.send(q, files);
  }));
  // sendInMode sends the composer through mode m's own send (Rework).
  async function sendInMode(m) {
    if (!await uploaded()) return;
    const q = input.value.trim(), files = att.items();
    // The composer empties as it goes, not once the server answers (a second
    // Enter meanwhile sends nothing twice); what wasn't sent comes back.
    if (q || files.length) draft.put();
    // The composer may hold another's draft by the time the send fails (the
    // task chat, shown for another task): what wasn't sent goes to its owner's.
    const owner = c.home.owner();
    let sent = false;
    try {
      sent = await m.send(q, files, owner);
    } finally {
      if (!sent && (q || files.length)) {
        if (c.home.owner() !== owner) c.home.keep(owner, { q, files });
        else if (!c.composing()) draft.put({ q, files });
      }
    }
  }
}

// takeBackQuestion takes an unanswered question (the last message, when
// it's the user's) back out of the conversation and puts it first in the
// queue, which finish puts back in the composer. Its node goes too: the one
// c.user made for it. A shell command's block isn't one of those: it is the
// turn's own node (cur.el), which the caller removes. It returns the message,
// or null when there was none.
function takeBackQuestion(c) {
  const m = c.history.at(-1);
  if (m?.role !== "user") return null;
  c.history.pop(); // keep history alternating
  c.queue.unshift({ q: m.content || "", files: m.attachments || [] });
  c.nodes.get(m)?.remove();
  return m;
}

// chatTurns sends turns and settles them: c.send(q, attachments) adds a
// message and asks for its answer (c.turn(target)), c.settleTurn ends one,
// c.staleTurn takes back one the server refused (and calls stale()),
// c.finish ends whichever turn runs (and calls onState(), as every change of
// whether one runs does). It returns makeChat's reset, resumeLast, stop and
// addNote.
function chatTurns(c, { stale, onState }) {
  c.onState = () => { c.markLast(); onState(); };
  // A turn that ends sends what's queued (done) or, when it was stopped or
  // failed, puts it back in the composer to send again or not.
  const finish = c.finish = (drain = false) => {
    c.current = null;
    c.waiting.clear();
    c.busyButton();
    c.onState();
    drain ? c.queued.drain() : c.queued.restore();
  };

  // settleTurn ends the reply cur: done, failed or stopped. What it said,
  // and the tasks it made, stay in the history; a reply with neither takes
  // its question back out, into the composer. A reply that's done with something in it sends
  // what's queued. The tasks' cards go under the answer, where assistant()
  // puts them when the chat is loaded again: the server has saved the answer
  // with them by now (by the time a stopped one's card is used, at least),
  // so their Queue and Discard can note what they did.
  const replyKept = (cur) => !!cur.content || cur.tasks.length > 0 || cur.images.length > 0;
  c.settleTurn = (cur, { stopped = false, failed = false } = {}) => {
    endPending(cur, { stopped });
    for (const card of c.cards(cur.tasks)) cur.el.append(entering(card));
    if (stopped) cur.el.append(stoppedNote());
    const kept = replyKept(cur);
    const row = kept ? c.actionRow(cur.content, stopped ? null : cur.usage, new Date().toISOString()) : null;
    if (row) cur.el.append(entering(row));
    // A finished answer is read aloud, with Spoken replies on.
    if (cur.content && !stopped && !failed) speakReply(cur.content, row?.querySelector(".speak-btn"));
    if (kept) {
      const m = { role: "assistant", content: cur.content, at: cur.at, ...(cur.usage && !stopped ? { usage: cur.usage } : {}), ...(cur.tasks.length ? { tasks: cur.tasks } : {}), ...(cur.images.length ? { attachments: cur.images } : {}) };
      c.history.push(m);
      c.nodes.set(m, cur.el);
    } else {
      // The question wasn't answered and the server took it back out: as
      // with a lost connection, it leaves the conversation shown and goes
      // back in the composer (finish puts the queue there) to send again.
      takeBackQuestion(c);
      cur.el.remove();
      if (failed) toast(`${cur.reply.lastChild?.textContent || "The reply failed."} Your message is back in the box: send it again.`, { head: "Not sent", tone: "error" });
    }
    if (!stopped && !failed && kept) c.answered = cur.turn;
    finish(!stopped && !failed && kept);
  };

  // reset shows another (or a cleared) conversation. A reply still streaming
  // is left to finish on its own socket, the requests it waits on denied.
  function reset(saved = []) {
    if (c.current) { denyWaiting(c); c.ws = null; finish(); }
    // An edit under way ends: the draft from before it comes back, with the
    // edited text (now a new message to send, or not) after it.
    c.leaveEdit();
    c.answered = 0; // a suggestion still on its way was for the conversation left
    c.suggest();
    c.recall.end();
    c.history = [...saved];
    c.busyButton();
    c.show(saved);
  }
  c.reset = reset;

  // With rewind, the message replaces the last turn, which chatEdits took
  // back: the server takes it out of the saved conversation too.
  c.send = (q, attachments = [], rewind = false) => {
    c.empty.hidden = true;
    const target = c.target();
    const m = { role: "user", content: q, at: new Date().toISOString(), ...(attachments.length ? { attachments } : {}) };
    c.history.push(m);
    c.log.append(entering(c.user(m)));
    turn({ ...target, ...(rewind && { rewind: true }) });
  };

  // staleTurn takes back a turn the server refused because this copy of the
  // conversation is out of date: its message goes back in the composer (with
  // what's queued) and the chat reloads.
  c.staleTurn = (text) => {
    const cur = c.current;
    if (!cur) return;
    takeBackQuestion(c);
    cur.el.remove();
    finish();
    toast(text, { head: "Chat reloaded" });
    stale();
  };

  // stop ends the reply streaming now. What it said so far stays (the server
  // saves it too); a reply with nothing in it yet takes its question back out
  // (and the server drops what text reached it meanwhile).
  function stop() {
    const cur = c.current;
    if (!cur) return;
    if (cur.shell) return c.shell.stop(cur);
    cancelTurn(c.ws, !replyKept(cur));
    c.settleTurn(cur, { stopped: true });
  }
  c.stop = stop;

  // turn asks for an answer to the last question in history, replacing
  // whatever is left of an earlier try.
  const turn = c.turn = ({ prefix = "", ...fields }) => {
    const next = { ...pendingReply(c.from("assistant")), tasks: [], images: [], target: { prefix, ...fields }, at: new Date().toISOString(), turn: ++c.turns };
    c.current ? c.current.el.replaceWith(next.el) : c.log.append(next.el);
    c.toEnd(true);
    c.current = next;
    c.waiting.clear(); // an earlier try's went with its connection
    c.suggest();
    c.busyButton();
    c.onState();
    const ws = c.socket(prefix);
    ws.fields = fields;
    const cur = c.current;
    // A turn stopped (or replaced) while the socket connects isn't sent; one whose task was left is.
    sendWhenOpen(ws, { type: "send", turn: cur.turn, ...fields, ...(chatSuggestOn() && { suggest: true }), base: c.history.length - 1, messages: c.history.map(wire) }, () => c.current === cur || ws.left?.cur === cur);
  };

  // resumeLast answers a question left unanswered in a saved conversation.
  function resumeLast() {
    if (c.current || c.history.at(-1)?.role !== "user" || c.history.at(-1).shell || c.history.at(-1).action) return;
    c.empty.hidden = true;
    turn(c.target());
  }

  // addNote shows m, an action note the server saved at the end of the
  // conversation (see taskCard). While a turn runs, the server has it
  // before the turn's messages: the chat reloads once the turn ends.
  function addNote(m) {
    if (c.current || c.history.some((x) => x.action && x.action.kind === m.action?.kind && x.action.todo === m.action?.todo)) return;
    c.empty.hidden = true;
    c.history.push(m);
    c.log.append(entering(c.user(m)));
    c.toEnd(true);
    c.markLast();
  }

  return { reset, resumeLast, stop, addNote };
}

// chatSendButton sets c.busyButton, which shows the send button for the
// moment: while a reply streams it stops it instead, unless there's something
// in the composer (composing()): then it queues that. mode() is the chat's
// mode (see makeChat). c.stopSince is when the button last turned into Stop
// (0 while it isn't). It returns the button.
function chatSendButton(c, form, mode, composing) {
  const sendBtn = form.querySelector("button:not([type=button])");
  const look = sendStopButton(sendBtn);
  c.busyButton = () => {
    // Once Claude has answered, the next message is a reply, not a first question.
    const m0 = mode(), m = m0?.reply && c.history.some((x) => x.role === "assistant") ? { ...m0, ...m0.reply } : m0;
    // A message sent elsewhere doesn't wait for the reply, so it's never queued.
    const replying = !!c.current && !m?.send;
    const stopping = replying && !composing();
    if (stopping && !c.stopSince) c.stopSince = performance.now();
    if (!stopping) c.stopSince = 0;
    sendBtn.disabled = false;
    const what = c.current?.shell ? "command" : "reply";
    look(stopping, {
      label: stopping ? `Stop the ${what}` : replying ? "Queue the message" : m?.label || look.label,
      title: stopping ? "Stop" : replying ? `Queue: sent when the ${what} is done` : m?.title || "",
    });
    const text = sendBtn.querySelector(".send-text");
    if (text && m?.text) text.textContent = replying ? "Queue" : m.text;
  };
  return sendBtn;
}

// chatSuggestion shows the suggested next message (c.suggestion). It stays
// pending while the composer has something in it (written or attached in
// att), and shows (as the placeholder) whenever it's empty. It sets
// c.suggest(text), which sets it ("" drops it), and returns show(), which
// shows it or the usual placeholder, and shown(), whether it shows.
function chatSuggestion(c, input, form, att, mode) {
  const placeholder = input.placeholder, placeholderTitle = input.title, inputLabel = input.getAttribute("aria-label");
  c.suggestion = "";
  // A small cue beside the grayed-out suggestion: Tab takes it to edit.
  const cue = h("div", { class: "suggest-cue", "aria-hidden": "true", hidden: true }, h("kbd", {}, "Tab"), " to edit");
  form.prepend(cue);
  // A suggestion is for the chat: a message sent elsewhere doesn't show it.
  const shown = () => !!c.suggestion && !input.value && !att.items().length && !mode()?.send;
  const show = () => {
    const on = shown();
    cue.hidden = !on;
    input.placeholder = on ? c.suggestion : mode()?.placeholder || placeholder;
    if (inputLabel) input.setAttribute("aria-label", mode()?.inputLabel || inputLabel);
    input.title = on ? (matchMedia("(pointer: coarse)").matches ? "Send sends this suggestion" : "Enter sends this suggestion; Tab puts it in the box to edit") : placeholderTitle;
    form.classList.toggle("suggesting", on);
  };
  c.suggest = (text = "") => {
    c.suggestion = text;
    show();
  };
  document.addEventListener("dash:chatsuggest", () => { if (!chatSuggestOn()) c.suggest(); });
  c.suggestionShown = shown;
  return { show, shown };
}

const resumeMax = 5;

// chatSocket returns c.socket(prefix): the chat's websocket to the Dash at
// prefix, opened anew when there's none (or it's to another Dash). Messages
// from it go to onStream, and which runner it runs on to onRunner(name) as
// well. An abandoned socket (one reset left
// streaming) finishes its reply on its own, and saved(fields) is told when it
// has. With resume, a turn cut off by a lost connection is sent again, up to
// resumeMax times in a row.
function chatSocket(c, { saved, resume, onRunner, onStream }) {
  return (prefix) => {
    if (c.ws && c.ws.readyState <= 1 && c.prefix === prefix) return c.ws;
    c.ws?.close();
    const ws = c.ws = new WebSocket(wsURL(on(prefix, "/ws/chat")));
    c.prefix = prefix;
    ws.onmessage = (m) => {
      const d = JSON.parse(m.data);
      d.text ??= ""; // omitted when empty
      // An abandoned socket (see reset) finishes its reply so the server saves it.
      if (ws !== c.ws) {
        return leftTurn(c, ws, d, saved);
      }
      c.resumeTries = 0; // the connection works again
      if (d.kind === "suggestion") {
        // Only for an idle, empty composer, and the last turn completed in the
        // conversation shown: a late one (a new turn started, the user is
        // writing, or another task's chat or a cleared one shows) is dropped.
        if (d.turn && d.turn === c.answered && !c.current && !c.composing() && chatSuggestOn() && d.text) c.suggest(d.text);
        return;
      }
      // The socket stays open across a stop: what a stopped turn sent before
      // the server had the cancel (text, a done, a stale) can arrive after
      // the next turn started, and is dropped. The server echoes each turn's
      // number on its deltas.
      if (d.turn && d.turn !== c.current?.turn) return;
      if (d.kind === "stale") return c.staleTurn(d.text);
      if (d.kind === "runner") onRunner(d.text);
      onStream(ws, d);
    };
    ws.onclose = async (e) => {
      if (ws !== c.ws && ws.left) return leftUnanswered(c, ws, chatCloseReason(e) || "The connection was lost.", { closed: true });
      if (ws !== c.ws || !c.current) return;
      const refused = chatCloseReason(e);
      if (refused) {
        // The server refuses a conversation this long (see maxChatFrame). As
        // with a lost connection, the question goes back in the composer and
        // out of the conversation, so Edit and Retry stay on the last turn.
        c.ws = null;
        takeBackQuestion(c);
        c.current.el.remove();
        c.finish();
        toast(`${refused} Your message is back in the box.`, { head: "Not sent", tone: "error" });
        return;
      }
      if (c.current.shell) {
        // Whether it ran (and was saved) isn't known: the saved chat says.
        c.shell.ended(c.current, { error: "Connection lost: reload to see whether it ran" }, false);
        return;
      }
      c.ws = null;
      // Sent again a few times, waiting longer each time; signed out goes to
      // the login page first.
      if (resume && c.resumeTries < resumeMax) {
        const cur = c.current, tries = c.resumeTries++;
        cur.reply.textContent = "Connection lost. Picking up when Dash is back…";
        // Signed out, the chat resumes after signing in.
        if (await retryUnlessSignedOut(tries, { retryMs: 1500, maxMs: 30000 }) && c.current === cur && !c.ws) c.turn(cur.target);
        return;
      }
      if (resume) {
        // Still down: the question stays saved, and a reload answers it (resumeLast).
        c.resumeTries = 0;
        c.current.el.classList.remove("pending");
        c.current.el.classList.add("error");
        c.current.reply.textContent = "Connection lost. Reload when Dash is back to get the answer.";
        c.finish();
        return;
      }
      // The question wasn't answered (nor saved): it goes back in the
      // composer, as a stale turn's does, to send again.
      takeBackQuestion(c);
      c.current.el.remove();
      c.finish();
      toast("Your message is back in the box: send it again.", { head: "Connection lost", tone: "error" });
    };
    return ws;
  };
}

// leftTurn handles message d from an abandoned socket ws (see reset), which
// closes once its turn is over; saved(fields) is told when the server saved it.
// ws.left (set by the draft's take) is the turn of a task that was left while
// it ran; a cleared chat's has none, and its end is nobody's business.
function leftTurn(c, ws, d, saved) {
  const left = ws.left;
  // What a turn stopped before this one still sends isn't this one's.
  if (left && d.turn && d.turn !== left.turn) return;
  if (d.kind === "permission") {
    denyLeft(c, ws, d);
    return;
  }
  if (left && d.kind === "text" && d.text) left.text = true;
  if (left && d.kind === "tool_result" && !d.is_error && (d.task?.id || d.attachment?.id)) left.kept = true;
  if (!["done", "error", "stale", "shell_done"].includes(d.kind)) return;
  // The server saves a reply that is done with something in it, and a failed
  // one only if it made a task or showed a file (see runClaudeTurn).
  const failed = d.kind === "error" || d.kind === "stale";
  if (left && !left.kept && (failed || (d.kind === "done" && !left.text))) {
    leftUnanswered(c, ws, d.text || "The reply was empty.");
  } else {
    if (left && failed) c.home.note(left.owner, sentence(d.text || "The reply failed."), { head: "Reply failed", tone: "error" });
    if (left || !failed) saved(ws.fields);
  }
  ws.left = null;
  ws.close();
}

// denyLeft answers no to permission request d of the turn left on ws: nobody
// sees it any more. A left task's is told, once a turn however many it asks for.
function denyLeft(c, ws, d) {
  ws.send(JSON.stringify({ type: "permission", id: d.id, decision: "deny" }));
  const left = ws.left;
  if (!left || left.denied) return;
  left.denied = true;
  const what = d.tool === "AskUserQuestion" ? "Claude asked you a question" : `Claude asked to use ${d.tool || "a tool"}`;
  c.home.note(left.owner, `${what}, but you had left the task, so the answer was no. Ask again from its chat.`, { head: "Request denied" });
}

// denyWaiting denies the requests on screen as the conversation is left (see
// reset): their cards go with it.
function denyWaiting(c) {
  if (c.ws?.readyState === 1) for (const d of c.waiting.values()) denyLeft(c, c.ws, d);
  c.waiting.clear();
}

// leftUnanswered puts the message of ws.left, which got no answer (why), back
// in its task's draft and says so. closed: its connection was lost, so whether
// a "!" command ran isn't known: that one isn't put back, to not run it twice.
function leftUnanswered(c, ws, why, { closed = false } = {}) {
  const left = ws.left;
  ws.left = null;
  if (closed && left.cur.shell) {
    c.home.note(left.owner, `${sentence(why)} Open the task to see whether the command ran.`, { head: "Connection lost", tone: "error" });
    return;
  }
  c.home.keep(left.owner, { q: left.q, files: left.files });
  c.home.note(left.owner, `${sentence(why)} Your message is back in the task's box: send it again.`, { head: "Not answered", tone: "error" });
}

// chatRecall steps through the messages sent in this conversation, as a
// shell's history does: Up on the composer's first line shows the one before,
// Down on its last line the one after, and past the newest what was being
// written. Typing ends the browsing (end()), so an edited message isn't lost
// to a later Down. It handles the composer's other keys too: Tab takes the
// suggestion, Up in an empty composer the last queued message, Enter sends.
function chatRecall(c, input, autoGrow) {
  const recall = {
    pos: null, list: [], draft: "",
    end() { recall.pos = null; },
    step(dir) {
      const v = input.value, a = input.selectionStart, b = input.selectionEnd;
      if (dir < 0 ? v.lastIndexOf("\n", a - 1) >= 0 : v.indexOf("\n", b) >= 0) return false;
      if (recall.pos === null) {
        if (dir > 0) return false;
        recall.list = c.history.filter((m) => m.role === "user" && !m.action && m.content?.trim()).map((m) => m.content)
          .filter((q, i, all) => q !== all[i - 1]);
        if (!recall.list.length) return false;
        recall.draft = v;
        recall.pos = recall.list.length;
      }
      const next = recall.pos + dir;
      if (next < 0) return false;
      input.value = next >= recall.list.length ? recall.draft : recall.list[next];
      recall.pos = next >= recall.list.length ? null : next;
      autoGrow();
      input.setSelectionRange(input.value.length, input.value.length);
      c.busyButton();
      return true;
    },
  };
  input.addEventListener("keydown", (e) => {
    // Tab in an empty composer puts the suggested message in it to edit;
    // otherwise Tab moves the focus as usual.
    if (e.key === "Tab" && !e.shiftKey && !e.ctrlKey && !e.altKey && !e.metaKey && c.suggestionShown()) {
      e.preventDefault();
      // It stays pending: emptying the composer shows it again.
      input.value = c.suggestion;
      autoGrow();
      input.setSelectionRange(input.value.length, input.value.length);
      return;
    }
    // Up in an empty composer takes the last queued message back to edit.
    if (e.key === "ArrowUp" && !input.value && c.queue.length) {
      e.preventDefault();
      return c.unqueue(c.queue.at(-1), true);
    }
    // Up on the first line and Down on the last step through the messages sent before.
    if ((e.key === "ArrowUp" || e.key === "ArrowDown") && !e.shiftKey && !e.ctrlKey && !e.altKey && !e.metaKey && recall.step(e.key === "ArrowUp" ? -1 : 1)) {
      e.preventDefault();
      return;
    }
  });
  // Enter sends on devices with a hardware keyboard; on touch keyboards Enter adds a line.
  enterSubmits(input, () => c.form.requestSubmit());
  return recall;
}

// chatQueue holds the messages written while a reply streams (c.queue). The
// queue shows above the composer: tap a message to take it back to edit, ×
// drops it.
function chatQueue(c) {
  const { input, att } = c;
  const row = h("div", { class: "chat-queue", hidden: true });
  c.form.prepend(row);
  const render = () => {
    row.hidden = !c.queue.length;
    row.replaceChildren(...c.queue.map((m) => h("div", { class: "queued" },
      h("button", { type: "button", class: "queued-text", title: "Edit this queued message", onclick: () => unqueue(m, true) },
        h("span", { class: "queued-tag" }, "Queued"),
        h("span", { class: "queued-body" }, m.q || plural(m.files.length, "file")),
        m.q && m.files.length ? h("span", { class: "queued-files" }, `+${m.files.length}`) : null),
      h("button", { type: "button", class: "chip-x", "aria-label": "Remove from the queue", title: "Remove", onclick: () => unqueue(m) }, "×"))));
    c.busyButton();
  };
  // edit puts the messages back in the composer, ahead of what's in it already.
  const toComposer = (msgs) => {
    if (!msgs.length) return;
    c.suggest();
    backInComposer(input, ...msgs.map((m) => m.q));
    att.set([...msgs.flatMap((m) => m.files), ...att.items()]);
    c.autoGrow();
    for (const m of msgs) m.onComposer?.();
  };
  function unqueue(m, edit = false) {
    c.queue = c.queue.filter((x) => x !== m);
    if (edit) { toComposer([m]); input.focus(); }
    render();
  }
  function push(m) {
    c.queue.push(m);
    render();
  }
  function restore() {
    if (!c.queue.length) return;
    toComposer(c.queue);
    c.queue = [];
    render();
  }
  function drain() {
    if (!c.queue.length) return;
    // A queued command (/clear) runs once the reply is done; what's queued after it follows.
    const command = c.command(c.queue[0]);
    if (command) {
      c.queue.shift();
      render();
      return attempt(async () => { await command(); drain(); })();
    }
    // A queued "!" command runs on its own; what's queued after it waits for it.
    const cmd = (m) => !m.files.length && c.shellOn() && c.isShell(m.q);
    if (cmd(c.queue[0])) {
      const m = c.queue.shift();
      render();
      return c.shell.run(m.q);
    }
    const i = c.queue.findIndex(cmd), take = i < 0 ? c.queue : c.queue.slice(0, i);
    c.queue = i < 0 ? [] : c.queue.slice(i);
    const q = take.map((m) => m.q).filter(Boolean).join("\n\n"), files = take.flatMap((m) => m.files);
    render();
    c.send(q, files);
  }
  return { push, unqueue, restore, drain, toComposer };
}

// chatStreamHandler returns what handles a message from the chat's current
// socket ws: it fills in the reply streaming (or the command running) in it.
function chatStreamHandler(c) {
  return (ws, d) => {
    const cur = c.current;
    if (!cur) return;
    const sc = c.scroller();
    if (cur.shell) {
      // A command's output and result grow its block: a log at its end
      // (measured before it grows) follows them, as it follows a reply. So
      // does one showing the block's start: a quick command answers while
      // the glide to the new block (see run) is still on its way.
      const end = atEnd(sc, STICK_SLACK) ||
        cur.b.el.getBoundingClientRect().top < sc.getBoundingClientRect().bottom;
      c.shell.delta(cur, d);
      if (end) c.toEnd();
      return;
    }
    // A log at its end follows the reply. It's measured before the delta
    // grows it: a permission card or a figure can add more than STICK_SLACK.
    const end = atEnd(sc, STICK_SLACK);
    const answered = (id) => { if (c.waiting.delete(id)) c.onState(); };
    if (d.kind === "usage") cur.usage = d.usage;
    else applyChatDelta(cur, d, {
      log: c.log,
      decide: (id, decision, answers) => {
        ws.send(JSON.stringify({ type: "permission", id, decision, answers }));
        answered(id); // now: leaving before the server confirms it mustn't deny it
      },
      toolResult: (t, d) => {
        // A task create_todo made: its card shows under the answer once the
        // turn ends (settleTurn), when the server has saved it with the task.
        if (t && d.task?.id && !d.is_error && c.tasks) cur.tasks.push(d.task);
        // A file show_image or show_file showed: below the reply's text, as when the chat is loaded again.
        if (d.attachment?.id && !d.is_error) {
          cur.images.push(d.attachment);
          const el = cur.el.querySelector(":scope > .msg-shown") || cur.el.appendChild(c.shown());
          entering(c.addShown(el, d.attachment));
        }
      },
      permission: (d) => {
        speakApproval(d);
        c.waiting.set(d.id, d);
        c.onState();
      },
      permissionDecided: (d) => answered(d.id),
      error: (d) => {
        cur.el.classList.add("error");
        cur.reply.append(h("p", {}, d.text));
        c.settleTurn(cur, { failed: true });
      },
      done: () => c.settleTurn(cur),
    });
    if (end) c.toEnd();
  };
}

// chatEdits lets the user take back the conversation's last turn, with edit
// (a chat whose saved conversation can lose it): the pencil on their last
// message (not while mode() sends elsewhere) puts it in the composer, where sending replaces it and its answer
// (Esc or × keeps them), and Retry under the last answer asks for it again.
// It sets c.markLast() (puts the two on the last turn, while no turn runs),
// c.editing (the edit under way: {m, draft, files}), c.endEdit(restore)
// (ends it, with restore putting back what the composer had),
// c.leaveEdit(changed) (ends it, keeping the edited message in the composer
// too) and c.resend(q, files) (sends the edited message).
function chatEdits(c, edit, mode) {
  const { input, att, form, log } = c;
  const plain = (m) => m?.role === "user" && !m.shell && !m.action;
  // The last turn: its question q and answer a, if it has one. An answer that
  // made tasks stays: taking it back would leave its drafts behind.
  const lastTurn = () => {
    const hist = c.history, last = hist.at(-1);
    if (plain(last)) return { q: last };
    if (last?.role === "assistant" && !last.tasks?.length && plain(hist.at(-2))) return { q: hist.at(-2), a: last };
    return null;
  };
  const cancel = ib({ type: "button", class: "icon-btn edit-cancel", hidden: true, "aria-label": "Cancel edit", title: "Cancel edit", onclick: () => { endEdit(true); input.focus(); } }, "x");
  input.before(cancel);
  const unmark = () => { for (const el of log.querySelectorAll(".msg.editing")) el.classList.remove("editing"); };
  c.editing = null;

  c.markLast = () => {
    for (const b of log.querySelectorAll(".msg-edit, .msg-retry")) b.remove();
    const t = edit && !c.current && !mode()?.send && lastTurn();
    if (!t) return;
    c.nodes.get(t.q)?.append(h("button", { type: "button", class: "msg-edit", "aria-label": "Edit", title: "Edit", onclick: () => startEdit(t.q) }, ico("edit")));
    if (t.a) c.nodes.get(t.a)?.querySelector(".msg-actions")?.prepend(msgIcon({ class: "msg-retry", onclick: retry }, "redo", "Retry"));
  };

  function startEdit(m) {
    if (c.current || mode()?.send || lastTurn()?.q !== m) return;
    c.box++;
    // Uploads still under way are kept too: they join the draft once it is put back.
    if (!c.editing) { const n = att.pending(); c.editing = { draft: input.value, files: att.items(), late: n ? att.carry() : null, n }; }
    c.editing.m = m;
    unmark();
    c.nodes.get(m)?.classList.add("editing");
    c.suggest();
    c.recall.end();
    input.value = m.content || "";
    att.reset(m.attachments || []);
    form.classList.add("editing");
    cancel.hidden = false;
    c.autoGrow();
    c.busyButton();
    input.focus();
    input.setSelectionRange(input.value.length, input.value.length);
  }
  const endEdit = c.endEdit = (restore = false) => {
    if (!c.editing) return;
    const { draft, files, late, n } = c.editing;
    c.editing = null;
    c.box++;
    unmark();
    form.classList.remove("editing");
    cancel.hidden = true;
    if (!restore) return;
    input.value = draft;
    att.reset(files);
    if (late) att.join(late, n);
    c.autoGrow();
    c.busyButton();
  };
  // leaveEdit ends the edit under way, if any, for something else to show: the
  // draft from before it comes back, with the edited message (its uploads
  // under way too) after it. changed: not one that is still as it was sent.
  c.leaveEdit = (changed = false) => {
    if (!c.editing) return;
    const { m } = c.editing, q = input.value.trim(), files = att.items(), n = att.pending(), late = n ? att.carry() : null;
    endEdit(true);
    const ids = (list) => list.map((a) => a.id).join();
    if (changed && !n && q === (m.content || "").trim() && ids(files) === ids(m.attachments || [])) return;
    if (!q && !files.length && !n) return;
    input.value = [input.value.trim(), q].filter(Boolean).join("\n\n");
    att.set([...att.items(), ...files]);
    if (late) att.join(late, n);
    c.autoGrow();
    c.busyButton();
  };
  input.addEventListener("keydown", (e) => {
    if (e.key !== "Escape" || !c.editing) return;
    e.preventDefault();
    e.stopPropagation();
    endEdit(true);
  });

  // takeBack takes m and what follows it out of the conversation shown.
  const takeBack = (m) => {
    for (const x of c.history.splice(c.history.lastIndexOf(m))) c.nodes.get(x)?.remove();
  };
  // A turn that changed meanwhile (a note added, say) isn't replaced: the message goes as a new one.
  // What the composer had before the edit comes back once it is sent.
  c.resend = (q, files) => {
    const m = c.editing?.m;
    endEdit(true);
    if (!m || lastTurn()?.q !== m) return c.send(q, files);
    takeBack(m);
    c.send(q, files, true);
  };
  function retry() {
    const t = lastTurn();
    if (c.current || !t?.a) return;
    endEdit(true);
    takeBack(t.a);
    c.turn({ ...c.target(), rewind: true });
  }
}

// chatJump shows a ↓ over the end of the conversation while it is
// scrolled up from there; it goes to the end. c.jumpCheck() updates it.
function chatJump(c) {
  const btn = h("button", { type: "button", class: "jump-end", hidden: true, "aria-label": "Jump to latest", onclick: () => {
    const sc = c.scroller();
    sc.scrollTo({ top: sc.scrollHeight, behavior: matchMedia("(prefers-reduced-motion: reduce)").matches ? "instant" : "smooth" });
  } }, ico("down"));
  c.form.prepend(btn);
  c.jumpCheck = () => {
    const sc = c.scroller();
    btn.hidden = !c.log.offsetParent || atEnd(sc, 80);
  };
  const sc = c.scroller();
  sc.addEventListener("scroll", c.jumpCheck, { passive: true });
  new ResizeObserver(c.jumpCheck).observe(sc);
  // Whatever grows it: text streaming in, a tool call opened, a message added.
  new MutationObserver(c.jumpCheck).observe(c.log, { childList: true, subtree: true, characterData: true });
}

// shellRunner runs "!" commands where the chat runs, each shown as a block in
// the log. Its message, with the result, is saved in the conversation, which
// Claude sees next turn.
function shellRunner(c) {
  // A "!" command as a block in the log: the command, where it ran, its
  // output (streaming in while it runs) and how it ended. head: the "You"
  // label of a chat whose messages are labelled.
  function block(m, head = null) {
    const sh = m.shell, command = sh?.command ?? m.content.replace(/^\s*!\s*/, "");
    const since = m.at ? Date.parse(m.at) : Date.now();
    const status = h("span", { class: "shell-status" });
    const where = h("div", { class: "shell-where" });
    const out = h("pre", { class: "shell-out" });
    const note = h("div", { class: "shell-note", hidden: true });
    const el = h("div", { class: "msg shell" }, head,
      h("div", { class: "shell-head" }, h("code", { class: "shell-line", title: command }, h("b", {}, "!"), ` ${command}`), status), where, out, note);
    const b = { el, status, where, out, note, since };
    if (sh) result(b, sh);
    else {
      el.classList.add("running");
      status.replaceChildren(h("span", { class: "act-spin", "aria-hidden": "true" }), h("span", { class: "tool-time", "data-since": String(since) }));
      out.textContent = "";
    }
    return b;
  }
  // result shows how a command ended (sh: the server's record of it).
  function result(b, sh) {
    b.el.classList.remove("running");
    const failed = !!sh.error || sh.exit_code !== 0;
    b.el.classList.toggle("failed", failed);
    const time = sh.duration_ms >= 1000 ? ` · ${duration(sh.duration_ms)}` : "";
    const how = sh.error ? cap(sh.error) : `Exit ${sh.exit_code}`;
    b.status.replaceChildren(h("span", { class: `shell-exit ${failed ? "bad" : "ok"}`, title: sh.error ? sentence(sh.error) : `Exit code ${sh.exit_code}` }, how + time));
    if (sh.dir || sh.runner) { b.where.hidden = false; b.where.textContent = `In ${sh.dir || "?"}${sh.runner ? ` on ${sh.runner}` : ""}`; }
    else b.where.hidden = true;
    b.out.textContent = sh.output || (sh.error ? "" : "(no output)");
    b.out.hidden = !b.out.textContent;
    const notes = [];
    if (sh.truncated) notes.push(h("p", {}, "Long output: its start and end are kept, and that's what Claude sees."));
    if (failed && sh.exit_code !== undefined) {
      notes.push(h("p", {}, "Commands here run without a terminal or input: interactive programs (vim, top, less, a password prompt…) fail or wait until the timeout. ",
        ib({ class: "link", onclick: () => { closeDetail(); showView("run"); } }, "terminal", "Open Code → Shell"), " for those."));
    }
    b.note.hidden = !notes.length;
    b.note.replaceChildren(...notes);
  }
  // run runs q ("!command") where the chat runs.
  function run(q) {
    c.suggest();
    c.empty.hidden = true;
    const m = { role: "user", content: q, at: new Date().toISOString() };
    c.history.push(m);
    const b = block(m, c.labels && c.from("user"));
    c.log.append(entering(b.el));
    const id = Math.random().toString(36).slice(2, 10);
    const cur = c.current = { shell: true, id, m, b, el: b.el, out: "", turn: ++c.turns };
    c.toEnd(true);
    c.busyButton();
    c.onState();
    const { prefix = "", ...fields } = c.target();
    delete fields.review; // a command reviews nothing
    const ws = c.socket(prefix);
    ws.fields = fields;
    // A command stopped (or replaced) while the socket connects isn't sent; one whose task was left is.
    sendWhenOpen(ws, { type: "shell", id, turn: cur.turn, ...fields, base: c.history.length - 1, messages: c.history.map(wire) },
      () => (c.current === cur || ws.left?.cur === cur) && !cur.stopping && (cur.sent = true));
  }
  // The live output is capped: the saved result keeps its start and end.
  const maxLive = 200_000;
  function delta(cur, d) {
    if (d.id && d.id !== cur.id) return;
    if (d.kind === "shell_output") {
      cur.out += d.text;
      if (cur.out.length > maxLive) cur.out = `[… earlier output not shown …]\n${cur.out.slice(-maxLive * 3 / 4)}`;
      followTail(cur.b.out, cur.out);
    } else if (d.kind === "shell_done" && d.shell) {
      ended(cur, d.shell, true);
    } else if (d.kind === "error") {
      ended(cur, { error: d.text }, false);
    }
  }
  // ended settles the current command: ran (its message, with sh, stays
  // in the conversation, as the server saved it) or not (taken back out).
  function ended(cur, sh, ran) {
    if (c.current !== cur) return;
    clearTimeout(cur.giveUp);
    if (ran) {
      cur.m.shell = sh;
      result(cur.b, sh);
    } else {
      cur.b.el.classList.remove("running");
      cur.b.el.classList.add("failed", "error");
      cur.b.status.replaceChildren(h("span", { class: "shell-exit bad" }, "Didn't run"));
      cur.b.note.hidden = false;
      cur.b.note.replaceChildren(h("p", {}, sentence(sh.error)));
      if (c.history.at(-1) === cur.m) c.history.pop();
    }
    c.finish(ran);
  }
  // stop stops the command; its result (what it printed until then)
  // still comes back, and is kept.
  function stop(cur) {
    if (cur.stopping) return;
    cur.stopping = true;
    // Not sent yet (the socket is still connecting): it never starts, and
    // there is nothing to cancel on the server.
    if (!cur.sent) return ended(cur, { error: "stopped before it started" }, false);
    cur.b.status.replaceChildren(h("span", { class: "act-spin", "aria-hidden": "true" }), " Stopping…");
    cancelTurn(c.ws);
    cur.giveUp = setTimeout(() => ended(cur, { command: cur.m.content.replace(/^\s*!\s*/, ""), output: cur.out, exit_code: -1, error: "stopped" }, true), 15000);
  }
  return c.shell = { block, run, delta, ended, stop };
}

// ------------------------------------------------------------------ task cards
// A task Claude made in a project chat (create_todo) shows as a card under
// the answer, once the turn has ended (and the answer is saved). While
// it's a draft, Queue, Open and Discard act on it with the task's own
// routes (Discard asks first: the draft is deleted for good); Queue and Discard then add a note to the chat ("You
// queued *…*.") that Claude sees next turn. Once it isn't a draft (queued or
// deleted here or elsewhere) the card says what it is now. ops (the chat's
// tasks option): {prefix(), local() (whether state.todos has the chat's
// project's tasks), open(id), note(todo, kind)}.
const TASK_DONE = { queued: "Queued ✓", discarded: "Discarded" };
// The cards shown (or once shown: those gone from the page are dropped as
// they're met), to follow their tasks' changes.
const taskCards = new Set();

// taskStatus is t's status for its card: "deleted" when it's gone, null
// when it can't be read.
async function taskStatus(id, ops) {
  const t = ops.local?.() && state.todos.get(id);
  if (t) return t.status;
  try {
    return (await api("GET", `/api/todos/${id}`, null, ops.prefix())).status;
  } catch (e) {
    return e.status === 404 ? "deleted" : null;
  }
}

// noteTask adds the chat's note that task id was queued or discarded (kind).
// A stopped answer is saved, with its tasks, a moment after the chat let go
// of it: until then the server knows no such task in the chat (404), so the
// note is tried again for a few seconds.
async function noteTask(ops, id, kind) {
  for (let i = 0; ; i++) {
    try {
      return await ops.note(id, kind);
    } catch (x) {
      if (x.status !== 404 || i >= 8) throw x;
      await new Promise((r) => setTimeout(r, 500));
    }
  }
}

function taskCard(task, ops) {
  const label = task.title || task.id;
  const tag = h("span", { class: "chat-task-tag" }, "Task");
  const actions = h("div", { class: "chat-task-actions" });
  const err = h("p", { class: "chat-task-error", role: "alert", hidden: true });
  const el = h("div", { class: "chat-task", role: "group", tabindex: "-1", "aria-label": `Task: ${label}`, "data-todo": task.id },
    h("div", { class: "chat-task-head" }, tag, h("span", { class: "chat-task-title", title: label }, label)), actions, err);
  const card = { el, task, ops, status: undefined, done: "" };
  const open = () => ib({ type: "button", class: "btn small", title: "Open the task", onclick: attempt(() => ops.open(task.id)) }, "external", "Open");
  // act runs one of the buttons: the call, then the chat's note. An error
  // shows on the card and leaves the buttons.
  const act = (kind, call, sure = null) => async () => {
    if (sure && !await ask(sure)) return;
    err.hidden = true;
    try {
      await lockUntilFail([...actions.querySelectorAll("button")], call);
    } catch (x) {
      err.hidden = false;
      err.textContent = x.message || String(x);
      return;
    }
    card.done = kind;
    // The button pressed is gone: the focus stays on the card.
    const refocus = el.contains(document.activeElement) || !document.activeElement || document.activeElement === document.body;
    renderTaskCard(card, kind === "queued" ? "queued" : "deleted");
    if (refocus) (actions.querySelector("button") || el).focus();
    try {
      await noteTask(ops, task.id, kind);
    } catch (x) {
      err.hidden = false;
      err.textContent = `${kind === "queued" ? "Queued" : "Discarded"}, but the chat couldn't note it: ${x.message || x}`;
    }
  };
  card.buttons = () => [
    ib({ type: "button", class: "btn small primary", title: "Queue it to run", onclick: act("queued", () => api("POST", `/api/todos/${task.id}/enqueue`, null, ops.prefix())) }, "queue", "Queue"),
    open(),
    ib({ type: "button", class: "btn small danger", title: "Delete this draft", onclick: act("discarded", () => api("DELETE", `/api/todos/${task.id}`, null, ops.prefix()),
      { title: `Delete “${label}”?`, body: "The draft is deleted for good.", ok: "Delete", danger: true }) }, "trash", "Discard"),
  ];
  card.open = open;
  card.tag = tag;
  card.actions = actions;
  taskCards.add(card);
  renderTaskCard(card, undefined);
  taskStatus(task.id, ops).then((s) => { if (card.status === undefined) renderTaskCard(card, s); });
  return el;
}

// renderTaskCard shows card's task as having status s (undefined: not
// known yet; null: couldn't be read).
function renderTaskCard(card, s) {
  card.status = s;
  const { actions, tag } = card;
  if (s === undefined) { tag.textContent = "Task"; actions.replaceChildren(); return; }
  if (s === "draft") {
    tag.textContent = "Draft";
    actions.replaceChildren(...card.buttons());
    return;
  }
  const word = s === "deleted" ? (card.done === "discarded" ? TASK_DONE.discarded : "Deleted")
    : s === "queued" && card.done === "queued" ? TASK_DONE.queued
      : s ? STATUS_LABEL[s] || s : "Task";
  tag.textContent = "Task";
  const badge = h("span", { class: `chat-task-state s-${s || "unknown"}`, role: "status" }, word);
  actions.replaceChildren(...(s === "deleted" ? [badge] : [badge, card.open()]));
}

// chatTaskEvent follows a task's change (a todo.updated or todo.deleted
// event, from whichever project) on the cards that show it.
export function chatTaskEvent(ev) {
  for (const card of taskCards) {
    if (!card.el.isConnected) { taskCards.delete(card); continue; }
    if (card.task.id !== ev.todo_id) continue;
    const s = ev.type === "todo.deleted" ? "deleted" : ev.data?.status;
    if (s && s !== card.status) renderTaskCard(card, s);
  }
}

// An action note in the chat: "You queued *Fix login*."
const actionNote = (m) => h("div", { class: "chat-note", role: "note" }, h("span", { class: "md", innerHTML: renderMarkdown(m.content || "") }));

// A small icon button in the row under an answer, named label.
const msgIcon = (props, icon, label) => ib({ type: "button", ...props, class: `msg-icon ${props.class || ""}`.trim(), "aria-label": label, title: label }, icon);
const copyIcon = (answer) => msgIcon({ onclick: () => copy(answer, "Copied") }, "copy", "Copy");

// The row under a chat answer (general, project and goal chats).
export const chatActions = (answer) => h("div", { class: "msg-actions" }, copyIcon(answer));

// Where the general chat runs. The hub never runs Claude: the chat runs on
// one of your own runners (your Claude login, your subscription). The bar
// says which, or (with several online) is a "Runs on" menu that picks it and
// alone names it, and says how to start one when none is online. (A runner's own dashboard answers itself: no bar.)
//
// runnerPicker makes such a bar out of bar (a .chat-runner with a
// .chat-runner-text and a select), for the general chat and each project
// chat. key is the localStorage key of the runner picked; path() is what
// to GET for the runners (/api/claude, ?project=… for a project's, which
// lists only the runners that work on it), from the Dash at prefix(). A
// project chat's bar (menuOnly) shows only when there's a choice: two or
// more of its runners online. changed() follows a new pick or new runners.
export function runnerPicker(bar, { key, path = () => "/api/claude", prefix = () => undefined, menuOnly = false, changed = () => {} }) {
  const text = bar.querySelector(".chat-runner-text"), sel = bar.querySelector("select");
  const p = {
    info: null, // GET /api/claude: {local, runners: [{id, name, online}]}
    get picked() { return store.get(key, ""); },
    set picked(id) { store.set(key, id); },
    // The runner the next turn asks for ("" = the hub picks the first online).
    choice() {
      const rs = this.info?.runners || [];
      const pick = rs.find((r) => r.id === this.picked && r.online);
      return pick ? pick.id : "";
    },
    async load() {
      this.info = await api("GET", path(), null, prefix());
      this.render();
    },
    render(running = "") {
      const info = this.info;
      const online = (info?.runners || []).filter((r) => r.online);
      if (!info || info.local || (menuOnly && online.length < 2)) { bar.hidden = true; changed(); return; }
      bar.hidden = false;
      const current = running || online.find((r) => r.id === this.choice())?.name || online[0]?.name;
      const menu = online.length > 1;
      bar.classList.toggle("online", !!current);
      bar.classList.toggle("offline", !current);
      bar.classList.toggle("has-menu", menu);
      // With a menu, it names the runner (the one a turn ran on, when it said).
      if (menu) text.textContent = "Runs on";
      else if (current) text.textContent = `Runs on ${current}, with its Claude login`;
      else if (info.runners.length) text.textContent = `Your runner${info.runners.length > 1 ? "s are" : ` ${info.runners[0].name} is`} offline: run \`dash runner\` on it to chat`;
      else text.textContent = "Chat needs a runner of yours: use Runners → Add a runner";
      text.title = menu ? "" : text.textContent;
      sel.hidden = !menu;
      if (menu) {
        sel.replaceChildren(...online.map((r) => h("option", { value: r.id }, r.name)));
        sel.value = online.find((r) => running && r.name === running)?.id || this.choice() || online[0].id;
      }
      changed();
    },
  };
  sel.addEventListener("change", (e) => { p.picked = e.target.value; p.render(); });
  return p;
}
export const chatRunner = runnerPicker($("#chat-runner"), { key: "dash.chatRunner" });
chatRunner.load().catch(() => {}); // an older Dash without /api/claude: the bar stays hidden

// Each project chat's runner menu (see chatpane.js), loaded again with the
// general chat's when your runners change.
export const projectRunnerPickers = new Set();
export function loadChatRunners({ general = true } = {}) {
  if (general) chatRunner.load().catch(() => {});
  for (const p of projectRunnerPickers) p.load().catch(() => {});
}

// Pane chats with a reply nobody has looked at yet, by chat key ("general" or a
// projectKey). Kept in localStorage so a reload still shows them.
const savedUnread = store.getJSON("dash.chatUnread", []);
export const chatUnread = new Set(Array.isArray(savedUnread) ? savedUnread : []);
export function saveChatUnread() {
  store.setJSON("dash.chatUnread", [...chatUnread]);
}
// Another project's chats whose tab you closed while a reply streamed: the
// reply doesn't bring the tab back (until you talk in that chat again).
export const chatDismissed = new Set();
// onState for a pane chat: a turn that ends while you aren't looking at the
// chat leaves it unread.
export function paneChatState(key, get) {
  let wasBusy = false;
  return () => {
    const busy = get().busy;
    if (wasBusy && !busy && chatDismissed.delete(key)) {
      // Its tab was closed: nobody is waiting for this reply.
    } else if (wasBusy && !busy && !viewingChat(key) && !chatUnread.has(key)) {
      chatUnread.add(key);
      saveChatUnread();
      renderChatDots();
    }
    // Another project's chat shows as a tab while it streams or is unread.
    const changed = wasBusy !== busy;
    wasBusy = busy;
    if (changed && key !== "general" && key !== projectKey(state.project)) renderChatPane();
    else renderChatBadge();
  };
}

// The global chat isn't about any project: it runs in the home directory of
// this machine, or on one of your runners (chatRunner).
export const chat = makeChat({
  log: $("#chat-log"), empty: $("#chat-empty"), form: $("#chat-form"),
  target: () => { const runner = chatRunner.choice(); return runner ? { runner } : {}; },
  onRunner: (name) => chatRunner.render(name),
  // New chat (and /clear): the server keeps the conversation as a past chat.
  clear: async () => {
    if (!chat.history.length) return;
    await api("DELETE", "/api/chat");
    chat.past++;
    renderChatHead();
  },
  actions: chatActions,
  // A copy out of date (changed on another device) is refused: reload it.
  stale: () => { chat.reset(); loadChat().catch(fail); },
  resume: true,
  edit: true,
  onState: paneChatState("general", () => chat),
});
chat.past = 0; // how many past chats it has (see chatpane.js's pastPlace)

// The server saves every turn, so the conversation survives restarts. A
// question it never got to answer is asked again, unless another window's
// turn is still running.
export async function loadChat() {
  const { data: saved, res } = await request("GET", "/api/chat");
  chat.past = Number(res.headers.get("X-Chat-Past")) || 0;
  renderChatHead();
  if (!saved.length || chat.history.length || chat.busy) return;
  chat.reset(saved);
  if (!res.headers.get("X-Chat-Busy")) chat.resumeLast();
}
loadChat().catch((e) => toast(`Couldn't load chat history: ${e.message}`, true));

// A conversation about the open todo, run on the todo's computer. Claude sees
// the todo's instructions, so a draft can be talked into a better prompt.
const EDITABLE = ["draft", "queued", "failed"];

// The task chat's switch: Ask Claude (the side chat, which the agent doesn't
// see) or Rework (to the agent, which continues in its worktree). Rework is
// for a task in review with a worktree; each task keeps its own (Ask at first).
const TODO_MODES = {
  chat: { text: "Ask", label: "Ask Claude in the side chat", title: "Ask Claude in the side chat: the agent doesn't see it",
    placeholder: "Ask Claude about this task", inputLabel: "Ask Claude about this task in the side chat; the agent doesn't see it",
    // How the button reads once Claude has answered in the side chat (see chatSendButton).
    reply: { text: "Reply", label: "Reply to Claude in the side chat", title: "Reply to Claude in the side chat: the agent doesn't see it" } },
  rework: { text: "Rework", label: "Rework: send this to the agent", title: "Rework: the agent continues in its worktree with this",
    placeholder: "Tell the agent what to change", inputLabel: "Rework notes for the agent, which continues in its worktree", send: sendRework },
};
// todoModes keeps each task's mode while this page is open, as its draft is
// kept (see loadTodoChat): rework notes written for one task stay that task's.
let todoMode = "chat";
const todoModes = new Map();
async function sendRework(q, files, id) {
  const t = state.todos.get(id);
  if (!canRework(t)) { setTodoChatMode("chat"); return false; }
  // Nothing written: the Rework sheet, where notes and pictures can be added.
  if (!q && !files.length) return reworkTodo(t);
  // The comments on its diff waiting to be sent go too, before this.
  const comments = commentsFor(t.id).length;
  await api("POST", `/api/todos/${t.id}/rework`, { feedback: q, attachments: files.map((a) => a.id), comments: comments > 0 });
  toast(comments ? `Sent for rework with ${plural(comments, "comment")}` : "Sent for rework");
  return true;
}
export function setTodoChatMode(mode) {
  todoMode = mode === "rework" && canRework(state.todos.get(state.detail)) ? "rework" : "chat";
  if (todoMode === "rework") todoModes.set(state.detail, todoMode);
  else todoModes.delete(state.detail);
  for (const b of document.querySelectorAll("#d-chat-mode button")) b.setAttribute("aria-checked", b.dataset.mode === todoMode);
  $("#d-chat-form").classList.toggle("rework-mode", todoMode === "rework");
  todoChat.modeChanged();
}
// renderTodoChatMode shows the switch for the open task t.
export function renderTodoChatMode(t) {
  const rework = $("#d-chat-mode button[data-mode=rework]");
  rework.disabled = !canRework(t);
  rework.title = rework.disabled ? "Rework is for a task in review that has a worktree" : TODO_MODES.rework.title;
  setTodoChatMode(todoModes.get(t.id) || "chat");
}
$("#d-chat-mode").addEventListener("click", (e) => {
  const b = e.target.closest("button[data-mode]");
  if (!b || b.disabled) return;
  setTodoChatMode(b.dataset.mode);
  todoChat.input.focus();
});
// Arrow keys move between the two, as in any radio group.
$("#d-chat-mode").addEventListener("keydown", (e) => {
  if (!["ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown"].includes(e.key)) return;
  const next = [...e.currentTarget.querySelectorAll("button:not(:disabled)")].find((b) => b.dataset.mode !== todoMode);
  if (!next) return;
  e.preventDefault();
  setTodoChatMode(next.dataset.mode);
  next.focus();
});

export const todoChat = makeChat({
  log: $("#d-chat-log"), empty: $("#d-chat-empty"), form: $("#d-chat-form"),
  labels: { user: "You · chat only", assistant: "Chat" },
  merge: (nodes, saved) => timeline(nodes, saved),
  // reviewNext marks the turn the Review button sends, which locks the task until it ends.
  // The task is the chat's own, not state.detail: a queued message goes out after its pane was closed too.
  target: () => { const review = takeReviewNext(); return { prefix: todoChatPrefix(), todo: todoChatOwner(), ...(review && { review }) }; },
  prefix: todoChatPrefix,
  home: { owner: todoChatOwner, keep: keepTodoDraft, note: noteTodoChat },
  // The server keeps no past chat for a task, and the chat is everyone's who
  // sees the task: clearing it asks first.
  clear: async () => {
    const id = todoChatOwner();
    if (!todoChat.history.length) return;
    if (!await ask({ title: "Clear this task's chat?", body: "It is deleted for everyone who sees this task. This can't be undone.", ok: "Clear", danger: true })) return false;
    await api("DELETE", `/api/todos/${id}/chat`, null, todoChatPrefix(id));
    if (todoChatOwner() !== id) return false;
  },
  scroller: () => $("#detail .detail-body"),
  shell: true,
  edit: true,
  mode: () => TODO_MODES[todoMode],
  // A turn left streaming when its todo was closed is saved when it finishes.
  saved: ({ todo }) => { if (todo === state.detail && !todoChat.busy) loadTodoChat().catch(fail); },
  // A copy out of date (a teammate or Dash added to it, or it wasn't loaded
  // yet) is refused: reload it.
  stale: () => loadTodoChat().catch(fail),
  actions: (answer) => {
    const t = state.todos.get(todoChatOwner());
    return h("div", { class: "msg-actions" },
      copyIcon(answer),
      t && EDITABLE.includes(t.status) ? ib({ type: "button", class: "msg-act", onclick: attempt(async () => {
        if (!await ask({ title: "Replace the instructions?", body: "This answer becomes the task's instructions for Claude.", ok: "Replace" })) return;
        if (!await confirmRunAs(t, { prompt: answer })) return;
        await api("PATCH", `/api/todos/${t.id}`, { prompt: answer });
        toast("Instructions updated");
      }) }, "draft", "Use as instructions…") : null,
      canRework(t) ? ib({ type: "button", class: "msg-act", onclick: attempt(() => reworkTodo(t, answer)) }, "redo", reworkLabel(t)) : null);
  },
});
