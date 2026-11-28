// Tests for what the Builds sheet offers to deploy (web/static/deploypick.js).
// Run with `node --test web/`; groups_test.go runs them as part of `go test ./...`.
import test from "node:test";
import assert from "node:assert/strict";
import { acceptsUntagged, commitBuilds, deployableCommit, envBlocked } from "./static/deploypick.js";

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
  assert.equal(envBlocked(env({ release_tags_only: true })), "");
  assert.equal(envBlocked(env({ release_tags_only: true }), { tagged: false }), "production only deploys release tags");
  // The role comes first: a member can't deploy there whatever the commit.
  assert.equal(envBlocked(env({ release_tags_only: true, policy: { can_deploy: false } }), { tagged: false }), "Only admins may deploy to production");
});

test("whether any environment takes untagged commits", () => {
  assert.equal(acceptsUntagged([{ release_tags_only: true }, { release_tags_only: false }]), true);
  assert.equal(acceptsUntagged([{ release_tags_only: true }]), false);
  assert.equal(acceptsUntagged([]), false);
});
