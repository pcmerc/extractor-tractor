import assert from "node:assert/strict";
import { test } from "node:test";
import * as l from "../static/assets/loops.js";

const near = (got, want, slack = 1e-6) => assert.ok(Math.abs(got - want) <= slack, `got ${got}, want ${want}`);
const nearLoop = (got, start, end) => {
  assert.ok(got, "no loop");
  near(got.start, start);
  near(got.end, end);
};
const even = Array.from({ length: 40 }, (_, i) => 0.5 + i * 0.5); // 120 BPM, up to 20 s
// A band that slows down: each beat takes 10 ms longer than the one before.
const slowing = Array.from({ length: 40 }, (_, i) => 1 + i * 0.5 + (i * (i - 1) * 0.01) / 2);

test("places among the beats go there and back", () => {
  near(l.beatPlace(even, 0.5), 0);
  near(l.beatPlace(even, 1.75), 2.5);
  near(l.beatPlace(even, 0), -1);
  near(l.beatPlace(even, 21), 41);
  for (const grid of [even, slowing]) for (const time of [0, 0.7, 1, 5.55, 19.3, 30]) near(l.beatTime(grid, l.beatPlace(grid, time)), time);
});

test("times go to the closest beat, or to the ends of the song", () => {
  near(l.snapTime(even, 3.1, 22), 2.99);
  near(l.snapTime(even, 3.3, 22), 3.49);
  near(l.snapTime(even, 0.1, 22), 0);
  near(l.snapTime(even, 22.02, 22.03), 22.03);
  near(l.snapTime([], 3.3, 22), 3.3); // the tempo isn't known
  near(l.snapTime(even, l.snapTime(even, 7.7, 22), 22), l.snapTime(even, 7.7, 22)); // stays where it is
});

test("a loop on the beat is never shorter than a beat", () => {
  nearLoop(l.snapLoop(even, { start: 4.1, end: 7.9 }, 22), 3.99, 7.99);
  nearLoop(l.snapLoop(even, { start: 4.05, end: 4.1 }, 22), 3.99, 4.49);
  const fast = Array.from({ length: 100 }, (_, i) => i * 0.2); // 300 BPM: a beat is too short
  nearLoop(l.snapLoop(fast, { start: 4.01, end: 4.05 }, 22), 3.99, 4.39);
  const last = l.snapLoop(even, { start: 21.9, end: 22 }, 22);
  assert.ok(last.end - last.start >= l.SHORTEST && last.end === 22, JSON.stringify(last));
  nearLoop(l.snapLoop([], { start: 1.23, end: 4.56 }, 22), 1.23, 4.56);
});

test("loops move and grow by beats, also when the band slows down", () => {
  const loop = l.snapLoop(slowing, { start: slowing[4], end: slowing[12] }, 40);
  const moved = l.moveLoop(slowing, loop, 4, 40);
  nearLoop(moved, slowing[8] - l.EARLY, slowing[16] - l.EARLY);
  assert.ok(moved.end - moved.start > loop.end - loop.start);
  nearLoop(l.moveLoop(slowing, moved, -4, 40), loop.start, loop.end);
  nearLoop(l.stretchLoop(slowing, loop, 4, 40), loop.start, slowing[16] - l.EARLY);
  nearLoop(l.stretchLoop(slowing, loop, -4, 40), loop.start, slowing[8] - l.EARLY);
});

test("loops stay in the song and don't get too short", () => {
  const loop = { start: 0.49, end: 2.49 };
  assert.equal(l.moveLoop(even, loop, -4, 22), null);
  nearLoop(l.moveLoop(even, loop, -1, 22), 0, 1.99);
  assert.equal(l.stretchLoop(even, loop, -4, 22), null);
  assert.equal(l.stretchLoop(even, { start: 17.99, end: 21.99 }, 4, 22), null);
  assert.equal(l.moveLoop([], loop, 4, 22), null);
});

test("loops between the beats stay there when that is wanted", () => {
  const loop = { start: 4.2, end: 6.3 };
  nearLoop(l.moveLoop(even, loop, 2, 22, true), 5.2, 7.3);
  nearLoop(l.moveLoop(even, loop, 2, 22), 4.99, 7.49);
});

test("the length in beats", () => {
  assert.equal(l.loopBeats(even, { start: 3.99, end: 7.99 }), 8);
  assert.equal(l.loopBeats(even, { start: 3.99, end: 7.7 }), null);
  assert.equal(l.loopBeats([], { start: 3.99, end: 7.99 }), null);
});

test("the next and the previous section", () => {
  const sections = [{ start: 30 }, { start: 0 }, { start: 10 }];
  assert.equal(l.sectionFrom(sections, 0, 1).start, 10);
  assert.equal(l.sectionFrom(sections, 9.95, 1).start, 30);
  assert.equal(l.sectionFrom(sections, 31, 1), undefined);
  assert.equal(l.sectionFrom(sections, 30, -1).start, 10);
  assert.equal(l.sectionFrom(sections, 0, -1), undefined);
});
