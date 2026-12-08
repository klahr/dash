import { shortSHA } from "../commitnav.js";
import { $, $$, dateTimeText, debounce, extLink, factRow, fill, followTail, h, ib, ico, plural, setLabel, webURL } from "./dom.js";
import { api } from "./api.js";
import { ask, attempt, busy, copy, fail, openSheet, toast } from "./dialogs.js";
import { detailPane } from "./detailpane.js";
import { state } from "./state.js";
import { eventFor, latest, projectKey } from "./events.js";
import { agoText } from "../time.js";
import { cap, sentence } from "../textcase.js";
import { duration } from "./activity.js";
import { detailBackground, openDetail } from "./detail.js";
import { openSettings } from "./settings.js";
import { changed, href, linkTo } from "./routes.js";
import { go } from "./router.js";
import { openRelease } from "./pipeline.js";
import { refreshGraph } from "./history.js";
import { estimate, etaText } from "../deployeta.js";
import { ROLE_WORD, candidateChoice, deployButtonText, envChains, needsApproval } from "../deploypick.js";

// ------------------------------------------------------------------ deploys
// The Environments section of a project's pipeline on Releases
// (releasesview.js): one card per environment of the project (what is live
// there, since when, how far it is ahead of the others, what is on its way)
// and the deploys, newest first. A deploy opens in a pane over the pipeline
// (full screen with Back on a phone); Esc closes it, back to the pipeline.
// The project's own scripts do the deploying, on a runner; Dash records
// what is live where (docs/releases.md).
//
// dp is one project's: the pipeline's while its pane is open (dp.pane is
// that project's key then), else the open project's, whose deploys History
// marks on its commits.
export const DEPLOY_STATUS = {
  queued: "Queued", building: "Building", deploying: "Deploying", verifying: "Verifying",
  live: "Live", failed: "Failed", rolled_back: "Rolled back", superseded: "Replaced",
  awaiting_approval: "Awaiting approval", rejected: "Rejected", waiting_build: "Waiting for build",
};
// Not started yet: may be cancelled (taken off the queue).
const PENDING = ["queued", "awaiting_approval", "waiting_build"];
const ACTIVE = ["building", "deploying", "verifying"];
const TRIGGER = { user: "", merge: "after a merge", release: "for a release", auto_rollback: "automatically, its checks failed", agent: "by Claude" };
// envSourceLine says, on an environment's card, where what deploys there
// comes from and whether it deploys on its own.
function envSourceLine(e) {
  switch (e.source) {
    case "releases":
      return `Takes release tags${e.include_prereleases ? ", pre-releases too" : ""}; ${e.auto_deploy ? "deploys each one on its own once its release build passes" : "deploys one when someone does"}.`;
    case "promote":
      return `Promotes what is live on ${e.promote_from}${e.auto_deploy ? ", on its own as it goes live there" : ", when someone does"}.`;
  }
  return e.auto_deploy ? "Deploys each merge to the default branch." : "";
}

// startedBy says who or what started deploy d: "by ana", "by Claude for
// ana", "after a merge", "for release 1.4.0".
export function startedBy(d) {
  switch (d.trigger) {
    case "agent": return d.by_name ? `by Claude for ${d.by_name}` : "by Claude";
    case "release": return `for release ${d.trigger_ref || ""}`.trim() + (d.by_name ? `, tagged by ${d.by_name}` : "");
    case "merge": return "after a merge";
  }
  return [d.by_name ? `by ${d.by_name}` : "", TRIGGER[d.trigger] || ""].filter(Boolean).join(" ");
}
const CHECK = { health: "Health check", verify: "Verify command", soak: "Soak" };

export const dp = {
  project: null, // the project the deploys are of
  pane: "",      // projectKey of the project whose pipeline shows them, "" while none does
  envs: [],      // its environments, as GET /environments has them
  list: [],      // its deploys, newest first, without their logs
  loaded: false,
  get open() { return state.deployOpen || null; }, // in state: nav.js may close it before this module has run
  set open(v) { state.deployOpen = v; },
  detail: null,  // the open deploy, with its log
  build: null,   // { id, build }: the release build the open deploy waits for
  error: "",
};

const prefix = () => dp.project?.prefix || "";

// commitLabel is how a deploy's commit reads: "v1.4.0 (a1b2c3d)" when it
// has a release tag, else just the short commit.
export const commitLabel = (d) => {
  const c = shortSHA(d.commit || d.ref);
  return d.tag ? (c && d.tag !== c ? `${d.tag} (${c})` : d.tag) : c;
};

// loadDeploys reads project p's environments and deploys (the open
// project's by default). Reads overlap (each deploy.updated refreshes
// History, which reads them again): an answer older than one already taken
// is dropped, and the deploy.updated events seen while a read was on its
// way are replayed over its answer. While the pipeline shows a project,
// only its are taken.
let deploysSeq = 0, deploysTaken = 0;
// wanted says the deploys of p are the ones to keep now.
const wanted = (p) => projectKey(p) === (dp.pane || projectKey(state.project));
export async function loadDeploys(p = state.project) {
  if (!p || !wanted(p)) return;
  const seq = ++deploysSeq;
  const { data: [envs, list], seen } = await latest(() => Promise.all([
    readEnvs(p),
    api("GET", `/api/projects/${p.id}/deploys`, null, p.prefix || ""),
  ]));
  if (!wanted(p) || seq < deploysTaken) return;
  deploysTaken = seq;
  if (projectKey(dp.project) !== projectKey(p)) closeDeploy();
  takeEnvs(p, envs);
  dp.list = list || [];
  for (const { ev, m } of seen) {
    if (ev.type === "deploy.updated" && ev.data?.id && eventFor(p, ev, m)) putDeploy(ev.data);
  }
  dp.loaded = true;
  renderDeploys();
  if (dp.open && !dp.list.some((d) => d.id === dp.open)) closeDeploy();
}

// refreshDeploys reads the environments and deploys again when the
// pipeline shows them: Project settings → Deploy changed the environments.
export function refreshDeploys() {
  if (dp.pane && dp.project) loadDeploys(dp.project).catch(() => {});
}

// deploysPane says the pipeline shows project p's environments and deploys
// (null: its pane closed): they are read, and kept while it shows them.
export function deploysPane(p) {
  const key = p ? projectKey(p) : "";
  if (!p) { closeDeploy(); dp.pane = ""; return; }
  const same = dp.pane === key;
  dp.pane = key;
  if (projectKey(dp.project) !== key) {
    closeDeploy();
    dp.project = p;
    dp.envs = [];
    dp.list = [];
    dp.loaded = false;
  }
  renderDeploys();
  if (!same || !dp.loaded) return loadDeploys(p);
}

