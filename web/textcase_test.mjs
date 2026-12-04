// Tests for UI text casing (web/static/textcase.js). Run with `node --test
// web/`; groups_test.go runs them as part of `go test ./...`.
import test from "node:test";
import assert from "node:assert/strict";
import { cap, sentence } from "./static/textcase.js";

test("cap capitalises only the first letter", () => {
  assert.equal(cap("in review"), "In review");
  assert.equal(cap("Queued"), "Queued");
  assert.equal(cap("3 drafts · 1 running"), "3 drafts · 1 running");
  assert.equal(cap(""), "");
});

test("sentence capitalises and ends in a full stop", () => {
  assert.equal(sentence("no runner can run it"), "No runner can run it.");
  assert.equal(sentence("it is done."), "It is done.");
  assert.equal(sentence("is it done?"), "Is it done?");
  assert.equal(sentence("off (see Settings)"), "Off (see Settings)");
  assert.equal(sentence(""), "");
});
