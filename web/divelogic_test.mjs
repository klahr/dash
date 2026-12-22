import { test } from "node:test";
import assert from "node:assert/strict";
import {
  BAG, BOAT, CHEST, LADDER, chestHeight, chestOf, chestWords, dropAt, LINE, SAFETY_Y, SEABED_Y, STOP_S, SURFACE_Y, WRECK_SLOTS, POSE,
  catchOf, catchWords, colorOf, counts, diverLook, entersFromBoat, hash, labelText, layoutPOIs, leavingPath, mergedFade, MERGED_FADE_MS, MERGED_STAY_MS,
  FLEET, diveLines, fleet, ROPE, buddyLinks, ropePoint, ropeSag, ropeSpans, teamOf, teamSizes,
  pathDuration, planPath, samplePath, targets, SAY_KINDS, SAY_MS, sayOffset, speechOf, stateWord, STATE_WORDS, taskLine, weatherOf,
} from "./static/wallviews/divelogic.js";

const projects = (n) => Array.from({ length: n }, (_, i) => ({ id: "p" + String(i).padStart(3, "0"), name: "Project " + i, color: "" }));
const task = (id, state, extra = {}) => ({ id, state, project_id: "p000", since: "2026-12-04T10:00:00Z", title: "T " + id, ...extra });

test("hash is stable and unsigned", () => {
  assert.equal(hash("abc"), hash("abc"));
  assert.notEqual(hash("abc"), hash("abd"));
  assert.ok(hash("x") >= 0 && hash("x") < 2 ** 32);
});

test("a project's colour is its own, else a stable fallback", () => {
  assert.equal(colorOf("#ff0000", "a"), 0xff0000);
  assert.equal(colorOf("", "a"), colorOf(undefined, "a"));
  assert.equal(typeof colorOf("nonsense", "b"), "number");
});

test("POIs are stable, distinct, and the wreck fills first", () => {
  const ps = projects(3);
  const a = layoutPOIs(ps), b = layoutPOIs([...ps].reverse());
  for (const p of ps) assert.deepEqual(a.get(p.id), b.get(p.id), "same place in any order");
  for (const poi of a.values()) assert.ok(WRECK_SLOTS.some((s) => s.name === poi.place), "on the wreck");
  const many = layoutPOIs(projects(25));
  assert.equal(many.size, 25);
  const spots = new Set([...many.values()].map((p) => `${p.x.toFixed(2)},${p.z.toFixed(2)},${p.y.toFixed(2)}`));
  assert.equal(spots.size, 25, "no two projects share a spot");
  const onWreck = [...many.values()].filter((p) => p.place !== "Seabed").length;
  assert.equal(onWreck, WRECK_SLOTS.length);
  for (const p of many.values()) assert.ok(p.y < SAFETY_Y - 5 && p.y >= SEABED_Y, `${p.place} is deep`);
});

test("each state has its place", () => {
  const pois = layoutPOIs(projects(1));
  const poi = pois.get("p000");
  const ts = targets([
    task("d", "draft"), task("q", "queued"), task("b", "blocked"), task("r", "running"),
    task("v", "review"), task("m1", "merging", { since: "2026-12-04T09:00:00Z" }), task("m2", "merging"),
    task("x", "merged"), task("f", "failed"),
  ], pois);
  const at = (id) => ts.get(id);
  assert.equal(at("d").pose, POSE.sit);
  assert.ok(at("d").y > SURFACE_Y && at("d").x >= BOAT.x0 && at("d").x <= BOAT.x1, "draft on the boat");
  assert.ok(at("x").y > SURFACE_Y, "merged on the boat");
  assert.ok(at("q").y < SURFACE_Y && at("q").y > SAFETY_Y, "queued near the surface");
  assert.ok(Math.abs(at("b").x - LINE.x) < 1, "blocked on the line");
  assert.ok(Math.hypot(at("r").x - poi.x, at("r").z - poi.z) < 3, "running at its POI");
  assert.ok(Math.abs(at("v").y - SAFETY_Y) < 2, "review at the safety stop");
  assert.ok(Math.abs(at("m1").y - SAFETY_Y) < 2 && Math.abs(at("m2").y - SAFETY_Y) < 2, "merging waits at the safety stop");
  assert.ok(Math.abs(at("m1").x - LADDER.x) < 1.5, "the oldest merging task is at the ladder's end of the bar");
  assert.ok(at("m2").x > at("m1").x && at("v").x > at("m2").x, "then the next merging one, then review");
  assert.equal(at("f").pose, POSE.limp);
  assert.ok(at("f").y < SURFACE_Y && at("f").y > -2, "failed floats at the surface");
});

