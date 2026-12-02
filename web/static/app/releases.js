import { $, h, setLabel, webURL } from "./dom.js";
import { api } from "./api.js";
import { attempt, fail, toast } from "./dialogs.js";
import { state } from "./state.js";
import { githubURL, refreshGraph } from "./history.js";
import { releaseDeploysTo, releaseFields, releaseWarnings } from "./releaseform.js";
import { drafts } from "./sheetdraft.js";
import { openPipeline } from "./releasesview.js";

// ------------------------------------------------------------------ releases
// Tagging a release: pick the next version in the project's tag format,
// edit the notes, and Dash tags the commit and pushes the tag; the
// project's pipeline on Releases then follows the release workflow. The
// form lists the environments that deploy the tag on their own, and the
// button names them. The version, notes and warnings are releaseform.js's,
// as in Deploy's picker.
//
// Two places tag: the Release section of a project's pipeline on Releases
// (the tip of its default branch: the main place), and Tag release… on a
// History commit (any pushed commit, an older one too), a sheet. tagForm
// is what they share; els are the form's parts.

// tagForm wires a release form: els { form, commit, loading, body, fields,
// warnings, deploysTo, ok }. Edited notes (and an Other version) are kept
// in this browser until the tag is pushed, per project and commit.
// onPushed(out, project) is told once a tag is pushed.
function tagForm(els, { onPushed }) {
  let cur = null; // { commit, project, info, envs, fields, seq } while it shows a commit
  let seq = 0;
  const textOf = () => ({ custom: els.fields.querySelector('input[name="custom"]')?.value || "", notes: els.fields.querySelector('textarea[name="notes"]')?.value || "" });
  const draft = drafts({
    read: textOf,
    write: (d) => {
      for (const [name, sel] of [["custom", 'input[name="custom"]'], ["notes", 'textarea[name="notes"]']]) {
        const el = els.fields.querySelector(sel);
        if (el && typeof d[name] === "string" && el.value !== d[name]) {
          el.value = d[name];
          el.dispatchEvent(new Event("input", { bubbles: true }));
        }
      }
    },
    onStatus: () => {},
  });
  els.fields.addEventListener("input", () => { if (cur?.fields) draft.changed(); });

  const commitLine = (p, c) => {
    const gh = githubURL(p.remote_url);
    const code = h("code", {}, c.short);
    els.commit.replaceChildren(gh && c.sha ? h("a", { href: `${gh}/commit/${c.sha}`, target: "_blank", rel: "noopener" }, code) : code, c.subject ? ` ${c.subject}` : "");
  };

  // sync fits the button to the version chosen (r: the fields' read()).
  const sync = (r) => {
    if (!cur?.info) return;
    els.ok.disabled = !cur.info.can_tag || !!r.error;
    const label = cur.envs ? releaseDeploysTo(els.deploysTo, cur.info, r, cur.envs) : "";
    setLabel(els.ok, "tag", label || (r.tag ? `Tag ${r.tag} and push` : "Tag and push"));
  };

  els.form.addEventListener("submit", attempt(async (e) => {
    if (e.submitter && e.submitter !== els.ok) return; // the sheet's Close
    e.preventDefault(); // stays open until the tag is pushed (or it fails)
    if (!cur?.fields) return;
    const r = cur.fields.read();
    if (r.error) return;
    const mine = cur, { commit, project: p } = cur;
    els.ok.disabled = true;
    setLabel(els.ok, "tag", `Pushing ${r.tag}…`);
    try {
      const out = await api("POST", `/api/projects/${p.id}/tags`, { sha: commit.sha, version: r.tag, notes: r.notes }, p.prefix || "");
      if (cur === mine) draft.done();
      toast(out.build ? "The release workflow is starting; the project's pipeline on Releases shows how it goes." : "Pushed to origin.", {
        tone: "ok", icon: "tag", head: `Tagged ${out.tag}`,
        action: out.build ? { label: "Pipeline", run: () => openPipeline(p, { at: "build" }).catch(fail) }
          : webURL(out.url) ? { label: "View", run: () => window.open(out.url, "_blank", "noopener") } : null,
      });
      refreshGraph();
      // Shown again on another commit (or closed) meanwhile: that one stays.
      if (cur === mine) onPushed(out, p);
    } finally {
      if (cur === mine) cur?.fields?.sync();
    }
  }));

  return {
    // open shows commit c ({ sha, short, subject }; sha "" is the tip of
    // origin's default branch, as the server resolves it) of project p.
    async open(c, p) {
      const s = ++seq;
      if (cur?.fields) draft.close();
      cur = { commit: { ...c }, project: p, info: null, seq: s };
      commitLine(p, c);
      els.loading.hidden = false;
      els.loading.textContent = "Fetching tags from origin…";
      els.body.hidden = true;
      els.ok.disabled = true;
      els.fields.replaceChildren();
      els.deploysTo.replaceChildren();
      els.deploysTo.hidden = true;
      let info, envs;
      try {
        // The environments say where the tag deploys; without them (an older
        // runner, an error) the form doesn't say.
        [info, envs] = await Promise.all([
          api("GET", `/api/projects/${p.id}/release?sha=${encodeURIComponent(c.sha)}`, null, p.prefix || ""),
          p.environments?.length ? api("GET", `/api/projects/${p.id}/environments`, null, p.prefix || "").catch(() => null) : [],
        ]);
      } catch (e) {
        if (cur?.seq === s) els.loading.replaceChildren(h("span", { class: "err-text" }, e.message));
        return;
      }
      if (cur?.seq !== s) return;
      if (!cur.commit.sha) {
        // Asked for the branch's tip: tag the commit it is now.
        Object.assign(cur.commit, { sha: info.sha, short: info.sha.slice(0, 7) });
        commitLine(p, cur.commit);
      }
      cur.info = info;
      cur.envs = envs;
      els.loading.hidden = true;
      els.body.hidden = false;
      cur.fields = releaseFields(info, { onChange: sync });
      els.fields.replaceChildren(cur.fields.version, cur.fields.notes);
      const items = releaseWarnings(info);
      els.warnings.replaceChildren(...items);
      els.warnings.hidden = !items.length;
      draft.open(`release/${p.id}/${cur.commit.sha}`);
      cur.fields.sync();
    },
    // close stops showing a commit; its edited text stays kept.
    close() {
      seq++;
      if (cur?.fields) draft.close();
      cur = null;
    },
    // edited says the version or notes were changed from what was drafted.
    edited: () => !!cur?.fields && draft.has(`release/${cur.project.id}/${cur.commit.sha}`),
    shows: () => cur,
  };
}

