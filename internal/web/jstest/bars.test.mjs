import assert from "node:assert/strict";
import { test } from "node:test";
import * as b from "../static/assets/bars.js";

const beats = Array.from({ length: 17 }, (_, i) => 0.5 + i / 2); // 0.5 to 8.5 seconds
const estimate = { beats: 4, starts: [1, 5, 9, 13] };
const lines = (more = {}, grid = beats) => b.barLines(grid, { beats, estimate, ...more });

test("bars as they were estimated", () => {
  assert.deepEqual(lines(), [1, 5, 9, 13]);
  assert.deepEqual(lines({ estimate: { beats: 4, starts: [1, 5, 7, 11, 15] } }), [1, 5, 7, 11, 15]);
  assert.deepEqual(lines({ estimate: undefined }), []);
  assert.deepEqual(lines({ estimate: { beats: 4, starts: [] } }), []);
  assert.deepEqual(b.barLines([1], { beats: [1], estimate }), []);
});

test("bars of another length", () => {
  assert.deepEqual(lines({ count: 3 }), [1, 4, 7, 10, 13, 16]);
  assert.deepEqual(lines({ count: 2, estimate: { beats: 4, starts: [3, 7, 11, 15] } }), [1, 3, 5, 7, 9, 11, 13, 15]);
});

test("bars at half and double the tempo", () => {
  const half = beats.filter((_, i) => i % 2);
  assert.deepEqual(lines({}, half), [0, 4]);
  const double = beats.flatMap((beat) => [beat, beat + 0.25]);
  assert.deepEqual(lines({}, double), [2, 6, 10, 14, 18, 22, 26, 30]);
});

test("correcting beat 1", () => {
  const none = { count: 0, ones: [], whole: true };
  const all = b.correctBars(none, beats, 2.1, true); // close to beat 3
  assert.deepEqual(all, { count: 0, ones: [2], whole: true });
  assert.deepEqual(lines(all), [3, 7, 11, 15]);
  assert.deepEqual(lines({ ...all, estimate: undefined }), [3, 7, 11, 15]);
  assert.deepEqual(lines(b.correctBars(none, beats, 6.1, true)), [3, 7, 11, 15]); // also backwards
  // Only from a place on: the bar before it gets shorter.
  const later = b.correctBars(none, beats, 6, false);
  assert.deepEqual(later, { count: 0, ones: [6], whole: false });
  assert.deepEqual(lines(later), [1, 5, 9, 11, 15]);
  assert.deepEqual(lines({ ...later, estimate: undefined }), [3, 7, 11, 15]); // nothing to keep
  const both = b.correctBars(all, beats, 6.6, false);
  assert.deepEqual(both, { count: 0, ones: [2, 6.5], whole: true });
  assert.deepEqual(lines(both), [3, 7, 11, 12, 16]);
  assert.deepEqual(b.correctBars(both, beats, 6.4, false), both); // the same beat again
  assert.deepEqual(b.correctBars(both, beats, 3, true).ones, [3]);
});

test("the place in a bar", () => {
  const at = (time, l = [1, 5, 9, 13]) => b.placeInBar(beats, l, time);
  assert.deepEqual(at(0), { bar: 0, beat: 1, beats: 1 });
  assert.deepEqual(at(0.6), { bar: 0, beat: 1, beats: 1 });
  assert.deepEqual(at(1), { bar: 1, beat: 1, beats: 4 });
  assert.deepEqual(at(2.7), { bar: 1, beat: 4, beats: 4 });
  assert.deepEqual(at(3), { bar: 2, beat: 1, beats: 4 });
  assert.deepEqual(at(8.6), { bar: 4, beat: 4, beats: 4 });
  assert.deepEqual(at(4.1, [1, 5, 7, 11, 15]), { bar: 3, beat: 1, beats: 4 });
  assert.equal(at(1, []), null);
  assert.equal(b.most([3, 4, 2, 4]), 4);
  assert.equal(b.most([]), 4);
});

const chord = (start, root, kind = "maj") => ({ start, root, kind });
const short = (bars) => bars.map(({ number, beats: size, chords, section }) => `${section ? `${section}: ` : ""}${number}/${size} ${chords.map((one) => `${one.beat}:${one.chord.root}`).join(" ")}`.trim());

test("a chord chart", () => {
  const chords = [chord(0, 0), chord(1.02, 5), chord(3, 7), chord(4, 9), chord(4.76, 0), chord(5.05, 2), chord(7.98, 4)];
  const bars = b.chart({ grid: beats, lines: [1, 5, 9, 13], chords, sections: [{ name: "Intro", start: 0 }, { name: "Verse", start: 4.9 }], seconds: 9 });
  assert.deepEqual(short(bars), ["Intro: 0/1 0:0", "1/4 0:5", "2/4 0:7 2:9 3.5:0", "Verse: 3/4 0:2", "4/4 0:2 2:4"]);
  assert.deepEqual(bars.map(({ start, end }) => [start, end]), [[0, 1], [1, 3], [3, 5], [5, 7], [7, 9]]);
  assert.deepEqual(b.rows(bars).map((row) => row.map((bar) => bar.number)), [[0], [1, 2], [3, 4]]);
  // Lines from the first beat on, and nothing before it.
  const full = b.chart({ grid: beats, lines: [0, 4, 8, 12, 16], chords: [chord(0, 0)], seconds: 9 });
  assert.deepEqual(short(full), ["1/4 0:0", "2/4 0:0", "3/4 0:0", "4/4 0:0", "5/1 0:0"]);
  assert.deepEqual(b.rows(full).map((row) => row.length), [4, 1]);
  assert.equal(full[0].start, 0);
  assert.deepEqual(b.chart({ grid: beats, lines: [], chords, seconds: 9 }), []);
  assert.deepEqual(short(b.chart({ grid: beats, lines: [0, 4, 8, 12], chords: [chord(4.5, 3)], seconds: 9 }))[0], "1/4"); // nobody plays yet
});

test("the next chord", () => {
  const chords = [chord(0, 0), chord(3, 7), chord(5, 9)];
  assert.deepEqual(b.nextChord(beats, chords, 1.1, 9), { chord: chords[1], beats: 4 });
  assert.deepEqual(b.nextChord(beats, chords, 2.6, 9), { chord: chords[1], beats: 1 });
  assert.equal(b.nextChord(beats, chords, 5, 9), null);
  assert.deepEqual(b.nextChord([], chords, 1, 9), { chord: chords[1], beats: 0 });
});
