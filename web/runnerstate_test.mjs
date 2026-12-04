// Tests for a runner's state and mark, shared by the wall and the app
// (web/static/runnerstate.js). groups_test.go runs them as part of `go test ./...`.
import test from "node:test";
import assert from "node:assert/strict";
import { MARKS, markOf, runnerState } from "./static/runnerstate.js";

const on = { online: true, paused: false, updating: false, limited: false, busy: 0, slots: 2 };

test("a runner's tone and words, in order of what wins", () => {
  assert.deepEqual(runnerState(on), { tone: "on", label: "Idle" });
  assert.deepEqual(runnerState({ ...on, busy: 1 }), { tone: "busy", label: "Busy 1/2" });
  assert.deepEqual(runnerState({ ...on, busy: 3 }), { tone: "busy", label: "Busy 3/3" }, "never more busy than slots");
  assert.deepEqual(runnerState({ ...on, paused: true, busy: 1 }), { tone: "paused", label: "Paused" });
  assert.deepEqual(runnerState({ ...on, limited: true }), { tone: "paused", label: "On limits" });
  assert.deepEqual(runnerState({ ...on, updating: true, paused: true }), { tone: "paused", label: "Updating" });
  assert.deepEqual(runnerState({ ...on, online: false, paused: true }), { tone: "off", label: "Offline" });
  assert.deepEqual(runnerState({ ...on, online: false, updating: true }), { tone: "paused", label: "Updating" }, "restarting to update");
});

test("each tone has one mark: a shape as well as a colour", () => {
  assert.equal(markOf("on").glyph, "●");
  assert.equal(markOf("busy").color, markOf("on").color, "busy looks online");
  assert.equal(markOf("paused").glyph, "◐");
  assert.deepEqual([markOf("off").glyph, markOf("off").color], ["✕", "var(--failed)"]);
  assert.equal(markOf("nonsense"), MARKS.off);
  for (const m of Object.values(MARKS)) assert.match(m.color, /^var\(--(merged|running|failed)\)$/, "the app's colours, which wall.html defines too");
});
