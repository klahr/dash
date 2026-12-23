// What the Releases page (app/releasesview.js) says of GET /api/releases's
// summaries: each project's one sentence, the group it is listed in, its
// one button, and the words in its pane. Pure, with no imports from the
// app, so Node tests can load it (web/releaselogic_test.mjs).
import { needsApproval, productionLike } from "./deploypick.js";
import { MIN, durationText } from "./time.js";

const plural = (n, one, many = `${one}s`) => `${n} ${n === 1 ? one : many}`;
const listText = (names) => (names.length > 1 ? `${names.slice(0, -1).join(", ")} and ${names.at(-1)}` : names.join(""));
const envIn = (row, state) => (row.environments || []).find((e) => e.state === state);
const next = (row) => row.next_action || { kind: "none" };

// failedRelease is the release build that failed, if it is the latest
// release's (the summary keeps the one pushed last).
const failedRelease = (row) => {
  const b = row.release_build;
  return b?.state === "failed" && (!row.unreleased?.tag || row.unreleased.tag === b.tag) ? b : null;
};

// changesText is how many changes wait, and for what: "4 changes ready to
// ship", or "4 changes waiting for a passing build". "" when none do, or
// they aren't counted yet.
export function changesText(row, n = row.unreleased?.commits) {
  if (!n) return "";
  const b = row.build;
  if (!b || b.state === "passed") return `${plural(n, "change")} ready to ship`;
  return `${plural(n, "change")} waiting for ${b.state === "running" ? "the build" : "a passing build"}`;
}

// liveText is what is live, in short: "1.4.1 live" where every environment
// runs it, else what the last one in promote order runs. "" with nothing live.
function liveText(row) {
  const live = (row.environments || []).filter((e) => e.version);
  const last = live.at(-1);
  if (!last) return "";
  const all = live.length === row.environments.length && live.every((e) => e.version === last.version);
  return all ? `${last.version} live` : `${last.version} live on ${last.name}`;
}

// nextText says why the next step is the next step.
function nextText(row, a) {
  switch (a.kind) {
    case "fix_build": return row.build?.failed_job ? `Build failed: ${row.build.failed_job}` : "Build failed";
    case "approve": return `${a.version || `A deploy to ${a.environment}`} is waiting for your approval`;
    case "deploy": {
      const on = (row.environments || []).find((e) => e.version === a.version && e.name !== a.environment);
      return on ? `${a.version} is on ${on.name}, not on ${a.environment} yet` : `${a.version} is not on ${a.environment} yet`;
    }
    case "promote": return `${a.version || "What is live"} is on ${a.from}, not on ${a.environment} yet`;
    case "ship": case "release": return changesText(row) || "Changes ready to ship";
  }
  return "";
}

// deployingText is the deploy on its way, one line that moves on: "Building
// 1.4.1" (its release build), "Waiting for approval from an admin (or
// owner)", "Deploying 1.4.1 to production". "" with none.
function deployingText(row) {
  let e;
  if ((e = envIn(row, "waiting_build"))) return e.deploy_version ? `Building ${e.deploy_version}` : `Building for ${e.name}`;
  if ((e = envIn(row, "deploying"))) return `Deploying ${e.deploy_version ? `${e.deploy_version} ` : ""}to ${e.name}`;
  if ((e = envIn(row, "awaiting_approval"))) return `Waiting for approval${e.approvers ? ` from ${e.approvers}` : ""}`;
  return "";
}

// runningText is what is on its way and needs nothing from the caller.
function runningText(row, now) {
  const deploying = deployingText(row);
  if (deploying) return deploying;
  if (row.release_build?.state === "building") return `Building ${row.release_build.tag}`;
  if (row.build?.state === "running") {
    const left = row.build.eta ? Date.parse(row.build.eta) - now : null;
    return `Building ${row.branch || "the default branch"}${left == null ? "" : left > 0 ? `, ~${durationText(Math.max(left, MIN))} left` : ", longer than usual"}`;
  }
  return "";
}

// GROUPS are the list's groups, top to bottom, with their headings.
export const GROUPS = [["needs", "Needs you"], ["progress", "In progress"], ["ok", "Up to date"]];

