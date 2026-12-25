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

test("pitch correction cancels the effect of speed", () => {
  near(m.pitchCorrection(1, 0), 0);
  near(m.pitchCorrection(0.5, 0), 12);
  near(m.pitchCorrection(2, 3), -9);
});

test("count-in lands on the song's beat", () => {
  // 120 BPM, starting exactly on a beat: clicks 2, 1.5, 1 and 0.5 s before.
  let got = m.countIn({ position: 1.25, bpm: 120, firstBeat: 0.25, beats: 4, rate: 1 });
  got.clicks.forEach((time, i) => near(time, -2 + i * 0.5));
  near(got.wait, 2);
  // 0.1 s before a beat: the clicks keep time with that beat.
  got = m.countIn({ position: 1.15, bpm: 120, firstBeat: 0.25, beats: 4, rate: 1 });
  near(got.clicks.at(-1), -0.4);
  // Half speed: twice as far apart.
  got = m.countIn({ position: 0, bpm: 120, firstBeat: 0, beats: 2, rate: 0.5 });
  near(got.clicks[0], -2);
  near(got.clicks[1], -1);
  // Rounding must not cost a beat.
  got = m.countIn({ position: 0.5000001, bpm: 120, firstBeat: 0, beats: 1, rate: 1 });
  near(got.clicks[0], -0.5, 1e-3);
  assert.deepEqual(m.countIn({ position: 0, bpm: 0, firstBeat: 0, beats: 4, rate: 1 }), { clicks: [], wait: 0 });
  assert.deepEqual(m.countIn({ position: 0, bpm: 120, firstBeat: 0, beats: 0, rate: 1 }), { clicks: [], wait: 0 });
});

test("mute, solo and volume", () => {
  const track = (change) => ({ mute: false, solo: false, volume: 1, ...change });
  assert.deepEqual(m.gains([track(), track({ mute: true }), track({ volume: 0.5 })]), [1, 0, 0.25]);
  assert.deepEqual(m.gains([track({ solo: true }), track(), track({ solo: true, mute: true })]), [1, 0, 0]);
});

test("tap tempo", () => {
  assert.equal(m.tapTempo([0, 0.5]), 0);
  assert.equal(m.tapTempo([0, 0.5, 1, 1.5]), 120);
  assert.equal(m.tapTempo([0, 0.01, 0.02]), 300);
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
