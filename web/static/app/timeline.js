import { renderMarkdown } from "../editor.js";
import { $, atEnd, clockTime, entering, h, ib, money, plural, timeLocale } from "./dom.js";
import { cap } from "../textcase.js";
import { attempt, copy } from "./dialogs.js";
import { state } from "./state.js";
import { duration } from "./activity.js";
import { ansiFragment } from "./ansi.js";
import { placeToolCall, toolCall, toolResult, toolSettled } from "./chatparts.js";
import { goalHue, goalName } from "./goals.js";
import { linkedTask, taskLink, title } from "./branches.js";

// ------------------------------------------------------------------ task timeline
// The task chat's log is the task's timeline: the worker's runs (labelled
// Agent) among the side chat's turns (labelled Chat), in time order. Only the
// worker's events are kept here; the chat keeps its own history.
export const worker = { id: null, events: [], live: [], cur: null, tools: new Map(), phase: null };

// A step Dash runs itself (setup, tests): a spinner and a timer while it runs,
// its output underneath, and how it went once it ends.
function phaseBlock(label, cmd, since) {
  const spin = h("span", { class: "act-spin", "aria-hidden": "true" });
  const name = h("b", {}, label);
  const time = h("span", { class: "act-time", "data-since": String(since) }, duration(Date.now() - since));
  const log = h("pre", { class: "log tl-log", hidden: true });
  const el = h("details", { class: "tl-phase running", open: true }, h("summary", {}, spin, name, h("code", {}, cmd), time), log);
  return { el, spin, name, time, log, since };
}

// endPhase closes the open phase at event e. A test result line becomes its
// header (and true is returned, as it says nothing more); any other event
// means the phase is over too.
function endPhase(e) {
  const p = worker.phase;
  if (!p) return false;
  worker.phase = null;
  const text = e.kind === "status" ? e.text || "" : "";
  const res = /^([✔✖]) (tests (passed|failed)[^]*)/.exec(text);
  const cls = res ? (res[1] === "✔" ? "pass" : "fail") : e.kind === "run_end" && e.is_error ? "stopped" : "done";
  p.el.classList.replace("running", cls);
  p.spin.replaceWith(h("span", { class: "phase-mark", "aria-hidden": "true" }, { pass: "✓", fail: "✗", stopped: "■", done: "✓" }[cls]));
  delete p.time.dataset.since;
  if (res) {
    p.name.textContent = cap(res[2]);
    p.time.remove(); // the line has the duration
  } else {
    p.time.textContent = duration((Date.parse(e.at) || Date.now()) - p.since);
    if (cls === "stopped") p.name.textContent += " (stopped)";
  }
  if (cls === "pass" || cls === "done") p.el.open = false; // the output matters when it failed
  return !!res;
}


// What a goal's coordinator did to the task, as Dash notes it on the task's
// log: "By coordinator · goal <title>: <what>".
const COORD = "By coordinator · goal ";

// coordNote is such a note, set apart from Dash's own: the goal's name in
// its colour, then what the coordinator did.
function coordNote(e) {
  const t = state.todos.get(worker.id), rest = e.text.slice(COORD.length);
  // The note names the goal as it was called then: split at its title when
  // it still is, else at the first colon.
  const was = t?.goal_id && rest.startsWith(`${goalName(t.goal_id)}: `) ? goalName(t.goal_id) : rest.split(": ")[0];
  const what = rest.slice(was.length).replace(/^: /, "");
  return h("p", { class: "tl-coord", style: t?.goal_id ? `--goal-h: ${goalHue(t.goal_id)}` : null },
    h("span", { class: "goal-dot", "aria-hidden": "true" }),
    h("span", {}, "By coordinator · goal ", h("b", {}, was), what ? `: ${what}` : ""),
    h("span", { class: "act-time" }, clockTime(e.at)));
}

// linkNote is a Dash note about other tasks (e.tasks: a conflict note from
// one, an active_work call's answer), set apart from the rest: each "#id"
// it names becomes a link that opens that task, by its title.
function linkNote(e) {
  let parts = [e.text];
  for (const ref of e.tasks) {
    const o = linkedTask(ref.id, ref.hub_id), tag = `#${ref.id}`;
    const node = () => (o ? taskLink(o, title(o)) : h("span", { title: tag }, ref.name || tag));
    parts = parts.flatMap((p) => typeof p !== "string" ? [p] : p.split(tag).flatMap((s, i) => (i ? [node(), s] : [s])));
  }
  return h("p", { class: "tl-link" }, h("span", {}, ...parts), h("span", { class: "act-time" }, clockTime(e.at)));
}

// timeline merges a saved chat's message nodes with the worker's events.
export function timeline(nodes, saved) {
  const at = (iso) => (iso ? Date.parse(iso) : Infinity); // chats from before timestamps go last
  const items = [
    ...saved.map((m, i) => ({ at: at(m.at), i, node: nodes[i] })),
    ...worker.events.map((e, i) => ({ at: at(e.at), i: saved.length + i, ev: e })),
  ].sort((a, b) => a.at - b.at || a.i - b.i);
  const frag = document.createDocumentFragment();
  worker.cur = null;
  worker.phase = null;
  worker.tools = new Map();
  for (const it of items) it.ev ? workerNode(frag, it.ev) : frag.append(it.node);
  return [...frag.childNodes];
}

