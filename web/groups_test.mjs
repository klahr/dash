// Tests for the PROJECTS list's groups (web/static/groups.js). Run with
// `node --test web/`; groups_test.go runs them as part of `go test ./...`.
import test from "node:test";
import assert from "node:assert/strict";
import { projectGroups, uniqueProjects, starKey, starSections, projectRunnerNames, projectRunners, runnerBadge, remoteRepo, projectSubtitle, servesProject, missingLabels, parseLabels, projectLabels, projectAgents, runnerAgent, agentRunners } from "./static/groups.js";

const hub = { name: "hub", local: true, ok: true, prefix: "" };
const runner = (name, ok) => ({ name, runner: true, ok, prefix: `/peer/${name}`, error: ok ? "" : "offline" });
// shared is a hub project that runs on a label of its own ("p-<id>"), which
// the runners with ids are given.
const shared = (id, name, ids = []) => {
  for (const rid of ids) runners.find((r) => r.id === rid).labels.push(`p-${id}`);
  return { id, name, machine: "hub", prefix: "", runs_on: [`p-${id}`] };
};
const own = (id, name, machine) => ({ id, name, machine, prefix: `/peer/${machine}` });

const machines = [hub, runner("beta", true), runner("alpha", true), runner("gone", false), runner("idle", true)];
const runners = [
  { id: "r-alpha", name: "alpha", online: true, default_labels: ["Linux", "X64"], labels: [] },
  { id: "r-beta", name: "beta", online: true, default_labels: ["macOS", "ARM64"], labels: [] },
  { id: "r-gone", name: "gone", online: false, default_labels: [], labels: [] },
  { id: "r-idle", name: "idle", online: true, default_labels: [], labels: [] },
];
const site = shared("p1", "site", ["r-alpha", "r-beta"]);
const orphan = shared("p2", "orphan");
const tools = own("p3", "tools", "alpha");
const api = own("p4", "Api", "alpha");
const notes = own("p5", "notes", "beta");
const projects = [site, orphan, tools, api, notes];
const groups = projectGroups({ machines, runners, projects });
const names = (gs) => gs.map((g) => [g.name, g.projects.map((p) => p.name)]);

test("Shared first, then one On <runner> group per runner with local-only projects", () => {
  assert.deepEqual(names(groups), [["Shared", ["orphan", "site"]], ["On alpha", ["Api", "tools"]], ["On beta", ["notes"]]]);
  assert.deepEqual(groups.map((g) => g.key), ["shared", "on:alpha", "on:beta"]);
});

test("a shared project linked to two runners is listed once", () => {
  const all = groups.flatMap((g) => g.projects);
  assert.equal(all.filter((p) => p === site).length, 1);
  assert.deepEqual(uniqueProjects(groups).map((p) => p.name), ["orphan", "site", "Api", "tools", "notes"]);
  assert.deepEqual(projectRunnerNames(site, runners), ["alpha", "beta"]);
});

test("only shared projects: a single group (the list shows no headings)", () => {
  const gs = projectGroups({ machines, runners, projects: [site, orphan] });
  assert.equal(gs.length, 1);
  assert.equal(gs[0].key, "shared");
  assert.deepEqual(projectGroups({ machines, runners, projects: [] }), []);
});

test("members who don't see the runners' computers still get the shared group", () => {
  assert.deepEqual(names(projectGroups({ machines: [hub], runners, projects: [site] })), [["Shared", ["site"]]]);
});

test("without runners (not a hub), one group per computer with projects", () => {
  const gs = projectGroups({ machines: [hub, runner("alpha", true)], runners: null, projects: [shared("p6", "b"), shared("p7", "a")] });
  assert.deepEqual(names(gs), [["On hub", ["a", "b"]]]);
});

test("order doesn't change when runners go offline, or projects run on other labels", () => {
  const order = (ms, rs, ps) => uniqueProjects(projectGroups({ machines: ms, runners: rs, projects: ps })).map((p) => p.id);
  const before = order(machines, runners, projects);
  const down = machines.map((m) => m.runner ? { ...m, ok: false } : m);
  const off = runners.map((r) => ({ ...r, online: false }));
  assert.deepEqual(order(down, off, projects), before);
  const relinked = projects.map((p) => p === site ? { ...p, runs_on: ["nothing"] } : p === orphan ? { ...p, runs_on: ["any"] } : p);
  assert.deepEqual(order(machines, runners, relinked), before);
});

test("runner badge: none when every linked runner is online", () => {
  assert.equal(runnerBadge(site, { machines, runners }), null);
  assert.equal(runnerBadge(tools, { machines, runners }), null);
  assert.equal(runnerBadge(shared("p8", "solo", ["r-idle"]), { machines, runners }), null);
});

