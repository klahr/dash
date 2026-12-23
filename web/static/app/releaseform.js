import { extLink, fill, h } from "./dom.js";
import { state } from "./state.js";
import { runState } from "./actions.js";
import { githubURL } from "./history.js";
import { sentence } from "../textcase.js";
import { shipPlan, shipText } from "../releaselogic.js";

// ------------------------------------------------------------------ release form
// The parts of New release in a project's pane (releases.js): the next version (Patch, Minor, Major, or Other,
// checked against the project's tag format), the notes drafted from the
// tasks merged since the last release, and the warnings (a red or running
// build, tasks still running). info is GET /api/projects/{pid}/release's
// answer.

// A semver pre-release ("rc.1", "beta.2"), as the Go side reads it
// (release.preRe).
const PRE = "(?:0|[1-9]\\d*|\\d*[a-zA-Z-][0-9a-zA-Z-]*)(?:\\.(?:0|[1-9]\\d*|\\d*[a-zA-Z-][0-9a-zA-Z-]*))*";
const VERSION = new RegExp(`^v?(0|[1-9]\\d*)\\.(0|[1-9]\\d*)\\.(0|[1-9]\\d*)(?:-(${PRE}))?$`);

// tagFormat parses a tag format ("vX.Y.Z"): render a version, parse a tag.
// A version is [major, minor, patch, pre], pre "" for a final release; a
// pre-release goes right after Z (v1.4.1-rc.1).
export function tagFormat(fmt) {
  fmt = fmt || "X.Y.Z";
  const [x, y, z] = ["X", "Y", "Z"].map((c) => fmt.indexOf(c));
  const esc = (s) => s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const n = "(0|[1-9]\\d*)";
  const parts = [fmt.slice(0, x), fmt.slice(x + 1, y), fmt.slice(y + 1, z), fmt.slice(z + 1)];
  const re = new RegExp(`^${esc(parts[0])}${n}${esc(parts[1])}${n}${esc(parts[2])}${n}(?:-(${PRE}))?${esc(parts[3])}$`);
  return {
    render: (v) => parts[0] + v[0] + parts[1] + v[1] + parts[2] + v[2] + (v[3] ? `-${v[3]}` : "") + parts[3],
    parse: (t) => { const m = re.exec(t); return m ? [+m[1], +m[2], +m[3], m[4] || ""] : null; },
  };
}

// compareVersions orders two versions by semver precedence: a pre-release
// before its final release (1.4.1-rc.1 < 1.4.1), rc.2 before rc.10.
export function compareVersions(a, b) {
  const d = a[0] - b[0] || a[1] - b[1] || a[2] - b[2];
  if (d) return Math.sign(d);
  const pa = a[3] || "", pb = b[3] || "";
  if (pa === pb) return 0;
  if (!pa) return 1;
  if (!pb) return -1;
  const ia = pa.split("."), ib = pb.split(".");
  for (let i = 0; i < ia.length && i < ib.length; i++) {
    const na = /^\d+$/.test(ia[i]), nb = /^\d+$/.test(ib[i]);
    if (na && nb && +ia[i] !== +ib[i]) return Math.sign(+ia[i] - +ib[i]);
    if (na !== nb) return na ? -1 : 1;
    if (!na && ia[i] !== ib[i]) return ia[i] < ib[i] ? -1 : 1;
  }
  return Math.sign(ia.length - ib.length);
}

// checkVersion is the tag a custom version raw ("1.4.0", "1.4.1-rc.1", or
// a tag in the format) makes, with a note, or { error }.
export function checkVersion(info, raw) {
  raw = (raw || "").trim();
  if (!raw) return { error: "Type a version, like 1.4.0 or 1.4.1-rc.1." };
  const fmt = tagFormat(info.format);
  let v = fmt.parse(raw);
  let tag = raw;
  if (!v) {
    const m = VERSION.exec(raw);
    if (!m) return { error: `Use a version like 1.4.0 or 1.4.1-rc.1, or a tag like ${fmt.render([1, 4, 0])} (format ${info.format}).` };
    v = [+m[1], +m[2], +m[3], m[4] || ""];
    tag = fmt.render(v);
    // A "v" the format doesn't have isn't dropped: the tag wouldn't be the one typed.
    if (raw.startsWith("v")) {
      const f = info.format || "X.Y.Z";
      const fix = f.startsWith("X") ? `set the tag format to v${f}` : "change the tag format";
      return { error: `${raw} isn't in this project's tag format ${f}. Type ${tag}, or ${fix} in Project settings → Deploy.` };
    }
  }
  if (info.tags.includes(tag)) return { error: `${tag} already exists.` };
  const latest = info.previous && fmt.parse(info.previous);
  const lower = latest && compareVersions(v, latest) < 0;
  const kind = v[3] ? "a pre-release" : "";
  return { tag, note: `Tags ${tag}${kind ? `, ${kind}` : ""}${lower ? ` — lower than the latest release, ${info.previous}` : ""}.` };
}

