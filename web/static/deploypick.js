// What Deploy… on a build offers to deploy, and where (app/pipeline.js,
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
// passed: the one the pipeline's Build offers Deploy… on ("" none).
export function deployableCommit(runs) {
  return commitBuilds(runs).find((c) => c.state === "passed")?.sha || "";
}

export const ROLE_WORD = { member: "members", admin: "admins", owner: "owners" };

// envBlocked says why the caller can't deploy to environment e (as GET
// …/environments has it, with its policy) now, "" when they can: their
// role, an environment whose source is releases for a commit with no
// release tag (tagged false), or a freeze.
export function envBlocked(e, { tagged = true } = {}) {
  const pol = e?.policy || {};
  if (!pol.can_deploy) return `Only ${ROLE_WORD[e.deploy_role] || "some roles"} may deploy to ${e.name}`;
  if (e.source === "releases" && !tagged) return `${e.name} only deploys release tags`;
  return pol.frozen || "";
}

// acceptsUntagged reports whether any of envs deploys a commit with no release tag.
export const acceptsUntagged = (envs) => (envs || []).some((e) => e.source !== "releases");

// envChains are the environments in the order Promote follows, one list per
// chain of two or more: each starts where nothing promotes to it and goes on
// by its policy's promote_to, the server's pick (the first environment that
// promotes from it). Environments Promote neither sends to nor from are left out.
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

// needsApproval reports whether a deploy to e waits for an approval.
export const needsApproval = (e) => !!e?.policy?.needs?.some((n) => n.startsWith("approval"));

// productionLike reports whether e is worth calling out before a release
// lands there: a deploy to it needs an approval, or it is named like
// production ("production", "prod", "prod-eu"). Dash has no "protected" flag.
export const productionLike = (e) => needsApproval(e) || /^prod(uction)?\b/i.test(e?.name || "");

// releaseTargets says where pushing a new release tag deploys, as
// releaseDeploys on the server does it: each environment that deploys each
// release tag on its own (source "releases" and auto_deploy; a pre-release,
// pre, only with include_prereleases), and picked, the environment Deploy's
// picker deploys it to ("" for Tag release…), which gets a deploy of its
// own when it doesn't deploy the tag on its own. envs as GET
// …/environments has them, in their order. targets are { name, picked,
// prod, approval }; skipped names the environments that don't include
// pre-releases, which a pre-release skips.
export function releaseTargets(envs, { pre = false, picked = "" } = {}) {
  const onRelease = (e) => e.source === "releases" && e.auto_deploy;
  const onTag = (e) => onRelease(e) && !(pre && !e.include_prereleases);
  const targets = [], skipped = [];
  for (const e of envs || []) {
    if (onTag(e) || e.name === picked) {
      targets.push({ name: e.name, picked: e.name === picked && !onTag(e), prod: productionLike(e), approval: needsApproval(e) });
    } else if (onRelease(e)) {
      skipped.push(e.name);
    }
  }
  return { targets, skipped };
}

// releaseButtonText is the label of the button that pushes release tag
// (tag "" while none is picked) to targets (releaseTargets'): "Tag 1.4.1 ·
// deploys to staging, production", or "Tag 1.4.1 · nothing deploys". More
// than three are counted past the second.
export function releaseButtonText(tag, targets) {
  const head = tag ? `Tag ${tag}` : "Tag";
  if (!targets?.length) return `${head} · nothing deploys`;
  const names = targets.map((t) => t.name);
  const list = names.length > 3 ? `${names.slice(0, 2).join(", ")} and ${names.length - 2} more` : names.join(", ");
  return `${head} · deploys to ${list}`;
}
