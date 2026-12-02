// Tests for the Releases page's words (web/static/releaselogic.js).
// Run with `node --test web/`; groups_test.go runs them as part of `go test ./...`.
import test from "node:test";
import assert from "node:assert/strict";
import { buildText, envColumns, envStateText, envSummary, nextLabel, unreleasedText } from "./static/releaselogic.js";

const envs = (...names) => ({ environments: names.map((name) => ({ name })) });
const now = Date.parse("2026-12-02T12:00:00Z");

test("env columns keep every project's chain order", () => {
  assert.deepEqual(envColumns([envs("staging", "production"), envs("dev", "staging"), envs()]), ["dev", "staging", "production"]);
  assert.deepEqual(envColumns([envs("qa", "production"), envs("staging", "production")]), ["qa", "staging", "production"]);
  assert.deepEqual(envColumns([]), []);
});

test("env columns survive projects that disagree", () => {
  assert.deepEqual(envColumns([envs("a", "b"), envs("b", "a")]), ["a", "b"]);
});

test("the build cell", () => {
  assert.equal(buildText(null), "");
  assert.equal(buildText({ state: "passed", at: "2026-12-02T11:56:00Z" }, now), "Passed · 4m ago");
  assert.equal(buildText({ state: "failed", failed_job: "test" }, now), "Failed · test");
  assert.equal(buildText({ state: "running", eta: "2026-12-02T12:02:00Z" }, now), "Running · ~2m");
  assert.equal(buildText({ state: "running", eta: "2026-12-02T11:00:00Z" }, now), "Running · longer than usual");
  assert.equal(buildText({ state: "running" }, now), "Running");
  assert.equal(buildText({ state: "none" }, now), "No builds yet");
});

test("the unreleased cell", () => {
  assert.equal(unreleasedText(null), "");
  assert.equal(unreleasedText({ commits: null }), "Counting…");
  assert.equal(unreleasedText({ commits: 0 }), "None");
  assert.equal(unreleasedText({ commits: 1 }), "1 commit");
  assert.equal(unreleasedText({ commits: 4 }), "4 commits");
});

test("an environment's state", () => {
  assert.equal(envStateText({ state: "up_to_date", live_since: "2026-12-02T10:00:00Z" }, now), "live 2h");
  assert.equal(envStateText({ state: "up_to_date", from: "staging" }, now), "up to date");
  assert.equal(envStateText({ state: "behind", from: "staging", behind: 1 }, now), "1 behind staging");
  assert.equal(envStateText({ state: "behind", from: "staging" }, now), "Behind staging");
  assert.equal(envStateText({ state: "awaiting_approval" }, now), "Awaiting approval");
  assert.equal(envStateText({ state: "deploying", deploy_version: "1.4.0" }, now), "Deploying 1.4.0");
  assert.equal(envStateText({ state: "none" }, now), "nothing deployed");
});

test("a phone's env summary", () => {
  const row = { environments: [
    { name: "staging", version: "1.4.1", state: "up_to_date", live_since: "2026-12-02T10:00:00Z" },
    { name: "production", version: "1.4.0", state: "behind", from: "staging", behind: 1 },
    { name: "eu", state: "none", from: "production" },
  ] };
  assert.equal(envSummary(row, now), "staging 1.4.1 · production 1.4.0 (1 behind staging) · eu —");
});

test("the row's main button", () => {
  assert.equal(nextLabel({ kind: "fix_build" }), "Ask Claude to fix it");
  assert.equal(nextLabel({ kind: "approve" }), "Approve");
  assert.equal(nextLabel({ kind: "promote", version: "1.4.1" }), "Promote 1.4.1");
  assert.equal(nextLabel({ kind: "release" }), "New release");
  assert.equal(nextLabel({ kind: "none" }), "");
});