test("runner badge: needs a runner when none is linked", () => {
  const b = runnerBadge(orphan, { machines, runners });
  assert.equal(b.kind, "none");
  assert.equal(b.label, "Needs a runner");
});

test("runner badge: offline when no linked runner is online", () => {
  assert.deepEqual(runnerBadge(shared("p9", "docs", ["r-gone"]), { machines, runners }),
    { kind: "offline", label: "Runner offline", title: "gone: offline" });
  const off = machines.map((m) => m.name === "alpha" ? { ...m, ok: false } : m.name === "beta" ? { ...m, ok: false } : m);
  const b = runnerBadge(site, { machines: off, runners });
  assert.equal(b.kind, "offline");
  assert.equal(b.label, "All runners offline");
  assert.equal(b.title, "alpha: offline\nbeta: offline");
});

test("runner badge: partial when some linked runners are online; the tooltip lists them", () => {
  const b = runnerBadge(shared("p10", "web", ["r-gone", "r-alpha"]), { machines, runners });
  assert.deepEqual(b, { kind: "partial", label: "1/2 online", title: "alpha: online\ngone: offline" });
});

test("runner status comes from the org's runners when the computers aren't visible", () => {
  assert.deepEqual(projectRunners(site, { machines: [hub], runners }), [{ name: "alpha", online: true }, { name: "beta", online: true }]);
  assert.equal(runnerBadge(shared("p11", "x", ["r-gone"]), { machines: [hub], runners }).kind, "offline");
});

test("not a hub: no badges", () => {
  assert.equal(runnerBadge(shared("p12", "a"), { machines: [hub], runners: null }), null);
});

test("remoteRepo reads owner/repo from https, ssh and other hosts", () => {
  const cases = {
    "https://github.com/klahr/dash": "klahr/dash",
    "https://github.com/klahr/dash.git": "klahr/dash",
    "https://github.com/klahr/dash/": "klahr/dash",
    "https://x-access-token:abc@github.com/klahr/dash.git": "klahr/dash",
    "git@github.com:klahr/dash.git": "klahr/dash",
    "ssh://git@github.com:22/klahr/dash.git": "klahr/dash",
    "git@gitlab.com:group/sub/tool.git": "group/sub/tool",
    "https://codeberg.org/someone/thing": "someone/thing",
    "/home/me/src/dash": "",
    "file:///home/me/src/dash.git": "",
    "C:\\src\\dash": "",
    "../dash": "",
    "": "",
  };
  for (const [remote, want] of Object.entries(cases)) assert.equal(remoteRepo(remote), want, remote);
  assert.equal(remoteRepo(undefined), "");
});

test("projectSubtitle: owner/repo, else the folder unless it is the name", () => {
  assert.equal(projectSubtitle({ name: "Dash", remote_url: "git@github.com:klahr/dash.git", path: "/x/dash" }), "klahr/dash");
  // The owner is worth showing even when the repo is called like the project.
  assert.equal(projectSubtitle({ name: "zonventure", remote_url: "https://github.com/klahr/zonventure" }), "klahr/zonventure");
  assert.equal(projectSubtitle({ name: "Dash", path: "/home/me/src/dash-web" }), "dash-web");
  assert.equal(projectSubtitle({ name: "Dash", path: "/home/me/src/DASH/" }), "");
  assert.equal(projectSubtitle({ name: "Dash", remote_url: "/srv/git/tools.git", path: "/x/dash" }), "tools");
  assert.equal(projectSubtitle({ name: "Dash" }), "");
  assert.equal(projectSubtitle(null), "");
});

test("a runner works on a project when it has every label it runs on, whatever their case", () => {
  const alpha = runners[0];
  assert.equal(servesProject(alpha, { runs_on: ["any"] }), true);
  assert.equal(servesProject(alpha, { runs_on: ["Any", "linux"] }), true);
  assert.equal(servesProject(runners[3], { runs_on: ["any"] }), true); // no labels at all
  assert.equal(servesProject({ name: "old" }, { runs_on: ["any"] }), true);
  assert.equal(servesProject(alpha, { runs_on: ["self-hosted"] }), false);
  assert.deepEqual(missingLabels(alpha, { runs_on: ["any", "gpu"] }), ["gpu"]);
  assert.equal(servesProject(alpha, { runs_on: ["linux", "x64"] }), true);
  assert.equal(servesProject(alpha, { runs_on: ["Linux", "gpu"] }), false);
  assert.deepEqual(missingLabels(alpha, { runs_on: ["Linux", "gpu"] }), ["gpu"]);
  assert.equal(servesProject(alpha, { runs_on: [] }), false);
  assert.equal(servesProject(alpha, {}), false);
  assert.deepEqual(parseLabels(" gpu, big-disk  gpu,,"), ["gpu", "big-disk"]);
});

