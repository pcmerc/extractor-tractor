// Pictures of how to play a chord.
import { h } from "./dom.js";
import { chordName, noteInChord, sameChord } from "./music.js";
import { barres, firstFret, intervals, keysOf, shapes, spoken } from "./shapes.js";

const FRETS = 4;
const [ACROSS, DOWN] = [14, 16]; // from string to string and from fret to fret

function svg(tag, props = {}, ...children) {
  const element = document.createElementNS("http://www.w3.org/2000/svg", tag);
  for (const [key, value] of Object.entries(props)) element.setAttribute(key, value);
  element.append(...children);
  return element;
}
const text = (x, y, content, name) => svg("text", { x, y, class: name }, String(content));

// The neck, with the strings from left to right as when it stands upright.
function neck(shape) {
  const first = firstFret(shape, FRETS);
  const count = shape.frets.length;
  const [left, top] = [18, 16];
  const right = left + (count - 1) * ACROSS;
  const x = (string) => left + string * ACROSS;
  const y = (fret) => top + (fret - first + 0.5) * DOWN;
  const picture = svg("svg", { viewBox: `0 0 ${right + 12} ${top + FRETS * DOWN + 4}`, "aria-hidden": "true" });
  for (let i = 0; i <= FRETS; i++) picture.append(svg("line", { x1: left - 0.5, x2: right + 0.5, y1: top + i * DOWN, y2: top + i * DOWN, class: !i && first === 1 ? "nut" : "wire" }));
  for (let i = 0; i < count; i++) picture.append(svg("line", { x1: x(i), x2: x(i), y1: top, y2: top + FRETS * DOWN, class: "wire" }));
  if (first > 1) picture.append(text(left - 7, y(first) + 3.5, first, "fret"));
  for (const { fret, from, to } of barres(shape)) picture.append(svg("line", { x1: x(from), x2: x(to), y1: y(fret), y2: y(fret), class: "barre" }));
  shape.frets.forEach((fret, i) => {
    if (fret === null) picture.append(text(x(i), top - 5, "×", "sign"));
    else if (!fret) picture.append(svg("circle", { cx: x(i), cy: top - 8, r: 3, class: "open" }));
    else picture.append(svg("circle", { cx: x(i), cy: y(fret), r: 5.6, class: "dot" }), text(x(i), y(fret) + 3.2, shape.fingers[i], "finger"));
  });
  return picture;
}

const white = [0, 2, 4, 5, 7, 9, 11];
// A keyboard from a C to a B or, for the widest chords, an E.
function keyboard(keys) {
  const last = Math.max(...keys) > 23 ? 28 : 23;
  const [width, high, low] = [10, 27, 44];
  const [whites, blacks] = [svg("g"), svg("g")];
  let place = 0;
  for (let key = 0; key <= last; key++) {
    const on = keys.includes(key);
    if (white.includes(key % 12)) whites.append(svg("rect", { x: 1 + width * place++, y: 1, width, height: low, class: on ? "white on" : "white" }));
    else blacks.append(svg("rect", { x: 1 + width * place - 3.2, y: 1, width: 6.4, height: high, class: on ? "black on" : "black" }));
  }
  return svg("svg", { viewBox: `0 0 ${width * place + 2} ${low + 2}`, class: "keyboard", "aria-hidden": "true" }, whites, blacks);
}

// One chord with its name, for an instrument from shapes.js, as {element, others}: how
// many other ways there are to play it. `way` counts through them.
export function diagram(instrument, key, chord, way = 0) {
  const [root, kind] = chordName(key, chord);
  const name = h("strong", {}, root, h("small", {}, kind));
  if (chord.kind === "none") return { element: h("figure", { class: "diagram" }, name), others: 0 };
  let picture;
  let words;
  let all = [];
  if (instrument === "piano") {
    picture = keyboard(keysOf(chord));
    words = intervals[chord.kind].map((interval) => noteInChord(key, chord, interval)).join(", ");
  } else {
    all = shapes(instrument, chord);
    const shape = all[way % all.length];
    picture = neck(shape);
    words = `${spoken(shape)}, from the ${instrument === "guitar" ? "low E" : "G"} string on`;
  }
  // The keys have no names on them.
  return { element: h("figure", { class: `diagram ${instrument}` }, name, picture, instrument === "piano" ? h("span", {}, words) : h("span", { class: "hidden" }, words)), others: Math.max(0, all.length - 1) };
}

// The chords of the song, each once, in the order in which they come.
export function differentChords(chords) {
  const found = [];
  for (const chord of chords) if (chord.kind !== "none" && !found.some((one) => sameChord(one, chord))) found.push(chord);
  return found;
}

// All chords of a song side by side. The one that is played now stands out and stays in
// view. A click shows another way to play a chord.
export function diagramStrip() {
  const element = h("div", { class: "diagrams", role: "group", "aria-label": "How to play the chords", tabindex: "0" });
  const ways = new Map(); // kept while the page is open
  let boxes = [];
  let current = null;

  function draw(instrument, key, chords) {
    current = null;
    boxes = differentChords(chords).map((chord) => {
      const id = `${instrument} ${chord.root} ${chord.kind}`;
      const button = h("button", { onmousedown: (event) => event.preventDefault(), onclick: () => (ways.set(id, (ways.get(id) ?? 0) + 1), fill()) });
      function fill() {
        const { element: picture, others } = diagram(instrument, key, chord, ways.get(id));
        button.replaceChildren(picture);
        button.disabled = !others;
        button.title = others ? "Another way to play it" : "";
      }
      fill();
      return { chord, button };
    });
    element.replaceChildren(...boxes.map((box) => box.button));
  }
  function show(chord) {
    const box = chord && boxes.find((one) => sameChord(one.chord, chord));
    if (box === current) return;
    current?.button.classList.remove("now");
    current = box;
    if (!box) return;
    box.button.classList.add("now");
    const { offsetLeft: left, offsetWidth: width } = box.button;
    if (left < element.scrollLeft || left + width > element.scrollLeft + element.clientWidth) element.scrollTo({ left: left - element.clientWidth / 4 });
  }
  return { element, draw, show };
}
