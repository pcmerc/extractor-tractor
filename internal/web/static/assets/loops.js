// Where loops start and end on the beat. Pure functions, tested in internal/web/jstest.
// `grid` is what beatGrid returns: the times of all beats, which follow the band.
import { clamp, firstFrom } from "./math.js";

// Loops start and end this many seconds before the beat. The beats are where the drums
// are to within some milliseconds, and a loop must not cut into the start of a note.
// Moving both ends keeps the loop as long as it was.
export const EARLY = 0.01;
export const SHORTEST = 0.25; // seconds

// The place of a time among the beats: 2.5 is halfway from the third to the fourth.
// Before the first and after the last beat they go on at the same distance.
export function beatPlace(grid, time) {
  const next = clamp(firstFrom(grid, time), 1, grid.length - 1);
  return next - 1 + (time - grid[next - 1]) / (grid[next] - grid[next - 1]);
}

// The time of a place among the beats.
export function beatTime(grid, place) {
  const before = clamp(Math.floor(place), 0, grid.length - 2);
  return grid[before] + (place - before) * (grid[before + 1] - grid[before]);
}

export const hasBeats = (grid) => grid.length > 1;

const edge = (grid, place, duration) => clamp(beatTime(grid, place) - EARLY, 0, duration);
const placeOf = (grid, time) => beatPlace(grid, time + EARLY);

// The time closest to `time` at which a loop can start or end: a beat, or the start or
// the end of the song.
export function snapTime(grid, time, duration) {
  if (!hasBeats(grid)) return time;
  return [0, duration, edge(grid, Math.round(placeOf(grid, time)), duration)].reduce((best, one) => (Math.abs(one - time) <= Math.abs(best - time) ? one : best));
}

// Puts both ends of a loop on the beat, and makes it a beat long at least.
export function snapLoop(grid, { start, end }, duration) {
  if (!hasBeats(grid)) return { start, end };
  const from = snapTime(grid, start, duration);
  let to = snapTime(grid, end, duration);
  const first = Math.round(placeOf(grid, from));
  for (let beats = 1; to - from < SHORTEST && to < duration; beats++) to = edge(grid, first + beats, duration);
  if (to - from >= SHORTEST) return { start: from, end: to };
  // There is no beat left at the end of the song.
  let earlier = from;
  for (let beats = 1; to - earlier < SHORTEST && earlier > 0; beats++) earlier = edge(grid, first - beats, duration);
  return { start: earlier, end: to };
}

// The loop with its ends moved by so many beats, or null when that isn't possible.
// `exact` keeps ends that are between two beats there.
function shifted(grid, loop, start, end, duration, exact) {
  if (!hasBeats(grid)) return null;
  const move = (time, beats) => {
    if (!beats) return time;
    const place = placeOf(grid, time) + beats;
    return beatTime(grid, exact ? place : Math.round(place)) - EARLY;
  };
  const moved = { start: move(loop.start, start), end: move(loop.end, end) };
  // A little over is only the rounding, or the 10 ms from above.
  if (moved.start < -0.05 || moved.end > duration + 0.05) return null;
  moved.start = Math.max(0, moved.start);
  moved.end = Math.min(duration, moved.end);
  return moved.end - moved.start >= SHORTEST ? moved : null;
}

export const moveLoop = (grid, loop, beats, duration, exact) => shifted(grid, loop, beats, beats, duration, exact);
export const stretchLoop = (grid, loop, beats, duration, exact) => shifted(grid, loop, 0, beats, duration, exact);

// How many beats a loop has, or null when it doesn't have a whole number of them.
export function loopBeats(grid, { start, end }) {
  if (!hasBeats(grid)) return null;
  const beats = placeOf(grid, end) - placeOf(grid, start);
  return Math.round(beats) > 0 && Math.abs(beats - Math.round(beats)) < 0.1 ? Math.round(beats) : null;
}

// The section to go to from `position`, forwards or backwards, or undefined. Shortly
// after the start of a section, backwards means the one before it.
export function sectionFrom(sections, position, direction) {
  const starts = [...sections].sort((a, b) => a.start - b.start);
  return direction > 0 ? starts.find((one) => one.start > position + 0.1) : starts.findLast((one) => one.start < position - 0.1);
}
