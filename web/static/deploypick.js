// What an environment's Deploy… picker offers (app/deploys.js), and where a
// new release tag deploys (app/releaseform.js). It reads only environment
// and candidate records and imports nothing, so Node tests can load it.

export const ROLE_WORD = { member: "members", admin: "admins", owner: "owners" };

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

// releaseTargets says where pushing a new release tag deploys on its own,
// as releaseDeploys on the server does it: each environment that deploys
// each release tag on its own (source "releases" and auto_deploy; a
// pre-release, pre, only with include_prereleases), once its release build
// passes. envs as GET …/environments has them, in their order. targets are
// { name, prod, approval }; skipped names the environments that don't
// include pre-releases, which a pre-release skips.
export function releaseTargets(envs, { pre = false } = {}) {
  const onRelease = (e) => e.source === "releases" && e.auto_deploy;
  const onTag = (e) => onRelease(e) && !(pre && !e.include_prereleases);
  const targets = [], skipped = [];
  for (const e of envs || []) {
    if (onTag(e)) {
      targets.push({ name: e.name, prod: productionLike(e), approval: needsApproval(e) });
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

// candidateChoice says how Deploy's picker offers candidate c (GET
// …/environments/{env}/candidates) to someone who may deploy there:
// anyway is whether they may skip a release build that hasn't passed
// (policy.can_deploy_anyway: admins). It is { disabled, note, waits,
// anyway }: a release whose build runs waits for it (an admin may deploy
// it anyway instead); one whose build failed goes only anyway, so only an
// admin may pick it. What runs there now can't be picked.
export function candidateChoice(c, { anyway = false } = {}) {
  const state = c?.build?.state || "";
  if (c?.live) return { disabled: true, note: "live there now", waits: false, anyway: false };
  if (state === "failed") {
    return anyway
      ? { disabled: false, note: "its release build failed: only Deploy anyway", waits: false, anyway: true }
      : { disabled: true, note: "its release build failed; an admin may deploy it anyway", waits: false, anyway: false };
  }
  if (state === "building") return { disabled: false, note: "waits for its release build", waits: true, anyway: false };
  return { disabled: false, note: "", waits: false, anyway: false };
}

// deployButtonText is the picker's button for choice (candidateChoice's)
// of what (a tag or short commit) to env. now: an admin chose to skip a
// running build; promote: it promotes what is live before env.
export function deployButtonText(what, env, choice, { promote = false, now = false } = {}) {
  if (choice?.anyway || now) return `Deploy ${what} anyway`;
  if (promote) return `Promote ${what} to ${env}`;
  if (choice?.waits) return `Deploy ${what} once built`;
  return `Deploy ${what} to ${env}`;
}
