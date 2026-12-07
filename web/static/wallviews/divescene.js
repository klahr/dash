// The Dive wall view's 3D scene (Three.js): the water, the light, the boat,
// the wreck and the sand, the fish, bubbles and drifting specks, the
// points of interest's markers, the divers and their buddy lines, the
// runners' boats and the dive lines up to them, and the chest of today's
// merges on the boat, drawn instanced from what dive.js says each frame. No shadows and two lights, so a modest TV box
// keeps 60 fps at 1080p.
import * as THREE from "../vendor/three/three.module.js";
import * as M from "./divemodels.js";
import { CHEST, FLEET, SEABED_Y } from "./divelogic.js";

// ---- textures, drawn in code ----

// causticTexture is a tiling network of bright lines, as light through
// waves draws on the sand.
function causticTexture() {
  const N = 128;
  const c = document.createElement("canvas");
  c.width = c.height = N;
  const g = c.getContext("2d");
  const img = g.createImageData(N, N);
  const TAU = Math.PI * 2;
  for (let y = 0; y < N; y++) {
    for (let x = 0; x < N; x++) {
      const u = (x / N) * TAU, v = (y / N) * TAU;
      const f = Math.sin(u * 2 + Math.sin(v * 3) * 1.7) + Math.sin(v * 2 + Math.sin(u * 3 + 1) * 1.7) + 0.6 * Math.sin(u + v * 2 + Math.sin(u - v) * 2);
      const k = Math.pow(Math.max(0, 1 - Math.abs(f) * 0.9), 5);
      const i = (y * N + x) * 4;
      img.data[i] = img.data[i + 1] = img.data[i + 2] = Math.round(k * 255);
      img.data[i + 3] = 255;
    }
  }
  g.putImageData(img, 0, 0);
  const t = new THREE.CanvasTexture(c);
  t.wrapS = t.wrapT = THREE.RepeatWrapping;
  return t;
}

// gradientTexture is a vertical gradient (top to bottom) of the stops.
function gradientTexture(stops, alpha = false) {
  const c = document.createElement("canvas");
  c.width = 2;
  c.height = 256;
  const g = c.getContext("2d");
  const grad = g.createLinearGradient(0, 0, 0, 256);
  for (const [at, color] of stops) grad.addColorStop(at, color);
  g.fillStyle = grad;
  g.fillRect(0, 0, 2, 256);
  const t = new THREE.CanvasTexture(c);
  if (!alpha) t.colorSpace = THREE.SRGBColorSpace;
  return t;
}

// glowTexture is a soft round spot, for the lanterns' halos.
function glowTexture() {
  const c = document.createElement("canvas");
  c.width = c.height = 64;
  const g = c.getContext("2d");
  const grad = g.createRadialGradient(32, 32, 0, 32, 32, 32);
  grad.addColorStop(0, "rgba(255,255,255,1)");
  grad.addColorStop(0.3, "rgba(255,255,255,0.45)");
  grad.addColorStop(1, "rgba(255,255,255,0)");
  g.fillStyle = grad;
  g.fillRect(0, 0, 64, 64);
  return new THREE.CanvasTexture(c);
}

// cloudTexture is soft, lumpy clouds that tile: white, fading at their
// edges, for the weather's cloud shadows on the surface (tinted).
function cloudTexture() {
  const N = 256;
  const c = document.createElement("canvas");
  c.width = c.height = N;
  const g = c.getContext("2d");
  const r = M.rng(7);
  for (let i = 0; i < 34; i++) {
    const x = r() * N, y = r() * N, rad = 14 + r() * 34;
    // Drawn at each wrap too, so the texture tiles without seams.
    for (const dx of [-N, 0, N]) {
      for (const dy of [-N, 0, N]) {
        const grad = g.createRadialGradient(x + dx, y + dy, 0, x + dx, y + dy, rad);
        grad.addColorStop(0, "rgba(255,255,255,0.55)");
        grad.addColorStop(1, "rgba(255,255,255,0)");
        g.fillStyle = grad;
        g.fillRect(x + dx - rad, y + dy - rad, rad * 2, rad * 2);
      }
    }
  }
  const t = new THREE.CanvasTexture(c);
  t.wrapS = t.wrapT = THREE.RepeatWrapping;
  return t;
}

// radialTexture is white in the middle fading to black at the edge: an
// alpha map that fades a plane out toward its edges.
function radialTexture() {
  const c = document.createElement("canvas");
  c.width = c.height = 128;
  const g = c.getContext("2d");
  const grad = g.createRadialGradient(64, 64, 0, 64, 64, 64);
  grad.addColorStop(0, "#fff");
  grad.addColorStop(0.25, "#bbb");
  grad.addColorStop(0.6, "#333");
  grad.addColorStop(1, "#000");
  g.fillStyle = grad;
  g.fillRect(0, 0, 128, 128);
  return new THREE.CanvasTexture(c);
}

// ---- materials ----

// waving lifts a flat surface's vertices into waves, uni.chop high (0:
// flat), moving with uni.time; with the time held still they hold their
// shape. It also draws the clouds' shadows on it (uni.clouds, as much as
// uni.cover, blown along by uni.wind): toward uni.cloudColor on the
// surface's sheet (shade), dimming its ripples (not shade). Only its colour
// changes, not how much it covers, so the boats and divers above show as
// well in a storm.
function waving(mat, uni, shade) {
  mat.onBeforeCompile = (s) => {
    for (const k of ["time", "chop", "clouds", "cover", "wind", "cloudColor"]) s.uniforms["u" + k[0].toUpperCase() + k.slice(1)] = uni[k];
    s.vertexShader = "uniform float uTime;\nuniform float uChop;\nvarying vec2 vWXZ;\n" + s.vertexShader.replace("#include <begin_vertex>",
      `#include <begin_vertex>
vWXZ = transformed.xz;
float wv = sin(transformed.x * 0.42 + uTime * 1.6) * 0.55 + sin(transformed.z * 0.61 - uTime * 1.25 + transformed.x * 0.17) * 0.35
  + sin((transformed.x + transformed.z) * 1.1 + uTime * 2.3) * 0.18;
transformed.y += wv * uChop;`);
    s.fragmentShader = "uniform sampler2D uClouds;\nuniform float uCover;\nuniform vec2 uWind;\nuniform vec3 uCloudColor;\nvarying vec2 vWXZ;\n" +
      s.fragmentShader.replace("#include <color_fragment>", `#include <color_fragment>
float cl = clamp(texture2D(uClouds, vWXZ * 0.021 + uWind).a * 1.6, 0.0, 1.0) * uCover;
${shade ? "diffuseColor.rgb = mix(diffuseColor.rgb, uCloudColor, cl);" : "diffuseColor.rgb *= 1.0 - cl * 0.85;"}`);
  };
  return mat;
}

