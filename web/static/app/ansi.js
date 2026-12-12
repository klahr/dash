// Terminal output with ANSI escape codes, for the page: stripAnsi drops them
// all, ansiFragment keeps the common styles (SGR: bold, dim, italic,
// underline, colours) as classes (.ansi-* in style.css) and drops the rest.
// The output is untrusted, so it becomes text nodes and spans, never HTML.
// It touches the DOM only in ansiFragment, so Node can test the rest.

// Every escape sequence: CSI (ESC [ … final byte, SGR's "m" among them, its
// parameters in group 1), OSC (titles, links; ended by BEL or ESC \), the
// short ones (ESC 7, ESC ( B, …) and a stray ESC; and a carriage return that
// isn't part of a line end.
// eslint-disable-next-line no-control-regex
const ESCAPES = /\x1b\[([0-?]*)([ -/]*)([@-~])|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[ -/]*[0-~]?|\r(?!\n)/g;

// stripAnsi is s without its escape sequences.
export const stripAnsi = (s) => String(s).replace(ESCAPES, "");

const COLORS = ["black", "red", "green", "yellow", "blue", "magenta", "cyan", "white"];
// The basic colour (0–15: 8 and up bright) nearest red, green and blue (0–255).
function nearest(r, g, b) {
  const hi = Math.max(r, g, b), lo = Math.min(r, g, b);
  if (hi - lo < 40) return hi < 60 ? 0 : hi < 150 ? 8 : hi < 220 ? 7 : 15; // a grey
  const on = (c) => c >= lo + (hi - lo) / 2;
  return (on(b) ? 4 : 0) + (on(g) ? 2 : 0) + (on(r) ? 1 : 0) + (hi >= 200 ? 8 : 0);
}
// The basic colour of 256-colour index n.
function from256(n) {
  if (n < 16) return n;
  if (n >= 232) return nearest(...Array(3).fill(8 + (n - 232) * 10));
  const v = (i) => (i ? 55 + i * 40 : 0);
  n -= 16;
  return nearest(v(Math.floor(n / 36)), v(Math.floor(n / 6) % 6), v(n % 6));
}
const colorName = (i) => (i >= 8 ? `bright-${COLORS[i - 8]}` : COLORS[i]);

// sgr applies SGR parameters params (as in "1;32") to style st.
function sgr(st, params) {
  const p = params === "" ? [0] : params.split(/[;:]/).map((x) => (x === "" ? 0 : Number(x)));
  for (let i = 0; i < p.length; i++) {
    const n = p[i];
    if (n === 0) Object.assign(st, { bold: false, dim: false, italic: false, underline: false, strike: false, fg: null, bg: null });
    else if (n === 1) st.bold = true;
    else if (n === 2) st.dim = true;
    else if (n === 3) st.italic = true;
    else if (n === 4) st.underline = true;
    else if (n === 9) st.strike = true;
    else if (n === 22) st.bold = st.dim = false;
    else if (n === 23) st.italic = false;
    else if (n === 24) st.underline = false;
    else if (n === 29) st.strike = false;
    else if (n >= 30 && n <= 37) st.fg = colorName(n - 30);
    else if (n >= 90 && n <= 97) st.fg = colorName(n - 90 + 8);
    else if (n === 39) st.fg = null;
    else if (n >= 40 && n <= 47) st.bg = colorName(n - 40);
    else if (n >= 100 && n <= 107) st.bg = colorName(n - 100 + 8);
    else if (n === 49) st.bg = null;
    else if (n === 38 || n === 48) {
      // 256 colours (5;n) or true colour (2;r;g;b): their arguments are skipped either way.
      // Cut short (too few arguments), it changes nothing.
      let c = null;
      if (p[i + 1] === 5) { if (i + 2 < p.length) c = from256(p[i + 2]); i += 2; }
      else if (p[i + 1] === 2) { if (i + 4 < p.length) c = nearest(p[i + 2], p[i + 3], p[i + 4]); i += 4; }
      else break; // malformed: what follows can't be read
      if (c != null && c >= 0 && c < 16) st[n === 38 ? "fg" : "bg"] = colorName(c);
    }
  }
}

// classes is style st as class names ("" for none).
function classes(st) {
  const c = [];
  if (st.bold) c.push("ansi-bold");
  if (st.dim) c.push("ansi-dim");
  if (st.italic) c.push("ansi-italic");
  if (st.underline) c.push("ansi-underline");
  if (st.strike) c.push("ansi-strike");
  if (st.fg) c.push(`ansi-${st.fg}`);
  if (st.bg) c.push(`ansi-bg-${st.bg}`);
  return c.join(" ");
}

// ansiRuns splits s into runs of text with the classes each is shown with
// ([{ text, cls }], cls "" for plain text), the escape sequences gone.
export function ansiRuns(s) {
  s = String(s ?? "");
  if (!s.includes("\x1b")) return s.includes("\r") ? [{ text: stripAnsi(s), cls: "" }] : [{ text: s, cls: "" }];
  const st = {}, runs = [];
  let at = 0;
  const add = (text) => {
    if (!text) return;
    const cls = classes(st), last = runs.at(-1);
    if (last && last.cls === cls) last.text += text;
    else runs.push({ text, cls });
  };
  for (const m of s.matchAll(ESCAPES)) {
    add(s.slice(at, m.index));
    at = m.index + m[0].length;
    if (m[3] === "m" && !m[2]) sgr(st, m[1]);
  }
  add(s.slice(at));
  return runs;
}

// ansiFragment is s as nodes: plain text as text nodes, styled text in spans.
export function ansiFragment(s) {
  const f = document.createDocumentFragment();
  for (const r of ansiRuns(s)) {
    if (!r.cls) { f.append(r.text); continue; }
    const span = document.createElement("span");
    span.className = r.cls;
    span.textContent = r.text;
    f.append(span);
  }
  return f;
}
