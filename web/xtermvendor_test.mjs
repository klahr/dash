// The xterm.js files the browser gets are the versions in editor-bundle's
// lock file, which npm audit checks: a bump there without
// `npm run build:xterm` would leave the audit looking at other code.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const read = (path) => readFileSync(new URL(path, import.meta.url), "utf8");

test("the vendored xterm.js files match editor-bundle's lock file", () => {
  const { packages } = JSON.parse(read("editor-bundle/package-lock.json"));
  for (const [file, pkg] of [["xterm.js", "@xterm/xterm"], ["xterm.css", "@xterm/xterm"], ["addon-fit.js", "@xterm/addon-fit"]]) {
    const first = read(`static/vendor/xterm/${file}`).split("\n", 1)[0].trimEnd();
    assert.equal(first, `/*! ${pkg} ${packages[`node_modules/${pkg}`].version} */`,
      `${file}: run npm ci && npm run build:xterm in web/editor-bundle`);
  }
});
