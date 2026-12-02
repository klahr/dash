import { $, h, setLabel, webURL } from "./dom.js";
import { api } from "./api.js";
import { attempt, toast } from "./dialogs.js";
import { state } from "./state.js";
import { openCI } from "./actions.js";
import { githubURL, refreshGraph } from "./history.js";
import { releaseDeploysTo, releaseFields, releaseWarnings } from "./releaseform.js";
import { sheetDraft } from "./sheetdraft.js";

// ------------------------------------------------------------------ releases
// "Tag release…" on a pushed commit: pick the next version in the project's
// tag format, edit the notes, and Dash tags the commit and pushes the tag;
// the builds sheet then follows the release workflow. The sheet lists the
// environments that deploy the tag on their own, and the button names them. The version, notes and
// warnings are releaseform.js's, as in Deploy's picker.
let release = null; // { commit, info, envs, fields, seq } while the sheet is open
let releaseSeq = 0;
// Edited notes (and an Other version) are kept in this browser until the tag
// is pushed, per project and commit.
const releaseDraft = sheetDraft($("#release-sheet"), { keep: true });

// c is the commit: { sha, short, subject }; sha "" tags the tip of origin's
// default branch (as the server resolves it). project is the project to tag
// in (the Releases page's row), the open one by default.
export async function openRelease(c, { project = state.project } = {}) {
  const p = project;
  const seq = ++releaseSeq;
  release = { commit: c, info: null, seq, project: p };
  const gh = githubURL(p.remote_url);
  $("#release-commit").replaceChildren(
    gh ? h("a", { href: `${gh}/commit/${c.sha}`, target: "_blank", rel: "noopener" }, h("code", {}, c.short)) : h("code", {}, c.short),
    ` ${c.subject}`);
  $("#release-loading").hidden = false;
  $("#release-loading").textContent = "Fetching tags from origin…";
  $("#release-body").hidden = true;
  $("#release-ok").disabled = true;
  $("#release-fields").replaceChildren();
  $("#release-deploys-to").replaceChildren();
  $("#release-deploys-to").hidden = true;
  $("#release-sheet").returnValue = "";
  $("#release-sheet").showModal();
  let info, envs;
  try {
    // The environments say where the tag deploys; without them (an older
    // runner, an error) the sheet doesn't say.
    [info, envs] = await Promise.all([
      api("GET", `/api/projects/${p.id}/release?sha=${encodeURIComponent(c.sha)}`, null, p.prefix || ""),
      p.environments?.length ? api("GET", `/api/projects/${p.id}/environments`, null, p.prefix || "").catch(() => null) : [],
    ]);
  } catch (e) {
    if (release?.seq === seq) $("#release-loading").replaceChildren(h("span", { class: "err-text" }, e.message));
    return;
  }
  if (release?.seq !== seq) return;
  if (!c.sha) {
    // Asked for the branch's tip (Deploy's picker, with no tag yet): tag the commit it is now.
    Object.assign(c, { sha: info.sha, short: info.sha.slice(0, 7) });
    $("#release-commit").replaceChildren(gh ? h("a", { href: `${gh}/commit/${c.sha}`, target: "_blank", rel: "noopener" }, h("code", {}, c.short)) : h("code", {}, c.short), ` ${c.subject}`);
  }
  release.info = info;
  release.envs = envs;
  renderRelease();
}

function renderRelease() {
  const { info } = release;
  $("#release-loading").hidden = true;
  $("#release-body").hidden = false;
  release.fields = releaseFields(info, { onChange: syncRelease });
  $("#release-fields").replaceChildren(release.fields.version, release.fields.notes);
  const items = releaseWarnings(info);
  $("#release-warnings").replaceChildren(...items);
  $("#release-warnings").hidden = !items.length;
  releaseDraft.open(`${release.project.id}/${release.commit.sha}`);
  release.fields.sync();
}

function syncRelease(r) {
  if (!release?.info) return;
  $("#release-ok").disabled = !release.info.can_tag || !!r.error;
  const label = release.envs ? releaseDeploysTo($("#release-deploys-to"), release.info, r, release.envs) : "";
  setLabel($("#release-ok"), "tag", label || (r.tag ? `Tag ${r.tag} and push` : "Tag and push"));
}

$("#release-form").addEventListener("submit", attempt(async (e) => {
  if (e.submitter?.value !== "ok") return;
  e.preventDefault(); // stays open until the tag is pushed (or it fails)
  if (!release?.fields) return;
  const r = release.fields.read();
  if (r.error) return;
  const mine = release, { commit, project: p } = release;
  const ok = $("#release-ok");
  ok.disabled = true;
  setLabel(ok, "tag", `Pushing ${r.tag}…`);
  try {
    const out = await api("POST", `/api/projects/${p.id}/tags`, { sha: commit.sha, version: r.tag, notes: r.notes }, p.prefix || "");
    // The sheet may have been closed meanwhile and opened on another commit:
    // that one stays open.
    if (release === mine) {
      releaseDraft.done();
      release = null;
      $("#release-sheet").close();
    }
    toast(out.build ? "The release workflow is starting; Builds shows how it goes." : `Pushed to origin.`, {
      tone: "ok", icon: "tag", head: `Tagged ${out.tag}`,
      // Builds is the open project's (from the Releases page, another may be open).
      action: out.build && p === state.project ? { label: "Builds", run: openCI } : webURL(out.url) ? { label: "View", run: () => window.open(out.url, "_blank", "noopener") } : null,
    });
    refreshGraph();
  } finally {
    release?.fields?.sync();
  }
}));
$("#release-sheet").addEventListener("close", () => { release = null; });
