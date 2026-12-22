// Copies xterm.js and its fit addon from node_modules to
// web/static/vendor/xterm, as published: a first line names the package and
// version (../xtermvendor_test.mjs checks it against package-lock.json), and
// the source map comment goes, as the maps aren't shipped.
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";

const from = new URL("node_modules/@xterm/", import.meta.url);
const to = new URL("../static/vendor/xterm/", import.meta.url);

mkdirSync(to, { recursive: true });
for (const [pkg, file, out] of [
  ["xterm", "lib/xterm.js", "xterm.js"],
  ["xterm", "css/xterm.css", "xterm.css"],
  ["xterm", "LICENSE", "LICENSE"],
  ["addon-fit", "lib/addon-fit.js", "addon-fit.js"],
  ["addon-fit", "LICENSE", "LICENSE-addon-fit"],
]) {
  let text = readFileSync(new URL(`${pkg}/${file}`, from), "utf8");
  if (/\.(js|css)$/.test(out)) {
    const { version } = JSON.parse(readFileSync(new URL(`${pkg}/package.json`, from), "utf8"));
    text = `/*! @xterm/${pkg} ${version} */\n` + text.replace(/\n\/\/# sourceMappingURL=\S+\s*$/, "\n");
  }
  writeFileSync(new URL(out, to), text);
}
