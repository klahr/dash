// Tests for the Releases page's words (web/static/releaselogic.js).
// Run with `node --test web/`; groups_test.go runs them as part of `go test ./...`.
import test from "node:test";
import assert from "node:assert/strict";
import { buildsTotal, changesText, foldReasons, groupRows, nextLabel, nextTitle, paneStatus, rowStatus, rowStep, shipPlan, shipText } from "./static/releaselogic.js";

const now = Date.parse("2026-12-02T12:00:00Z");
const passed = { state: "passed" };
const live = (name, version, more = {}) => ({ name, version, state: version ? "up_to_date" : "none", ...more });
const row = (more = {}) => ({ project_id: "p", name: "p", branch: "main", build: passed, unreleased: { tag: "1.4.1", commits: 0 }, environments: [], next_action: { kind: "none" }, ...more });
const says = (r, group, text) => {
  const st = rowStatus(r, now);
  assert.deepEqual([st.group, st.text], [group, text]);
  return st;
};
const act = (kind, more = {}) => ({ next_action: { kind, ...more } });

test("each next step's sentence", () => {
  says(row({ build: { state: "failed", failed_job: "test" }, ...act("fix_build") }), "needs", "Build failed: test");
  says(row({ build: { state: "failed" }, ...act("fix_build") }), "needs", "Build failed");
  says(row(act("approve", { version: "1.4.1", environment: "production" })), "needs", "1.4.1 is waiting for your approval");
  says(row(act("approve", { environment: "production" })), "needs", "A deploy to production is waiting for your approval");
  says(row({ environments: [live("staging", "1.4.1"), live("production", "1.4.0")], ...act("promote", { version: "1.4.1", from: "staging", environment: "production" }) }),
    "needs", "1.4.1 is on staging, not on production yet");
  says(row({ environments: [live("production", "1.4.0")], ...act("deploy", { version: "1.4.1", environment: "production" }) }), "needs", "1.4.1 is not on production yet");
  says(row({ environments: [live("eu", "1.4.1"), live("us", "1.4.0")], ...act("deploy", { version: "1.4.1", environment: "us" }) }), "needs", "1.4.1 is on eu, not on us yet");
  says(row({ unreleased: { tag: "1.4.1", commits: 4 }, ...act("release", { from: "1.4.1" }) }), "needs", "4 changes ready to ship");
  says(row({ unreleased: { tag: "1.4.1", commits: 1 }, ...act("ship", { version: "1.4.2", environment: "production" }) }), "needs", "1 change ready to ship");
});

test("what failed goes before the steps after it, not before a failed build or an approval", () => {
  const failed = [live("production", "1.4.0", { state: "failed", deploy: "d1", deploy_version: "1.4.1" })];
  assert.equal(says(row({ environments: failed }), "needs", "Deploy to production failed").tone, "bad");
  says(row({ environments: failed, unreleased: { commits: 2 }, ...act("release") }), "needs", "Deploy to production failed");
  says(row({ environments: failed, build: { state: "failed" }, ...act("fix_build") }), "needs", "Build failed");
  says(row({ environments: failed, ...act("approve", { version: "1.4.1" }) }), "needs", "1.4.1 is waiting for your approval");
  says(row({ release_build: { tag: "1.4.1", state: "failed" } }), "needs", "Release build of 1.4.1 failed");
  // It is what the deploy that waited for it failed on.
  const both = row({ environments: failed, release_build: { tag: "1.4.1", state: "failed" } });
  says(both, "needs", "Release build of 1.4.1 failed");
  assert.equal(rowStep(both).kind, "fix_build");
  // The next try is on its way: that, and no button.
  const again = row({ environments: [...failed, live("eu", "1.4.0", { state: "deploying", deploy_version: "1.4.2" })] });
  says(again, "progress", "Deploying 1.4.2 to eu");
  assert.equal(rowStep(again).kind, "none");
  says(row({ release_build: { tag: "1.4.0", state: "failed" } }), "ok", "1.4.1 is the latest release"); // an older one is over
});

