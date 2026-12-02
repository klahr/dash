import { $, clockTime, dateTimeText, h, ib, plural, whenText } from "./dom.js";
import { api } from "./api.js";
import { attempt, busy, fail, toast } from "./dialogs.js";
import { projectFirst, state } from "./state.js";
import { title } from "./branches.js";
import { agoText, durationText } from "../time.js";
import { setStatus } from "./status.js";
import { openDetail } from "./detail.js";
import { buildEtaText, buildHistory, buildProgress } from "../buildeta.js";
import { renderTryButton } from "./try.js";
import { deployEnvs, deployFromBuilds } from "./deploys.js";
import { deployableCommit } from "../deploypick.js";

// ------------------------------------------------------------------ GitHub Actions
const CI_LABEL = { passing: "Build passing", failing: "Build failing", running: "Build running", none: "No builds yet", unknown: "Builds unavailable" };
export async function loadCI() {
  const id = state.project?.id;
  if (!id || !state.project.remote_url) return;
  const st = await api("GET", `/api/projects/${id}/ci`);
  if (state.project?.id === id) { state.ci = st; renderCI(); }
}

export function runState(r) {
  if (r.status !== "completed") return ["running", "Running"];
  return { success: ["passing", "Passed"], failure: ["failing", "Failed"], timed_out: ["failing", "Timed out"],
    startup_failure: ["failing", "Couldn't start"], cancelled: ["muted", "Canceled"], skipped: ["muted", "Skipped"] }[r.conclusion] || ["muted", r.conclusion];
}

const RELEASE_LABEL = { building: "building", published: "published", failed: "failed", no_build: "pushed, but no workflow started for it" };
// A release counts as news in the top bar while it builds, and for a day if it failed.
const releaseShown = (rel) => rel && (rel.state === "building" || (rel.state === "failed" && Date.now() - new Date(rel.pushed) < 864e5));

// ciHistory is every run the sheet knows, newest first, with past release
// builds' passed runs: what a running build's progress is measured against.
const ciHistory = () => buildHistory(state.ci);

// A run's row: a link to it on GitHub, and beside it (not in it: a button
// can't go inside a link) the row's actions, if it has any.
function runRow(r, actions = []) {
  const [cls, label] = runState(r);
  const bar = cls === "running" ? h("span", { class: "run-progress", "data-run": r.id, hidden: true }, h("span", { class: "run-progress-fill" })) : null;
  const acts = actions.filter(Boolean);
  const li = h("li", { class: `run-row run-${cls}${acts.length ? " has-actions" : ""}` },
    h("a", { class: `run run-${cls}`, href: r.url, target: "_blank", rel: "noopener", "data-focus": `run:${r.id}` },
      h("span", { class: "run-dot", "aria-hidden": "true" }),
      h("span", { class: "run-main" }, h("strong", {}, r.workflow), h("span", { class: "run-title" }, r.title), bar),
      h("span", { class: "run-side" }, h("span", { class: "run-label" }, label),
        h("span", { class: "run-sha" }, `${r.sha.slice(0, 7)} · `,
          h("time", { datetime: r.created_at, title: dateTimeText(r.created_at) }, `${whenText(r.created_at)} · ${agoText(r.created_at)}`)))),
    acts.length ? h("div", { class: "run-actions" }, ...acts) : null);
  if (bar) renderProgress(bar, r);
  return li;
}

// Deploy… in the Builds sheet (deploys.js's deployFromBuilds), for a
// project with environments: on the release whose build passed, and on the
// newest commit on the default branch whose every workflow passed.
const canDeploy = () => !!state.project?.environments?.length;
function deployButton(key, title, target) {
  return ib({ type: "button", class: "btn small primary run-deploy", "aria-haspopup": "menu", "data-focus": key, title,
    onclick: (e) => deployFromBuilds(e.currentTarget, target).catch(fail) }, "rocket", "Deploy…");
}

// A running build shows a bar of how far it has got, from the median time
// its workflow's earlier successful runs took, and says how long it has left.
function renderProgress(bar, r, list = ciHistory()) {
  const p = buildProgress(r, list, Date.now());
  bar.hidden = !p;
  const label = bar.closest(".run")?.querySelector(".run-label");
  if (!p) return;
  bar.classList.toggle("over", p.over);
  bar.firstChild.style.width = `${Math.round(p.frac * 100)}%`;
  bar.setAttribute("role", "progressbar");
  bar.setAttribute("aria-valuemin", "0");
  bar.setAttribute("aria-valuemax", "100");
  bar.setAttribute("aria-valuenow", String(Math.round(p.frac * 100)));
  bar.setAttribute("aria-label", `${r.workflow}: ${buildEtaText(p)}`);
  bar.title = `${r.workflow} usually takes ${durationText(p.typical)} (median of the last ${plural(p.n, "successful run")})`;
  if (label) label.textContent = p.over ? "Running · longer than usual" : `Running · ${buildEtaText(p)}`;
}

