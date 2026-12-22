// The Dive wall view (/wall?view=dive): the board as a calm 3D dive. A boat
// floats at the surface, a wreck lies on the sand below with each project
// at a point of interest on it, and each task is a diver whose state is
// where it is: kitting up on the boat (draft), in the water by the line
// (queued, blocked), working at its project (running), at the safety stop
// (review, merging), back on board (merged), or floating up with an orange
// buoy (failed). Each runner is a smaller boat on the surface, a light per
// slot, and a line runs from a working diver up to its runner's boat.
// The weather is Claude usage: calm, choppier as a limit nears, a storm
// when it will run out; the boat's flag flies at half-mast while the queue
// is paused. A treasure chest at the boat's stern heaps up today's
// merges, with a dashed outline of a usual day's; a diver back up the
// ladder drops its catch into it.
// docs/wall.md, "Dive view", says what each place means.
//
// This file is the glue: the wall host's interface, the divers' motion
// from state to state, the labels and the HUD. divelogic.js decides where
// things go (Node tests check it), divescene.js and divemodels.js draw.
import { createScene } from "./divescene.js";
import { TENDER } from "./divemodels.js";
import {
  BAR, BOAT, CHEST, FLEET, chestOf, chestWords, dropAt, diveLines, fleet, POSE, buddyLinks, catchOf, catchWords, counts, colorOf, diverLook, labelText, layoutPOIs, leavingPath, mergedFade, stateWord, taskLine, weatherOf,
  entersFromBoat, onBoat, pathDuration, planPath, ropePoint, ropeSag, ropeSpans, samplePath, sayOffset, speechOf, targets, teamOf, teamSizes,
} from "./divelogic.js";
import { STATUS_SYMBOL, age, hhmm, setText } from "../walllogic.js";

const h = DashPage.el;

let ctx = null; // what the host gave mount (wall.js)
let root = null, box = null, canvas = null, css = null;
let scene = null;
let raf = 0;
let hud = null, tags = null, card = null, list = null;

// ---- the divers ----
//
// A diver record: { id, task, state, target, legs (its path, planPath),
// start (s, when the path began), born (s), pos (where it is, without its
// bob), yaw, pitch, look, color, leaving, tag (its label), bubbleAt, run
// (its running[] entry), say (its speech bubble), sayKind, sayOff, files
// (its latest file count), catch (its catch bag, catchOf), bagSize (the
// bag's size as drawn, easing to the catch's), drawn (where it was drawn
// this frame, and how faded, or null) }.
const divers = new Map();
// The buddy lines (divelogic buddyLinks), and each team's size.
let links = [];
let teams = new Map();
let pois = new Map();
let poiKey = "";
let drawn = false; // the view has had data: later tasks arrive, not appear
// The runners' boats (divelogic fleet), the runners they came from, and
// the dive lines from working divers up to them (task id → boat index).
let boats = [];
let runners = [];
let lineTo = new Map();
let lastRunning = [];
let fleetKey = "";
// The treasure chest: the last data (chestOf counts from it), what it
// shows (chestOf), how many catches it was drawn without, and the catches
// flying into it: { from, start, dur, color, drop (its diver's) }.
let lastData = null;
let chest = null;
let chestPending = -1;
let flights = [];

const clock = () => performance.now() / 1000;
const calm = () => ctx.reducedMotion;

// How a diver holds itself in each pose: its body's pitch, its legs' rest
// angle, how much and how fast they kick, and how much it bobs at rest.
const POSES = {
  sit: { pitch: 0, leg: -1.45, kick: 0.12, rate: 1.3, bob: 0 },
  float: { pitch: 0.3, leg: 0.15, kick: 0.3, rate: 2.2, bob: 0.15 },
  hold: { pitch: 0.12, leg: 0.1, kick: 0.15, rate: 1.6, bob: 0.08 },
  swim: { pitch: 1.45, leg: 0.05, kick: 0.45, rate: 6, bob: 0 },
  work: { pitch: 1.05, leg: 0.25, kick: 0.2, rate: 3, bob: 0.12 },
  // Upright and still, a slate held up: barely finning, a slow bob.
  check: { pitch: 0.2, leg: 0.1, kick: 0.06, rate: 1, bob: 0.05 },
  limp: { pitch: -1.3, leg: 0.15, kick: 0, rate: 0, bob: 0.1 },
  climb: { pitch: -0.05, leg: 0, kick: 0.5, rate: 5, bob: 0 },
  roll: { pitch: 0, leg: -0.9, kick: 0, rate: 0, bob: 0 },
};

const wrap = (a) => Math.atan2(Math.sin(a), Math.cos(a));

