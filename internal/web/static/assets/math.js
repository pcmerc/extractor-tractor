// Pure functions behind the player. Tested in internal/web/jstest.

export const clamp = (value, low, high) => Math.min(Math.max(value, low), high);

export function clock(seconds) {
  const whole = Math.max(0, Math.floor(seconds + 1e-6));
  return `${Math.floor(whole / 60)}:${String(whole % 60).padStart(2, "0")}`;
}

// With tenths of a second, for places that matter more exactly.
export function fineClock(seconds) {
  const tenths = Math.max(0, Math.round(seconds * 10));
  return `${clock(Math.floor(tenths / 10))}.${tenths % 10}`;
}

// Where in the song we are, `elapsed` seconds of listening after starting at
// `offset`. `loop` is {start, end} or null.
export function songPosition(offset, elapsed, rate, loop, duration) {
  const raw = offset + Math.max(0, elapsed) * rate;
  if (loop && offset < loop.end) {
    const length = loop.end - loop.start;
    return raw < loop.end ? raw : loop.start + ((raw - loop.end) % length);
  }
  return Math.min(raw, duration);
}

export const OUT_OF_TUNE = 5; // cents; less is hard to hear

// What to say about a recording that is so many cents off.
export function tuningText(tuning, corrected) {
  if (tuning === undefined) return "";
  if (Math.abs(tuning) < OUT_OF_TUNE) return "The recording is in tune";
  return `The recording is ${Math.abs(tuning)} cents ${tuning < 0 ? "flat" : "sharp"}${corrected === -tuning ? ", corrected" : ""}`;
}
// Playing a recording at another speed changes its pitch as well. This is the
// shift that undoes that and then applies the key change.
export const pitchCorrection = (rate, semitones) => semitones - 12 * Math.log2(rate);

// How often the loop has started over, `elapsed` seconds after starting at `offset`.
export function passes(offset, elapsed, rate, loop) {
  if (!loop || offset >= loop.end) return 0;
  return Math.max(0, Math.floor((offset + elapsed * rate - loop.end) / (loop.end - loop.start)) + 1);
}

// The speed after `rate` when practising from slow to fast.
export const nextSpeed = (rate, { to, step }) => Math.min(to, Math.round((rate + step) * 100) / 100);

// The index of the first number that is not below `value`, in a sorted list.
export function firstFrom(list, value) {
  let low = 0;
  let high = list.length;
  while (low < high) {
    const middle = (low + high) >> 1;
    if (list[middle] < value) low = middle + 1;
    else high = middle;
  }
  return low;
}

// The times of all beats in the song.
//
// `beats` and `bpm` are what the engine found; there are none for songs from an
// older engine. `wanted` is the tempo that the user chose. As long as that is
// the one that was found, or half or double, the beats follow the band when it
// speeds up or slows down. For any other tempo they are evenly spaced.
//
// `tapped` is a moment at which the user tapped a beat, or null. It decides
// which beats to take when there are several ways.
export function beatGrid({ beats, bpm, firstBeat, wanted, tapped, duration }) {
  if (!wanted) return [];
  const close = (ratio) => beats?.length > 1 && Math.abs(wanted / (bpm * ratio) - 1) < 0.015;
  const between = () => beats.slice(1).map((beat, i) => (beat + beats[i]) / 2);
  const nearest = (...grids) => {
    if (tapped === null || tapped === undefined) return grids[0];
    const distance = (grid) => Math.min(...grid.map((beat) => Math.abs(beat - tapped)));
    return grids.reduce((best, grid) => (distance(grid) < distance(best) ? grid : best));
  };
  if (close(1)) return nearest(beats, between());
  if (close(2)) return [...beats, ...between()].sort((a, b) => a - b);
  if (close(0.5)) return nearest(beats.filter((_, i) => i % 2 === 0), beats.filter((_, i) => i % 2 === 1));
  const period = 60 / wanted;
  const grid = [];
  for (let beat = (tapped ?? firstBeat) % period; beat < duration; beat += period) grid.push(beat);
  return grid;
}

