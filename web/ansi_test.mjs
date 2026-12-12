// Tests for terminal colours in tool output (web/static/app/ansi.js).
// Run with `node --test web/`; groups_test.go runs them as part of `go test ./...`.
import test from "node:test";
import assert from "node:assert/strict";
import { ansiRuns, stripAnsi } from "./static/app/ansi.js";

const E = "\x1b";

test("text without escapes stays one plain run", () => {
  assert.deepEqual(ansiRuns("ok\nall good"), [{ text: "ok\nall good", cls: "" }]);
  assert.deepEqual(ansiRuns("50%\r100%\r\n"), [{ text: "50%100%\r\n", cls: "" }], "a bare \\r goes, as stripAnsi drops it");
});

test("Vitest's line: colours, dim and their resets", () => {
  const line = `${E}[32m✓${E}[39m src/engine/actor.test.ts ${E}[2m(${E}[22m${E}[2m21 tests${E}[22m${E}[2m)${E}[22m`;
  assert.deepEqual(ansiRuns(line), [
    { text: "✓", cls: "ansi-green" },
    { text: " src/engine/actor.test.ts ", cls: "" },
    { text: "(21 tests)", cls: "ansi-dim" },
  ]);
  assert.equal(ansiRuns(line).map((r) => r.text).join(""), stripAnsi(line));
});

test("bold, italic, underline, bright colours, backgrounds and reset", () => {
  assert.deepEqual(ansiRuns(`${E}[1;3;4;91;44mx${E}[23;24my${E}[0mz${E}[1mb${E}[my`), [
    { text: "x", cls: "ansi-bold ansi-italic ansi-underline ansi-bright-red ansi-bg-blue" },
    { text: "y", cls: "ansi-bold ansi-bright-red ansi-bg-blue" },
    { text: "z", cls: "" },
    { text: "b", cls: "ansi-bold" },
    { text: "y", cls: "" },
  ]);
  assert.deepEqual(ansiRuns(`${E}[31;49;39mplain`), [{ text: "plain", cls: "" }]);
});

test("256-colour and true colour: arguments skipped, nearest basic colour", () => {
  assert.deepEqual(ansiRuns(`${E}[38;5;2;1mg`), [{ text: "g", cls: "ansi-bold ansi-green" }], "5;2 isn't read as dim");
  assert.deepEqual(ansiRuns(`${E}[38;2;255;0;0;4mr`), [{ text: "r", cls: "ansi-underline ansi-bright-red" }]);
  assert.deepEqual(ansiRuns(`${E}[48;5;196mx`), [{ text: "x", cls: "ansi-bg-bright-red" }]);
  assert.deepEqual(ansiRuns(`${E}[38;5;244mx`), [{ text: "x", cls: "ansi-bright-black" }]);
  assert.deepEqual(ansiRuns(`${E}[38;5mx${E}[38;2;1mx`), [{ text: "xx", cls: "" }], "cut short: no crash");
  assert.deepEqual(ansiRuns(`${E}[38;9;1mx`), [{ text: "x", cls: "" }], "unknown colour mode: the rest is skipped");
});

test("other escapes are dropped", () => {
  const s = `${E}]0;title${E}\\${E}[2K${E}[1Ga${E}]8;;https://example.com${E}\\link${E}]8;;${E}\\${E}7${E}(B${E}[?25lb${E}[?25h${E}`;
  assert.deepEqual(ansiRuns(s), [{ text: "alinkb", cls: "" }]);
  assert.equal(stripAnsi(s), "alinkb");
});

test("no escape survives in the text", () => {
  const s = `${E}[1m${E}[38;5;214mwarn${E}[0m ${E}]0;x\x07done\r\n`;
  const text = ansiRuns(s).map((r) => r.text).join("");
  assert.equal(text, "warn done\r\n");
  assert.ok(!text.includes(E));
});
