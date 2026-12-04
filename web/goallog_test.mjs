// Tests for the goal log's task links (web/static/goallog.js).
// Run with `node --test web/`; groups_test.go runs them as part of `go test ./...`.
import test from "node:test";
import assert from "node:assert/strict";
import { TASK_MARK, taskLogHTML } from "./static/goallog.js";

const link = (name) => `<button class="goal-log-task">${name || "a task"}</button>`;
const named = (name) => () => name;
const quoted = (q) => q;

test("the mark is a real character, not an empty string", () => {
  assert.equal(TASK_MARK.length, 1);
  assert.equal(TASK_MARK.charCodeAt(0), 0xe000);
});

test("a task mention becomes the link, where the mention was", () => {
  assert.equal(taskLogHTML('Created task abc ("Fix login") after review', "abc", quoted, link),
    '<p>Created <button class="goal-log-task">Fix login</button> after review</p>');
  assert.equal(taskLogHTML("Re-queued task #abc, it failed", "abc", named("Fix login"), link),
    '<p>Re-queued <button class="goal-log-task">Fix login</button>, it failed</p>');
});

test("a title after the mention that the link already shows is dropped", () => {
  assert.equal(taskLogHTML("Queued task abc: Fix login", "abc", named("Fix login page"), link),
    '<p>Queued <button class="goal-log-task">Fix login page</button></p>');
});

test("the entry's own private-use characters can't take the link's place", () => {
  const html = taskLogHTML(`Odd ${TASK_MARK} text, task abc done`, "abc", named("T"), link);
  assert.equal(html, '<p>Odd  text, <button class="goal-log-task">T</button> done</p>');
});

test("a title with $& is shown as it is", () => {
  assert.match(taskLogHTML("Edited task abc", "abc", named("Pay $& more"), link), /Pay \$& more/);
});

test("text that doesn't mention the task is plain markdown", () => {
  assert.equal(taskLogHTML("Nothing **here**", "abc", named("T"), link), "<p>Nothing <strong>here</strong></p>");
});
