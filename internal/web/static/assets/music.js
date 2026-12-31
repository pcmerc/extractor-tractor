// Names for keys and chords, the way musicians write them. The Go package
// internal/music does the same; tests on both sides use the same examples.
//
// A key is {root, minor} and a chord {start, root, kind}. A root counts
// semitones up from C.

const suffixes = {
  maj: "", min: "m", 7: "7", min7: "m7", maj7: "maj7",
  5: "5", 6: "6", min6: "m6", 9: "9", add9: "add9", sus2: "sus2", sus4: "sus4", dim: "dim", dim7: "dim7", min7b5: "m7♭5", aug: "aug",
};
// The kinds that a person can choose, with the usual ones first.
export const kinds = ["maj", "min", "7", "min7", "maj7", "sus4", "sus2", "6", "min6", "9", "add9", "5", "dim", "dim7", "min7b5", "aug", "none"];
const sharps = ["C", "C♯", "D", "D♯", "E", "F", "F♯", "G", "G♯", "A", "A♯", "B"];
const flats = ["C", "D♭", "D", "E♭", "E", "F", "G♭", "G", "A♭", "A", "B♭", "B"];

const wrap = (root) => ((root % 12) + 12) % 12;

export function note(key, root) {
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

const lettersOf = { C: 0, D: 2, E: 4, F: 5, G: 7, A: 9, B: 11 };
const lettersUp = { 2: 1, 3: 2, 4: 2, 5: 3, 6: 4, 7: 4, 8: 4, 9: 5, 10: 6, 11: 6 }; // by semitones above the root

// The name of a note of a chord, so many semitones above its root: the third of F♯ is
// A♯ rather than B♭, because chords go up in thirds.
export function noteInChord(key, chord, interval) {
  const root = note(key, chord.root);
  const above = interval % 12;
  const letter = [..."CDEFGAB"][("CDEFGAB".indexOf(root[0]) + (lettersUp[above] ?? 0)) % 7];
  const off = ((chord.root + above - lettersOf[letter] + 18) % 12) - 6;
  // Nobody wants to read double sharps and flats here.
  return Math.abs(off) > 1 ? note(key, wrap(chord.root + above)) : letter + (off > 0 ? "♯" : off < 0 ? "♭" : "");
}

// --- Chords for an instrument: "" as they sound, "capo1" to "capo11" as shapes on
// a guitar with a capo on that fret, "bb", "eb" or "f" as written for an instrument
// in that key.

const transposing = { bb: 2, eb: 9, f: 7 };
export const capos = Array.from({ length: 11 }, (_, i) => `capo${i + 1}`);
export const isInstrument = (name) => name === "" || Object.hasOwn(transposing, name) || capos.includes(name);
export const isTransposing = (name) => Object.hasOwn(transposing, name);

// How many semitones above the sound the chords are written.
export const written = (instrument) => transposing[instrument] ?? -(capos.indexOf(instrument) + 1);

// The chords that are easy to play at the first frets of a guitar, by root.
const open = {
  maj: [0, 2, 4, 7, 9], min: [2, 4, 9], 7: [0, 2, 4, 7, 9, 11], min7: [2, 4, 9], maj7: [0, 2, 4, 5, 7, 9], sus2: [2, 9], sus4: [2, 4, 9],
};

const HIGHEST = 5; // fret for a capo; further up, a guitar sounds like a toy

// The capo with which open chords are played for the longest time, or "" when
// none is as good. The chords are {start, root, kind} as they sound.
export function easiestCapo(chords, seconds) {
  const times = ["", ...capos.slice(0, HIGHEST)].map((capo) => chords.reduce((sum, chord, i) =>
    (open[chord.kind]?.includes(wrap(chord.root + written(capo))) ? sum + (chords[i + 1]?.start ?? seconds) - chord.start : sum), 0));
  // A capo further up has to be worth it.
  const enough = Math.max(...times) - 0.03 * seconds;
  const best = times.findIndex((time) => time >= enough);
  return best > 0 ? capos[best - 1] : "";
}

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

// --- Correcting chords. All of these return a new list.

const GAP = 0.1; // seconds that a chord lasts at least
const round = (time) => Math.round(time * 1000) / 1000;

export const sameChord = (a, b) => a.kind === b.kind && (a.kind === "none" || a.root === b.root);

// Renames one chord, or all with the same name. Neighbours that end up with the
// same name become one chord.
export function changeChord(chords, index, { root, kind }, everywhere = false) {
  const from = chords[index];
  const changed = chords.map((chord, i) => (i === index || (everywhere && sameChord(chord, from)) ? { start: chord.start, root, kind } : chord));
  return changed.filter((chord, i) => !i || !sameChord(chord, changed[i - 1]) || (chord === chords[i] && changed[i - 1] === chords[i - 1]));
}

// Gives the time of a chord to the one before it, or of the first one to the second.
export function removeChord(chords, index) {
  if (chords.length < 2) return chords;
  if (!index) return [{ ...chords[1], start: chords[0].start }, ...chords.slice(2)];
  const next = chords[index + 1];
  return [...chords.slice(0, index), ...chords.slice(next && sameChord(next, chords[index - 1]) ? index + 2 : index + 1)];
}

export const moveChord = (chords, index, start) => chords.map((chord, i) => (i === index ? { ...chord, start } : chord));

export const splitChord = (chords, index, time) => [...chords.slice(0, index + 1), { ...chords[index], start: time }, ...chords.slice(index + 1)];

// Where a chord would start one beat earlier (-1) or later (1), or null when
// there is no room. Without beats, it moves by a quarter of a second.
export function movedStart(chords, index, grid, seconds, direction) {
  const { start } = chords[index];
  const low = index ? chords[index - 1].start + GAP : 0;
  const high = (chords[index + 1]?.start ?? seconds) - GAP;
  let to = direction < 0 ? grid.findLast((beat) => beat < start - 0.05) : grid.find((beat) => beat > start + 0.05);
  if (!grid.length) to = start + direction / 4;
  if (!index && direction < 0 && start > 0) to = Math.max(0, to ?? 0);
  return to >= low && to <= high ? round(to) : null;
}

// Where to split a chord in two: at the beat closest to the position, if that is
// inside the chord, or else to its middle. Null when the chord is too short.
export function splitTime(chords, index, grid, seconds, position) {
  const low = chords[index].start + GAP;
  const high = (chords[index + 1]?.start ?? seconds) - GAP;
  if (high <= low) return null;
  const wanted = position > low && position < high ? position : (low + high) / 2;
  const beats = grid.filter((beat) => beat >= low && beat <= high);
  return round(beats.length ? beats.reduce((best, beat) => (Math.abs(beat - wanted) < Math.abs(best - wanted) ? beat : best)) : wanted);
}

// The chords of a song by how long each is played in total, longest first.
export function usualChords(chords, seconds) {
  const found = [];
  chords.forEach((chord, i) => {
    if (chord.kind === "none") return;
    let entry = found.find((one) => sameChord(one, chord));
    if (!entry) found.push((entry = { root: chord.root, kind: chord.kind, total: 0 }));
    entry.total += (chords[i + 1]?.start ?? seconds) - chord.start;
  });
  return found.sort((a, b) => b.total - a.total).map(({ root, kind }) => ({ root, kind }));
}

// --- Sections: {start, kind}, each until the next one starts.

const sectionTitles = { intro: "Intro", verse: "Verse", chorus: "Chorus", bridge: "Bridge", instrumental: "Instrumental", outro: "Outro", part: "Part" };

// 0, 1, ... as a, b, ..., z, aa, ab, ...
const letters = (i) => (i < 0 ? "" : letters(Math.floor(i / 26) - 1) + String.fromCharCode(97 + (i % 26)));

// Turns the sections that the engine found into ones to loop, {name, start, end}.
// Those of the same kind are numbered: "Verse 1", "Chorus", "Verse 2". Neighbours of
// the same kind belong together: "Verse 1a", "Verse 1b". Parts just count up.
export function nameSections(sections, seconds) {
  const runs = [];
  sections.forEach((section, i) => {
    const last = runs.at(-1);
    if (last?.kind === section.kind && section.kind !== "part") last.members.push(i);
    else runs.push({ kind: section.kind, members: [i] });
  });
  return runs.flatMap((run) => {
    const alike = runs.filter((one) => one.kind === run.kind);
    const number = alike.length > 1 ? alike.indexOf(run) + 1 : "";
    return run.members.map((i, letter) => ({
      name: [sectionTitles[run.kind] ?? "Part", `${number}${run.members.length > 1 ? letters(letter) : ""}`].filter(Boolean).join(" "),
      start: sections[i].start, end: sections[i + 1]?.start ?? seconds,
    }));
  });
}
