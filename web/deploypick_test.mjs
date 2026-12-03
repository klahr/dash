// Tests for what the Builds sheet offers to deploy (web/static/deploypick.js).
// Run with `node --test web/`; groups_test.go runs them as part of `go test ./...`.
import test from "node:test";
import assert from "node:assert/strict";
import { acceptsUntagged, commitBuilds, deployableCommit, envBlocked, envChains, productionLike, releaseButtonText, releaseTargets } from "./static/deploypick.js";

let id = 0;
const run = (sha, workflow, conclusion = "success", status = "completed") => ({ id: ++id, sha, workflow, status, conclusion });

test("one entry per commit, not per workflow run", () => {
  const runs = [run("b", "CI"), run("b", "Lint"), run("b", "Release"), run("a", "CI")];
  const got = commitBuilds(runs);
  assert.deepEqual(got.map((c) => [c.sha, c.runs.length, c.state]), [["b", 3, "passed"], ["a", 1, "passed"]]);
  assert.equal(deployableCommit(runs), "b");
});

test("a running or failed commit is skipped for the newest that passed", () => {
  assert.equal(deployableCommit([run("c", "CI", "", "in_progress"), run("c", "Lint"), run("b", "CI", "failure"), run("b", "Lint"), run("a", "CI"), run("a", "Lint")]), "a");
  assert.equal(deployableCommit([run("c", "CI", "", "queued")]), "");
  assert.equal(deployableCommit([run("b", "CI", "cancelled")]), "");
  assert.equal(deployableCommit([]), "");
  assert.equal(deployableCommit(undefined), "");
});

test("only the latest run of a workflow counts", () => {
  // Newest first: the re-run passed after the first attempt failed.
  assert.equal(deployableCommit([run("a", "CI"), run("a", "CI", "failure")]), "a");
  assert.equal(deployableCommit([run("a", "CI", "failure"), run("a", "CI")]), "");
});

test("skipped runs pass, but a commit needs one that succeeded", () => {
  assert.equal(deployableCommit([run("a", "CI"), run("a", "Docs", "skipped")]), "a");
  assert.equal(deployableCommit([run("a", "Docs", "skipped")]), "");
});

test("why an environment can't be deployed to", () => {
  const env = (o = {}) => ({ name: "production", deploy_role: "admin", ...o, policy: { can_deploy: true, ...o.policy } });
  assert.equal(envBlocked(env()), "");
  assert.equal(envBlocked(env({ policy: { can_deploy: false } })), "Only admins may deploy to production");
  assert.equal(envBlocked(env({ policy: { frozen: "Frozen until Monday" } })), "Frozen until Monday");
  assert.equal(envBlocked(env({ source: "releases" })), "");
  assert.equal(envBlocked(env({ source: "releases" }), { tagged: false }), "production only deploys release tags");
  // The role comes first: a member can't deploy there whatever the commit.
  assert.equal(envBlocked(env({ source: "releases", policy: { can_deploy: false } }), { tagged: false }), "Only admins may deploy to production");
});

test("whether any environment takes untagged commits", () => {
  assert.equal(acceptsUntagged([{ source: "releases" }, { source: "main" }]), true);
  assert.equal(acceptsUntagged([{ source: "releases" }]), false);
  assert.equal(acceptsUntagged([]), false);
});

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

test("a new release tag deploys where each release tag does, and to the picked environment", () => {
  const approve = { needs: ["approval from an admin"] };
  const envs = [
    { name: "dev", source: "main", auto_deploy: true },
    { name: "staging", source: "releases", auto_deploy: true, include_prereleases: true },
    { name: "live", source: "releases", auto_deploy: true, policy: approve },
    { name: "byhand", source: "releases" },
  ];
  const names = (r) => r.targets.map((t) => [t.name, t.picked, t.prod]);
  // Tag release…: no picked environment.
  assert.deepEqual(names(releaseTargets(envs)), [["staging", false, false], ["live", false, true]]);
  // A pre-release skips the one that doesn't include pre-releases.
  const pre = releaseTargets(envs, { pre: true });
  assert.deepEqual(names(pre), [["staging", false, false]]);
  assert.deepEqual(pre.skipped, ["live"]);
  // Deploy's picker on dev: dev gets a deploy of its own, the others still deploy.
  assert.deepEqual(names(releaseTargets(envs, { picked: "dev" })), [["dev", true, false], ["staging", false, false], ["live", false, true]]);
  // On staging, its own trigger is the deploy.
  assert.deepEqual(names(releaseTargets(envs, { picked: "staging" })), [["staging", false, false], ["live", false, true]]);
  // On live with a pre-release: live deploys it because it was picked.
  assert.deepEqual(names(releaseTargets(envs, { pre: true, picked: "live" })), [["staging", false, false], ["live", true, true]]);
  assert.deepEqual(releaseTargets(undefined), { targets: [], skipped: [] });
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