test("divers at one POI spread around it", () => {
  const pois = layoutPOIs(projects(1));
  const ts = targets(["a", "b", "c", "d"].map((id) => task(id, "running")), pois);
  const ps = [...ts.values()];
  for (let i = 0; i < ps.length; i++)
    for (let j = i + 1; j < ps.length; j++) assert.ok(Math.hypot(ps[i].x - ps[j].x, ps[i].z - ps[j].z) > 1, "apart");
});

test("a full boat hides the extra divers", () => {
  const ts = targets(Array.from({ length: 40 }, (_, i) => task("d" + i, "draft", { since: new Date(Date.UTC(2026, 0, 1, 0, i)).toISOString() })), new Map());
  assert.equal([...ts.values()].filter((t) => t.hidden).length, 16);
});

test("off the boat is a backward roll, and the path is continuous", () => {
  const pois = layoutPOIs(projects(1));
  const from = targets([task("a", "draft")], pois).get("a");
  const to = targets([task("a", "queued")], pois).get("a");
  const legs = planPath(from, "draft", to);
  assert.ok(legs.some((l) => l.roll), "rolls");
  assert.ok(!planPath(from, "draft", to, { reducedMotion: true }).some((l) => l.roll), "no roll with reduced motion");
  const start = samplePath(legs, 0);
  assert.ok(Math.abs(start.x - from.x) < 1e-9 && Math.abs(start.y - from.y) < 1e-9, "starts where it is");
  const end = samplePath(legs, pathDuration(legs) + 1);
  assert.ok(end.done && Math.abs(end.x - to.x) < 1e-9 && Math.abs(end.z - to.z) < 1e-9, "ends at the target");
  for (let i = 1; i < legs.length; i++) assert.deepEqual(legs[i].from, legs[i - 1].to, "legs join");
});

test("the descent goes down the line, the ascent up it, and back on board climbs the ladder", () => {
  const pois = layoutPOIs(projects(1));
  const q = targets([task("a", "queued")], pois).get("a");
  const r = targets([task("a", "running")], pois).get("a");
  const v = targets([task("a", "review")], pois).get("a");
  const m = targets([task("a", "merged")], pois).get("a");
  const down = planPath(q, "queued", r);
  assert.ok(down.some((l) => Math.abs(l.to.x - LINE.x) < 1 && l.to.y < SAFETY_Y), "down the line");
  const up = planPath(r, "running", v);
  assert.ok(up.length >= 2 && Math.abs(up[0].to.x - LINE.x) < 1, "up the line");
  const climb = planPath(v, "review", m);
  assert.ok(climb.some((l) => l.pose === POSE.climb && Math.abs(l.to.x - LADDER.x) < 1), "up the ladder");
  assert.ok(samplePath(climb, 1e9).y > SURFACE_Y);
});

