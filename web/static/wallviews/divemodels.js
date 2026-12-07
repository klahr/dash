// The Dive wall view's models, built in code from boxes so there are no
// asset files: the boat, the descent line, the wreck, the sand, rocks,
// coral and kelp (each merged into one geometry with a colour per vertex),
// and the parts of a runner's boat, a diver and a fish (drawn instanced by
// divescene.js).
// The positions come from divelogic.js, so the points of interest sit on
// the wreck's parts.
import * as THREE from "../vendor/three/three.module.js";
import { BAR, BOAT, CHEST, LADDER, LINE, MAST, SEABED_Y, WRECK, WRECK_SLOTS, hash } from "./divelogic.js";

// ---- building with boxes ----

const UNIT = new THREE.BoxGeometry(1, 1, 1).toNonIndexed();
const UNIT_POS = UNIT.getAttribute("position").array;
const UNIT_NOR = UNIT.getAttribute("normal").array;

// Voxels collects boxes into one geometry with a colour per vertex.
export class Voxels {
  constructor() {
    this.pos = [];
    this.nor = [];
    this.col = [];
    this.base = new THREE.Matrix4(); // applied to every box added
  }

  // box adds a w×h×d box centred on (x, y, z), turned by rx, ry, rz
  // (radians) about its centre.
  box(x, y, z, w, h, d, color, { rx = 0, ry = 0, rz = 0 } = {}) {
    const m = new THREE.Matrix4().compose(
      new THREE.Vector3(x, y, z),
      new THREE.Quaternion().setFromEuler(new THREE.Euler(rx, ry, rz)),
      new THREE.Vector3(w, h, d),
    ).premultiply(this.base);
    const nm = new THREE.Matrix3().getNormalMatrix(m);
    const c = new THREE.Color(color);
    const v = new THREE.Vector3();
    for (let i = 0; i < UNIT_POS.length; i += 3) {
      v.set(UNIT_POS[i], UNIT_POS[i + 1], UNIT_POS[i + 2]).applyMatrix4(m);
      this.pos.push(v.x, v.y, v.z);
      v.set(UNIT_NOR[i], UNIT_NOR[i + 1], UNIT_NOR[i + 2]).applyMatrix3(nm).normalize();
      this.nor.push(v.x, v.y, v.z);
      this.col.push(c.r, c.g, c.b);
    }
    return this;
  }

  // span adds a box between two corners.
  span(x0, y0, z0, x1, y1, z1, color, turn) {
    return this.box((x0 + x1) / 2, (y0 + y1) / 2, (z0 + z1) / 2, Math.abs(x1 - x0), Math.abs(y1 - y0), Math.abs(z1 - z0), color, turn);
  }

  // within adds the boxes fn adds, moved by m.
  within(m, fn) {
    const was = this.base;
    this.base = was.clone().multiply(m);
    fn(this);
    this.base = was;
    return this;
  }

  geometry() {
    const g = new THREE.BufferGeometry();
    g.setAttribute("position", new THREE.Float32BufferAttribute(this.pos, 3));
    g.setAttribute("normal", new THREE.Float32BufferAttribute(this.nor, 3));
    g.setAttribute("color", new THREE.Float32BufferAttribute(this.col, 3));
    g.computeBoundingSphere();
    return g;
  }
}

// rng is a small seeded random generator, so the scenery is the same on
// every load.
export function rng(seed) {
  let s = hash(String(seed)) || 1;
  return () => {
    s ^= s << 13;
    s ^= s >>> 17;
    s ^= s << 5;
    return (s >>> 0) / 4294967296;
  };
}

const pick = (r, list) => list[Math.floor(r() * list.length)];

// ---- the boat and the line ----

