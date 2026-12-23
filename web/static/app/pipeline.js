import { shortSHA } from "../commitnav.js";
import { $, dateTimeText, h, ib, plural, whenText } from "./dom.js";
import { api } from "./api.js";
import { attempt, busy, fail, toast } from "./dialogs.js";
import { state } from "./state.js";
import { title } from "./branches.js";
import { agoText, durationText } from "../time.js";
import { buildEtaText, buildHistory, buildProgress } from "../buildeta.js";
import { CI_LABEL, investigateBuild, limitHelp, limitText, loadCI, retryBuild, runState } from "./actions.js";
import { releaseSection } from "./releases.js";
import { href } from "./routes.js";
import { go } from "./router.js";
import { eventFor, projectKey } from "./events.js";
import { openPipeline, renderChanges } from "./releasesview.js";

// ------------------------------------------------------------------ pipeline: build and release
// The Builds and New release sections of a project's pane on Releases
// (releasesview.js has the pane; its deploys and environments are
// deploys.js's), and the changes no release has yet, which the release
// form's own read lists (pl.changes). Builds is the default branch's builds on GitHub Actions:
// the runs, newest first, a running one with its progress and how long it
// has left, the latest release tag's build, Retry and Ask Claude to fix
// it. "Build" is only this: CI, and the release build. New release is the
// whole form to ship a release, or only tag it (releases.js): the tip of the
// default branch, or a commit History's Tag release… chose (pl.pick). Deploying is
// Deploys and rollback's (deploys.js). The project may be any of this
// Dash's, not only the open one: what is read here is its own (pl), and
// its ci.updated events keep it current.
export const pl = { project: null, ci: null, ciSeq: 0, released: "", pick: null, changes: null, allChanges: false, changesOf: "", changesSeq: 0 };

const RELEASE_LABEL = { building: "building", published: "published", failed: "failed", no_build: "pushed, but no workflow started for it" };

// New release's form; once a tag is pushed it shows the tip again
// (the next release's), and the pane's row reads the news.
const release = releaseSection({ onPushed: (_out, p) => { if (pl.project === p) { pl.pick = null; showRelease(p, { again: true }); } },
  onInfo: (info, p) => takeChanges(info, p) });

// releaseEdited says project p's form has a version or notes of the user's.
export const releaseEdited = (p) => !!pl.project && projectKey(pl.project) === projectKey(p) && !pl.pick && !!release.edited();

// showPipeline shows project p's builds and release form: once when its
// pane opens (or opens on another project), again when its row changes.
// row is its Releases summary (the unreleased commits and tag: the form
// is read again when they changed, unless its version or notes were edited:
// then it stays on its commit, and says that the branch moved on).
export function showPipeline(p, row) {
  const same = pl.project && projectKey(pl.project) === projectKey(p);
  if (!same) {
    pl.project = p;
    pl.ci = null;
    pl.released = "";
    pl.changes = null;
    pl.allChanges = false;
    if (pl.pick && pl.pick.key !== projectKey(p)) pl.pick = null;
    renderBuild();
    if (p.remote_url) loadPipelineCI().catch(() => {});
  }
  const mark = JSON.stringify([row?.unreleased?.tag || "", row?.unreleased?.commits ?? null]);
  if (!same || (mark !== pl.released && !release.edited())) {
    showRelease(p, { again: same });
    pl.released = mark;
  } else if (mark !== pl.released && !pl.pick) {
    const branch = p.default_branch || "main";
    release.outdated(`was the tip of origin/${branch}, which has changed since`,
      ib({ type: "button", class: "link inline rr-tip", onclick: () => { pl.released = mark; showRelease(p); } }, "", "Start again on the new tip"));
  }
  // The form read the changes too, unless it stays on another commit.
  if (mark !== pl.changesOf || !same) {
    if (pl.released !== mark || pl.pick) loadChanges(p);
    pl.changesOf = mark;
  }
  tickProgress();
}

// The changes waiting, of the default branch's tip: pl.changes is
// { previous, since, list }, or { error: true } when they can't be read.
function takeChanges(info, p) {
  if (pl.project !== p) return;
  pl.changesSeq++;
  pl.changes = info ? { previous: info.previous || "", since: info.since ?? null, list: info.changes || [] } : { error: true };
  renderChanges();
}

async function loadChanges(p) {
  if (!p.remote_url) return;
  const seq = ++pl.changesSeq;
  const info = await api("GET", `/api/projects/${p.id}/release?sha=`, null, p.prefix || "").catch(() => null);
  if (seq === pl.changesSeq) takeChanges(info, p);
}

// hidePipeline stops following the project once its pane closes.
export function hidePipeline() {
  pl.project = null;
  pl.ci = null;
  pl.released = pl.changesOf = "";
  pl.pick = pl.changes = null;
  release.close();
  clearTimeout(progressTimer);
}