// While the sheet is open, the bars move on every few seconds.
let progressTimer = 0;
function tickProgress() {
  clearTimeout(progressTimer);
  if (!$("#ci-sheet").open) return;
  const list = ciHistory(), byId = new Map(list.map((r) => [String(r.id), r]));
  for (const bar of $("#ci-sheet").querySelectorAll(".run-progress[data-run]")) {
    const r = byId.get(bar.dataset.run);
    if (r) renderProgress(bar, r, list);
  }
  progressTimer = setTimeout(tickProgress, 5000);
}

// releaseNews toasts how a release build ended.
export function releaseNews(prev, rel) {
  if (!rel || prev?.tag !== rel.tag || prev.state !== "building" || rel.state === "building") return;
  const view = rel.url ? { label: "View", run: () => window.open(rel.url, "_blank", "noopener") } : null;
  if (rel.state === "published") toast("", { tone: "ok", icon: "tag", head: `Released ${rel.tag}`, action: view });
  else if (rel.state === "failed") toast("The release workflow failed.", { tone: "error", head: `Release ${rel.tag} failed`, action: { label: "Ask Claude to fix it", run: investigateCI } });
  else if (rel.state === "no_build") toast("No workflow started for it: check the tag format in Project settings → Deploy.", { tone: "info", icon: "tag", head: `Pushed ${rel.tag}`, action: view });
}

// A running build shows as a pulsing ring on the current project's row in the
// sidebar (renderSideProjects places it); it opens the builds sheet.
export const ciBuilding = h("button", { type: "button", class: "side-ci-build", "aria-haspopup": "dialog", hidden: true });
ciBuilding.addEventListener("click", attempt(openCI));

// While GitHub rate limits the gh that reads the builds, Dash pauses its
// polls: the status popover says so and until when, with GitHub's message.
const limitText = (rl) => `GitHub rate limit (${rl.kind}): paused until ${clockTime(rl.until)}`;
const limitHelp = (rl) => rl.no_login
  ? `gh isn't logged in on ${rl.machine ? `the runner ${rl.machine}` : "the Dash computer"}, so GitHub limits it by IP address. Run gh auth login there to fix it.`
  : "";
