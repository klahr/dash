// The Dive wall view's decisions, apart from its drawing (dive.js,
// divescene.js), so Node tests can check them (web/divelogic_test.mjs):
// where each project's point of interest is on the wreck, where each task's
// diver should be for its state, the path a diver swims from where it is to
// there, and the HUD's counts. Pure: no Three.js, no DOM.
//
// The world, in metres: y is up, the water's surface is y = 0 and the sand
// y = −30. The boat floats at the left, the wreck lies on the sand at the
// right, and the camera looks at both from the front (+z).

export const SURFACE_Y = 0;
export const SEABED_Y = -30;
export const SAFETY_Y = -5; // the safety stop

// The boat: its hull runs along x, the stern (with the ladder) faces the wreck.
export const BOAT = { x0: -20, x1: -8, z: 0, halfWidth: 2, deckY: 0.8 };
export const LADDER = { x: -7.5, z: 0, bottomY: -1.6, topY: BOAT.deckY };
// The descent line hangs from a buoy beside the boat down to the sand; the
// safety stop's bar hangs off it at SAFETY_Y.
export const LINE = { x: -3.5, z: 3 };
export const BAR = { x0: -7, x1: 0, y: SAFETY_Y, z: 3 };
export const WRECK = { x: 8, z: -1 };

// The points of interest on the wreck, in the order a project's hash picks
// them. Past these, projects get a spot on the sand around the wreck.
export const WRECK_SLOTS = [
  { name: "Bow", x: 18.5, y: -24.6, z: -0.6 },
  { name: "Cabin", x: 4.5, y: -22.4, z: -1 },
  { name: "Cargo hold", x: 10.5, y: -26, z: 0.4 },
  { name: "Mast", x: 9.5, y: -20.5, z: -0.9 },
  { name: "Anchor", x: 22.5, y: -29, z: 3 },
  { name: "Cannon deck", x: 14, y: -26.6, z: 2.6 },
  { name: "Treasure room", x: 7, y: -28.4, z: 3.2 },
  { name: "Rudder", x: -5, y: -27.4, z: -1 },
  { name: "Galley", x: 0.5, y: -26.4, z: 2.4 },
  { name: "Crow's nest", x: 9.5, y: -15.6, z: -0.9 },
];
// The mast stands behind its two points of interest.
export const MAST = { x: 9.5, z: -2 };

// ---- hashing ----

// hash is a string's FNV-1a hash, an unsigned 32-bit number: the same id
// gives the same layout and look on every TV and after every reload.
export function hash(s) {
  let h = 0x811c9dc5;
  for (let i = 0; i < s.length; i++) {
    h ^= s.charCodeAt(i);
    h = Math.imul(h, 0x01000193);
  }
  return h >>> 0;
}

// unit is a number in [0, 1) from a string and a salt, for small stable
// variations.
export const unit = (s, salt = "") => hash(salt + ":" + s) / 4294967296;

// ---- colours ----

// A project without a colour gets one of these, by its id.
export const FALLBACK_COLORS = ["#ff8a3d", "#ffd23f", "#4fd1c5", "#f472b6", "#a78bfa", "#60a5fa", "#84cc16", "#fb7185"];

// colorOf is a project's colour as a number (0xrrggbb): its own, else a
// stable one from FALLBACK_COLORS.
export function colorOf(color, id) {
  const m = /^#?([0-9a-f]{6})$/i.exec(color || "");
  if (m) return parseInt(m[1], 16);
  return parseInt(FALLBACK_COLORS[hash(id || "") % FALLBACK_COLORS.length].slice(1), 16);
}

const SUITS = [0x1d2430, 0x223a5e, 0x2e2e38, 0x14424a, 0x3a2346];
const SKINS = [0xf1c27d, 0xe0ac69, 0xc68642, 0x8d5524, 0xffdbac, 0x5c3a21];
const TANKS = [0xe8e8e8, 0xffd23f, 0x3aa0ff, 0xff5a5a, 0x9be15d];
const FINS = [0x111111, 0xffd23f, 0x2b7fff, 0xff7a1a, 0x22c55e];

// diverLook is how a task's diver looks, varied by its id: the colours of
// its wetsuit, skin, tank and fins, its size, and a phase that keeps
// divers from bobbing in step.
export function diverLook(id) {
  const h = hash(id);
  return {
    suit: SUITS[h % SUITS.length],
    skin: SKINS[(h >>> 4) % SKINS.length],
    tank: TANKS[(h >>> 8) % TANKS.length],
    fins: FINS[(h >>> 12) % FINS.length],
    scale: 0.92 + ((h >>> 16) % 17) / 100, // 0.92 … 1.08
    phase: ((h >>> 20) % 1000) / 1000 * Math.PI * 2,
  };
}

// ---- the points of interest ----

// seabedSpot is the k-th spot on the sand around the wreck, past the wreck's
// own slots: rings of 16, each a little wider.
export function seabedSpot(k) {
  const ring = Math.floor(k / 16), i = k % 16;
  const a = (i / 16) * Math.PI * 2 + ring * 0.2;
  return { name: "Seabed", x: WRECK.x + Math.cos(a) * (19 + ring * 6), y: SEABED_Y + 0.6, z: WRECK.z + Math.sin(a) * (10 + ring * 4) };
}

