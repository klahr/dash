// Casing for UI text built from words kept in lower case (status words,
// reasons the server words for joining to its errors). Labels, chips and
// badges are in sentence case; a sentence also ends in a full stop.
// Pure, so textcase_test.mjs can cover it.

// cap is s with its first letter in upper case ("in review" → "In review").
export const cap = (s) => (s ? `${s.charAt(0).toUpperCase()}${s.slice(1)}` : s);

// sentence is s as a sentence on its own: a capital first letter and a full
// stop at the end, unless it ends in one already (or ? ! or a bracket).
export const sentence = (s) => (s ? `${cap(s)}${/[.!?)]$/.test(s) ? "" : "."}` : s);
