import { $, $$, dateTimeText, debounce, factRow, fill, followTail, h, ib, ico, plural, setLabel } from "./dom.js";
import { api } from "./api.js";
import { ask, attempt, busy, copy, fail, openSheet, toast } from "./dialogs.js";
import { detailPane } from "./detailpane.js";
import { state } from "./state.js";
import { eventFor, latest, projectKey } from "./events.js";
import { agoText } from "../time.js";
import { duration } from "./activity.js";
import { detailBackground, openDetail } from "./detail.js";
import { openSettings } from "./settings.js";
import { changed, href, linkTo } from "./routes.js";
import { go } from "./router.js";
import { openRelease } from "./releases.js";
import { releaseDeploysTo, releaseFields, releaseWarnings } from "./releaseform.js";
import { refreshGraph } from "./history.js";
import { estimate, etaText } from "../deployeta.js";
import { ROLE_WORD, acceptsUntagged, envBlocked, envChains } from "../deploypick.js";
import { popMenu } from "./popmenu.js";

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
const ENV_TRIGGER = { merge: "Deploys each merge to the default branch", release: "Deploys each release tag" };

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
  envsAt: 0,     // when they were read (Date.now()); 0 not yet, or changed since
  list: [],      // its deploys, newest first, without their logs
  loaded: false,
  get open() { return state.deployOpen || null; }, // in state: nav.js may close it before this module has run
  set open(v) { state.deployOpen = v; },
  detail: null,  // the open deploy, with its log
  build: null,   // { id, build }: the release build the open deploy waits for
  error: "",
};

const prefix = () => dp.project?.prefix || "";
const short = (sha) => (sha || "").slice(0, 7);

// commitLabel is how a deploy's commit reads: "v1.4.0 (a1b2c3d)" when it
// has a release tag, else just the short commit.
export const commitLabel = (d) => {
  const c = short(d.commit || d.ref);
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
  dp.envsAt = 0; // Deploy… on a build reads them again too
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
    dp.envsAt = 0;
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
  dp.envsAt = 0;
  dp.list = [];
  dp.loaded = false;
  renderDeploys();
}

// The cards and Deploy… on a build share the environments (dp.envs): a
// read already on its way is waited for, not made again, and Deploy…
// takes one made a moment ago as it is. fresh reads them again
// whatever is on its way: after a change (a deploy approved, one stopped).
const ENVS_FRESH_MS = 30000;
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
  dp.envsAt = Date.now();
}