// layoutPOIs places each project (the wall data's projects: id, name,
// color) at a point of interest: the wreck's slots first, then the sand
// around it. A project's slot comes from its id's hash, and projects are
// placed in the order of their ids, so the layout is the same on every load
// of the same projects. Returns a Map from project id to { id, name, color,
// place, x, y, z }.
export function layoutPOIs(projects) {
  const list = [...(projects || [])].filter((p) => p && p.id).sort((a, b) => (a.id < b.id ? -1 : a.id > b.id ? 1 : 0));
  const out = new Map();
  const taken = new Set();
  const n = WRECK_SLOTS.length;
  const pick = (start, size, ok) => {
    for (let i = 0; i < size; i++) if (ok((start + i) % size)) return (start + i) % size;
    return -1;
  };
  let extra = 0;
  const seabedCount = Math.max(16, list.length - n);
  const takenSea = new Set();
  for (const p of list) {
    const h = hash(p.id);
    let spot;
    if (taken.size < n) {
      const i = pick(h % n, n, (j) => !taken.has(j));
      taken.add(i);
      spot = WRECK_SLOTS[i];
    } else {
      let k = pick(h % seabedCount, seabedCount, (j) => !takenSea.has(j));
      if (k < 0) k = seabedCount + extra++;
      takenSea.add(k);
      spot = seabedSpot(k);
    }
    out.set(p.id, { id: p.id, name: p.name || "Project", color: colorOf(p.color, p.id), place: spot.name, x: spot.x, y: spot.y, z: spot.z });
  }
  return out;
}

// ---- where each diver goes ----

// The poses a diver takes. A pose says how its body lies and moves; the
// scene draws it.
export const POSE = {
  sit: "sit", // on the boat
  float: "float", // upright, finning gently
  hold: "hold", // upright, holding the line
  swim: "swim", // flat, kicking
  work: "work", // head down at its point of interest
  // Upright at its point of interest, still, holding up a slate with a ✓:
  // its Claude run is done and the project's checks run (task.checking).
  check: "check",
  limp: "limp", // on its back, still
  climb: "climb", // on the ladder
  roll: "roll", // the backward roll off the boat
};

// onBoat says whether a state's diver is out of the water.
export const onBoat = (state) => state === "draft" || state === "merged";

// entersFromBoat says whether a task that turns up in this state since the
// last poll rolls in off the boat (and, running, descends to its project),
// rather than fading in where it belongs. A task that starts at once is
// often running by the next poll, never seen queued.
export const entersFromBoat = (state) => state === "queued" || state === "blocked" || state === "running";

// order sorts a group's tasks so each keeps its place as others come and go:
// oldest first, then by id.
function order(a, b) {
  const sa = Date.parse(a.since) || 0, sb = Date.parse(b.since) || 0;
  if (sa !== sb) return sa - sb;
  return a.id < b.id ? -1 : a.id > b.id ? 1 : 0;
}

// ---- buddy teams ----
//
// Tasks with the same goal, or else the same parent, dive as a buddy team:
// they keep together where they are, and a short slack line joins each to
// the next in the water. Goal and parent are opaque ids (also in public
// mode), so a team needs no names.

// teamOf is a task's buddy team: its goal's, else its parent's, else "".
export function teamOf(t) {
  if (t?.goal) return "goal:" + t.goal;
  if (t?.parent) return "parent:" + t.parent;
  return "";
}

// teamOrder sorts a group's tasks by cmp, then pulls each team's members
// up behind its first one, so buddies get neighbouring spots. A task with
// no team, or alone in the group, keeps the place cmp gives it, and a buddy
// joining or leaving moves only the divers after it, as any arrival does.
// keyOf is a task's team within the group. Returns the sorted list and,
// for each task id, its team's first member and its place in the team.
function teamOrder(list, cmp, keyOf = teamOf) {
  list.sort(cmp);
  const first = new Map(), at = new Map();
  list.forEach((t, i) => {
    const k = keyOf(t) || "#" + t.id;
    if (!first.has(k)) first.set(k, { i, id: t.id });
    at.set(t.id, { key: k, first: first.get(k).i, i });
  });
  list.sort((a, b) => at.get(a.id).first - at.get(b.id).first || at.get(a.id).i - at.get(b.id).i);
  const team = new Map(), seen = new Map();
  for (const t of list) {
    const k = at.get(t.id).key, n = seen.get(k) || 0;
    seen.set(k, n + 1);
    team.set(t.id, { lead: first.get(k).id, k: n });
  }
  return team;
}

// The order buddy lines run through the places, so a team spread over
// several runs the way the dive goes.
const GROUP_RANK = { queued: 0, blocked: 1, running: 2, stop: 3, failed: 4 };

// buddyLinks are the buddy lines to draw: pairs [id, id] of neighbours in a
// team, each member to the next by where it is (targets()'s group and slot),
// not every pair. Divers on the boat, or hidden, have none.
export function buddyLinks(tasks, tgts) {
  const teams = new Map();
  for (const t of tasks || []) {
    const k = teamOf(t), g = t && tgts.get(t.id);
    if (!k || !g || g.hidden || onBoat(g.state)) continue;
    if (!teams.has(k)) teams.set(k, []);
    teams.get(k).push({ id: t.id, g });
  }
  const rank = (g) => GROUP_RANK[g.group.split(":")[0]] ?? 9;
  const out = [];
  for (const list of teams.values()) {
    list.sort((a, b) => rank(a.g) - rank(b.g) || (a.g.group < b.g.group ? -1 : a.g.group > b.g.group ? 1 : 0) || a.g.slot - b.g.slot);
    for (let i = 1; i < list.length; i++) out.push([list[i - 1].id, list[i].id]);
  }
  return out;
}

