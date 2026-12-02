// What the Releases page (app/releasesview.js) says of GET /api/releases's
// summaries: the environment columns, and the words in each cell. Pure, with
// no imports from the app, so Node tests can load it
// (web/releaselogic_test.mjs).
import { MIN, ago, agoText, durationText } from "./time.js";

// envColumns is the environments of rows (summaries) as one list of names,
// in promote-chain order: each row lists its own in that order, and the
// columns keep every row's order where they can (staging before production
// in all of them). Where rows disagree, or nothing orders two names, the one
// seen first goes first.
export function envColumns(rows) {
  const seen = [], after = new Map(), before = new Map();
  for (const r of rows || []) {
    const names = (r.environments || []).map((e) => e.name);
    names.forEach((n, i) => {
      if (!after.has(n)) { seen.push(n); after.set(n, new Set()); before.set(n, new Set()); }
      if (i > 0 && names[i - 1] !== n) { after.get(names[i - 1]).add(n); before.get(n).add(names[i - 1]); }
    });
  }
  const out = [], done = new Set();
  while (out.length < seen.length) {
    // The first seen whose predecessors are all placed; in a loop, the first seen left.
    const next = seen.find((n) => !done.has(n) && [...before.get(n)].every((b) => done.has(b))) || seen.find((n) => !done.has(n));
    out.push(next);
    done.add(next);
  }
  return out;
}

// BUILD_LABEL names a build's state.
export const BUILD_LABEL = { passed: "Passed", failed: "Failed", running: "Running", none: "No builds yet" };

// buildText is what the Build cell says after its dot: "Passed · 4m ago",
// "Failed · test", "Running · ~2m". "" without a build Dash follows.
export function buildText(b, now = Date.now()) {
  if (!b) return "";
  const label = BUILD_LABEL[b.state] || b.state;
  if (b.state === "passed") return b.at ? `${label} · ${agoText(b.at, now)}` : label;
  if (b.state === "failed") return b.failed_job ? `${label} · ${b.failed_job}` : label;
  if (b.state === "running") {
    if (!b.eta) return label;
    const left = Date.parse(b.eta) - now;
    return left > 0 ? `${label} · ~${durationText(Math.max(left, MIN))}` : `${label} · longer than usual`;
  }
  return label;
}

// unreleasedText is what the Unreleased cell says: "4 commits", "None",
// "Counting…" while the count is made, "" without a build to go by.
export function unreleasedText(u) {
  if (!u) return "";
  if (u.commits == null) return "Counting…";
  if (u.commits === 0) return "None";
  return u.commits === 1 ? "1 commit" : `${u.commits} commits`;
}

// ENV_TONE colours an environment's state: ok, running, wait (on a
// person), warn (behind) or bad, else none.
export const ENV_TONE = {
  up_to_date: "ok", deploying: "running", waiting_build: "running", awaiting_approval: "wait", behind: "warn", failed: "bad", none: "",
};

// envStateText is what an environment's cell says under its version:
// "live 2h" (the first in its chain), "up to date" (a later one), "1 behind
// staging", "Awaiting approval", "Deploying 1.4.0" and so on.
export function envStateText(e, now = Date.now()) {
  switch (e.state) {
    case "awaiting_approval": return e.deploy_version ? `${e.deploy_version} awaiting approval` : "Awaiting approval";
    case "deploying": return e.deploy_version ? `Deploying ${e.deploy_version}` : "Deploying";
    case "waiting_build": return e.deploy_version ? `${e.deploy_version} waits for its build` : "Waiting for its build";
    case "failed": return e.deploy_version ? `Deploy of ${e.deploy_version} failed` : "Deploy failed";
    case "behind": {
      const from = e.from || "the one before";
      return e.behind != null ? `${e.behind} behind ${from}` : `Behind ${from}`;
    }
    case "up_to_date":
      if (e.from) return "up to date";
      return e.live_since ? `live ${ago(e.live_since, now)}` : "live";
    default: return e.from ? "nothing live yet" : "nothing deployed";
  }
}

// envSummary is a row's environments in one short line, for a phone:
// "staging 1.4.1 · production 1.4.0 (1 behind)". The worst state shows
// after the version it is about.
export function envSummary(row, now = Date.now()) {
  return (row.environments || []).map((e) => {
    const v = e.version || "—";
    const note = e.state === "up_to_date" || e.state === "none" ? "" : ` (${envStateText(e, now)})`;
    return `${e.name} ${v}${note}`;
  }).join(" · ");
}

// NEXT_LABEL is the row's main button, by next_action's kind.
export function nextLabel(next) {
  switch (next?.kind) {
    case "fix_build": return "Ask Claude to fix it";
    case "approve": return next.version ? `Approve ${next.version}` : "Approve";
    case "promote": return next.version ? `Promote ${next.version}` : "Promote";
    case "release": return "New release";
    default: return "";
  }
}

// nextTitle says more of the row's main button, as its tooltip.
export function nextTitle(next) {
  switch (next?.kind) {
    case "fix_build": return "The build failed: queue a task for Claude to find out why and fix it";
    case "approve": return `Approve the deploy${next.version ? ` of ${next.version}` : ""} to ${next.environment}`;
    case "promote": return `Deploy what is live on ${next.from}${next.version ? ` (${next.version})` : ""} to ${next.environment}`;
    case "release": return `Tag a release of the default branch${next.from ? `: the commits since ${next.from}` : ""}`;
    default: return "";
  }
}
