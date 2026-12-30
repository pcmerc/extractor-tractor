// The practice page of one song.
import { Player } from "./audio.js";
import { Awake } from "./awake.js";
import { barLines, barTimes, chart, correctBars, counts, MOST_ONES, placeInBar } from "./bars.js";
import { chartPanel, printChart, removeSheet } from "./chart.js";
import { chordEditor } from "./chord-editor.js";
import { chordStrip } from "./chords.js";
import { coachPanel } from "./coach.js";
import { diagramStrip } from "./diagrams.js";
import { api, askDialog, h, notify, saveFile } from "./dom.js";
import { canKeep, keepLabel, lifetime, toggleKeep } from "./keep.js";
import { EARLY, hasBeats, loopBeats, moveLoop, sectionFrom, SHORTEST, snapLoop, stretchLoop } from "./loops.js";
import { beatGrid, clamp, clock, fineClock, OUT_OF_TUNE, peaks, tapTempo, tuningText, wav } from "./math.js";
import { Memory, recall, remember, rememberInstrument, usualInstrument } from "./memory.js";
import { capos, chordAt, easiestCapo, isInstrument, keyName, nameSections, up, written } from "./music.js";
import { Pedal } from "./pedal.js";
import { reportDialog } from "./report.js";
import { editSong } from "./setlists.js";
import { instruments } from "./shapes.js";
import { shareDialog } from "./share.js";
import { isOff, leadDialog, offered, splitNote, splitOf, splits, stageText } from "./split.js";
import { stageView, stay, stayed, willStay } from "./stage.js";
import { takePanel } from "./take-panel.js";
import { updatePanel } from "./update.js";

const FAINT = -35; // quieter than this against the mix: probably not in the song
const BINS = 700;

const names = { vocals: "Vocals", drums: "Drums", bass: "Bass", guitar: "Guitar", piano: "Piano", other: "Everything else", you: "You",
  "guitar-middle": "Guitar, middle", "guitar-sides": "Guitar, sides", "guitar-lead": "Lead guitar", "guitar-rhythm": "Rhythm guitar" };

const loopSteps = [1, 2, 3, 4, 6, 8, 16]; // beats
const barSteps = [1, 2, 4, 8]; // bars
const percent = (rate) => `${Math.round(rate * 100)}%`;
const number = (value, low, high, fallback) => (Number.isFinite(value) ? clamp(value, low, high) : fallback);