// ---- History's Tag release… sheet

const sheet = tagForm({
  form: $("#release-form"), commit: $("#release-commit"), loading: $("#release-loading"), body: $("#release-body"),
  fields: $("#release-fields"), warnings: $("#release-warnings"), deploysTo: $("#release-deploys-to"), ok: $("#release-ok"),
}, { onPushed: () => $("#release-sheet").close() });
$("#release-sheet").addEventListener("close", () => sheet.close());

// openRelease is Tag release… on commit c ({ sha, short, subject }) of
// project p (the open one by default): History's commit pane, and Deploy's
// picker with no tag yet ("Tag a release first…").
export async function openRelease(c, { project = state.project } = {}) {
  $("#release-sheet").showModal();
  await sheet.open(c, project);
}

// ---- the pipeline's Release section

// releaseSection tags the tip of the pipeline's project's default branch
// (pipeline.js shows it, and reads it again once a tag is pushed).
export function releaseSection({ onPushed }) {
  return tagForm({
    form: $("#rr-form"), commit: $("#rr-commit"), loading: $("#rr-loading"), body: $("#rr-body"),
    fields: $("#rr-fields"), warnings: $("#rr-warnings"), deploysTo: $("#rr-deploys-to"), ok: $("#rr-ok"),
  }, { onPushed });
}