// reloadPipelineCI reads the shown project's builds again.
export const reloadPipelineCI = () => (pl.project?.remote_url ? loadPipelineCI().catch(() => {}) : null);

async function loadPipelineCI() {
  const p = pl.project, seq = ++pl.ciSeq;
  const st = await api("GET", `/api/projects/${p.id}/ci`, null, p.prefix || "");
  if (pl.project !== p || seq !== pl.ciSeq) return;
  pl.ci = st;
  renderBuild();
  tickProgress();
}

// onPipelineEvent takes the shown project's ci.updated (any project's
// events come here: releasesview.js). The event leaves out the past
// release builds' runs (release_history, the progress bars' history): keep
// those, and read them again once a new release starts.
export function onPipelineEvent(ev, m) {
  const p = pl.project;
  if (ev.type !== "ci.updated" || !eventFor(p, ev, m)) return;
  const prevTag = pl.ci?.release?.tag;
  pl.ciSeq++; // a read on its way is older than this
  pl.ci = { ...ev.data, release_history: pl.ci?.release_history };
  renderBuild();
  tickProgress();
  if (prevTag !== ev.data.release?.tag) loadPipelineCI().catch(() => {});
}

// showRelease shows New release's form for p: on the commit
// History's Tag release… chose (pl.pick), else the tip of the branch.
function showRelease(p, { again = false } = {}) {
  $("#rd-release").hidden = !p.remote_url;
  if (!p.remote_url) { release.close(); return; }
  const branch = p.default_branch || "main";
  const tip = { sha: "", short: branch, subject: `the tip of origin/${branch}` };
  const c = pl.pick?.key === projectKey(p) ? pl.pick.commit : null;
  const back = c ? ib({ type: "button", class: "link inline rr-tip", onclick: () => { pl.pick = null; showRelease(p); } }, "", `Tag the tip of origin/${branch} instead`) : null;
  release.open(c || tip, p, { aside: back, onError: () => { if (!c && !pl.changes) takeChanges(null, p); } }).catch(again ? () => {} : fail);
}

// openRelease is Tag release… on commit c ({ sha, short, subject }; sha ""
// is the tip of origin's default branch) of project p (the open one by
// default): History's commit pane, and Deploy's picker with no release tag
// yet. It opens p on Releases, at New release with c chosen.
export async function openRelease(c, { project = state.project } = {}) {
  const p = project;
  if (!p) return;
  if (!p.remote_url) throw new Error(`${p.name} has no GitHub repository to tag.`);
  pl.pick = c?.sha ? { key: projectKey(p), commit: { ...c } } : null;
  await openPipeline(p, { at: "release" });
  if (!pl.project || projectKey(pl.project) !== projectKey(p)) {
    pl.pick = null;
    throw new Error(`Releases doesn't show ${p.name}: show it under Projects there, then tag again.`);
  }
  // The pane was open already: show the commit now.
  if ((release.shows()?.commit.sha || "") !== (c?.sha || "") || !c?.sha) showRelease(p, { again: true });
}

// ---- the builds

// ciHistory is every run the section knows, newest first, with past release
// builds' passed runs: what a running build's progress is measured against.
const ciHistory = () => buildHistory(pl.ci);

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
        h("span", { class: "run-sha" }, `${shortSHA(r.sha)} · `,
          h("time", { datetime: r.created_at, title: dateTimeText(r.created_at) }, `${whenText(r.created_at)} · ${agoText(r.created_at)}`)))),
    acts.length ? h("div", { class: "run-actions" }, ...acts) : null);
  if (bar) renderProgress(bar, r);
  return li;
}

// A running build shows a bar of how far it has got, from the median time
// its workflow's earlier successful runs took, and says how long it has left.
function renderProgress(bar, r, list = ciHistory()) {
  const p = buildProgress(r, list, Date.now());
  bar.hidden = !p;
  const label = bar.closest(".run")?.querySelector(".run-label");
  if (!p) return;
  bar.classList.toggle("over", p.over);
  bar.firstChild.style.setProperty("--p", String(Math.round(p.frac * 100) / 100));
  bar.setAttribute("role", "progressbar");
  bar.setAttribute("aria-valuemin", "0");
  bar.setAttribute("aria-valuemax", "100");
  bar.setAttribute("aria-valuenow", String(Math.round(p.frac * 100)));
  bar.setAttribute("aria-label", `${r.workflow}: ${buildEtaText(p)}`);
  bar.title = `${r.workflow} usually takes ${durationText(p.typical)} (median of the last ${plural(p.n, "successful run")})`;
  if (label) label.textContent = p.over ? "Running · longer than usual" : `Running · ${buildEtaText(p)}`;
}