// boat is the dive boat, at the surface. It is a separate geometry so the
// scene can rock it gently.
export function boat() {
  const v = new Voxels();
  const { x0, x1 } = BOAT;
  const W = 0xf4f1ea, RED = 0xc2412d, BLUE = 0x2563a8, WOOD = 0xb7835a, DARK = 0x1e3a5f, METAL = 0x9aa5b1;
  // The hull: red below the waterline, white above, a blue band.
  v.span(x0 + 0.5, -1.3, -1.5, x1 - 0.3, -0.4, 1.5, RED);
  v.span(x0, -0.4, -2, x1, 0.6, 2, W);
  v.span(x0, 0.15, -2.03, x1, 0.32, 2.03, BLUE);
  // The bow, stepping to a point.
  v.span(x0 - 1, -0.2, -1.4, x0, 0.75, 1.4, W);
  v.span(x0 - 1.8, 0.1, -0.8, x0 - 1, 0.9, 0.8, W);
  v.span(x0 - 2.3, 0.4, -0.3, x0 - 1.8, 1, 0.3, W);
  // The deck and its rails.
  v.span(x0, 0.6, -1.9, x1, 0.8, 1.9, WOOD);
  for (const z of [-1.95, 1.95]) v.span(x0, 0.8, z - 0.07, x1, 1, z + 0.07, W);
  // The cabin, with windows on both long sides and a blue roof.
  v.span(x0 + 1.5, 0.8, -1.4, x0 + 5.5, 2.6, 1.4, W);
  v.span(x0 + 1.3, 2.6, -1.6, x0 + 5.7, 2.85, 1.6, BLUE);
  for (const z of [-1.42, 1.42]) for (const x of [x0 + 2.3, x0 + 3.5, x0 + 4.7]) v.box(x, 1.95, z, 0.8, 0.55, 0.05, DARK);
  v.box(x0 + 5.52, 1.6, 0, 0.05, 1.4, 0.8, DARK); // the door
  // A rack of tanks behind the cabin.
  for (let i = 0; i < 4; i++) v.box(x0 + 6.4 + i * 0.45, 1.2, -1.3, 0.32, 0.8, 0.32, [0xffd23f, 0xe8e8e8, 0x3aa0ff, 0xe8e8e8][i]);
  // A bench down the middle of the deck.
  v.span(x1 - 5.2, 0.8, -0.3, x1 - 0.6, 1.05, 0.3, WOOD);
  // The pole on the roof for the diver-down flag (diveFlag).
  v.span(x0 + 3.45, 2.85, -0.05, x0 + 3.55, DIVE_FLAG.top + 0.1, 0.05, METAL);
  // The ladder at the stern.
  for (const z of [-0.35, 0.35]) v.span(LADDER.x - 0.05, LADDER.bottomY, LADDER.z + z - 0.05, LADDER.x + 0.05, LADDER.topY + 0.6, LADDER.z + z + 0.05, METAL);
  for (let y = LADDER.bottomY + 0.2; y < LADDER.topY + 0.4; y += 0.4) v.span(LADDER.x - 0.05, y - 0.03, LADDER.z - 0.35, LADDER.x + 0.05, y + 0.03, LADDER.z + 0.35, METAL);
  // A swim platform at the stern.
  v.span(x1, -0.1, -1.2, x1 + 0.4, 0.05, 1.2, WOOD);
  return v.geometry();
}

// DIVE_FLAG is where the dive boat's flag flies on its pole: x at the
// pole, its top edge at top, or at halfMast when the queue is paused.
export const DIVE_FLAG = { x: BOAT.x0 + 3.55, top: 4.5, halfMast: 3.65 };

// diveFlag is the diver-down flag, red with a white diagonal, its top edge
// at the origin and flying toward +x from the pole, so the scene can raise
// and lower it.
export function diveFlag() {
  const v = new Voxels();
  v.span(0, -0.8, -0.04, 1.2, 0, 0.04, 0xd7263d);
  for (let i = 0; i < 4; i++) v.box(0.15 + i * 0.3, -0.1 - i * 0.2, 0, 0.3, 0.16, 0.1, 0xffffff);
  return v.geometry();
}

// line is the buoy, the descent line down to its weight on the sand, and
// the safety stop's bar.
export function line() {
  const v = new Voxels();
  const ROPE = 0xf2efe6, ORANGE = 0xff7a1a, METAL = 0x8b95a1;
  v.box(LINE.x, 0.05, LINE.z, 0.9, 0.9, 0.9, ORANGE);
  v.span(LINE.x - 0.04, SEABED_Y, LINE.z - 0.04, LINE.x + 0.04, 0, LINE.z + 0.04, ROPE);
  v.box(LINE.x, SEABED_Y + 0.3, LINE.z, 0.7, 0.6, 0.7, 0x4b5563);
  // The bar, hung from the line by two short ropes.
  v.span(BAR.x0, BAR.y - 0.06, BAR.z - 0.06, BAR.x1, BAR.y + 0.06, BAR.z + 0.06, METAL);
  for (const x of [BAR.x0 + 0.3, BAR.x1 - 0.3]) v.span(x - 0.03, BAR.y, BAR.z - 0.03, x + 0.03, BAR.y + 2.2, BAR.z + 0.03, ROPE);
  v.span(BAR.x0 + 0.3, BAR.y + 2.17, BAR.z - 0.03, BAR.x1 - 0.3, BAR.y + 2.23, BAR.z + 0.03, ROPE);
  // A small tag at the stop: 5 m.
  v.box(LINE.x, BAR.y + 0.45, LINE.z + 0.06, 0.35, 0.5, 0.05, 0xffd23f);
  return v.geometry();
}

// ---- today's merges: the treasure chest ----
//
// The chest stands at the dive boat's stern (divelogic CHEST), up on a
// crate so it shows over the rail from below the surface. It is built
// round the middle of its rim, in its own units (the scene draws it at
// CHEST.scale, on the boat, so it rocks with it); the gold in it
// (chestCoin, chestGem, chestHeap) and the dashed outline of a usual day
// (chestDash) are drawn by the scene in the same units.

