// What the Releases page (app/releasesview.js) says of GET /api/releases's
// summaries: each project's one sentence, the group it is listed in, its
// one button, and the words in its pane. Pure, with no imports from the
// app, so Node tests can load it (web/releaselogic_test.mjs).
import { MIN, durationText } from "./time.js";

const plural = (n, one, many = `${one}s`) => `${n} ${n === 1 ? one : many}`;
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
    case "release": return changesText(row) || "Changes ready to ship";
  }
  return "";
}

// runningText is what is on its way and needs nothing from the caller.
function runningText(row, now) {
  let e;
  if ((e = envIn(row, "awaiting_approval"))) return `${e.deploy_version || `A deploy to ${e.name}`} is waiting for approval`;
  if ((e = envIn(row, "deploying"))) return `Deploying ${e.deploy_version ? `${e.deploy_version} ` : ""}to ${e.name}`;
  if ((e = envIn(row, "waiting_build"))) return `${e.deploy_version || `A deploy to ${e.name}`} is waiting for its build`;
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
// deploy, a failed release build, a deploy, a promotion, a release; then
// what is running; then what is live. tone colours it: bad, wait, todo,
// running, ok or "" (nothing to say).
export function rowStatus(row, now = Date.now()) {
  const a = next(row);
  if (a.kind === "fix_build") return { group: "needs", tone: "bad", text: nextText(row, a) };
  if (a.kind === "approve") return { group: "needs", tone: "wait", text: nextText(row, a) };
  const failed = envIn(row, "failed");
  if (failed) return { group: "needs", tone: "bad", text: `Deploy to ${failed.name} failed` };
  const rel = failedRelease(row);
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
// the deploy ("see_deploy"), or have Claude fix the build.
export function rowStep(row) {
  const a = next(row);
  if (a.kind !== "none") return a;
  const failed = envIn(row, "failed");
  if (failed?.deploy) return { kind: "see_deploy", environment: failed.name, deploy: failed.deploy, version: failed.deploy_version };
  return failedRelease(row) ? { kind: "fix_build", version: row.release_build.tag } : a;
}

// groupRows sorts rows into the list's groups, keeping their order in each:
// [{ key, title, rows }], without the empty ones.
export function groupRows(rows, now = Date.now()) {
  const by = new Map(GROUPS.map(([key]) => [key, []]));
  for (const r of rows || []) by.get(rowStatus(r, now).group).push(r);
  return GROUPS.map(([key, title]) => ({ key, title, rows: by.get(key) })).filter((g) => g.rows.length);
}

// paneStatus is the sentence beside the pane's next step: the row's, unless
// the pane's top says it already (what is live, the changes waiting).
export function paneStatus(row, now = Date.now()) {
  const st = rowStatus(row, now), a = next(row);
  if (st.group === "ok" || st.group === "progress" && !st.tone) return { tone: "", text: "Nothing to do now." };
  if (st.tone === "todo") return { tone: "", text: `${nextTitle(a)}.` };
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

// nextLabel is the main button's text, by its step's kind (rowStep).
export function nextLabel(a) {
  switch (a?.kind) {
    case "fix_build": return "Ask Claude to fix it";
    case "approve": return a.version ? `Approve ${a.version}` : "Approve";
    case "see_deploy": return "See what failed";
    case "deploy": return `Deploy to ${a.environment}`;
    case "promote": return `Promote to ${a.environment}`;
    case "release": return "New release";
    default: return "";
  }
}

// nextTitle says more of the main button, as its tooltip.
export function nextTitle(a) {
  switch (a?.kind) {
    case "fix_build": return `${a.version ? `The release build of ${a.version}` : "The build"} failed: queue a task for Claude to find out why and fix it`;
    case "approve": return `Approve the deploy${a.version ? ` of ${a.version}` : ""} to ${a.environment}`;
    case "see_deploy": return `Open the deploy to ${a.environment} that failed, with its log`;
    case "deploy": return `Pick what to deploy to ${a.environment}: ${a.version} is the latest release`;
    case "promote": return `Promote ${a.version || "what is live there"} from ${a.from} to ${a.environment}`;
    case "release": return `Tag a release with the changes${a.from ? ` since ${a.from}` : ""}`;
    default: return "";
  }
}
