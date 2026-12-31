import assert from "node:assert/strict";
import { test } from "node:test";
import * as m from "../static/assets/music.js";

const key = (root, minor = false) => ({ root, minor });
const chord = (root, kind, start = 0) => ({ start, root, kind });

// The same examples as in internal/music/music_test.go.
test("names of keys and chords", () => {
  const [c, a, e, g, ab] = [key(0), key(9), key(4), key(7, true), key(8)];
  for (const [got, want] of [
    [m.keyName(c), "C major"], [m.keyName(g), "G minor"], [m.keyName(ab), "A♭ major"], [m.keyName(key(6, true)), "F♯ minor"],
    [m.keyName(key(10, true)), "B♭ minor"], [m.keyName(key(1, true)), "C♯ minor"], [m.keyName(key(1)), "D♭ major"],
    [m.keyName(m.up(c, -1)), "B major"], [m.keyName(m.up(g, 14)), "A minor"],
    [m.chordName(c, chord(9, "min")).join(""), "Am"], [m.chordName(c, chord(10, "maj")).join(""), "B♭"], [m.chordName(c, chord(6, "min7")).join(""), "F♯m7"], [m.chordName(c, chord(0, "none")).join(""), "–"],
    [m.chordName(a, chord(6, "min")).join(""), "F♯m"], [m.chordName(a, chord(10, "maj7")).join(""), "B♭maj7"], [m.chordName(e, chord(11, "7")).join(""), "B7"], [m.chordName(e, chord(8, "min")).join(""), "G♯m"],
    [m.chordName(c, chord(11, "min7b5")).join(""), "Bm7♭5"], [m.chordName(c, chord(2, "sus4")).join(""), "Dsus4"], [m.chordName(c, chord(7, "9")).join(""), "G9"], [m.chordName(c, chord(4, "min6")).join(""), "Em6"],
    [m.chordName(g, chord(3, "maj")).join(""), "E♭"], [m.chordName(ab, m.up(chord(1, "maj"), 12)).join(""), "D♭"],
  ]) assert.equal(got, want);
});

test("the notes of a chord", () => {
  const notes = (k, root, ...intervals) => intervals.map((interval) => m.noteInChord(k, chord(root, "maj"), interval)).join(" ");
  assert.equal(notes(key(9), 6, 0, 4, 7), "F♯ A♯ C♯");
  assert.equal(notes(key(0), 0, 0, 3, 7, 10), "C E♭ G B♭");
  assert.equal(notes(key(0), 11, 0, 3, 6, 10), "B D F A");
  assert.equal(notes(key(5), 10, 0, 4, 7, 14), "B♭ D F C");
  assert.equal(notes(key(0), 0, 0, 3, 6, 9), "C E♭ G♭ A");
  assert.equal(notes(key(0), 7, 0, 5, 7, 2), "G C D A");
  assert.equal(notes(key(8), 1, 0, 3, 7), "D♭ F♭ A♭");
  assert.equal(notes(key(0), 4, 0, 4, 8), "E G♯ B♯");
});

// The same examples as in internal/music/music_test.go.
test("chords for an instrument", () => {
  for (const [instrument, want] of Object.entries({ "": "A major F♯m", capo2: "G major Em", capo11: "B♭ major Gm", bb: "B major G♯m", eb: "F♯ major D♯m", f: "E major C♯m" })) {
    const by = m.written(instrument);
    const shown = m.up(key(9), by);
    assert.equal(`${m.keyName(shown)} ${m.chordName(shown, m.up(chord(6, "min"), by)).join("")}`, want);
    assert.ok(m.isInstrument(instrument));
  }
  for (const unknown of ["capo", "capo0", "capo12", "Bb", "toString", undefined, 2]) assert.equal(m.isInstrument(unknown), false);
});

test("the easiest capo", () => {
  const easiest = (text, semitones = 0) => m.easiestCapo(song(text).map((one) => m.up(one, semitones)), 8);
  assert.equal(easiest("0G 2D 4Em 6C"), ""); // open chords already
  assert.equal(easiest("0G 2D 4Em 6C", 1), "capo1");
  assert.equal(easiest("0G 2D 4Em 6C", 3), "capo3");
  assert.equal(easiest("0G 2D 4Em 6C", -1), "capo4"); // shapes in D
  assert.equal(easiest("0N"), "");
  assert.equal(m.easiestCapo([], 8), "");
});

test("the chord at a time", () => {
  const chords = [chord(0, "maj", 0.5), chord(5, "maj", 2), chord(7, "maj", 4)];
  assert.deepEqual([0, 0.5, 1.9, 2, 100].map((time) => m.chordAt(chords, time)), [-1, 0, 0, 1, 2]);
  assert.equal(m.chordAt([], 1), -1);
});

test("beats inside a chord", () => {
  const grid = [0.25, 0.75, 1.25, 1.75, 2.25, 2.75];
  assert.deepEqual(m.beatsWithin(grid, 0.25, 2.25), { first: 0, period: 0.5 });
  assert.deepEqual(m.beatsWithin(grid, 1, 2.26), { first: 0.25, period: 0.5 }); // starts between two beats
  assert.deepEqual(m.beatsWithin(grid, 0.76, 1.24), { first: 0, period: 0.48 });
  assert.equal(m.beatsWithin(grid, 0.3, 0.6), null);
  assert.equal(m.beatsWithin([], 0, 4), null);
});

// A short way to write chords: "0Am 2F" starts Am at 0 and F at 2 seconds.
const roots = { C: 0, D: 2, E: 4, F: 5, G: 7, A: 9, B: 11, N: 0 };
const song = (text) => text.split(" ").map((word) => {
  const [, start, root, minor] = /^([\d.]+)([A-GN])(m?)$/.exec(word);
  return { start: Number(start), root: roots[root], kind: root === "N" ? "none" : minor ? "min" : "maj" };
});