// withCaustics adds the moving light lines to a material's surfaces that
// face up and are under water.
function withCaustics(mat, uni) {
  mat.onBeforeCompile = (s) => {
    s.uniforms.uCaustic = uni.caustic;
    s.uniforms.uTime = uni.time;
    s.vertexShader = "varying vec3 vCWorld;\nvarying float vCUp;\n" + s.vertexShader.replace("#include <project_vertex>",
      "#include <project_vertex>\nvCWorld = (modelMatrix * vec4(transformed, 1.0)).xyz;\nvCUp = normalize((modelMatrix * vec4(objectNormal, 0.0)).xyz).y;");
    s.fragmentShader = "uniform sampler2D uCaustic;\nuniform float uTime;\nvarying vec3 vCWorld;\nvarying float vCUp;\n" + s.fragmentShader.replace("#include <opaque_fragment>",
      `float cA = texture2D(uCaustic, vCWorld.xz * 0.07 + vec2(uTime * 0.013, uTime * 0.007)).r;
float cB = texture2D(uCaustic, vCWorld.xz * 0.045 + vec2(-uTime * 0.009, uTime * 0.012)).r;
float caus = (cA * 0.7 + cB * 0.5) * clamp(vCUp, 0.0, 1.0) * step(vCWorld.y, -0.6);
outgoingLight += diffuseColor.rgb * caus * 0.85;
#include <opaque_fragment>`);
  };
  return mat;
}

// swaying makes a material's vertices sway with the current, more the
// higher above the sand (the kelp).
function swaying(mat, uni) {
  mat.onBeforeCompile = (s) => {
    s.uniforms.uTime = uni.time;
    s.vertexShader = "uniform float uTime;\n" + s.vertexShader.replace("#include <begin_vertex>",
      `#include <begin_vertex>
float hk = max(0.0, transformed.y - (${SEABED_Y.toFixed(1)}));
transformed.x += sin(uTime * 0.7 + position.x * 0.25 + position.z * 0.3 + hk * 0.22) * hk * 0.035;
transformed.z += cos(uTime * 0.5 + position.x * 0.2 + hk * 0.18) * hk * 0.02;`);
  };
  return mat;
}

// fading gives an instanced material a per-instance opacity, from the
// geometry's "fade" attribute.
function fading(mat) {
  mat.transparent = true;
  mat.onBeforeCompile = (s) => {
    s.vertexShader = "attribute float fade;\nvarying float vFade;\n" + s.vertexShader.replace("#include <begin_vertex>", "#include <begin_vertex>\nvFade = fade;");
    s.fragmentShader = "varying float vFade;\n" + s.fragmentShader.replace("#include <color_fragment>", "#include <color_fragment>\ndiffuseColor.a *= vFade;");
  };
  return mat;
}

const WHITE = new THREE.Color(0xffffff);

// instanced is an InstancedMesh of n that the scene moves each frame: no
// frustum culling (its bounds change), a colour per instance, and with
// fade a per-instance opacity.
function instanced(geo, mat, n, { fade = false } = {}) {
  if (fade) geo.setAttribute("fade", new THREE.InstancedBufferAttribute(new Float32Array(n).fill(1), 1));
  const m = new THREE.InstancedMesh(geo, mat, n);
  m.frustumCulled = false;
  m.instanceMatrix.setUsage(THREE.DynamicDrawUsage);
  for (let i = 0; i < n; i++) m.setColorAt(i, WHITE);
  m.count = 0;
  return m;
}

// ---- the divers ----

const CAP = 260; // the wall's data has at most 200 tasks, and a few leaving

// Where a catch bag's items sit in it (divemodels.js catchBag, at size 1),
// filled from the bottom: two layers of four.
const CATCH_SLOTS = [];
for (const y of [-0.8, -0.47]) for (const [x, z] of [[-0.17, 0.11], [0.17, -0.11], [0.17, 0.11], [-0.17, -0.11]]) CATCH_SLOTS.push([x, y, z]);
const ITEM = 0.3;
const GREEN = new THREE.Color(0x3fdc6e), RED = new THREE.Color(0xff4b4b);

class Divers {
  constructor(scene) {
    const p = M.diverParts();
    const lambert = () => fading(new THREE.MeshLambertMaterial({ vertexColors: true }));
    this.body = ["suit", "head", "gear", "tank", "stripe"].map((k) => instanced(p[k], lambert(), CAP, { fade: true }));
    this.legs = [instanced(p.leg, lambert(), CAP * 2, { fade: true }), instanced(p.fin, lambert(), CAP * 2, { fade: true })];
    this.beams = instanced(M.torchBeam(), new THREE.MeshBasicMaterial({
      color: 0xfff2c4, transparent: true, opacity: 0.13, blending: THREE.AdditiveBlending, depthWrite: false, side: THREE.DoubleSide,
    }), CAP);
    this.bags = instanced(M.liftBag(), new THREE.MeshLambertMaterial({ vertexColors: true, emissive: 0x3a1500 }), CAP);
    // The catch bags, and the items in them (green added, red removed).
    this.nets = instanced(M.catchBag(), lambert(), CAP, { fade: true });
    // The slates of divers whose checks run.
    this.slates = instanced(M.slate(), lambert(), CAP, { fade: true });
    this.items = instanced(M.catchItem(), fading(new THREE.MeshLambertMaterial({ vertexColors: true, emissive: 0x161616 })), CAP * CATCH_SLOTS.length, { fade: true });
    for (const m of [...this.body, ...this.legs, this.beams, this.bags, this.nets, this.items, this.slates]) scene.add(m);
    this.ids = [];
    this.m = new THREE.Matrix4();
    this.q = new THREE.Quaternion();
    this.e = new THREE.Euler(0, 0, 0, "YXZ");
    this.v = new THREE.Vector3();
    this.s = new THREE.Vector3();
    this.part = new THREE.Matrix4();
    this.tmp = new THREE.Matrix4();
    this.bagM = new THREE.Matrix4();
    this.c = new THREE.Color();
  }

  begin() {
    this.n = 0;
    this.nb = 0;
    this.ng = 0;
    this.nc = 0;
    this.ni = 0;
    this.ns = 0;
    this.ids.length = 0;
  }

