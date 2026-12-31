// The chords of a song bar by bar, to follow on the page or to print.
import { most, rows } from "./bars.js";
import { diagram, differentChords } from "./diagrams.js";
import { h } from "./dom.js";
import { chordName, keyName, up } from "./music.js";

// What is in a bar: the chords, with more room for those that last longer. A chord that
// only goes on from the bar before it is `held`.
export function barContent(bar, before, key, semitones) {
  const last = before?.chords.at(-1)?.chord;
  return bar.chords.map(({ beat, chord }, i) => {
    const [root, kind] = chordName(up(key, semitones), up(chord, semitones));
    const element = h("span", { class: chord === last ? "chord held" : "chord" }, root, h("small", {}, kind));
    element.style.flexGrow = String((bar.chords[i + 1]?.beat ?? bar.beats) - beat);
    return element;
  });
}
const inWords = (bar) => bar.chords.map(({ chord }) => chord).map((chord) => (chord.kind === "none" ? "no chord" : chordName({ root: 0, minor: false }, chord).join(""))).join(", ");

// The bars as rows of elements; `make` turns a bar into one, given its content.
function drawRows(bars, width, key, semitones, make) {
  const usual = most(bars.filter((bar) => bar.number).map((bar) => bar.beats));
  let i = 0;
  return rows(bars, width).map((row) => h("div", { class: "chart-row", vars: { "--bars": width } },
    row[0].section && h("h3", {}, row[0].section),
    ...row.map((bar) => {
      const content = barContent(bar, bars[i - 1], key, semitones);
      // Bars that are longer or shorter than the others say so.
      if (bar.beats !== usual && bar.number && i < bars.length - 1) content.unshift(h("small", { class: "size" }, String(bar.beats)));
      return make(bar, content, i++, bar === row[0]);
    })));
}

const narrow = matchMedia("(max-width: 40rem)");
export const barsInRow = () => (narrow.matches ? 2 : 4);

// `go` is called with the time of a bar that was clicked.
export function chartPanel(job, { go, print }) {
  const body = h("div", { class: "chart", role: "group", "aria-label": "Chord chart" });
  const none = h("p", { class: "loop-text" }, "Play the song and press “Beat 1” when you hear one. Then the chart knows where the bars are.");
  const element = h("div", { class: "chart-panel", hidden: true }, none, body, h("div", { class: "row" }, h("button", { onclick: print }, "Print…")));
  let bars = [];
  let boxes = [];
  let current = -1;
  let width = 0;
  let by = 0;
  return {
    element,
    get open() {
      return !element.hidden;
    },
    show: (on) => (element.hidden = !on),
    draw(latest, semitones) {
      bars = latest;
      by = semitones;
      width = barsInRow();
      current = -1;
      boxes = [];
      body.replaceChildren(...drawRows(bars, width, job.key, semitones, (bar, content, i) => {
        const box = h("button", { tabindex: i ? "-1" : "0", onclick: () => go(bar.start), onmousedown: (event) => event.preventDefault(),
          "aria-label": `${bar.number ? `Bar ${bar.number}` : "Before bar 1"}: ${inWords({ chords: bar.chords.map((one) => ({ chord: up(one.chord, semitones) })) })}` },
          h("small", { class: "number" }, bar.number ? String(bar.number) : ""), ...content);
        boxes.push(box);
        return box;
      }));
      none.hidden = body.nextSibling.hidden = false;
      none.hidden = bars.length > 0;
      body.hidden = body.nextSibling.hidden = !bars.length;
    },
    // Phones have room for two bars next to each other. They can be turned around.
    fit() {
      if (width !== barsInRow()) this.draw(bars, by);
    },
    // Shows which bar is played, and keeps it in view.
    at(position, follow) {
      if (element.hidden) return;
      const now = bars.findLastIndex((bar) => bar.start <= position + 0.02);
      if (now === current) return;
      boxes[current]?.classList.remove("now");
      boxes[now]?.classList.add("now");
      current = now;
      const box = boxes[now];
      if (!box || !follow) return;
      const top = box.offsetTop - body.offsetTop;
      if (top < body.scrollTop || top + box.offsetHeight > body.scrollTop + body.clientHeight) body.scrollTo({ top: top - body.clientHeight / 4 });
    },
  };
}

// Prints the chart, with diagrams of its chords if the user wants them. Only the sheet is
// printed; on the screen it can't be seen. It stays until the user leaves the song, because
// some browsers go on before they have read it.
export function printChart(job, { bars, semitones, instrument, facts }) {
  removeSheet();
  const key = up(job.key, semitones);
  const chords = differentChords(job.chords).map((chord) => up(chord, semitones));
  const sheet = h("section", { class: "sheet" },
    h("h1", {}, job.title), h("p", {}, [`Key: ${keyName(key)}`, ...facts].join(" · ")),
    instrument && h("div", { class: "diagrams" }, ...chords.map((chord) => diagram(instrument, key, chord).element)),
    h("div", { class: "chart" }, ...drawRows(bars, 4, job.key, semitones, (bar, content, i, first) => h("div", {}, first && bar.number > 0 && h("small", { class: "number" }, String(bar.number)), ...content))),
    h("p", {}, job.corrected ? "Estimated from the recording and corrected by hand." : "Estimated from the recording. Check it by ear."));
  document.body.append(sheet);
  window.print();
}
export const removeSheet = () => document.querySelector(".sheet")?.remove();
