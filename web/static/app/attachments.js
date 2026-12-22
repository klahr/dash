import { h } from "./dom.js";
import { here, on, request } from "./api.js";
import { fail } from "./dialogs.js";
import { extOf, isImage } from "./lightbox.js";

// ------------------------------------------------------------------ attachments
// Screenshots and files for Claude: an "Attach file" button, paste into the
// text field, or drop onto the sheet. A click on one previews it
// (lightbox.js).
const CLIP = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M21 11.5 12.6 19.9a5 5 0 0 1-7.1-7.1l8.5-8.5a3.3 3.3 0 0 1 4.7 4.7l-8.5 8.5a1.7 1.7 0 0 1-2.4-2.4l7.8-7.8" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"/></svg>';
export const clip = () =>h("span", { class: "clip", innerHTML: CLIP });
const uploadURL = (a, prefix = here()) => on(prefix, `/api/uploads/${a.id}/${encodeURIComponent(a.name)}`);
export const ACCEPT = "image/png,image/jpeg,image/gif,image/webp,image/svg+xml,.pdf,.txt,.md,.log,.json,.csv";

export const uploadFile = (file, prefix = here()) => postFile(on(prefix, "/api/uploads"), file);

// postFile sends file as the body of a POST to url, its name in ?name=,
// and returns the JSON answer.
export async function postFile(url, file) {
  const path = `${url}?name=${encodeURIComponent(file.name || "pasted")}`;
  return (await request("POST", path, { body: file, raw: true, prefix: "" })).data;
}

// attachThumb is a file's chip: a picture's thumbnail or the file's
// extension, opening its preview, with × (onRemove) when it can be taken off.
// url is where the file is served (an upload on prefix's computer by
// default); title is the link's tooltip, removeLabel and removeTitle the ×'s.
export function attachThumb(a, onRemove, { prefix = here(), url = uploadURL(a, prefix), title = a.name, removeLabel = `Remove ${a.name}`, removeTitle } = {}) {
  return h("span", { class: "chip" },
    h("a", { class: "chip-link", href: url, target: "_blank", rel: "noopener", title,
      "data-preview": "", "data-name": a.name, "data-type": a.type || "", "data-size": a.size },
      isImage(a) ? h("img", { src: url, alt: "", loading: "lazy" }) : h("span", { class: "chip-icon" }, extOf(a.name)),
      h("span", { class: "chip-name" }, a.name)),
    onRemove ? h("button", { type: "button", class: "chip-x", "aria-label": removeLabel, title: removeTitle, onclick: onRemove }, "×") : null);
}

// uploadingChip says n files are on their way.
export const uploadingChip = (n) => h("span", { class: "chip uploading" }, h("span", { class: "spinner", "aria-hidden": "true" }), `Uploading ${n}…`);

// compact (the chat composers) drops the button and hides the row while it's
// empty; files arrive by paste, drop onto zone or pick() (the composer's own
// attach button). prefix names the computer that stores the uploads.
export function attachBox(el, textarea, onChange = () => {}, { zone = el.closest("dialog") || el, compact = false, prefix = here } = {}) {
  // g is the current generation: its files, its uploads under way and their
  // chain. reset starts a new one; uploads started before it land nowhere,
  // unless take() kept that generation for a save still waiting on them.
  const generation = (items = []) => ({ items, pending: 0, busy: Promise.resolve(), kept: false });
  let g = generation();
  const input = h("input", { type: "file", accept: ACCEPT, multiple: true, hidden: true, onchange: () => { add(input.files); input.value = ""; } });
  const render = () => {
    if (compact) el.hidden = !g.items.length && !g.pending;
    el.replaceChildren(
      ...g.items.map((a) => attachThumb(a, () => { g.items = g.items.filter((x) => x !== a); render(); onChange(); }, { prefix: prefix() })),
      ...(g.pending ? [uploadingChip(g.pending)] : []),
      ...(compact ? [] : [h("button", { type: "button", class: "btn small attach-btn", onclick: () => input.click() },
        clip(),
        "Attach file")]),
      input);
  };
  const off = () => !compact && el.hidden;
  const add = (files) => {
    files = [...files];
    if (!files.length) return;
    const mine = g, gone = () => mine !== g && !mine.kept;
    mine.pending += files.length;
    render();
    const at = prefix();
    mine.busy = mine.busy.then(async () => {
      for (const f of files) {
        if (gone()) return;
        let a = null;
        try { a = await uploadFile(f, at); } catch (e) { if (mine === g || mine.kept) fail(e); }
        if (gone()) return;
        if (a) mine.items.push(a);
        mine.pending--;
        if (mine === g) { if (a) onChange(); render(); }
      }
    });
  };
  // settle waits for every upload of generation x, those started while waiting too.
  const settle = async (x) => { for (let b; b !== x.busy;) { b = x.busy; await b; } };
  textarea?.addEventListener("paste", (e) => {
    const files = [...(e.clipboardData?.files || [])];
    if (files.length) { e.preventDefault(); add(files); }
  });
  zone.addEventListener("dragover", (e) => {
    if (off() || !e.dataTransfer?.types.includes("Files")) return;
    e.preventDefault();
    zone.classList.add("file-over");
  });
  zone.addEventListener("dragleave", (e) => { if (!zone.contains(e.relatedTarget)) zone.classList.remove("file-over"); });
  zone.addEventListener("drop", (e) => {
    zone.classList.remove("file-over");
    if (off() || !e.dataTransfer?.files.length) return;
    e.preventDefault();
    add(e.dataTransfer.files);
  });
  render();
  return {
    // reset replaces the files and drops the uploads still under way; set
    // replaces the files and lets those uploads join them.
    reset(list = []) { g = generation([...list]); render(); },
    set(list = []) { g.items = [...list]; render(); },
    add, // uploads files and adds them, as a paste does
    ids: () => g.items.map((a) => a.id),
    items: () => [...g.items],
    // settled waits for every upload, those started while waiting too.
    settled: () => settle(g),
    // take keeps the files shown now for a save that waits on their uploads:
    // it answers a function that waits for them and answers their ids, even
    // when the box was reset (the form opened again) meanwhile.
    take() {
      const mine = g;
      mine.kept = true;
      return async () => { await settle(mine); return mine.items.map((a) => a.id); };
    },
    // carry keeps the uploads under way, for a reset that would drop them: it
    // answers a promise of the files they add once done (null when none are
    // under way), even when the box was reset meanwhile.
    carry() {
      const mine = g;
      if (!mine.pending) return null;
      mine.kept = true;
      const done = mine.items.length;
      return settle(mine).then(() => mine.items.slice(done));
    },
    pending: () => g.pending,
    // hold is carry() with how many there are, { files, n }, as join() takes
    // them; null when none are under way.
    hold() {
      const n = g.pending;
      return n ? { files: this.carry(), n } : null;
    },
    // join adds the files that carried (a carry() kept earlier, n uploads)
    // answers once they are done; until then they show as under way, and
    // settled(), take() and carry() wait for them as for the box's own.
    join(carried, n = 1) {
      const mine = g, gone = () => mine !== g && !mine.kept;
      mine.pending += n;
      render();
      mine.busy = mine.busy.then(async () => {
        const files = await carried;
        if (gone()) return;
        mine.items.push(...files);
        mine.pending -= n;
        if (mine === g) { if (files.length) onChange(); render(); }
      });
    },
    pick: () => input.click(),
  };
}
