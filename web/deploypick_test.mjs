// Tests for what Deploy's picker offers, and where a new release tag deploys
// (web/static/deploypick.js).
// Run with `node --test web/`; groups_test.go runs them as part of `go test ./...`.
import test from "node:test";
import assert from "node:assert/strict";
import { candidateChoice, deployButtonText, envChains, productionLike, releaseButtonText, releaseTargets } from "./static/deploypick.js";

test("the promote chain follows promote_to from where nothing promotes", () => {
  const env = (name, to = "", from = "") => ({ name, policy: { promote_to: to, promote_from: from } });
  const names = (envs) => envChains(envs).map((c) => c.map((e) => e.name));
  assert.deepEqual(names([env("dev", "staging"), env("staging", "production", "dev"), env("production", "", "staging")]), [["dev", "staging", "production"]]);
  // The chain is the sources: production comes after staging though it is listed first.
  assert.deepEqual(names([env("production", "", "staging"), env("staging", "production")]), [["staging", "production"]]);
  // Nothing is promoted: no chain; an environment outside the chain is left out.
  assert.deepEqual(names([env("production"), env("preview")]), []);
  assert.deepEqual(names([env("staging", "production"), env("production", "", "staging"), env("preview")]), [["staging", "production"]]);
  // A loop has no start and is not shown.
  assert.deepEqual(names([env("a", "b", "b"), env("b", "a", "a")]), []);
});

test("a new release tag deploys where each release tag does", () => {
  const approve = { needs: ["approval from an admin"] };
  const envs = [
    { name: "dev", source: "main", auto_deploy: true },
    { name: "staging", source: "releases", auto_deploy: true, include_prereleases: true },
    { name: "live", source: "releases", auto_deploy: true, policy: approve },
    { name: "byhand", source: "releases" },
  ];
  const names = (r) => r.targets.map((t) => [t.name, t.prod]);
  assert.deepEqual(names(releaseTargets(envs)), [["staging", false], ["live", true]]);
  // A pre-release skips the one that doesn't include pre-releases.
  const pre = releaseTargets(envs, { pre: true });
  assert.deepEqual(names(pre), [["staging", false]]);
  assert.deepEqual(pre.skipped, ["live"]);
  assert.deepEqual(releaseTargets(undefined), { targets: [], skipped: [] });
});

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

test("the push button names where the tag deploys", () => {
  const t = (...names) => names.map((name) => ({ name }));
  assert.equal(releaseButtonText("1.4.1", t("staging", "production")), "Tag 1.4.1 · deploys to staging, production");
  assert.equal(releaseButtonText("1.4.1", []), "Tag 1.4.1 · nothing deploys");
  assert.equal(releaseButtonText("", t("staging")), "Tag · deploys to staging");
  assert.equal(releaseButtonText("2.0.0", t("a", "b", "c", "d")), "Tag 2.0.0 · deploys to a, b and 2 more");
});
