// What an environment's Deploy… picker offers (app/deploys.js). It reads only
// environment and candidate records and imports nothing, so Node tests can
// load it. Where a new release deploys is releaselogic.js's shipPlan.

export const ROLE_WORD = { member: "members", admin: "admins", owner: "owners" };

// needsApproval reports whether a deploy to e waits for an approval.
export const needsApproval = (e) => !!e?.policy?.needs?.some((n) => n.startsWith("approval"));

// productionLike reports whether e is worth calling out before a release
// lands there: a deploy to it needs an approval, or it is named like
// production ("production", "prod", "prod-eu"). Dash has no "protected" flag.
export const productionLike = (e) => needsApproval(e) || /^prod(uction)?\b/i.test(e?.name || "");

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