// treasureChest is the crate, the chest with its gold bands and lock, and
// its lid thrown open behind it. Its front is low, so the gold shows over
// it from below the surface.
export function treasureChest() {
  const v = new Voxels();
  const WOOD = 0x8a5428, DARK = 0x5a3418, GOLD = 0xf5c542, CRATE = 0xa9845a, IRON = 0x3b4048;
  const x = 0, z = 0, rimY = 0, deck = (BOAT.deckY - CHEST.rimY) / CHEST.scale;
  const hw = 0.75, hd = 0.4, base = rimY - 0.6, front = rimY - 0.2, back = rimY + 0.06;
  // The crate it stands on.
  v.span(x - 0.7, deck, z - 0.38, x + 0.7, base, z + 0.38, CRATE);
  for (const dx of [-0.7, 0.7]) v.span(x + dx - 0.04, deck, z + 0.38, x + dx + 0.04, base, z + 0.4, DARK);
  // The chest: a floor just below the rim, its walls round it, low at the
  // front.
  v.span(x - hw, base, z - hd, x + hw, front, z + hd, WOOD);
  v.span(x - hw, front, z - hd, x + hw, rimY - 0.02, z + hd - 0.12, WOOD);
  v.span(x - hw + 0.08, rimY - 0.04, z - hd + 0.08, x + hw - 0.08, rimY - 0.01, z + hd - 0.12, 0x2e1a0c);
  v.span(x - hw, rimY - 0.02, z - hd, x + hw, back, z - hd + 0.08, WOOD);
  for (const s of [-1, 1]) v.span(x + s * hw - 0.08, rimY - 0.02, z - hd, x + s * hw, rimY + 0.02, z + hd - 0.12, WOOD);
  // Gold bands down its front and over the back, a darker one along its
  // foot, and the lock.
  for (const dx of [-0.48, 0.48]) {
    v.span(x + dx - 0.06, base, z + hd - 0.02, x + dx + 0.06, front + 0.02, z + hd + 0.02, GOLD);
    v.span(x + dx - 0.06, base, z - hd - 0.02, x + dx + 0.06, back + 0.02, z - hd + 0.1, GOLD);
  }
  v.span(x - hw - 0.02, base, z - hd - 0.02, x + hw + 0.02, base + 0.08, z + hd + 0.02, DARK);
  v.box(x, front - 0.12, z + hd + 0.03, 0.18, 0.2, 0.06, GOLD);
  v.box(x, front - 0.16, z + hd + 0.07, 0.06, 0.08, 0.04, IRON);
  // The lid, hinged at the back and thrown open past upright.
  const a = 0.35; // its lean back from upright
  const lid = new THREE.Matrix4().makeTranslation(x, back, z - hd).multiply(new THREE.Matrix4().makeRotationX(-Math.PI / 2 - a));
  v.within(lid, (l) => {
    l.span(-hw, -0.02, 0, hw, 0.12, hd * 2, WOOD);
    l.span(-hw + 0.08, -0.08, 0.08, hw - 0.08, -0.02, hd * 2 - 0.08, DARK); // its inside, toward the camera
    for (const dx of [-0.48, 0.48]) l.span(dx - 0.06, -0.04, 0, dx + 0.06, 0.22, hd * 2 + 0.02, GOLD);
  });
  return v.geometry();
}

// chestCoin is a piece of gold in the chest: a chunky stack of coins, its
// middle at the origin.
export function chestCoin() {
  return new Voxels().box(0, 0, 0, 0.3, 0.12, 0.28, 0xf5c542).box(0, 0.065, 0, 0.22, 0.02, 0.2, 0xffe08a).geometry();
}

// chestGem is a gem: a cut stone, white so it takes its project's colour.
export function chestGem() {
  return new Voxels()
    .box(0, 0, 0, 0.26, 0.14, 0.26, 0xffffff, { ry: Math.PI / 4 })
    .box(0, 0.1, 0, 0.18, 0.08, 0.18, 0xffffff, { ry: Math.PI / 4 })
    .box(0, -0.1, 0, 0.14, 0.08, 0.14, 0xffffff, { ry: Math.PI / 4 })
    .geometry();
}

// chestHeap is the heap of gold past the cap: a stepped mound over the
// chest's opening, 1 high from its base at the origin, scaled to its
// height.
export function chestHeap() {
  const v = new Voxels();
  const GOLD = [0xf5c542, 0xe8b830, 0xffd65c];
  const steps = 5;
  for (let i = 0; i < steps; i++) {
    const k = 1 - i / steps;
    v.span(-CHEST.w / 2 * k, i / steps, -CHEST.d / 2 * k, CHEST.w / 2 * k, (i + 1) / steps, CHEST.d / 2 * k, GOLD[i % 3]);
  }
  return v.geometry();
}

// chestDash is one dash of the usual day's outline: along x, its middle at
// the origin.
export function chestDash() {
  return new THREE.BoxGeometry(0.14, 0.035, 0.035);
}

// ---- a runner's boat ----
//
// A runner's boat is a small tender, built at full size (FLEET.len long)
// with its waterline at y 0 and its bow toward −x, like the dive boat's.
// Its parts are separate so the scene can draw each only when it shows:
// the lights on their bar, the paused flag, the anchor down, the mooring.