// releaseWarnings are the reasons to wait before tagging, as list items:
// why the caller can't tag, the commit's builds, running tasks, origin's
// tags out of reach, a release workflow that won't run for the format.
export function releaseWarnings(info, { cantTag = true } = {}) {
  const warn = (text, extra) => h("li", { class: "hint warn" }, text, extra || "");
  const ci = {
    failing: "The build failed on this commit.",
    running: "Builds are still running on this commit.",
    none: "No builds ran on this commit.",
    unknown: githubURL(state.project?.remote_url) ? "Couldn't tell whether this commit's build passed." : "",
  }[info.ci?.state];
  const failed = (info.ci?.runs || []).filter((r) => runState(r)[0] === "failing");
  return [
    cantTag && !info.can_tag && info.cant_tag ? h("li", { class: "hint err-text" }, info.cant_tag) : null,
    ci ? warn(ci, failed.length ? [" ", ...failed.slice(0, 3).map((r) => extLink(r.url, r.workflow))] : "") : null,
    info.running ? warn(`${info.running} ${info.running === 1 ? "task is" : "tasks are"} still running or merging; ${info.running === 1 ? "its" : "their"} work won't be in this release.`) : null,
    info.fetch_error ? warn(`Couldn't fetch tags from origin (${info.fetch_error}); the suggestions may be out of date.`) : null,
    info.hint ? warn(info.hint.message, info.hint.suggest ? ` Set the tag format to ${info.hint.suggest} in the project settings.` : "") : null,
  ].filter(Boolean);
}

// releaseFields builds the version choice and the notes for info, and
// keeps the Other version's hint up to date; onChange gets read()'s answer
// whenever the choice changes. read() is { tag, note } or { error }, with
// notes (the notes as typed, trimmed). chosen() says whether another version
// than the first one offered, or Pre-release, is picked.
//
// Pre-releases: "Pre-release" turns the Patch, Minor, Major (or First)
// choices into their first pre-release (1.4.1-rc.1). When the latest tag is
// a pre-release, the choices start with the next one (1.4.1-rc.2) and its
// final release (1.4.1), whose notes cover everything since the last final
// release; the final one is picked, as Ship suggests it.
export function releaseFields(info, { onChange = () => {}, rows = 7 } = {}) {
  const s = info.suggestions || {};
  const bumps = [];
  const choice = (label, tag, note, pre) => {
    const input = h("input", { type: "radio", name: "version", value: tag });
    const code = h("code", {}, tag);
    if (pre) bumps.push({ input, code, final: tag, pre });
    return h("label", { class: "radio" }, input, h("span", {}, label, " ", code, h("em", {}, note)));
  };
  const custom = h("input", { name: "custom", class: "release-custom", spellcheck: false, autocomplete: "off", "aria-label": "Other version" });
  const customRadio = h("input", { type: "radio", name: "version", value: "custom" });
  const hint = h("p", { class: "hint", hidden: true });
  const choices = [];
  if (s.first) choices.push(choice("First release", s.first, "no release tag in this format yet", s.pre_first));
  if (s.next) choices.push(choice("Next pre-release", s.next, `after ${s.latest}`));
  if (s.final) choices.push(choice("Final release", s.final, `the release ${s.latest} leads up to`));
  if (s.patch) choices.push(choice("Patch", s.patch, "fixes only", s.pre_patch));
  if (s.minor) choices.push(choice("Minor", s.minor, "new features, nothing breaks", s.pre_minor));
  if (s.major) choices.push(choice("Major", s.major, "breaking changes", s.pre_major));
  const preBox = h("input", { type: "checkbox", name: "pre" });
  const preToggle = bumps.length ? h("label", { class: "toggle release-pre" }, preBox,
    h("span", {}, "Pre-release ", h("em", {}, `tag a release candidate (${bumps[0].pre}) to try first; tag the final release after it`))) : null;
  const version = h("fieldset", { class: "field choice release-version" },
    h("legend", {}, "Version ", h("em", {}, info.previous ? `latest: ${info.previous}` : `no ${info.format} tag yet`)),
    ...choices,
    h("label", { class: "radio" }, customRadio, h("span", {}, "Other ", custom)),
    preToggle,
    hint);
  const firstChoice = [...version.querySelectorAll('input[name="version"]')].find((x, i, all) => (s.final ? x.value === s.final : x === all[0]));
  firstChoice.checked = true;
  const area = h("textarea", { name: "notes", rows, spellcheck: true, placeholder: `Release ${s.first || s.next || s.patch}` });
  area.value = info.notes || "";
  const notes = h("label", { class: "field" }, h("span", {}, "Release notes ", h("em", {}, "the tag's message; from the tasks merged since the last release")), area);
  // The final release's notes start at the last final release: swap them
  // in (and back) while the notes are as drafted.
  const notesFor = (tag) => (s.final && tag === s.final && info.final_notes ? info.final_notes : info.notes || "");
  let drafted = area.value;

  const read = () => {
    const picked = version.querySelector('input[name="version"]:checked')?.value;
    const r = picked === "custom" ? checkVersion(info, custom.value) : { tag: picked };
    return { ...r, notes: area.value.trim() };
  };
  const sync = () => {
    for (const b of bumps) {
      const tag = preBox.checked ? b.pre : b.final;
      b.input.value = tag;
      b.code.textContent = tag;
    }
    const r = read();
    hint.hidden = !customRadio.checked;
    hint.className = `hint${r.error ? " err-text" : ""}`;
    hint.textContent = r.error || r.note || "";
    if (!customRadio.checked && area.value === drafted) {
      drafted = notesFor(r.tag);
      area.value = drafted;
    }
    onChange(read());
  };
  // A restored draft fills custom (its input event) but not the radios: the
  // version typed there is the one chosen.
  custom.addEventListener("input", () => { if (custom.value.trim()) customRadio.checked = true; });
  version.addEventListener("input", sync);
  version.addEventListener("change", sync);
  custom.addEventListener("focus", () => { customRadio.checked = true; sync(); });
  // Enter would press the form's first button, its Close: keep what was typed.
  custom.addEventListener("keydown", (ev) => { if (ev.key === "Enter") ev.preventDefault(); });
  const chosen = () => !firstChoice.checked || preBox.checked;
  return { version, notes, read, sync, chosen };
}