// teamSizes is how many tasks are in each team, by teamOf.
export function teamSizes(tasks) {
  const n = new Map();
  for (const t of tasks || []) {
    const k = teamOf(t);
    if (k) n.set(k, (n.get(k) || 0) + 1);
  }
  return n;
}

// ROPE is a buddy line: as long as it runs whole (m), the stub each end
// keeps when its buddies are farther apart, and how much it sags when slack.
export const ROPE = { max: 3.6, stub: 0.6, sag: 0.45 };

// ropeSpans are the parts of the line between two buddies dist apart that
// show, as [from, to] along it (0 at one diver, 1 at the other): all of it
// up to ROPE.max; past that it parts in the middle and each half shrinks,
// as the buddies draw apart, to a stub, so it never stretches across the
// scene and never jumps.
export function ropeSpans(dist) {
  if (!(dist > 0.01)) return [];
  if (dist <= ROPE.max) return [[0, 1]];
  const half = Math.max(ROPE.stub, ROPE.max / 2 - (dist - ROPE.max)) / dist;
  return [[0, half], [1 - half, 1]];
}

// ropeSag is how far the middle of a line between buddies dist apart hangs
// below the straight: slack when they are close, nearly taut at ROPE.max.
export const ropeSag = (dist) => Math.max(0.06, ROPE.sag * (1 - dist / (ROPE.max * 1.15)));

// ropePoint is the point s (0…1) along a line from a to b that sags by sag.
export function ropePoint(a, b, s, sag) {
  return { x: a.x + (b.x - a.x) * s, y: a.y + (b.y - a.y) * s - sag * 4 * s * (1 - s), z: a.z + (b.z - a.z) * s };
}

// Where divers on the boat sit: kitting up on its edges (drafts, the side
// toward the camera first), and on the deck's bench (merged).
export const EDGE_SPOTS = 24;
export const DECK_SPOTS = 18;

function edgeSpot(i) {
  const side = i % 2 === 0 ? 1 : -1;
  const k = Math.floor(i / 2);
  return { x: BOAT.x0 + 1.6 + k * 0.85, y: BOAT.deckY + 0.35, z: side * (BOAT.halfWidth + 0.05), yaw: side > 0 ? Math.PI : 0, side };
}

// The seats start forward of the stern, where the treasure chest stands.
function deckSpot(i) {
  const row = i % 3, k = Math.floor(i / 3);
  return { x: BOAT.x1 - 2.2 - k * 0.85, y: BOAT.deckY + 0.1, z: (row - 1) * 1.1, yaw: 0 };
}

// failedSpot: failed divers float at the surface between the boat and above
// the wreck, spread by id so their lift bags stand apart.
function failedSpot(id, i) {
  return { x: -1 + unit(id, "fx") * 22, y: SURFACE_Y - 0.9, z: 1 + ((i * 3.7 + unit(id, "fz") * 6) % 7), yaw: unit(id, "fy") * Math.PI * 2 };
}

// targets is where each task's diver should be: a Map from task id to
// { state, pose, x, y, z, yaw, hidden }. pois is layoutPOIs' map. A diver
// on a full boat is hidden (the boat's label counts it).
export function targets(tasks, pois) {
  const groups = new Map();
  const add = (key, t) => {
    if (!groups.has(key)) groups.set(key, []);
    groups.get(key).push(t);
  };
  for (const t of tasks || []) {
    if (!t || !t.id) continue;
    // Review and merging divers share the safety stop: nobody surfaces
    // before its task is merged.
    const key = t.state === "running" ? "running:" + t.project_id : t.state === "review" || t.state === "merging" ? "stop" : t.state;
    add(key, t);
  }
  const out = new Map();
  let group = "", slot = 0;
  const put = (t, spot, pose, extra = {}) => out.set(t.id, { state: t.state, pose, x: spot.x, y: spot.y, z: spot.z, yaw: spot.yaw || 0, group, slot, ...extra });
  for (const [key, list] of groups) {
    // At the stop, merging divers hang at the ladder's end of the bar. On
    // the boat the seats go side to side, so teams make no difference
    // there; in the water buddies take neighbouring spots.
    const stop = key === "stop";
    const cmp = stop ? (a, b) => (a.state === b.state ? order(a, b) : a.state === "merging" ? -1 : 1) : order;
    let team = new Map();
    if (onBoat(key)) list.sort(cmp);
    else team = teamOrder(list, cmp, stop ? (t) => teamOf(t) && t.state + "|" + teamOf(t) : teamOf);
    group = key;
    list.forEach((t, i) => {
      slot = i;
      const n = list.length;
      switch (key.split(":")[0]) {
        case "draft":
          put(t, edgeSpot(Math.min(i, EDGE_SPOTS - 1)), POSE.sit, { hidden: i >= EDGE_SPOTS });
          break;
        case "merged":
          put(t, deckSpot(Math.min(i, DECK_SPOTS - 1)), POSE.sit, { hidden: i >= DECK_SPOTS });
          break;
        case "queued": {
          // Floating near the surface around the top of the line.
          const ring = Math.floor(i / 8), a = (i % 8) / 8 * Math.PI * 2 + ring * 0.4;
          const r = 1.6 + ring * 1.1;
          put(t, { x: LINE.x + Math.cos(a) * r, y: -1.6 - ring * 0.5, z: LINE.z + Math.sin(a) * r, yaw: -a + Math.PI / 2 }, POSE.float);
          break;
        }
        case "blocked":
          // Holding on to the line, one below the other.
          put(t, { x: LINE.x + (i % 2 ? -0.45 : 0.45), y: -2.2 - i * 0.9, z: LINE.z + 0.2, yaw: i % 2 ? Math.PI / 2 : -Math.PI / 2 }, POSE.hold);
          break;
        case "running": {
          const poi = pois.get(t.project_id) || { x: WRECK.x, y: SEABED_Y + 2, z: WRECK.z };
          const ring = Math.floor(i / 6), per = Math.min(6, n - ring * 6);
          const a = ((i % 6) / per) * Math.PI * 2 + unit(t.project_id || "", "poi") * Math.PI * 2;
          const r = 1.7 + ring * 1.2;
          const x = poi.x + Math.cos(a) * r, z = poi.z + Math.sin(a) * r;
          // Facing the point of interest.
          put(t, { x, y: poi.y + 0.6 + ring * 0.8, z, yaw: Math.atan2(poi.x - x, poi.z - z) }, t.checking ? POSE.check : POSE.work);
          break;
        }
        case "stop": {
          // Hanging on the safety stop's bar, a second row below when it's
          // full; merging divers first, at the end nearest the ladder.
          const per = 8, row = Math.floor(i / per), k = i % per;
          const x = BAR.x0 + 0.5 + k * ((BAR.x1 - BAR.x0 - 1) / (per - 1));
          put(t, { x, y: BAR.y - 0.9 - row * 1.4, z: BAR.z + (k % 2 ? 0.5 : -0.5) + row * 0.6, yaw: 0 }, POSE.hold);
          break;
        }
        case "failed": {
          // A failed team floats together, in a row from its first member's
          // spot (which is where it would float alone).
          const m = team.get(t.id);
          const lead = m && m.k ? failedSpot(m.lead, i - m.k) : failedSpot(t.id, i);
          put(t, m && m.k ? { ...lead, x: lead.x + m.k * 1.8, z: lead.z + (m.k % 2 ? 0.5 : 0) } : lead, POSE.limp);
          break;
        }
        default:
          put(t, { x: LINE.x + 2, y: -1.5, z: LINE.z + 2 }, POSE.float);
      }
    });
  }
  return out;
}