test("a diver coming up from the wreck stops at 5 m before going on up", () => {
  const pois = layoutPOIs(projects(1));
  const r = targets([task("a", "running")], pois).get("a");
  for (const state of ["merged", "queued"]) {
    const to = targets([task("a", state)], pois).get("a");
    const legs = planPath(r, "running", to);
    const stop = legs.findIndex((l) => l.pose === POSE.hold && l.dur >= STOP_S && Math.abs(l.to.y - SAFETY_Y) < 2 && dist0(l) < 0.01);
    assert.ok(stop > 0, `${state}: a pause at the safety stop`);
    assert.ok(legs.slice(0, stop).every((l) => l.to.y < SAFETY_Y + 1), `${state}: nothing above the stop before it`);
  }
  // From the stop itself (review, merging), straight up.
  const v = targets([task("a", "review")], pois).get("a");
  const m = targets([task("a", "merged")], pois).get("a");
  assert.ok(!planPath(v, "review", m).some((l) => l.dur >= STOP_S && dist0(l) < 0.01), "no second pause");
});

const dist0 = (l) => Math.hypot(l.to.x - l.from.x, l.to.y - l.from.y, l.to.z - l.from.z);

test("a task that starts between polls rolls off the boat and descends the line", () => {
  assert.ok(entersFromBoat("running") && entersFromBoat("queued") && entersFromBoat("blocked"));
  assert.ok(!entersFromBoat("draft") && !entersFromBoat("review") && !entersFromBoat("failed"));
  const pois = layoutPOIs(projects(1));
  const r = targets([task("a", "running")], pois).get("a");
  const legs = planPath({ x: BOAT.x1 - 4, y: BOAT.deckY + 0.35, z: BOAT.halfWidth + 0.05 }, "draft", r);
  const roll = legs.findIndex((l) => l.roll);
  const line = legs.findIndex((l) => Math.abs(l.to.x - LINE.x) < 1 && l.to.y < SAFETY_Y - 3);
  assert.ok(roll >= 0 && line > roll, "rolls in, then down the line");
  const end = samplePath(legs, pathDuration(legs) + 1);
  assert.ok(Math.abs(end.x - r.x) < 1e-9 && Math.abs(end.y - r.y) < 1e-9, "ends at its project");
});

test("a task that leaves swims out of view", () => {
  const legs = leavingPath({ x: 10, y: -20, z: 0 }, "running");
  const end = samplePath(legs, 1e9);
  assert.ok(Math.abs(end.x) > 50);
});

test("a merged diver stays, then fades", () => {
  const since = "2026-12-04T10:00:00Z", t0 = Date.parse(since);
  assert.equal(mergedFade(since, t0 + 1000), 1);
  assert.equal(mergedFade(since, t0 + MERGED_STAY_MS + MERGED_FADE_MS / 2), 0.5);
  assert.equal(mergedFade(since, t0 + MERGED_STAY_MS + MERGED_FADE_MS * 2), 0);
});

test("labels fall back to Task and are short", () => {
  assert.equal(labelText(""), "Task");
  assert.equal(labelText("  "), "Task");
  assert.equal(labelText("Fix it"), "Fix it");
  const long = labelText("A very long title that goes on and on and on", 20);
  assert.equal(long.length, 20);
  assert.ok(long.endsWith("…"));
});

test("looks vary by id and are stable", () => {
  assert.deepEqual(diverLook("a"), diverLook("a"));
  const looks = new Set(["a", "b", "c", "d", "e", "f"].map((id) => JSON.stringify(diverLook(id))));
  assert.ok(looks.size > 1);
});

test("the HUD's counts", () => {
  const c = counts({ stages: { merged_today: 7 }, tasks: [task("1", "draft"), task("2", "running"), task("3", "review"), task("4", "merging"), task("5", "queued"), task("6", "failed"), task("7", "merged")] });
  assert.deepEqual({ water: c.water, working: c.working, stop: c.stop, board: c.board, drafts: c.drafts }, { water: 5, working: 1, stop: 2, board: 7, drafts: 1 });
  assert.equal(counts({}).water, 0);
});