// resetDeploys forgets the deploys read (another project opened), unless
// the pipeline shows them.
export function resetDeploys() {
  if (dp.pane) return;
  closeDeploy();
  dp.project = state.project;
  dp.envs = [];
  dp.list = [];
  dp.loaded = false;
  renderDeploys();
}

// The cards and Deploy… share the environments (dp.envs): a read already
// on its way is waited for, not made again. fresh reads them again
// whatever is on its way: after a change (a deploy approved, one stopped).
let envsRead = null; // { key, promise } while a read is on its way
function readEnvs(p, { fresh = false } = {}) {
  const key = projectKey(p);
  if (fresh || envsRead?.key !== key) {
    const promise = api("GET", `/api/projects/${p.id}/environments`, null, p.prefix || "").then((envs) => envs || []);
    envsRead = { key, promise };
    promise.finally(() => { if (envsRead?.promise === promise) envsRead = null; }).catch(() => {});
  }
  return envsRead.promise;
}

function takeEnvs(p, envs) {
  dp.project = p;
  dp.envs = envs;
}

// ------------------------------------------------------------------ the section
export function renderDeploys() {
  const p = dp.project;
  const none = !p || (dp.loaded && !dp.envs.length);
  $("#deploy-empty").hidden = !none;
  $("#deploy-empty-title").textContent = "No environments yet";
  fill($("#deploy-empty-text"), p ? ["An environment is a place the project is deployed to, such as production or staging, with the script that deploys it. Add one in ",
    h("button", { type: "button", class: "link inline", onclick: () => openDeploySettings() }, "Project settings → Deploy"), "."] : "");
  $("#deploy-settings").hidden = !p;
  renderChain();
  renderEnvCards();
  renderList();
}

// chainSource says where a chain's order comes from: the source of each
// environment after the first (Promote from …).
function chainSource(chain) {
  const promoting = chain.slice(1).map((e) => e.name);
  const settings = h("button", { type: "button", class: "link inline", onclick: () => openDeploySettings() }, "Project settings → Deploy");
  return h("p", { class: "hint env-chain-hint" }, "Promote sends a release to the next one. Set by ", h("strong", {}, "Source: Promote"),
    ` (on ${promoting.join(", ")}), in `, settings, ".");
}

// renderChain shows the environments in the order Promote follows, with
// the version live on each (above the cards).
function renderChain() {
  const box = $("#env-chain");
  const chains = envChains(dp.envs);
  box.hidden = !chains.length;
  fill(box, chains.map((chain) => h("div", { class: "env-chain-row" },
    h("ol", { class: "env-chain-steps", "aria-label": `Promote order: ${chain.map((e) => e.name).join(" then ")}` },
      ...chain.map((e) => h("li", { title: e.live ? `Live on ${e.name}: ${commitLabel(e.live)}` : `Nothing live on ${e.name}` },
      h("span", { class: "env-chain-name" }, e.name), " ",
      e.live ? h("code", {}, e.live.tag || e.live.version || shortSHA(e.live.commit)) : h("span", { class: "hint" }, "none")))),
    chainSource(chain))));
}

// openDeploySettings opens Project settings → Deploy of the deploys'
// project: over the pipeline when it is the open project, else that
// project's own pipeline opens with it.
function openDeploySettings() {
  const p = dp.project;
  if (!p) return;
  if (!state.all && projectKey(state.project) === projectKey(p)) {
    openSettings();
    $('#settings-sheet .rail-item[data-rail="deploy"]')?.click();
    return;
  }
  go(href({ view: "releases", relOne: true, relOpen: p.id, sheet: "settings", section: "deploy" }, p)).catch(fail);
}

