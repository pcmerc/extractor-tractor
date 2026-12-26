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
    [m.chordName(g, chord(3, "maj")).join(""), "E♭"], [m.chordName(ab, m.up(chord(1, "maj"), 12)).join(""), "D♭"],
  ]) assert.equal(got, want);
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