function syncDivers(data) {
  const now = clock();
  const list = data.tasks || [];
  const runs = new Map((data.running || []).map((r) => [r.id, r]));
  const needs = new Map((data.needs || []).map((n) => [n.id, n]));
  const tgts = targets(list, pois);
  const seen = new Set();
  for (const t of list) {
    const tgt = tgts.get(t.id);
    if (!tgt) continue;
    seen.add(t.id);
    const color = colorOf(t.color || pois.get(t.project_id)?.color, t.project_id);
    let d = divers.get(t.id);
    if (!d) {
      d = { id: t.id, task: t, state: t.state, target: tgt, legs: [], start: now, born: drawn ? now : -10, pos: { x: tgt.x, y: tgt.y, z: tgt.z },
        yaw: tgt.yaw, pitch: POSES[tgt.pose]?.pitch || 0, look: diverLook(t.id), color, leaving: false, tag: null, bubbleAt: now + Math.random() };
      divers.set(t.id, d);
      // A task queued or started since the last poll rolls in off the boat
      // (and, started, descends the line to its project); one that turns up
      // in any other state (a new draft, a task moved into this wall's
      // project) fades in where it belongs.
      if (drawn && entersFromBoat(t.state)) {
        d.pos = { x: BOAT.x1 - 2 - Math.random() * 6, y: BOAT.deckY + 0.35, z: BOAT.halfWidth + 0.05 };
        d.legs = planPath(d.pos, "draft", tgt, { reducedMotion: calm() });
        d.yaw = Math.PI;
      }
    } else {
      const moved = Math.hypot(tgt.x - d.target.x, tgt.y - d.target.y, tgt.z - d.target.z) > 0.05;
      if (d.leaving || moved || tgt.state !== d.state) {
        d.legs = planPath(d.pos, d.leaving ? "queued" : d.state, tgt, { reducedMotion: calm() });
        d.start = now;
        d.leaving = false;
        // Merged and up the ladder: it drops its catch into the chest at
        // the top (at once, unseen, with reduced motion).
        const at = tgt.state === "merged" && !calm() ? dropAt(d.legs) : -1;
        d.drop = at >= 0 ? { at: now + at, flying: false, landed: false } : null;
      }
    }
    d.task = t;
    d.run = runs.get(t.id) || null;
    // The file count is only in running[]: the bag keeps it after.
    if (d.run?.files > 0) d.files = d.run.files;
    d.catch = catchOf(t, d.run, needs.get(t.id), d.files);
    d.state = t.state;
    d.target = tgt;
    d.color = color;
  }
  links = buddyLinks(list, tgts);
  teams = teamSizes(list);
  // A task gone from the list swims away out of view.
  for (const d of divers.values()) {
    if (seen.has(d.id) || d.leaving) continue;
    d.leaving = true;
    d.legs = leavingPath(d.pos, d.state, { reducedMotion: calm() });
    d.start = now;
  }
}

// ---- each frame ----

let lastT = 0;
let ambientAt = 0;
let layoutAt = 0;

function frame() {
  raf = requestAnimationFrame(frame);
  const t = clock();
  const dt = Math.min(0.1, Math.max(0, t - lastT));
  lastT = t;
  const still = calm();
  scene.setReducedMotion(still);
  const nowMs = ctx.now();
  const ease = (rate) => 1 - Math.exp(-dt * rate);

  scene.divers.begin();
  for (const d of divers.values()) {
    let p = null;
    d.drawn = null;
    if (d.legs.length) {
      p = samplePath(d.legs, t - d.start);
      if (p.done) {
        if (d.leaving) {
          d.tag?.remove();
          d.say?.remove();
          divers.delete(d.id);
          continue;
        }
        d.legs = [];
        p = null;
      }
    }
    const moving = !!p;
    const pose = moving ? p.pose : d.target.pose;
    d.pos = moving ? { x: p.x, y: p.y, z: p.z } : { x: d.target.x, y: d.target.y, z: d.target.z };
    if (d.drop && !d.drop.flying && t >= d.drop.at) launch(d, t);
    if (!moving && d.target.hidden) {
      if (d.tag) d.tag.hidden = true;
      hush(d);
      continue;
    }
    const P = POSES[pose] || POSES.float;

    // Facing: where it swims, else where its spot faces.
    let yaw = d.target.yaw, pitch = P.pitch;
    if (moving) {
      const horiz = Math.hypot(p.dx, p.dz);
      if (pose === POSE.swim) {
        if (horiz > 0.2) yaw = Math.atan2(p.dx, p.dz);
        else yaw = d.yaw;
        pitch = Math.min(2.6, Math.max(0.25, Math.PI / 2 + Math.atan2(-p.dy, horiz) * 0.7));
      } else if (pose === POSE.climb) {
        yaw = -Math.PI / 2;
      } else if (pose === POSE.roll || pose === POSE.limp) {
        yaw = d.yaw;
      } else if (horiz > 0.2) {
        yaw = Math.atan2(p.dx, p.dz);
      }
    }
    d.yaw += wrap(yaw - d.yaw) * ease(2.5);
    if (pose === POSE.roll) d.pitch = -Math.PI * 2 * p.roll; // the backward roll: head over heels
    else {
      d.pitch = wrap(d.pitch);
      d.pitch += (pitch - d.pitch) * ease(3);
    }

    // Bobbing at rest, rocking with the boat on board.
    let y = d.pos.y;
    if (!still && !moving) y += Math.sin(t * 0.9 + d.look.phase) * P.bob;
    if (!moving && onBoat(d.state)) y += scene.boatBob.y;

    let fade = Math.min(1, (t - d.born) / 1.2);
    if (d.leaving) fade = Math.min(fade, (pathDuration(d.legs) - (t - d.start)) / 2.5);
    if (d.state === "merged") fade = Math.min(fade, mergedFade(d.task.since, nowMs));
    fade = Math.max(0, fade);
    if (fade <= 0) {
      if (d.tag) d.tag.hidden = true;
      hush(d);
      continue;
    }

    const kick = still ? 0 : Math.sin(t * P.rate + d.look.phase) * P.kick;
    const working = !moving && d.state === "running";
    // A diver whose checks run has stopped work: no torch, a slate, slow
    // breaths. It still says what goes on (a flask).
    const checking = working && pose === POSE.check;
    const busy = working && !checking;
    if (!d.leaving) d.drawn = { x: d.pos.x, y: y + 0.25, z: d.pos.z, fade };
    scene.divers.draw({
      id: d.id, x: d.pos.x, y, z: d.pos.z, yaw: d.yaw, pitch: d.pitch, scale: d.look.scale,
      legs: [P.leg + kick, P.leg - kick], fade, look: d.look, color: d.color, t,
      beam: busy, slate: checking, bag: d.state === "failed" && !d.leaving && (!moving || d.pos.y > -4),
      catch: catchAt(d, pose, y, still, ease),
    });

    // Bubbles from the regulator, quicker while working.
    if (!still && d.pos.y < -0.8 && pose !== POSE.limp && t >= d.bubbleAt) {
      scene.bubbles.emit(d.pos.x + Math.sin(d.yaw) * 0.25, y + 1.2, d.pos.z + Math.cos(d.yaw) * 0.25, busy ? 3 : 1 + (Math.random() < 0.4 ? 1 : 0));
      d.bubbleAt = t + (busy ? 0.5 + Math.random() * 0.5 : 1.4 + Math.random() * 1.6);
    }
    placeTag(d, y, fade);
    if (working && !d.leaving) placeSay(d, y, nowMs);
    else hush(d);
  }
  scene.divers.end();
  drawChest(t, still);
  drawRopes(t, still);
  drawDiveLines(t, still);

  // A trickle of bubbles from the wreck.
  if (!still && t >= ambientAt) {
    const list = [...pois.values()];
    const at = list[Math.floor(Math.random() * list.length)];
    if (at) scene.bubbles.emit(at.x + (Math.random() - 0.5) * 2, at.y, at.z + (Math.random() - 0.5) * 2, 1);
    ambientAt = t + 0.7 + Math.random();
  }

  scene.render(t, dt);
  placePlaces();
  if (t >= layoutAt) {
    layoutTags();
    layoutAt = t + 0.25;
  }
}