// An environment's card: what is live, what is on its way, Deploy… (when
// the caller's role allows it and nothing blocks it: the one place to
// deploy, a promotion too), what a deploy needs, and the deploys waiting
// for an approval or their release build.
function envCard(e) {
  const live = e.live, active = e.active, pol = e.policy || {};
  const blocked = pol.blocked || [];
  const deployTitle = !pol.can_deploy ? `Only ${ROLE_WORD[e.deploy_role] || "some roles"} may deploy to ${e.name}`
    : pol.frozen ? sentence(pol.frozen)
    : `${e.source === "promote" ? `Promote what is live on ${e.promote_from} to` : `Pick what to deploy to`} ${e.name}${needsApproval(e) ? " (once approved)" : ""}`;
  const ahead = Object.entries(e.ahead || {}).map(([other, n]) => `${plural(n, "commit")} ahead of ${other}`);
  const url = live?.url || e.url;
  return h("li", { class: `env-card${active ? " busy" : ""}`, "data-env": e.name },
    h("div", { class: "env-head" },
      h("h3", { class: "env-name" }, e.name),
      url ? h("a", { class: "env-url", href: webURL(url) || null, target: "_blank", rel: "noopener" }, url.replace(/^https?:\/\//, "")) : null,
      ib({ type: "button", class: "btn small primary env-deploy", title: deployTitle, disabled: !pol.can_deploy || pol.frozen ? true : null,
        onclick: attempt(() => pickDeploy(e)) }, "rocket", "Deploy…")),
    live
      ? h("button", { type: "button", class: "env-live", onclick: () => openDeploy(live.id).catch(fail), title: "Open the deploy that is live" },
        h("span", { class: "status d-live" }, "Live"),
        h("code", {}, commitLabel(live)),
        h("span", { class: "env-subject" }, live.subject || ""),
        h("span", { class: "env-since", title: dateTimeText(liveSince(live)) }, `since ${agoText(liveSince(live))}`))
      : h("p", { class: "hint" }, "Nothing deployed here yet."),
    live?.version ? h("p", { class: "env-line" }, "Version ", h("code", {}, live.version)) : null,
    ahead.length ? h("p", { class: "env-line" }, `${e.name} is ${ahead.join(", ")}.`) : null,
    active ? h("button", { type: "button", class: "env-line env-active", onclick: () => openDeploy(active.id).catch(fail) },
      h("span", { class: "act-spin", "aria-hidden": "true" }), `${DEPLOY_STATUS[active.status]} ${shortSHA(active.commit)}…`) : null,
    e.queued ? h("p", { class: "env-line hint" }, `${plural(e.queued, "deploy")} queued`) : null,
    ...dp.list.filter((d) => d.environment === e.name && d.status === "waiting_build").map((d) => h("p", { class: "env-line" },
      h("button", { type: "button", class: "link", onclick: () => openDeploy(d.id).catch(fail) }, statusTag(d)),
      " ", h("span", { class: "hint" }, `${d.tag || shortSHA(d.ref)} deploys once its release build passes`),
      pol.can_deploy_anyway ? [" ", deployAnywayButton(d)] : null)),
    envSourceLine(e) ? h("p", { class: "env-line hint" }, envSourceLine(e)) : null,
    pol.awaiting?.length ? h("ul", { class: "env-line env-awaiting", "aria-label": `Deploys to ${e.name} awaiting approval` }, ...pol.awaiting.map((d) => h("li", {},
      h("button", { type: "button", class: "link", onclick: () => openDeploy(d.id).catch(fail) }, statusTag(d)),
      h("code", {}, shortSHA(d.ref || d.commit) || "tip"),
      h("span", { class: "env-subject hint" }, startedBy(d)),
      ...approveButtons(d, pol)))) : null,
    pol.frozen ? h("p", { class: "env-line warn" }, sentence(pol.frozen)) : null,
    blocked.filter((b) => b !== pol.frozen).map((b) => h("p", { class: "env-line hint" }, sentence(b))),
    pol.needs?.length ? h("p", { class: "env-line hint" }, `Deploys need ${pol.needs.join(", ")}.`) : null,
    e.rollback ? h("div", { class: "env-line env-rollback" },
      rollbackButton(e.name, e.rollback.of, e.rollback.to)) : null,
    e.runners?.length ? h("p", { class: "env-line hint" }, "Runs on ", e.runners.map((r) => `${r.name}${r.online ? "" : " (offline)"}`).join(", ")) : null,
    e.warning ? h("p", { class: "env-line hint warn" }, e.warning) : null);
}

// The cards are rebuilt only where their environment changed: a card that
// keeps its node keeps its focus, and a button busy() disabled stays so.
// A rebuilt card gets back the focus it had, by the focused control's place.
const cardKey = (e) => JSON.stringify([e, dp.list.filter((d) => d.environment === e.name && d.status === "waiting_build")]);
function renderEnvCards() {
  const list = $("#env-cards");
  const had = document.activeElement?.closest?.("#env-cards li.env-card");
  const at = had ? $$("button, a", had).indexOf(document.activeElement) : -1;
  const old = new Map($$(":scope > li.env-card", list).map((li) => [li.dataset.env, li]));
  dp.envs.forEach((e, i) => {
    const key = cardKey(e);
    let li = old.get(e.name);
    if (!li || li.cardKey !== key) {
      const fresh = envCard(e);
      fresh.cardKey = key;
      if (li) li.replaceWith(fresh);
      li = fresh;
      if (had && had.dataset.env === e.name && at >= 0) $$("button, a", li)[at]?.focus({ preventScroll: true });
    }
    old.delete(e.name);
    if (list.children[i] !== li) list.insertBefore(li, list.children[i] || null);
  });
  for (const li of old.values()) li.remove();
}

const liveSince = (d) => (d.phases || []).find((ph) => ph.status === "live")?.at || d.finished_at || d.created_at;

// How long a deploy took (or has taken), e.g. "1m 20s" or "2h 03m".
function took(d) {
  if (!d.started_at) return "";
  const end = d.finished_at ? new Date(d.finished_at) : new Date();
  return duration(end - new Date(d.started_at));
}

const statusTag = (d) => h("span", { class: `status d-${d.status}` },
  ACTIVE.includes(d.status) ? h("span", { class: "act-spin", "aria-hidden": "true" }) : null,
  DEPLOY_STATUS[d.status] || d.status);

function renderList() {
  const list = $("#deploy-list");
  const focused = document.activeElement?.closest?.("#deploy-list li")?.dataset.id;
  $("#deploy-list-head").hidden = !dp.list.length;
  list.replaceChildren(...dp.list.map((d) => h("li", { class: `deploy${d.id === dp.open ? " selected" : ""}`, "data-id": d.id },
    h("button", { type: "button", class: "deploy-open", "aria-controls": "deploy-detail", "aria-current": d.id === dp.open ? "true" : null, onclick: () => openDeploy(d.id).catch(fail) },
      h("span", { class: "deploy-row" }, statusTag(d), h("span", { class: "deploy-env" }, d.environment),
        d.commit ? h("code", {}, commitLabel(d)) : h("span", { class: "hint" }, d.ref ? commitLabel(d) : "tip"),
        h("span", { class: "deploy-subject" }, d.subject || "")),
      h("span", { class: "deploy-sub" },
        h("time", { datetime: d.created_at, title: dateTimeText(d.created_at) }, cap(agoText(d.created_at))),
        startedBy(d) ? h("span", {}, startedBy(d)) : null,
        d.runner ? h("span", {}, `on ${d.runner}`) : null,
        took(d) ? h("span", {}, took(d)) : null,
        d.shipped?.length ? h("span", {}, plural(d.shipped.filter((x) => x.kind === "task").length, "task")) : null)))));
  if (focused) $(`#deploy-list li[data-id="${focused}"] .deploy-open`)?.focus({ preventScroll: true });
}

// rollbackButton offers "Roll back to <commit>": a rollback of deploy of
// (live, or deployed and failed) to the last good deploy before it.
function rollbackButton(env, of, to) {
  return ib({ type: "button", class: "btn small", "data-act": "rollback", title: `Deploy ${shortSHA(to.commit)}${to.subject ? ` (${to.subject})` : ""} to ${env} again, with DASH_ROLLBACK=1`,
    onclick: attempt((ev) => busy(ev.currentTarget, () => rollBack(env, of, to))) }, "undo", `Roll back to ${shortSHA(to.commit)}`);
}

async function rollBack(env, of, to) {
  if (!await ask({ title: `Roll ${env} back to ${shortSHA(to.commit)}?`,
    body: `${to.subject ? `“${to.subject}”, ` : ""}live ${agoText(liveSince(to))}, is deployed again${to.artifact ? ` (artifact ${to.artifact})` : ""}, ahead of any queued deploys. Its script gets DASH_ROLLBACK=1.`,
    ok: "Roll back" })) return;
  const d = await api("POST", `/api/deploys/${of}/rollback`, null, prefix());
  mergeDeploy(d);
  toast(`Rollback of ${env} to ${shortSHA(to.commit)} queued`, { action: { label: "Open", run: () => openDeploy(d.id).catch(fail) } });
}

// postDeploy is every deploy started by hand (Deploy… on a card, Deploy
// anyway on a waiting deploy): POST …/deploys with body. The server looks
// at the release build of what it deploys: one that still runs makes the
// deploy wait for it (waiting_build); one that failed is refused (code
// "release_build") unless an admin deploys it anyway. anyway is whether
// the caller may (policy.can_deploy_anyway): they are asked, and it is sent
// again with "anyway". It returns the deploy, or null when they chose not
// to deploy.
async function postDeploy(project, body, { anyway = false } = {}) {
  try {
    return await api("POST", `/api/projects/${project.id}/deploys`, body, project.prefix || "");
  } catch (err) {
    if (err.status !== 409 || err.data?.code !== "release_build" || body.anyway || !anyway) throw err;
    if (!await askAnyway(err.data.tag, err.data.build, body.environment)) return null;
    return api("POST", `/api/projects/${project.id}/deploys`, { ...body, anyway: true }, project.prefix || "");
  }
}

// tagDistance says how far release tag t is from what env runs (live: its
// commit): "4 commits ahead of production", "2 commits behind", "same".
export function tagDistance(t, env, live) {
  if (!live) return `nothing is live on ${env} yet`;
  if (!t.compared) return "";
  if (t.commit === live) return `live on ${env} now`;
  if (!t.ahead && !t.behind) return `same as ${env}`;
  if (!t.behind) return `${plural(t.ahead, "commit")} ahead of ${env}`;
  if (!t.ahead) return `${plural(t.behind, "commit")} behind ${env}`;
  return `${plural(t.ahead, "commit")} ahead of and ${t.behind} behind ${env}`;
}

// A release tag's build, as Deploy's picker shows it (GET …/candidates
// gives each tag one; GET …/ci/releases the raw builds, read again while
// one builds).
const BUILD_LABEL = { building: "Building", passed: "Build passed", failed: "Build failed", unknown: "No build found" };
const BUILD_TITLE = {
  building: "Its release workflows are still running: open the runs",
  passed: "Its release workflows passed: open the runs",
  failed: "Its release workflows failed: open the runs",
  unknown: "Dash found no GitHub Actions runs of this tag",
};
const RAW_BUILD = { building: "building", published: "passed", failed: "failed" };

// buildFromRelease is tag build b (GET …/ci/releases) of a tag on commit,
// as …/candidates would say it; was is what was shown before.
export function buildFromRelease(b, commit, was = null) {
  if (!b || (commit && b.sha && b.sha !== commit)) return { state: "unknown" };
  const state = RAW_BUILD[b.state] || "unknown";
  if (state === "unknown") return { state };
  const runs = b.runs || [];
  return { state, runs, url: runs.length === 1 ? runs[0].url : was?.url || runs[0]?.url || "" };
}

// buildBadge shows build (state, url), linked to its runs when it has them.
export function buildBadge(build) {
  const state = build?.state || "unknown";
  const props = { class: `status tag-build b-${state}`, title: BUILD_TITLE[state] || "", "data-build": state };
  return webURL(build?.url)
    ? h("a", { ...props, href: build.url, target: "_blank", rel: "noopener" }, BUILD_LABEL[state] || state)
    : h("span", props, BUILD_LABEL[state] || state);
}

// askAnyway asks an admin whether to deploy tag to env though its release
// build (state, url) failed, with a link to its runs: the server learned
// of it after the picker showed. True: deploy it anyway.
async function askAnyway(tag, build, env) {
  const what = tag || "this release";
  const failedRuns = (build?.runs || []).filter((r) => ["failure", "timed_out", "startup_failure"].includes(r.conclusion)).map((r) => r.workflow);
  const body = h("div", { class: "build-ask" },
    h("p", {}, "Release build ", buildBadge(build)),
    h("p", {}, `The release workflows of ${what}${failedRuns.length ? ` (${failedRuns.join(", ")})` : ""} failed on GitHub Actions, so what it publishes (an image, a package) may be missing or broken. Deploy it to ${env} only if you mean to.`),
    webURL(build?.url) ? h("p", {}, h("a", { href: build.url, target: "_blank", rel: "noopener", class: "build-ask-runs" }, ico("external"), " Open the build on GitHub Actions")) : null);
  const footer = [h("button", { class: "btn", value: "cancel", formnovalidate: true }, "Don't deploy"),
    ib({ class: "btn danger", value: "anyway" }, "alert", "Deploy anyway")];
  const { dialog, closed } = openSheet({ title: `The release build of ${what} failed`, cls: "build-ask-sheet", body: [body], footer });
  $("footer button[value=cancel]", dialog)?.focus();
  return (await closed) === "anyway";
}

// SOURCE_HEAD says, at the top of Deploy's picker, what the environment
// takes (its source, as GET …/candidates has it).
function sourceHead(res, branch) {
  switch (res.source) {
    case "releases": return `Release tags${res.include_prereleases ? ", pre-releases too" : " (final releases only)"}, newest first.`;
    case "promote": return `What is live on ${res.promote_from}.`;
  }
  return `Commits on origin/${branch}, newest first.`;
}

// pickDeploy is Deploy… on environment e's card: the one place to deploy.
// It lists what e's source allows (GET …/environments/{env}/candidates):
// commits on the default branch (source main), release tags (releases), or
// what is live on the environment before it (promote). A release whose
// build still runs deploys once it passes, as Waiting for build; an admin
// may deploy it anyway instead, and only an admin may deploy one whose
// build failed. want (a tag, a commit, or "@promote") is chosen to begin
// with, when listed. project is e's (the pipeline's by default).
export async function pickDeploy(e, { want = "", project = dp.project } = {}) {
  const p = project;
  const pol = e.policy || {};
  const body = h("div", { class: "tag-pick" }, h("p", { class: "hint" }, "Reading what it can deploy…"));
  const ok = ib({ class: "btn primary release-push", value: "ok", disabled: true }, "rocket", "Deploy");
  const { dialog, closed } = openSheet({ title: `Deploy to ${e.name}`, body: [body], footer: ok });
  let res;
  try {
    res = await api("GET", `/api/projects/${p.id}/environments/${encodeURIComponent(e.name)}/candidates`, null, p.prefix || "");
  } catch (err) {
    fill(body, h("p", { class: "err-text" }, err.message));
    return;
  }
  const list = res.candidates || [];
  if (!list.length) {
    fill(body, nothingToDeploy(p, res, dialog));
    return;
  }
  const anyway = !!pol.can_deploy_anyway;
  const promote = res.source === "promote";
  const what = (c) => c.tag || shortSHA(c.commit);
  const rows = list.map((c, i) => candidateRow(c, i, { res, e, pol, anyway }));
  const now = anyway ? h("label", { class: "toggle tag-pick-now", hidden: true }, h("input", { type: "checkbox", name: "now" }),
    h("span", {}, "Deploy anyway ", h("em", {}, "now, without waiting for its release build (admins)"))) : null;
  const note = h("p", { class: "hint", hidden: true });
  fill(body,
    h("p", { class: "hint" }, sourceHead(res, p.default_branch || "main")),
    h("fieldset", { class: "field choice tag-pick-list" }, h("legend", { class: "sr-only" }, promote ? "Promote" : res.source === "releases" ? "Release tags" : "Commits"), ...rows),
    now,
    needsApproval(e) ? h("p", { class: "hint" }, "It waits for an approval before it runs.") : null,
    note);
  const radios = () => $$('input[name="pick"]', body);
  const at = (r) => list[+r.value];
  (radios().find((r) => want && !r.disabled && (want === "@promote" ? promote : at(r).tag === want || at(r).commit.startsWith(want))) ||
    radios().find((r) => !r.disabled) || {}).checked = true;

  const picked = () => { const r = radios().find((x) => x.checked); return r ? at(r) : null; };
  function sync() {
    const c = picked();
    const choice = c ? candidateChoice(c, { anyway }) : null;
    if (now) now.hidden = !choice?.waits;
    const skip = !!(now && !now.hidden && $("input", now).checked);
    ok.disabled = !c || choice.disabled;
    setLabel(ok, choice?.anyway || skip ? "alert" : promote ? "push" : "rocket", c ? deployButtonText(what(c), e.name, choice, { promote, now: skip }) : "Deploy");
    ok.classList.toggle("danger", !!(choice?.anyway || skip));
    ok.classList.toggle("primary", !(choice?.anyway || skip));
    const text = !c ? ""
      : promote ? `What is live on ${res.promote_from} is deployed as it is: ${c.promote?.artifact ? `its artifact ${c.promote.artifact}` : "the same commit"}.`
      : choice.waits && !skip ? `It shows as Waiting for build on ${e.name}'s card, and deploys once the build passes (not if it fails).`
      : choice.anyway ? "Its release build failed: what it publishes may be missing or broken." : "";
    note.hidden = !text;
    note.textContent = text;
  }
  body.addEventListener("change", (ev) => { if (ev.target.name === "pick" || ev.target.name === "now") sync(); });
  sync();
  $('input[name="pick"]:checked', body)?.focus();
  // A build that changes while the picker is open redraws its row (its
  // badge, its note, whether it can be picked), and the button.
  followBuilds(p, list.filter((c) => c.tag), dialog, (changed) => {
    for (const c of changed) {
      const i = list.indexOf(c), old = rows[i];
      const was = $("input", old).checked;
      rows[i] = candidateRow(c, i, { res, e, pol, anyway });
      $("input", rows[i]).checked = was && !$("input", rows[i]).disabled;
      old.replaceWith(rows[i]);
    }
    sync();
  });

  if ((await closed) !== "ok") return;
  const c = picked();
  if (!c) return;
  const choice = candidateChoice(c, { anyway });
  const skip = !!(now && !now.hidden && $("input", now).checked);
  const req = promote ? { environment: e.name, promote_from: res.promote_from }
    : { environment: e.name, commit: c.commit, ...(choice.anyway || skip ? { anyway: true } : {}) };
  const d = await postDeploy(p, req, { anyway });
  if (!d) return;
  const label = `${promote ? "Promotion" : "Deploy"} of ${c.tag ? `${c.tag} (${shortSHA(c.commit)})` : shortSHA(c.commit)} to ${e.name}`;
  if (dp.project?.id === p.id) queued(d, label);
  else toast("", { tone: "ok", head: `${label} ${QUEUED_WORD[d.status] || "queued"}` });
}

// candidateRow is candidate c (the i-th, newest first) in Deploy's picker
// of e: its tag or commit, its release build, and how it stands against
// what e runs (res.live), or why it can't be picked.
function candidateRow(c, i, { res, e, pol, anyway }) {
  const choice = candidateChoice(c, { anyway });
  const blocked = res.source === "promote" && pol.promote?.blocked?.length ? pol.promote.blocked.join("; ") : "";
  const sub = [
    i === 0 && res.source !== "promote" ? "newest" : "",
    res.source === "promote" ? `live on ${res.promote_from}${c.promote ? ` ${agoText(liveSince(c.promote))}` : ""}` : "",
    !c.live && res.source !== "promote" ? tagDistance(c, e.name, res.live) : "",
    choice.note,
    blocked ? `unavailable: ${blocked}` : "",
  ].filter(Boolean).join(" · ");
  const head = res.source === "promote"
    ? [h("strong", {}, `Promote ${c.tag || shortSHA(c.commit)} from ${res.promote_from}`), c.tag ? [" ", h("code", { class: "hint" }, shortSHA(c.commit))] : null]
    : res.source === "releases"
    ? [c.tag, " ", h("code", { class: "hint" }, shortSHA(c.commit))]
    : [h("code", {}, shortSHA(c.commit)), c.tag ? [" ", h("strong", {}, c.tag)] : null, c.subject ? [" ", h("span", { class: "tag-pick-subject" }, c.subject)] : null];
  return h("label", { class: `radio tag-pick-row${res.source === "promote" ? " tag-pick-promote" : ""}`, "data-tag": c.tag || null, "data-commit": c.commit },
    h("input", { type: "radio", name: "pick", value: String(i), disabled: choice.disabled || blocked ? true : null }),
    h("span", {}, ...head, c.tag && res.source !== "promote" ? buildBadge(c.build) : null, sub ? h("em", {}, cap(sub)) : null));
}

// nothingToDeploy is what Deploy's picker says when e's source offers
// nothing (res: GET …/candidates): no release tag yet (with Tag release…,
// the pipeline's Release section), nothing live to promote, or no commits.
function nothingToDeploy(p, res, dialog) {
  const branch = p.default_branch || "main";
  if (res.source === "promote") {
    return h("p", {}, `Nothing is live on ${res.promote_from} yet. Deploy there first, then promote it here.`);
  }
  if (res.source !== "releases") return h("p", {}, `Dash found no commits on origin/${branch}. Push some first.`);
  return [
    h("p", {}, `${p.name} has no release tags this environment takes yet${res.format ? ` (tag format ${res.format})` : ""}. Tag one first.`),
    h("p", {}, ib({ type: "button", class: "btn small", onclick: () => {
      dialog.close();
      openRelease({ sha: "", short: branch, subject: `the tip of origin/${branch}` }, { project: p }).catch(fail);
    } }, "tag", "Tag release…")),
  ];
}

// followBuilds reads the release builds again every few seconds while the
// picker is open and one of its candidates builds, updates the candidates'
// builds and tells onChange which changed.
export const BUILD_POLL = { ms: 10000 };
function followBuilds(p, tagged, dialog, onChange) {
  let timer = 0;
  const building = () => tagged.some((c) => c.build?.state === "building");
  const next = () => { if (dialog.open && building()) timer = setTimeout(poll, BUILD_POLL.ms); };
  async function poll() {
    let list;
    try {
      list = await api("GET", `/api/projects/${p.id}/ci/releases?limit=100`, null, p.prefix || "");
    } catch {
      return next();
    }
    if (!dialog.open) return;
    const byTag = new Map((list || []).map((b) => [b.tag, b]));
    const changed = [];
    for (const c of tagged) {
      if (c.build?.state !== "building") continue;
      const was = JSON.stringify(c.build);
      c.build = buildFromRelease(byTag.get(c.tag), c.commit, c.build);
      if (JSON.stringify(c.build) !== was) changed.push(c);
    }
    if (changed.length) onChange(changed);
    next();
  }
  dialog.addEventListener("close", () => clearTimeout(timer), { once: true });
  next();
}

// QUEUED_WORD says where a deploy just started stands, by its status.
const QUEUED_WORD = { queued: "queued", awaiting_approval: "awaits approval", waiting_build: "waits for its release build" };
function queued(d, what) {
  mergeDeploy(d);
  const text = d.status === "awaiting_approval" ? `It needs an approval from ${ROLE_WORD[d.needs_approval] ? `one of the ${ROLE_WORD[d.needs_approval]}` : "someone"} before it runs.`
    : d.status === "waiting_build" ? `It deploys once the release build of ${d.tag || "its tag"} passes, and not if it fails.` : "";
  toast(text, { head: `${what} ${QUEUED_WORD[d.status] || "queued"}`, action: { label: "Open", run: () => openDeploy(d.id).catch(fail) } });
}

// deployIn opens Deploy… on project p's environment env, with want (a tag,
// or "@promote") chosen to begin with: the Releases row's next step, once
// its pipeline is open.
export async function deployIn(p, env, { want = "" } = {}) {
  const envs = await readEnvs(p, { fresh: true });
  const e = envs.find((x) => x.name === env);
  if (!e) throw new Error(`${p.name} has no environment ${env}.`);
  return pickDeploy(e, { want, project: p });
}

// approveButtons are Approve and Reject for deploy d awaiting approval,
// when the caller's role may approve deploys to its environment (pol: its
// policy, as GET /environments has it). Needs you shows them too, for a
// deploy of any project: prefix is that project's (its computer's), and
// onDecided(deploy) is told once one is decided.
export function approveButtons(d, pol, { prefix: pre = prefix(), onDecided = null } = {}) {
  if (d.status !== "awaiting_approval" || !pol?.can_approve) return [];
  const run = (approve) => attempt((ev) => busy(ev.currentTarget, () => decide(d, approve, { prefix: pre, onDecided })));
  return [
    ib({ type: "button", class: "btn small primary", "data-act": "approve", title: "Queue it: it runs when its turn comes", onclick: run(true) }, "check", "Approve"),
    ib({ type: "button", class: "btn small danger", "data-act": "reject", title: "Refuse it: it doesn't run", onclick: run(false) }, "x", "Reject"),
  ];
}

// decide approves (or rejects) deploy d, once asked; the server checks the
// approver's role, their own deploy, and freezes and requirements.
export async function decide(d, approve, { prefix: pre = prefix(), onDecided = null } = {}) {
  let body = null;
  if (approve) {
    const what = commitLabel(d) || "the tip";
    if (!await ask({ title: `Approve the deploy of ${what} to ${d.environment}?`, body: `${d.subject ? `“${d.subject}”, ` : ""}${startedBy(d) ? `started ${startedBy(d)}, ` : ""}is queued and deploys when its turn comes.`, ok: "Approve" })) return;
  } else {
    const note = await ask({ title: `Reject the deploy to ${d.environment}?`, body: "It won't run. Say why, if you like:", input: true, placeholder: "e.g. wait for the release notes", ok: "Reject", danger: true });
    if (note == null) return;
    body = { note };
  }
  const x = await api("POST", `/api/deploys/${d.id}/${approve ? "approve" : "reject"}`, body, pre);
  toast(approve ? `Deploy to ${d.environment} approved` : `Deploy to ${d.environment} rejected`);
  onDecided?.(x);
  // The pipeline shows it when it is of the project there.
  if (dp.project?.id !== x.project_id || (dp.project?.prefix || "") !== pre) return;
  mergeDeploy(x);
  loadEnvs().catch(() => {});
}

// ------------------------------------------------------------------ live updates
// deploy.updated carries the deploy without its log: the list takes it, the
// environments are read again, and the open deploy's log with it.
// Any project's events come here (events.js): only the deploys' project's
// are taken.
let detailTimer = 0;
const reloadEnvs = debounce(() => dp.pane && loadEnvs().catch(() => {}), 300);
export function onDeployEvent(ev, m) {
  const d = ev.data;
  if (!d?.id || !eventFor(dp.project, ev, m)) return;
  const was = dp.list.find((x) => x.id === d.id)?.status;
  if (was && was !== "failed" && d.status === "failed" && !d.cancelled) {
    toast(sentence(d.error || ""), { tone: "error", head: `${d.rollback ? "Rollback" : "Deploy"} to ${d.environment} failed`, action: { label: "Open", run: () => openDeploy(d.id).catch(fail) } });
  }
  mergeDeploy(d);
  if (projectKey(dp.project) === projectKey(state.project)) refreshGraph(); // History marks the commits deploys shipped (when it shows)
  reloadEnvs();
  // Another deploy to the same environment may change what the open one offers (Roll back).
  if (dp.open && (dp.open === d.id || dp.detail?.environment === d.environment)) {
    clearTimeout(detailTimer);
    const id = dp.open;
    detailTimer = setTimeout(() => loadDeploy(id).catch(() => {}), 200);
  }
}

function mergeDeploy(d) {
  putDeploy(d);
  renderList();
}

// putDeploy puts deploy d in the list, over what the list had of it.
function putDeploy(d) {
  const i = dp.list.findIndex((x) => x.id === d.id);
  if (i >= 0) dp.list[i] = { ...dp.list[i], ...d };
  else dp.list.unshift(d);
  // By time, not as strings: RFC 3339 times vary in fractional digits and offset.
  dp.list.sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at));
}

