// ------------------------------------------------------------------ browser settings (localStorage)
//
// Where storage is blocked (some private modes, sandboxed frames) every
// localStorage call throws, so each helper catches and falls back: a setting
// that can't be read is its default, one that can't be written is lost.
// No imports, so any module can use it while it loads.

// get returns the stored string, or fallback when it is missing or empty.
export function get(key, fallback = null) {
  try { return localStorage.getItem(key) || fallback; } catch { return fallback; }
}

// set stores value as a string; null or undefined removes the key. It
// reports whether the write worked (it fails when storage is full).
export function set(key, value) {
  try {
    if (value == null) localStorage.removeItem(key);
    else localStorage.setItem(key, String(value));
    return true;
  } catch { return false; }
}

export const remove = (key) => set(key, null);

// getJSON parses the stored value; missing or unparsable gives fallback.
export function getJSON(key, fallback = null) {
  try { return JSON.parse(localStorage.getItem(key)) ?? fallback; } catch { return fallback; }
}

export const setJSON = (key, value) => set(key, JSON.stringify(value));

// ---- what the signed-in user typed and hasn't sent
// Unsent drafts (sheetdraft.js), the planner's typed ideas (planner.js) and
// review comments kept before the server stored them (review.js) are the
// user's own and may hold secrets: they go when the user signs out, and
// when someone else signs in on this browser (a session that ran out, then
// another account), so the next user of a shared computer never sees them.
const PRIVATE = ["dash.draft.", "dash.planIdea.", "dash.comments"];
const OWNER = "dash.draftOwner";

// clearPrivate removes every private key.
export function clearPrivate() {
  try {
    for (let i = localStorage.length - 1; i >= 0; i--) {
      const k = localStorage.key(i);
      if (k === OWNER || PRIVATE.some((p) => k?.startsWith(p))) localStorage.removeItem(k);
    }
  } catch { /* storage blocked: nothing kept to clear */ }
}

// claimPrivate is called with the signed-in user's id once it is known: the
// private keys of another user are removed first.
export function claimPrivate(userId) {
  if (userId == null) return;
  const id = String(userId);
  if (get(OWNER) !== id) { clearPrivate(); set(OWNER, id); }
}

// flag reads an on/off setting stored as "1"; setFlag writes it.
export const flag = (key) => get(key) === "1";
export const setFlag = (key, on) => set(key, on ? "1" : "0");