test("changing a chord", () => {
  const chords = song("0Am 2F 4C 6Am 8Am 10N");
  const original = structuredClone(chords);
  assert.deepEqual(m.changeChord(chords, 1, song("0G")[0]), song("0Am 2G 4C 6Am 8Am 10N"));
  assert.deepEqual(m.changeChord(chords, 0, song("0Dm")[0], true), song("0Dm 2F 4C 6Dm 10N")); // both and their neighbours
  assert.deepEqual(m.changeChord(chords, 1, song("0Am")[0]), song("0Am 4C 6Am 8Am 10N")); // like the one before
  assert.deepEqual(m.changeChord(chords, 2, song("0Am")[0]), song("0Am 2F 4Am 8Am 10N")); // like the one after
  assert.deepEqual(m.changeChord(chords, 5, song("0C")[0], true), song("0Am 2F 4C 6Am 8Am 10C"));
  assert.deepEqual(m.changeChord(song("0N 2C"), 0, song("0D")[0]), song("0D 2C"));
  // Chords that had the new name already are not affected by the next change.
  assert.deepEqual(m.changeChord(song("0Am 2Dm 4C 6Am"), 0, song("0Dm")[0], true), song("0Dm 4C 6Dm"));
  assert.deepEqual(chords, original);
});

test("removing, moving and splitting a chord", () => {
  const chords = song("0Am 2F 4C 6F");
  assert.deepEqual(m.removeChord(chords, 1), song("0Am 4C 6F"));
  assert.deepEqual(m.removeChord(chords, 0), song("0F 4C 6F"));
  assert.deepEqual(m.removeChord(chords, 2), song("0Am 2F")); // F goes on
  assert.deepEqual(m.removeChord(chords, 3), song("0Am 2F 4C"));
  assert.deepEqual(m.removeChord(song("0C"), 0), song("0C"));
  assert.deepEqual(m.moveChord(chords, 1, 2.5), song("0Am 2.5F 4C 6F"));
  assert.deepEqual(m.splitChord(chords, 3, 7), song("0Am 2F 4C 6F 7F"));
});

test("where a chord can move or be split", () => {
  const chords = song("0.5Am 2F 3C");
  const grid = [0.5, 1, 1.5, 2, 2.5, 3, 3.5, 4];
  const moved = (index, direction, beats = grid) => m.movedStart(chords, index, beats, 4.2, direction);
  assert.deepEqual([moved(1, -1), moved(1, 1), moved(2, 1), moved(2, -1)], [1.5, 2.5, 3.5, 2.5]);
  assert.deepEqual([moved(0, -1), moved(0, 1)], [0, 1]); // to the start of the song
  assert.deepEqual([moved(1, -1, []), moved(1, 1, [])], [1.75, 2.25]);
  assert.equal(m.movedStart(song("0C 1F 1.5G"), 1, [0, 1, 1.5], 4, -1), null);
  assert.equal(m.movedStart(song("0C 1F 1.5G"), 1, [0, 1, 1.5], 4, 1), null);
  assert.equal(m.movedStart(song("0C"), 0, grid, 4, -1), null);
  assert.equal(m.movedStart(song("0C 1F"), 1, [0, 1], 4, 1), null); // no beat after it

  const split = (index, position, beats = grid) => m.splitTime(chords, index, beats, 4.2, position);
  assert.deepEqual([split(0, 0, [0.5, 1.2, 1.9]), split(0, 1.6), split(1, 0), split(2, 3.9)], [1.2, 1.5, 2.5, 4]);
  assert.equal(split(0, 1.6, []), 1.6);
  assert.equal(m.splitTime(song("0C 0.15F"), 0, [], 4, 0), null);
});

test("the usual chords of a song", () => {
  assert.deepEqual(m.usualChords(song("0Am 2F 3N 8Am 9C"), 14), [{ root: 0, kind: "maj" }, { root: 9, kind: "min" }, { root: 5, kind: "maj" }]);
  assert.deepEqual(m.usualChords([], 12), []);
});

test("every kind has a name of its own", () => {
  const names = m.kinds.map((kind) => m.chordName(key(0), chord(0, kind)).join(""));
  assert.equal(new Set(names).size, 17);
});

// The same examples as in internal/music/music_test.go.
test("names of sections", () => {
  for (const [kinds, want] of [
    ["intro verse chorus outro", "Intro, Verse, Chorus, Outro"],
    ["verse chorus verse chorus chorus", "Verse 1, Chorus 1, Verse 2, Chorus 2a, Chorus 2b"],
    ["intro intro verse verse verse", "Intro a, Intro b, Verse a, Verse b, Verse c"],
    ["part part part", "Part 1, Part 2, Part 3"],
    ["instrumental bridge instrumental", "Instrumental 1, Bridge, Instrumental 2"],
  ]) assert.equal(m.nameSections(kinds.split(" ").map((kind, start) => ({ start, kind })), 99).map((one) => one.name).join(", "), want);
  assert.deepEqual(m.nameSections([], 10), []);
  const many = m.nameSections(Array.from({ length: 28 }, (_, start) => ({ start, kind: "outro" })), 28);
  assert.deepEqual([many[0], many[25], many[26], many[27]], [
    { name: "Outro a", start: 0, end: 1 }, { name: "Outro z", start: 25, end: 26 }, { name: "Outro aa", start: 26, end: 27 }, { name: "Outro ab", start: 27, end: 28 }]);
});