async function loadEnvs() {
  const p = dp.project;
  if (!p) return;
  const envs = await readEnvs(p, { fresh: true });
  if (projectKey(dp.project) !== projectKey(p)) return;
  takeEnvs(p, envs);
  renderDeploys();
}

// ------------------------------------------------------------------ the deploy pane
// Over the pipeline's pane: on a phone the pipeline is under it too.
const deployPane = detailPane({
  pane: () => $("#deploy-detail"),
  background: () => [...detailBackground(), $("#release-detail")],
  isOpen: () => !!dp.open,
  rowFor: (id) => $(`#deploy-list li[data-id="${id}"] .deploy-open`),
  onViewport: () => renderDeploy(),
});

export async function openDeploy(id) {
  const pane = $("#deploy-detail");
  if (dp.open === id && !pane.hidden) return;
  dp.open = id;
  dp.detail = dp.list.find((d) => d.id === id) || null;
  dp.error = "";
  deployPane.open();
  markSelected();
  renderDeploy();
  $("#dd-body").scrollTop = 0;
  changed("push");
  await loadDeploy(id);
}

// While the open deploy runs, its log is read again every few seconds.
let pollTimer = 0;
let loadSeq = 0; // only the latest load draws and schedules the next poll
async function loadDeploy(id) {
  clearTimeout(pollTimer);
  const seq = ++loadSeq;
  try {
    const d = await api("GET", `/api/deploys/${id}`, null, prefix());
    if (dp.open !== id || seq !== loadSeq) return;
    dp.detail = d;
    if (d.status === "waiting_build" && d.tag) {
      const b = await api("GET", `/api/projects/${d.project_id}/ci/releases?tag=${encodeURIComponent(d.tag)}`, null, prefix()).catch(() => null);
      if (dp.open !== id || seq !== loadSeq) return;
      dp.build = { id, build: buildFromRelease(b, d.ref) };
    }
    dp.error = "";
  } catch (e) {
    if (dp.open !== id || seq !== loadSeq) return;
    dp.error = e.message;
  }
  renderDeploy();
  const d = dp.detail;
  clearTimeout(pollTimer);
  if (d && (ACTIVE.includes(d.status) || d.status === "queued")) pollTimer = setTimeout(() => loadDeploy(id).catch(() => {}), 2000);
  else if (d?.status === "waiting_build") pollTimer = setTimeout(() => loadDeploy(id).catch(() => {}), BUILD_POLL.ms);
}

