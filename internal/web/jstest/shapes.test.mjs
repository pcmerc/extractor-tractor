import assert from "node:assert/strict";
import { test } from "node:test";
import { kinds } from "../static/assets/music.js";
import * as s from "../static/assets/shapes.js";

const chords = kinds.filter((kind) => kind !== "none").flatMap((kind) => Array.from({ length: 12 }, (_, root) => ({ root, kind })));
const notes = (instrument, { frets }) => frets.flatMap((fret, i) => (fret === null ? [] : [s.strings[instrument][i] + fret]));
const all = Object.keys(s.strings).flatMap((instrument) => chords.flatMap((chord) => s.shapes(instrument, chord).map((shape) => ({ instrument, chord, shape, name: `${instrument} ${chord.root} ${chord.kind} ${shape.frets}` }))));

test("every chord can be played on every instrument", () => {
  for (const chord of chords) {
    assert.ok(s.shapes("guitar", chord).length > 0 && s.shapes("ukulele", chord).length > 0, `${chord.root} ${chord.kind}`);
    assert.equal(s.keysOf(chord).length, s.intervals[chord.kind].length);
  }
  assert.ok(all.length > 192 * 3);
  assert.deepEqual(s.shapes("guitar", { root: 0, kind: "none" }), []);
  assert.deepEqual(s.keysOf({ root: 0, kind: "none" }), []);
});

test("shapes have the notes of the chord and no others", () => {
  for (const { instrument, chord, shape, name } of all) {
    const got = new Set(notes(instrument, shape).map((note) => (note - chord.root) % 12));
    const wanted = s.intervals[chord.kind].map((interval) => interval % 12);
    for (const interval of got) assert.ok(wanted.includes(interval), `${name} has ${interval}`);
    // The fifth of a full chord may be missing, and a ukulele leaves the root of a ninth to the bass.
    const missing = wanted.filter((interval) => !got.has(interval));
    const optional = [...(wanted.length > 3 && wanted.includes(7) ? [7] : []), ...(instrument === "ukulele" && chord.kind === "9" ? [0] : [])];
    for (const interval of missing) assert.ok(optional.includes(interval), `${name} lacks ${interval}`);
    if (instrument === "guitar") assert.equal(Math.min(...notes(instrument, shape)) % 12, chord.root, `${name} starts with the root`);
  }
});

test("shapes fit a hand", () => {
  for (const { instrument, shape: { frets, fingers }, name } of all) {
    assert.equal(frets.length, s.strings[instrument].length, name);
    assert.equal(fingers.length, frets.length, name);
    const pressed = frets.flatMap((fret, i) => (fret ? [{ fret, finger: fingers[i], string: i }] : []));
    assert.ok(Math.max(0, ...pressed.map((one) => one.fret)) - Math.min(...pressed.map((one) => one.fret)) <= 3 || !pressed.length, `${name} is too wide`);
    frets.forEach((fret, i) => assert.equal(Boolean(fret), Boolean(fingers[i]), `${name}: a finger for each pressed string`));
    frets.forEach((fret, i) => assert.equal(fret === null, fingers[i] === null, name));
    for (const a of pressed) {
      for (const b of pressed) {
        if (a.finger === b.finger) assert.equal(a.fret, b.fret, `${name}: finger ${a.finger} is in two places`);
        if (a.finger < b.finger) assert.ok(a.fret <= b.fret, `${name}: fingers ${a.finger} and ${b.finger} cross`);
      }
    }
    // A finger that lies flat would silence an open string below it.
    for (const { fret, from, to } of s.barres({ frets, fingers })) {
      for (let i = from; i <= to; i++) assert.ok(frets[i] === null || frets[i] >= fret, `${name}: the barre covers string ${i}`);
    }
  }
});

test("the usual shape comes first", () => {
  const first = (instrument, root, kind) => s.shapes(instrument, { root, kind })[0].frets.map((fret) => fret ?? "x").join("");
  assert.equal(first("guitar", 0, "maj"), "x32010");
  assert.equal(first("guitar", 5, "maj"), "133211");
  assert.equal(first("guitar", 11, "min"), "x24432");
  assert.equal(first("guitar", 6, "min"), "244222");
  assert.equal(first("guitar", 3, "maj"), "x68886");
  assert.equal(first("guitar", 0, "9"), "x32333");
  assert.equal(first("ukulele", 0, "maj"), "0003");
  assert.equal(first("ukulele", 7, "maj"), "0232");
  assert.equal(first("ukulele", 0, "6"), "0000"); // like Am7
  assert.equal(first("ukulele", 7, "9"), "2212");
});

test("what is drawn", () => {
  const [open, barre] = [{ frets: [null, 3, 2, 0, 1, 0], fingers: [null, 3, 2, 0, 1, 0] }, { frets: [null, 6, 8, 8, 8, 6], fingers: [null, 1, 2, 3, 4, 1] }];
  assert.equal(s.firstFret(open, 4), 1);
  assert.equal(s.firstFret(barre, 4), 6);
  assert.deepEqual(s.barres(open), []);
  assert.deepEqual(s.barres(barre), [{ finger: 1, fret: 6, from: 1, to: 5 }]);
  assert.equal(s.spoken(open), "not played, fret 3, fret 2, open, fret 1, open");
});
