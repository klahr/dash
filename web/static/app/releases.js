import { shortSHA } from "../commitnav.js";
import { $, h, setLabel, webURL } from "./dom.js";
import { api } from "./api.js";
import { attempt, fail, toast } from "./dialogs.js";
import { githubURL, refreshGraph } from "./history.js";
import { releaseDeploysTo, releaseFields, releaseWarnings } from "./releaseform.js";
import { drafts } from "./sheetdraft.js";
import { openPipeline } from "./releasesview.js";
import { sentence } from "../textcase.js";

// ------------------------------------------------------------------ releases
// Making a release: pick the next version in the project's tag format, edit
// the notes, and Dash tags the commit, pushes the tag, waits for the release
// build and deploys it (Ship: the server's ship.go), or only tags it (Tag
// only). The form lists where it deploys, and the button names it. The
// version, notes and warnings are releaseform.js's.
//
// Two places ship: the pane's next step, with the next patch and the
// drafted notes, and New release, the whole form, below it (pipeline.js), on
// the tip of the default branch, or on the commit Tag release… in History
// chose (any pushed commit, an older one too). els are the form's parts.

// shipRelease tags what (sha, version, and notes when they were edited) in
// project p and deploys it to environment to; without to it only tags. It
// says what came of it, and answers the server's.
export async function shipRelease(p, { sha, version, notes = "", to = "" }) {
  const body = { sha, version, ...(notes ? { notes } : {}), ...(to ? { ship_to: to } : {}) };
  const out = await api("POST", `/api/projects/${p.id}/tags`, body, p.prefix || "");
  const pane = (at, label) => ({ label, run: () => openPipeline(p, { at }).catch(fail) });
  const mine = (out.deploys || []).find((d) => d.environment === to);
  if (out.ship_error) {
    toast(sentence(out.ship_error), { tone: "error", icon: "rocket", head: `Tagged ${out.tag}, but it isn't deployed to ${to}`, action: pane("next", "Open") });
  } else if (to) {
    toast(mine?.status === "waiting_build" ? `It deploys to ${to} once its release build passes.`
      : mine?.status === "awaiting_approval" ? `It deploys to ${to} once someone approves it.` : `It is deploying to ${to}.`,
    { tone: "ok", icon: "rocket", head: `Shipping ${out.tag}`, action: pane("next", "Open") });
  } else {
    toast(out.build ? "The release workflow is starting; the project's Builds on Releases show how it goes." : "Pushed to origin.", {
      tone: "ok", icon: "tag", head: `Tagged ${out.tag}`,
      action: out.build ? pane("build", "Builds") : webURL(out.url) ? { label: "View", run: () => window.open(out.url, "_blank", "noopener") } : null,
    });
  }
  refreshGraph();
  return out;
}

// tagForm wires a release form: els { form, commit, loading, body, fields,
// warnings, deploysTo, ok, tagOnly }. Edited notes (and an Other version) are kept
// in this browser until the tag is pushed, per project and commit.
// onPushed(out, project) is told once a tag is pushed; onInfo(info,
// project) what the form read for the tip of the branch.
function tagForm(els, { onPushed, onInfo }) {
  let cur = null; // { commit, project, info, envs, fields, to, pushing, seq } while it shows a commit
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

  const commitLine = (p, c, aside) => {
    const gh = githubURL(p.remote_url);
    const code = h("code", {}, c.short);
    els.commit.replaceChildren(gh && c.sha ? h("a", { href: `${gh}/commit/${c.sha}`, target: "_blank", rel: "noopener" }, code) : code, c.subject ? ` ${c.subject}` : "",
      aside ? " · " : "", aside || "");
  };

  // sync fits the button to the version chosen (r: the fields' read()).
  const sync = (r) => {
    if (!cur?.info) return;
    const cant = !cur.info.can_tag || !!r.error || cur.pushing;
    const plan = cur.envs ? releaseDeploysTo(els.deploysTo, cur.info, r, cur.envs, { released: cur.info.since === 0 }) : { label: "", to: "", why: "" };
    cur.to = plan.to;
    els.ok.disabled = cant || !!plan.why;
    setLabel(els.ok, plan.to ? "rocket" : "tag", plan.label || (r.tag ? `Tag ${r.tag} and push` : "Tag and push"));
    els.tagOnly.hidden = !plan.to;
    els.tagOnly.disabled = cant;
  };

  els.form.addEventListener("submit", attempt(async (e) => {
    e.preventDefault(); // stays open until the tag is pushed (or it fails)
    if (!cur?.fields || cur.pushing) return;
    const r = cur.fields.read();
    if (r.error) return;
    const mine = cur, { commit, project: p } = cur;
    const to = e.submitter === els.tagOnly ? "" : cur.to || "";
    mine.pushing = true;
    els.ok.disabled = els.tagOnly.disabled = true;
    setLabel(els.ok, to ? "rocket" : "tag", to ? `Shipping ${r.tag}…` : `Pushing ${r.tag}…`);
    try {
      const out = await shipRelease(p, { sha: commit.sha, version: r.tag, notes: r.notes, to });
      if (cur === mine) draft.done();
      // Shown again on another commit (or closed) meanwhile: that one stays.
      if (cur === mine) onPushed(out, p);
    } finally {
      mine.pushing = false;
      if (cur === mine) cur?.fields?.sync();
    }
  }));

  return {
    // open shows commit c ({ sha, short, subject }; sha "" is the tip of
    // origin's default branch, as the server resolves it) of project p.
    // aside goes after the commit (a way back to the tip).
    async open(c, p, { aside = null, onError = () => {} } = {}) {
      const s = ++seq;
      if (cur?.fields) draft.close();
      cur = { commit: { ...c }, project: p, info: null, seq: s, aside };
      commitLine(p, c, aside);
      els.loading.hidden = false;
      els.loading.textContent = "Fetching tags from origin…";
      els.body.hidden = true;
      els.ok.disabled = els.tagOnly.disabled = true;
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
        if (cur?.seq === s) { els.loading.replaceChildren(h("span", { class: "err-text" }, sentence(e.message))); onError(); }
        return;
      }
      if (cur?.seq !== s) return;
      if (!c.sha) onInfo(info, p);
      if (!cur.commit.sha) {
        // Asked for the branch's tip: tag the commit it is now.
        Object.assign(cur.commit, { sha: info.sha, short: shortSHA(info.sha) });
        commitLine(p, cur.commit, cur.aside);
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
    // edited says the version, Pre-release or the notes were changed from
    // what the form opened with: reading it again would drop that.
    edited: () => !!cur?.fields && (cur.fields.chosen() || draft.has(`release/${cur.project.id}/${cur.commit.sha}`)),
    // outdated says beside the commit that the branch has moved on since the
    // form opened on its tip; aside is the way to the new tip.
    outdated(subject, aside) {
      if (!cur?.fields || cur.outdated) return;
      cur.outdated = true;
      commitLine(cur.project, { ...cur.commit, subject }, aside);
    },
    shows: () => cur,
  };
}

// ---- New release

// releaseSection tags the tip of the shown project's default branch,
// or the commit Tag release… chose (pipeline.js shows it, and reads it
// again once a tag is pushed).
export function releaseSection(on) {
  return tagForm({
    form: $("#rr-form"), commit: $("#rr-commit"), loading: $("#rr-loading"), body: $("#rr-body"),
    fields: $("#rr-fields"), warnings: $("#rr-warnings"), deploysTo: $("#rr-deploys-to"), ok: $("#rr-ok"), tagOnly: $("#rr-tag"),
  }, on);
}
