// Run with:  node --test internal/web/jstest/*.test.mjs
import assert from "node:assert/strict";
import { test } from "node:test";
import * as m from "../static/assets/math.js";

const near = (got, want, slack = 1e-6) => assert.ok(Math.abs(got - want) <= slack, `got ${got}, want ${want}`);

test("clock", () => {
  assert.equal(m.clock(0), "0:00");
  assert.equal(m.clock(61.9), "1:01");
  assert.equal(m.clock(600), "10:00");
  assert.equal(m.clock(-3), "0:00");
  assert.equal(m.fineClock(8.263), "0:08.3");
  assert.equal(m.fineClock(59.97), "1:00.0");
  assert.equal(m.fineClock(-0.01), "0:00.0");
});

test("position follows speed, loops and the end of the song", () => {
  near(m.songPosition(10, 4, 0.5, null, 100), 12);
  near(m.songPosition(98, 10, 1, null, 100), 100);
  near(m.songPosition(10, -1, 1, null, 100), 10); // still counting in
  const loop = { start: 10, end: 14 };
  near(m.songPosition(10, 3, 1, loop, 100), 13);
  near(m.songPosition(10, 5, 1, loop, 100), 11);
  near(m.songPosition(10, 41, 1, loop, 100), 11);
  near(m.songPosition(5, 10, 1, loop, 100), 11); // run-up before the loop
  near(m.songPosition(20, 5, 1, loop, 100), 25); // started after the loop
});

test("what is said about the tuning", () => {
  assert.equal(m.tuningText(undefined, 0), "");
  assert.equal(m.tuningText(-4, 0), "The recording is in tune");
  assert.equal(m.tuningText(-20, 0), "The recording is 20 cents flat");
  assert.equal(m.tuningText(12, -5), "The recording is 12 cents sharp");
  assert.equal(m.tuningText(12, -12), "The recording is 12 cents sharp, corrected");
});

test("pitch correction cancels the effect of speed", () => {
  near(m.pitchCorrection(1, 0), 0);
  near(m.pitchCorrection(0.5, 0), 12);
  near(m.pitchCorrection(2, 3), -9);
});

const even = (bpm, first, duration = 100) => m.beatGrid({ beats: [], bpm: 0, firstBeat: first, wanted: bpm, tapped: null, duration });

test("count-in lands on the song's beat", () => {
  // 120 BPM, starting exactly on a beat: clicks 2, 1.5, 1 and 0.5 s before.
  let got = m.countIn({ position: 1.25, grid: even(120, 0.25), count: 4, rate: 1 });
  got.clicks.forEach((time, i) => near(time, -2 + i * 0.5));
  near(got.wait, 2);
  // 0.1 s before a beat: the clicks keep time with that beat.
  got = m.countIn({ position: 1.15, grid: even(120, 0.25), count: 4, rate: 1 });
  near(got.clicks.at(-1), -0.4);
  // Half speed: twice as far apart.
  got = m.countIn({ position: 0, grid: even(120, 0), count: 2, rate: 0.5 });
  near(got.clicks[0], -2);
  near(got.clicks[1], -1);
  // Rounding must not cost a beat.
  got = m.countIn({ position: 0.5000001, grid: even(120, 0), count: 1, rate: 1 });
  near(got.clicks[0], -0.5, 1e-3);
  // A band that slows down: counted at the speed of the place where it starts.
  got = m.countIn({ position: 3, grid: [0, 0.5, 1, 2, 3, 4], count: 2, rate: 1 });
  near(got.clicks[0], -2);
  // Before the first and after the last beat.
  near(m.countIn({ position: 0, grid: [0.3, 0.8, 1.3], count: 1, rate: 1 }).clicks[0], -0.2);
  near(m.countIn({ position: 2, grid: [0.3, 0.8, 1.3], count: 1, rate: 1 }).clicks[0], -0.2);
  assert.deepEqual(m.countIn({ position: 0, grid: [], count: 4, rate: 1 }), { clicks: [], wait: 0 });
  assert.deepEqual(m.countIn({ position: 0, grid: even(120, 0), count: 0, rate: 1 }), { clicks: [], wait: 0 });
});