test("a working diver says what its agent does, for a while", () => {
  const at = "2026-12-04T10:00:00Z", t0 = Date.parse(at);
  const run = { id: "a", activity_kind: "edit", activity_at: at };
  assert.deepEqual(speechOf(task("a", "running"), run, t0 + 1000), { kind: "edit", at: t0 });
  assert.equal(speechOf(task("a", "running"), run, t0 + SAY_MS + 1), null, "quiet too long");
  assert.equal(speechOf(task("a", "review"), run, t0), null, "not running");
  assert.equal(speechOf(task("a", "running"), null, t0), null, "no running entry");
  assert.equal(speechOf(task("a", "running"), { ...run, activity_kind: "" }, t0), null, "no kind");
  assert.equal(speechOf(task("a", "running"), { ...run, activity_kind: "dance" }, t0), null, "a kind it has no icon for");
  assert.equal(speechOf(task("a", "running"), { ...run, activity_at: undefined }, t0), null, "no time");
  for (const k of SAY_KINDS) assert.equal(speechOf(task("a", "running"), { ...run, activity_kind: k }, t0)?.kind, k);
});

test("a speech bubble moves aside to keep clear, else hides", () => {
  assert.deepEqual(sayOffset(100, 100, 40, 30, []), { dx: 0, dy: 0, r: { x0: 80, x1: 120, y0: 70, y1: 100 } });
  // A label right over the diver: the bubble moves past it.
  const label = { x0: 70, x1: 130, y0: 60, y1: 100 };
  const o = sayOffset(100, 100, 40, 30, [label]);
  assert.ok(o && (o.dx !== 0 || o.dy < 0), "moved");
  assert.ok(o.r.x1 <= label.x0 || o.r.x0 >= label.x1 || o.r.y1 <= label.y0 || o.r.y0 >= label.y1, "clear of the label");
  // Two divers side by side: the second bubble doesn't sit on the first's.
  const a = sayOffset(100, 100, 40, 30, []), b = sayOffset(110, 100, 40, 30, [a.r]);
  assert.ok(b.r.x1 <= a.r.x0 || b.r.x0 >= a.r.x1 || b.r.y1 <= a.r.y0 || b.r.y0 >= a.r.y1);
  assert.equal(sayOffset(100, 100, 40, 30, [{ x0: 0, x1: 300, y0: 0, y1: 300 }]), null, "nowhere free");
});

test("the catch bag: none for an empty diff, log-sized and capped, split green and red", () => {
  assert.equal(catchOf(task("a", "running"), null, null), null);
  assert.equal(catchOf(task("a", "review", { add: 0, del: 0 }), { add: 0, del: 0, files: 3 }, null), null);
  const small = catchOf(task("a", "review", { add: 5 }), null, null);
  const big = catchOf(task("a", "review", { add: 4000, del: 1000 }), null, null);
  const huge = catchOf(task("a", "review", { add: 900000 }), null, null);
  assert.ok(small.size >= BAG.min && small.size < big.size, "it grows with the lines");
  assert.ok(big.size <= BAG.max && huge.size === BAG.max, "up to a cap");
  assert.ok(small.size > BAG.min + 0.1 && big.size - small.size < 0.6, "5 and 5,000 lines both look sensible");
  // Only added lines: all green; only removed: all red.
  assert.equal(small.green, small.items);
  assert.equal(catchOf(task("a", "merged", { del: 7 }), null, null).green, 0);
  // The items are the files, capped; with both kinds, one of each at least.
  const run = catchOf(task("a", "running", { add: 1, del: 1 }), { add: 90, del: 10, files: 4 }, null, 4);
  assert.deepEqual([run.add, run.del, run.items, run.green], [90, 10, 4, 3], "running[]'s counts come first");
  assert.equal(catchOf(task("a", "running"), { add: 5, del: 5, files: 50 }, null, 50).items, BAG.items);
  const one = catchOf(task("a", "review"), null, { add: 300, del: 1 }, 1);
  assert.deepEqual([one.items, one.green], [2, 1], "a needs[] entry counts too, and both kinds show");
  assert.equal(catchWords(run), "+90 −10 · 4 files");
  assert.equal(catchWords(catchOf(task("a", "review", { add: 1200 }), null, null)), "+1,200 −0");
});