export const TENDER = { half: 2.2, beam: 0.9, mastX: 0.2, mastTop: 3.9, barY: 2.3, barZ: 0.35, light: 0.56, gap: 0.6, perRow: 4 };

// tender is the hull, its little wheelhouse, the light bar and the mast.
export function tender() {
  const v = new Voxels();
  const { half: L, beam: B } = TENDER;
  const W = 0xf4f1ea, RED = 0xb83a2a, BLUE = 0x2f6fb0, DARK = 0x1e3a5f, METAL = 0x9aa5b1, GREY = 0x3b4048;
  v.span(-L + 0.4, -0.55, -B + 0.25, L - 0.2, 0, B - 0.25, RED);
  v.span(-L + 0.2, 0, -B, L, 0.55, B, W);
  v.span(-L + 0.2, 0.3, -B - 0.02, L, 0.42, B + 0.02, BLUE);
  // The bow, stepping to a point.
  v.span(-L - 0.4, 0.1, -B + 0.3, -L + 0.2, 0.65, B - 0.3, W);
  v.span(-L - 0.8, 0.3, -0.2, -L - 0.4, 0.75, 0.2, W);
  // The wheelhouse, its windows and roof.
  v.span(-0.7, 0.55, -B + 0.2, 0.9, 1.6, B - 0.2, W);
  v.span(-0.8, 1.6, -B + 0.1, 1.0, 1.72, B - 0.1, BLUE);
  for (const z of [-B + 0.19, B - 0.19]) v.box(0.1, 1.15, z, 1.1, 0.4, 0.04, DARK);
  v.box(-0.71, 1.15, 0, 0.04, 0.4, 0.9, DARK);
  // The light bar's post on the roof, toward the camera, and the mast.
  v.span(TENDER.mastX - 0.06, 1.72, TENDER.barZ - 0.06, TENDER.mastX + 0.06, TENDER.barY - TENDER.light / 2, TENDER.barZ + 0.06, GREY);
  v.span(TENDER.mastX - 0.05, 1.72, -0.25, TENDER.mastX + 0.05, TENDER.mastTop, -0.15, METAL);
  return v.geometry();
}

// tenderLight is one of a boat's slot lights: a lamp (white: it takes its
// instance's colour, lit or dim) on a dark plate, so a lit one stands out
// against the bright sky.
export function tenderLight() {
  const s = TENDER.light;
  return new Voxels().box(0, 0, 0, s, s, 0.08, 0x141c24).box(0, 0, 0.07, s * 0.62, s * 0.62, 0.12, 0xffffff).geometry();
}

// pausedFlag is the flag a paused runner's boat flies from its mast top:
// yellow with the two bars of a pause sign on both sides. It hangs from
// the origin (the mast) toward +x, so the scene can wave it.
export function pausedFlag() {
  const v = new Voxels();
  v.span(0, -0.7, -0.02, 1.0, 0, 0.02, 0xffc23d);
  for (const x of [0.36, 0.64]) v.span(x - 0.07, -0.56, -0.04, x + 0.07, -0.14, 0.04, 0x1d2430);
  return v.geometry();
}

// anchorDown is a paused boat's anchor line, straight down from the bow to
// the anchor hanging in the water below.
export function anchorDown() {
  const v = new Voxels();
  const ROPE = 0xf2efe6, IRON = 0x3b4048;
  const a = { x: -TENDER.half - 0.5, y: -4.2 };
  v.span(a.x - 0.04, a.y, -0.04, a.x + 0.04, 0.4, 0.04, ROPE);
  v.span(a.x - 0.09, a.y - 1.1, -0.09, a.x + 0.09, a.y, 0.09, IRON); // the shank
  v.span(a.x - 0.4, a.y - 0.25, -0.06, a.x + 0.4, a.y - 0.12, 0.06, IRON); // the stock
  v.span(a.x - 0.6, a.y - 1.2, -0.09, a.x + 0.6, a.y - 1.0, 0.09, IRON); // the arms
  for (const s of [-1, 1]) v.span(a.x + s * 0.6 - 0.09, a.y - 1.2, -0.09, a.x + s * 0.6 + 0.09, a.y - 0.75, 0.09, IRON); // the flukes
  return v.geometry();
}

// mooring is an offline boat's mooring: a buoy by the bow, toward the
// camera, a short line to it, and the buoy's own chain down.
export function mooring() {
  const v = new Voxels();
  const ROPE = 0xf2efe6, BUOY = 0xe8e8e8, BAND = 0x2563a8, IRON = 0x4b5563;
  const bx = -TENDER.half + 0.3, bz = TENDER.beam + 1.1;
  v.box(bx, 0.1, bz, 0.8, 0.7, 0.8, BUOY);
  v.box(bx, 0.15, bz, 0.84, 0.18, 0.84, BAND);
  v.span(bx - 0.03, 0.3, TENDER.beam, bx + 0.03, 0.36, bz - 0.4, ROPE);
  v.span(bx - 0.04, -3.5, bz - 0.04, bx + 0.04, -0.25, bz + 0.04, IRON);
  return v.geometry();
}

