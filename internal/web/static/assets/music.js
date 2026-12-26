// Names for keys and chords, the way musicians write them. The Go package
// internal/music does the same; tests on both sides use the same examples.
//
// A key is {root, minor} and a chord {start, root, kind}. A root counts
// semitones up from C.

const suffixes = { maj: "", min: "m", 7: "7", min7: "m7", maj7: "maj7" };
const sharps = ["C", "C♯", "D", "D♯", "E", "F", "F♯", "G", "G♯", "A", "A♯", "B"];
const flats = ["C", "D♭", "D", "E♭", "E", "F", "G♭", "G", "A♭", "A", "B♭", "B"];

const wrap = (root) => ((root % 12) + 12) % 12;

function note(key, root) {
  const major = key.minor ? wrap(key.root + 3) : key.root; // the major key with the same notes
  const degree = wrap(root - major);
  const inKey = [0, 2, 4, 5, 7, 9, 11].includes(degree);
  const hasSharps = [7, 2, 9, 4, 11, 6].includes(major);
  // Outside the key, lowered notes are the usual ones, except for the fourth.
  return ((inKey && hasSharps) || degree === 6 ? sharps : flats)[root];
}

// Moves a key or a chord by a number of semitones.
export const up = (thing, semitones) => ({ ...thing, root: wrap(thing.root + semitones) });

export const keyName = (key) => `${note(key, key.root)} ${key.minor ? "minor" : "major"}`;

// The name of a chord in two parts, such as ["B♭", "m7"], or ["–", ""] when nobody plays.
export const chordName = (key, chord) => (chord.kind === "none" ? ["–", ""] : [note(key, chord.root), suffixes[chord.kind] ?? ""]);

// The chord that is played at a time in the song, as an index, or -1 before the first.
export function chordAt(chords, time) {
  let low = 0;
  let high = chords.length;
  while (low < high) {
    const middle = (low + high) >> 1;
    if (chords[middle].start <= time) low = middle + 1;
    else high = middle;
  }
  return low - 1;
}

// Where the beats are inside a chord: the time from its start to the first one,
// and from one to the next. Returns null when there are none.
export function beatsWithin(grid, start, end) {
  const inside = grid.filter((beat) => beat > start - 0.03 && beat < end - 0.03);
  if (!inside.length) return null;
  const period = inside.length > 1 ? (inside.at(-1) - inside[0]) / (inside.length - 1) : end - start;
  return { first: Math.max(0, inside[0] - start), period };
}
