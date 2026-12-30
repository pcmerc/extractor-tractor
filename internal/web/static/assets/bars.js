// Where bars begin, and what is played in each. Pure functions, tested in internal/web/jstest.
// `grid` is what beatGrid returns: the times of all beats. Bars are given by their lines,
// the indexes of the beats that they start on.
import { beatPlace } from "./loops.js";
import { clamp, firstFrom } from "./math.js";
import { chordAt, sameChord } from "./music.js";

export const counts = [2, 3, 4, 5, 6, 7, 8]; // beats in a bar that can be chosen
export const MOST_ONES = 50; // corrections in one song

// The beat closest to a time.
export function nearestBeat(grid, time) {
  const next = clamp(firstFrom(grid, time), 1, grid.length - 1);
  return time - grid[next - 1] < grid[next] - time ? next - 1 : next;
}

// The lines of all bars. `estimate` is {beats, starts}: how many beats most bars have, and
// on which of the song's own `beats` bars start. The user can correct that: `count` is the
// number of beats they chose, or 0, and `ones` are the times at which they said that a bar
// starts. From each of them on, bars are counted anew. What comes before the first one
// stays as it was estimated, or is counted backwards if the correction is for the `whole` song.
export function barLines(grid, { beats = [], estimate, count = 0, ones = [], whole = true }) {
  if (grid.length < 2) return [];
  const known = Boolean(estimate?.starts.length);
  const size = count || (known ? estimate.beats : 4);
  // The estimate is only good for the song's own beats, and not when they were halved or doubled.
  const usable = known && size === estimate.beats && grid.length === beats.length && grid[0] === beats[0];
  const fixed = [...new Set(ones.map((time) => nearestBeat(grid, time)))].sort((a, b) => a - b);
  if (!fixed.length) {
    if (usable) return estimate.starts;
    if (!known) return [];
    fixed.push(nearestBeat(grid, beats[estimate.starts[0]]));
  }
  const lines = [];
  if (usable && !whole) lines.push(...estimate.starts.filter((start) => start < fixed[0]));
  else for (let line = fixed[0] % size; line < fixed[0]; line += size) lines.push(line);
  fixed.forEach((from, i) => {
    for (let line = from; line < (fixed[i + 1] ?? grid.length); line += size) lines.push(line);
  });
  return lines;
}

// The corrections after the user said that a bar starts at `time`, for the whole song or
// only from there on.
export function correctBars({ count, ones, whole }, grid, time, all) {
  const one = grid[nearestBeat(grid, time)];
  if (all) return { count, ones: [one], whole: true };
  const others = ones.filter((other) => nearestBeat(grid, other) !== nearestBeat(grid, one));
  return { count, ones: [...others, one].sort((a, b) => a - b).slice(0, MOST_ONES), whole: whole && others.length > 0 };
}

// Where a time is: {bar, beat, beats}, all counted from 1, except for bar 0, which is what
// comes before the first line. Null when there are no bars.
export function placeInBar(grid, lines, time) {
  if (!lines.length) return null;
  const beat = firstFrom(grid, time + 1e-6) - 1;
  const bar = firstFrom(lines, beat + 1); // how many lines there are up to this beat
  if (!bar) return { bar, beat: Math.max(1, beat + 1), beats: lines[0] };
  return { bar, beat: beat - lines[bar - 1] + 1, beats: (lines[bar] ?? Math.max(beat + 1, lines[bar - 1] + usualSize(lines))) - lines[bar - 1] };
}

// The number that is there most often, or 4: how many beats most bars have.
export const most = (sizes) => sizes.reduce((best, size) => (sizes.filter((one) => one === size).length > sizes.filter((one) => one === best).length ? size : best), sizes[0] ?? 4);
const usualSize = (lines) => most(lines.slice(1).map((line, i) => line - lines[i]));

// The times at which bars start.
export const barTimes = (grid, lines) => lines.map((line) => grid[line]);

const NEAR = 0.3; // of a beat: chords that start this close to one, start on it

// The song as a chord chart: {number, start, end, beats, chords, section}. `chords` are
// {beat, chord}: the chord at the start of the bar and all that follow in it, with the
// beat they start on, from 0, in halves. What comes before the first line is bar 0, if it
// lasts for a beat at least. `section` is the name of the section that starts there.
export function chart({ grid, lines, chords, sections = [], seconds }) {
  if (!lines.length) return [];
  const beatOf = (time) => {
    const exact = beatPlace(grid, time);
    return Math.abs(exact - Math.round(exact)) <= NEAR ? Math.round(exact) : Math.floor(exact) + 0.5;
  };
  const starts = chords.map((chord) => beatOf(chord.start));
  const edges = [...(lines[0] > 0 ? [0] : []), ...lines];
  const bars = edges.map((from, i) => {
    const to = edges[i + 1] ?? grid.length;
    const inside = chords.flatMap((chord, j) => (starts[j] > from && starts[j] < to ? [{ beat: starts[j] - from, chord }] : []));
    const first = starts.findLastIndex((start) => start <= from);
    // Two that were moved to the same beat: the second one is heard.
    const heard = [...(first >= 0 ? [{ beat: 0, chord: chords[first] }] : []), ...inside].filter((one, j, all) => all[j + 1]?.beat !== one.beat);
    return {
      number: i + (lines[0] > 0 ? 0 : 1), start: from ? grid[from] : 0, end: edges[i + 1] === undefined ? seconds : grid[to], beats: to - from,
      chords: heard.filter((one, j) => !j || !sameChord(one.chord, heard[j - 1].chord)),
    };
  });
  for (const section of sections) {
    // Sections start on a line, or close to one.
    const bar = bars.reduce((best, one) => (Math.abs(one.start - section.start) < Math.abs(best.start - section.start) ? one : best));
    bar.section ??= section.name;
  }
  return bars;
}

// Bars in rows, as on paper: a section starts a new row.
export function rows(bars, width = 4) {
  const found = [];
  for (const bar of bars) {
    const last = found.at(-1);
    if (!last || last.length >= width || bar.section || (last[0].number === 0)) found.push([bar]);
    else last.push(bar);
  }
  return found;
}

// What comes after `position`: the next chord and in how many beats, or null.
export function nextChord(grid, chords, position, seconds) {
  const now = chordAt(chords, position + 0.02);
  const next = chords[now + 1];
  if (!next || next.start >= seconds) return null;
  const beats = grid.length > 1 ? grid.filter((beat) => beat > position && beat < next.start + 0.05).length : 0;
  return { chord: next, beats };
}