  // draw adds a diver: d has x, y, z, yaw, pitch, scale, legs [a, b]
  // (radians), fade, look (divelogic diverLook), color (its project's),
  // beam, bag and slate (bool), id, and catch: its catch bag, or null ({ x, y, z
  // (where it hangs from), yaw, size, items, green, sway (bool) }).
  draw(d) {
    if (this.n >= CAP) return;
    const i = this.n++;
    this.ids[i] = d.id;
    this.e.set(d.pitch, d.yaw, d.roll || 0);
    this.q.setFromEuler(this.e);
    const s = d.scale * 1.3;
    this.m.compose(this.v.set(d.x, d.y, d.z), this.q, this.s.set(s, s, s));
    const colors = [d.look.suit, d.look.skin, 0xffffff, d.look.tank, d.color];
    this.body.forEach((mesh, k) => {
      mesh.setMatrixAt(i, this.m);
      mesh.setColorAt(i, this.c.setHex(colors[k]));
      mesh.geometry.attributes.fade.array[i] = d.fade;
    });
    for (let leg = 0; leg < 2; leg++) {
      this.part.makeRotationX(d.legs[leg]).setPosition(leg ? 0.11 : -0.11, 0, 0);
      this.tmp.multiplyMatrices(this.m, this.part);
      const j = i * 2 + leg;
      this.legs.forEach((mesh, k) => {
        mesh.setMatrixAt(j, this.tmp);
        mesh.setColorAt(j, this.c.setHex(k ? d.look.fins : d.look.suit));
        mesh.geometry.attributes.fade.array[j] = d.fade;
      });
    }
    if (d.beam) {
      this.part.makeRotationX(-0.35).setPosition(0.33, 0.2, 0.35);
      this.tmp.multiplyMatrices(this.m, this.part);
      this.beams.setMatrixAt(this.nb++, this.tmp);
    }
    if (d.bag) {
      this.e.set(Math.sin(d.x + d.t * 0.8) * 0.08, 0, Math.cos(d.z + d.t * 0.7) * 0.08);
      this.q.setFromEuler(this.e);
      this.tmp.compose(this.v.set(d.x + 0.4, -0.55 + Math.sin(d.t * 1.1 + d.x) * 0.06, d.z), this.q, this.s.set(1.2, 1.2, 1.2));
      this.bags.setMatrixAt(this.ng++, this.tmp);
    }
    if (d.slate) {
      // Raised over its head, a little forward and tilted back, so it shows
      // above the diver from either side (it has a ✓ on both faces).
      this.part.makeRotationX(-0.25).scale(this.s.set(1.5, 1.5, 1.5)).setPosition(0.12, 1.5, 0.3);
      this.tmp.multiplyMatrices(this.m, this.part);
      const k = this.ns++;
      this.slates.setMatrixAt(k, this.tmp);
      this.slates.geometry.attributes.fade.array[k] = d.fade;
    }
    if (d.catch) this.drawCatch(d.catch, d.fade, d.t);
  }

  // drawCatch adds a catch bag (draw's d.catch), its items green first, from
  // the bottom.
  drawCatch(c, fade, t) {
    const k = this.nc++;
    const sw = c.sway ? 1 : 0;
    this.e.set(Math.sin(t * 0.9 + c.x) * 0.1 * sw, c.yaw, Math.cos(t * 0.75 + c.z) * 0.1 * sw);
    this.q.setFromEuler(this.e);
    const bag = this.bagM.compose(this.v.set(c.x, c.y, c.z), this.q, this.s.set(c.size, c.size, c.size));
    this.nets.setMatrixAt(k, bag);
    this.nets.geometry.attributes.fade.array[k] = fade;
    const n = Math.min(c.items, CATCH_SLOTS.length);
    for (let i = 0; i < n; i++) {
      const [x, y, z] = n === 1 ? [0, CATCH_SLOTS[0][1], 0] : CATCH_SLOTS[i];
      this.e.set(i * 0.7, i * 1.3, i * 0.4);
      this.part.compose(this.v.set(x, y, z), this.q.setFromEuler(this.e), this.s.set(ITEM, ITEM, ITEM));
      this.tmp.multiplyMatrices(bag, this.part);
      const j = this.ni++;
      this.items.setMatrixAt(j, this.tmp);
      this.items.setColorAt(j, i < c.green ? GREEN : RED);
      this.items.geometry.attributes.fade.array[j] = fade;
    }
  }

  end() {
    for (const mesh of this.body) {
      mesh.count = this.n;
      mesh.instanceMatrix.needsUpdate = true;
      mesh.instanceColor.needsUpdate = true;
      mesh.geometry.attributes.fade.needsUpdate = true;
    }
    for (const mesh of this.legs) {
      mesh.count = this.n * 2;
      mesh.instanceMatrix.needsUpdate = true;
      mesh.instanceColor.needsUpdate = true;
      mesh.geometry.attributes.fade.needsUpdate = true;
    }
    this.beams.count = this.nb;
    this.beams.instanceMatrix.needsUpdate = true;
    this.bags.count = this.ng;
    this.bags.instanceMatrix.needsUpdate = true;
    this.nets.count = this.nc;
    this.items.count = this.ni;
    this.slates.count = this.ns;
    this.slates.instanceMatrix.needsUpdate = true;
    this.slates.geometry.attributes.fade.needsUpdate = true;
    for (const mesh of [this.nets, this.items]) {
      mesh.instanceMatrix.needsUpdate = true;
      mesh.geometry.attributes.fade.needsUpdate = true;
    }
    this.items.instanceColor.needsUpdate = true;
  }

  // pick is the id of the diver under a ray, if any.
  pick(ray) {
    const hits = [];
    for (const mesh of [this.body[0], this.body[1], this.body[3]]) {
      mesh.boundingSphere = null;
      mesh.boundingBox = null;
      ray.intersectObject(mesh, false, hits);
    }
    hits.sort((a, b) => a.distance - b.distance);
    return hits.length ? this.ids[hits[0].instanceId] : null;
  }
}

// ---- buddy lines ----

const ROPE_SEGS = 8; // straight pieces per line, for its sag
const UP = new THREE.Vector3(0, 1, 0);

// Ropes draws the buddy lines (and, thinner and paler, the dive lines up
// to the runners' boats): each a chain of thin pieces through the points
// dive.js gives, faded with its divers.
class Ropes {
  constructor(scene, cap = CAP * 2 * ROPE_SEGS, { radius = 0.05, color = 0xffe7a8, emissive = 0x5a4a20, opacity = 1 } = {}) {
    this.cap = cap;
    const geo = new THREE.CylinderGeometry(radius, radius, 1, 5, 1, true);
    this.mesh = instanced(geo, fading(new THREE.MeshLambertMaterial({ color, emissive, opacity })), cap, { fade: true });
    scene.add(this.mesh);
    this.m = new THREE.Matrix4();
    this.q = new THREE.Quaternion();
    this.v = new THREE.Vector3();
    this.dir = new THREE.Vector3();
    this.s = new THREE.Vector3();
  }

  begin() {
    this.n = 0;
  }