// ---- buddy lines ----

// drawRopes draws a slack line between each pair of buddies drawn this
// frame (in the water: buddyLinks leaves out the boat). It sways a little
// in the current, or hangs still with reduced motion; as buddies draw
// apart it parts into stubs (ropeSpans).
function drawRopes(t, still) {
  scene.ropes.begin();
  for (const [ia, ib] of links) {
    let a = divers.get(ia)?.drawn, b = divers.get(ib)?.drawn;
    if (!a || !b) continue;
    // Tied on at each diver's side toward the other, not inside its body.
    const hx = b.x - a.x, hz = b.z - a.z, flat = Math.hypot(hx, hz);
    if (flat > 0.01) {
      const k = Math.min(0.4, flat * 0.3) / flat;
      a = { ...a, x: a.x + hx * k, z: a.z + hz * k };
      b = { ...b, x: b.x - hx * k, z: b.z - hz * k };
    }
    const dist = Math.hypot(b.x - a.x, b.y - a.y, b.z - a.z);
    const sag = ropeSag(dist) * (still ? 1 : 1 + Math.sin(t * 0.8 + a.x + b.z) * 0.18);
    const fade = Math.min(a.fade, b.fade);
    for (const [s0, s1] of ropeSpans(dist)) {
      const n = Math.max(2, Math.round((s1 - s0) * 8));
      const pts = [];
      for (let i = 0; i <= n; i++) pts.push(ropePoint(a, b, s0 + ((s1 - s0) * i) / n, sag));
      scene.ropes.draw(pts, fade);
    }
  }
  scene.ropes.end();
}

// ---- the runners' boats ----

// maxBoats is how many boats fit side by side readably: past it, one boat
// stands for the rest.
const maxBoats = () => (box.clientWidth < 760 ? 4 : 8);

function setFleet() {
  boats = fleet(runners, maxBoats());
  scene.setFleet(boats);
  setBoatLabels();
}

// drawDiveLines draws a thin line from each diver at work up to the boat of
// the runner its task runs on (diveLines: none when there would be many),
// bellied a little by the current, or hanging still with reduced motion.
function drawDiveLines(t, still) {
  scene.lines.begin();
  for (const [id, bi] of lineTo) {
    const d = divers.get(id), b = boats[bi];
    if (!b || !d?.drawn || d.state !== "running" || d.legs.length) continue;
    const a = { x: d.drawn.x, y: d.drawn.y + 0.5, z: d.drawn.z };
    const top = { x: b.x + TENDER.half * 0.6 * b.scale, y: -0.45 * b.scale, z: b.z + TENDER.beam * 0.5 * b.scale };
    const belly = 0.9 * (still ? 1 : 1 + Math.sin(t * 0.5 + bi + a.x) * 0.3);
    const pts = [];
    for (let i = 0; i <= 14; i++) {
      const s = i / 14, k = Math.sin(Math.PI * s) * belly;
      pts.push({ x: a.x + (top.x - a.x) * s + k, y: a.y + (top.y - a.y) * s, z: a.z + (top.z - a.z) * s + k * 0.3 });
    }
    scene.lines.draw(pts, d.drawn.fade);
  }
  scene.lines.end();
}

// ---- the treasure chest ----

// launch sends diver d's catch flying from the top of the ladder into the
// chest.
function launch(d, t) {
  d.drop.flying = true;
  if (d.leaving || calm() || flights.length >= 8) {
    d.drop.landed = true;
    return;
  }
  flights.push({ from: { x: d.pos.x - 0.4, y: d.pos.y + 0.6, z: d.pos.z + 0.3 }, start: t, dur: 0.9, color: d.color, drop: d.drop });
}