test("a task's buddy team is its goal's, else its parent's", () => {
  assert.equal(teamOf(task("a", "running")), "");
  assert.equal(teamOf(task("a", "running", { parent: "P" })), "parent:P");
  assert.equal(teamOf(task("a", "running", { parent: "P", goal: "G" })), "goal:G", "goal wins");
});

test("buddies take neighbouring spots, and others keep theirs", () => {
  const pois = layoutPOIs(projects(1));
  const at = (min) => `2026-12-04T10:0${min}:00Z`;
  const solo = [task("a", "running", { since: at(0) }), task("b", "running", { since: at(1) }), task("c", "running", { since: at(2) })];
  const before = targets(solo, pois);
  // d, the newest, is a's buddy: it slots in right after a.
  const ts = targets([...solo, task("d", "running", { since: at(3), goal: "G" })].map((t) => (t.id === "a" ? { ...t, goal: "G" } : t)), pois);
  assert.equal(ts.get("a").slot, 0);
  assert.equal(ts.get("d").slot, 1, "next to its buddy");
  assert.equal(ts.get("b").slot, 2);
  assert.deepEqual([before.get("a").x, before.get("a").z].map(Math.round), [ts.get("a").x, ts.get("a").z].map(Math.round), "the team's first keeps its place");
  // Without teams, the same tasks order by age alone.
  const plain = targets([...solo, task("d", "running", { since: at(3) })], pois);
  assert.deepEqual(["a", "b", "c", "d"].map((id) => plain.get(id).slot), [0, 1, 2, 3]);
});

test("buddy lines join each to the next in the water, not on the boat", () => {
  const pois = layoutPOIs(projects(1));
  const list = [
    task("a", "running", { parent: "P", since: "2026-12-04T10:00:00Z" }), task("b", "running", { parent: "P", since: "2026-12-04T10:01:00Z" }),
    task("c", "review", { parent: "P" }), task("d", "draft", { parent: "P" }), task("e", "queued", { parent: "Q" }), task("f", "queued"),
  ];
  const links = buddyLinks(list, targets(list, pois));
  assert.deepEqual(links, [["a", "b"], ["b", "c"]], "a chain, not every pair; the draft and lone ones have none");
  assert.equal(teamSizes(list).get("parent:P"), 4);
});

test("buddy lines part into stubs as buddies draw apart, without a jump", () => {
  assert.deepEqual(ropeSpans(1), [[0, 1]]);
  assert.deepEqual(ropeSpans(ROPE.max), [[0, 1]]);
  const just = ropeSpans(ROPE.max + 0.01);
  assert.equal(just.length, 2);
  assert.ok(just[0][1] > 0.49, "it parts in the middle");
  const far = ropeSpans(40);
  assert.ok(Math.abs(far[0][1] * 40 - ROPE.stub) < 1e-9 && Math.abs((1 - far[1][0]) * 40 - ROPE.stub) < 1e-9, "only stubs across the scene");
  assert.ok(ropeSag(0.5) > ropeSag(ROPE.max), "slack when close");
  const p = ropePoint({ x: 0, y: 0, z: 0 }, { x: 2, y: 0, z: 0 }, 0.5, 0.3);
  assert.deepEqual(p, { x: 1, y: -0.3, z: 0 });
});

test("a failed team floats together", () => {
  const list = [task("a", "failed", { goal: "G" }), task("b", "failed", { goal: "G", since: "2026-12-04T10:05:00Z" }), task("c", "failed")];
  const ts = targets(list, new Map());
  assert.ok(Math.hypot(ts.get("a").x - ts.get("b").x, ts.get("a").z - ts.get("b").z) < 2);
  assert.deepEqual(ts.get("a"), targets([task("a", "failed"), task("c", "failed")], new Map()).get("a"), "the first keeps its own spot");
});

test("teams work on public-mode data: ids only, no names", () => {
  const pois = layoutPOIs(projects(1));
  const anon = (id, extra) => task(id, "queued", { title: "Task in Project A", ...extra });
  const list = [anon("a", { goal: "01HX" }), anon("b", { goal: "01HX" })];
  assert.deepEqual(buddyLinks(list, targets(list, pois)), [["a", "b"]]);
});