// When beats are heard, from time `from` until before time `to`. The song plays
// from `offset` at time `heard`; `loop` is {start, end} or null.
export function heardBeats(grid, { offset, heard, rate, loop }, from, to, duration) {
  const times = [];
  const loops = loop && offset < loop.end;
  let position = offset;
  let at = heard;
  if (loops && at + (loop.end - position) / rate < from) {
    // Leave out the passes that are over.
    const pass = (loop.end - loop.start) / rate;
    at += (loop.end - position) / rate;
    at += Math.floor((from - at) / pass) * pass;
    position = loop.start;
  }
  while (at < to) {
    const end = loops ? loop.end : duration;
    // A beat on the seam belongs to the start of the next pass.
    for (let i = firstFrom(grid, position - 0.001); i < grid.length && grid[i] < end - 0.001; i++) {
      const time = at + Math.max(0, grid[i] - position) / rate;
      if (time >= to) return times;
      // Loops that are not cut on the beat would click twice in quick succession.
      if (time >= from && !(time - times.at(-1) < 0.08)) times.push(time);
    }
    if (!loops) break;
    at += (end - position) / rate;
    position = loop.start;
  }
  return times;
}

// When to click before the music starts, so that the clicks run straight into
// the song's own beat. Times are in seconds of listening, relative to the
// moment the music starts; `wait` is how long before it the first click is.
export function countIn({ position, grid, count, rate }) {
  if (!count || grid.length < 2) return { clicks: [], wait: 0 };
  // Treat "just after a beat" as on it, or rounding would add a whole beat.
  const next = clamp(firstFrom(grid, position - 0.02), 1, grid.length - 1);
  const beat = grid[next] - grid[next - 1];
  const sinceBeat = (((position - grid[next]) % beat) + beat) % beat;
  const untilBeat = sinceBeat < 0.02 ? -sinceBeat : beat - sinceBeat;
  const clicks = [];
  for (let i = count; i >= 1; i--) clicks.push((untilBeat - i * beat) / rate);
  return { clicks, wait: Math.max(0, -clicks[0]) };
}

// How loud each track is, given mute, solo and volume (0 to 1).
// Tracks that are `off` are not on the page now, and count as if they didn't exist.
export function gains(tracks) {
  const anySolo = tracks.some((track) => track.solo && !track.off);
  // Squaring makes the slider feel even to the ear.
  return tracks.map((track) => (track.off || track.mute || (anySolo && !track.solo) ? 0 : track.volume ** 2));
}

// The tempo from the times (in seconds) of taps, and the time of a beat that
// fits all of them best. Returns null when there are too few.
export function tapTempo(times) {
  const recent = times.slice(-8);
  if (recent.length < 3) return null;
  const period = (recent.at(-1) - recent[0]) / (recent.length - 1);
  const beat = recent.reduce((sum, time, i) => sum + time - i * period, 0) / recent.length;
  return { bpm: clamp(Math.round(600 / period) / 10, 30, 300), beat: Math.max(0, beat) };
}

// The loudest sample in each of `count` equal parts, for drawing a waveform.
export function peaks(channel, count) {
  const result = new Float32Array(count);
  const size = channel.length / count;
  const step = Math.max(1, Math.floor(size / 200));
  for (let i = 0; i < count; i++) {
    let highest = 0;
    const end = Math.min(Math.floor((i + 1) * size), channel.length);
    for (let j = Math.floor(i * size); j < end; j += step) highest = Math.max(highest, Math.abs(channel[j]));
    result[i] = highest;
  }
  return result;
}