export function closeDeploy() {
  if (!dp.open) return;
  clearTimeout(pollTimer);
  clearTimeout(detailTimer);
  const id = dp.open;
  dp.open = dp.detail = null;
  changed("close");
  markSelected();
  deployPane.close(id);
}
$("#dd-close").addEventListener("click", closeDeploy);

function markSelected() {
  for (const li of $$("#deploy-list li")) {
    const on = li.dataset.id === dp.open;
    li.classList.toggle("selected", on);
    $(".deploy-open", li)?.toggleAttribute("aria-current", on);
    if (on) li.scrollIntoView({ block: "nearest" });
  }
}

function renderDeploy() {
  const d = dp.detail;
  if (!d || $("#deploy-detail").hidden) return;
  $("#dd-title").textContent = `${d.rollback ? "Rollback" : "Deploy"} to ${d.environment}`;
  fill($("#dd-meta"), statusTag(d),
    d.commit ? h("code", { title: d.commit }, commitLabel(d)) : null,
    h("span", { title: dateTimeText(d.created_at) }, `queued ${agoText(d.created_at)}`),
    startedBy(d) ? h("span", {}, startedBy(d)) : null);
  renderDeployActions(d);
  $("#dd-error").hidden = !(dp.error || d.error);
  $("#dd-error").textContent = sentence(dp.error || d.error || "");
  const prev = d.prev_deploy ? h("button", { type: "button", class: "link", onclick: () => openDeploy(d.prev_deploy).catch(fail) }, shortSHA(d.prev_commit)) : null;
  fill($("#dd-facts"), ...[
    d.commit || d.subject ? factRow("Commit", h("code", { title: d.commit || "" }, commitLabel(d)), " ", d.subject || "") : null,
    prev ? factRow("Replaces", prev, d.commits ? h("span", { class: "hint" }, ` · ${plural(d.commits, "commit")} since`) : null) : null,
    d.version ? factRow("Version", h("code", {}, d.version)) : null,
    d.artifact ? factRow("Artifact", h("code", {}, d.artifact)) : null,
    d.url ? factRow("URL", extLink(d.url, d.url)) : null,
    d.runner ? factRow("Ran on", d.runner) : null,
    d.exit_code != null ? factRow("Exit code", String(d.exit_code)) : null,
    d.promoted_from ? factRow("Promoted from", d.promoted_env || "", " ", openLink(d.promoted_from)) : null,
    d.status === "waiting_build" ? factRow("Release build", dp.build?.id === d.id ? buildBadge(dp.build.build) : h("span", { class: "hint" }, "…"),
      h("span", { class: "hint" }, " · it deploys once this passes")) : null,
    d.needs_approval && !d.approval ? factRow("Needs approval", `from ${ROLE_WORD[d.needs_approval] ? `one of the ${ROLE_WORD[d.needs_approval]}` : d.needs_approval}`) : null,
    d.approval ? factRow(d.approval.approved ? "Approved by" : "Rejected by", d.approval.by_name || "someone", " ",
      h("span", { class: "hint", title: dateTimeText(d.approval.at) }, agoText(d.approval.at)), d.approval.note ? ` · ${d.approval.note}` : "") : null,
    d.tests_passed ? factRow("Tests", "Passed on this commit") : null,
    d.rollback_of ? factRow("Rolls back", openLink(d.rollback_of)) : null,
    d.rolled_back_by ? factRow("Rolled back by", openLink(d.rolled_back_by)) : null,
    (d.trigger === "merge" || d.trigger === "agent") && d.trigger_ref && d.trigger_ref !== "chat"
      ? factRow(d.trigger === "merge" ? "Merged task" : "For task", h("button", { type: "button", class: "link", onclick: () => openDetail(d.trigger_ref).catch(fail) }, "Open the task")) : null,
    d.fix_task ? factRow("Fix", h("button", { type: "button", class: "link", onclick: () => openDetail(d.fix_task).catch(fail) }, `Fix failed deploy to ${d.environment}`)) : null,
  ].filter(Boolean).flat());
  renderPhases(d);
  renderChecks(d);
  renderShipped(d);
  const log = $("#dd-log");
  const text = d.log || (d.status === "queued" ? "Waiting for its turn…" : d.status === "awaiting_approval" ? "Waiting for an approval…"
    : d.status === "waiting_build" ? `Waiting for the release build of ${d.tag || "its tag"} to pass…`
    : ACTIVE.includes(d.status) ? "Starting…" : "No output.");
  followTail(log, text, { slack: 8 });
  renderEta(d);
}

