// What the Builds sheet offers to deploy, and where (app/actions.js,
// app/deploys.js). It reads only run and environment records and imports
// nothing, so Node tests can load it.

// A workflow run that finished this way counts as passed.
const PASSED = new Set(["success", "skipped", "neutral"]);

// commitBuilds groups runs (newest first, as GET …/ci lists them) by commit,
// newest commit first. Each commit has the latest run of each workflow (an
// older attempt of a workflow doesn't count) and its state: "passed" when
// every one finished and passed (at least one succeeded), "running" while
// one hasn't finished, else "failed".
export function commitBuilds(runs) {
  const by = new Map();
  for (const r of runs || []) {
    if (!r?.sha) continue;
    let c = by.get(r.sha);
    if (!c) by.set(r.sha, c = { sha: r.sha, runs: [], seen: new Set() });
    if (c.seen.has(r.workflow)) continue;
    c.seen.add(r.workflow);
    c.runs.push(r);
  }
  return [...by.values()].map(({ sha, runs }) => ({ sha, runs, state: buildState(runs) }));
}

function buildState(runs) {
  if (runs.some((r) => r.status !== "completed")) return "running";
  if (runs.every((r) => PASSED.has(r.conclusion)) && runs.some((r) => r.conclusion === "success")) return "passed";
  return "failed";
}

// deployableCommit is the newest commit in runs whose every workflow
// passed: the one the Builds sheet offers Deploy… on ("" none).
export function deployableCommit(runs) {
  return commitBuilds(runs).find((c) => c.state === "passed")?.sha || "";
}

export const ROLE_WORD = { member: "members", admin: "admins", owner: "owners" };

// envBlocked says why the caller can't deploy to environment e (as GET
// …/environments has it, with its policy) now, "" when they can: their
// role, a release-tags-only environment for a commit with no release tag
// (tagged false), or a freeze.
export function envBlocked(e, { tagged = true } = {}) {
  const pol = e?.policy || {};
  if (!pol.can_deploy) return `Only ${ROLE_WORD[e.deploy_role] || "some roles"} may deploy to ${e.name}`;
  if (e.release_tags_only && !tagged) return `${e.name} only deploys release tags`;
  return pol.frozen || "";
}

// acceptsUntagged reports whether any of envs deploys a commit with no release tag.
export const acceptsUntagged = (envs) => (envs || []).some((e) => !e.release_tags_only);

// envChains are the environments in the order Promote follows, one list per
// chain of two or more: each starts where nothing promotes to it and goes on
// by its policy's promote_to, the server's pick (Live on first, else the
// order in settings). Environments Promote neither sends to nor from are left out.
export function envChains(envs) {
  const by = new Map(envs.map((e) => [e.name, e]));
  const out = [];
  for (const e of envs) {
    if (e.policy?.promote_from || !e.policy?.promote_to) continue;
    const chain = [e];
    for (let cur = e; by.has(cur.policy?.promote_to) && !chain.includes(by.get(cur.policy.promote_to));) {
      cur = by.get(cur.policy.promote_to);
      chain.push(cur);
    }
    if (chain.length > 1) out.push(chain);
  }
  return out;
}
