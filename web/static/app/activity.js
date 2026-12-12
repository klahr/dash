import { h } from "./dom.js";
import { state } from "./state.js";
import { renderBoard, updateLiveLine } from "./branches.js";
import { renderChecks } from "./review.js";
import { duration } from "./chatparts.js";
import { activityFits } from "../activityclear.js";
import { stripAnsi } from "./ansi.js";

// duration lives in chatparts.js, which planning.html can load too.
export { duration };

// ------------------------------------------------------------------ live activity
// What a task is busy with right now, from its worker's events: a phase Dash
// runs itself (setup, tests) or a shell command of Claude's. Each has a start,
// so cards and the timeline can show how long it has been going, and its
// latest output line. Other tools are quick and the progress line covers them.
const TEST_CMD = /(^|[\s;&|/(])(go test|cargo test|pytest|jest|vitest|mocha|phpunit|rspec|ctest|dotnet test|mvn (-\S+ )*(test|verify)|gradlew? (\S+ )*test|(npm|pnpm|yarn|bun)( run)? test|make (\S+ )*(test|check)|tox|unittest|node --test|deno test|swift test|flutter test|mix test)\b/;
export function trackActivity(id, e) {
  const cur = state.activity.get(id);
  const at = Date.now(); // not e.at: the runner's clock may differ from this one
  const status = state.todos.get(id)?.status;
  let m;
  if (e.kind === "status" && (m = /^▶ (setup|tests): ([^]*)/.exec(e.text || ""))) {
    const a = { key: `${m[1]}${at}`, label: m[1] === "tests" ? "Running tests" : "Setting up the worktree", cmd: m[2], line: "", since: at };
    if (!activityFits(a, status)) return; // late, from a run that's over
    state.activity.set(id, a);
  } else if (e.kind === "status" && (e.text || "").startsWith("│ ")) {
    if (cur && !cur.tool) cur.line = stripAnsi(e.text.slice(2));
    return; // the card's line updates with todo.output
  } else if (e.kind === "tool_use" && e.tool === "Bash") {
    const cmd = String(e.input?.command || "").trim().split("\n")[0];
    const a = { key: e.id, tool: e.id, label: TEST_CMD.test(cmd) ? "Claude is running tests" : "Claude is running", cmd, line: "", since: at };
    if (!activityFits(a, status)) return; // late, from a run that's over
    state.activity.set(id, a);
  } else if (e.kind === "tool_result") {
    if (!cur?.tool || cur.tool !== e.id) return;
    state.activity.delete(id);
    state.lastLine.set(id, `${e.is_error ? "✗" : "✓"} ${cur.cmd} (${duration(at - cur.since)})`);
  } else {
    if (!cur) return;
    state.activity.delete(id); // something else is happening now
  }
  // The activity changed: cards that show it in a state the live line doesn't cover re-render.
  const t = state.todos.get(id);
  if (t?.status === "in_progress") updateLiveLine(id);
  else renderBoard();
  if (t && state.detail === id) renderChecks(t);
}

export function activityNodes(a) {
  return [
    h("span", { class: "act-spin", "aria-hidden": "true" }),
    h("span", { class: "act-label" }, a.label),
    h("span", { class: "act-time", "data-since": String(a.since) }, duration(Date.now() - a.since)),
    h("span", { class: "act-line" }, a.line || a.cmd),
  ];
}

