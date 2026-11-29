// Tests for a notification's project icon (web/static/projecticon.js), which
// the page and the service worker both draw with.
// Run with `node --test web/`.
import test from "node:test";
import assert from "node:assert/strict";
import "./static/projecticon.js";

const { DASH_ICON, ICON_PX, iconURL, coverImage, drawInitial } = globalThis.ProjectIcon;

// A 2D context that records what is drawn.
function fakeContext() {
  const calls = [];
  const g = {
    calls, fills: [],
    fillRect: (...a) => { g.fills.push(g.fillStyle); calls.push(["fillRect", ...a]); },
    fillText: (...a) => { g.fills.push(g.fillStyle); calls.push(["fillText", ...a]); },
    drawImage: (...a) => calls.push(["drawImage", ...a]),
    measureText: () => ({ actualBoundingBoxAscent: 50, actualBoundingBoxDescent: 0 }),
  };
  return g;
}

test("the initial is dark on a light color and light on a dark one", () => {
  for (const [color, bg, text] of [["#f2c14e", "#f2c14e", "#1f2328"], ["#101722", "#101722", "#ffffff"], ["", "#6b7280", "#ffffff"], ["red", "#6b7280", "#ffffff"]]) {
    const g = fakeContext();
    drawInitial(g, "D", color);
    assert.deepEqual(g.fills, [bg, text], color);
    assert.deepEqual(g.calls[1], ["fillText", "D", ICON_PX / 2, ICON_PX / 2 + 25]);
  }
});

test("an image covers the square, cropped to it", () => {
  const g = fakeContext();
  coverImage(g, "img", 400, 200);
  assert.deepEqual(g.calls, [["drawImage", "img", -96, 0, 384, 192]]);
  const svg = fakeContext();
  coverImage(svg, "img", 0, 0); // an SVG with no size of its own
  assert.deepEqual(svg.calls, [["drawImage", "img", 0, 0, ICON_PX, ICON_PX]]);
});

test("an icon is drawn once, and is Dash's when it can't be", async () => {
  let draws = 0;
  const draw = async () => `data:${++draws}`;
  assert.equal(await iconURL("", "", "#000000", draw), DASH_ICON);
  assert.equal(await iconURL("/a.png", "A", "#000000", draw), "data:1");
  assert.equal(await iconURL("/a.png", "A", "#000000", draw), "data:1");
  assert.equal(draws, 1);
  assert.equal(await iconURL("", "B", "#000000", async () => { throw new Error("no canvas"); }), DASH_ICON);
});
