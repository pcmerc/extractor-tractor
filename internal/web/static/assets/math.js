// Pure functions behind the player. Tested in internal/web/jstest.

export const clamp = (value, low, high) => Math.min(Math.max(value, low), high);

export function clock(seconds) {
  const whole = Math.max(0, Math.floor(seconds + 1e-6));
  return `${Math.floor(whole / 60)}:${String(whole % 60).padStart(2, "0")}`;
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

// Playing a recording at another speed changes its pitch as well. This is the
// shift that undoes that and then applies the key change.
export const pitchCorrection = (rate, semitones) => semitones - 12 * Math.log2(rate);

// When to click before the music starts, so that the clicks run straight into
// the song's own beat. Times are in seconds of listening, relative to the
// moment the music starts; `wait` is how long before it the first click is.
export function countIn({ position, bpm, firstBeat, beats, rate }) {
  if (!beats || !bpm) return { clicks: [], wait: 0 };
  const beat = 60 / bpm;
  const sinceBeat = (((position - firstBeat) % beat) + beat) % beat;
  // Treat "just after a beat" as on it, or rounding would add a whole beat.
  const untilBeat = sinceBeat < 0.02 ? -sinceBeat : beat - sinceBeat;
  const clicks = [];
  for (let i = beats; i >= 1; i--) clicks.push((untilBeat - i * beat) / rate);
  return { clicks, wait: Math.max(0, -clicks[0]) };
}

// How loud each track is, given mute, solo and volume (0 to 1).
export function gains(tracks) {
  const anySolo = tracks.some((track) => track.solo);
  // Squaring makes the slider feel even to the ear.
  return tracks.map((track) => (track.mute || (anySolo && !track.solo) ? 0 : track.volume ** 2));
}

// Tempo from the times (in seconds) of taps, or 0 when there are too few.
export function tapTempo(times) {
  const recent = times.slice(-8);
  if (recent.length < 3) return 0;
  const average = (recent.at(-1) - recent[0]) / (recent.length - 1);
  return clamp(Math.round((60 / average) * 10) / 10, 30, 300);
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
