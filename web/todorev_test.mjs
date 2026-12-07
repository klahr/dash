// Tests for which copy of a task the board keeps (web/static/todorev.js).
import test from "node:test";
import assert from "node:assert/strict";
import { staleTodo, TodoMap } from "./static/todorev.js";

test("a save's reply older than an event already applied doesn't overwrite the task", () => {
  const todos = new TodoMap();
  todos.set("t1", { id: "t1", status: "review", rev: 100 });
  // The live event: approved, the task is merging now.
  todos.set("t1", { id: "t1", status: "merging", rev: 120 });
  // The reply to the user's own save, written before, arrives late.
  todos.set("t1", { id: "t1", status: "review", rev: 110 });
  assert.equal(todos.get("t1").status, "merging");
  // A newer copy still replaces it.
  todos.set("t1", { id: "t1", status: "review", error: "conflict", rev: 130 });
  assert.equal(todos.get("t1").error, "conflict");
});

test("the same revision (an optimistic edit, a repeated event) replaces it", () => {
  const todos = new TodoMap([["t1", { id: "t1", priority: 0, rev: 5 }]]);
  todos.set("t1", { ...todos.get("t1"), priority: 2 });
  assert.equal(todos.get("t1").priority, 2);
});

test("copies without a revision (an older server) always replace it", () => {
  const todos = new TodoMap([["t1", { id: "t1", status: "merging", rev: 9 }]]);
  todos.set("t1", { id: "t1", status: "review" });
  assert.equal(todos.get("t1").status, "review");
  todos.set("t1", { id: "t1", status: "merging" });
  assert.equal(todos.get("t1").status, "merging");
  assert.equal(staleTodo(undefined, { rev: 1 }), false);
});

test("a reload keeps the board's copies newer than the list's, and drops tasks gone from it", () => {
  const board = new TodoMap([
    ["a", { id: "a", status: "merging", rev: 20 }],
    ["b", { id: "b", status: "queued", rev: 3 }],
    ["gone", { id: "gone", rev: 1 }],
  ]);
  const list = new TodoMap([
    ["a", { id: "a", status: "review", rev: 10 }], // read before a's newer save reply
    ["b", { id: "b", status: "in_progress", rev: 4 }],
  ]).keepNewer(board);
  assert.equal(list.get("a").status, "merging");
  assert.equal(list.get("b").status, "in_progress");
  assert.equal(list.has("gone"), false);
});
