// webURL is href if it is an http(s) link, else "": a link from a runner, a
// proxy or GitHub never becomes a javascript: one. Pure, so weburl_test.mjs
// can cover it; app/dom.js re-exports it.
export function webURL(href) {
  try { return ["https:", "http:"].includes(new URL(href).protocol) ? href : ""; } catch { return ""; }
}