test("a project needs its agent's label too; a runner that says nothing of agents runs Claude Code", () => {
  assert.deepEqual(projectLabels({ runs_on: ["gpu"] }), ["gpu", "claude"]);
  assert.deepEqual(projectLabels({ runs_on: ["any"], agent: "codex" }), ["any", "codex"]);
  assert.deepEqual(projectLabels({ runs_on: ["Claude"] }), ["Claude"]);
  assert.deepEqual(projectLabels({ agent: "codex" }), []); // no labels: no runner
  // As the hub lists them: an agent label per agent it can run.
  const both = { name: "both", default_labels: ["Linux", "claude", "codex"], labels: [], agents: [{ name: "claude" }, { name: "codex" }] };
  const codexOnly = { name: "codex-only", default_labels: ["Linux", "codex"], labels: [], agents: [{ name: "codex" }, { name: "claude", logged_in: false }] };
  const old = { name: "old", default_labels: ["Linux"], labels: [] }; // no agents field at all
  assert.equal(servesProject(both, { runs_on: ["any"] }), true);
  assert.equal(servesProject(codexOnly, { runs_on: ["any"] }), false);
  assert.deepEqual(missingLabels(codexOnly, { runs_on: ["any", "gpu"] }), ["gpu", "claude"]);
  assert.equal(servesProject(codexOnly, { runs_on: ["any"], agent: "codex" }), true);
  assert.equal(servesProject(old, { runs_on: ["linux"] }), true);
  assert.equal(servesProject(old, { runs_on: ["linux"], agent: "codex" }), false);
  assert.equal(runnerAgent(codexOnly, "claude").logged_in, false);
  assert.equal(runnerAgent(old, "claude"), null);
  // A project that falls back to Codex works on a runner with only Codex too.
  assert.equal(servesProject(codexOnly, { runs_on: ["any"], agent_fallback: ["codex"] }), true);
  assert.equal(servesProject(codexOnly, { runs_on: ["gpu"], agent_fallback: ["codex"] }), false);
  assert.equal(servesProject(old, { runs_on: ["linux"], agent: "codex", agent_fallback: ["claude"] }), true);
  assert.deepEqual(projectAgents({ agent: "codex", agent_fallback: ["claude", "codex"] }), ["codex", "claude"]);
});

test("agentRunners: the online runners that can run an agent, and why the others can't", () => {
  const list = [
    { name: "a", online: true, default_labels: ["codex"], agents: [{ name: "codex", installed: true, logged_in: true }, { name: "claude", installed: true, logged_in: false }] },
    { name: "b", online: true, default_labels: [], agents: [{ name: "codex", installed: false }] },
    { name: "c", online: false, default_labels: ["claude"], agents: [{ name: "claude", installed: true, logged_in: true }] },
    { name: "old", online: true, default_labels: [], labels: [] }, // says nothing of agents: Claude Code
  ];
  assert.deepEqual(agentRunners(list, "codex").ready.map((r) => r.name), ["a"]);
  assert.deepEqual(agentRunners(list, "codex").why, ["b: not installed", "old: doesn't have it"]);
  assert.deepEqual(agentRunners(list, "").ready.map((r) => r.name), ["old"]);
  assert.deepEqual(agentRunners(list, "claude").why, ["a: not signed in", "b: doesn't have it"]);
  assert.deepEqual(agentRunners(list, "gemini").ready, []);
});

test("starKey names this Dash's projects by id and a runner's by runner/id", () => {
  assert.equal(starKey({ id: "a1", machine: "my-laptop.local", prefix: "" }), "a1");
  assert.equal(starKey({ id: "b2", machine: "beta", prefix: "/peer/beta" }), "beta/b2");
  assert.equal(starKey(null), "");
});

test("starSections puts starred projects first and keeps the rest in their groups", () => {
  const a = { id: "a", name: "api", machine: "hub", prefix: "" };
  const w = { id: "w", name: "Web", machine: "hub", prefix: "" };
  const x = { id: "x", name: "cli", machine: "beta", prefix: "/peer/beta" };
  const groups = [
    { key: "shared", name: "Shared", projects: [a, w] },
    { key: "on:beta", name: "On beta", projects: [x] },
  ];
  assert.equal(starSections(groups, new Set()), null);
  assert.equal(starSections(groups, new Set(["gone", "beta/a"])), null, "stars of projects that are gone count for nothing");
  const s = starSections(groups, new Set(["w", "beta/x"]));
  assert.deepEqual(s.starred.map((p) => p.id), ["x", "w"], "sorted by name");
  assert.deepEqual(s.others.map((g) => [g.key, g.projects.map((p) => p.id)]), [["shared", ["a"]]], "empty groups dropped");
  assert.equal(s.count, 1);
  const every = starSections(groups, new Set(["a", "w", "beta/x"]));
  assert.deepEqual(every.others, []);
  assert.equal(every.count, 0);
});