  // draw adds a line through pts ({ x, y, z }…), at fade.
  draw(pts, fade) {
    for (let i = 1; i < pts.length && this.n < this.cap; i++) {
      const a = pts[i - 1], b = pts[i];
      this.dir.set(b.x - a.x, b.y - a.y, b.z - a.z);
      const len = this.dir.length();
      if (len < 1e-4) continue;
      this.q.setFromUnitVectors(UP, this.dir.divideScalar(len));
      this.m.compose(this.v.set((a.x + b.x) / 2, (a.y + b.y) / 2, (a.z + b.z) / 2), this.q, this.s.set(1, len, 1));
      const k = this.n++;
      this.mesh.setMatrixAt(k, this.m);
      this.mesh.geometry.attributes.fade.array[k] = fade;
    }
  }

  end() {
    this.mesh.count = this.n;
    this.mesh.instanceMatrix.needsUpdate = true;
    this.mesh.geometry.attributes.fade.needsUpdate = true;
  }
}

// ---- bubbles, specks and fish ----

class Bubbles {
  constructor(scene, cap = 700) {
    this.cap = cap;
    this.n = 0;
    this.a = new Float32Array(cap * 5); // x, y, z, speed, phase
    this.mesh = instanced(new THREE.BoxGeometry(0.13, 0.13, 0.13), new THREE.MeshBasicMaterial({ color: 0xd8f4ff, transparent: true, opacity: 0.7 }), cap);
    scene.add(this.mesh);
    this.m = new THREE.Matrix4();
  }

  emit(x, y, z, n = 1) {
    for (let k = 0; k < n && this.n < this.cap; k++) {
      const o = this.n++ * 5;
      this.a[o] = x + (Math.random() - 0.5) * 0.3;
      this.a[o + 1] = y + Math.random() * 0.2;
      this.a[o + 2] = z + (Math.random() - 0.5) * 0.3;
      this.a[o + 3] = 1.2 + Math.random() * 0.9;
      this.a[o + 4] = Math.random() * 6.28;
    }
  }

  update(t, dt) {
    const a = this.a;
    for (let i = 0; i < this.n; i++) {
      const o = i * 5;
      a[o + 1] += a[o + 3] * dt;
      a[o] += Math.sin(t * 2.2 + a[o + 4]) * 0.35 * dt;
      if (a[o + 1] > -0.15) {
        // Popped at the surface: the last one takes its place.
        const last = --this.n * 5;
        for (let k = 0; k < 5; k++) a[o + k] = a[last + k];
        i--;
        continue;
      }
      const s = 1.5 - Math.min(1, -a[o + 1] / 30) * 0.5; // bubbles grow as they rise
      this.m.makeScale(s, s, s).setPosition(a[o], a[o + 1], a[o + 2]);
      this.mesh.setMatrixAt(i, this.m);
    }
    this.mesh.count = this.n;
    this.mesh.instanceMatrix.needsUpdate = true;
  }
}

// Specks: drifting bits in the water.
const BOX = { x0: -60, x1: 70, y0: SEABED_Y, y1: -0.5, z0: -25, z1: 22 };
class Specks {
  constructor(scene, n = 700) {
    this.n = n;
    const p = new Float32Array(n * 3);
    for (let i = 0; i < n; i++) {
      p[i * 3] = BOX.x0 + Math.random() * (BOX.x1 - BOX.x0);
      p[i * 3 + 1] = BOX.y0 + Math.random() * (BOX.y1 - BOX.y0);
      p[i * 3 + 2] = BOX.z0 + Math.random() * (BOX.z1 - BOX.z0);
    }
    this.geo = new THREE.BufferGeometry();
    this.geo.setAttribute("position", new THREE.BufferAttribute(p, 3));
    this.points = new THREE.Points(this.geo, new THREE.PointsMaterial({ color: 0xd6eeff, size: 0.11, transparent: true, opacity: 0.55, depthWrite: false }));
    this.points.frustumCulled = false;
    scene.add(this.points);
  }

  update(t, dt) {
    const p = this.geo.attributes.position.array;
    for (let i = 0; i < this.n; i++) {
      const o = i * 3;
      p[o] += (0.25 + Math.sin(i) * 0.1) * dt;
      p[o + 1] += Math.sin(t * 0.3 + i) * 0.05 * dt;
      if (p[o] > BOX.x1) p[o] = BOX.x0;
    }
    this.geo.attributes.position.needsUpdate = true;
  }
}

// Fish swim in three schools around the scene.
const SCHOOLS = [
  { color: 0xff8c42, n: 12, cx: 14, cy: -12, cz: -6, rx: 26, rz: 8, speed: 0.05, dy: 3 },
  { color: 0xffd166, n: 10, cx: -4, cy: -21, cz: 4, rx: 18, rz: 6, speed: -0.07, dy: 2 },
  { color: 0x4cc9f0, n: 14, cx: 24, cy: -26, cz: -10, rx: 16, rz: 9, speed: 0.06, dy: 1.5 },
];
class Fish {
  constructor(scene) {
    this.fish = [];
    for (const s of SCHOOLS) for (let i = 0; i < s.n; i++) this.fish.push({ s, ox: (Math.random() - 0.5) * 3.5, oy: (Math.random() - 0.5) * 2, oz: (Math.random() - 0.5) * 3.5, ph: Math.random() * 6.28, size: 0.8 + Math.random() * 0.6 });
    this.mesh = instanced(M.fish(), new THREE.MeshLambertMaterial({ vertexColors: true }), this.fish.length);
    this.fish.forEach((f, i) => this.mesh.setColorAt(i, new THREE.Color(f.s.color)));
    this.mesh.count = this.fish.length;
    scene.add(this.mesh);
    this.m = new THREE.Matrix4();
    this.q = new THREE.Quaternion();
    this.e = new THREE.Euler();
    this.v = new THREE.Vector3();
    this.sc = new THREE.Vector3();
  }

  update(t) {
    this.fish.forEach((f, i) => {
      const s = f.s, a = t * s.speed + f.ph * 0.03;
      const x = s.cx + Math.cos(a) * s.rx, z = s.cz + Math.sin(a) * s.rz;
      const vx = -Math.sin(a) * s.rx * s.speed, vz = Math.cos(a) * s.rz * s.speed;
      const yaw = Math.atan2(vx, vz) + Math.sin(t * 5 + f.ph) * 0.12;
      this.e.set(0, yaw, 0);
      this.q.setFromEuler(this.e);
      this.m.compose(this.v.set(x + f.ox, s.cy + Math.sin(t * 0.4 + f.ph) * s.dy * 0.3 + f.oy, z + f.oz), this.q, this.sc.set(f.size, f.size, f.size));
      this.mesh.setMatrixAt(i, this.m);
    });
    this.mesh.instanceMatrix.needsUpdate = true;
  }
}

// ---- the points of interest's markers ----