test("what is running needs nothing from you", () => {
  const env = (state, v = "1.4.1") => row({ environments: [live("production", "1.4.0", { state, deploy: "d", deploy_version: v })] });
  says(env("deploying"), "progress", "Deploying 1.4.1 to production");
  says(env("deploying", ""), "progress", "Deploying to production");
  says(env("waiting_build"), "progress", "Building 1.4.1");
  says(env("awaiting_approval"), "progress", "Waiting for approval"); // someone else's to give
  says(row({ environments: [live("production", "1.4.0", { state: "awaiting_approval", approvers: "an admin (or owner)" })] }), "progress", "Waiting for approval from an admin (or owner)");
  says(row({ release_build: { tag: "1.4.1", state: "building" } }), "progress", "Building 1.4.1");
  says(row({ build: { state: "running", eta: "2026-12-02T12:02:00Z" } }), "progress", "Building main, ~2m left");
  says(row({ build: { state: "running", eta: "2026-12-02T11:00:00Z" } }), "progress", "Building main, longer than usual");
  says(row({ build: { state: "running" } }), "progress", "Building main");
  says(row({ build: { state: "unknown" }, unreleased: { commits: 2 } }), "progress", "2 changes waiting for a passing build");
  says({ ...env("deploying"), unreleased: { commits: 2 }, ...act("release") }, "needs", "2 changes ready to ship");
});

test("up to date", () => {
  assert.equal(says(row({ environments: [live("staging", "1.4.1"), live("production", "1.4.1")] }), "ok", "1.4.1 live").tone, "ok");
  says(row({ environments: [live("staging", "1.4.2"), live("production", "1.4.1")] }), "ok", "1.4.1 live on production");
  says(row({ environments: [live("staging", "1.4.1"), live("production", "")] }), "ok", "1.4.1 live on staging");
  says(row({ environments: [live("production", "")] }), "ok", "Nothing deployed yet");
  says(row(), "ok", "1.4.1 is the latest release");
  says(row({ unreleased: { counted: true, commits: null } }), "ok", "No release yet");
  says(row({ unreleased: { commits: null } }), "ok", "Counting the changes…");
  says(row({ build: { state: "none" }, unreleased: null }), "ok", "No builds yet");
  says(row({ build: { state: "unknown" }, unreleased: null }), "ok", "Couldn't read the builds");
  says({ project_id: "x", environments: [live("production", "abc1234")] }, "ok", "abc1234 live"); // no builds followed
});

test("the groups, without the empty ones", () => {
  const a = row({ name: "a" }), b = row({ name: "b", build: { state: "failed" }, ...act("fix_build") }), c = row({ name: "c", build: { state: "running" } }), d = row({ name: "d" });
  const got = (rows) => groupRows(rows, now).map((g) => [g.title, g.rows.map((r) => r.name).join()]);
  assert.deepEqual(got([a, b, c, d]), [["Needs you", "b"], ["In progress", "c"], ["Up to date", "a,d"]]);
  assert.deepEqual(got([a]), [["Up to date", "a"]]);
  assert.deepEqual(got([]), []);
});

test("the changes waiting", () => {
  assert.equal(changesText(row({ unreleased: { commits: 4 } })), "4 changes ready to ship");
  assert.equal(changesText(row({ build: { state: "running" }, unreleased: { commits: 4 } })), "4 changes waiting for the build");
  assert.equal(changesText(row({ build: { state: "failed" }, unreleased: { commits: 1 } })), "1 change waiting for a passing build");
  assert.equal(changesText({ environments: [] }, 3), "3 changes ready to ship");
  assert.equal(changesText(row({ unreleased: { commits: null } })), "");
  assert.equal(changesText(row()), "");
});

test("the one button", () => {
  const label = (r) => nextLabel(rowStep(r));
  assert.equal(label(row(act("fix_build"))), "Ask Claude to fix it");
  assert.equal(label(row(act("approve"))), "Approve");
  assert.equal(label(row(act("deploy", { environment: "staging", version: "1.4.1" }))), "Deploy 1.4.1 to staging");
  assert.equal(label(row(act("promote", { environment: "production", from: "staging" }))), "Promote to production");
  const ship = row(act("ship", { environment: "staging", version: "1.4.1", also: ["beta"] })), release = row(act("release", { version: "1.4.1" }));
  assert.equal(label(ship), "Ship 1.4.1 to staging and beta");
  assert.equal(label(release), "Release 1.4.1");
  assert.equal(nextLabel(rowStep(ship), { short: true }), "Ship…");
  assert.equal(nextLabel(rowStep(release), { short: true }), "Release…");
  assert.equal(label(row()), "");
  const failed = { environments: [live("production", "", { state: "failed", deploy: "d1" })] };
  assert.equal(label(row(failed)), "See what failed");
  assert.equal(rowStep(row(failed)).deploy, "d1");
  assert.equal(label(row({ ...failed, ...act("deploy", { environment: "production" }) })), "Deploy to production");
  assert.equal(label(row({ release_build: { tag: "1.4.1", state: "failed" } })), "Ask Claude to fix it");
  for (const kind of ["fix_build", "approve", "see_deploy", "deploy", "promote", "ship", "release"]) assert.ok(nextTitle({ kind, environment: "x" }), kind);
});