// drawChest draws the chest with the merges that have reached it: today's,
// less the catches still on their way up the ladder or in the air.
function drawChest(t, still) {
  flights = flights.filter((f) => {
    if (!still && t < f.start + f.dur) return true;
    f.drop.landed = true;
    return false;
  });
  let pending = 0;
  for (const d of divers.values()) {
    if (!d.drop || d.drop.landed) continue;
    if (still || d.leaving || d.state !== "merged") d.drop.landed = true;
    else pending++;
  }
  if (lastData && (pending !== chestPending || !chest)) {
    chestPending = pending;
    chest = chestOf(lastData, pending);
    setChestLabel();
  }
  scene.chest.draw(chest, flights, t);
}

// ---- the catch bag ----

// catchAt is where diver d's catch bag is drawn this frame (divescene's
// draw catch), or null with no diff. In the water it hangs from the
// diver's side (away from its torch). On the boat it hangs over the rail
// by the diver, down the hull's side toward the camera, as the camera is
// under water and the hull hides the deck. Its size eases to a new diff's,
// or jumps there with reduced motion.
function catchAt(d, pose, y, still, ease) {
  const c = d.catch;
  if (!c) {
    d.bagSize = 0;
    return null;
  }
  d.bagSize = still || !d.bagSize ? c.size : d.bagSize + (c.size - d.bagSize) * ease(2);
  // Back on board, its catch is in the chest: the bag hangs empty.
  const items = d.state === "merged" && !(d.drop && !d.drop.flying) ? 0 : c.items;
  const bag = { size: d.bagSize, items, green: Math.min(c.green, items), sway: !still };
  if (pose === POSE.sit) {
    // Divers on deck sit three abreast: their bags hang a little apart.
    return { ...bag, x: d.pos.x + 0.5 + d.pos.z * 0.3, y: BOAT.deckY + 0.25 + scene.boatBob.y, z: BOAT.halfWidth + 0.18 + (d.pos.z + 2) * 0.04, yaw: 0, sway: false };
  }
  const lx = -0.6 * d.look.scale;
  return { ...bag, x: d.pos.x + lx * Math.cos(d.yaw), y: y + 0.35, z: d.pos.z - lx * Math.sin(d.yaw), yaw: d.yaw };
}

// ---- labels ----
//
// Labels are HTML over the canvas, so they stay sharp and readable on a TV:
// the boat's and the safety stop's; each project's at its point of
// interest, with the titles of the tasks working there; and a short title
// tag over each other diver in the water. When labels would overlap, the
// more important ones win (layoutTags).

const PRIORITY = { failed: 5, merging: 4, review: 3, blocked: 1, queued: 1 };
const ALWAYS = 10; // a fixed label of this rank or more always shows
const places = []; // the fixed labels: { el, x, y, z, rank, poi, boat, runner, at }
const hex = (n) => "#" + n.toString(16).padStart(6, "0");

function placePlaces() {
  for (const pl of places) {
    const p = (pl.at = scene.project(pl.x, pl.y, pl.z));
    pl.el.style.visibility = p ? "" : "hidden";
    if (!p) continue;
    // Kept inside the screen: the boat's label is near its left edge, and
    // near the top edge when the camera doesn't drift (reduced motion).
    const half = (pl.w || 0) / 2;
    const x = Math.min(Math.max(p.x, half + 4), box.clientWidth - half - 4);
    const y = Math.max(p.y, (pl.h || 0) + 4);
    pl.el.style.transform = `translate(${x.toFixed(1)}px, ${y.toFixed(1)}px) translate(-50%, -100%)`;
    p.x = x;
    p.y = y;
  }
}

function placeTag(d, y, fade) {
  // On the boat, and at work, the boat's and the project's labels say who.
  if (!d.leaving && (onBoat(d.state) || d.state === "running")) {
    if (d.tag) d.tag.hidden = true;
    return;
  }
  if (!d.tag) {
    d.tag = h("div", { class: "dive-tag" }, h("span", { class: "dot" }), h("span", { class: "txt" }));
    tags.append(d.tag);
  }
  const txt = labelText(d.task.title);
  const tagText = d.state === "failed" ? "⚠ " + txt : txt;
  const span = d.tag.lastChild;
  if (span.textContent !== tagText) {
    span.textContent = tagText;
    d.tagW = d.tagH = 0;
  }
  d.tag.firstChild.style.background = hex(d.color);
  d.tag.classList.toggle("bad", d.state === "failed");
  d.tag.hidden = false;
  // A failed diver floats at the surface, near the top: its tag goes below it.
  const below = d.state === "failed";
  const p = scene.project(d.pos.x, below ? y - 0.7 : y + 2, d.pos.z);
  if (!p) {
    d.tag.style.visibility = "hidden";
    d.at = null;
    return;
  }
  // Nearer divers' tags are bigger.
  const s = Math.max(0.8, Math.min(1.25, 42 / p.dist));
  const ty = below ? Math.max(p.y, 4) : Math.max(p.y, (d.tagH || 30) * s + 4);
  d.tag.style.visibility = "";
  d.tag.style.transformOrigin = below ? "50% 0" : "";
  d.tag.style.transform = `translate(${p.x.toFixed(1)}px, ${ty.toFixed(1)}px) translate(-50%, ${below ? "0" : "-100%"}) scale(${s.toFixed(3)})`;
  d.tag.style.setProperty("--f", Math.min(1, fade * 1.5).toFixed(2));
  d.at = { x: p.x, y: ty, s, dist: p.dist, below };
}

// ---- speech bubbles ----
//
// A working diver says what its agent is doing with an icon in a speech
// bubble (speechOf): it pops in when the kind changes and fades out after
// SAY_MS without a tool call. Only an icon: public mode shows it too.