// ---- the wreck ----

const slot = (name) => WRECK_SLOTS.find((s) => s.name === name);

// wreck is the old ship on the sand, its parts where the points of interest
// are (divelogic.js WRECK_SLOTS).
export function wreck() {
  const v = new Voxels();
  const r = rng("wreck");
  const WOODS = [0x5b3a29, 0x6b4430, 0x4e3324, 0x74503a];
  const MOSS = [0x4f6b3a, 0x5d7d43, 0x3f5a35];
  const RUST = 0x8a4b2a, IRON = 0x3b4048, GOLD = 0xf5c542;
  const wood = () => (r() < 0.18 ? pick(r, MOSS) : pick(r, WOODS));
  const zb = WRECK.z - 3, zf = WRECK.z + 2.6; // the hull's back and front sides
  const y0 = SEABED_Y, deckY = -25.4;
  // The keel and the floor of the hull, half buried.
  for (let x = -3; x < 19; x += 1) v.span(x, y0, zb + 0.4, x + 1, y0 + 1.4, zf - 0.4, wood());
  // The sides, plank by plank; the front side is broken open at the cargo
  // hold and the galley so the work inside shows.
  for (let x = -3; x < 19; x += 1) {
    for (let y = y0 + 1; y < deckY; y += 0.75) {
      v.span(x, y, zb, x + 1, y + 0.75, zb + 0.4, wood());
      const hole = (x >= 8 && x < 13 && y > y0 + 2) || (x >= -1 && x < 2 && y > y0 + 2.5 && y < deckY - 1);
      if (!hole) v.span(x, y, zf - 0.4, x + 1, y + 0.75, zf, wood());
    }
  }
  // The deck: planks, missing over the cargo hold.
  for (let x = -3; x < 19; x += 1) {
    if (x >= 8 && x < 13) continue;
    if (r() < 0.12) continue; // a few rotted through
    v.span(x, deckY, zb, x + 1, deckY + 0.3, zf, wood());
  }
  // The bow rises to a point.
  for (let i = 0; i < 4; i++) {
    const w = (zf - zb) * (1 - i * 0.22);
    v.span(19 + i * 0.7, y0 + 0.6 + i * 0.4, WRECK.z - 0.2 - w / 2, 19.7 + i * 0.7, deckY + 0.8 + i * 0.3, WRECK.z - 0.2 + w / 2, wood());
  }
  v.box(23, deckY + 2.2, WRECK.z - 0.2, 3, 0.25, 0.25, wood(), { rz: 0.45 }); // the bowsprit
  // The stern and its rudder.
  v.span(-3.6, y0 + 0.5, zb + 0.3, -3, deckY + 0.8, zf - 0.3, wood());
  v.span(-4.2, y0 + 0.3, WRECK.z - 0.5, -3.6, y0 + 3.6, WRECK.z + 0.2, RUST);
  // The cabin on deck, with dark windows.
  const cb = slot("Cabin");
  v.span(cb.x - 2.5, deckY + 0.3, zb + 0.4, cb.x + 2.5, cb.y - 0.4, zf - 0.8, wood());
  v.span(cb.x - 2.8, cb.y - 0.4, zb + 0.2, cb.x + 2.8, cb.y - 0.1, zf - 0.6, pick(r, MOSS));
  for (const x of [cb.x - 1.4, cb.x, cb.x + 1.4]) v.box(x, deckY + 1.7, zf - 0.78, 0.6, 0.6, 0.06, 0x0b1a26);
  // The mast with a yard, a torn sail and its crow's nest.
  const ms = slot("Mast"), cn = slot("Crow's nest");
  for (let y = deckY; y < cn.y + 1.5; y += 1) v.span(MAST.x - 0.25, y, MAST.z - 0.25, MAST.x + 0.25, y + 1, MAST.z + 0.25, pick(r, WOODS));
  v.span(MAST.x - 2.2, ms.y + 1.6, MAST.z - 0.15, MAST.x + 2.2, ms.y + 1.85, MAST.z + 0.15, pick(r, WOODS));
  v.span(MAST.x + 0.5, ms.y - 1.4, MAST.z - 0.1, MAST.x + 2, ms.y + 1.6, MAST.z, 0xcfc3a3);
  v.span(MAST.x - 1.1, cn.y - 1.3, MAST.z - 1.1, MAST.x + 1.1, cn.y - 1, MAST.z + 1.1, pick(r, WOODS));
  for (const [dx, dz] of [[-1, -1], [1, -1], [-1, 1], [1, 1]]) v.box(MAST.x + dx, cn.y - 0.7, MAST.z + dz, 0.15, 0.6, 0.15, pick(r, WOODS));
  // The cannon deck: cannons poking out of the front.
  const cd = slot("Cannon deck");
  for (const dx of [-2.4, -0.8, 0.8, 2.4]) {
    v.span(cd.x + dx - 0.25, -27.2, zf - 0.2, cd.x + dx + 0.25, -26.7, zf + 0.9, IRON);
    v.box(cd.x + dx, -26.95, zf + 0.95, 0.35, 0.35, 0.1, 0x111111);
  }
  // The anchor on the sand, its chain running to the bow.
  const an = { ...slot("Anchor") };
  an.x -= 1.2; // beside its marker
  v.span(an.x - 0.15, y0 + 0.4, an.z - 0.15, an.x + 0.15, y0 + 2.6, an.z + 0.15, IRON);
  v.span(an.x - 1, y0 + 0.4, an.z - 0.15, an.x + 1, y0 + 0.7, an.z + 0.15, IRON);
  for (const s of [-1, 1]) v.span(an.x + s * 1 - 0.15, y0 + 0.4, an.z - 0.15, an.x + s * 1 + 0.15, y0 + 1.1, an.z + 0.15, IRON);
  v.span(an.x - 0.6, y0 + 2.3, an.z - 0.1, an.x + 0.6, y0 + 2.5, an.z + 0.1, IRON);
  for (let i = 0; i < 8; i++) {
    const t = i / 8;
    v.box(an.x + (20.5 - an.x) * t, y0 + 2.6 + (deckY - y0 - 2.6) * t * t, an.z + (WRECK.z + 1 - an.z) * t, 0.3, 0.2, 0.3, RUST, { ry: i * 0.8 });
  }
  // The treasure room: a chest of gold spilling onto the sand.
  const tr = slot("Treasure room");
  v.span(tr.x - 0.7, y0 + 0.3, tr.z - 0.45, tr.x + 0.7, y0 + 1.1, tr.z + 0.45, 0x7a4a24);
  v.span(tr.x - 0.75, y0 + 1.1, tr.z - 0.5, tr.x + 0.75, y0 + 1.35, tr.z + 0.1, 0x7a4a24, { rx: -0.6 });
  v.span(tr.x - 0.6, y0 + 1.0, tr.z - 0.35, tr.x + 0.6, y0 + 1.2, tr.z + 0.35, GOLD);
  for (let i = 0; i < 14; i++) v.box(tr.x - 1.2 + r() * 2.6, y0 + 0.35, tr.z + 0.6 + r() * 1.2, 0.2, 0.08, 0.2, GOLD, { ry: r() * 3 });
  // The galley: a pot and a stove inside the second hole.
  const gl = slot("Galley");
  v.span(gl.x - 0.6, y0 + 1.4, zf - 1.4, gl.x + 0.6, y0 + 2.4, zf - 0.5, IRON);
  v.box(gl.x, y0 + 2.7, zf - 0.95, 0.6, 0.5, 0.6, RUST);
  // Barrels and crates in the cargo hold.
  const ch = slot("Cargo hold");
  for (let i = 0; i < 6; i++) {
    const x = ch.x - 2 + (i % 3) * 1.4, z = zb + 1 + Math.floor(i / 3) * 1.2;
    if (i % 2) v.box(x, y0 + 1.9, z, 0.9, 1, 0.9, 0x9c6b3c, { ry: r() * 0.5 });
    else v.box(x, y0 + 1.9, z, 0.8, 1.1, 0.8, 0x6b4a2f);
  }
  return v.geometry();
}