test("each runner has a boat, with a light per slot lit for each busy one", () => {
  const boats = fleet([
    { name: "Runner A", online: true, busy: 2, slots: 4 },
    { name: "Runner B", online: true, paused: true, busy: 0, slots: 2 },
    { name: "Runner C", online: false, busy: 0, slots: 3 },
  ]);
  assert.equal(boats.length, 3);
  assert.deepEqual(boats.map((b) => [b.name, b.lights, b.lit, b.online, b.paused]),
    [["Runner A", 4, 2, true, false], ["Runner B", 2, 0, true, true], ["Runner C", 3, 0, false, false]]);
  for (const b of boats) {
    assert.equal(b.scale, FLEET.size);
    assert.ok(b.x > FLEET.x0 && b.x < FLEET.x1 && b.z === FLEET.z);
  }
  assert.ok(boats[0].x < boats[1].x && boats[1].x < boats[2].x, "in the data's order");
  // An offline runner's lights are dark, busy or not; busy past its slots shows them all lit.
  assert.equal(fleet([{ name: "x", online: false, busy: 2, slots: 2 }])[0].lit, 0);
  assert.deepEqual(fleet([{ name: "x", online: true, busy: 3, slots: 2 }]).map((b) => [b.lights, b.lit]), [[3, 3]]);
  assert.equal(fleet([{ name: "x", online: true, busy: 1, slots: 40 }])[0].lights, FLEET.lights);
  assert.deepEqual(fleet(null), []);
});

test("many runners: smaller boats, then one boat for the rest", () => {
  const rs = (n) => Array.from({ length: n }, (_, i) => ({ name: "R" + i, online: i % 2 === 0, paused: i === 8, busy: 1, slots: 2 }));
  const six = fleet(rs(6), 8);
  assert.equal(six.length, 6);
  const k = six[0].scale / FLEET.size;
  assert.ok(k < 1 && k >= FLEET.minScale);
  for (let i = 1; i < 6; i++) assert.ok(six[i].x - six[i - 1].x >= FLEET.len * k, "boats don't overlap");
  assert.ok(six[5].x < FLEET.x1);
  const many = fleet(rs(12), 8);
  assert.equal(many.length, 8);
  const rest = many[7];
  assert.equal(rest.more, 5);
  assert.equal(rest.name, "", "the boat for the rest has no name");
  assert.deepEqual(rest.names, ["R7", "R8", "R9", "R10", "R11"]);
  assert.equal(rest.slots, 10);
  assert.equal(rest.online, true);
  assert.equal(rest.paused, false, "not every online one is paused");
  assert.ok(many[7].x < FLEET.x1);
});

test("dive lines run from a working diver to its runner's boat, unless there are too many", () => {
  const boats = fleet([{ name: "A", online: true, busy: 1, slots: 2 }, { name: "B", online: true, busy: 1, slots: 2 }, { name: "C", online: true }], 2);
  const lines = diveLines([{ id: "t1", runner: "A" }, { id: "t2", runner: "C" }, { id: "t3", runner: "a runner" }], boats);
  assert.deepEqual(lines, [["t1", 0], ["t2", 1]], "C is on the boat for the rest; an unknown runner has no line");
  const crowd = Array.from({ length: FLEET.lineMax + 1 }, (_, i) => ({ id: "t" + i, runner: "A" }));
  assert.deepEqual(diveLines(crowd, boats), []);
  assert.equal(diveLines(crowd.slice(1), boats).length, FLEET.lineMax);
});

