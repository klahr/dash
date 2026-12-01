// Starred projects: the sidebar's PROJECTS list shows the ones the user
// starred first and folds the rest away (projects.js renders it). Stars are
// the person's, kept on the server (GET/PUT/DELETE /api/me/starred-projects),
// so they follow them to every browser. Whether Other projects is open is
// this browser's view choice only (localStorage).
import { starKey } from "../groups.js";
import { api } from "./api.js";
import { state } from "./state.js";
import * as store from "./store.js";

// state.stars is the Set of starred starKeys, or null where there are no
// stars (not loaded, or no person behind the session: the list is plain).
state.stars = null;

const PATH = "/api/me/starred-projects";

// starSeq counts setStar's calls per starKey: a failed save rolls back only
// if no newer toggle of that star has been made since.
const starSeq = new Map();

// loadStars fetches the stars, from the Dash serving the page (never a
// runner's: stars are the hub's, about all the projects it shows).
export async function loadStars() {
  try {
    const res = await api("GET", PATH, null, "");
    state.stars = new Set(res.projects || []);
  } catch {
    state.stars = null;
  }
}

export const starsOn = () => state.stars instanceof Set;
export const isStarred = (p) => !!p && starsOn() && state.stars.has(starKey(p));

// setStar stars or unstars p at once, calling render, and saves it; if
// saving fails it puts the star back as it was, renders again and throws,
// unless the star was toggled again since (that newer save decides it).
export async function setStar(p, on, render) {
  if (!starsOn() || !p) return;
  const key = starKey(p);
  const was = state.stars.has(key);
  if (was === on) return;
  const apply = (v) => { if (v) state.stars.add(key); else state.stars.delete(key); render(); };
  const seq = (starSeq.get(key) || 0) + 1;
  starSeq.set(key, seq);
  apply(on);
  try {
    await api(on ? "PUT" : "DELETE", `${PATH}/${encodeURIComponent(key)}`, null, "");
  } catch (e) {
    if (starSeq.get(key) !== seq) return; // a newer toggle of this star decides it
    apply(was);
    throw new Error(`Couldn't ${on ? "star" : "unstar"} ${p.name}: ${e.message}`);
  }
}

// Other projects is folded unless the user opened it in this browser.
const OPEN = "dash.otherProjectsOpen";
export const othersOpen = () => store.flag(OPEN);
export const setOthersOpen = (open) => store.setFlag(OPEN, open);
