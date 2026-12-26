import assert from "node:assert/strict";
import { test } from "node:test";
import * as m from "../static/assets/math.js";

const RATE = 44100;
// Always the same noise, from -size to size.
function noise(length, size) {
  let state = 1;
  return Float32Array.from({ length }, () => ((state = (state * 48271) % 2147483647) / 2147483647 - 0.5) * 2 * size);
}

test("pieces of a recording are put where they belong", () => {
  const piece = (frame, ...samples) => ({ frame, samples: Float32Array.from(samples) });
  const pieces = [piece(2, 9, 9), piece(4, 9, 1, 2), piece(7, 3, 4), piece(11, 5, 6), piece(13, 7, 9)]; // 9 and 10 are missing
  assert.deepEqual([...m.joinPieces(pieces, 5, 9)], [1, 2, 3, 4, 0, 0, 5, 6, 7]);
  assert.deepEqual([...m.joinPieces([], 5, 2)], [0, 0]);
});

test("takes are made as loud as the band", () => {
  const take = m.levelTake(Float32Array.from([0, 0.05, -0.1]));
  assert.ok(Math.abs(take.peak - 0.1) < 1e-6);
  assert.deepEqual([...take.samples], [0, 13107, -26214]);
  assert.deepEqual(m.levelTake(new Float32Array(2)), { peak: 0, samples: new Int16Array(2) });
});

test("the delay is measured in a noisy room", () => {
  const sound = m.chirp(RATE);
  assert.ok(sound.every((sample) => Math.abs(sample) <= 0.7));
  const starts = [0, 1, 2, 3].map((i) => i * RATE * 0.25);
  const heard = (delays, loudness, hiss) => {
    const recorded = noise(RATE, hiss);
    delays.forEach((delay, i) => delay !== null && sound.forEach((sample, j) => (recorded[starts[i] + delay + j] += sample * loudness)));
    return m.commonDelay(recorded, sound, starts, Math.round(RATE * 0.2), 300);
  };
  assert.equal(heard([4000, 4000, 4000, 4000], 0.5, 0.05), 4000);
  assert.equal(heard([4000, 4000, 4000, 4000], -0.05, 0.03), 4000); // quiet, and with the cables swapped
  assert.equal(heard([4000, 4010, null, 3990], 0.5, 0.05), 4000); // one was not heard
  assert.equal(heard([1000, 3000, 5000, 7000], 0.5, 0.05), null); // something else
  assert.equal(heard([null, null, null, null], 0, 0.3), null);
  assert.equal(heard([null, null, null, null], 0, 0), null);
});

test("the microphone is handed on in one channel, with the time", async () => {
  let Recorder;
  const sent = [];
  globalThis.AudioWorkletProcessor = class {
    port = { postMessage: (piece, transfer) => sent.push(structuredClone(piece, { transfer })) };
  };
  globalThis.registerProcessor = (name, processor) => (Recorder = processor);
  await import("../static/assets/record-worklet.js");
  const recorder = new Recorder();
  const blocks = [[], ...Array.from({ length: 15 }, () => [new Float32Array(128).fill(0.5), new Float32Array(128)])]; // it starts late
  blocks.forEach((channels, i) => {
    globalThis.currentFrame = 256 + i * 128;
    assert.equal(recorder.process([channels]), true);
  });
  assert.deepEqual(sent.map(({ frame, peak, samples }) => [frame, peak, samples.length, samples[0], samples[128]]), [[256, 0.5, 1024, 0, 0.25], [1280, 0.5, 1024, 0.25, 0.25]]);
});