test("beats follow the band, at the tempo the user wants", () => {
  const beats = [0.5, 1, 1.5, 2.1, 2.7, 3.3];
  const song = { beats, bpm: 110, firstBeat: 0.5, tapped: null, duration: 4 };
  const grid = (change) => m.beatGrid({ ...song, ...change }).map((time) => Math.round(time * 1000) / 1000);
  assert.deepEqual(grid({ wanted: 110 }), beats);
  assert.deepEqual(grid({ wanted: 220 }), [0.5, 0.75, 1, 1.25, 1.5, 1.8, 2.1, 2.4, 2.7, 3, 3.3]);
  assert.deepEqual(grid({ wanted: 55 }), [0.5, 1.5, 2.7]);
  // Tapping shows which half was meant.
  assert.deepEqual(grid({ wanted: 55, tapped: 2.2 }), [1, 2.1, 3.3]);
  assert.deepEqual(grid({ wanted: 110, tapped: 1.03 }), beats);
  assert.deepEqual(grid({ wanted: 110, tapped: 1.27 }), [0.75, 1.25, 1.8, 2.4, 3]);
  // Another tempo: evenly spaced.
  assert.deepEqual(grid({ wanted: 60 }), [0.5, 1.5, 2.5, 3.5]);
  assert.deepEqual(grid({ wanted: 60, tapped: 2.2 }), [0.2, 1.2, 2.2, 3.2]);
  assert.deepEqual(grid({ wanted: 0 }), []);
  assert.deepEqual(m.beatGrid({ ...song, beats: undefined, wanted: 60 }), [0.5, 1.5, 2.5, 3.5]);
});

test("metronome keeps time through speed changes and loops", () => {
  const grid = even(60, 0);
  const at = (anchor, from, to) => m.heardBeats(grid, { offset: 0, heard: 100, rate: 1, loop: null, ...anchor }, from, to, 10).map((time) => Math.round(time * 1000) / 1000);
  assert.deepEqual(at({}, 100, 103), [100, 101, 102]);
  assert.deepEqual(at({ offset: 0.5, rate: 0.5 }, 100, 104), [101, 103]);
  assert.deepEqual(at({ offset: 8 }, 100, 110), [100, 101]); // the song ends
  const loop = { start: 2, end: 4 };
  assert.deepEqual(at({ offset: 1, loop }, 100, 106), [100, 101, 102, 103, 104, 105]);
  assert.deepEqual(at({ offset: 2, loop, rate: 2 }, 5000, 5001.4), [5000, 5000.5, 5001]);
  // In windows, as the player asks for them, nothing is lost or doubled.
  const windows = [];
  for (let t = 100; t < 130; t += 0.7) windows.push(...at({ offset: 2.3, loop, rate: 0.7 }, t, t + 0.7));
  assert.deepEqual(windows, at({ offset: 2.3, loop, rate: 0.7 }, 100, 100 + 43 * 0.7));
  // Cut just beside the beat: no double click at the seam.
  assert.deepEqual(at({ offset: 1.98, loop: { start: 1.98, end: 3.02 } }, 100, 102), [100.02, 101.02]);
});

test("speed trainer", () => {
  const loop = { start: 10, end: 14 };
  assert.equal(m.passes(10, 3.9, 1, loop), 0);
  assert.equal(m.passes(10, 4, 1, loop), 1);
  assert.equal(m.passes(10, 12.1, 1, loop), 3);
  assert.equal(m.passes(8, 5.9, 1, loop), 0); // run-up
  assert.equal(m.passes(10, 8, 0.5, loop), 1);
  assert.equal(m.passes(20, 100, 1, loop), 0);
  assert.equal(m.passes(10, -1, 1, loop), 0);
  assert.equal(m.passes(10, 100, 1, null), 0);
  const speeds = [0.7];
  while (speeds.at(-1) < 1) speeds.push(m.nextSpeed(speeds.at(-1), { to: 1, step: 0.07 }));
  assert.deepEqual(speeds, [0.7, 0.77, 0.84, 0.91, 0.98, 1]);
});

test("mute, solo and volume", () => {
  const track = (change) => ({ mute: false, solo: false, volume: 1, ...change });
  assert.deepEqual(m.gains([track(), track({ mute: true }), track({ volume: 0.5 })]), [1, 0, 0.25]);
  assert.deepEqual(m.gains([track({ solo: true }), track(), track({ solo: true, mute: true })]), [1, 0, 0]);
});

test("tap tempo", () => {
  assert.equal(m.tapTempo([0, 0.5]), null);
  assert.deepEqual(m.tapTempo([1, 1.5, 2, 2.5]), { bpm: 120, beat: 1 });
  assert.equal(m.tapTempo([0, 0.01, 0.02]).bpm, 300);
  near(m.tapTempo([10.02, 10.48, 11.02, 11.48, 12.02]).beat, 10.004, 0.001); // evens out unsteady taps
});

test("peaks", () => {
  assert.deepEqual([...m.peaks(new Float32Array([0, 0.5, -1, 0.25]), 2)], [0.5, 1]);
});

test("wav file", async () => {
  const parts = m.wav(new Float32Array([0, 1, 2]), new Float32Array([0, -1, -2]), 44100);
  const data = new DataView(await new Blob(parts).arrayBuffer());
  assert.equal(data.byteLength, 44 + 12);
  assert.equal(data.getUint32(24, true), 44100);
  assert.deepEqual([4, 6, 8, 10].map((o) => data.getInt16(44 + o, true)), [32767, -32767, 32767, -32767]);
});