// circle is an SVG path of a circle, for the icons.
const circle = (x, y, r) => `M${x - r} ${y}a${r} ${r} 0 1 0 ${2 * r} 0a${r} ${r} 0 1 0 ${-2 * r} 0`;
// SAY_ICONS are each kind's icon: 24×24 strokes.
const SAY_ICONS = {
  edit: "M4 20h4L19 9l-4-4L4 16z M14 6l4 4", // a pencil
  read: "M2 12s3.5-6.5 10-6.5S22 12 22 12s-3.5 6.5-10 6.5S2 12 2 12z " + circle(12, 12, 3), // an eye
  search: circle(10.5, 10.5, 6.5) + " M15.5 15.5L21 21", // a magnifier
  test: "M9 3h6 M10 3v6.5L4.6 18.4A1.8 1.8 0 0 0 6.2 21h11.6a1.8 1.8 0 0 0 1.6-2.6L14 9.5V3 M7 15h10", // a flask
  build: circle(12, 12, 3) + " " + circle(12, 12, 6.5) + " M12 2v3 M12 19v3 M2 12h3 M19 12h3 M4.9 4.9l2.1 2.1 M17 17l2.1 2.1 M4.9 19.1L7 17 M17 7l2.1-2.1", // a gear
  shell: "M4 6l6 6-6 6 M12 19h8", // a prompt
  git: circle(6, 5, 2) + " " + circle(6, 19, 2) + " " + circle(18, 6, 2) + " M6 7v10 M18 8c0 6-12 3-12 9", // a branch
  web: circle(12, 12, 9) + " M3 12h18 M12 3c-3.5 3.5-3.5 14.5 0 18 M12 3c3.5 3.5 3.5 14.5 0 18", // a globe
  think: "M7.5 16a4 4 0 0 1-.6-7.9 5 5 0 0 1 9.6-1.2A4 4 0 0 1 17 16z " + circle(7, 19.5, 1.3) + " " + circle(4, 22, 0.8), // a thought cloud
  task: circle(9, 8, 3) + " M3 20c0-3.5 2.6-6 6-6s6 2.5 6 6 " + circle(17, 8.5, 2.3) + " M16.5 13.5c2.8 0 4.5 2 4.5 5", // people: a subagent
};
// SAY_NAMES say it in a tapped diver's card.
const SAY_NAMES = { edit: "Editing", read: "Reading", search: "Searching", test: "Running tests", build: "Building", shell: "Running a command",
  git: "Using git", web: "On the web", think: "Planning", task: "Working with a helper" };

// hush fades diver d's bubble out (or keeps it out).
function hush(d) {
  if (d.say?.classList.contains("on")) d.say.classList.remove("on");
  d.sayKind = "";
}