// ---- the sand and what grows on it ----

// seabed is the sand: big flat tiles of a few sandy colours, slightly
// uneven, with rocks and coral.
export function seabed() {
  const v = new Voxels();
  const r = rng("sand");
  const SAND = [0xdcc48e, 0xd2b97f, 0xe3cf9c, 0xcdb377];
  for (let x = -70; x < 80; x += 3) {
    for (let z = -50; z < 80; z += 3) {
      const h = 0.4 + r() * 0.3;
      v.span(x, SEABED_Y - 1, z, x + 3, SEABED_Y - 1 + h + 0.6, z + 3, pick(r, SAND));
    }
  }
  // Rocks.
  const ROCK = [0x6b7280, 0x7c8591, 0x596270];
  for (let i = 0; i < 26; i++) {
    const x = -40 + r() * 100, z = -30 + r() * 40;
    if (Math.abs(x - WRECK.x) < 16 && Math.abs(z - WRECK.z) < 7) continue;
    const n = 2 + Math.floor(r() * 4);
    for (let k = 0; k < n; k++) {
      const s = 0.6 + r() * 1.4;
      v.box(x + (r() - 0.5) * 2, SEABED_Y + s / 2, z + (r() - 0.5) * 2, s, s * (0.6 + r() * 0.6), s, pick(r, ROCK), { ry: r() * 1.5 });
    }
  }
  // Coral: little branching stacks in bright colours.
  const CORAL = [0xff6f91, 0xff9671, 0xffc75f, 0xc34a9b, 0x9b5de5, 0x00c2a8];
  for (let i = 0; i < 40; i++) {
    const x = -30 + r() * 80, z = -20 + r() * 34;
    if (Math.abs(x - WRECK.x) < 13 && Math.abs(z - WRECK.z) < 4.5) continue;
    const c = pick(r, CORAL);
    let px = x, py = SEABED_Y + 0.3, pz = z;
    const n = 3 + Math.floor(r() * 5);
    for (let k = 0; k < n; k++) {
      v.box(px, py, pz, 0.35, 0.45, 0.35, c);
      py += 0.4;
      px += (r() - 0.5) * 0.5;
      pz += (r() - 0.5) * 0.5;
      if (r() < 0.35) v.box(px + 0.4, py - 0.2, pz, 0.35, 0.35, 0.35, c);
    }
  }
  return v.geometry();
}