class Markers {
  constructor(scene, glow, cap = 64) {
    this.post = instanced(M.markerPost(), new THREE.MeshLambertMaterial({ vertexColors: true }), cap);
    this.flag = instanced(M.markerFlag(), new THREE.MeshLambertMaterial({ vertexColors: true, side: THREE.DoubleSide }), cap);
    this.lamp = instanced(M.markerLantern(), new THREE.MeshBasicMaterial({ vertexColors: true }), cap);
    const hp = new Float32Array(cap * 3), hc = new Float32Array(cap * 3);
    this.halo = new THREE.BufferGeometry();
    this.halo.setAttribute("position", new THREE.BufferAttribute(hp, 3));
    this.halo.setAttribute("color", new THREE.BufferAttribute(hc, 3));
    this.haloMat = new THREE.PointsMaterial({ size: 4, map: glow, vertexColors: true, transparent: true, opacity: 0.8, blending: THREE.AdditiveBlending, depthWrite: false });
    this.halos = new THREE.Points(this.halo, this.haloMat);
    this.halos.frustumCulled = false;
    for (const o of [this.post, this.flag, this.lamp, this.halos]) scene.add(o);
    this.list = [];
    this.cap = cap;
  }

  // set places a marker at each point of interest (x, y, z, color).
  set(list) {
    this.list = list.slice(0, this.cap);
    const m = new THREE.Matrix4(), c = new THREE.Color();
    this.list.forEach((p, i) => {
      m.makeTranslation(p.x, p.y, p.z);
      this.post.setMatrixAt(i, m);
      this.lamp.setMatrixAt(i, m);
      this.lamp.setColorAt(i, c.setHex(p.color));
      this.flag.setColorAt(i, c);
      this.halo.attributes.position.setXYZ(i, p.x, p.y + 0.5, p.z);
      this.halo.attributes.color.setXYZ(i, c.r, c.g, c.b);
    });
    for (const mesh of [this.post, this.flag, this.lamp]) {
      mesh.count = this.list.length;
      mesh.instanceMatrix.needsUpdate = true;
      mesh.instanceColor.needsUpdate = true;
    }
    this.halo.setDrawRange(0, this.list.length);
    this.halo.attributes.position.needsUpdate = true;
    this.halo.attributes.color.needsUpdate = true;
    this.update(0);
  }

  // update waves the flags and makes the lanterns breathe.
  update(t) {
    const m = new THREE.Matrix4(), r = new THREE.Matrix4();
    this.list.forEach((p, i) => {
      r.makeRotationY(Math.sin(t * 1.3 + i) * 0.35);
      m.makeTranslation(p.x, p.y, p.z).multiply(r);
      this.flag.setMatrixAt(i, m);
    });
    this.flag.instanceMatrix.needsUpdate = true;
    this.haloMat.opacity = 0.7 + Math.sin(t * 1.7) * 0.12;
  }
}

// ---- the runners' boats ----

const FLEET_CAP = 16;
const LIT = new THREE.Color(0xffe27a), DIM = new THREE.Color(0x56636f), DARK_HULL = new THREE.Color(0x5d6670);

// Fleet draws a boat for each runner (divelogic fleet): its slot lights on
// the bar, lit or dim, with a glow round each lit one; a paused one's anchor
// line and flag; an offline one dark and tied to a mooring. They ride the
// swell unless motion is reduced.
class Fleet {
  constructor(scene, glow) {
    const lambert = (o = {}) => new THREE.MeshLambertMaterial({ vertexColors: true, ...o });
    this.hull = instanced(M.tender(), lambert(), FLEET_CAP);
    this.flag = instanced(M.pausedFlag(), lambert({ side: THREE.DoubleSide, transparent: true }), FLEET_CAP);
    this.anchor = instanced(M.anchorDown(), lambert(), FLEET_CAP);
    this.mooring = instanced(M.mooring(), lambert(), FLEET_CAP);
    // The lights and the flag draw after the surface, so it doesn't wash
    // them out.
    this.lights = instanced(M.tenderLight(), new THREE.MeshBasicMaterial({ vertexColors: true, fog: false, transparent: true }), FLEET_CAP * FLEET.lights);
    this.lights.renderOrder = this.flag.renderOrder = 2;
    const n = FLEET_CAP * FLEET.lights;
    this.glow = new THREE.BufferGeometry();
    this.glow.setAttribute("position", new THREE.BufferAttribute(new Float32Array(n * 3), 3));
    this.halos = new THREE.Points(this.glow, new THREE.PointsMaterial({
      size: 2, map: glow, color: 0xffc85a, transparent: true, opacity: 0.85, blending: THREE.AdditiveBlending, depthWrite: false,
    }));
    this.halos.frustumCulled = false;
    this.halos.renderOrder = 3;
    for (const o of [this.hull, this.flag, this.anchor, this.mooring, this.lights, this.halos]) scene.add(o);
    this.boats = [];
    this.m = new THREE.Matrix4();
    this.part = new THREE.Matrix4();
    this.tmp = new THREE.Matrix4();
    this.q = new THREE.Quaternion();
    this.e = new THREE.Euler();
    this.v = new THREE.Vector3();
    this.s = new THREE.Vector3();
  }

  // set is the boats to draw (divelogic fleet).
  set(boats) {
    this.boats = boats.slice(0, FLEET_CAP);
  }

  // update places the boats at t, rocking more on a rougher sea (rock: 1
  // calm), or holds them still.
  update(t, still, rock = 1) {
    const L = M.TENDER;
    let nh = 0, nf = 0, na = 0, nm = 0, nl = 0, ng = 0;
    const glow = this.glow.attributes.position;
    this.boats.forEach((b, i) => {
      const w = still ? 0 : rock;
      this.e.set(Math.sin(t * 0.6 + i * 1.1) * 0.03 * w, 0, Math.sin(t * 0.5 + i * 1.7) * 0.02 * w);
      this.q.setFromEuler(this.e);
      const bob = Math.sin(t * 0.8 + i * 1.9) * 0.07 * w;
      this.m.compose(this.v.set(b.x, bob * b.scale, b.z), this.q, this.s.set(b.scale, b.scale, b.scale));
      this.hull.setMatrixAt(nh, this.m);
      this.hull.setColorAt(nh++, b.online ? WHITE : DARK_HULL);
      if (b.online && b.paused) this.anchor.setMatrixAt(na++, this.m);
      if (!b.online) this.mooring.setMatrixAt(nm++, this.m);
      if (b.paused) {
        this.part.makeRotationY(0.3 + Math.sin(t * 1.4 + i) * 0.3 * Math.min(w, 1.5)).setPosition(L.mastX, L.mastTop, -0.2);
        this.flag.setMatrixAt(nf++, this.tmp.multiplyMatrices(this.m, this.part));
      }
      for (let k = 0; k < b.lights; k++) {
        const row = Math.floor(k / L.perRow), col = k % L.perRow;
        const inRow = Math.min(L.perRow, b.lights - row * L.perRow);
        this.part.makeTranslation(L.mastX + (col - (inRow - 1) / 2) * L.gap, L.barY + row * L.gap, L.barZ);
        this.tmp.multiplyMatrices(this.m, this.part);
        this.lights.setMatrixAt(nl, this.tmp);
        const lit = k < b.lit;
        this.lights.setColorAt(nl++, lit ? LIT : DIM);
        if (lit) {
          this.v.setFromMatrixPosition(this.tmp);
          glow.setXYZ(ng++, this.v.x, this.v.y, this.v.z + 0.2);
        }
      }
    });
    const counts = [[this.hull, nh], [this.flag, nf], [this.anchor, na], [this.mooring, nm], [this.lights, nl]];
    for (const [mesh, n] of counts) {
      mesh.count = n;
      mesh.instanceMatrix.needsUpdate = true;
      if (mesh.instanceColor) mesh.instanceColor.needsUpdate = true;
    }
    this.glow.setDrawRange(0, ng);
    glow.needsUpdate = true;
  }
}