function placeSay(d, y, nowMs) {
  const sp = speechOf(d.task, d.run, nowMs);
  if (!sp) {
    hush(d);
    return;
  }
  if (!d.say) {
    d.say = h("div", { class: "dive-say" }, h("div", { class: "b" }));
    tags.append(d.say);
    d.sayOff = { dx: 0, dy: 0 };
  }
  const b = d.say.firstChild;
  if (d.sayKind !== sp.kind) {
    if (b.dataset.kind !== sp.kind) {
      b.dataset.kind = sp.kind;
      b.innerHTML = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="${SAY_ICONS[sp.kind]}"/></svg>`;
    }
    d.sayKind = sp.kind;
    d.say.classList.add("on");
    // It pops in: grows from the diver with a little overshoot.
    if (!calm() && b.animate) {
      b.animate([{ transform: "scale(.2)", opacity: 0 }, { transform: "scale(1.15)", opacity: 1, offset: 0.6 }, { transform: "scale(1)", opacity: 1 }],
        { duration: 420, easing: "ease-out" });
    }
  }
  const p = scene.project(d.pos.x, y + 1.9, d.pos.z);
  if (!p) {
    d.say.style.visibility = "hidden";
    d.sayAt = null;
    return;
  }
  const s = Math.max(0.8, Math.min(1.25, 42 / p.dist));
  const off = d.sayOff;
  d.say.style.visibility = "";
  d.say.style.setProperty("--tail", (-off.dx / s).toFixed(1) + "px");
  d.say.style.transform = `translate(${(p.x + off.dx).toFixed(1)}px, ${(p.y + off.dy).toFixed(1)}px) translate(-50%, -100%) scale(${s.toFixed(3)})`;
  d.sayAt = { x: p.x, y: p.y, s, dist: p.dist };
}

// layoutTags hides the labels that would overlap a more important one.
function layoutTags() {
  const taken = [];
  const free = (r) => !taken.some((o) => r.x0 < o.x1 && r.x1 > o.x0 && r.y0 < o.y1 && r.y1 > o.y0);
  for (const pl of [...places].sort((a, b) => b.rank - a.rank)) {
    if (!pl.at) continue;
    const w = (pl.w = pl.el.offsetWidth), ht = (pl.h = pl.el.offsetHeight);
    const r = { x0: pl.at.x - w / 2, x1: pl.at.x + w / 2, y0: pl.at.y - ht, y1: pl.at.y };
    const ok = pl.rank >= ALWAYS || free(r);
    pl.el.classList.toggle("off", !ok);
    if (ok) taken.push(r);
  }
  const max = box.clientWidth < 760 ? 8 : box.clientWidth < 1100 ? 16 : 30;
  const list = [...divers.values()].filter((d) => d.tag && !d.tag.hidden && d.at);
  list.sort((a, b) => (PRIORITY[b.state] || 0) - (PRIORITY[a.state] || 0) || a.at.dist - b.at.dist);
  let shown = 0;
  for (const d of list) {
    const w = (d.tagW ||= d.tag.offsetWidth) * d.at.s, ht = (d.tagH ||= d.tag.offsetHeight) * d.at.s;
    const r = { x0: d.at.x - w / 2, x1: d.at.x + w / 2, y0: d.at.below ? d.at.y : d.at.y - ht, y1: d.at.below ? d.at.y + ht : d.at.y };
    const ok = shown < max && free(r);
    d.tag.classList.toggle("off", !ok);
    if (ok) {
      taken.push(r);
      shown++;
    }
  }
  // Speech bubbles keep clear of the labels and of each other: each moves
  // aside, or up, or hides; the nearest divers' first.
  const says = [...divers.values()].filter((d) => d.say?.classList.contains("on") && d.sayAt);
  says.sort((a, b) => a.sayAt.dist - b.sayAt.dist);
  for (const d of says) {
    const w = (d.sayW ||= d.say.offsetWidth) * d.sayAt.s, ht = (d.sayH ||= d.say.offsetHeight) * d.sayAt.s;
    const o = sayOffset(d.sayAt.x, d.sayAt.y, w, ht, taken);
    d.say.classList.toggle("off", !o);
    if (o) {
      d.sayOff = { dx: o.dx, dy: o.dy };
      taken.push(o.r);
    }
  }
}

// setBoatLabels labels each runner's boat over its mast with the name the
// data gives (public mode's "Runner A"…), or, on the boat for the rest, how
// many more. Paused and offline show on the boat itself, not in words.
function setBoatLabels() {
  const key = boats.map((b) => [b.key, b.more, b.online, b.x.toFixed(2), b.scale.toFixed(2)].join(",")).join("|");
  if (key === fleetKey) return;
  fleetKey = key;
  for (let i = places.length - 1; i >= 0; i--) {
    if (!places[i].runner) continue;
    places[i].el.remove();
    places.splice(i, 1);
  }
  const crowded = boats.length > FLEET.fit;
  boats.forEach((b, i) => {
    const el = h("div", { class: "dive-place runner" + (b.online ? "" : " offline") }, h("span", { class: "name" }, b.more ? `${b.more} more runners` : b.name));
    tags.append(el);
    // Side by side, every other label sits higher so neighbours both fit.
    const y = (TENDER.mastTop + 0.5) * b.scale + (crowded && i % 2 ? 1.4 : 0);
    places.push({ el, x: b.x, y, z: b.z, rank: 2, runner: b.key });
  });
}

function setPOILabels() {
  const key = [...pois.values()].map((p) => p.id + p.name + p.color).join("|");
  if (key === poiKey) return;
  poiKey = key;
  scene.setPOIs([...pois.values()]);
  for (const pl of places.splice(0)) pl.el.remove();
  fleetKey = ""; // their labels went too
  for (const p of pois.values()) {
    const el = h("div", { class: "dive-poi" },
      h("div", { class: "head" }, h("span", { class: "dot", style: `background:${hex(p.color)}` }), h("span", { class: "name" }, p.name)),
      h("div", { class: "where" }, p.place), h("div", { class: "work" }));
    tags.append(el);
    places.push({ el, x: p.x, y: p.y + 1.5, z: p.z, rank: 1, poi: p, work: "" });
  }
  const boatEl = h("div", { class: "dive-place boat" }, h("span", { class: "name" }, "Dive boat"), h("span", { class: "where" }));
  const stopEl = h("div", { class: "dive-place" }, h("span", { class: "name" }, "Safety stop · 5 m"));
  tags.append(boatEl, stopEl);
  places.push({ el: boatEl, x: BOAT.x0 + 3.5, y: 5.4, z: 0, rank: 100, boat: true }, { el: stopEl, x: BAR.x0 - 0.6, y: BAR.y + 0.5, z: BAR.z, rank: 99 });
  const chestEl = h("div", { class: "dive-place chest" }, h("span", { class: "name" }));
  tags.append(chestEl);
  places.push({ el: chestEl, x: CHEST.x, y: CHEST.rimY + 1, z: CHEST.z, rank: 5, chest: true });
  setChestLabel();
}

// setChestLabel says, over the chest, today's merges and a usual day's by
// now, in gold when today is ahead.
function setChestLabel() {
  const pl = places.find((p) => p.chest);
  if (!pl || !chest) return;
  const s = chestWords(chest, { short: box.clientWidth < 760 });
  const el = pl.el.firstChild;
  setText(el, s);
  pl.el.classList.toggle("above", chest.avg != null && chest.merged > chest.avg);
  // Over the pile or the lid, whichever is higher.
  pl.y = CHEST.rimY + Math.max(1, Math.max(chest.height, chest.usual || 0) + 0.45) * CHEST.scale;
}

// setWork lists, in each project's label, the tasks working there: a few
// titles, and how many more.
function setWork(data) {
  const byProject = new Map();
  for (const t of data.tasks || []) {
    if (t.state !== "running") continue;
    if (!byProject.has(t.project_id)) byProject.set(t.project_id, []);
    byProject.get(t.project_id).push(t);
  }
  const lines = box.clientWidth < 760 ? 1 : 3;
  for (const pl of places) {
    if (!pl.poi) continue;
    const list = byProject.get(pl.poi.id) || [];
    const shown = list.slice(0, lines).map((t) => labelText(t.title, 30));
    if (list.length > lines) shown.push(`+${list.length - lines} more`);
    const checking = list.filter((t) => t.checking).length, working = list.length - checking;
    const where = pl.poi.place + (working ? ` · ${working} working` : "") + (checking ? ` · ${checking} checking` : "");
    const key = where + "|" + shown.join("|");
    pl.rank = list.length ? ALWAYS + list.length : 1;
    pl.el.classList.toggle("busy", list.length > 0);
    if (key === pl.work) continue;
    pl.work = key;
    pl.el.querySelector(".where").textContent = where;
    pl.el.querySelector(".work").replaceChildren(...shown.map((s) => h("div", {}, s)));
  }
}

// The boat's label counts who is aboard: drafts kitting up, merges back.
function setBoatLabel(c) {
  const pl = places.find((p) => p.boat);
  if (!pl) return;
  const parts = [];
  if (c.drafts) parts.push(c.drafts + " kitting up");
  if (c.merged) parts.push(c.merged + " back aboard");
  const s = parts.join(" · ");
  const el = pl.el.lastChild;
  setText(el, s);
}

// ---- the HUD ----

function buildHUD() {
  const count = (k, words) => h("div", { class: "c" }, h("b", { "data-k": k }, "0"), h("span", {}, words));
  hud = h("div", { class: "dive-hud" },
    h("div", { class: "top" }, h("span", { class: "org" }, ctx.brand), h("span", { class: "clock num" }, "")),
    h("div", { class: "status" }, h("span", { class: "sym" }), h("span", { class: "txt" }, "Loading…")),
    h("div", { class: "weather", hidden: "" }),
    h("div", { class: "counts" },
      count("water", "in the water"), count("working", "working"), count("checking", "checking"), count("stop", "at the safety stop"), count("board", "back on board today")),
    h("div", { class: "legend" },
    h("div", {}, h("b", {}, "Boat"), " drafts kitting up, and merged tasks back aboard"),
    h("div", {}, h("b", {}, "By the line"), " queued; holding it: blocked"),
    h("div", {}, h("b", {}, "At the wreck"), " running, at its project's light"),
    h("div", {}, h("b", {}, "Holding a slate ✓"), " running checks: Claude is done"),
    h("div", {}, h("b", {}, "Safety stop"), " in review and merging, until merged"),
    h("div", {}, h("b", {}, "Treasure chest"), " today's merges; dashed: a usual day by now"),
    h("div", {}, h("b", {}, "Small boats"), " runners: a light per slot, lit while busy"),
    h("div", {}, h("b", {}, "Weather"), " Claude usage: a storm if it will run out"),
    h("div", {}, h("b", {}, "Flag at half-mast"), " the queue is paused"),
      h("div", {}, h("b", { class: "orange" }, "Orange buoy"), " failed")));
  return hud;
}

function setHUD(data) {
  const scope = data.project ? data.project : "all projects";
  const org = hud.querySelector(".org");
  const s = (data.org || ctx.brand) + " · " + scope + (data.privacy ? " · public view" : "");
  setText(org, s);
  const st = data.status || {};
  hud.dataset.level = st.level || "ok";
  hud.querySelector(".sym").textContent = STATUS_SYMBOL[st.level] || "";
  hud.querySelector(".status .txt").textContent = st.label || "";
  setWeatherLine(data);
  const c = counts(data);
  for (const el of hud.querySelectorAll("b[data-k]")) el.textContent = String(c[el.dataset.k]);
  setBoatLabel(c);
}

// setWeatherLine says the weather in the HUD, as the scene shows it: the
// fullest usage window (usage numbers are fine in the public view), and a
// paused queue. Nothing when usage isn't known and the queue runs.
function setWeatherLine(data) {
  const w = weatherOf(data);
  scene?.setWeather(w);
  const el = hud.querySelector(".weather");
  const parts = [];
  if (w.words) parts.push(w.words);
  if (w.paused) parts.push("Queue paused");
  const s = parts.join(" · ");
  setText(el, s);
  el.hidden = !s;
  el.dataset.state = w.state;
}

function setClock() {
  const el = hud?.querySelector(".clock");
  if (el) {
    setText(el, hhmm(new Date(ctx.liveNow())));
  }
}

// ---- a tapped or focused diver's card ----

// showCard shows diver id's card by x, y, for 8 s, or, for a diver focused
// with the keyboard (keyed), until the focus leaves it. No id hides it.
let cardTimer = 0;
function showCard(id, x, y, keyed = false) {
  clearTimeout(cardTimer);
  card.classList.toggle("keyed", keyed);
  const d = id && divers.get(id);
  if (!d) {
    card.hidden = true;
    return;
  }
  const t = d.task;
  const sp = speechOf(t, d.run, ctx.now());
  card.replaceChildren(
    h("div", { class: "title" }, String(t.title || "").trim() || "Task"),
    h("div", { class: "meta" }, h("span", { class: "dot", style: `background:#${d.color.toString(16).padStart(6, "0")}` }), t.project || "Project"),
    h("div", { class: "meta" }, stateWord(t) + (t.since ? " · " + age(ctx.now() - Date.parse(t.since)) : "")),
    ...(sp ? [h("div", { class: "meta" }, sp.checking ? "Claude is done; the project's checks run" : SAY_NAMES[sp.kind])] : []),
    // Only the count: a team's goal or parent may not be named here.
    ...(teams.get(teamOf(t)) > 1 ? [h("div", { class: "meta" }, `Buddy team of ${teams.get(teamOf(t))}`)] : []),
    ...(d.catch ? [h("div", { class: "meta" }, "Catch: " + catchWords(d.catch))] : []));
  card.hidden = false;
  const w = box.clientWidth, ht = box.clientHeight;
  card.style.left = Math.min(Math.max(8, x + 16), w - card.offsetWidth - 8) + "px";
  card.style.top = Math.min(Math.max(8, y + 16), ht - card.offsetHeight - 8) + "px";
  if (!keyed) cardTimer = setTimeout(() => (card.hidden = true), 8000);
}

function onTap(e) {
  const r = canvas.getBoundingClientRect();
  showCard(scene.pick(e.clientX - r.left, e.clientY - r.top), e.clientX - r.left, e.clientY - r.top);
}

// ---- the tasks as text ----
//
// The canvas and its labels say nothing to a screen reader or a keyboard,
// so the tasks are also a list, out of sight: a button for each, which
// shows its diver's card while it has the focus.

// setList matches the list to the divers. It changes the buttons in place:
// one that has the focus keeps it from poll to poll.
function setList() {
  const items = new Map([...list.children].map((li) => [li.firstChild.dataset.id, li]));
  for (const d of divers.values()) {
    if (d.leaving) continue;
    let li = items.get(d.id);
    items.delete(d.id);
    if (!li) {
      li = h("li", {}, h("button", { type: "button", "data-id": d.id }));
      list.append(li);
    }
    setText(li.firstChild, taskLine(d.task));
  }
  for (const li of items.values()) {
    // The focus moves on from a task that is gone.
    if (li.contains(document.activeElement)) (li.nextSibling || li.previousSibling)?.firstChild.focus();
    li.remove();
  }
  list.hidden = !list.children.length;
  const at = document.activeElement;
  if (list.contains(at)) showFocused(at);
  else if (card.classList.contains("keyed")) showCard(null);
}

// showFocused shows the card of the diver whose button is btn, beside it
// (or in the middle, for a diver out of view).
function showFocused(btn) {
  const d = divers.get(btn.dataset.id);
  const p = d && scene.project(d.pos.x, d.pos.y, d.pos.z);
  showCard(btn.dataset.id, p ? p.x : box.clientWidth / 2, p ? p.y : box.clientHeight / 2, true);
  btn.setAttribute("aria-describedby", card.id);
}

function onListFocus(e) {
  const btn = e.target.closest("button");
  if (btn) showFocused(btn);
}

function onListBlur(e) {
  e.target.removeAttribute("aria-describedby");
  showCard(null);
}

// ---- the view ----

// Space shows or hides the GUI (the HUD, the labels and a tapped diver's
// card), for a clear view of the scene. Esc closes the card, and leaves its
// button, so Space works again.
function onKey(e) {
  if (e.key === "Escape" && !card.hidden) {
    if (list.contains(document.activeElement)) document.activeElement.blur();
    showCard(null);
    return;
  }
  if (e.key !== " " || e.repeat || e.ctrlKey || e.metaKey || e.altKey) return;
  if (e.target.closest?.("input, textarea, select, button, [contenteditable]")) return;
  e.preventDefault();
  box?.classList.toggle("gui-off");
}

function onResize() {
  scene.resize(box.clientWidth, box.clientHeight);
  for (const d of divers.values()) d.tagW = d.tagH = d.sayW = d.sayH = 0;
  setChestLabel();
  if (drawn && fleet(runners, maxBoats()).length !== boats.length) {
    setFleet();
    lineTo = new Map(diveLines(lastRunning, boats));
  }
}

export default {
  id: "dive",
  name: "Dive",
  async mount(el, c) {
    ctx = c;
    root = el;
    css = await ctx.stylesheet("dive.css");
    canvas = h("canvas", { class: "dive-canvas", role: "img", "aria-label": "The board as a dive: a boat, a wreck, and a diver for each task" });
    tags = h("div", { class: "dive-tags", "aria-hidden": "true" });
    card = h("div", { class: "dive-card", id: "dive-card", hidden: "" });
    list = h("ul", { class: "dive-list", role: "list", "aria-label": "Tasks in the scene", hidden: "" });
    box = h("div", { class: "dive" }, canvas, tags, buildHUD(), list, card);
    root.replaceChildren(box);
    try {
      scene = createScene(canvas, { reducedMotion: calm() });
    } catch (e) {
      root.replaceChildren();
      css.remove();
      throw new Error("this screen can't draw 3D (WebGL is off or missing)", { cause: e });
    }
    addEventListener("resize", onResize);
    addEventListener("keydown", onKey);
    canvas.addEventListener("click", onTap);
    list.addEventListener("focusin", onListFocus);
    list.addEventListener("focusout", onListBlur);
    list.addEventListener("click", onListFocus); // a screen reader's click may not focus
    onResize();
    setClock();
    lastT = clock();
    raf = requestAnimationFrame(frame);
  },
  update(data) {
    pois = layoutPOIs(data.projects || []);
    setPOILabels();
    runners = data.runners || [];
    lastRunning = data.running || [];
    setFleet();
    lineTo = new Map(diveLines(lastRunning, boats));
    setWork(data);
    syncDivers(data);
    setList();
    setHUD(data);
    lastData = data;
    chest = null; // recounted next frame
    drawn = true;
  },
  tick() {
    setClock();
  },
  stale(info) {
    box?.classList.toggle("stale", info.stale);
  },
  unmount() {
    cancelAnimationFrame(raf);
    removeEventListener("resize", onResize);
    removeEventListener("keydown", onKey);
    clearTimeout(cardTimer);
    scene?.dispose();
    scene = null;
    divers.clear();
    links = [];
    teams = new Map();
    boats = [];
    runners = [];
    lastRunning = [];
    lineTo = new Map();
    fleetKey = "";
    lastData = null;
    chest = null;
    chestPending = -1;
    flights = [];
    places.length = 0;
    pois = new Map();
    poiKey = "";
    drawn = false;
    root?.replaceChildren();
    css?.remove();
  },
};