// rowStatus is what row (a summary) comes down to: { group, tone, text }.
// The text goes by next_action's precedence, with what failed before the
// steps after it: a failed build, an approval of the caller's, a failed
// deploy, a failed release build, a deploy, a promotion, Ship; then
// what is running (it goes before a failure when there is no next step: the
// one after the failure is on its way); then what is live. tone colours it: bad, wait, todo,
// running, ok or "" (nothing to say).
export function rowStatus(row, now = Date.now()) {
  const a = next(row);
  if (a.kind === "fix_build") return { group: "needs", tone: "bad", text: nextText(row, a) };
  if (a.kind === "approve") return { group: "needs", tone: "wait", text: nextText(row, a) };
  if (a.kind === "none" && deployingText(row)) return { group: "progress", tone: "running", text: deployingText(row) };
  const failed = envIn(row, "failed"), rel = failedRelease(row);
  // A deploy of a release that didn't build failed because of that.
  if (failed && !(rel && failed.deploy_version === rel.tag)) return { group: "needs", tone: "bad", text: `Deploy to ${failed.name} failed` };
  if (rel) return { group: "needs", tone: "bad", text: `Release build of ${rel.tag} failed` };
  if (a.kind !== "none") return { group: "needs", tone: "todo", text: nextText(row, a) };
  const running = runningText(row, now);
  if (running) return { group: "progress", tone: "running", text: running };
  const waiting = row.build && row.build.state !== "passed" ? changesText(row) : "";
  if (waiting) return { group: "progress", tone: "", text: waiting };
  const live = liveText(row);
  if (live) return { group: "ok", tone: "ok", text: live };
  if (row.environments?.length) return { group: "ok", tone: "", text: "Nothing deployed yet" };
  if (row.unreleased?.tag) return { group: "ok", tone: "ok", text: `${row.unreleased.tag} is the latest release` };
  if (row.build?.state === "unknown") return { group: "ok", tone: "", text: "Couldn't read the builds" };
  if (row.build?.state === "none") return { group: "ok", tone: "", text: "No builds yet" };
  return { group: "ok", tone: "", text: row.unreleased && !row.unreleased.counted ? "Counting the changes…" : "No release yet" };
}

// rowStep is row's one button, as next_action has it. A failed deploy or
// release build with no next step of the server's still gets one: look at
// the deploy ("see_deploy"), or have Claude fix the build. None while a
// deploy is on its way.
export function rowStep(row) {
  const a = next(row);
  if (a.kind !== "none" || deployingText(row)) return a;
  const failed = envIn(row, "failed"), rel = failedRelease(row);
  if (failed?.deploy && !(rel && failed.deploy_version === rel.tag)) return { kind: "see_deploy", environment: failed.name, deploy: failed.deploy, version: failed.deploy_version };
  return rel ? { kind: "fix_build", version: rel.tag } : a;
}

// groupRows sorts rows into the list's groups, keeping their order in each:
// [{ key, title, rows }], without the empty ones.
export function groupRows(rows, now = Date.now()) {
  const by = new Map(GROUPS.map(([key]) => [key, []]));
  for (const r of rows || []) by.get(rowStatus(r, now).group).push(r);
  return GROUPS.map(([key, title]) => ({ key, title, rows: by.get(key) })).filter((g) => g.rows.length);
}

// paneStatus is the sentence beside the pane's next step: the row's, unless
// the pane's top says it already (the changes waiting).
export function paneStatus(row, now = Date.now()) {
  const st = rowStatus(row, now), a = next(row);
  if (st.tone === "ok" && (row.environments || []).length) return { tone: "ok", text: `${st.text}. Nothing to do now.` };
  if (st.group === "ok" || st.group === "progress" && !st.tone) return { tone: "", text: "Nothing to do now." };
  if (st.tone === "todo") return { tone: "", text: `${nextTitle(a, row.unreleased?.commits)}.` };
  return st;
}

// foldReasons says why a folded section of the pane opens itself:
// something in it failed or needs the caller. Each is a string that names
// the cause, or "".
export function foldReasons(row) {
  const e = (row.environments || []).find((x) => x.state === "failed" || x.state === "awaiting_approval" && x.can_approve);
  return {
    deploys: e ? `${e.state} ${e.deploy}` : "",
    build: row.build?.state === "failed" ? `build ${row.build.sha || ""}` : failedRelease(row) ? `release ${row.release_build.tag}` : "",
  };
}

