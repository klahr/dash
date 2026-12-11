// Tests for a runner's state and mark, shared by the wall and the app
// (web/static/runnerstate.js). groups_test.go runs them as part of `go test ./...`.
import test from "node:test";
import assert from "node:assert/strict";
import { MARKS, markOf, runnerState, updateWaitText } from "./static/runnerstate.js";

const on = { online: true, paused: false, updating: false, limited: false, busy: 0, slots: 2 };

test("a runner's tone and words, in order of what wins", () => {
  assert.deepEqual(runnerState(on), { tone: "on", mark: "on", label: "Idle" });
  assert.deepEqual(runnerState({ ...on, busy: 1 }), { tone: "busy", mark: "busy", label: "Busy 1/2" });
  assert.deepEqual(runnerState({ ...on, busy: 3 }), { tone: "busy", mark: "busy", label: "Busy 3/3" }, "never more busy than slots");
  assert.deepEqual(runnerState({ ...on, paused: true, busy: 1 }), { tone: "paused", mark: "paused", label: "Paused" });
  assert.deepEqual(runnerState({ ...on, limited: true }), { tone: "paused", mark: "paused", label: "On limits" });
  assert.deepEqual(runnerState({ ...on, updating: true, paused: true }), { tone: "paused", mark: "updating", label: "Updating" });
  assert.deepEqual(runnerState({ ...on, online: false, paused: true }), { tone: "off", mark: "off", label: "Offline" });
  assert.deepEqual(runnerState({ ...on, online: false, updating: true }), { tone: "paused", mark: "updating", label: "Updating" }, "restarting to update");
});

test("a waiting update says what it waits for, the runner's answer first: Updating soon only when nothing is left", () => {
  assert.equal(updateWaitText({ running: 3, merging: 2 }), "Waiting for 3 tasks to finish…");
  assert.equal(updateWaitText({ running: 1 }), "Waiting for 1 task to finish…");
  assert.equal(updateWaitText({ running: 2, merging: 2, blocked: "waiting for 1 task: “Fix”" }), "Waiting for 1 task: “Fix”…", "the runner's word over the hub's count");
  assert.equal(updateWaitText({ merging: 1 }), "Waiting for 1 task to merge…");
  assert.equal(updateWaitText({ blocked: "waiting for 1 task: “Fix the login”" }), "Waiting for 1 task: “Fix the login”…", "the runner refused");
  assert.equal(updateWaitText({ blocked: "a scan runs." }), "Waiting: a scan runs…");
  assert.equal(updateWaitText({ running: 0, merging: 0 }), "Updating soon…");
  assert.equal(updateWaitText({}), "Updating soon…");
});

test("each tone has one mark: a shape as well as a colour", () => {
  assert.equal(markOf("on").glyph, "●");
  assert.equal(markOf("busy").color, markOf("on").color, "busy looks online");
  assert.equal(markOf("paused").glyph, "☾", "a moon: asleep, takes no new work");
  assert.equal(markOf("updating").glyph, "↻", "an update isn't a pause");
  assert.equal(markOf("updating").tone, "paused", "same tone as paused");
  assert.equal(markOf("updating").color, markOf("paused").color, "both amber");
  for (const label of ["Paused", "On limits"]) {
    const st = runnerState(label === "Paused" ? { ...on, paused: true } : { ...on, limited: true });
    assert.equal(markOf(st.mark).glyph, "☾", label);
  }
  assert.equal(markOf(runnerState({ ...on, updating: true }).mark).glyph, "↻");
  assert.deepEqual([markOf("off").glyph, markOf("off").color], ["✕", "var(--failed)"]);
  assert.equal(markOf("nonsense"), MARKS.off);
  for (const m of Object.values(MARKS)) assert.match(m.color, /^var\(--(merged|running|failed)\)$/, "the app's colours, which wall.html defines too");
});
