import { clockTime, h, webURL } from "./dom.js";
import { api } from "./api.js";
import { attempt, fail, toast } from "./dialogs.js";
import { state } from "./state.js";
import { title } from "./branches.js";
import { setStatus } from "./status.js";
import { renderTryButton } from "./try.js";
import { openPipeline } from "./releasesview.js";
import { projectKey } from "./events.js";

// ------------------------------------------------------------------ GitHub Actions
// The open project's builds on GitHub Actions (state.ci): Run ▾'s Builds…
// and its dot (try.js), the sidebar's ring while one runs, the toasts when
// one fails or passes again (events.js) and the rate limit on Status. The
// runs themselves, Retry and Ask Claude to fix it are on the project's
// pipeline on Releases (pipeline.js).
export const CI_LABEL = { passing: "Build passing", failing: "Build failing", running: "Build running", none: "No builds yet", unknown: "Builds unavailable" };
export async function loadCI() {
  const id = state.project?.id;
  if (!id || !state.project.remote_url) return;
  const key = projectKey(state.project); // ids are per runner: compare the key
  const st = await api("GET", `/api/projects/${id}/ci`);
  if (projectKey(state.project) === key) { state.ci = st; renderCI(); }
}

export function runState(r) {
  if (r.status !== "completed") return ["running", "Running"];
  return { success: ["passing", "Passed"], failure: ["failing", "Failed"], timed_out: ["failing", "Timed out"],
    startup_failure: ["failing", "Couldn't start"], cancelled: ["muted", "Canceled"], skipped: ["muted", "Skipped"] }[r.conclusion] || ["muted", r.conclusion];
}

// A release counts as news in the top bar while it builds, and for a day if it failed.
const releaseShown = (rel) => rel && (rel.state === "building" || (rel.state === "failed" && Date.now() - new Date(rel.pushed) < 864e5));

// openBuilds opens the open project's pipeline on Releases, at its builds:
// :ci, Run ▾'s Builds…, the palette's Builds, the sidebar's ring.
export async function openBuilds() {
  const p = state.project;
  if (!p || state.all) throw new Error("Open a project first (p).");
  await openPipeline(p, { at: "build" });
}

// releaseNews toasts how a release build ended.
export function releaseNews(prev, rel) {
  if (!rel || prev?.tag !== rel.tag || prev.state !== "building" || rel.state === "building") return;
  const view = webURL(rel.url) ? { label: "View", run: () => window.open(rel.url, "_blank", "noopener") } : null;
  const p = state.project;
  if (rel.state === "published") toast("", { tone: "ok", icon: "tag", head: `Released ${rel.tag}`, action: view });
  else if (rel.state === "failed") toast("The release workflow failed.", { tone: "error", head: `Release ${rel.tag} failed`, action: { label: "Ask Claude to fix it", run: attempt(() => investigateBuild(p)) } });
  else if (rel.state === "no_build") toast("No workflow started for it: check the tag format in Project settings → Deploy.", { tone: "info", icon: "tag", head: `Pushed ${rel.tag}`, action: view });
}

// A running build shows as a pulsing ring on the current project's row in the
// sidebar (renderSideProjects places it); it opens the project's pipeline.
export const ciBuilding = h("button", { type: "button", class: "side-ci-build", hidden: true });
ciBuilding.addEventListener("click", () => openBuilds().catch(fail));

// While GitHub rate limits the gh that reads the builds, Dash pauses its
// polls: the status popover says so and until when, with GitHub's message.
export const limitText = (rl) => `GitHub rate limit (${rl.kind}): paused until ${clockTime(rl.until)}`;
export const limitHelp = (rl) => rl.no_login
  ? `gh isn't logged in on ${rl.machine ? `the runner ${rl.machine}` : "the Dash computer"}, so GitHub limits it by IP address. Run gh auth login there to fix it.`
  : "";
let limitTimer = 0;
function renderLimit(st) {
  clearTimeout(limitTimer);
  const rl = st?.rate_limit;
  const left = rl ? new Date(rl.until) - Date.now() : 0;
  if (left <= 0) { setStatus("github", null); return; }
  const help = limitHelp(rl);
  setStatus("github", {
    tone: "warn", label: "GitHub rate limit", text: `Builds paused until ${clockTime(rl.until)}` + (rl.no_login ? " (gh isn't logged in)" : ""),
    title: `GitHub (${rl.kind}): ${rl.message}`, detail: help ? h("p", { class: "hint" }, help) : null,
    action: { label: "Builds", run: () => openBuilds().catch(fail) },
  });
  limitTimer = setTimeout(() => renderLimit(state.ci), Math.min(left + 1000, 2 ** 31 - 1));
}

// buildStatus says how the latest build went, for Builds… in the top bar's Run ▾ menu
// (try.js): null while the project has no builds to show. state is "running", "ok", "bad" or "".
export function buildStatus() {
  const st = state.ci, rel = st?.release;
  const has = !!(state.project?.remote_url && st && st.state !== "unknown" && st.state !== "none") || st?.state === "failing" || releaseShown(rel);
  if (!has) return null;
  const relFailed = releaseShown(rel) && rel.state === "failed";
  const failing = relFailed || st?.state === "failing";
  const running = !failing && (rel?.state === "building" || st?.state === "running");
  return {
    state: failing ? "bad" : running ? "running" : st?.state === "passing" ? "ok" : "",
    note: relFailed ? `Release ${rel.tag} failed` : rel?.state === "building" ? `Building ${rel.tag}` : CI_LABEL[st?.state] || "",
  };
}

// renderCI shows the open project's build where it shows outside its
// pipeline: Run ▾, the sidebar's ring and Status.
export function renderCI() {
  const st = state.ci;
  renderLimit(st);
  const rel = st?.release;
  const has = !!buildStatus();
  renderTryButton(); // Run ▾ lists Builds… with how the latest went
  const building = has && rel?.state === "building" ? `Building ${rel.tag}`
    : has && st?.state === "running" ? `Build running on ${st.branch || "the default branch"}` : "";
  ciBuilding.hidden = !building;
  ciBuilding.title = building;
  ciBuilding.setAttribute("aria-label", building);
}

// retryBuild runs project p's latest build on its default branch again on
// GitHub (its failed jobs, when it failed): Retry on its pipeline, and the
// Releases page's … menu. It answers the project's CI status.
export async function retryBuild(p) {
  const st = await api("POST", `/api/projects/${p.id}/ci/retry`, null, p.prefix || "");
  if (projectKey(state.project) === projectKey(p) && !state.all) { state.ci = st; renderCI(); }
  toast("Build restarted on GitHub");
  return st;
}

// investigateBuild queues a task for Claude to find out why project p's
// build failed and fix it: Ask Claude to fix it on its pipeline, the
// Releases page's row, and a failed release's toast.
export async function investigateBuild(p) {
  const t = await api("POST", `/api/projects/${p.id}/ci/investigate`, null, p.prefix || "");
  toast(`Queued: ${title(t)}`);
  return t;
}