// A worker event streamed in while its todo is open.
export function addWorkerEvent(id, e) {
  if (worker.id !== id) { worker.live.push(e); return; } // still loading
  worker.events.push(e);
  const log = $("#d-chat-log"), sc = $("#detail .detail-body");
  const stick = atEnd(sc, 120);
  $("#d-chat-empty").hidden = true;
  workerNode(log, e);
  if (stick && state.pane === "timeline") sc.scrollTop = sc.scrollHeight;
}

// workerNode adds one worker event to parent: text and tool calls go into the
// Agent turn at its end (or a new one), Dash's notes into a log block, and run
// boundaries become dividers.
function workerNode(parent, e) {
  // Live events animate in; a timeline being rebuilt (into a fragment) doesn't.
  const enter = (el) => parent.nodeType === Node.ELEMENT_NODE ? entering(el) : el;
  const last = (kind) => (worker.cur?.kind === kind && worker.cur.el === parent.lastElementChild ? worker.cur : null);
  const divider = (text, cls = "") => { worker.cur = null; parent.append(h("div", { class: `tl-divider ${cls}`, role: "separator" }, h("span", {}, text))); };
  switch (e.kind) {
    case "run_start":
      return divider(`Agent · ${e.text || "Started"} · ${clockTime(e.at)}`, "agent");
    case "run_end":
      // Whatever didn't report its end stopped with the run.
      endPhase(e);
      for (const t of worker.tools.values()) toolSettled(t);
      divider(`Agent ${e.is_error ? "stopped" : "finished"} · ${clockTime(e.at)}`, e.is_error ? "agent error" : "agent");
      if (e.is_error && e.text) parent.append(h("p", { class: "tl-error" }, e.text));
      return;
    case "prompt":
      worker.cur = null;
      return parent.append(enter(h("div", { class: "msg user to-agent" },
        ib({ type: "button", class: "btn small copy-raw", title: "Copy the raw markdown", onclick: attempt(() => copy(e.text || "", "Copied")) }, "copy", "Copy"),
        h("div", { class: "msg-from" }, "To agent"), h("div", { class: "md", innerHTML: renderMarkdown(e.text || "") }))));
    case "status": {
      const text = e.text || "";
      const start = /^▶ (setup|tests): ([^]*)/.exec(text);
      if (start) {
        endPhase(e);
        const p = worker.phase = phaseBlock(start[1] === "tests" ? "Running tests" : "Setting up the worktree", start[2], Date.parse(e.at));
        worker.cur = null;
        parent.append(p.el);
        return;
      }
      if (worker.phase && text.startsWith("│ ")) {
        const log = worker.phase.log, end = atEnd(log);
        log.hidden = false;
        log.append(ansiFragment(`${text.slice(2)}\n`)); // test runners colour their output
        if (end) log.scrollTop = log.scrollHeight;
        return;
      }
      if (worker.phase && endPhase(e)) return; // the phase's own result line
      if (text.startsWith(COORD)) { worker.cur = null; parent.append(enter(coordNote(e))); return; }
      if (e.tasks?.length) { worker.cur = null; parent.append(enter(linkNote(e))); return; }
      let cur = last("notes");
      if (!cur) { cur = worker.cur = { kind: "notes", el: h("pre", { class: "log tl-log" }) }; parent.append(cur.el); }
      cur.el.append(`${new Date(e.at).toLocaleTimeString(timeLocale)} ${e.text}\n`);
      return;
    }
    case "tool_result": {
      const t = worker.tools.get(e.id);
      if (t) toolResult(t, e);
      return;
    }
  }
  let cur = last("agent");
  if (!cur) {
    const reply = h("div", { class: "reply" });
    cur = worker.cur = { kind: "agent", el: enter(h("div", { class: "msg assistant agent" }, h("div", { class: "msg-from" }, "Agent"), reply)), reply, seg: "" };
    parent.append(cur.el);
  }
  switch (e.kind) {
    case "text":
      cur.seg += (cur.seg ? "\n\n" : "") + e.text;
      cur.reply.innerHTML = renderMarkdown(cur.seg);
      break;
    case "tool_use": {
      // Later text goes below the tool call, in a reply of its own. An empty
      // reply stays below it, so calls in a row share one line (see
      // placeToolCall), live or rebuilt from the saved events alike.
      const t = toolCall(e.tool, e.input || {}, Date.parse(e.at) || Date.now());
      worker.tools.set(e.id, t);
      if (cur.seg) {
        const next = h("div", { class: "reply" });
        cur.reply.after(next);
        cur.reply = next;
        cur.seg = "";
      }
      const el = placeToolCall(t, cur.reply);
      if (el) enter(el);
      break;
    }
    case "result":
      cur.el.append(e.is_error
        ? h("p", { class: "tl-error" }, e.text)
        // An agent that reports neither turns nor cost (Codex): just done.
        : h("p", { class: "agent-meta" }, [
          e.turns && plural(e.turns, "turn"),
          e.cost_usd && `≈${money(e.cost_usd)}`,
        ].filter(Boolean).join(" · ") || "Finished"));
      worker.cur = null;
      break;
  }
}