// A 16-bit stereo WAV file, as parts for a Blob.
export function wav(left, right, sampleRate) {
  const frames = left.length;
  const header = new DataView(new ArrayBuffer(44));
  const text = (offset, value) => [...value].forEach((c, i) => header.setUint8(offset + i, c.charCodeAt(0)));
  text(0, "RIFF");
  header.setUint32(4, 36 + frames * 4, true);
  text(8, "WAVEfmt ");
  header.setUint32(16, 16, true);
  header.setUint16(20, 1, true);
  header.setUint16(22, 2, true);
  header.setUint32(24, sampleRate, true);
  header.setUint32(28, sampleRate * 4, true);
  header.setUint16(32, 4, true);
  header.setUint16(34, 16, true);
  text(36, "data");
  header.setUint32(40, frames * 4, true);
  const parts = [header.buffer];
  const chunk = 1 << 18;
  for (let start = 0; start < frames; start += chunk) {
    const count = Math.min(chunk, frames - start);
    const data = new DataView(new ArrayBuffer(count * 4));
    for (let i = 0; i < count; i++) {
      data.setInt16(i * 4, clamp(left[start + i], -1, 1) * 32767, true);
      data.setInt16(i * 4 + 2, clamp(right[start + i], -1, 1) * 32767, true);
    }
    parts.push(data.buffer);
  }
  return parts;
}

// --- Recordings of the player

// Puts pieces {frame, samples} of a recording together, from frame `from` on.
export function joinPieces(pieces, from, length) {
  const joined = new Float32Array(length);
  for (const { frame, samples } of pieces) {
    const at = frame - from;
    if (at >= length || at + samples.length <= 0) continue;
    joined.set(samples.subarray(Math.max(0, -at), length - at), Math.max(0, at));
  }
  return joined;
}

// Makes a recording as loud as the band and half as large. `peak` is its highest
// sample before that.
export function levelTake(samples) {
  let peak = 0;
  for (const sample of samples) peak = Math.max(peak, Math.abs(sample));
  const gain = peak ? (0.8 / peak) * 32767 : 0;
  const levelled = new Int16Array(samples.length);
  for (let i = 0; i < samples.length; i++) levelled[i] = Math.round(samples[i] * gain);
  return { peak, samples: levelled };
}

// A short sound that is easy to find in a recording: a sweep from low to high.
export function chirp(sampleRate) {
  const length = Math.round(sampleRate * 0.04);
  return Float32Array.from({ length }, (_, i) => {
    const time = i / sampleRate;
    return 0.7 * Math.sin(Math.PI * (i / length)) ** 2 * Math.sin(2 * Math.PI * (800 * time + (4200 / 0.08) * time * time));
  });
}

// How many samples after `from` a sound starts in a recording, at most `reach`,
// and how much it is like the sound there, from 0 to 1.
export function findSound(recorded, sound, from, reach) {
  let energy = 0;
  for (const sample of sound) energy += sample * sample;
  let around = 0; // the energy of the recording below the sound
  for (let i = 0; i < sound.length; i++) around += (recorded[from + i] ?? 0) ** 2;
  let best = { delay: 0, likeness: 0 };
  for (let delay = 0; delay <= reach && from + delay + sound.length <= recorded.length; delay++) {
    let match = 0;
    for (let i = 0; i < sound.length; i++) match += recorded[from + delay + i] * sound[i];
    const likeness = around > 1e-9 ? Math.abs(match) / Math.sqrt(around * energy) : 0;
    if (likeness > best.likeness) best = { delay, likeness };
    around += (recorded[from + delay + sound.length] ?? 0) ** 2 - recorded[from + delay] ** 2;
  }
  return best;
}

// The delay that most of several sounds agree on, in samples, or null. `starts`
// are the places in the recording where they were played.
export function commonDelay(recorded, sound, starts, reach, tolerance) {
  const delays = starts.map((start) => findSound(recorded, sound, start, reach)).filter(({ likeness }) => likeness > 0.3).map(({ delay }) => delay).sort((a, b) => a - b);
  const middle = delays[delays.length >> 1];
  const close = delays.filter((delay) => Math.abs(delay - middle) <= tolerance);
  return close.length > starts.length / 2 ? middle : null;
}
