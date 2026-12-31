// Stage mode: what matters while playing, large enough for a music stand.
import { nextChord, placeInBar, rows } from "./bars.js";
import { barContent, barsInRow } from "./chart.js";
import { diagram } from "./diagrams.js";
import { h } from "./dom.js";
import { sectionFrom } from "./loops.js";
import { clock } from "./math.js";
import { chordAt, chordName, up } from "./music.js";

// Whoever goes to the next song of a setlist stays in stage mode.
let stays = false;
export const stay = () => (stays = true);
export const willStay = () => stays;
export function stayed() {
  const result = stays;
  stays = false;
  return result;
}

const count = (number, one) => `${number} ${one}${number === 1 ? "" : "s"}`;

// Shows the song of the page. `now` returns what the page knows: {grid, lines, bars,
// chords, sections, semitones, diagrams, playing, counting, rate}. `toggle` plays or
// pauses, and `closed` is called when the user leaves.
export function stageView(job, { now, toggle, closed }) {
  const section = h("strong", {});
  const next = h("span", {});
  const chord = h("div", { class: "big" });
  const after = h("div", { class: "after" });
  const dots = h("div", { class: "dots" });
  const chart = h("div", { class: "chart" });
  const time = h("output", {});
  const play = h("button", { class: "play", onclick: toggle });
  const leave = h("button", { "aria-label": "Leave stage mode", onclick: () => close() }, "×");
  // What changes with every beat would be too much to have read out.
  const element = h("section", { class: "stage", role: "dialog", "aria-modal": "true", "aria-label": `Stage mode: ${job.title}` },
    h("header", {}, h("div", {}, section, next), leave),
    h("div", { class: "chords-now" }, chord, after), dots, chart,
    h("footer", {}, play, time, h("span", { class: "short-title" }, job.title)));
  let open = false;
  let shown = {};
  let back = null;

  // Only what differs from what is on the page is drawn again.
  function put(name, value, draw) {
    if (shown[name] === value) return;
    shown[name] = value;
    draw();
  }
  const nameOf = (one, by) => {
    const [root, kind] = chordName(up(job.key, by), up(one, by));
    return [root, h("small", {}, kind)];
  };
  const pictured = (one, { semitones, diagrams }) => (diagrams && one.kind !== "none" ? diagram(diagrams, up(job.key, semitones), up(one, semitones)).element : h("div", { class: "name" }, ...nameOf(one, semitones)));

  function draw(position) {
    if (!open) return;
    const it = now();
    const { grid, lines, bars, chords, sections } = it;
    const place = placeInBar(grid, lines, position + 0.02);
    const looks = `${it.semitones} ${it.diagrams}`;

    const here = sections.findLast((one) => one.start <= position + 0.1 && one.end > position + 0.1);
    const coming = sectionFrom(sections, position + 0.1, 1);
    const left = coming && place ? bars.filter((bar) => bar.start > position && bar.start < coming.start + 0.1).length : 0;
    put("section", here?.name ?? "", () => (section.textContent = here?.name ?? ""));
    const text = coming ? `then ${coming.name}${left ? ` in ${count(left, "bar")}` : ` at ${clock(coming.start)}`}` : sections.length ? "then the end" : "";
    put("next", text, () => (next.textContent = text));

    const index = chordAt(chords, position + 0.02);
    put("chord", `${index} ${chords[index]?.root} ${chords[index]?.kind} ${looks}`, () => {
      chord.replaceChildren(...(chords[index] ? [pictured(chords[index], it)] : []));
    });
    const following = nextChord(grid, chords, position, job.seconds);
    put("after", following ? `${following.chord.start} ${following.chord.root} ${following.chord.kind} ${looks}` : "", () => {
      after.replaceChildren(...(following ? [h("span", { class: "in" }), pictured(following.chord, it)] : []));
      delete shown.in;
    });
    if (following) put("in", following.beats, () => (after.firstChild.textContent = following.beats ? `in ${count(following.beats, "beat")}` : "next"));

    const beats = place ? `${place.bar} ${place.beat} ${place.beats}` : "";
    put("dots", beats, () => {
      dots.replaceChildren(...(place ? [h("span", {}, place.bar ? `Bar ${place.bar}` : ""), ...Array.from({ length: Math.min(place.beats, 12) }, (_, i) => h("i", { class: i + 1 === place.beat ? "on" : "" }))] : []));
    });

    // The row that is played and what comes after it.
    const width = barsInRow();
    const bar = bars.findLastIndex((one) => one.start <= position + 0.02);
    put("chart", `${bar} ${looks} ${bars.length} ${width}`, () => {
      const lined = rows(bars, width);
      const row = Math.max(0, lined.findIndex((one) => one.includes(bars[bar])));
      chart.replaceChildren(...(job.key ? lined.slice(row, row + (width < 4 ? 3 : 2)) : []).map((one) => h("div", { class: "chart-row", vars: { "--bars": width } },
        ...one.map((each) => h("div", { class: each === bars[bar] ? "now" : "" }, ...barContent(each, bars[bars.indexOf(each) - 1], job.key, it.semitones))))));
    });

    put("time", `${clock(position)} ${it.rate}`, () => (time.textContent = `${clock(position)} / ${clock(job.seconds)}${it.rate === 1 ? "" : `, ${Math.round(it.rate * 100)}%`}`));
    put("play", `${it.playing} ${it.counting}`, () => {
      play.classList.toggle("on", it.playing);
      play.setAttribute("aria-label", it.playing ? "Pause" : "Play");
      play.dataset.count = it.counting || "";
    });
  }

  const others = () => [...document.body.children].filter((one) => one !== element && one.id !== "notice" && one.localName !== "dialog");
  // Phones that can't show a page in full screen still fill theirs with it.
  const isFull = () => Boolean(document.fullscreenElement);
  let wasFull = false;
  function onFull() {
    if (wasFull && !isFull()) return close();
    wasFull = isFull();
  }
  function onKey(event) {
    if (event.key !== "Escape" || document.querySelector("dialog[open]")) return;
    event.preventDefault();
    close();
  }

  function show() {
    if (open) return;
    open = true;
    shown = {};
    back = document.activeElement;
    document.body.append(element);
    for (const one of others()) one.inert = true;
    document.documentElement.classList.add("staged");
    document.addEventListener("fullscreenchange", onFull);
    document.addEventListener("keydown", onKey);
    wasFull = isFull();
    if (!wasFull) document.documentElement.requestFullscreen?.({ navigationUI: "hide" }).catch((error) => console.warn("no full screen:", error.message));
    play.focus();
  }
  // `keep` leaves the full screen to the next song.
  function close(keep = false) {
    if (!open) return;
    open = false;
    document.removeEventListener("fullscreenchange", onFull);
    document.removeEventListener("keydown", onKey);
    for (const one of others()) one.inert = false;
    document.documentElement.classList.remove("staged");
    element.remove();
    if (isFull() && !keep) document.exitFullscreen().catch(() => {});
    if (!keep) back?.focus?.();
    closed();
  }
  return {
    show, close, draw,
    get open() {
      return open;
    },
  };
}