// `base` is the API address of the song: the user's own, or behind a link.
// It may have been opened from a `setlist`, whose `bar` leads to the next song. `reopen`
// opens the page again, with what is new about the song.
// Admins open a reported song in the same player: they come `from` their own page, with
// a `note` about its owner and the reports at the `top`, and can't download it.
export async function songPage(base, session, { own, setlist, bar, reopen, from, note, top }) {
  const job = await api("GET", base);
  if (job.state !== "done") throw new Error("It's still being separated. Try again when it's done.");
  const memory = new Memory(job, base, own);
  const saved = memory.player;
  const guitar = job.stems.find((stem) => stem.name === "guitar");
  const hasGuitar = guitar && job.unsplit !== "absent" && guitar.level_db >= FAINT;
  // Its parts have a place on the page even before there are any.
  const parts = hasGuitar ? Object.values(splits).flat().map((name) => ({ name, level_db: 0 })) : [];
  const exists = ({ name }) => job.stems.some((one) => one.name === name) || Boolean(job.parts?.some((one) => one.name === name));
  const split = offered(job.parts ?? []).includes(saved.split) ? saved.split : "";
  // Behind a link, bars are where the owner of the song put them, until the visitor does.
  const corrected = [saved.bars, job.corrected_bars].find((one) => one?.count || one?.ones?.length) ?? {};
  const state = {
    split,
    tracks: [...job.stems, ...parts].map((stem) => {
      const old = saved.tracks?.find((track) => track.name === stem.name);
      return { name: stem.name, off: isOff(stem.name, split), faint: stem.level_db < FAINT, mute: old?.mute === true, solo: old?.solo === true, volume: number(old?.volume, 0, 1, 1) };
    }),
    rate: number(saved.rate, 0.5, 1.5, 1),
    semitones: Math.round(number(saved.semitones, -12, 12, 0)),
    cents: Math.round(number(saved.cents, -50, 50, 0)), // to correct the tuning
    get shift() {
      return this.semitones + this.cents / 100;
    },
    loop: saved.loop?.start >= 0 && saved.loop?.end > saved.loop.start && saved.loop.end <= job.seconds ? saved.loop : null,
    loopOn: saved.loopOn === true && saved.loop != null,
    // Where loops start and end: on a "bar", on a "beat" or anywhere, "free".
    snap: saved.free === true ? "free" : saved.onBar === true ? "bar" : "beat",
    loopStep: loopSteps.includes(saved.loopStep) ? saved.loopStep : 4,
    loopBars: barSteps.includes(saved.loopBars) ? saved.loopBars : 1,
    beats: number(saved.beats, 0, 8, 0),
    bpm: number(saved.bpm, 30, 300, job.bpm || 0),
    tapped: number(saved.tapped, 0, job.seconds, null),
    grid: [],
    // How the user corrected the bars. See barLines.
    bars: {
      count: counts.includes(corrected.count) ? corrected.count : 0,
      ones: Array.isArray(corrected.ones) ? corrected.ones.filter((one) => one >= 0 && one <= job.seconds).slice(0, MOST_ONES) : [],
      whole: corrected.whole !== false,
    },
    lines: [], // the beats that bars start on, in the grid
    metronome: saved.metronome === true,
    click: number(saved.click, 0, 1, 0.7),
    trainer: {
      on: false,
      from: number(saved.trainer?.from, 0.5, 1.5, 0.7),
      to: number(saved.trainer?.to, 0.5, 1.5, 1),
      step: number(saved.trainer?.step, 0.01, 0.5, 0.05),
      every: Math.round(number(saved.trainer?.every, 1, 20, 2)),
    },
    instrument: [saved.instrument, usualInstrument()].find(isInstrument) ?? "",
    diagrams: [saved.diagrams, recall("diagrams")].find((one) => one === "" || Object.hasOwn(instruments, one ?? "-")) ?? "",
  };
  // Show tracks in the model's order, which puts the usual lead parts first.
  const order = session.models.find((model) => model.id === job.model)?.stems ?? [];
  const place = ({ name }) => order.indexOf(splitOf(name) === null ? name : "guitar");
  state.tracks.sort((a, b) => place(a) - place(b));
  // Recordings of the player get a track of their own, which only this page knows.
  const stems = [...state.tracks];
  const you = { name: "you", faint: false, mute: false, solo: false, volume: 1 };
  state.tracks.push(you);

  const player = new Player(job.seconds, state);
  const awake = new Awake();
  const cancel = new AbortController();
  let ready = false; // opening a song changes nothing worth saving
  function save() {
    if (!ready) return;
    const { rate, semitones, cents, loop, loopOn, snap, loopStep, loopBars, beats, bpm, tapped, bars, metronome, click, trainer: { from, to, step, every }, instrument, diagrams } = state;
    memory.savePlayer({
      tracks: stems.filter(exists).map(({ name, mute, solo, volume }) => ({ name, mute, solo, volume })),
      split: state.split, rate, semitones, cents, loop, loopOn, free: snap === "free", onBar: snap === "bar", loopStep, loopBars, beats, bpm, tapped, bars, metronome, click, trainer: { from, to, step, every }, instrument, diagrams,
    });
  }

  // --- Transport

  const playButton = h("button", { class: "play", "aria-label": "Play", onclick: toggle });
  const time = h("output", { class: "time" }, clock(0));
  const seek = h("input", { type: "range", class: "seek", min: 0, max: Math.floor(job.seconds * 10) / 10, step: "0.1", value: "0", "aria-label": "Position in the song",
    oninput: () => go(Number(seek.value)) });

  async function toggle() {
    if (takes.busy) return takes.toggle();
    if (player.playing) player.pause();
    else {
      try {
        await player.play();
      } catch (error) {
        console.error(error);
        notify("Your browser couldn't start playback.", true);
      }
    }
    draw();
  }

  const go = (position) => player.seek(position).then(draw);
  // Songs from an older engine have no chords.
  const chords = job.key && job.chords ? chordStrip(job, (i) => {
    if (editor?.open) editor.select(i);
    go(job.chords[i].start);
  }) : null;
  const editor = chords && own ? chordEditor(job, base, { changed: drawHarmony, pick: chords.pick, go, position: () => player.position }) : null;
  const chordsTitle = h("span", { class: "label" });
  // Not taking the focus keeps Space for playing.
  const correct = editor && h("button", { class: "link", "aria-expanded": "false", onmousedown: (event) => event.preventDefault(), onclick: () => {
    editor.show(!editor.open);
    correct.textContent = editor.open ? "Done" : "Correct them";
    correct.setAttribute("aria-expanded", String(editor.open));
  } }, "Correct them");
  // Pictures of the chords, the chart, and large chords for the stage.
  const strip = chords && diagramStrip();
  const panel = chords && chartPanel(job, { go, print: () => printChart(job, { bars: bars(), semitones: shownAs(), instrument: state.diagrams, facts: facts() }) });
  const chartButton = panel && h("button", { "aria-expanded": "false", onclick: () => {
    panel.show(!panel.open);
    chartButton.setAttribute("aria-expanded", String(panel.open));
    chartButton.textContent = panel.open ? "Hide the chart" : "Chord chart";
    draw();
  } }, "Chord chart");
  const pictures = chords && h("select", { "aria-label": "Chord diagrams", onchange: () => {
    state.diagrams = pictures.value;
    remember("diagrams", state.diagrams);
    drawDiagrams();
    save();
  } }, h("option", { value: "" }, "None"), ...Object.entries(instruments).map(([value, name]) => h("option", { value }, name)));
  function drawDiagrams() {
    pictures.value = state.diagrams;
    strip.element.hidden = !state.diagrams;
    if (state.diagrams) strip.draw(state.diagrams, up(job.key, shownAs()), job.chords.map((chord) => up(chord, shownAs())));
    draw();
  }
  const stageButton = h("button", { title: "Large chords for the music stand (F)", onclick: openStage }, "Stage mode");
  function openStage() {
    stage.show();
    draw(); // also keeps the screen on
  }
  const stage = stageView(job, {
    toggle,
    closed: () => draw(),
    now: () => ({ grid: state.grid, lines: state.lines, bars: bars(), chords: job.chords ?? [], sections: sections(), semitones: shownAs(), diagrams: state.diagrams, playing: player.playing, counting: player.counting, rate: state.rate }),
  });
  // The chords are written this many semitones above those of the recording.
  const shownAs = () => state.semitones + written(state.instrument);
  // Someone who prints a chart wants to know how to play it.
  function facts() {
    const capo = capos.indexOf(state.instrument) + 1;
    return [capo ? `Capo ${capo}` : instrumentNames[state.instrument] && `For ${instrumentNames[state.instrument]}`, state.bpm && `${Math.round(state.bpm)} beats per minute`].filter(Boolean);
  }

  function drawHarmony() {
    chords.update();
    changedBars();
    drawKey();
    drawChords();
    draw();
  }

  // --- Speed and key

  const speedValue = h("output", {});
  const speed = h("input", { type: "range", min: 50, max: 150, step: 5, value: state.rate * 100, "aria-label": "Speed",
    oninput: () => setPitch({ rate: Number(speed.value) / 100 }) });
  const keyValue = h("output", job.key ? { class: "key" } : {});
  function drawSpeed() {
    speed.value = state.rate * 100;
    speedValue.textContent = percent(state.rate);
  }
  function setPitch(change) {
    Object.assign(state, change);
    state.semitones = clamp(state.semitones, -12, 12);
    state.cents = Math.round(clamp(state.cents || 0, -50, 50));
    drawSpeed();
    drawTuning();
    drawKey();
    drawChords();
    save();
    player.applyPitch();
  }
  function drawKey() {
    const steps = state.semitones && `${state.semitones > 0 ? "+" : "−"}${Math.abs(state.semitones)}`;
    if (job.key) keyValue.textContent = keyName(up(job.key, state.semitones)) + (steps ? ` (${steps})` : "");
    else keyValue.textContent = steps || "Original";
    chordsTitle.textContent = job.corrected ? "Chords, estimated and then corrected by hand" : "Chords, estimated from the recording. Check them by ear.";
  }

  // --- Tuning

  const off = Math.abs(job.tuning ?? 0) >= OUT_OF_TUNE;
  const cents = h("input", { type: "number", min: -50, max: 50, step: 1, "aria-label": "Tune the song higher or lower, in cents",
    onchange: () => setPitch({ cents: Number(cents.value) }) });
  const match = h("button", { hidden: !off, title: "Bring the recording to concert pitch, A = 440 Hz", onclick: () => setPitch({ cents: state.cents === -job.tuning ? 0 : -job.tuning }) }, "Correct it");
  const tuningNote = h("span", { class: "loop-text", role: "status" });
  function drawTuning() {
    cents.value = String(state.cents);
    match.setAttribute("aria-pressed", String(off && state.cents === -job.tuning));
    tuningNote.textContent = tuningText(job.tuning, state.cents);
  }

  // --- Chords for an instrument

  const instrumentNames = { bb: "B♭ trumpet, clarinet, tenor sax", eb: "E♭ alto or baritone sax", f: "French horn (F)" };
  const option = (value) => h("option", { value });
  const instrument = job.key && h("select", { "aria-label": "Show the chords for", onchange: () => {
    state.instrument = instrument.value;
    rememberInstrument(state.instrument);
    drawChords();
    save();
  } }, option(""), h("optgroup", { label: "Guitar with a capo" }, ...capos.map(option)), h("optgroup", { label: "Written for" }, ...Object.keys(instrumentNames).map(option)));
  function drawChords() {
    if (!chords) return;
    chords.transpose(shownAs());
    editor?.transpose(shownAs());
    panel.draw(bars(), shownAs());
    drawDiagrams();
    const easiest = easiestCapo(job.chords.map((chord) => up(chord, state.semitones)), job.seconds);
    for (const one of instrument.options) {
      const name = !one.value ? "As they sound" : instrumentNames[one.value] ?? `Capo ${capos.indexOf(one.value) + 1}`;
      const key = keyName(up(job.key, state.semitones + written(one.value)));
      one.textContent = one.value ? `${name}: ${key}${one.value === easiest ? " (easiest)" : ""}` : name;
    }
    instrument.value = state.instrument;
  }

  // --- Tempo, count-in and metronome

  const taps = [];
  let tappedAlong = false;
  const tempo = h("input", { type: "number", min: 30, max: 300, step: "0.1", inputmode: "decimal", "aria-label": "Tempo in beats per minute",
    onchange: () => setTempo(Number(tempo.value)) });
  const count = h("select", { "aria-label": "Count-in", onchange: () => ((state.beats = Number(count.value)), save()) },
    ...[[0, "Off"], [3, "3 beats"], [4, "4 beats"], [6, "6 beats"], [8, "8 beats"]].map(([value, label]) => h("option", { value: String(value), selected: value === state.beats }, label)));
  function setTempo(bpm) {
    state.bpm = bpm >= 30 && bpm <= 300 ? bpm : state.bpm;
    tempo.value = state.bpm ? String(Math.round(state.bpm * 10) / 10) : "";
    state.grid = beatGrid({ beats: job.beats, bpm: job.bpm, firstBeat: job.first_beat, wanted: state.bpm, tapped: state.tapped, duration: job.seconds });
    chords?.beats(state.grid);
    editor?.beats(state.grid);
    setBars({});
    player.applyClick();
  }
  // While the song plays, taps are taken as places in the song. That gives its
  // tempo at any speed, and shows where the beats are.
  function tap() {
    const now = player.playing ? heard() : performance.now() / 1000;
    const gap = now - (taps.at(-1) ?? now);
    if (gap < 0 || gap > 2.5 || tappedAlong !== player.playing) taps.length = 0;
    tappedAlong = player.playing;
    taps.push(now);
    const found = tapTempo(taps);
    if (!found) return;
    if (player.playing) state.tapped = Math.min(found.beat, job.seconds);
    // Fingers are not exact: a tempo close to the one that was found means that one.
    const known = [1, 2, 0.5].map((ratio) => ratio * job.bpm).find((bpm) => job.beats && Math.abs(found.bpm / bpm - 1) < 0.04);
    setTempo(known ?? found.bpm);
  }
  const metronome = h("button", { title: "Click on every beat (M)", onclick: () => setMetronome(!state.metronome) });
  function setMetronome(on) {
    state.metronome = on;
    metronome.textContent = on ? "On" : "Off";
    metronome.setAttribute("aria-pressed", String(on));
    metronome.setAttribute("aria-label", "Metronome");
    if (on && ready && !state.grid.length) notify("Set the tempo first: tap along with T or type it in.");
    save();
    player.applyClick();
  }
  const clickVolume = h("input", { type: "range", class: "short", min: 0, max: 100, value: state.click * 100, "aria-label": "Volume of the clicks",
    oninput: () => ((state.click = Number(clickVolume.value) / 100), save(), player.applyClick()) });

  // --- Bars

  let charted = null; // what chart() returned, until something changes
  const bars = () => (charted ??= chart({ grid: state.grid, lines: state.lines, chords: job.chords ?? [], sections: sections(), seconds: job.seconds }));
  function changedBars() {
    charted = null;
    panel?.draw(bars(), shownAs());
  }
  const barText = h("span", { class: "loop-text" });
  const barCount = h("select", { "aria-label": "Beats in a bar", onchange: () => setBars({ count: Number(barCount.value) }) },
    ...counts.map((count) => h("option", { value: String(count) }, `${count} beats`)));
  const beatOne = h("button", { title: "Press when you hear the first beat of a bar (B)", onclick: () => markOne(true) }, "Beat 1");
  const beatOneOn = h("button", { title: "For a song with a bar that is longer or shorter: what comes before stays (Shift+B)", onclick: () => markOne(false) }, "Beat 1 from here on");
  const barReset = h("button", { class: "quiet", onclick: () => setBars({ count: 0, ones: [], whole: true }) }, "Undo");
  function setBars(change) {
    Object.assign(state.bars, change);
    state.lines = barLines(state.grid, { beats: job.beats, estimate: job.bars, ...state.bars });
    barCount.value = String(state.bars.count || job.bars?.beats || 4);
    const none = !hasBeats(state.grid);
    for (const element of [barCount, beatOne, beatOneOn]) element.disabled = none;
    barReset.hidden = !state.bars.count && !state.bars.ones.length;
    chords?.bars(barTimes(state.grid, state.lines));
    changedBars();
    drawLoop();
    save();
    draw();
  }
  function markOne(all) {
    if (!hasBeats(state.grid)) return notify("Set the tempo first: tap along with T or type it in.");
    setBars(correctBars(state.bars, state.grid, heard(), all));
    notify(all ? "Beat 1 is here, and all bars follow it." : "Bars are counted from here on. What comes before stays.");
  }

  // --- Loop

  const loopButton = h("button", { "aria-pressed": "false", onclick: () => setLoop(state.loop, !state.loopOn) }, "Loop");
  const loopText = h("span", { class: "loop-text" });
  const region = h("div", { class: "region", hidden: true }, h("span", { class: "grip start" }), h("span", { class: "grip end" }));
  const snap = h("select", { "aria-label": "Loops start and end", onchange: () => {
    state.snap = snap.value;
    if (state.loop) setLoop(snapped(state.loop), state.loopOn);
    drawLoop();
    save();
  } }, h("option", { value: "beat" }, "On a beat"), h("option", { value: "bar" }, "On a bar"), h("option", { value: "free" }, "Anywhere"));
  const loopStep = h("select", { "aria-label": "How far the loop moves", onchange: () => {
    state[byBars() ? "loopBars" : "loopStep"] = Number(loopStep.value);
    drawLoop();
    save();
  } });
  const several = (number, one) => `${number} ${one}${number === 1 ? "" : "s"}`;
  // Loops on bars work like loops on beats, with only the first beats of the bars.
  const byBars = () => state.snap === "bar" && state.lines.length > 1;
  const marks = () => (byBars() ? barTimes(state.grid, state.lines) : state.grid);
  const change = (how, direction) => state.loop && how(marks(), state.loop, direction * (byBars() ? state.loopBars : state.loopStep), job.seconds, state.snap === "free");
  function changeLoop(how, direction) {
    const loop = change(how, direction);
    if (loop) setLoop(loop, state.loopOn);
  }
  const loopChanges = [
    ["Earlier", "Move the loop back (,)", moveLoop, -1], ["Later", "Move the loop on (.)", moveLoop, 1],
    ["Shorter", "Make the loop shorter (−)", stretchLoop, -1], ["Longer", "Make the loop longer (+)", stretchLoop, 1],
  ].map(([name, title, how, direction]) => ({ how, direction, button: h("button", { title, onclick: () => changeLoop(how, direction) }, name) }));
  const snapped = (loop) => (state.snap === "free" ? loop : snapLoop(marks(), loop, job.seconds));
  function loopLength(loop) {
    const inBars = state.lines.length > 1 && loopBeats(barTimes(state.grid, state.lines), loop);
    const beats = loopBeats(state.grid, loop);
    return `${fineClock(loop.start)} to ${fineClock(loop.end)}${inBars ? `, ${several(inBars, "bar")}` : beats ? `, ${several(beats, "beat")}` : ""}`;
  }
  function drawLoop() {
    snap.disabled = !hasBeats(state.grid);
    snap.options[1].disabled = state.lines.length < 2;
    snap.value = snap.disabled ? "free" : byBars() ? "bar" : state.snap === "free" ? "free" : "beat";
    const [steps, unit, step] = byBars() ? [barSteps, "bar", state.loopBars] : [loopSteps, "beat", state.loopStep];
    if (loopStep.dataset.unit !== unit) loopStep.replaceChildren(...steps.map((one) => h("option", { value: String(one) }, several(one, unit))));
    loopStep.dataset.unit = unit;
    loopStep.value = String(step);
    loopText.textContent = state.loop ? loopLength(state.loop) : "Drag across the tracks to mark a section";
    for (const { how, direction, button } of loopChanges) button.disabled = !change(how, direction);
  }
  function setLoop(loop, on) {
    if (loop && loop.end - loop.start < SHORTEST - 1e-6) return;
    markedStart = null;
    if (loop?.start !== state.loop?.start || loop?.end !== state.loop?.end) {
      player.forgetPasses();
      if (state.trainer.on) state.rate = state.trainer.from; // a new section starts slowly
    }
    state.loop = loop;
    state.loopOn = Boolean(loop && on);
    loopButton.setAttribute("aria-pressed", String(state.loopOn));
    loopButton.disabled = !loop;
    drawLoop();
    region.hidden = !loop;
    region.classList.toggle("off", !state.loopOn);
    if (loop) {
      region.style.setProperty("--from", loop.start / job.seconds);
      region.style.setProperty("--to", loop.end / job.seconds);
    }
    chords?.loop(state.loopOn ? loop : null);
    if (!state.loopOn) state.trainer.on = false;
    drawSpeed();
    drawTrainer();
    drawSections();
    save();
    if (player.playing) {
      if (state.loopOn && (player.position < loop.start || player.position >= loop.end)) go(loop.start);
      else player.restart();
    }
  }
  // While the song plays, what is heard now left the player a moment ago.
  const heard = () => Math.max(0, player.position - (player.playing ? (player.context.outputLatency || 0) * state.rate : 0));
  const markStart = () => {
    const start = heard();
    setLoop(snapped({ start, end: state.loop && state.loop.end > start + SHORTEST ? state.loop.end : job.seconds }), true);
  };
  const markEnd = () => {
    const end = heard();
    setLoop(snapped({ start: state.loop && state.loop.start < end - SHORTEST ? state.loop.start : 0, end }), true);
  };

  // Marks a loop with one key: where it starts, where it ends, and then off.
  let markedStart = null;
  function mark() {
    const now = heard();
    if (markedStart !== null && now > markedStart) return setLoop(snapped({ start: markedStart, end: now }), true);
    if (state.loopOn) return setLoop(state.loop, false);
    markedStart = now;
    loopText.textContent = `From ${clock(now)} to …`;
    notify("The loop starts here. Press again where it ends.");
  }

  // --- Speed trainer

  const trainerButton = h("button", { onclick: () => setTrainer(!state.trainer.on) });
  const trainerText = h("span", { class: "loop-text", role: "status" });
  // A field for one setting, which shows percent when `scale` is 100.
  const trainerField = (name, label, scale, min, max) => {
    const input = h("input", { type: "number", class: "short", min, max, value: Math.round(state.trainer[name] * scale), inputmode: "numeric", "aria-label": label,
      onchange: () => {
        state.trainer[name] = clamp(Math.round(Number(input.value)) || state.trainer[name] * scale, min, max) / scale;
        input.value = Math.round(state.trainer[name] * scale);
        save();
        player.restart(); // in case the next step is already prepared
        drawTrainer();
      } });
    return input;
  };
  const trainerFields = {
    from: trainerField("from", "Start at this speed, in percent", 100, 50, 150),
    to: trainerField("to", "Stop at this speed, in percent", 100, 50, 150),
    step: trainerField("step", "Go up by this much, in percent", 100, 1, 50),
    every: trainerField("every", "Repeats at each speed", 1, 1, 20),
  };
  function drawTrainer() {
    const { on, to, every } = state.trainer;
    trainerButton.textContent = on ? "On" : "Off";
    trainerButton.setAttribute("aria-pressed", String(on));
    trainerButton.setAttribute("aria-label", "Speed trainer");
    trainerButton.disabled = !state.loop;
    const text = !state.loop ? "Mark a section first" : !on ? "" : state.rate >= to ? `${percent(state.rate)} reached` : `Repeat ${Math.min(player.passesDone + 1, every)} of ${every}`;
    if (trainerText.textContent !== text) trainerText.textContent = text;
  }
  function setTrainer(on) {
    const { trainer } = state;
    if (on && trainer.from >= trainer.to) return notify("The speed trainer needs to start slower than it stops.", true);
    trainer.on = on;
    if (!on) {
      drawTrainer();
      return player.restart();
    }
    player.forgetPasses();
    state.rate = trainer.from;
    startLoop(state.loop);
  }

  // --- Sections

  const sectionList = h("div", { class: "row" });
  // They start on a beat. See EARLY for why their loops don't, exactly.
  const early = (time) => (time > 0 && time < job.seconds ? time - EARLY : time);
  const suggested = nameSections(job.suggested ?? [], job.seconds).map((one) => ({ ...one, start: early(one.start), end: early(one.end) }));
  const suggestedList = h("div", { class: "row" });
  let drawn = null; // the sections that the page shows
  const suggestedControl = h("div", { class: "control" }, h("span", { class: "label" }, "Suggested sections, estimated from the recording. Click one to loop it."), suggestedList);
  const same = (a, b) => a && b && Math.abs(a.start - b.start) < 0.03 && Math.abs(a.end - b.end) < 0.03;
  function startLoop(section) {
    setLoop({ start: section.start, end: section.end }, true);
    go(section.start);
  }
  function sectionButton(section, kind) {
    const on = same(section, state.loop) && state.loopOn;
    return h("button", { class: `section ${kind}`, "aria-pressed": String(on), title: loopLength(section),
      onclick: () => (on ? setLoop(state.loop, false) : startLoop(section)) }, section.name);
  }
  // Those that are not saved yet.
  const sections = () => (memory.sections.length ? memory.sections : suggested);
  const newOnes = () => suggested.filter((one) => !memory.sections.some((section) => same(section, one)));
  function drawSections() {
    const { sections } = memory;
    if (sections !== drawn) changedBars(); // the chart has their names
    drawn = sections;
    const current = sections.find((section) => same(section, state.loop));
    const left = newOnes();
    const focused = [suggestedList, sectionList].find((list) => list.contains(document.activeElement)) && document.activeElement.textContent;
    suggestedList.replaceChildren(...left.map((section) => sectionButton(section, "guess")),
      ...(left.length > 1 ? [h("button", { class: "quiet", onclick: () => changeSections([...sections, ...left]) }, "Save all")] : []));
    suggestedControl.hidden = !left.length;
    sectionList.replaceChildren(
      ...sections.map((section) => sectionButton(section, "")),
      ...(current
        ? [h("button", { class: "quiet", onclick: () => rename(current) }, "Rename"), h("button", { class: "quiet", onclick: () => remove(current) }, "Remove")]
        : state.loop ? [h("button", { onclick: addSection }, "Save this loop")]
          : sections.length ? [] : [h("span", { class: "loop-text" }, "Mark a loop, then save it here under a name")]));
    // Whoever uses the keyboard stays on the button they pressed.
    if (focused) [...sectionList.children, ...suggestedList.children].find((button) => button.textContent === focused)?.focus();
  }
  async function changeSections(sections) {
    try {
      await memory.saveSections(sections.sort((a, b) => a.start - b.start || a.end - b.end));
    } catch (error) {
      notify(error.message, true);
    }
    drawSections();
  }
  async function addSection() {
    const { start, end } = state.loop;
    const name = await askDialog("Save this loop", `Name for ${loopLength(state.loop)}`, suggested.find((one) => same(one, state.loop))?.name ?? `Section ${memory.sections.length + 1}`, "Save");
    if (name) await changeSections([...memory.sections, { name, start, end }]);
  }
  async function rename(section) {
    const name = await askDialog("Rename section", "Name", section.name, "Rename");
    if (name) await changeSections(memory.sections.map((one) => (one === section ? { ...one, name } : one)));
  }
  const remove = (section) => changeSections(memory.sections.filter((one) => one !== section));
  // Another device may have changed them or the chords while this page was in the
  // background.
  async function onReturn() {
    if (!own || document.visibilityState !== "visible" || document.querySelector("dialog[open]")) return;
    const latest = await api("GET", base).catch(() => null);
    if (!latest || cancel.signal.aborted) return;
    memory.refresh(latest);
    drawSections();
    editor?.refresh(latest);
  }

  // --- Tracks

  const playhead = h("div", { class: "playhead" });
  const lanes = state.tracks.map((track, index) => {
    const canvas = h("canvas", { "aria-hidden": "true" });
    const label = names[track.name] ?? track.name;
    const mute = h("button", { class: "mute", "aria-label": `Mute ${label}`, onclick: () => flip(index, "mute") }, "M");
    const solo = h("button", { class: "solo", "aria-label": `Solo ${label}`, onclick: () => flip(index, "solo") }, "S");
    const volume = h("input", { type: "range", min: 0, max: 100, value: track.volume * 100, "aria-label": `${label} volume`,
      oninput: () => ((track.volume = Number(volume.value) / 100), save(), player.applyVolumes()) });
    const message = h("span", { class: "wave-note" }, track.faint ? "Not much of this in the song" : "Loading");
    const element = h("div", { class: "lane", "data-stem": track.name, hidden: Boolean(track.off) },
      h("div", { class: "controls" }, h("span", { class: "name" }, label), h("div", { class: "buttons" }, mute, solo), volume),
      h("div", { class: "wave" }, canvas, message));
    return { element, canvas, mute, solo, message, data: null };
  });

  function flip(index, what) {
    state.tracks[index][what] = !state.tracks[index][what];
    save();
    player.applyVolumes();
    drawLanes();
  }

  const onPage = () => lanes.filter((lane) => !lane.element.hidden);
  const digits = h("kbd", {});
  function drawLanes() {
    const anySolo = state.tracks.some((track) => track.solo && !track.off);
    onPage().forEach((lane, i) => {
      lane.mute.title = `Mute (${i + 1})`;
      lane.solo.title = `Solo (Shift+${i + 1})`;
    });
    digits.textContent = `1–${onPage().length}`;
    lanes.forEach((lane, i) => {
      const track = state.tracks[i];
      lane.mute.setAttribute("aria-pressed", String(track.mute));
      lane.solo.setAttribute("aria-pressed", String(track.solo));
      lane.element.classList.toggle("silent", track.mute || (anySolo && !track.solo));
    });
  }

  // Heights are relative to the loudest track, so that quiet recordings are
  // visible and tracks can still be compared.
  let loudest = 0.05;
  function drawWave(lane) {
    const top = lane === lanes.at(-1) ? Math.max(...(lane.data ?? [1])) : loudest;
    const box = lane.canvas.getBoundingClientRect();
    if (!lane.data || !box.width) return;
    const scale = devicePixelRatio || 1;
    lane.canvas.width = Math.round(box.width * scale);
    lane.canvas.height = Math.round(box.height * scale);
    const context = lane.canvas.getContext("2d");
    context.fillStyle = getComputedStyle(lane.element).getPropertyValue("--stem");
    const step = 3 * scale;
    const middle = lane.canvas.height / 2;
    for (let x = 0; x < lane.canvas.width; x += step) {
      const from = Math.floor((x / lane.canvas.width) * lane.data.length);
      const to = Math.max(from + 1, Math.floor(((x + step) / lane.canvas.width) * lane.data.length));
      const height = Math.max(scale, (Math.max(...lane.data.subarray(from, to)) / top) * middle * 0.88);
      context.fillRect(x, middle - height, 2 * scale, height * 2);
    }
  }

  // --- Recording oneself

  const takes = takePanel({
    job, own, state, player, draw: () => draw(), bins: BINS,
    // What would move the song under the recording has to wait.
    lock(on) {
      for (const element of locked) element.inert = on;
      if (on) you.solo = false; // or the band would be silent
      drawLanes();
    },
    choose(data) {
      const lane = lanes.at(-1);
      lane.data = data;
      lane.element.hidden = !data;
      if (!data) you.mute = you.solo = false;
      drawLanes();
      player.applyVolumes();
      drawWave(lane);
    },
  });
  lanes.at(-1).element.hidden = true;
  lanes.at(-1).message.remove();

  // A click moves the playhead; a drag marks a section to loop, or moves one of its ends.
  const surface = h("div", { class: "surface" }, region, playhead);
  surface.addEventListener("pointerdown", (event) => {
    if (event.button !== 0) return;
    const box = surface.getBoundingClientRect();
    const at = (x) => clamp((x - box.left) / box.width, 0, 1) * job.seconds;
    const from = event.clientX;
    const grip = event.target.closest(".grip");
    const fixed = !grip ? at(from) : grip.matches(".start") ? state.loop.end : state.loop.start;
    const marked = (e) => {
      const [start, end] = [fixed, at(e.clientX)].sort((a, b) => a - b);
      return snapped({ start, end });
    };
    let dragged = false;
    surface.setPointerCapture(event.pointerId);
    const move = (e) => {
      if (Math.abs(e.clientX - from) > 6) dragged = true;
      if (!dragged) return;
      const loop = marked(e);
      region.hidden = false;
      region.classList.remove("off");
      region.style.setProperty("--from", loop.start / job.seconds);
      region.style.setProperty("--to", loop.end / job.seconds);
      loopText.textContent = loopLength(loop);
    };
    const finish = (e) => {
      surface.removeEventListener("pointermove", move);
      surface.removeEventListener("pointerup", finish);
      surface.removeEventListener("pointercancel", finish);
      const loop = dragged && e.type === "pointerup" && marked(e);
      if (loop && loop.end - loop.start >= SHORTEST) {
        setLoop(loop, true);
        if (!player.playing) go(loop.start);
      } else {
        setLoop(state.loop, state.loopOn); // puts the region back
        if (!dragged) go(at(from));
      }
    };
    surface.addEventListener("pointermove", move);
    surface.addEventListener("pointerup", finish);
    surface.addEventListener("pointercancel", finish);
  });

  // --- Export

  const exportButton = h("button", { onclick: exportMix }, "Save this mix");
  const exportLoop = h("input", { type: "checkbox" });
  async function exportMix() {
    if (state.tracks.every((track, i) => track.off || track.mute || !(track === you ? player.take : player.buffers[i]))) return notify("Every track is muted, so there is nothing to save.", true);
    exportButton.disabled = true;
    exportButton.textContent = "Mixing…";
    try {
      const [left, right] = await player.render({ loopOnly: exportLoop.checked, count: true });
      saveFile(new Blob(wav(left, right, 44100), { type: "audio/wav" }), `${job.title} - practice mix.wav`);
    } catch (error) {
      console.error(error);
      notify("The mix couldn't be made. A shorter section may work.", true);
    } finally {
      exportButton.disabled = false;
      exportButton.textContent = "Save this mix";
    }
  }

  // --- Keyboard and foot pedal

  const pedal = new Pedal();
  const pedalText = h("span", { class: "loop-text" });
  const drawPedal = () => (pedalText.textContent = !pedal.count ? "Control the player with your foot" : pedal.count === 1 ? "1 key" : `${pedal.count} keys`);
  const pedalButton = h("button", { onclick: () => pedal.dialog().then(drawPedal) }, "Foot pedal…");
  drawPedal();
  function goSection(direction) {
    const section = sectionFrom(sections(), state.loopOn ? state.loop.start : player.position - (direction < 0 && player.playing ? 1.5 : 0), direction);
    if (!sections().length) notify("This song has no sections yet.");
    else if (section && state.loopOn) startLoop(section);
    else if (section) go(section.start);
  }
  function goSong(where) {
    const link = bar?.querySelector(`a[rel=${where}]`);
    if (link) {
      if (stage.open) stay();
      link.click();
    } else notify(!setlist ? "Open the song from a setlist first." : where === "next" ? "This is the last song." : "This is the first song.");
  }
  const byPedal = {
    play: toggle,
    record: () => takes.toggle(),
    back: () => go(state.loopOn ? state.loop.start : 0),
    mark,
    loop: () => (state.loop ? setLoop(state.loop, !state.loopOn) : notify("Mark a loop first.")),
    earlier: () => goSection(-1),
    later: () => goSection(1),
    slower: () => setPitch({ rate: clamp(Math.round(state.rate * 20 - 1) / 20, 0.5, 1.5) }),
    faster: () => setPitch({ rate: clamp(Math.round(state.rate * 20 + 1) / 20, 0.5, 1.5) }),
    previous: () => goSong("prev"),
    next: () => goSong("next"),
    one: () => markOne(true),
    stage: () => (stage.open ? stage.close() : openStage()),
  };
  const whileRecording = ["play", "record", "stage"];
  const dialogOpen = () => document.querySelector("dialog[open]");
  function onPedal(event) {
    if (event.ctrlKey || event.metaKey || event.altKey || dialogOpen()) return;
    const action = pedal.action(event);
    if (!action) return;
    // Whatever has the focus must not react to it as well.
    event.preventDefault();
    event.stopPropagation();
    if (event.type === "keyup" || event.repeat || (action === "play" && playButton.disabled)) return;
    if (!takes.busy || whileRecording.includes(action)) byPedal[action]();
  }

  function onKey(event) {
    if (event.ctrlKey || event.metaKey || event.altKey || dialogOpen()) return;
    const typing = event.target.closest("input:not([type=range]):not([type=checkbox]), select, textarea");
    if (typing) return;
    const digit = /^Digit([1-9])$/.exec(event.code)?.[1];
    const onSlider = event.target.matches("input[type=range]");
    if (event.key === " " && !event.target.closest("button, a, summary, input[type=checkbox]")) toggle();
    else if (event.key.toLowerCase() === "r") takes.toggle();
    else if (event.key.toLowerCase() === "f") byPedal.stage();
    else if (digit && onPage()[digit - 1]) flip(lanes.indexOf(onPage()[digit - 1]), event.shiftKey ? "solo" : "mute");
    else if (takes.busy) return;
    else if (event.key === "ArrowLeft" && !onSlider) go(player.position - 5);
    else if (event.key === "ArrowRight" && !onSlider) go(player.position + 5);
    else if (event.key === "[") markStart();
    else if (event.key === "]") markEnd();
    else if (event.key === ",") changeLoop(moveLoop, -1);
    else if (event.key === ".") changeLoop(moveLoop, 1);
    else if (event.key === "-") changeLoop(stretchLoop, -1);
    else if (event.key === "+" || event.key === "=") changeLoop(stretchLoop, 1);
    else if (event.key.toLowerCase() === "l" && state.loop) setLoop(state.loop, !state.loopOn);
    else if (event.key.toLowerCase() === "t") return tap();
    else if (event.key.toLowerCase() === "m") setMetronome(!state.metronome);
    else if (event.key.toLowerCase() === "b") markOne(!event.shiftKey);
    else return;
    event.preventDefault();
  }

  // --- Drawing

  const shownChord = (position) => {
    const chord = job.chords[chordAt(job.chords, position + 0.02)];
    return chord && up(chord, shownAs());
  };
  function drawPlace(position) {
    const place = placeInBar(state.grid, state.lines, position + 0.02);
    const text = !place ? "Press when you hear a first beat" : place.bar ? `Bar ${place.bar}, beat ${place.beat}` : "Before bar 1";
    if (barText.textContent !== text) barText.textContent = text;
  }
  let frame;
  function draw() {
    cancelAnimationFrame(frame);
    const position = player.position;
    if (player.playing && !takes.busy && !player.activeLoop && position >= job.seconds) {
      player.pause();
      player.offset = 0;
      return draw();
    }
    if (speedValue.textContent !== percent(state.rate)) {
      drawSpeed(); // the speed trainer went on
      save();
    }
    if (state.trainer.on) drawTrainer();
    awake.set(player.playing || stage.open);
    const beatsLeft = player.counting;
    playButton.classList.toggle("on", player.playing);
    playButton.setAttribute("aria-label", player.playing ? "Pause" : "Play");
    playButton.dataset.count = beatsLeft || "";
    time.textContent = `${clock(position)} / ${clock(job.seconds)}`;
    if (document.activeElement !== seek || player.playing) seek.value = String(position);
    seek.setAttribute("aria-valuetext", clock(position));
    playhead.style.setProperty("--at", position / job.seconds);
    if (chords) {
      chords.draw(position);
      if (state.diagrams) strip.show(shownChord(position));
      panel.at(position, player.playing);
    }
    drawPlace(position);
    stage.draw(position);
    if (player.playing) frame = requestAnimationFrame(draw);
  }

  const resize = new ResizeObserver(() => {
    lanes.forEach(drawWave);
    panel?.fit();
    draw();
  });
  const scheme = matchMedia("(prefers-color-scheme: dark)");
  const recolor = () => lanes.forEach(drawWave);

  // Resolves to whether it worked.
  async function loadOne(i) {
    try {
      const buffer = await player.load(i, `${base}/stems/${state.tracks[i].name}.mp3`, cancel.signal);
      lanes[i].data = peaks(buffer.getChannelData(0), BINS);
      lanes[i].message.remove();
      loudest = Math.max(loudest, ...lanes[i].data);
      lanes.forEach(drawWave);
      return true;
    } catch (error) {
      if (cancel.signal.aborted) return false;
      console.error(error);
      lanes[i].message.replaceChildren("Couldn't load ", h("button", { class: "link", onclick: () => loadOne(i) }, "Try again"));
      return false;
    }
  }

  // Two at a time: decoding everything at once needs a lot of memory.
  async function loadAll() {
    const queue = stems.map((track, i) => i).filter((i) => !stems[i].faint && !stems[i].off);
    state.tracks.forEach((track, i) => {
      if (track.faint) lanes[i].message.append(" ", h("button", { class: "link", onclick: (event) => (event.target.remove(), loadOne(i)) }, "Load anyway"));
    });
    playButton.disabled = true;
    await Promise.all([0, 1].map(async () => {
      while (queue.length) await loadOne(queue.shift());
    }));
    playButton.disabled = false;
    if (!cancel.signal.aborted) takes.ready();
  }

  // --- The guitar track as a whole or in parts

  const splitNames = { "": "Whole", sides: "Middle and sides", lead: "Lead and rhythm" };
  const splitSelect = h("select", { "aria-label": "Show the guitar track", onchange: () => setSplit(splitSelect.value) });
  const splitText = h("span", { class: "loop-text split-text", role: "status" });
  const leadButton = h("button", { onclick: askLead });
  const service = own && session.music_ai > 0;
  const files = h("ul", {});
  let loadingSplit = false;
  function drawSplit() {
    const choices = offered(job.parts ?? []);
    splitSelect.replaceChildren(...choices.map((value) => h("option", { value, selected: value === state.split }, splitNames[value])));
    splitSelect.hidden = choices.length < 2;
    splitSelect.disabled = loadingSplit;
    const running = job.lead?.state === "running";
    leadButton.hidden = !service || choices.includes("lead");
    leadButton.disabled = running;
    leadButton.textContent = "Lead and rhythm…";
    splitText.textContent = loadingSplit ? "Loading…" : running ? stageText(job.lead) : job.lead?.error ?? splitNote(job, state.split, service);
    files.replaceChildren(...stems.filter(exists).map((track) => h("li", {}, names[track.name] ?? track.name, " ",
      h("a", { href: `${base}/stems/${track.name}.flac?download`, download: "" }, "FLAC"), " ", h("a", { href: `${base}/stems/${track.name}.mp3?download`, download: "" }, "MP3"))));
  }
  // What is shown keeps playing until the other tracks are there.
  async function setSplit(split) {
    loadingSplit = true;
    drawSplit();
    const wanted = lanes.map((lane, i) => i).filter((i) => splitOf(state.tracks[i].name) === split);
    const loaded = await Promise.all(wanted.map(loadOne));
    loadingSplit = false;
    if (cancel.signal.aborted) return;
    if (loaded.every(Boolean) && !takes.busy) {
      state.split = split;
      state.tracks.forEach((track, i) => {
        track.off = isOff(track.name, split);
        if (track !== you) lanes[i].element.hidden = track.off;
        if (track.off) player.buffers[i] = null; // a minute of it takes 20 MB
      });
      save();
      drawLanes();
      lanes.forEach(drawWave);
      player.restart();
    } else if (!takes.busy) notify("The guitar tracks couldn't be loaded. Try again.", true);
    drawSplit();
  }
  async function askLead() {
    const started = await leadDialog(job, session.music_ai);
    if (!started || cancel.signal.aborted) return;
    job.lead = started;
    drawSplit();
    watchLead();
  }
  // Follows what the server does, which takes some minutes.
  async function watchLead() {
    while (job.lead?.state === "running") {
      await new Promise((resolve) => setTimeout(resolve, 3000));
      if (cancel.signal.aborted) return;
      const latest = await api("GET", base, undefined, { signal: cancel.signal }).catch(() => null);
      if (cancel.signal.aborted) return;
      if (!latest) continue;
      job.lead = latest.lead;
      job.parts = latest.parts;
      drawSplit();
    }
    if (job.lead?.state !== "done") return;
    if (player.playing || takes.busy) notify("Lead and rhythm guitar are ready. Choose them under Guitar.");
    else await setSplit("lead");
  }

  document.addEventListener("keydown", onPedal, true);
  document.addEventListener("keyup", onPedal, true);
  document.addEventListener("keydown", onKey);
  document.addEventListener("visibilitychange", onReturn);
  scheme.addEventListener("change", recolor);
  const tracks = h("div", { class: "tracks" }, ...lanes.map((lane) => lane.element), surface);
  resize.observe(tracks);
  setPitch({});
  setTempo(state.bpm);
  setMetronome(state.metronome);
  setLoop(state.loop, state.loopOn);
  drawLanes();
  drawSplit();
  watchLead();
  ready = true;
  draw();
  loadAll();

  const control = (label, ...content) => h("div", { class: "control" }, h("span", { class: "label" }, label), h("div", { class: "row" }, ...content));
  const shareButton = h("button", { onclick: () => shareDialog(job, session.sharing, drawShare) });
  const drawShare = () => (shareButton.textContent = job.shared ? "Shared" : "Share");
  drawShare();
  const keepButton = h("button", { onclick: () => toggleKeep(job).then(drawKeep) });
  const keepText = h("span", { class: "loop-text" });
  const drawKeep = () => {
    keepButton.textContent = keepLabel(job);
    keepText.textContent = job.kept ? "" : `Will be ${lifetime(job)}`;
  };
  drawKeep();

  const title = h("h1", { class: "song-title" }, job.title);
  const editButton = h("button", { onclick: async () => {
    if (!(await editSong(job))) return;
    document.title = document.title.replace(title.textContent, () => job.title);
    title.textContent = job.title;
  } }, "Edit");

  // Playing goes on until the user wants to see the updated song.
  const update = own && updatePanel(job, base, { signal: cancel.signal, finished: async (now) => {
    if (!now && (player.playing || takes.busy || editor?.open || document.querySelector("dialog[open]"))) return false;
    await memory.flush();
    if (!cancel.signal.aborted) reopen();
    return true;
  } });

  const chordsControl = chords && h("div", { class: "control" }, h("div", { class: "row between" }, chordsTitle, correct), chords.element, editor?.element, strip.element, panel.element);
  const settings = h("div", { class: "settings" },
    control("Speed", speed, speedValue),
    control("Key", h("button", { "aria-label": "Key down", onclick: () => setPitch({ semitones: state.semitones - 1 }) }, "−"), keyValue,
      h("button", { "aria-label": "Key up", onclick: () => setPitch({ semitones: state.semitones + 1 }) }, "+")),
    control("Tuning", cents, "cents", match, tuningNote),
    hasGuitar && (own || offered(job.parts ?? []).length > 1) && control("Guitar", splitSelect, leadButton, splitText),
    chords && control("Show the chords for", instrument),
    chords && control("Chord diagrams", pictures),
    control("Count-in", count),
    control("Metronome", metronome, clickVolume),
    control("Tempo", tempo, h("button", { title: "Half the tempo", onclick: () => setTempo(state.bpm / 2) }, "½"),
      h("button", { title: "Double the tempo", onclick: () => setTempo(state.bpm * 2) }, "×2"), h("button", { title: "Tap along (T)", onclick: tap }, "Tap")),
    control("Bars", beatOne, beatOneOn, barCount, barText, barReset),
    control("Repeat", loopButton, h("button", { title: "Start the loop here ([)", onclick: markStart }, "Start"), h("button", { title: "End the loop here (])", onclick: markEnd }, "End"),
      snap, loopText),
    control("Change the loop", ...loopChanges.map(({ button }) => button), h("span", {}, "by"), loopStep),
    control("Sections", sectionList),
    suggestedControl,
    control("Speed trainer", trainerButton, "from", trainerFields.from, "% to", trainerFields.to, "%, adding", trainerFields.step, "% every", trainerFields.every, "times", trainerText),
    control("Hands-free", pedalButton, pedalText));
  const saving = h("div", {}, exportButton, h("label", { class: "check" }, exportLoop, h("span", {}, "Only the loop")),
    h("small", {}, "A WAV with your volumes, speed, key, tuning, count-in and metronome, and the take that you chose"));
  const locked = [seek, chordsControl, settings, surface, saving].filter(Boolean);

  const elements = [
    session.user && h("div", { class: "row between" }, h("a", { class: "back", href: from?.href ?? (setlist ? `#/set/${setlist.id}` : "#/") }, from?.name ?? setlist?.name ?? "Your songs"), bar),
    h("div", { class: "title-row" }, title,
      own ? h("div", { class: "row" }, keepText, canKeep(job, session.limits) && keepButton, session.sharing !== "off" && shareButton, editButton)
        : h("div", { class: "row" }, h("span", { class: "shared-note" }, note ?? "Shared with you"), !note && h("button", { class: "quiet", onclick: () => reportDialog(base) }, "Report"))),
    top, update,
    h("section", { class: "deck", "aria-label": "Player" },
      h("div", { class: "transport" }, playButton, h("div", { class: "where" }, time, seek)),
      h("div", { class: "row" }, stageButton, chartButton),
      chordsControl, settings, takes.element),
    tracks,
    !top && h("section", { class: "take" },
      saving,
      h("div", {}, h("a", { class: "button", href: `${base}/archive`, download: "" }, "Download all tracks"),
        h("details", {}, h("summary", {}, "Single tracks"), files))),
    own && session.coach && coachPanel(`${base}/coach`, session.coach, Boolean(chords), () => ({
      speed: state.rate, semitones: state.semitones, cents: state.cents, position: player.position,
      loop_start: state.loopOn ? state.loop.start : 0, loop_end: state.loopOn ? state.loop.end : 0,
      muted: stems.filter((track) => track.mute && !track.off).map((track) => track.name), instrument: state.instrument,
    })),
    h("p", { class: "fine keys" }, h("kbd", {}, "Space"), " play  ", h("kbd", {}, "←"), " ", h("kbd", {}, "→"), " 5 seconds  ", h("kbd", {}, "["), " ", h("kbd", {}, "]"), " loop start and end  ",
      h("kbd", {}, "L"), " loop  ", h("kbd", {}, ","), " ", h("kbd", {}, "."), " move it  ", h("kbd", {}, "−"), " ", h("kbd", {}, "+"), " shorter and longer  ", h("kbd", {}, "T"), " tap the tempo  ", h("kbd", {}, "M"), " metronome  ", h("kbd", {}, "B"), " beat 1  ", h("kbd", {}, "F"), " stage mode  ", h("kbd", {}, "R"), " record  ", digits, " mute  ", h("kbd", {}, "Shift"), " solo"),
  ].filter(Boolean);

  // Once the page is there: whoever came from the stage goes on there.
  if (stayed()) queueMicrotask(() => !cancel.signal.aborted && openStage());

  function close() {
    cancel.abort();
    stage.close(willStay());
    removeSheet();
    cancelAnimationFrame(frame);
    memory.close();
    editor?.close();
    takes.close();
    awake.close();
    document.removeEventListener("keydown", onPedal, true);
    document.removeEventListener("keyup", onPedal, true);
    document.removeEventListener("keydown", onKey);
    document.removeEventListener("visibilitychange", onReturn);
    scheme.removeEventListener("change", recolor);
    resize.disconnect();
    player.close();
  }
  return { elements, title: job.title, close };
}