// ---- paths ----
//
// A path is the way a diver goes from where it is to its target: a list of
// legs, each { from, to, pose, dur (s), roll }. The scene samples it each
// frame (samplePath). A state change starts a new path from wherever the
// diver is, so it never jumps.

export const SPEED = { swim: 2.2, rise: 0.9, climb: 0.7, walk: 1 };
const ROLL_S = 1.8;
// The pause on the safety stop's bar of a diver that goes past it on the
// way up, and where on the bar (the end nearest the ladder).
export const STOP_S = 5;
const STOP_SPOT = { x: BAR.x0 + 0.5, y: BAR.y - 0.9, z: BAR.z };

const dist = (a, b) => Math.hypot(b.x - a.x, b.y - a.y, b.z - a.z);
const pt = (p) => ({ x: p.x, y: p.y, z: p.z });

// planPath is the path from a diver at `from` (a point; fromState its state
// before) to `to` (a target from targets()). With reducedMotion the backward
// roll is a plain move.
export function planPath(from, fromState, to, { reducedMotion = false } = {}) {
  const legs = [];
  let at = pt(from);
  const go = (p, pose, speed, extra = {}) => {
    const d = dist(at, p);
    if (d < 0.01 && !extra.dur) return;
    legs.push({ from: at, to: pt(p), pose, dur: extra.dur || Math.max(0.6, d / speed), roll: !!extra.roll });
    at = pt(p);
  };
  // The ascent from deep: up the line to below the bar, onto it, and a
  // pause there before going on up.
  const safetyStop = () => {
    go({ x: LINE.x + 0.7, y: SAFETY_Y - 5, z: LINE.z + 0.3 }, POSE.swim, SPEED.swim * 0.7);
    go(STOP_SPOT, POSE.swim, SPEED.rise);
    go(STOP_SPOT, POSE.hold, SPEED.rise, { dur: STOP_S });
  };
  const wasOnBoat = onBoat(fromState) || (from.y > SURFACE_Y + 0.3 && fromState !== "failed");
  const toBoat = onBoat(to.state);
  if (wasOnBoat && !toBoat) {
    // Off the boat: a backward roll from the edge into the water.
    const side = at.z >= BOAT.z ? 1 : -1;
    const edge = { x: at.x, y: BOAT.deckY + 0.35, z: BOAT.z + side * (BOAT.halfWidth + 0.05) };
    go(edge, POSE.sit, SPEED.walk);
    go({ x: at.x, y: -1.4, z: edge.z + side * 2.4 }, reducedMotion ? POSE.float : POSE.roll, SPEED.swim, { dur: ROLL_S, roll: !reducedMotion });
  } else if (!wasOnBoat && toBoat) {
    // Back on board: from deep, up the line and a stop on the bar first;
    // then to the foot of the ladder, up it, and to its seat.
    if (at.y < SAFETY_Y - 2) safetyStop();
    go({ x: LADDER.x + 0.4, y: LADDER.bottomY, z: LADDER.z }, POSE.swim, SPEED.swim);
    go({ x: LADDER.x + 0.4, y: LADDER.topY + 0.4, z: LADDER.z }, POSE.climb, SPEED.climb);
    go(to, POSE.sit, SPEED.walk);
    return legs;
  } else if (wasOnBoat && toBoat) {
    go(to, POSE.sit, SPEED.walk);
    return legs;
  }
  // In the water.
  if (to.state === "failed") {
    go(to, POSE.limp, SPEED.rise);
    return legs;
  }
  const deep = (p) => p.y < SAFETY_Y - 3;
  if (deep(to) && !deep(at)) {
    // The descent: along the line, then over to the point of interest.
    go({ x: LINE.x + 0.7, y: Math.min(at.y, -2), z: LINE.z + 0.3 }, POSE.swim, SPEED.swim);
    go({ x: LINE.x + 0.7, y: Math.max(to.y + 4, SEABED_Y + 4), z: LINE.z + 0.3 }, POSE.swim, SPEED.swim);
  } else if (!deep(to) && deep(at)) {
    // The ascent: up the line to the safety stop. A diver going on above it
    // (requeued, blocked) waits on the bar first.
    if (to.y > SAFETY_Y + 1) safetyStop();
    else go({ x: LINE.x + 0.7, y: SAFETY_Y - 5, z: LINE.z + 0.3 }, POSE.swim, SPEED.swim * 0.7);
  }
  go(to, POSE.swim, SPEED.swim);
  return legs;
}

