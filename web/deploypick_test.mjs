// Tests for what Deploy's picker offers
// (web/static/deploypick.js).
// Run with `node --test web/`; groups_test.go runs them as part of `go test ./...`.
import test from "node:test";
import assert from "node:assert/strict";
import { candidateChoice, deployButtonText, productionLike } from "./static/deploypick.js";

test("a candidate whose release build runs waits; one that failed is an admin's", () => {
  const c = (state, o = {}) => ({ commit: "a1b2c3d", tag: "1.4.1", build: state ? { state } : undefined, ...o });
  assert.deepEqual(candidateChoice(c("passed")), { disabled: false, note: "", waits: false, anyway: false });
  assert.deepEqual(candidateChoice(c("")), { disabled: false, note: "", waits: false, anyway: false });
  assert.equal(candidateChoice(c("building")).waits, true);
  assert.equal(candidateChoice(c("building"), { anyway: true }).waits, true);
  assert.equal(candidateChoice(c("failed")).disabled, true);
  assert.equal(candidateChoice(c("failed"), { anyway: true }).anyway, true);
  assert.equal(candidateChoice(c("failed"), { anyway: true }).disabled, false);
  assert.equal(candidateChoice(c("passed", { live: true })).disabled, true);
});

test("the picker's button says what pressing it does", () => {
  assert.equal(deployButtonText("1.4.1", "staging", candidateChoice({ build: { state: "passed" } })), "Deploy 1.4.1 to staging");
  assert.equal(deployButtonText("1.4.1", "staging", candidateChoice({ build: { state: "building" } })), "Deploy 1.4.1 once built");
  assert.equal(deployButtonText("1.4.1", "staging", candidateChoice({ build: { state: "building" } }), { now: true }), "Deploy 1.4.1 anyway");
  assert.equal(deployButtonText("1.4.1", "staging", candidateChoice({ build: { state: "failed" } }, { anyway: true })), "Deploy 1.4.1 anyway");
  assert.equal(deployButtonText("1.4.1", "production", candidateChoice({}), { promote: true }), "Promote 1.4.1 to production");
});

test("production-like environments", () => {
  assert.equal(productionLike({ name: "production" }), true);
  assert.equal(productionLike({ name: "prod-eu" }), true);
  assert.equal(productionLike({ name: "products" }), false);
  assert.equal(productionLike({ name: "staging", policy: { needs: ["approval from an owner"] } }), true);
  assert.equal(productionLike({ name: "staging", policy: { needs: ["tests passed"] } }), false);
});
