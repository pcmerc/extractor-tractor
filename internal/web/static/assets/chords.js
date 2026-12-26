// The chords of a song, scrolling past a line that marks now.
import { h } from "./dom.js";
import { clock } from "./math.js";
import { beatsWithin, chordAt, chordName, up } from "./music.js";

const SECOND = 5; // rem

// `go` is called with a time when a chord is clicked.
export function chordStrip({ chords, key, seconds }, go) {
  const boxes = chords.map((chord, i) => {
    const end = chords[i + 1]?.start ?? seconds;
    // Tab would need a hundred steps to get past them; the position slider does
    // the same for the keyboard. Not taking the focus keeps Space for playing.
    const element = h("button", { tabindex: "-1", onclick: () => go(chord.start), onmousedown: (event) => event.preventDefault() });
    element.style.left = `${chord.start * SECOND}rem`;
    element.style.width = `${(end - chord.start) * SECOND}rem`;
    return { chord, end, element };
  });
  const line = h("div", { class: "line" }, ...boxes.map((box) => box.element));
  let current = -1;
  return {
    element: h("div", { class: "chords", role: "group", "aria-label": "Chords" }, line),
    // Name the chords as they sound after a key change.
    transpose(semitones) {
      for (const { chord, element } of boxes) {
        const [root, kind] = chordName(up(key, semitones), up(chord, semitones));
        element.replaceChildren(root, h("small", {}, kind));
        element.setAttribute("aria-label", `${chord.kind === "none" ? "No chord" : root + kind} at ${clock(chord.start)}`);
      }
    },
    beats(grid) {
      for (const { chord, end, element } of boxes) {
        const beats = beatsWithin(grid, chord.start, end);
        element.style.setProperty("--first", `${(beats?.first ?? 0) * SECOND}rem`);
        element.style.setProperty("--beat", `${(beats?.period ?? end - chord.start) * SECOND}rem`);
      }
    },
    // Show which chords are left out while a loop repeats.
    loop(loop) {
      for (const { chord, end, element } of boxes) element.classList.toggle("outside", Boolean(loop) && (end <= loop.start + 0.05 || chord.start >= loop.end - 0.05));
    },
    draw(position) {
      line.style.transform = `translateX(${-position * SECOND}rem)`;
      const now = chordAt(chords, position + 0.02);
      if (now === current) return;
      boxes[current]?.element.classList.remove("now");
      boxes[now]?.element.classList.add("now");
      current = now;
    },
  };
}