// leaving is the path of a task that left the list: it swims off the side
// of the scene it is nearer, at its depth (or rolls in from the boat first).
export function leavingPath(from, fromState, opts = {}) {
  const side = from.x < WRECK.x - 6 ? -1 : 1;
  const away = { state: "queued", x: side * 70, y: Math.min(from.y, -2), z: from.z - 10 };
  return planPath(from, fromState, away, opts);
}

const smooth = (t) => t * t * (3 - 2 * t);
const easeIn = (t) => t * t;
const easeOut = (t) => 1 - (1 - t) * (1 - t);

// pathDuration is how long a path takes, in seconds.
export const pathDuration = (legs) => legs.reduce((s, l) => s + l.dur, 0);

// samplePath is where a diver on a path is t seconds after it started:
// { x, y, z, pose, roll (0…1 through a roll leg, else 0), dx, dz (its
// heading), done }. The legs ease in at the start and out at the end.
export function samplePath(legs, t) {
  if (!legs.length) return null;
  let left = Math.max(0, t);
  for (let i = 0; i < legs.length; i++) {
    const l = legs[i];
    if (left <= l.dur || i === legs.length - 1) {
      const u = Math.min(1, left / l.dur);
      const first = i === 0, last = i === legs.length - 1;
      const e = l.roll ? smooth(u) : first && last ? smooth(u) : first ? easeIn(u) : last ? easeOut(u) : u;
      const p = {
        x: l.from.x + (l.to.x - l.from.x) * e,
        y: l.from.y + (l.to.y - l.from.y) * e,
        z: l.from.z + (l.to.z - l.from.z) * e,
      };
      // A roll arcs up and out before it drops.
      if (l.roll) p.y += Math.sin(u * Math.PI) * 0.8;
      return { ...p, pose: l.pose, roll: l.roll ? u : 0, dx: l.to.x - l.from.x, dz: l.to.z - l.from.z, dy: l.to.y - l.from.y, done: last && u >= 1 };
    }
    left -= l.dur;
  }
  return null;
}

// ---- after merging ----

// A merged diver sits on deck for a while, then fades out.
export const MERGED_STAY_MS = 20 * 60 * 1000;
export const MERGED_FADE_MS = 60 * 1000;

// mergedFade is how visible a merged diver is (1 … 0), since its merge.
export function mergedFade(since, now) {
  const age = now - (Date.parse(since) || now);
  if (age <= MERGED_STAY_MS) return 1;
  return Math.max(0, 1 - (age - MERGED_STAY_MS) / MERGED_FADE_MS);
}

// ---- what a working diver says ----
//
// A working diver's speech bubble holds an icon for what its agent is
// doing: /api/wall running[]'s activity_kind (agent.ActivityKind), which
// public mode keeps too.

export const SAY_KINDS = ["edit", "read", "search", "test", "build", "shell", "git", "web", "think", "task"];
// How long a bubble stays up after the agent's latest tool call.
export const SAY_MS = 15 * 1000;

// speechOf is what a running task's diver says: { kind, at (ms) }, or null
// when it isn't running, its agent's kind is unknown, or nothing happened
// for SAY_MS. run is the task's running[] entry. A diver whose checks run
// (task.checking) shows a flask for as long as they do, with checking set:
// its agent is quiet, but Dash is at work.
export function speechOf(task, run, now) {
  if (task?.state === "running" && task.checking) {
    return { kind: "test", at: Date.parse(run?.activity_at) || Date.parse(task.since) || now, checking: true };
  }
  if (task?.state !== "running" || !run || !SAY_KINDS.includes(run.activity_kind)) return null;
  const at = Date.parse(run.activity_at);
  if (!at || now - at > SAY_MS) return null;
  return { kind: run.activity_kind, at };
}

// SAY_REACH is how far a bubble may move from over its diver's head to
// keep clear, in bubble widths sideways and heights up.
const SAY_REACH = 2.5;