// While it runs, the Log heading says how long it has left, from the median
// time the environment's earlier successful deploys took to go live.
function renderEta(d) {
  const el = $("#dd-eta");
  const e = estimate(d, dp.list, Date.now());
  el.hidden = !e;
  if (!e) return;
  el.textContent = `· ${etaText(e)}`;
  el.classList.toggle("over", e.over);
  el.title = `Elapsed ${took(d)}; deploys to ${d.environment} usually take ${duration(e.typical)} (median of the last ${plural(e.n, "successful deploy")})`;
}

// The phases: when it entered each status, and how long each took.
function renderPhases(d) {
  const ph = d.phases || [];
  $("#dd-phases").replaceChildren(...ph.map((p, i) => {
    const next = ph[i + 1];
    return h("li", { class: `deploy-phase d-${p.status}` },
      h("span", { class: "deploy-phase-name" }, DEPLOY_STATUS[p.status] || p.status),
      h("time", { datetime: p.at, title: dateTimeText(p.at) }, agoText(p.at)),
      next ? h("span", { class: "hint" }, duration(new Date(next.at) - new Date(p.at))) : null);
  }));
}

// A link that opens deploy id, by its commit when the list has it.
function openLink(id) {
  const x = dp.list.find((d) => d.id === id);
  return h("button", { type: "button", class: "link", onclick: () => openDeploy(id).catch(fail) }, x?.commit ? shortSHA(x.commit) : "Open");
}