// deployEnvs is project p's environments, read unless they were a moment
// ago (Deploy… on a build). Empty for a project that has none.
async function deployEnvs(p) {
  if (!p?.environments?.length) return [];
  if (projectKey(dp.project) === projectKey(p) && dp.envsAt && Date.now() - dp.envsAt < ENVS_FRESH_MS) return dp.envs;
  const envs = await readEnvs(p);
  if (!wanted(p)) return envs;
  if (projectKey(dp.project) !== projectKey(p)) {
    // The deploys read before are another project's.
    dp.list = [];
    dp.loaded = false;
  }
  takeEnvs(p, envs);
  renderDeploys();
  return envs;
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

// chainSource says where a chain's order comes from: Live on first (on the
// environments it names), the order in Project settings → Deploy, or both.
function chainSource(chain) {
  const steps = chain.slice(0, -1);
  const liveOn = steps.filter((e) => e.policy.promote_via === "live_on").map((e) => e.policy.promote_to);
  const settings = h("button", { type: "button", class: "link inline", onclick: () => openDeploySettings() }, "Project settings → Deploy");
  const parts = [];
  if (liveOn.length) parts.push(h("strong", {}, "Live on first"), ` (on ${liveOn.join(", ")})`);
  if (liveOn.length < steps.length) parts.push(liveOn.length ? " and the order in " : "the order in ", settings);
  else parts.push(", in ", settings);
  return h("p", { class: "hint env-chain-hint" }, "Promote sends a release to the next one. Set by ", ...parts, ".");
}

// renderChain shows the environments in the order Promote follows, with
// the version live on each (above the cards).
function renderChain() {
  const box = $("#env-chain");
  const chains = envChains(dp.envs);
  box.hidden = !chains.length;
  fill(box, chains.map((chain) => h("div", { class: "env-chain-row" },
    h("ol", { class: "env-chain-steps", "aria-label": `Promote order: ${chain.map((e) => e.name).join(" then ")}` },
      ...chain.map((e, i) => h("li", { title: e.live ? `Live on ${e.name}: ${commitLabel(e.live)}` : `Nothing live on ${e.name}`,
        "data-via": i ? chain[i - 1].policy.promote_via : null },
      h("span", { class: "env-chain-name" }, e.name), " ",
      e.live ? h("code", {}, e.live.tag || e.live.version || short(e.live.commit)) : h("span", { class: "hint" }, "none")))),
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

// An environment's card: what is live, what is on its way, Deploy and
// Promote (when the caller's role allows them and nothing blocks them), what
// a deploy needs, and the deploys waiting for an approval.
function envCard(e) {
  const live = e.live, active = e.active, pol = e.policy || {};
  const blocked = pol.blocked || [];
  const deployTitle = !pol.can_deploy ? `Only ${ROLE_WORD[e.deploy_role] || "some roles"} may deploy to ${e.name}`
    : pol.frozen ? pol.frozen
    : `Pick a release tag to deploy to ${e.name}${pol.needs?.some((n) => n.startsWith("approval")) ? " (once approved)" : ""}`;
  const promote = live && pol.promote_to ? ib({ type: "button", class: "btn small", disabled: pol.promote_blocked?.length ? true : null,
    title: pol.promote_blocked?.length ? pol.promote_blocked.join("; ") : `Deploy ${short(live.commit)}${live.artifact ? ` (artifact ${live.artifact})` : ""} to ${pol.promote_to}, with no build`,
    onclick: attempt((ev) => busy(ev.currentTarget, () => promoteTo(e.name, pol.promote_to, live))) }, "push", `Promote to ${pol.promote_to}`) : null;
  const ahead = Object.entries(e.ahead || {}).map(([other, n]) => `${plural(n, "commit")} ahead of ${other}`);
  const url = live?.url || e.url;
  return h("li", { class: `env-card${active ? " busy" : ""}`, "data-env": e.name },
    h("div", { class: "env-head" },
      h("h3", { class: "env-name" }, e.name),
      url ? h("a", { class: "env-url", href: url, target: "_blank", rel: "noopener" }, url.replace(/^https?:\/\//, "")) : null,
      ib({ type: "button", class: "btn small primary env-deploy", title: deployTitle, disabled: !pol.can_deploy || pol.frozen ? true : null,
        onclick: attempt(() => pickTag(e)) }, "rocket", "Deploy…")),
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
      h("span", { class: "act-spin", "aria-hidden": "true" }), `${DEPLOY_STATUS[active.status]} ${short(active.commit)}…`) : null,
    e.queued ? h("p", { class: "env-line hint" }, `${plural(e.queued, "deploy")} queued`) : null,
    ...dp.list.filter((d) => d.environment === e.name && d.status === "waiting_build").map((d) => h("p", { class: "env-line" },
      h("button", { type: "button", class: "link", onclick: () => openDeploy(d.id).catch(fail) }, statusTag(d)),
      " ", h("span", { class: "hint" }, `${d.tag || short(d.ref)} deploys once its release build passes`))),
    ENV_TRIGGER[e.trigger] ? h("p", { class: "env-line hint" }, `${ENV_TRIGGER[e.trigger]}.`) : null,
    // Settings that keep the trigger from deploying: the hub's words, as Project settings → Deploy shows them.
    ...(e.trigger_conflicts || []).map((c) => h("p", { class: "env-line hint warn env-conflict" }, c.message)),
    e.release_tags_only ? h("p", { class: "env-line hint" }, "Deploys release tags only.") : null,
    e.trigger === "release" && e.wait_for_build ? h("p", { class: "env-line hint" }, "Waits for the release build to pass before deploying a release tag.") : null,
    e.trigger === "release" && e.final_releases_only ? h("p", { class: "env-line hint" }, "Pre-release tags (1.4.1-rc.1) don't deploy here on their own; final releases do.") : null,
    pol.awaiting?.length ? h("ul", { class: "env-line env-awaiting", "aria-label": `Deploys to ${e.name} awaiting approval` }, ...pol.awaiting.map((d) => h("li", {},
      h("button", { type: "button", class: "link", onclick: () => openDeploy(d.id).catch(fail) }, statusTag(d)),
      h("code", {}, short(d.ref || d.commit) || "tip"),
      h("span", { class: "env-subject hint" }, startedBy(d)),
      ...approveButtons(d, pol)))) : null,
    promote ? h("div", { class: "env-line env-actions" }, promote) : null,
    pol.frozen ? h("p", { class: "env-line warn" }, pol.frozen) : null,
    blocked.filter((b) => b !== pol.frozen).map((b) => h("p", { class: "env-line hint" }, b)),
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
        h("time", { datetime: d.created_at, title: dateTimeText(d.created_at) }, agoText(d.created_at)),
        startedBy(d) ? h("span", {}, startedBy(d)) : null,
        d.runner ? h("span", {}, `on ${d.runner}`) : null,
        took(d) ? h("span", {}, took(d)) : null,
        d.shipped?.length ? h("span", {}, plural(d.shipped.filter((x) => x.kind === "task").length, "task")) : null)))));
  if (focused) $(`#deploy-list li[data-id="${focused}"] .deploy-open`)?.focus({ preventScroll: true });
}

// rollbackButton offers "Roll back to <commit>": a rollback of deploy of
// (live, or deployed and failed) to the last good deploy before it.
function rollbackButton(env, of, to) {
  return ib({ type: "button", class: "btn small", "data-act": "rollback", title: `Deploy ${short(to.commit)}${to.subject ? ` (${to.subject})` : ""} to ${env} again, with DASH_ROLLBACK=1`,
    onclick: attempt((ev) => busy(ev.currentTarget, () => rollBack(env, of, to))) }, "undo", `Roll back to ${short(to.commit)}`);
}

async function rollBack(env, of, to) {
  if (!await ask({ title: `Roll ${env} back to ${short(to.commit)}?`,
    body: `${to.subject ? `“${to.subject}”, ` : ""}live ${agoText(liveSince(to))}, is deployed again${to.artifact ? ` (artifact ${to.artifact})` : ""}, ahead of any queued deploys. Its script gets DASH_ROLLBACK=1.`,
    ok: "Roll back" })) return;
  const d = await api("POST", `/api/deploys/${of}/rollback`, null, prefix());
  mergeDeploy(d);
  toast(`Rollback of ${env} to ${short(to.commit)} queued`, { action: { label: "Open", run: () => openDeploy(d.id).catch(fail) } });
}

// deployTo queues a deploy of commit (named tag, if it has one); one whose
// environment needs an approval waits for it.
export async function deployTo(env, commit, { project = dp.project, tag = "", build = null } = {}) {
  const d = await postDeploy(project, { environment: env, commit }, { tag, build });
  if (!d) return null;
  if (dp.project?.id === project.id) queued(d, `Deploy of ${tag ? `${tag} (${short(commit)})` : short(commit)} to ${env}`);
  else toast("", { tone: "ok", head: `Deploy of ${d.tag || tag || short(commit)} to ${env} ${QUEUED_WORD[d.status] || "queued"}` });
  return d;
}

// postDeploy is every deploy started by hand (Deploy…, Deploy to…, Promote,
// Deploy again, Deploy… on a build): POST …/deploys with body. The
// server looks at the release build of what it deploys, as a release
// trigger does: one that still runs or failed is refused (code
// "release_build") until the body says what to do, so this asks (askBuild)
// and sends it again with their answer. build is the build the caller
// knows of already (Deploy's picker), asked about before sending. It
// returns the deploy, or null when they chose not to deploy.
async function postDeploy(project, body, { tag = "", build = null } = {}) {
  let choice = "";
  if (BUILD_ASKS.includes(build?.state)) {
    choice = await askBuild(tag, build, body.environment);
    if (!choice) return null;
  }
  for (;;) {
    try {
      return await api("POST", `/api/projects/${project.id}/deploys`, choice ? { ...body, build: choice } : body, project.prefix || "");
    } catch (err) {
      // Asked again only when the build is news: it failed while they chose to wait.
      if (err.status !== 409 || err.data?.code !== "release_build" || choice === "anyway") throw err;
      choice = await askBuild(err.data.tag, err.data.build, body.environment);
      if (!choice) return null;
    }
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

// A release tag's build, as Deploy's picker shows it (GET …/deploys/tags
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
// as …/deploys/tags would say it; was is what was shown before.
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
  return build?.url
    ? h("a", { ...props, href: build.url, target: "_blank", rel: "noopener" }, BUILD_LABEL[state] || state)
    : h("span", props, BUILD_LABEL[state] || state);
}

// askBuild asks what to do about deploying tag to env when its release
// build (state, url) still runs or failed, with a link to its runs. A
// running one: wait for it and deploy once it passes ("wait"), or deploy
// now ("anyway"); a failed one: only "Deploy anyway". It resolves to the
// choice, or "" when they don't deploy.
const BUILD_ASKS = ["building", "failed"];
async function askBuild(tag, build, env) {
  const failed = build?.state === "failed";
  const what = tag || "this release";
  const runs = build?.url
    ? h("p", {}, h("a", { href: build.url, target: "_blank", rel: "noopener", class: "build-ask-runs" }, ico("external"), " Open the build on GitHub Actions"))
    : null;
  const failedRuns = (build?.runs || []).filter((r) => ["failure", "timed_out", "startup_failure"].includes(r.conclusion)).map((r) => r.workflow);
  const body = h("div", { class: "build-ask" },
    h("p", {}, "Release build ", buildBadge(build)),
    failed
      ? h("p", {}, `The release workflows of ${what}${failedRuns.length ? ` (${failedRuns.join(", ")})` : ""} failed on GitHub Actions, so what it publishes (an image, a package) may be missing or broken. Deploy it only if you mean to.`)
      : h("p", {}, `The release workflows of ${what} haven't finished on GitHub Actions, so what it publishes (an image, a package) may not be there yet. Wait, and it deploys to ${env} once the build passes (and not if it fails); the deploy shows as waiting on Releases meanwhile.`),
    runs);
  const footer = failed
    ? [h("button", { class: "btn", value: "cancel", formnovalidate: true }, "Don't deploy"),
      ib({ class: "btn danger", value: "anyway" }, "alert", "Deploy anyway")]
    : [h("button", { class: "btn", value: "anyway" }, "Deploy now"),
      ib({ class: "btn primary", value: "wait" }, "clock", "Wait, then deploy")];
  const { dialog, closed } = openSheet({ title: failed ? `The release build of ${what} failed` : `The release build of ${what} is still running`,
    cls: "build-ask-sheet", body: [body], footer });
  $(failed ? "footer button[value=cancel]" : "footer button[value=wait]", dialog)?.focus();
  const v = await closed;
  return v === "wait" || v === "anyway" ? v : "";
}

// deployCommit is History's "Deploy to…" on commit c ({ sha, short,
// subject }): a picker of the project's environments (those the caller may
// not deploy to, and those that deploy release tags only when c has none,
// are there but unavailable, with why), then a confirmation that names c's
// release tag, or says it has none. With Deploy… on a build, the only
// places to deploy any commit. With env (Deploy… on a build, where the
// environment was picked already) it goes straight to the confirmation.
// project is the commit's (History's: the open one).
export async function deployCommit(c, { env: chosen = "", tags: known = null, project = state.project } = {}) {
  const p = project;
  if (!p) return;
  if (chosen) {
    const tags = known || await api("GET", `/api/projects/${p.id}/deploys/tags?commit=${encodeURIComponent(c.sha)}`, null, p.prefix || "");
    return confirmCommit(p, c, chosen, tags);
  }
  const body = h("div", { class: "tag-pick" }, h("p", { class: "hint" }, "Loading environments…"));
  const ok = ib({ class: "btn primary", value: "ok", disabled: true }, "rocket", "Next");
  const { form, closed } = openSheet({ title: `Deploy ${c.short} to…`, body: [body], footer: ok });
  let envs, tags;
  try {
    [envs, tags] = await Promise.all([
      api("GET", `/api/projects/${p.id}/environments`, null, p.prefix || ""),
      api("GET", `/api/projects/${p.id}/deploys/tags?commit=${encodeURIComponent(c.sha)}`, null, p.prefix || ""),
    ]);
  } catch (err) {
    fill(body, h("p", { class: "err-text" }, err.message));
    return;
  }
  const tag = tags.commit_tags?.[0] || "";
  const sha = tags.commit || c.sha;
  const why = (e) => {
    const pol = e.policy || {};
    if (!pol.can_deploy) return `only ${ROLE_WORD[e.deploy_role] || "some roles"} may deploy to ${e.name}`;
    if (e.release_tags_only && !tag) return `${e.name} only deploys release tags`;
    return pol.frozen || "";
  };
  const live = (e) => e.live?.commit === sha ? "live there now" : e.live ? `runs ${commitLabel(e.live)}` : "nothing deployed yet";
  const first = (envs || []).findIndex((e) => !why(e));
  fill(body,
    h("p", {}, tag ? ["Release ", h("strong", {}, tag), " ", h("code", {}, short(sha)), c.subject ? ` ${c.subject}` : "", tags.commit_build ? buildBadge(tags.commit_build) : ""]
      : [h("code", {}, short(sha)), ` isn't tagged${c.subject ? ` (${c.subject})` : ""}. Deploy a release tag from Releases when you can.`]),
    envs?.length ? h("fieldset", { class: "field choice" }, h("legend", {}, "Environment"),
      ...envs.map((e, i) => h("label", { class: "radio" },
        h("input", { type: "radio", name: "env", value: e.name, disabled: why(e) ? true : null, checked: i === first ? true : null }),
        h("span", {}, e.name, h("em", {}, why(e) ? `Unavailable: ${why(e)}.` : `${live(e)}${e.policy?.needs?.some((n) => n.startsWith("approval")) ? " · needs an approval" : ""}`)))))
      : h("p", { class: "hint" }, "The project has no environments (Project settings → Deploy)."));
  ok.disabled = first < 0;
  body.querySelector("input:checked")?.focus();
  if ((await closed) !== "ok") return;
  const env = new FormData(form).get("env");
  if (!env) return;
  await confirmCommit(p, c, env, tags);
}

// confirmCommit asks before deploying commit c to env (tags: what GET
// …/deploys/tags?commit= says of it), naming its release tag or saying it
// has none, and deploys it once they say go.
async function confirmCommit(p, c, env, tags) {
  const tag = tags.commit_tags?.[0] || "";
  const sha = tags.commit || c.sha;
  const build = tag ? tags.commit_build : null;
  // A build that runs or failed: deployTo asks about it instead.
  const sure = BUILD_ASKS.includes(build?.state)
    ? true
    : tag
    ? await ask({ title: `Deploy ${tag} (${short(sha)}) to ${env}?`, body: c.subject || "", ok: "Deploy" })
    : await ask({ title: `${short(sha)} isn't tagged; deploy it to ${env} anyway?`, body: `${c.subject ? `“${c.subject}”. ` : ""}It has no release tag, so it isn't a release.`, ok: "Deploy anyway" });
  if (!sure) return;
  await deployTo(env, sha, { project: p, tag, build });
}

// pickTag is Deploy on an environment's card: a picker of what to deploy
// there. The environments are a chain (staging → production: where Promote
// sends, policy.promote_from): on the chain's first one, a new release from
// the tip of origin's branch comes first, when the tip is past the latest
// release tag; on a later one, promoting what is live on the one before
// does, and the new release is still there, lower down, as a direct
// release. Then the release tags, newest first, each with how far it is
// from what the environment runs. A new release is tagged, pushed and
// deployed in one go; where the environment deploys each release tag on
// its own, pushing the tag is the deploy. Either way every environment the
// tag deploys to is listed, and the button names them (Tag 1.4.1 · deploys
// to staging, production): tagging is project-wide.
// Only those who may tag (owners, admins) can make one; the others are
// told so, and pick a tag or promote. tag (Deploy… on a build) is the
// release tag chosen to begin with, when the picker lists it.
async function pickTag(e, { tag: want = "" } = {}) {
  const p = dp.project;
  const body = h("div", { class: "tag-pick" }, h("p", { class: "hint" }, "Fetching release tags…"));
  const ok = ib({ class: "btn primary release-push", value: "ok", disabled: true }, "rocket", "Deploy");
  const { dialog, form, closed } = openSheet({ title: `Deploy to ${e.name}`, body: [body], footer: ok });
  let res, info = null;
  try {
    [res, info] = await Promise.all([
      api("GET", `/api/projects/${p.id}/deploys/tags?environment=${encodeURIComponent(e.name)}`, null, prefix()),
      api("GET", `/api/projects/${p.id}/release?sha=`, null, prefix()).catch(() => null),
    ]);
  } catch (err) {
    fill(body, h("p", { class: "err-text" }, err.message));
    return;
  }
  const pol = e.policy || {};
  const later = !!pol.promote_from;
  const offer = pol.promote;
  // The tip is past the latest release tag, untagged (a runner on an older
  // Dash doesn't say: then only a first release is offered).
  const fresh = !!info && (Array.isArray(info.sha_tags)
    ? !info.sha_tags.length && (!info.previous || info.since == null || info.since > 0)
    : !info.previous);
  if (!res.tags?.length && !fresh && !offer) {
    fill(body, noTagsYet(p, res, dialog));
    return;
  }
  const approval = pol.needs?.some((n) => n.startsWith("approval"));
  const { el: release, fields } = fresh ? newReleaseRow(p, e, info, { later, offer, onChange: () => sync() }) : { el: null, fields: null };
  const promote = offer ? promoteRow(offer) : null;
  const tags = tagRows(res, e, later, fresh);
  const note = h("p", { class: "hint", hidden: true });
  fill(body,
    later ? [promote, tags, release] : [release, promote, tags],
    approval ? h("p", { class: "hint" }, "It waits for an approval before it runs.") : null,
    note);
  // The first choice that can go: the top of the picker, else a tag.
  const radios = $$('input[name="tag"]', body);
  (radios.find((r) => want && r.value === want && !r.disabled) || radios.find((r) => !r.disabled) || {}).checked = true;

  function sync() { syncDeployButton(body, ok, note, { e, info, envs: dp.envs.some((x) => x.name === e.name) ? dp.envs : [e], fields, offer }); }
  body.addEventListener("change", (ev) => { if (ev.target.name === "tag") sync(); });
  sync();
  $('input[name="tag"]:checked', body)?.focus();
  followBuilds(p, res.tags || [], body, dialog);

  // A new release stays open while the tag is pushed; the rest close first.
  form.addEventListener("submit", attempt(async (ev) => {
    if (ev.submitter?.value !== "ok" || pickedTag(body) !== "@new") return;
    ev.preventDefault();
    await pushRelease(p, e, info, fields, ok, dialog);
  }));
  if ((await closed) !== "ok") return;
  await submitPick(p, e, res, offer, pickedTag(body));
}

// pickRadio is one choice in Deploy's picker (pickTag): a release tag, or
// "@new" or "@promote".
const pickRadio = (value, { disabled = false } = {}) =>
  h("input", { type: "radio", name: "tag", value, disabled: disabled || null });
// pickedTag is the choice picked in Deploy's picker body.
const pickedTag = (body) => $('input[name="tag"]:checked', body)?.value || "";

// noTagsYet is what Deploy's picker says when there is nothing to deploy:
// no release tags, no new release and nothing to promote (res: GET
// …/deploys/tags).
function noTagsYet(p, res, dialog) {
  const branch = p.default_branch || "main";
  return [
    h("p", {}, `${p.name} has no release tags yet${res.format ? ` (tag format ${res.format})` : ""}. Deploys ship release tags: tag one first.`),
    h("p", {}, ib({ type: "button", class: "btn small", onclick: () => {
      dialog.close();
      // The pipeline's Release section tags the branch's tip.
      const sec = document.getElementById("rd-release");
      if (dp.pane && sec && !sec.hidden) { sec.scrollIntoView({ block: "start", behavior: "smooth" }); sec.querySelector("input:checked, input, button")?.focus({ preventScroll: true }); }
      else openRelease({ sha: "", short: branch, subject: `the tip of origin/${branch}` }, { project: p }).catch(fail);
    } }, "tag", "Tag release…")),
    h("p", { class: "hint" }, "To deploy a commit that isn't tagged, open it in History and choose Deploy to…."),
  ];
}

// newReleaseRow is the picker's choice of a new release from the tip of
// origin's branch (info: GET …/release), with its version and notes
// (fields, null for one who can't tag) shown while it's picked. On a later
// environment of the chain it's a direct release (a hotfix).
function newReleaseRow(p, e, info, { later, offer, onChange }) {
  const pol = e.policy || {};
  const branch = p.default_branch || "main";
  const since = !info.previous ? "no release tag yet" : info.since == null ? `new commits since ${info.previous}` : `${plural(info.since, "commit")} since ${info.previous}`;
  const title = later ? `Direct release from origin/${branch}` : `New release from origin/${branch}`;
  const sub = [later ? `hotfix: straight to ${e.name}, skipping ${pol.promote_from}` : "", since, short(info.sha)].filter(Boolean).join(" · ");
  const fields = info.can_tag ? releaseFields(info, { rows: 5, onChange }) : null;
  const warnings = releaseWarnings(info, { cantTag: false });
  const el = h("div", { class: "tag-pick-release" },
    h("label", { class: "radio tag-pick-row" }, pickRadio("@new", { disabled: !info.can_tag }),
      h("span", {}, h("strong", {}, title), h("em", {}, sub))),
    info.can_tag
      ? h("div", { class: "tag-pick-details", hidden: true },
        warnings.length ? h("ul", { class: "release-warnings" }, ...warnings) : null,
        fields.version, fields.notes,
        h("div", { class: "release-deploys-to", "aria-live": "polite" }))
      : h("p", { class: "hint tag-pick-cant" }, `${info.cant_tag || "You can't tag releases"}. Deploy a release tag${offer ? " or promote" : ""} instead.`));
  return { el, fields };
}

// promoteRow is the picker's choice of promoting what is live on the
// environment before this one (offer: the policy's promote).
function promoteRow(offer) {
  return h("label", { class: "radio tag-pick-row tag-pick-promote" },
    pickRadio("@promote", { disabled: !!offer.blocked?.length }),
    h("span", {}, h("strong", {}, `Promote ${offer.deploy.tag || short(offer.deploy.commit)} from ${offer.from}`),
      h("em", {}, offer.blocked?.length ? `Unavailable: ${offer.blocked.join("; ")}.`
        : [offer.deploy.tag ? short(offer.deploy.commit) : "", `live on ${offer.from} ${agoText(liveSince(offer.deploy))}`, "no build"].filter(Boolean).join(" · "))));
}

// tagRows lists the release tags (res: GET …/deploys/tags), newest first,
// each with how far it is from what e runs; null without any. Their legend
// shows when other choices come with them.
function tagRows(res, e, later, fresh) {
  if (!res.tags?.length) return null;
  const row = (t, i) => h("label", { class: "radio tag-pick-row", "data-tag": t.tag },
    pickRadio(t.tag),
    h("span", {}, t.tag, " ", h("code", { class: "hint" }, short(t.commit)), buildBadge(t.build),
      h("em", {}, [i === 0 ? "newest" : "", tagDistance(t, e.name, res.live)].filter(Boolean).join(" · "))));
  return h("fieldset", { class: "field choice tag-pick-list" }, h("legend", { class: later || fresh ? "" : "sr-only" }, "Release tags"), ...res.tags.map(row));
}

// syncDeployButton fits Deploy's picker to its choice: the new release's
// details show while it's picked, and the button (ok) and note say what
// pressing it does.
function syncDeployButton(body, ok, note, { e, info, envs, fields, offer }) {
  const v = pickedTag(body);
  const details = $(".tag-pick-details", body);
  if (details) details.hidden = v !== "@new";
  note.hidden = true;
  if (v === "@new" && fields) {
    const r = fields.read();
    setLabel(ok, "tag", releaseDeploysTo($(".release-deploys-to", body), info, r, envs, { picked: e.name }));
    ok.disabled = !!r.error;
  } else if (v === "@promote") {
    setLabel(ok, "push", `Promote to ${e.name}`);
    ok.disabled = false;
    note.hidden = false;
    note.textContent = `What is live on ${offer.from} is deployed as it is: ${offer.deploy.artifact ? `its artifact ${offer.deploy.artifact}` : "the same commit"}, and the build command doesn't run.`;
  } else {
    setLabel(ok, "rocket", "Deploy");
    ok.disabled = !v;
  }
}

// pushRelease tags the new release from the picker's fields, pushes it and
// deploys it to e, with the picker open (and busy) until it's pushed.
async function pushRelease(p, e, info, fields, ok, dialog) {
  const r = fields.read();
  if (r.error) return;
  await busy(ok, async () => {
    const out = await api("POST", `/api/projects/${p.id}/tags`, { sha: info.sha, version: r.tag, notes: r.notes, deploy: e.name }, prefix());
    dialog.close("done");
    released(e.name, out);
  }, { label: `Pushing ${r.tag}…` });
}

// submitPick deploys what the closed picker had picked (v): a promotion, or
// a release tag (asking first when its build didn't pass: postDeploy).
async function submitPick(p, e, res, offer, v) {
  if (v === "@promote") {
    const d = await postDeploy(p, { environment: e.name, promote_from: offer.from }, { tag: offer.deploy.tag || "" });
    if (d) queued(d, `Promotion of ${offer.deploy.tag || short(offer.deploy.commit)} to ${e.name}`);
    return;
  }
  const t = res.tags?.find((x) => x.tag === v);
  if (t) await deployTo(e.name, t.commit, { project: p, tag: t.tag, build: t.build });
}

// deployFromBuilds is Deploy… on a build in project p's pipeline: on the
// release whose build passed (target { tag, sha }), or on the newest commit
// whose every workflow passed (target { sha, subject }, which may have a
// release tag). It drops a menu of the project's environments down from
// anchor; those the caller can't deploy to now (their role, a freeze,
// release tags only for an untagged commit) are there but greyed, with why,
// as on the environment cards. A release tag opens Deploy's picker for the
// picked environment with the tag chosen; an untagged commit, the
// confirmation History's Deploy to… asks. An untagged commit is offered a
// release of it too: the only way on where no environment takes untagged
// commits. With one environment it can deploy to, it goes straight there.
// The server checks the role, freezes and approvals again either way.
export async function deployFromBuilds(anchor, target, p) {
  const envs = await deployEnvs(p);
  if (!envs.length) throw new Error("The project has no environments. Add one in Project settings → Deploy.");
  let tag = target.tag || "", tags = null;
  if (!tag) {
    tags = await busy(anchor, () => api("GET", `/api/projects/${p.id}/deploys/tags?commit=${encodeURIComponent(target.sha)}`, null, p.prefix || ""));
    tag = tags.commit_tags?.[0] || "";
  }
  const sha = tags?.commit || target.sha;
  const c = { sha, short: short(sha), subject: target.subject || "" };
  const why = (e) => envBlocked(e, { tagged: !!tag });
  const to = (e) => tag ? pickTag(e, { tag }) : deployCommit(c, { env: e.name, tags, project: p });
  if (envs.length === 1 && !why(envs[0])) return to(envs[0]);
  const approval = (e) => e.policy?.needs?.some((n) => n.startsWith("approval")) ? "needs an approval" : "";
  const choices = envs.map((e) => ["rocket", e.name, () => to(e), { disabled: !!why(e), note: why(e) || approval(e) }]);
  const release = tag ? [] : [["tag", "Tag a release first…", () => openRelease(c, { project: p }),
    { note: acceptsUntagged(envs) ? "" : "No environment deploys untagged commits" }]];
  return popMenu(anchor, [choices, release], { heading: tag ? `Deploy ${tag} to` : `Deploy ${c.short} to` });
}

// followBuilds reads the release builds again every few seconds while the
// picker is open and one of its tags builds, and updates their badges (and
// tags, so the confirmation sees the news).
export const BUILD_POLL = { ms: 10000 };
function followBuilds(p, tags, body, dialog) {
  let timer = 0;
  const building = () => tags.some((t) => t.build?.state === "building");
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
    for (const t of tags) {
      if (t.build?.state !== "building") continue;
      t.build = buildFromRelease(byTag.get(t.tag), t.commit, t.build);
      $(`.tag-pick-row[data-tag="${CSS.escape(t.tag)}"] .tag-build`, body)?.replaceWith(buildBadge(t.build));
    }
    next();
  }
  dialog.addEventListener("close", () => clearTimeout(timer), { once: true });
  next();
}

// released tells how a release made from Deploy's picker went: tagged, and
// deployed to env (by the request, or by env's own release trigger), or
// tagged but not deployed, and why.
function released(env, out) {
  refreshGraph();
  if (out.deploy) mergeDeploy(out.deploy);
  loadEnvs().catch(() => {});
  const open = out.deploy ? { label: "Open", run: () => openDeploy(out.deploy.id).catch(fail) } : null;
  if (out.deploy_error) {
    toast(out.deploy_error, { tone: "error", head: `Tagged ${out.tag}; not deployed to ${env}`, action: open });
    return;
  }
  const waits = out.deploy?.status === "awaiting_approval";
  toast(out.triggered ? `${env} deploys each release tag, so its trigger deploys ${out.tag}.` : "",
    { tone: "ok", icon: "tag", head: `Tagged ${out.tag}; deploy to ${env} ${waits ? "awaits approval" : "queued"}`, action: open });
}

// QUEUED_WORD says where a deploy just started stands, by its status.
const QUEUED_WORD = { queued: "queued", awaiting_approval: "awaits approval", waiting_build: "waits for its release build" };
function queued(d, what) {
  mergeDeploy(d);
  const text = d.status === "awaiting_approval" ? `It needs an approval from ${ROLE_WORD[d.needs_approval] ? `one of the ${ROLE_WORD[d.needs_approval]}` : "someone"} before it runs.`
    : d.status === "waiting_build" ? `It deploys once the release build of ${d.tag || "its tag"} passes, and not if it fails.` : "";
  toast(text, { head: `${what} ${QUEUED_WORD[d.status] || "queued"}`, action: { label: "Open", run: () => openDeploy(d.id).catch(fail) } });
}

// promoteTo deploys what is live on from (its commit and artifact) to to,
// with no build, in project (the deploys' project by default).
async function promoteTo(from, to, live, { project = dp.project } = {}) {
  if (!await ask({ title: `Promote ${short(live.commit)} to ${to}?`,
    body: `What is live on ${from}${live.subject ? `, “${live.subject}”` : ""}, is deployed to ${to} as it is: ${live.artifact ? `its artifact ${live.artifact} goes in $DASH_ARTIFACT` : "no artifact was recorded, so the deploy command gets only the commit"}, and the build command doesn't run.`,
    ok: "Promote" })) return;
  const d = await postDeploy(project, { environment: to, promote_from: from }, { tag: live.tag || "" });
  if (!d) return;
  if (dp.project?.id === project.id) queued(d, `Promotion to ${to}`);
  else toast("", { tone: "ok", head: `Promotion of ${d.tag || short(live.commit)} to ${to} ${QUEUED_WORD[d.status] || "queued"}` });
}

// promoteIn is Promote for project p from anywhere (the Releases page,
// releasesview.js): it reads what is live on from, then asks and deploys
// it to to as an environment card's Promote does.
export async function promoteIn(p, from, to) {
  const envs = await readEnvs(p, { fresh: true });
  const live = envs.find((e) => e.name === from)?.live;
  if (!live?.commit) throw new Error(`Nothing is live on ${from} to promote.`);
  await promoteTo(from, to, live, { project: p });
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
    toast(d.error || "", { tone: "error", head: `${d.rollback ? "Rollback" : "Deploy"} to ${d.environment} failed`, action: { label: "Open", run: () => openDeploy(d.id).catch(fail) } });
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
  $("#dd-error").textContent = dp.error || d.error || "";
  const prev = d.prev_deploy ? h("button", { type: "button", class: "link", onclick: () => openDeploy(d.prev_deploy).catch(fail) }, short(d.prev_commit)) : null;
  fill($("#dd-facts"), ...[
    d.commit || d.subject ? factRow("Commit", h("code", { title: d.commit || "" }, commitLabel(d)), " ", d.subject || "") : null,
    prev ? factRow("Replaces", prev, d.commits ? h("span", { class: "hint" }, ` · ${plural(d.commits, "commit")} since`) : null) : null,
    d.version ? factRow("Version", h("code", {}, d.version)) : null,
    d.artifact ? factRow("Artifact", h("code", {}, d.artifact)) : null,
    d.url ? factRow("URL", h("a", { href: d.url, target: "_blank", rel: "noopener" }, d.url)) : null,
    d.runner ? factRow("Ran on", d.runner) : null,
    d.exit_code != null ? factRow("Exit code", String(d.exit_code)) : null,
    d.promoted_from ? factRow("Promoted from", d.promoted_env || "", " ", openLink(d.promoted_from)) : null,
    d.status === "waiting_build" ? factRow("Release build", dp.build?.id === d.id ? buildBadge(dp.build.build) : h("span", { class: "hint" }, "…"),
      h("span", { class: "hint" }, " · it deploys once this passes")) : null,
    d.needs_approval && !d.approval ? factRow("Needs approval", `from ${ROLE_WORD[d.needs_approval] ? `one of the ${ROLE_WORD[d.needs_approval]}` : d.needs_approval}`) : null,
    d.approval ? factRow(d.approval.approved ? "Approved by" : "Rejected by", d.approval.by_name || "someone", " ",
      h("span", { class: "hint", title: dateTimeText(d.approval.at) }, agoText(d.approval.at)), d.approval.note ? ` · ${d.approval.note}` : "") : null,
    d.tests_passed ? factRow("Tests", "passed on this commit") : null,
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
  return h("button", { type: "button", class: "link", onclick: () => openDeploy(id).catch(fail) }, x?.commit ? short(x.commit) : "Open");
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
      : h("span", {}, h("span", { class: "scope-tag" }, "card"), " ", x.title || x.id))));
}

// The actions are rebuilt only when what they offer changes (not on each
// poll of a running deploy): a focused button keeps its focus, and one
// busy() disabled stays disabled. A rebuild focuses the same action again.
function renderDeployActions(d) {
  const btn = (act, icon, label, run, cls = "btn small", title = "") => ib({ type: "button", class: cls, title, "data-act": act, onclick: attempt((e) => busy(e.currentTarget, run)) }, icon, label);
  const running = ACTIVE.includes(d.status);
  const pol = dp.envs.find((e) => e.name === d.environment)?.policy;
  const el = $("#dd-actions");
  const key = JSON.stringify([d.id, d.status, d.environment, d.commit, d.tag, d.rollback_target, pol?.can_approve, pol?.can_deploy, projectKey(dp.project)]);
  if (el.actionsKey === key) return;
  el.actionsKey = key;
  const focused = el.contains(document.activeElement) ? document.activeElement.dataset.act : "";
  fill(el,
    ...approveButtons(d, pol),
    PENDING.includes(d.status) ? btn("cancel", "x", "Cancel", () => stopDeploy(d), "btn small danger", "Take it off the queue") : null,
    running ? btn("stop", "stop", "Stop", () => stopDeploy(d), "btn small danger", "Stop its script on the runner") : null,
    d.rollback_target ? rollbackButton(d.environment, d.id, d.rollback_target) : null,
    !running && !PENDING.includes(d.status) && d.commit && pol?.can_deploy ? btn("again", "redo", "Deploy again", () => deployAgain(d), "btn small", `Deploy ${commitLabel(d)} to ${d.environment} again`) : null,
    btn("link", "link", "Copy link", () => copy(linkTo({ view: "releases", relOne: true, relOpen: dp.project.id, deploy: d.id }, dp.project), "Link copied"), "btn small", "Copy a link that opens this deploy"));
  if (focused) $(`[data-act="${focused}"]`, el)?.focus({ preventScroll: true });
}

// deployAgain deploys d's commit to its environment again, once asked;
// a commit that failed or was rolled back there is asked about plainly.
async function deployAgain(d) {
  const env = d.environment, what = commitLabel(d);
  const live = dp.envs.find((e) => e.name === env)?.live;
  const now = !live ? `Nothing is live on ${env} now.` : live.commit === d.commit ? `It is live on ${env} now.` : `It replaces ${commitLabel(live)}, live on ${env} now.`;
  const subject = d.subject ? `“${d.subject}”. ` : "";
  const bad = { failed: `${what} failed to deploy to ${env}`, rolled_back: `${what} was rolled back on ${env}` }[d.status];
  const sure = bad
    ? await ask({ title: `${bad}; deploy it again anyway?`, body: `${subject}${now}`, ok: "Deploy anyway", danger: true })
    : await ask({ title: `Deploy ${what} to ${env} again?`, body: `${subject}${now}`, ok: "Deploy again", danger: true });
  if (sure) await deployTo(env, d.commit, { tag: d.tag });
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