// sayOffset is where a w×h bubble anchored at (x, y) (its bottom middle)
// goes so it overlaps none of the rects taken ({ x0, x1, y0, y1 }): its
// offset { dx, dy, r } (r its rect), the nearest free spot just beside or
// above what is in the way, or null when there is none within SAY_REACH.
export function sayOffset(x, y, w, h, taken) {
  const gap = 4;
  const rect = (dx, dy) => ({ x0: x + dx - w / 2, x1: x + dx + w / 2, y0: y + dy - h, y1: y + dy });
  const hit = (r) => taken.find((o) => r.x0 < o.x1 && r.x1 > o.x0 && r.y0 < o.y1 && r.y1 > o.y0);
  const tried = [[0, 0]], seen = new Set(["0,0"]);
  let best = null;
  for (let i = 0; i < tried.length && i < 48; i++) {
    const [dx, dy] = tried[i];
    const r = rect(dx, dy), o = hit(r);
    if (!o) {
      if (!best || Math.hypot(dx, dy) < Math.hypot(best.dx, best.dy)) best = { dx, dy, r };
      continue;
    }
    // Step past what is in the way: to its left, its right, or above it.
    for (const [nx, ny] of [[o.x0 - gap - w / 2 - x, dy], [o.x1 + gap + w / 2 - x, dy], [dx, o.y0 - gap - y]]) {
      const key = Math.round(nx) + "," + Math.round(ny);
      if (seen.has(key) || Math.abs(nx) > SAY_REACH * w || ny > 0 || -ny > SAY_REACH * h) continue;
      seen.add(key);
      tried.push([nx, ny]);
    }
  }
  return best;
}

// ---- the catch bag ----
//
// A diver carries its task's diff in a mesh catch bag: the bag grows with
// the lines changed, on a log scale up to a cap, so 5 lines and 5,000 both
// look right; the items in it are the files changed (capped), green for
// added lines and red for removed ones, in that share. Diff counts are no
// secret, so public mode shows the bag too.

// BAG: the bag's size (its scale) for one line and from FULL lines on, and
// the most items it holds.
export const BAG = { min: 0.65, max: 1.35, full: 5000, items: 8 };

// catchOf is what a diver's bag holds: { add, del, files, size, items,
// green (how many of the items are green) }, or null when the diff is
// empty. The counts come from the first of the task's running[] entry, its
// tasks[] entry and its needs[] entry that has any; files is the latest
// file count seen (running[] has it), else 0, and then the items follow
// the lines.
export function catchOf(task, run, need, files = 0) {
  const n = (v) => Math.max(0, Math.floor(Number(v) || 0));
  const src = [run, task, need].find((s) => s && (n(s.add) > 0 || n(s.del) > 0));
  if (!src) return null;
  const add = n(src.add), del = n(src.del), lines = add + del;
  const grow = Math.min(1, Math.log10(1 + lines) / Math.log10(1 + BAG.full));
  const size = BAG.min + (BAG.max - BAG.min) * grow;
  files = n(files);
  let items = files > 0 ? files : Math.round(1 + grow * 4);
  items = Math.min(BAG.items, Math.max(add && del ? 2 : 1, items));
  // Both kinds show when there are both: at least one item of each.
  const green = !del ? items : !add ? 0 : Math.min(items - 1, Math.max(1, Math.round((items * add) / lines)));
  return { add, del, files, size, items, green };
}

// catchWords is a bag's diff in words, for a tapped diver's card.
export function catchWords(c) {
  if (!c) return "";
  const num = (v) => v.toLocaleString("en-US");
  return `+${num(c.add)} −${num(c.del)}` + (c.files ? ` · ${num(c.files)} file${c.files === 1 ? "" : "s"}` : "");
}

// ---- today's merges: the treasure chest ----
//
// A treasure chest stands on the dive boat's deck at the stern, by the
// ladder, heaped with today's merges: a piece of gold per merge, up to a
// cap, then a heap that grows more slowly. The newest merges (landed[]) are
// gems in their projects' colours, on top. A dashed outline shows how high
// an average day's merges stand by this time of day (today.avg.merged).
// Counts are no secret, so public mode shows it too.

// CHEST: where it stands (x, z: its middle; rimY: the top it is heaped on,
// up on a crate so it shows over the rail from below the surface), how big
// it is drawn (scale: the rest are in its own units, before it), its
// opening (w along the boat, d across), the pieces in a layer (cols ×
// rows, each layer high), how many pieces before the heap (coins), the
// count the heap stops growing at (max), the gems on top (gems), and how
// fast the heap grows past the cap (grow, per doubling).
export const CHEST = { x: BOAT.x1 - 0.95, z: 1.25, rimY: BOAT.deckY + 0.95, scale: 1.25, w: 1.36, d: 0.66, cols: 4, rows: 2, layer: 0.14, coins: 32, max: 400, gems: 5, grow: 0.4 };

// chestHeight is how high n merges stand above the rim (in the chest's
// units): a layer for each
// cols × rows of them, then, past the cap, a heap that rises by grow of
// that for each doubling. 0 for none.
export function chestHeight(n) {
  n = Math.min(CHEST.max, Math.max(0, Number(n) || 0));
  const per = CHEST.cols * CHEST.rows;
  const full = (CHEST.coins / per) * CHEST.layer;
  if (n <= CHEST.coins) return (n / per) * CHEST.layer;
  return full * (1 + CHEST.grow * Math.log2(n / CHEST.coins));
}