// buildsTotal counts the rows' default-branch builds that failed and that
// run, for the top bar: { failing, running, text } with text "1 failing",
// "2 running", "1 failing · 1 running", or "" when none do.
export function buildsTotal(rows) {
  let failing = 0, running = 0;
  for (const r of rows || []) {
    if (r.build?.state === "failed") failing++;
    else if (r.build?.state === "running") running++;
  }
  const text = [failing ? `${failing} failing` : "", running ? `${running} running` : ""].filter(Boolean).join(" · ");
  return { failing, running, text };
}

// shipText is the button that ships release tag to the environments names:
// "Ship 1.4.1 to production", "Ship 1.4.1 to staging and production"; more
// than three are counted past the second. With none, "Release 1.4.1": it
// only tags. tag is "" while none is picked.
export function shipText(tag, names) {
  const what = tag ? ` ${tag}` : "";
  if (!names?.length) return `Release${what}`;
  const [head, last] = names.length > 3 ? [names.slice(0, 2), `${names.length - 2} more`] : [names.slice(0, -1), names.at(-1)];
  return `Ship${what} to ${head.length ? `${head.join(", ")} and ` : ""}${last}`;
}

// shipNames are the environments step a (kind "ship") deploys to.
export const shipNames = (a) => (a?.kind === "ship" ? [a.environment, ...(a.also || [])] : []);

// shipPlan says where shipping a release deploys it, as shipTargets on the
// server does: the first environment that takes it (not one that promotes,
// nor one that deploys each merge on its own; a pre-release, pre, only one
// for releases with include_prereleases), then the others that deploy each
// release on their own. envs as GET …/environments has them, in their
// order. targets are { name, prod, approval, auto }, the first the one to
// ship to; why says why the caller can't ship there now ("": they can, as
// far as the page knows). With nowhere to ship to, targets is empty.
// skipped are those that deploy final releases on their own, which a
// pre-release passes by.
export function shipPlan(envs, { pre = false } = {}) {
  const all = envs || [];
  const auto = (e) => e.source === "releases" && !!e.auto_deploy;
  const taken = (e) => !pre || e.source === "releases" && !!e.include_prereleases;
  const to = all.find((e) => e.source !== "promote" && !(e.source !== "releases" && e.auto_deploy) && taken(e));
  const others = all.filter((e) => e !== to && auto(e) && taken(e));
  const pol = to?.policy;
  const why = !pol ? "" : !pol.can_deploy && !auto(to) ? `You may not deploy to ${to.name}` : pol.frozen || "";
  return {
    targets: (to ? [to, ...others] : []).map((e) => ({ name: e.name, prod: productionLike(e), approval: needsApproval(e), auto: auto(e) })),
    why,
    skipped: all.filter((e) => auto(e) && !taken(e)).map((e) => e.name),
  };
}

// nextLabel is the main button's text, by its step's kind (rowStep). In the
// list (short) Ship only opens the pane, whose button says what it ships.
export function nextLabel(a, { short = false } = {}) {
  switch (a?.kind) {
    case "fix_build": return "Ask Claude to fix it";
    case "approve": return a.version ? `Approve ${a.version}` : "Approve";
    case "see_deploy": return "See what failed";
    case "deploy": return `Deploy ${a.version ? `${a.version} ` : ""}to ${a.environment}`;
    case "promote": return `Promote to ${a.environment}`;
    case "ship": return short ? "Ship…" : shipText(a.version, shipNames(a));
    case "release": return short ? "Release…" : shipText(a.version);
    default: return "";
  }
}

// nextTitle says more of the main button, as its tooltip. n is how many
// changes wait.
export function nextTitle(a, n) {
  switch (a?.kind) {
    case "fix_build": return `${a.version ? `The release build of ${a.version}` : "The build"} failed: queue a task for Claude to find out why and fix it`;
    case "approve": return `Approve the deploy${a.version ? ` of ${a.version}` : ""} to ${a.environment}`;
    case "see_deploy": return `Open the deploy to ${a.environment} that failed, with its log`;
    case "deploy": return `Pick what to deploy to ${a.environment}: ${a.version} is the latest release`;
    case "promote": return `Promote ${a.version || "what is live there"} from ${a.from} to ${a.environment}`;
    case "ship": return `Tag ${n ? plural(n, "change") : "the changes"} as ${a.version}, wait for the release build, then deploy it to ${listText(shipNames(a))}`;
    case "release": return `Tag ${n ? plural(n, "change") : "the changes"} as ${a.version}. Nothing deploys`;
    default: return "";
  }
}