// ---- today's merges: the treasure chest ----

const FLIGHT_CAP = 8;
const DASH = 0.26; // the outline's dash and gap

// Chest draws the treasure chest at the dive boat's stern (divelogic
// chestOf): the chest itself, the pieces of gold and the gems in it, or
// the heap past the cap, the dashed outline of a usual day, and the
// catches flying into it from the ladder. It rides on the boat, so it
// rocks with it.
class Chest {
  constructor(boat) {
    // It all draws after the surface, as the runners' lights do, so the
    // surface doesn't wash it out: the gold should catch the eye.
    const over = (o) => new THREE.MeshLambertMaterial({ vertexColors: true, transparent: true, fog: false, ...o });
    const box = new THREE.Mesh(M.treasureChest(), over());
    this.group = new THREE.Group();
    this.group.position.set(CHEST.x, CHEST.rimY, CHEST.z);
    this.group.scale.setScalar(CHEST.scale);
    boat.add(this.group);
    const gold = over({ emissive: 0x5a3c00 });
    this.coins = instanced(M.chestCoin(), gold, CHEST.coins);
    this.gems = instanced(M.chestGem(), over({ emissive: 0x2a2a2a }), CHEST.gems + FLIGHT_CAP);
    this.heap = new THREE.Mesh(M.chestHeap(), gold);
    this.heap.visible = false;
    this.dashes = instanced(M.chestDash(), new THREE.MeshBasicMaterial({ color: 0xeaf7ff, transparent: true, opacity: 0.9, fog: false, depthWrite: false }), 120);
    for (const o of [box, this.coins, this.gems, this.heap, this.dashes]) o.renderOrder = 2;
    this.group.add(box, this.coins, this.gems, this.heap, this.dashes);
    this.boat = boat;
    this.usualKey = -1;
    this.m = new THREE.Matrix4();
    this.q = new THREE.Quaternion();
    this.e = new THREE.Euler(0, 0, 0, "YXZ");
    this.v = new THREE.Vector3();
    this.s = new THREE.Vector3(1, 1, 1);
    this.c = new THREE.Color();
  }

  // draw shows c (divelogic chestOf; null: an empty chest) at t, and the
  // flights: [{ from ({ x, y, z } in the world), start, dur (s), color }].
  draw(c, flights, t) {
    let nc = 0, ng = 0;
    const gem = (x, y, z, yaw, color, size = 1) => {
      if (ng >= CHEST.gems + FLIGHT_CAP) return;
      this.e.set(0, yaw, 0);
      this.m.compose(this.v.set(x, y, z), this.q.setFromEuler(this.e), this.s.set(size, size, size));
      this.gems.setMatrixAt(ng, this.m);
      this.gems.setColorAt(ng++, this.c.setHex(color));
    };
    for (const p of c?.pieces || []) {
      if (p.gem) {
        gem(p.x, p.y, p.z, p.yaw, p.color);
        continue;
      }
      if (nc >= CHEST.coins) continue;
      this.e.set(0, p.yaw, 0);
      this.m.compose(this.v.set(p.x, p.y, p.z), this.q.setFromEuler(this.e), this.s.set(1, 1, 1));
      this.coins.setMatrixAt(nc++, this.m);
    }
    this.heap.visible = !!c?.heap;
    if (c?.heap) this.heap.scale.set(1, Math.max(0.01, c.height), 1);
    // A catch flies from the top of the ladder in an arc onto the pile,
    // spinning.
    const top = c ? c.height : 0;
    for (const f of flights) {
      const s = Math.min(1, Math.max(0, (t - f.start) / f.dur));
      const k = 1 / CHEST.scale;
      const fx = (f.from.x - CHEST.x) * k, fy = (f.from.y - CHEST.rimY - this.boat.position.y) * k, fz = (f.from.z - CHEST.z) * k;
      const tx = 0, ty = top + 0.12, tz = 0.05;
      gem(fx + (tx - fx) * s, fy + (ty - fy) * s + 4 * s * (1 - s) * 1.1, fz + (tz - fz) * s, t * 7, f.color, 1.15);
    }
    this.coins.count = nc;
    this.gems.count = ng;
    for (const mesh of [this.coins, this.gems]) mesh.instanceMatrix.needsUpdate = true;
    this.gems.instanceColor.needsUpdate = true;
    this.setUsual(c?.usual ?? null);
  }

  // setUsual draws the dashed outline of a usual day's pile: a box over the
  // chest's opening, up to height (null: none).
  setUsual(height) {
    const key = height == null ? -1 : Math.round(height * 1000);
    if (key === this.usualKey) return;
    this.usualKey = key;
    let n = 0;
    const add = (x, y, z, ry, rz) => {
      if (n >= 120) return;
      this.e.set(0, ry, rz);
      this.m.compose(this.v.set(x, y, z), this.q.setFromEuler(this.e), this.s.set(1, 1, 1));
      this.dashes.setMatrixAt(n++, this.m);
    };
    // dashes adds dashes along an edge of length len, each at f(offset).
    const dashes = (len, f) => {
      const k = Math.max(1, Math.round(len / DASH));
      for (let i = 0; i < k; i++) f((i + 0.5) * (len / k) - len / 2);
    };
    if (height != null && height > 0) {
      const hw = CHEST.w / 2 + 0.06, hd = CHEST.d / 2 + 0.06, y = Math.max(0.04, height);
      for (const z of [-hd, hd]) dashes(hw * 2, (o) => add(o, y, z, 0, 0));
      for (const x of [-hw, hw]) dashes(hd * 2, (o) => add(x, y, o, Math.PI / 2, 0));
      if (height > DASH * 0.8) for (const x of [-hw, hw]) for (const z of [-hd, hd]) dashes(height, (o) => add(x, o + height / 2, z, 0, Math.PI / 2));
    }
    this.dashes.count = n;
    this.dashes.instanceMatrix.needsUpdate = true;
  }
}