// chestOf is what the chest shows for /api/wall data, with pending of
// today's merges still on their way to it (divers carrying them up the
// ladder): { merged (in it now), avg (an average day's by now, or null
// when unknown), height and usual (chestHeight of each; usual null with no
// average), heap (past the cap: the heap stands instead of pieces),
// pieces ([{ x, y, z (from the rim's middle), yaw, gem, color }], gems
// last) }.
export function chestOf(data, pending = 0) {
  const merged = Math.max(0, (Number(data?.stages?.merged_today ?? data?.today?.merged) || 0) - Math.max(0, pending));
  const a = Number(data?.today?.avg?.merged);
  const avg = Number.isFinite(a) && a > 0 ? a : null;
  const height = chestHeight(merged);
  const heap = merged > CHEST.coins;
  // The gems: the newest merges already in the chest, in their projects'
  // colours (the landed list names the project as projects[] does).
  const byName = new Map((data?.projects || []).map((p) => [p.name, p]));
  const gems = (data?.landed || []).slice(Math.max(0, pending)).slice(0, Math.min(CHEST.gems, merged)).map((l) => {
    const p = byName.get(l.project);
    return colorOf(p?.color, p?.id || l.project || l.id);
  });
  const pieces = [];
  const per = CHEST.cols * CHEST.rows;
  const dx = CHEST.w / CHEST.cols, dz = CHEST.d / CHEST.rows;
  if (!heap) {
    for (let i = 0; i < merged; i++) {
      const layer = Math.floor(i / per), k = i % per;
      const col = k % CHEST.cols, row = Math.floor(k / CHEST.cols);
      // The front row first, so the first pieces show from below; every
      // other layer a little shifted, like a real pile.
      const shift = layer % 2 ? dx * 0.25 : 0;
      const gem = i >= merged - gems.length ? merged - 1 - i : -1;
      pieces.push({ x: (col - (CHEST.cols - 1) / 2) * dx + shift, y: (layer + 0.5) * CHEST.layer, z: ((CHEST.rows - 1) / 2 - row) * dz,
        yaw: unit(String(i), "coin") * 0.6 - 0.3, gem: gem >= 0, color: gem >= 0 ? gems[gem] : 0 });
    }
  } else {
    // On the heap's top, round its peak.
    gems.forEach((color, i) => {
      const a = (i / Math.max(1, gems.length)) * Math.PI * 2;
      const r = i ? 0.22 : 0;
      pieces.push({ x: Math.cos(a) * r, y: height - (i ? 0.1 : 0.02), z: Math.sin(a) * r * 0.6, yaw: i * 1.3, gem: true, color });
    });
  }
  return { merged, avg, height, usual: avg == null ? null : chestHeight(avg), heap, pieces };
}

// chestWords is the chest's label: today's merges, and an average day's
// by now when known.
export function chestWords(c, { short = false } = {}) {
  const avg = c.avg == null ? "" : ` · usual ${c.avg < 10 ? Math.round(c.avg * 10) / 10 : Math.round(c.avg)}`;
  return `${c.merged} merged${short ? "" : " today"}` + avg;
}

// dropAt is when, along a diver's path (legs), it reaches the top of the
// ladder and drops its catch into the chest: seconds from the path's
// start, or -1 when the path doesn't climb the ladder.
export function dropAt(legs) {
  let t = 0, at = -1;
  for (const l of legs || []) {
    t += l.dur;
    if (l.pose === POSE.climb) at = t;
  }
  return at;
}

// ---- the runners' boats ----

// FLEET is where the runners' boats ride on the surface: behind the line
// and over the wreck, from x0 to x1, each len long at full size (the
// model, divemodels.js TENDER, drawn at scale size) with gap between them.
// Past fit boats they shrink, down to minScale of that. A boat shows a
// light per slot, up to lights.
export const FLEET = { x0: 1, x1: 23, z: -3.5, size: 1.25, len: 6.5, gap: 0.8, fit: 3, minScale: 0.45, lights: 12, lineMax: 8 };

// fleet is a boat for each runner in /api/wall runners[] (in its order),
// placed along FLEET: { key, name, more, names, online, paused, busy,
// slots, lit, lights, x, z, scale }. Past max runners, the first max − 1
// keep their own boat and one more boat stands for the rest: more is how
// many, names theirs (for its dive lines), and its lights count their
// slots together. It is online if any of them is, and paused if every one
// online is. lit is how many of its lights are on (its busy slots): none
// offline.
export function fleet(runners, max = 8) {
  const n0 = (v) => Math.max(0, Math.floor(Number(v) || 0));
  const list = (runners || []).filter((r) => r && typeof r.name === "string").map((r) => ({
    key: "r:" + r.name, name: r.name, more: 0, names: [r.name], online: !!r.online, paused: !!r.paused, busy: n0(r.busy), slots: Math.max(n0(r.slots), n0(r.busy)),
  }));
  max = Math.max(1, max);
  let boats = list;
  if (list.length > max) {
    const rest = list.slice(max - 1);
    const on = rest.filter((b) => b.online);
    boats = [...list.slice(0, max - 1), {
      key: "more", name: "", more: rest.length, names: rest.map((b) => b.name), online: on.length > 0, paused: on.length > 0 && on.every((b) => b.paused),
      busy: rest.reduce((s, b) => s + b.busy, 0), slots: rest.reduce((s, b) => s + b.slots, 0),
    }];
  }
  const n = boats.length, span = FLEET.x1 - FLEET.x0, step = FLEET.len + FLEET.gap;
  const k = n <= FLEET.fit ? 1 : Math.max(FLEET.minScale, Math.min(1, span / (n * step)));
  const at = Math.min(step * k, span / Math.max(1, n)), scale = k * FLEET.size;
  return boats.map((b, i) => {
    const lights = Math.min(b.slots, FLEET.lights);
    return { ...b, lights, lit: b.online ? Math.min(b.busy, lights) : 0, x: FLEET.x0 + at * (i + 0.5), z: FLEET.z, scale };
  });
}