// How its checks went (health check, verify command, soak), once deployed.
function renderChecks(d) {
  const items = d.checks || [];
  $("#dd-checks-wrap").hidden = !items.length;
  $("#dd-checks").replaceChildren(...items.map((c) => h("li", { class: `deploy-check ${c.ok ? "ok" : "bad"}` },
    h("span", { class: `status ${c.ok ? "d-live" : "d-failed"}` }, c.ok ? "Passed" : "Failed"),
    h("span", { class: "deploy-check-name" }, CHECK[c.name] || c.name),
    c.detail ? h("span", { class: "hint" }, c.detail) : null)));
}

// What it shipped: the tasks and cards the commits since the last deploy name.
function renderShipped(d) {
  const items = d.shipped || [];
  $("#dd-shipped-wrap").hidden = !items.length;
  $("#dd-shipped").replaceChildren(...items.map((x) => h("li", {},
    x.kind === "task"
      ? h("button", { type: "button", class: "link", onclick: () => openDetail(x.id).catch(fail) }, x.title || x.id)
      : h("span", {}, h("span", { class: "scope-tag" }, "Card"), " ", x.title || x.id))));
}

// The actions are rebuilt only when what they offer changes (not on each
// poll of a running deploy): a focused button keeps its focus, and one
// busy() disabled stays disabled. A rebuild focuses the same action again.
function renderDeployActions(d) {
  const btn = (act, icon, label, run, cls = "btn small", title = "") => ib({ type: "button", class: cls, title, "data-act": act, onclick: attempt((e) => busy(e.currentTarget, run)) }, icon, label);
  const running = ACTIVE.includes(d.status);
  const pol = dp.envs.find((e) => e.name === d.environment)?.policy;
  const el = $("#dd-actions");
  const key = JSON.stringify([d.id, d.status, d.environment, d.commit, d.tag, d.rollback_target, pol?.can_approve, pol?.can_deploy_anyway, projectKey(dp.project)]);
  if (el.actionsKey === key) return;
  el.actionsKey = key;
  const focused = el.contains(document.activeElement) ? document.activeElement.dataset.act : "";
  fill(el,
    ...approveButtons(d, pol),
    PENDING.includes(d.status) ? btn("cancel", "x", "Cancel", () => stopDeploy(d), "btn small danger", "Take it off the queue") : null,
    running ? btn("stop", "stop", "Stop", () => stopDeploy(d), "btn small danger", "Stop its script on the runner") : null,
    d.rollback_target ? rollbackButton(d.environment, d.id, d.rollback_target) : null,
    d.status === "waiting_build" && pol?.can_deploy_anyway ? deployAnywayButton(d) : null,
    btn("link", "link", "Copy link", () => copy(linkTo({ view: "releases", relOne: true, relOpen: dp.project.id, deploy: d.id }, dp.project), "Link copied"), "btn small", "Copy a link that opens this deploy"));
  if (focused) $(`[data-act="${focused}"]`, el)?.focus({ preventScroll: true });
}