// kelp is the stalks of kelp; the scene sways them in a shader, more the
// higher above the sand.
export function kelp() {
  const v = new Voxels();
  const r = rng("kelp");
  const GREEN = [0x2f8f46, 0x3fa34d, 0x2a7a3e, 0x5bb450];
  const spots = [];
  for (let i = 0; i < 34; i++) {
    const x = -45 + r() * 110, z = -28 + r() * 40;
    if (Math.abs(x - WRECK.x) < 15 && Math.abs(z - WRECK.z) < 6) continue;
    if (Math.abs(x - LINE.x) < 3 && Math.abs(z - LINE.z) < 3) continue;
    spots.push([x, z]);
  }
  for (const [x, z] of spots) {
    const n = 8 + Math.floor(r() * 18);
    let px = x, pz = z;
    for (let k = 0; k < n; k++) {
      const y = SEABED_Y + 0.3 + k * 0.55;
      v.box(px, y, pz, 0.3, 0.6, 0.3, pick(r, GREEN));
      if (k % 3 === 1) v.box(px + (k % 2 ? 0.35 : -0.35), y, pz, 0.45, 0.2, 0.12, pick(r, GREEN));
      px += (r() - 0.5) * 0.15;
      pz += (r() - 0.5) * 0.15;
    }
  }
  return v.geometry();
}

// ---- a point of interest's marker ----

// The markers' parts, drawn instanced with the project's colour: a post, a
// flag on it, and the lantern on top.
export function markerPost() {
  return new Voxels().span(-0.07, -1.6, -0.07, 0.07, 0.2, 0.07, 0x3b3b3b).span(-0.25, 0.15, -0.25, 0.25, 0.25, 0.25, 0x3b3b3b).geometry();
}
export function markerFlag() {
  return new Voxels().span(0.07, -0.55, -0.03, 1.0, -0.05, 0.03, 0xffffff).geometry();
}
export function markerLantern() {
  return new Voxels().box(0, 0.5, 0, 0.42, 0.5, 0.42, 0xffffff).geometry();
}

// ---- a diver ----
//
// A diver is built standing, facing +z, with its hips at the origin. Each
// part is its own geometry so the scene can colour it per diver (white
// parts take the instance's colour) and swing the legs.

export function diverParts() {
  const suit = new Voxels()
    .span(-0.25, 0, -0.15, 0.25, 0.66, 0.15, 0xffffff) // torso
    .box(-0.33, 0.36, 0.08, 0.14, 0.5, 0.14, 0xffffff, { rx: -0.7 }) // arms reaching forward
    .box(0.33, 0.36, 0.08, 0.14, 0.5, 0.14, 0xffffff, { rx: -0.7 })
    .geometry();
  const head = new Voxels().span(-0.16, 0.66, -0.16, 0.16, 0.98, 0.16, 0xffffff).geometry();
  const gear = new Voxels()
    .span(-0.17, 0.95, -0.17, 0.17, 1.02, 0.17, 0x16181d) // hood
    .span(-0.17, 0.78, 0.15, 0.17, 0.93, 0.2, 0x16181d) // mask frame
    .span(-0.13, 0.8, 0.19, 0.13, 0.91, 0.22, 0x8fe3ff) // mask glass
    .span(-0.05, 0.7, 0.16, 0.05, 0.77, 0.24, 0x16181d) // regulator
    .span(-0.26, 0.1, -0.16, 0.26, 0.2, 0.16, 0x16181d) // weight belt
    .box(-0.33, 0.12, 0.34, 0.14, 0.12, 0.14, 0x16181d) // gloves
    .box(0.33, 0.12, 0.34, 0.14, 0.12, 0.14, 0x16181d)
    .span(-0.06, 0.66, -0.5, 0.06, 0.78, -0.38, 0x7b8794) // tank valve
    .geometry();
  const tank = new Voxels().span(-0.14, 0.04, -0.5, 0.14, 0.66, -0.17, 0xffffff).geometry();
  const stripe = new Voxels()
    .span(-0.155, 0.4, -0.515, 0.155, 0.52, -0.155, 0xffffff) // the tank's band
    .span(-0.26, 0.48, -0.16, 0.26, 0.56, 0.16, 0xffffff) // a band across the chest
    .geometry();
  const leg = new Voxels().span(-0.1, -0.72, -0.11, 0.1, 0, 0.11, 0xffffff).geometry();
  const fin = new Voxels().span(-0.15, -1.25, -0.02, 0.15, -0.7, 0.05, 0xffffff).span(-0.11, -0.78, 0.05, 0.11, -0.7, 0.14, 0xffffff).geometry();
  return { suit, head, gear, tank, stripe, leg, fin };
}

