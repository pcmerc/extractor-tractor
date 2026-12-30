// The chords of a song, scrolling past a line that marks now.
import { h } from "./dom.js";
import { clock } from "./math.js";
import { beatsWithin, chordAt, chordName, up } from "./music.js";

const SECOND = 5; // rem

// Shows job.chords in job.key. `pick` is called with the number of a chord that
// was clicked.
export function chordStrip(job, pick) {
  const line = h("div", { class: "line" });
  const marks = h("div", { class: "marks", "aria-hidden": "true" });
  let boxes = [];
  let semitones = 0;
  let grid = [];
  let loop = null;
  let picked = -1;
  let current = -1;

  // Names the chords after a key change, and for the instrument.
  function drawNames() {
    for (const { chord, element } of boxes) {
      const [root, kind] = chordName(up(job.key, semitones), up(chord, semitones));
      element.replaceChildren(root, h("small", {}, kind));
      element.setAttribute("aria-label", `${chord.kind === "none" ? "No chord" : root + kind} at ${clock(chord.start)}`);
    }
  }
  function drawBeats() {
    for (const { chord, end, element } of boxes) {
      const beats = beatsWithin(grid, chord.start, end);
      element.style.setProperty("--first", `${(beats?.first ?? 0) * SECOND}rem`);
      element.style.setProperty("--beat", `${(beats?.period ?? end - chord.start) * SECOND}rem`);
    }
  }
  // Show which chords are left out while a loop repeats.
  function drawLoop() {
    for (const { chord, end, element } of boxes) element.classList.toggle("outside", Boolean(loop) && (end <= loop.start + 0.05 || chord.start >= loop.end - 0.05));
  }
  const drawPicked = () => boxes.forEach(({ element }, i) => element.classList.toggle("picked", i === picked));

  function update() {
    boxes = job.chords.map((chord, i) => {
      const end = job.chords[i + 1]?.start ?? job.seconds;
      // Tab would need a hundred steps to get past them; the position slider does
      // the same for the keyboard. Not taking the focus keeps Space for playing.
      const element = h("button", { tabindex: "-1", onclick: () => pick(i), onmousedown: (event) => event.preventDefault() });
      element.style.left = `${chord.start * SECOND}rem`;
      element.style.width = `${(end - chord.start) * SECOND}rem`;
      return { chord, end, element };
    });
    line.replaceChildren(...boxes.map((box) => box.element), marks);
    current = -1;
    drawNames();
    drawBeats();
    drawLoop();
    drawPicked();
  }
  update();

  return {
    element: h("div", { class: "chords", role: "group", "aria-label": "Chords" }, line),
    update, // after job.key or job.chords changed
    transpose: (by) => ((semitones = by), drawNames()),
    beats: (beats) => ((grid = beats), drawBeats()),
    // Numbers the bars, given the times at which they start.
    bars: (times) => marks.replaceChildren(...times.map((time, i) => {
      const mark = h("small", {}, String(i + 1));
      mark.style.left = `${time * SECOND}rem`;
      return mark;
    })),
    loop: (span) => ((loop = span), drawLoop()),
    pick: (index) => ((picked = index), drawPicked()),
    draw(position) {
      line.style.transform = `translateX(${-position * SECOND}rem)`;
      const now = chordAt(job.chords, position + 0.02);
      if (now === current) return;
      boxes[current]?.element.classList.remove("now");
      boxes[now]?.element.classList.add("now");
      current = now;
    },
  };
}