let limitTimer = 0;
function renderLimit(st) {
  clearTimeout(limitTimer);
  const rl = st?.rate_limit;
  const left = rl ? new Date(rl.until) - Date.now() : 0;
  const note = $("#ci-limit");
  note.hidden = !(left > 0);
  if (left <= 0) { setStatus("github", null); return; }
  const help = limitHelp(rl);
  setStatus("github", {
    tone: "warn", label: "GitHub rate limit", text: `Builds paused until ${clockTime(rl.until)}` + (rl.no_login ? " (gh isn't logged in)" : ""),
    title: `GitHub (${rl.kind}): ${rl.message}`, detail: help ? h("p", { class: "hint" }, help) : null,
    action: { label: "Builds", run: attempt(() => openCI()) },
  });
  note.replaceChildren(`${limitText(rl)}. Dash checks the builds again then. `, help);
  note.title = `GitHub: ${rl.message}`;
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

// The repository's GitHub webhook, on a hub that registers them: whether
// GitHub tells Dash of builds, or why Dash polls instead.
const HOOK_LABEL = {
  active: "active: GitHub tells Dash of builds",
  pending: "waiting",
  unreachable: "not reachable",
  no_permission: "no permission",
  error: "not registered",
};
function renderHook(hook) {
  const note = $("#ci-hook");
  note.hidden = !hook;
  if (!hook) return;
  note.className = `hint ci-hook ci-hook-${hook.state}`;
  note.replaceChildren(h("strong", {}, "Webhook"), ` ${HOOK_LABEL[hook.state] || hook.state}.`,
    hook.reason ? ` ${hook.reason}` : "",
    hook.last_delivery ? ` Last delivery ${agoText(hook.last_delivery)}.` : "");
}

export function renderCI() {
  const st = state.ci;
  renderLimit(st);
  renderHook(st?.hook);
  const rel = st?.release;
  const has = !!buildStatus();
  renderTryButton(); // Run ▾ lists Builds… with how the latest went
  const building = has && rel?.state === "building" ? `Building ${rel.tag}`
    : has && st?.state === "running" ? `Build running on ${st.branch || "the default branch"}` : "";
  ciBuilding.hidden = !building;
  ciBuilding.title = building;
  ciBuilding.setAttribute("aria-label", building);
  if (!st) return;
  // A re-render keeps the focus on the same link or button.
  const sheet = $("#ci-sheet");
  const focused = sheet.contains(document.activeElement) ? document.activeElement.dataset?.focus : "";
  $("#ci-release").hidden = !rel;
  const released = rel?.state === "published" && canDeploy();
  if (rel) {
    $("#ci-release").replaceChildren(
      h("div", { class: "ci-release-head" },
        h("p", { class: `hint ci-release-${rel.state}` },
          h("strong", {}, `Release ${rel.tag}`), ` ${RELEASE_LABEL[rel.state] || rel.state}`,
          rel.state === "building" && !rel.runs.length ? " (waiting for its workflow to start)" : "",
          ". ", rel.url ? h("a", { href: rel.url, target: "_blank", rel: "noopener" }, "GitHub release") : ""),
        released ? deployButton("deploy:release", `Deploy ${rel.tag} to an environment`, { tag: rel.tag, sha: rel.sha }) : null),
      ...(rel.runs.length ? [h("ul", { class: "runs" }, ...rel.runs.map((r) => runRow(r)))] : []));
  }
  const fix = st.todo_id && state.todos.get(st.todo_id);
  $("#ci-summary").replaceChildren(
    `${CI_LABEL[st.state]} on ${st.branch || "the default branch"}`,
    st.sha ? ` at ${st.sha.slice(0, 8)}` : "", ". ",
    st.error ? h("span", { class: "err-text" }, st.error) : `Checked ${agoText(st.checked)}.`,
    fix ? h("span", { class: "ci-fix" }, " Claude is fixing it: ", ib({ type: "button", class: "link inline", onclick: () => { $("#ci-sheet").close(); openDetail(fix.id); } }, "right", title(fix))) : "");
  // Deploy… on the newest commit that passed: once, on its first row (it
  // has one per workflow), unless it is the release just offered above.
  const shown = (st.runs || []).slice(0, 12);
  const sha = canDeploy() ? deployableCommit(st.runs) : "";
  const at = sha && !(released && rel.sha === sha) ? shown.findIndex((r) => r.sha === sha) : -1;
  $("#ci-runs").replaceChildren(...shown.map((r, i) => runRow(r, i === at
    ? [deployButton(`deploy:${sha}`, `Deploy ${sha.slice(0, 7)}, the newest commit whose build passed`, { sha, subject: r.title })] : [])));
  if (focused && !sheet.contains(document.activeElement)) sheet.querySelector(`[data-focus="${CSS.escape(focused)}"]`)?.focus({ preventScroll: true });
  $("#ci-investigate").hidden = !((st.state === "failing" || rel?.state === "failed") && !fix);
  // A finished build can be run again on GitHub (failed jobs only when it failed).
  const failed = st.state === "failing" || rel?.state === "failed";
  $("#ci-retry").hidden = !(failed || st.state === "passing");
  $("#ci-retry .label").textContent = failed ? "Retry failed jobs" : "Re-run build";
}

export async function openCI() {
  if (!state.project) throw new Error(projectFirst(" (p)"));
  if (!state.project.remote_url) throw new Error("Connect a GitHub repository first (Projects → Create GitHub repository).");
  if (!state.ci) await loadCI();
  renderCI();
  if (!$("#ci-sheet").open) $("#ci-sheet").showModal();
  tickProgress();
  // Deploy…'s menu lists the environments: read them now (or take those
  // History → Deploys read a moment ago).
  if (canDeploy()) deployEnvs().catch(() => {});
}
$("#ci-refresh").addEventListener("click", attempt(async () => {
  state.ci = await api("POST", `/api/projects/${state.project.id}/ci/refresh`);
  renderCI();
  toast("Builds checked");
}));
$("#ci-retry").addEventListener("click", attempt(() => busy($("#ci-retry"), () => retryBuild(state.project))));

// retryBuild runs project p's latest build on its default branch again on
// GitHub (its failed jobs, when it failed): the Builds sheet's Retry, and
// the Releases page's (releasesview.js).
export async function retryBuild(p) {
  const st = await api("POST", `/api/projects/${p.id}/ci/retry`, null, p.prefix || "");
  if (state.project?.id === p.id && !state.all) { state.ci = st; renderCI(); }
  toast("Build restarted on GitHub");
}

// investigateBuild queues a task for Claude to find out why project p's
// build failed and fix it: the Builds sheet's Ask Claude to fix it, and
// the Releases page's.
export async function investigateBuild(p) {
  const t = await api("POST", `/api/projects/${p.id}/ci/investigate`, null, p.prefix || "");
  if ($("#ci-sheet").open) $("#ci-sheet").close();
  toast(`Queued: ${title(t)}`);
  return t;
}
const investigateCI = () => investigateBuild(state.project);
$("#ci-investigate").addEventListener("click", attempt((e) => busy(e.currentTarget, investigateCI)));