// deployAnywayButton is an admin's Deploy anyway on deploy d, which waits
// for its release build: it is taken off, and deployed again at once.
function deployAnywayButton(d) {
  return ib({ type: "button", class: "btn small danger", "data-act": "anyway", title: `Deploy ${commitLabel(d)} to ${d.environment} now, without waiting for its release build (admins)`,
    onclick: attempt((ev) => busy(ev.currentTarget, () => deployAnyway(d))) }, "alert", "Deploy anyway");
}

async function deployAnyway(d) {
  const what = commitLabel(d) || "it";
  if (!await ask({ title: `Deploy ${what} to ${d.environment} without waiting?`,
    body: `Its release build hasn't passed yet, so what it publishes (an image, a package) may not be there. This deploy is cancelled, and a new one of ${what} goes ahead at once.`,
    ok: "Deploy anyway", danger: true })) return;
  await api("DELETE", `/api/deploys/${d.id}`, null, prefix());
  const x = await api("POST", `/api/projects/${dp.project.id}/deploys`, { environment: d.environment, commit: d.commit || d.ref, anyway: true }, prefix());
  queued(x, `Deploy of ${what} to ${d.environment}`);
  if (dp.open === d.id) openDeploy(x.id).catch(fail);
  loadEnvs().catch(() => {});
}

async function stopDeploy(d) {
  const queued = PENDING.includes(d.status);
  const waiting = { awaiting_approval: "awaits an approval", waiting_build: "waits for its release build" }[d.status];
  const what = commitLabel(d) || "the tip";
  const sure = !queued
    ? await ask({ title: `Stop the deploy to ${d.environment}?`, body: "Its script is stopped where it runs, part way through: the environment may be left half deployed.", ok: "Stop deploy", danger: true })
    : waiting ? await ask({ title: `Cancel the deploy of ${what} to ${d.environment}?`, body: `It ${waiting}; cancelled, it doesn't run.`, ok: "Cancel deploy", danger: true })
    : true;
  if (!sure) return;
  await api("DELETE", `/api/deploys/${d.id}`, null, prefix());
  toast(queued ? "Deploy cancelled" : "Stopping the deploy");
  if (dp.open === d.id) {
    await loadDeploy(d.id);
    if (dp.open === d.id && dp.detail?.id === d.id) mergeDeploy({ ...dp.detail, log: undefined });
  }
  loadEnvs().catch(() => {});
}

$("#deploy-settings").addEventListener("click", () => openDeploySettings());