// diveLines are the lines from working divers up to the boats of the
// runners their tasks run on: [task id, boat index] for each running[]
// entry whose runner has a boat (its own, or the boat for the rest). None
// past FLEET.lineMax: so many lines would clutter the water.
export function diveLines(running, boats) {
  const at = new Map();
  (boats || []).forEach((b, i) => {
    for (const name of b.names || []) at.set(name, i);
  });
  const out = [];
  for (const r of running || []) {
    if (!r || !r.id || !at.has(r.runner)) continue;
    out.push([r.id, at.get(r.runner)]);
  }
  return out.length > FLEET.lineMax ? [] : out;
}

// ---- words ----

// labelText is a diver's tag: its title, shortened, or "Task" when the data
// has none (privacy mode, an untitled task).
export function labelText(title, max = 26) {
  const s = String(title || "").replace(/\s+/g, " ").trim();
  if (!s) return "Task";
  return s.length > max ? s.slice(0, max - 1).trimEnd() + "…" : s;
}

export const STATE_WORDS = {
  draft: "Kitting up (draft)",
  queued: "In the water, waiting (queued)",
  blocked: "Holding the line (blocked)",
  running: "Working (running)",
  checking: "Checking its work (running checks)",
  review: "At the safety stop (review)",
  merging: "At the safety stop (merging)",
  merged: "Back on board (merged)",
  failed: "Needs help (failed)",
};

// stateWord is how a tapped diver's card names task t's state.
export const stateWord = (t) => (t.state === "running" && t.checking ? STATE_WORDS.checking : STATE_WORDS[t.state] || t.state);

// taskLine is task t in the scene's text list, for a screen reader: its
// title, its project and its state, in the words of its card.
export const taskLine = (t) => [String(t.title || "").trim() || "Task", t.project || "Project", stateWord(t)].join(", ");

// counts are the HUD's numbers: divers in the water, working, checking
// (running, their checks running: task.checking), at the safety stop
// (review and merging) and back on board today (merges today, from the
// stage counts, as the tasks list holds only the last hour's).
export function counts(data) {
  const c = { water: 0, working: 0, checking: 0, stop: 0, board: data?.stages?.merged_today || 0, drafts: 0, merged: 0, failed: 0 };
  for (const t of data?.tasks || []) {
    if (t.state === "draft") c.drafts++;
    else if (t.state === "merged") c.merged++;
    else {
      c.water++;
      if (t.state === "running") c[t.checking ? "checking" : "working"]++;
      if (t.state === "review" || t.state === "merging") c.stop++;
      if (t.state === "failed") c.failed++;
    }
  }
  return c;
}

// ---- the weather ----

// WEATHER is where the weather turns: below calm of the fullest usage
// window the sea is calm and the sky clear; from there to full it grows
// choppier and cloudier.
export const WEATHER = { calm: 0.6, full: 1 };

// WINDOW_WORDS name the usage windows (/api/wall usage windows[].name).
export const WINDOW_WORDS = { five_hour: "5-hour", seven_day: "weekly" };

// weatherOf is the weather for /api/wall data: its Claude usage (usage)
// and whether the queue is paused (queue.paused). { state ("calm",
// "choppy" or "storm"), rough (0 calm … 1 storm), storm, paused, known,
// window (the fullest window, or null), words (for the HUD, "" when calm
// and unknown) }.
//
// The weather is that of the account with the most room left (the queue
// runs on while any account can), and of its fullest window: calm below
// WEATHER.calm, rougher up to full, a storm when it will run out before it
// resets (runs_out) or is full. Unknown usage is plain calm.
export function weatherOf(data) {
  const u = data?.usage || {};
  const paused = !!data?.queue?.paused;
  const accts = Array.isArray(u.accounts) && u.accounts.length > 1 ? u.accounts : null;
  const sets = accts ? accts.map((a) => a?.windows || []) : u.known ? [u.windows || []] : [];
  let best = null;
  for (const ws of sets) {
    let top = null;
    for (const w of ws) {
      const util = Number(w?.utilization);
      if (!w || !Number.isFinite(util)) continue;
      const out = !!w.runs_out || util >= WEATHER.full;
      const k = out ? Math.max(util, WEATHER.full) + 1 : util; // running out ranks above any level
      if (!top || k > top.k) top = { k, w, util, out };
    }
    if (top && (!best || top.k < best.k)) best = top;
  }
  if (!best) return { state: "calm", rough: 0, storm: false, paused, known: false, window: null, words: "" };
  const storm = best.out;
  const rough = storm ? 1 : Math.min(1, Math.max(0, (best.util - WEATHER.calm) / (WEATHER.full - WEATHER.calm)));
  const state = storm ? "storm" : rough > 0 ? "choppy" : "calm";
  const pct = Math.round(best.util * 100) + "%";
  const name = WINDOW_WORDS[best.w.name] || "usage";
  const words = storm
    ? `Storm: ${name} limit runs out (${pct})`
    : (state === "calm" ? "Calm seas" : "Choppy") + `: ${name} limit at ${pct}`;
  return { state, rough, storm, paused, known: true, window: best.w, words };
}