// releaseDeploysTo fills el with where the release (r: releaseFields'
// read()) deploys, of envs (GET …/environments): each environment by name,
// production-like ones called out, or that nothing does. released: a release
// has the commit already, so it is only tagged. It returns { label, to, why }:
// the main button's text, the environment to ship to ("" none: it only tags)
// and why the caller can't ship there now ("" they can).
export function releaseDeploysTo(el, info, r, envs, { released = false } = {}) {
  const tag = r.error ? "" : r.tag || "";
  const pre = !!(tag && tagFormat(info.format).parse(tag)?.[3]);
  const plan = shipPlan(envs, { pre }), what = tag || "the release";
  const targets = released ? plan.targets.filter((t) => t.auto) : plan.targets;
  const to = released ? "" : targets[0]?.name || "", why = to ? plan.why : "";
  const prods = targets.filter((t) => t.prod).map((t) => t.name);
  const autos = targets.filter((t) => t.auto).map((t) => t.name);
  const notes = (t) => [t.auto ? "deploys each release tag" : "", t.approval ? "after an approval" : ""].filter(Boolean).join(", ");
  fill(el,
    targets.length
      ? h("p", { class: "release-targets-head" }, `Once its release build passes, ${what} deploys to:`)
      : h("p", { class: "release-targets-head" }, h("strong", {}, "Tags only; nothing deploys on its own."), envs?.length ? " Deploy it from an environment's Deploy… afterwards." : ""),
    targets.length ? h("ul", { class: "release-targets" }, ...targets.map((t) => h("li", { class: t.prod ? "prod" : null },
      t.prod ? h("strong", {}, t.name) : t.name, notes(t) ? " " : "", notes(t) ? h("em", {}, notes(t)) : null))) : null,
    prods.length ? h("p", { class: "hint warn" }, h("strong", {}, `Production-like: ${prods.join(", ")}.`), " The release goes live there too.") : null,
    plan.skipped.length ? h("p", { class: "hint" }, `${plan.skipped.join(", ")} ${plan.skipped.length === 1 ? "deploys" : "deploy"} final releases only, so ${what}, a pre-release, doesn't go there.`) : null,
    why ? h("p", { class: "hint err-text" }, `Can't ship to ${to} now: ${sentence(why)}`) : null,
    to ? h("p", { class: "hint" }, h("strong", {}, "Tag only"), autos.length ? ` pushes the tag; ${autos.join(", ")} still ${autos.length === 1 ? "deploys" : "deploy"} it.` : " pushes the tag and deploys nothing.") : null);
  el.hidden = false;
  return { label: shipText(tag, to ? targets.map((t) => t.name) : []), to, why };
}