test("the weather follows the fullest usage window", () => {
  const win = (name, utilization, extra = {}) => ({ name, utilization, ...extra });
  const usage = (windows, known = true) => ({ usage: { known, windows, accounts: [] } });

  const unknown = weatherOf(usage([win("five_hour", 0.99, { runs_out: true })], false));
  assert.equal(unknown.state, "calm", "unknown usage is plain calm");
  assert.equal(unknown.rough, 0);
  assert.equal(unknown.storm, false);
  assert.equal(unknown.words, "");
  assert.equal(weatherOf(null).state, "calm");
  assert.equal(weatherOf({}).known, false);

  const calm = weatherOf(usage([win("five_hour", 0.3), win("seven_day", 0.55)]));
  assert.equal(calm.state, "calm");
  assert.equal(calm.rough, 0);
  assert.equal(calm.window.name, "seven_day", "the fullest window");
  assert.match(calm.words, /weekly limit at 55%/);

  const choppy = weatherOf(usage([win("five_hour", 0.8), win("seven_day", 0.2)]));
  assert.equal(choppy.state, "choppy");
  assert.ok(Math.abs(choppy.rough - 0.5) < 1e-9, "half way from calm to full");
  const rougher = weatherOf(usage([win("five_hour", 0.95)]));
  assert.ok(rougher.rough > choppy.rough && rougher.rough < 1);

  const storm = weatherOf(usage([win("five_hour", 0.4, { runs_out: true }), win("seven_day", 0.7)]));
  assert.equal(storm.state, "storm", "running out is a storm, however full");
  assert.equal(storm.rough, 1);
  assert.equal(storm.window.name, "five_hour");
  assert.match(storm.words, /^Storm: 5-hour limit runs out \(40%\)/);
  assert.equal(weatherOf(usage([win("seven_day", 1)])).state, "storm", "a full window is a storm too");
});

test("with several accounts, the weather is the roomiest account's", () => {
  const acct = (label, ...windows) => ({ label, windows });
  const data = (accounts, paused = false) => ({ usage: { known: true, windows: accounts[0].windows, accounts }, queue: { paused } });
  const out = acct("A", { name: "five_hour", utilization: 1, runs_out: true });
  const fine = acct("B", { name: "five_hour", utilization: 0.2 }, { name: "seven_day", utilization: 0.7 });
  const w = weatherOf(data([out, fine]));
  assert.equal(w.state, "choppy", "B still runs the queue: its fullest window, 70%");
  assert.equal(w.window.name, "seven_day");
  const both = weatherOf(data([out, acct("B", { name: "seven_day", utilization: 0.5, runs_out: true })], true));
  assert.equal(both.state, "storm", "every account runs out");
  assert.equal(both.paused, true);
  assert.equal(weatherOf({ usage: { known: false, accounts: [] }, queue: { paused: true } }).paused, true, "a paused queue shows without usage");
});

test("the chest holds a piece per merge, then a heap, with gems for the newest on top", () => {
  assert.equal(chestHeight(0), 0);
  assert.ok(chestHeight(5) < chestHeight(6), "more merges stand higher");
  assert.ok(chestHeight(CHEST.coins * 2) > chestHeight(CHEST.coins) && chestHeight(CHEST.coins * 2) < chestHeight(CHEST.coins) * 2, "the heap grows slower");
  assert.equal(chestHeight(CHEST.max * 10), chestHeight(CHEST.max), "up to a cap");
  const data = {
    stages: { merged_today: 7 }, today: { merged: 7, avg: { merged: 4.25 } },
    projects: [{ id: "p1", name: "Alpha", color: "#ff0000" }],
    landed: [{ id: "a", project: "Alpha" }, { id: "b", project: "Beta" }],
  };
  const c = chestOf(data);
  assert.equal(c.merged, 7);
  assert.equal(c.pieces.length, 7);
  assert.equal(c.pieces.filter((p) => p.gem).length, 2);
  assert.equal(c.pieces.at(-1).color, 0xff0000, "the newest merge is the gem on top, in its project's colour");
  assert.ok(c.pieces.at(-1).y >= c.pieces[0].y);
  assert.equal(c.usual, chestHeight(4.25));
  assert.ok(c.height > c.usual, "above a usual day");
  assert.equal(chestWords(c), "7 merged today · usual 4.3");
  assert.equal(chestWords(c, { short: true }), "7 merged · usual 4.3");
  // A catch on its way up isn't in the chest yet, nor its gem.
  const w = chestOf(data, 1);
  assert.equal(w.merged, 6);
  assert.equal(w.pieces.filter((p) => p.gem).length, 1);
  assert.notEqual(w.pieces.at(-1).color, 0xff0000);
  // Past the cap: the heap, and only the gems as pieces.
  const big = chestOf({ ...data, stages: { merged_today: CHEST.coins + 10 } });
  assert.ok(big.heap);
  assert.ok(big.pieces.every((p) => p.gem));
  // No average yet, no merges: no outline, an empty chest.
  const none = chestOf({ stages: {}, today: { merged: 0, avg: { merged: 0 } } });
  assert.equal(none.usual, null);
  assert.equal(none.pieces.length, 0);
  assert.equal(chestWords(none), "0 merged today");
});

