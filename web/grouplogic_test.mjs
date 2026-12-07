// Tests for the Board's groups (web/static/grouplogic.js): which tasks go
// under which header in which column, the counts, and the status bar.
// groups_test.go runs them as part of `go test ./...`.
import test from "node:test";
import assert from "node:assert/strict";
import { BAR, GROUP_HUES, countLane, foldKey, foldOpen, groupColor, groupHue, headCount, nestLane, statusBar } from "./static/grouplogic.js";

const auth = { id: "g1", kind: "parent", title: "Auth cleanup" };
const docs = { id: "g2", kind: "parent", title: "Docs" };
const empty = { id: "g3", kind: "parent", title: "Later" };
const groups = new Map([auth, docs, empty].map((g) => [g.id, g]));
const task = (id, status, parent = "") => ({ id, status, parent_id: parent });
const groupOf = (t) => groups.get(t.parent_id) || null;
const ids = (items) => items.map((t) => t.id);
const always = () => true;

test("a group's header goes where its first task in the column is, its tasks under it", () => {
  const list = [task("a", "queued"), task("x1", "queued", "g1"), task("b", "queued"), task("x2", "queued", "g1"), task("y1", "queued", "g2")];
  const { items, heads } = nestLane(list, groupOf, always);
  assert.deepEqual(ids(items), ["a", "g1", "x1", "x2", "b", "g2", "y1"]);
  assert.deepEqual(heads.get("g1"), { n: 2, open: true });
  assert.deepEqual(heads.get("g2"), { n: 1, open: true });
  assert.equal(countLane(items, heads), 5);
});

test("each column has its own header for a group, with only that column's tasks", () => {
  const kids = [task("x1", "draft", "g1"), task("x2", "in_progress", "g1"), task("x3", "merged", "g1"), task("x4", "merged", "g1")];
  const lanes = { draft: ["draft"], in_progress: ["in_progress"], review: ["review", "failed"], done: ["merged"] };
  const got = Object.fromEntries(Object.entries(lanes).map(([k, statuses]) => {
    const { items, heads } = nestLane(kids.filter((t) => statuses.includes(t.status)), groupOf, always);
    return [k, { items: ids(items), n: heads.get("g1")?.n ?? 0 }];
  }));
  assert.deepEqual(got, {
    draft: { items: ["g1", "x1"], n: 1 },
    in_progress: { items: ["g1", "x2"], n: 1 },
    review: { items: [], n: 0 },
    done: { items: ["g1", "x3", "x4"], n: 2 },
  });
});

test("a closed header hides its tasks, which the column still counts", () => {
  const list = [task("x1", "draft", "g1"), task("a", "draft"), task("x2", "draft", "g1")];
  const { items, heads } = nestLane(list, groupOf, (p) => p.id !== "g1");
  assert.deepEqual(ids(items), ["g1", "a"]);
  assert.deepEqual(heads.get("g1"), { n: 2, open: false });
  assert.equal(countLane(items, heads), 3);
  // One project's row of the column: only the headers in it count theirs.
  assert.equal(countLane([items[1]], heads), 1);
});

test("a group with no tasks is a header alone", () => {
  const list = [task("a", "draft"), empty];
  const { items, heads } = nestLane(list, groupOf, always);
  assert.deepEqual(ids(items), ["a", "g3"]);
  assert.deepEqual(heads.get("g3"), { n: 0, open: true });
  assert.equal(countLane(items, heads), 1);
  assert.equal(headCount(0, 0), "No tasks yet");
  assert.equal(headCount(2, 5), "2 of 5");
});

test("the status bar: a segment per status, in order, with the column it is in", () => {
  const kids = [task("1", "merged"), task("2", "draft"), task("3", "in_progress"), task("4", "draft"), task("5", "failed"), task("6", "draft"), task("7", "merged")];
  const bar = statusBar(kids);
  assert.deepEqual(bar.segments.map((s) => [s.status, s.lane, s.n]), [
    ["draft", "draft", 3], ["in_progress", "in_progress", 1], ["failed", "review", 1], ["merged", "done", 2],
  ]);
  assert.equal(bar.text, "3 drafts, 1 running, 1 failed, 2 done");
  assert.equal(bar.total, 7);
  assert.equal(statusBar([task("1", "review")]).text, "1 in review");
  assert.deepEqual(statusBar([]), { segments: [], total: 0, text: "No tasks yet" });
});

test("every status a task can have has a segment", () => {
  const statuses = ["draft", "queued", "in_progress", "review", "merging", "failed", "merged"];
  assert.deepEqual(BAR.map((b) => b.status).sort(), [...statuses].sort());
});

test("a header is closed in Drafts and open elsewhere until it is opened or closed", () => {
  assert.equal(foldOpen({}, "g1", "draft"), false);
  assert.equal(foldOpen({}, "g1", "review"), true);
  assert.equal(foldOpen(null, "g1", "queued"), true);
  const fold = { [foldKey("g1", "draft")]: true, [foldKey("g1", "review")]: false };
  assert.equal(foldOpen(fold, "g1", "draft"), true);
  assert.equal(foldOpen(fold, "g1", "review"), false);
  assert.equal(foldOpen(fold, "g2", "draft"), false);
});

test("a group's colour comes from its id: the same every time, one of the palette's", () => {
  for (const id of ["g1", "g2", "01JABCDEF", "", "ü-group"]) {
    const n = groupHue(id);
    assert.ok(Number.isInteger(n) && n >= 0 && n < GROUP_HUES, `${id}: ${n}`);
    assert.equal(groupHue(id), n);
  }
  assert.equal(groupHue(undefined), groupHue(""));
  assert.equal(groupColor("g1"), `--group-color: var(--group-${groupHue("g1")})`);
});

test("group colours spread over the palette", () => {
  const seen = new Set();
  for (let i = 0; i < 200; i++) seen.add(groupHue(`t${i}`));
  assert.equal(seen.size, GROUP_HUES);
});