// torchBeam is a running diver's torch: a cone from the hand, forward.
export function torchBeam() {
  const g = new THREE.CylinderGeometry(1.1, 0.07, 5, 10, 1, true);
  g.rotateX(Math.PI / 2);
  g.translate(0, 0, 2.5);
  return g;
}

// slate is the dive slate a diver whose checks run holds up: a pale board
// in a dark frame, a green ✓ on both faces so it reads from either side,
// centred on the origin and facing ±z.
export function slate() {
  const v = new Voxels()
    .span(-0.27, -0.2, -0.025, 0.27, 0.2, 0.025, 0x16181d) // the frame
    .span(-0.24, -0.17, -0.032, 0.24, 0.17, 0.032, 0xf2efe2); // the board
  for (const z of [-0.04, 0.04]) {
    v.box(-0.08, -0.03, z, 0.06, 0.17, 0.012, 0x2fbf5a, { rz: 0.75 }) // the ✓'s short stroke
      .box(0.05, 0.02, z, 0.06, 0.32, 0.012, 0x2fbf5a, { rz: -0.6 }); // and its long one
  }
  return v.geometry();
}

// liftBag is a failed diver's orange marker buoy and its line down.
export function liftBag() {
  return new Voxels()
    .span(-0.22, 0, -0.22, 0.22, 1.7, 0.22, 0xff7a1a)
    .span(-0.24, 1.2, -0.24, 0.24, 1.35, 0.24, 0xffffff) // a reflective band
    .span(-0.03, -0.9, -0.03, 0.03, 0, 0.03, 0xffffff)
    .geometry();
}

// catchBag is the mesh of a diver's catch bag at size 1, hanging from the
// origin: a drawstring and a loop on top, a net of thin cords around the
// space below (y 0 … −1, 0.76 wide, 0.56 deep) where its items go.
export const CATCH = { w: 0.76, d: 0.56, h: 1 };
export function catchBag() {
  const v = new Voxels();
  const ROPE = 0xe9dfbf, NET = 0xd8c99a;
  const t = 0.035, hw = CATCH.w / 2, hd = CATCH.d / 2, top = -0.12;
  // The loop it hangs by, and the cinched neck.
  v.span(-0.03, top, -0.03, 0.03, 0, 0.03, ROPE);
  v.span(-0.2, top - 0.06, -0.14, 0.2, top, 0.14, ROPE);
  // The net: rings round it, and cords down each face and corner.
  for (const y of [top - 0.1, -0.42, -0.72, -CATCH.h + 0.02]) {
    v.span(-hw, y - t / 2, hd - t, hw, y + t / 2, hd, NET);
    v.span(-hw, y - t / 2, -hd, hw, y + t / 2, -hd + t, NET);
    v.span(-hw, y - t / 2, -hd, -hw + t, y + t / 2, hd, NET);
    v.span(hw - t, y - t / 2, -hd, hw, y + t / 2, hd, NET);
  }
  for (const x of [-hw, -hw / 3, hw / 3, hw - t]) {
    v.span(x, -CATCH.h, hd - t, x + t, top - 0.06, hd, NET);
    v.span(x, -CATCH.h, -hd, x + t, top - 0.06, -hd + t, NET);
  }
  for (const z of [-hd / 3, hd / 3]) {
    v.span(-hw, -CATCH.h, z, -hw + t, top - 0.06, z + t, NET);
    v.span(hw - t, -CATCH.h, z, hw, top - 0.06, z + t, NET);
  }
  // The bottom, a little closer knit.
  for (const x of [-hw / 2, 0, hw / 2]) v.span(x - t / 2, -CATCH.h, -hd, x + t / 2, -CATCH.h + t, hd, NET);
  return v.geometry();
}

// catchItem is one item in a catch bag, a little rounded lump; white, so
// it takes its instance's colour.
export function catchItem() {
  return new Voxels().box(0, 0, 0, 1, 0.8, 0.8, 0xffffff).box(0, 0, 0, 0.8, 1, 0.8, 0xffffff).box(0, 0, 0, 0.8, 0.8, 1, 0xffffff).geometry();
}

// fish is a small blocky fish facing +z; white parts take its colour.
export function fish() {
  return new Voxels()
    .span(-0.08, -0.15, -0.28, 0.08, 0.15, 0.28, 0xffffff)
    .span(-0.09, -0.06, 0.05, 0.09, 0.06, 0.12, 0x222222) // a dark band
    .span(-0.03, -0.13, -0.46, 0.03, 0.13, -0.28, 0xffffff) // tail
    .span(-0.09, 0.03, 0.17, 0.09, 0.08, 0.22, 0x111111) // eyes
    .geometry();
}