test("a merged diver drops its catch at the top of the ladder", () => {
  const pois = layoutPOIs(projects(1));
  const v = targets([task("a", "merging")], pois).get("a");
  const m = targets([task("a", "merged")], pois).get("a");
  const legs = planPath(v, "merging", m);
  const at = dropAt(legs);
  assert.ok(at > 0 && at < pathDuration(legs));
  const top = samplePath(legs, at);
  assert.ok(Math.abs(top.x - LADDER.x) < 1 && top.y > SURFACE_Y, "at the top of the ladder");
  assert.equal(dropAt(planPath(m, "merged", v)), -1, "no drop going down");
  // The merged divers' seats leave the stern to the chest.
  assert.ok(m.x < CHEST.x - (CHEST.w / 2 + 0.07) * CHEST.scale - 0.25);
});

test("a diver whose checks run holds a slate at its spot, shows a flask, and counts apart", () => {
  const pois = layoutPOIs(projects(1));
  const tasks = [task("w", "running"), task("c", "running", { checking: true })];
  const tg = targets(tasks, pois);
  assert.equal(tg.get("w").pose, POSE.work);
  assert.equal(tg.get("c").pose, POSE.check);
  assert.equal(tg.get("c").state, "running", "still running: it stays at its project");
  const solo = targets([task("c", "running", { checking: true })], pois).get("c");
  const plain = targets([task("c", "running")], pois).get("c");
  assert.deepEqual([solo.x, solo.y, solo.z], [plain.x, plain.y, plain.z], "the same spot as when it worked: it doesn't swim off");

  const c = counts({ tasks: [...tasks, task("r", "review")] });
  assert.deepEqual([c.water, c.working, c.checking, c.stop], [3, 1, 1, 1]);

  const at = "2026-12-04T10:00:00Z", t0 = Date.parse(at);
  const sp = speechOf(task("c", "running", { checking: true }), { id: "c", activity_kind: "edit", activity_at: at }, t0 + 10 * SAY_MS);
  assert.deepEqual(sp, { kind: "test", at: t0, checking: true }, "a flask, for as long as the checks run");
  assert.equal(speechOf(task("c", "running", { checking: true }), null, t0)?.kind, "test", "without a running entry too");
  assert.equal(speechOf(task("c", "review", { checking: true }), null, t0), null, "only while running");

  assert.equal(stateWord(task("c", "running", { checking: true })), STATE_WORDS.checking);
  assert.equal(stateWord(task("w", "running")), STATE_WORDS.running);
  assert.equal(stateWord(task("x", "odd")), "odd");
});

test("a task's line in the text list has its title, project and state", () => {
  assert.equal(taskLine(task("a", "running", { project: "Shop" })), "T a, Shop, " + STATE_WORDS.running);
  assert.equal(taskLine(task("a", "running", { project: "Shop", checking: true })), "T a, Shop, " + STATE_WORDS.checking);
  assert.equal(taskLine(task("b", "review", { title: " ", project: "" })), "Task, Project, " + STATE_WORDS.review);
});