// ---- the weather ----
//
// Claude usage as the weather (divelogic weatherOf): a clear sky and a calm
// sea, clouds and choppier waves as a limit nears, a dark sky and a rough
// sea in a storm. Only the sky above the surface and the light darken much:
// the water the divers are in stays clear.

// SKY is the background (top to bottom) in calm weather and in a storm:
// above the surface, then down through the water.
const SKY = {
  calm: [[0, "#9fe2f5"], [0.13, "#4bb0d8"], [0.4, "#1b6f9f"], [0.72, "#0e4570"], [1, "#062038"]],
  storm: [[0, "#3b4652"], [0.13, "#2f5068"], [0.4, "#185f8a"], [0.72, "#0c3d63"], [1, "#051c32"]],
};
const CLOUD_WHITE = new THREE.Color(0xe8eef3), CLOUD_DARK = new THREE.Color(0x1c242c);

class Weather {
  // parts are what it changes: the scene, renderer, fog, lights (hemi,
  // sun), the surface's two materials (surface, ripples), the uniforms
  // (uni), rayDim and the boat's flag.
  constructor(parts) {
    this.p = parts;
    this.target = { rough: 0, storm: 0, paused: 0 };
    this.now = { rough: 0, storm: 0, paused: 0 };
    this.skyKey = -1;
    this.windAt = 0;
    this.c = new THREE.Color();
    this.c2 = new THREE.Color();
  }

  // set is the weather to head for: rough (0…1), storm and paused (bool).
  set(w) {
    this.target = { rough: Math.min(1, Math.max(0, Number(w?.rough) || 0)), storm: w?.storm ? 1 : 0, paused: w?.paused ? 1 : 0 };
  }

  // update eases the weather toward its target over some seconds (at once
  // when still) and draws it. It returns how much the boats rock (1: calm).
  update(t, dt, still) {
    const k = still ? 1 : 1 - Math.exp(-dt * 0.6);
    for (const key of ["rough", "storm", "paused"]) this.now[key] += (this.target[key] - this.now[key]) * (key === "paused" && !still ? 1 - Math.exp(-dt * 1.5) : k);
    const { rough, storm, paused } = this.now;
    // How dark: some as the limit nears, the rest in a storm.
    const dark = Math.min(1, rough * 0.35 + storm * 0.65);
    const p = this.p;

    // The sky, redrawn only when it has changed enough to see.
    const key = Math.round(dark * 40);
    if (key !== this.skyKey) {
      this.skyKey = key;
      const d = key / 40;
      const stops = SKY.calm.map(([at, a], i) => [at, "#" + this.c.set(a).lerp(this.c2.set(SKY.storm[i][1]), d).getHexString()]);
      p.scene.background?.dispose?.();
      p.scene.background = gradientTexture(stops);
      p.fog.color.copy(this.c.setHex(FOG).lerp(this.c2.setHex(0x0b3a5c), d));
      p.renderer.setClearColor(p.fog.color);
    }
    p.hemi.intensity = 2.2 - dark * 0.55;
    p.sun.intensity = 1.6 - dark * 0.8;
    p.surface.color.setHex(0x7fd0ee).lerp(this.c.setHex(0x4a6675), dark);
    p.ripples.opacity = 0.6 - dark * 0.3;
    p.uni.chop.value = rough * 0.5 + storm * 0.35;
    p.rayDim.value = 1 - dark * 0.8;

    // The clouds: none in calm weather, pale ones as it turns, dark in a
    // storm. They drift with the wind, faster in a storm.
    const cover = Math.min(1, rough * 1.4 + storm);
    p.uni.cover.value = cover * (0.6 + storm * 0.3);
    p.uni.cloudColor.value.copy(CLOUD_WHITE).lerp(CLOUD_DARK, Math.min(1, rough * 0.5 + storm * 0.8));
    if (!still) this.windAt += dt * (0.004 + rough * 0.006 + storm * 0.008);
    p.uni.wind.value.set(this.windAt, this.windAt * 0.35);

    // The dive flag, at the top of its pole, or at half-mast while paused.
    p.flag.position.y = M.DIVE_FLAG.top + (M.DIVE_FLAG.halfMast - M.DIVE_FLAG.top) * paused;
    return 1 + rough * 1.2 + storm * 1.3;
  }

}

// ---- the scene ----

// Where the camera looks: everything from the boat (x −22) to the anchor
// (x 24), from above the boat's flag (y 5) down to the sand (y −30).
const VIEW = { cx: 1.5, cy: -12.5, halfW: 24.5, halfH: 20, fov: 50 };
const FOG = 0x0f4e78;