test("the pane doesn't say again what its top says", () => {
  assert.equal(paneStatus(row({ environments: [live("production", "1.4.1")] }), now).text, "1.4.1 live. Nothing to do now.");
  assert.equal(paneStatus(row(), now).text, "Nothing to do now.");
  assert.equal(paneStatus(row({ unreleased: { commits: 4 }, ...act("ship", { version: "1.4.2", environment: "production", also: ["beta"] }) }), now).text,
    "Tag 4 changes as 1.4.2, wait for the release build, then deploy it to production and beta.");
  assert.equal(paneStatus(row({ unreleased: { commits: 1 }, ...act("release", { version: "1.4.2" }) }), now).text, "Tag 1 change as 1.4.2. Nothing deploys.");
  assert.equal(paneStatus(row({ build: { state: "failed", failed_job: "test" }, ...act("fix_build") }), now).text, "Build failed: test");
  assert.equal(paneStatus(row({ build: { state: "running" } }), now).text, "Building main");
});

test("which folded sections open themselves", () => {
  assert.deepEqual(foldReasons(row()), { deploys: "", build: "" });
  const env = (state, more) => row({ environments: [live("production", "", { state, deploy: "d1", ...more })] });
  assert.ok(foldReasons(env("failed")).deploys);
  assert.ok(foldReasons(env("awaiting_approval", { can_approve: true })).deploys);
  assert.equal(foldReasons(env("awaiting_approval")).deploys, "");
  assert.equal(foldReasons(env("deploying")).deploys, "");
  assert.ok(foldReasons(row({ build: { state: "failed" } })).build);
  assert.ok(foldReasons(row({ release_build: { tag: "1.4.1", state: "failed" } })).build);
});

test("the top bar's builds total", () => {
  assert.deepEqual(buildsTotal([]), { failing: 0, running: 0, text: "" });
  const rows = [{ build: { state: "failed" } }, { build: { state: "running" } }, { build: { state: "passed" } }, {}];
  assert.equal(buildsTotal(rows).text, "1 failing · 1 running");
  assert.equal(buildsTotal([{ build: { state: "failed" } }]).text, "1 failing");
});

test("Ship's button names where it goes", () => {
  assert.equal(shipText("1.4.1", ["production"]), "Ship 1.4.1 to production");
  assert.equal(shipText("1.4.1", ["staging", "production"]), "Ship 1.4.1 to staging and production");
  assert.equal(shipText("1.4.1", ["a", "b", "c"]), "Ship 1.4.1 to a, b and c");
  assert.equal(shipText("1.4.1", ["a", "b", "c", "d"]), "Ship 1.4.1 to a, b and 2 more");
  assert.equal(shipText("1.4.1", []), "Release 1.4.1");
  assert.equal(shipText("", ["staging"]), "Ship to staging");
  assert.equal(shipText("", []), "Release");
});

test("where a release ships to", () => {
  const ok = { can_deploy: true }, approve = { can_deploy: true, needs: ["approval from an admin"] };
  const envs = [
    { name: "dev", source: "main", auto_deploy: true, policy: ok },
    { name: "staging", source: "main", policy: ok },
    { name: "production", source: "promote", policy: approve },
    { name: "beta", source: "releases", auto_deploy: true, include_prereleases: true, policy: ok },
    { name: "live", source: "releases", auto_deploy: true, policy: approve },
    { name: "byhand", source: "releases", policy: ok },
  ];
  const names = (p) => p.targets.map((t) => t.name);
  // Not where each merge deploys, nor by promotion; the auto ones once each.
  assert.deepEqual(names(shipPlan(envs)), ["staging", "beta", "live"]);
  assert.deepEqual(shipPlan(envs).targets[2], { name: "live", prod: true, approval: true, auto: true });
  // A pre-release goes only where they are included.
  const pre = shipPlan(envs, { pre: true });
  assert.deepEqual([names(pre), pre.skipped], [["beta"], ["live"]]);
  assert.deepEqual(names(shipPlan(envs.slice(3))), ["beta", "live"]);
  assert.deepEqual(shipPlan(undefined), { targets: [], why: "", skipped: [] });
  assert.deepEqual(names(shipPlan(envs.slice(0, 1))), []);
  // Why not, before the click: the role, a freeze. One that deploys on its
  // own asks no role.
  const one = (e, p) => shipPlan([{ name: "x", policy: p, ...e }]).why;
  assert.equal(one({ source: "main" }, { can_deploy: false }), "You may not deploy to x");
  assert.equal(one({ source: "releases", auto_deploy: true }, { can_deploy: false }), "");
  assert.equal(one({ source: "releases" }, { can_deploy: true, frozen: "x is frozen until Monday" }), "x is frozen until Monday");
});