// While the pane shows, the bars move on every few seconds.
let progressTimer = 0;
function tickProgress() {
  clearTimeout(progressTimer);
  if (!pl.project || $("#release-detail").hidden) return;
  const list = ciHistory(), byId = new Map(list.map((r) => [String(r.id), r]));
  const bars = $("#rd-build").querySelectorAll(".run-progress[data-run]");
  for (const bar of bars) {
    const r = byId.get(bar.dataset.run);
    if (r) renderProgress(bar, r, list);
  }
  if (bars.length) progressTimer = setTimeout(tickProgress, 5000);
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

function renderLimitNote(st) {
  const rl = st?.rate_limit;
  const note = $("#ci-limit");
  note.hidden = !(rl && new Date(rl.until) > Date.now());
  if (note.hidden) return;
  note.replaceChildren(`${limitText(rl)}. Dash checks the builds again then. `, limitHelp(rl));
  note.title = `GitHub: ${rl.message}`;
}

// renderBuild draws the shown project's Builds.
export function renderBuild() {
  const p = pl.project, st = pl.ci;
  const section = $("#rd-build");
  section.hidden = !p?.remote_url;
  if (section.hidden) return;
  // A re-render keeps the focus on the same link or button.
  const focused = section.contains(document.activeElement) ? document.activeElement.dataset?.focus : "";
  renderLimitNote(st);
  renderHook(st?.hook);
  if (!st) {
    $("#ci-summary").textContent = "Reading the builds…";
    for (const id of ["#ci-release", "#ci-investigate", "#ci-retry"]) $(id).hidden = true;
    $("#ci-runs").replaceChildren();
    return;
  }
  const rel = st.release;
  $("#ci-release").hidden = !rel;
  if (rel) {
    $("#ci-release").replaceChildren(
      h("div", { class: "ci-release-head" },
        h("p", { class: `hint ci-release-${rel.state}` },
          h("strong", {}, `Release ${rel.tag}`), ` ${RELEASE_LABEL[rel.state] || rel.state}`,
          rel.state === "building" && !rel.runs.length ? " (waiting for its workflow to start)" : "",
          rel.state === "building" && pl.project?.environments?.length ? "; a deploy of it waits for it" : "",
          ". ", rel.url ? h("a", { href: rel.url, target: "_blank", rel: "noopener" }, "GitHub release") : "")),
      ...(rel.runs.length ? [h("ul", { class: "runs" }, ...rel.runs.map((r) => runRow(r)))] : []));
  }
  const fix = st.todo_id;
  const fixTitle = fix && state.todos.get(fix) ? title(state.todos.get(fix)) : "the task";
  $("#ci-summary").replaceChildren(
    `${CI_LABEL[st.state] || st.state} on ${st.branch || "the default branch"}`,
    st.sha ? ` at ${shortSHA(st.sha)}` : "", ". ",
    st.error ? h("span", { class: "err-text" }, st.error) : Date.parse(st.checked) > 0 ? `Checked ${agoText(st.checked)}.` : "", // Go's zero time: never
    fix ? h("span", { class: "ci-fix" }, " Claude is fixing it: ", ib({ type: "button", class: "link inline", onclick: () => go(href({ view: "board", task: fix }, p)).catch(fail) }, "right", fixTitle)) : "");
  $("#ci-runs").replaceChildren(...(st.runs || []).slice(0, 12).map((r) => runRow(r)));
  if (focused && !section.contains(document.activeElement)) section.querySelector(`[data-focus="${CSS.escape(focused)}"]`)?.focus({ preventScroll: true });
  // A failed build can be handed to Claude, unless a task fixes it already.
  const failed = st.state === "failing" || rel?.state === "failed";
  $("#ci-investigate").hidden = !failed || !!fix;
  // A finished build can be run again on GitHub (failed jobs only when it failed).
  $("#ci-retry").hidden = !(failed || st.state === "passing");
  $("#ci-retry .label").textContent = failed ? "Retry failed jobs" : "Re-run build";
}

// The section's buttons act on the shown project.
$("#ci-refresh").addEventListener("click", attempt((e) => busy(e.currentTarget, async () => {
  const p = pl.project;
  const st = await api("POST", `/api/projects/${p.id}/ci/refresh`, null, p.prefix || "");
  if (pl.project !== p) return;
  pl.ciSeq++;
  pl.ci = st;
  renderBuild();
  tickProgress();
  if (projectKey(state.project) === projectKey(p)) loadCI().catch(() => {});
  toast("Builds checked");
})));
$("#ci-retry").addEventListener("click", attempt((e) => busy(e.currentTarget, async () => {
  const p = pl.project;
  const st = await retryBuild(p);
  if (pl.project !== p || !st) return;
  pl.ciSeq++;
  pl.ci = { ...st, release_history: st.release_history || pl.ci?.release_history };
  renderBuild();
  tickProgress();
})));
$("#ci-investigate").addEventListener("click", attempt((e) => busy(e.currentTarget, async () => {
  const p = pl.project;
  const t = await investigateBuild(p);
  if (pl.project === p && pl.ci && t?.id) { pl.ci = { ...pl.ci, todo_id: t.id }; renderBuild(); }
})));