export function createScene(canvas, { reducedMotion = false } = {}) {
  const renderer = new THREE.WebGLRenderer({ canvas, antialias: true, powerPreference: "default" });
  renderer.setClearColor(FOG);
  const scene = new THREE.Scene();
  scene.background = gradientTexture([[0, "#9fe2f5"], [0.13, "#4bb0d8"], [0.4, "#1b6f9f"], [0.72, "#0e4570"], [1, "#062038"]]);
  scene.fog = new THREE.Fog(FOG, 30, 120);
  const camera = new THREE.PerspectiveCamera(VIEW.fov, 16 / 9, 0.5, 500);
  const base = new THREE.Vector3(), look = new THREE.Vector3(VIEW.cx, VIEW.cy - 1, 0);

  const hemi = new THREE.HemisphereLight(0xcdefff, 0x2a4a5e, 2.2);
  scene.add(hemi);
  const sun = new THREE.DirectionalLight(0xfff1d6, 1.6);
  sun.position.set(-10, 30, 18);
  scene.add(sun);

  const uni = {
    time: { value: 0 }, caustic: { value: causticTexture() },
    // The weather's (Weather): the waves, and the clouds' shadows.
    chop: { value: 0 }, clouds: { value: cloudTexture() }, cover: { value: 0 }, wind: { value: new THREE.Vector2() }, cloudColor: { value: new THREE.Color() },
  };
  const world = withCaustics(new THREE.MeshLambertMaterial({ vertexColors: true }), uni);
  const boat = new THREE.Mesh(M.boat(), world);
  scene.add(boat);
  // The diver-down flag on its pole, raised and lowered by the weather.
  const flag = new THREE.Mesh(M.diveFlag(), new THREE.MeshLambertMaterial({ vertexColors: true, side: THREE.DoubleSide }));
  flag.position.set(M.DIVE_FLAG.x, M.DIVE_FLAG.top, 0);
  boat.add(flag);
  for (const geo of [M.line(), M.wreck(), M.seabed()]) scene.add(new THREE.Mesh(geo, world));
  scene.add(new THREE.Mesh(M.kelp(), swaying(new THREE.MeshLambertMaterial({ vertexColors: true }), uni)));

  // The surface, seen from below: a pale sheet with bright moving ripples.
  // It fades out with distance, as the surface does seen from under water,
  // so far off there is only the water's blue.
  const ripple = uni.caustic.value.clone();
  ripple.repeat.set(24, 24);
  ripple.needsUpdate = true;
  const fadeOut = radialTexture();
  // It is fine enough to carry waves (waving) when the weather turns.
  const surfaceGeo = new THREE.PlaneGeometry(240, 240, 160, 160).rotateX(-Math.PI / 2).translate(VIEW.cx, 0, 0);
  const surface = waving(new THREE.MeshBasicMaterial({
    color: 0x7fd0ee, alphaMap: fadeOut, transparent: true, opacity: 0.55, side: THREE.DoubleSide, depthWrite: false, fog: false,
  }), uni, true);
  const ripples = waving(new THREE.MeshBasicMaterial({
    color: 0xcff4ff, map: ripple, alphaMap: fadeOut, transparent: true, opacity: 0.6, side: THREE.DoubleSide, depthWrite: false, fog: false,
    blending: THREE.AdditiveBlending,
  }), uni, false);
  scene.add(new THREE.Mesh(surfaceGeo, surface), new THREE.Mesh(surfaceGeo, ripples));

  // Light rays slanting down from the surface.
  const rayTex = gradientTexture([[0, "rgba(255,255,255,0.9)"], [0.6, "rgba(255,255,255,0.25)"], [1, "rgba(255,255,255,0)"]], true);
  const rays = [];
  const rayDim = { value: 1 }; // less sun under clouds
  for (let i = 0; i < 8; i++) {
    const mat = new THREE.MeshBasicMaterial({ map: rayTex, transparent: true, opacity: 0.1, blending: THREE.AdditiveBlending, depthWrite: false, side: THREE.DoubleSide, fog: false });
    const ray = new THREE.Mesh(new THREE.PlaneGeometry(2 + (i % 3), 36), mat);
    ray.position.set(-26 + i * 8 + (i % 2) * 2.5, -17, -8 + (i % 3) * 5);
    ray.rotation.z = 0.28;
    scene.add(ray);
    rays.push(ray);
  }

  const chest = new Chest(boat);
  const glow = glowTexture();
  const markers = new Markers(scene, glow);
  const fleet = new Fleet(scene, glow);
  const divers = new Divers(scene);
  const ropes = new Ropes(scene);
  const lines = new Ropes(scene, FLEET.lineMax * 16, { radius: 0.03, color: 0xe6f6ff, emissive: 0x31505f, opacity: 0.6 });
  const bubbles = new Bubbles(scene);
  const specks = new Specks(scene);
  const fish = new Fish(scene);
  const weather = new Weather({ scene, renderer, fog: scene.fog, hemi, sun, surface, ripples, uni, rayDim, flag });

  let w = 1, h = 1;
  function resize(width, height) {
    w = Math.max(1, width);
    h = Math.max(1, height);
    // Cap the pixel ratio: a TV box need not draw more than about 1080p.
    renderer.setPixelRatio(Math.max(0.5, Math.min(window.devicePixelRatio || 1, 2, 1920 / w, 1200 / h)));
    renderer.setSize(w, h, false);
    camera.aspect = w / h;
    // Far enough that the boat and the whole wreck show; a tall screen
    // (a phone) sees more water above and below them.
    const tan = Math.tan(THREE.MathUtils.degToRad(VIEW.fov / 2));
    const dist = Math.min(130, Math.max(VIEW.halfH / tan, (VIEW.halfW + (camera.aspect < 1 ? 4 : 0)) / (tan * camera.aspect)));
    base.set(VIEW.cx, VIEW.cy + 1.5, dist);
    scene.fog.near = dist * 0.7;
    scene.fog.far = dist * 2.4 + 40;
    camera.updateProjectionMatrix();
  }

  let drift = !reducedMotion;
  const boatBob = { y: 0 };
  // The boat's swell and the ripples run on their own clocks, so a rougher
  // sea speeds them up without a jump.
  let swell = 0, rippleAt = 0;

  // render draws a frame at t seconds (the scene's clock).
  function render(t, dt) {
    const still = !drift;
    const rock = weather.update(t, dt, still);
    if (!still) {
      uni.time.value = t;
      swell += dt * (0.6 + rock * 0.4);
      rippleAt += dt * rock;
      ripple.offset.set(rippleAt * 0.01, rippleAt * 0.006);
      boat.position.y = boatBob.y = Math.sin(swell * 0.7) * 0.08 * rock;
      boat.rotation.x = Math.sin(swell * 0.55) * 0.012 * rock;
      rays.forEach((r, i) => (r.material.opacity = (0.07 + 0.05 * Math.sin(t * 0.3 + i * 1.7)) * rayDim.value));
      specks.update(t, dt);
      fish.update(t);
      markers.update(t);
      // The camera drifts slowly about the scene.
      camera.position.set(base.x + Math.sin(t * 0.05) * 4, base.y + Math.sin(t * 0.083) * 0.8, base.z + Math.cos(t * 0.05) * 1.5);
    } else {
      camera.position.copy(base);
      rays.forEach((r) => (r.material.opacity = 0.1 * rayDim.value));
    }
    bubbles.update(t, still ? 0 : dt);
    fleet.update(t, still, rock);
    camera.lookAt(look);
    renderer.render(scene, camera);
  }

  const proj = new THREE.Vector3();
  // project is where a point in the world is on the screen (CSS pixels),
  // and how far from the camera; null when it is behind it.
  function project(x, y, z) {
    proj.set(x, y, z).project(camera);
    if (proj.z > 1) return null;
    return { x: (proj.x + 1) / 2 * w, y: (1 - proj.y) / 2 * h, dist: camera.position.distanceTo(proj.set(x, y, z)) };
  }

  const ray = new THREE.Raycaster();
  function pick(px, py) {
    ray.setFromCamera(new THREE.Vector2((px / w) * 2 - 1, -(py / h) * 2 + 1), camera);
    return divers.pick(ray);
  }

  // First frame: everything still in place.
  fish.update(0);
  specks.update(0, 0);
  return {
    resize, render, project, pick, divers, ropes, lines, bubbles, boatBob, camera, chest,
    setPOIs: (list) => markers.set(list),
    setFleet: (boats) => fleet.set(boats),
    setWeather: (w) => weather.set(w),
    setReducedMotion(on) {
      drift = !on;
    },
    dispose() {
      scene.traverse((o) => {
        o.geometry?.dispose();
        const mats = Array.isArray(o.material) ? o.material : o.material ? [o.material] : [];
        for (const mat of mats) {
          mat.map?.dispose();
          mat.dispose();
        }
      });
      uni.caustic.value.dispose();
      uni.clouds.value.dispose();
      scene.background?.dispose?.();
      renderer.dispose();
    },
  };
}
