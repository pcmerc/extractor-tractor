// Recording oneself along with the song, and the recordings made so far.
import { MAX_DELAY, RATE, takeBuffer } from "./audio.js";
import { confirmDialog, h, notify, saveFile } from "./dom.js";
import { clamp, joinPieces, levelTake, peaks, wav } from "./math.js";
import { recall, remember } from "./memory.js";
import { canRecord, microphones, Recorder } from "./recorder.js";
import { addTake, removeTake, samplesOf, saveTake, takesOf } from "./takes.js";

const TAIL = MAX_DELAY; // seconds to go on after the end, because sound arrives late
const SHORTEST = 0.5;
const SILENCE = 0.003; // about -50 dB
const LOUD = 0.999;
const MANY = 20; // takes of one song
const COUNT = 4; // beats to count when the player has no count-in

const problems = {
  NotAllowedError: "The browser doesn't let this page use the microphone. Allow it in the address bar or in the settings, then try again.",
  NotFoundError: "No microphone was found. Plug one in and try again.",
  NotReadableError: "The microphone can't be used. Another program may be using it.",
};
const explain = (error) => {
  console.error(error);
  notify(problems[error.name] ?? "The microphone couldn't be started.", true);
};

// What this device adds to the delay that the browser reports, in seconds.
const correction = () => clamp(Number(recall("delay")) || 0, -MAX_DELAY, MAX_DELAY);

// `state` and `player` are those of the page. `draw` draws the page, `lock` stops
// everything else that would disturb a recording, and `choose` gets the shape of
// the take to show beside the tracks, or null.
export function takePanel({ job, own, state, player, draw, lock, choose, bins }) {
  let takes = [];
  let chosen = null; // one of them
  let samples = null; // of the chosen one
  let phase = ""; // or "opening", "recording", "ending", "measuring"
  let recorder = null;
  let closed = false;

  // --- The takes

  async function select(take) {
    chosen = take;
    samples = null;
    drawTakes();
    if (!take) {
      choose(null);
      return player.setTake(null);
    }
    try {
      const data = take.samples ?? (await samplesOf(take.id));
      if (chosen !== take || closed) return;
      if (!data) throw new Error("the recording is gone");
      samples = data;
    } catch (error) {
      console.error(error);
      notify("That recording couldn't be opened.", true);
      return select(null);
    }
    const buffer = takeBuffer(take, samples, job.seconds);
    show(buffer);
    await player.setTake({ buffer, rate: take.rate, semitones: take.semitones, delay: take.delay });
  }
  function show(buffer) {
    const from = Math.round(chosen.delay * RATE);
    choose(peaks(buffer.getChannelData(0).subarray(from, from + Math.ceil((job.seconds / chosen.rate) * RATE)), bins));
  }

  // Moves the chosen take. That goes for later ones too: how late sound arrives
  // depends on the device.
  let waiting;
  function setDelay(delay) {
    const take = chosen;
    if (!samples) return; // still loading
    take.delay = clamp(delay, 0, MAX_DELAY);
    remember("delay", String(take.delay - take.estimate));
    drawTiming();
    show(player.take.buffer);
    clearTimeout(waiting);
    waiting = setTimeout(() => {
      if (!takes.includes(take)) return;
      if (chosen === take && player.take) player.setTake({ ...player.take, delay: take.delay });
      if (take.id) saveTake(withoutSamples(take)).catch(console.error);
    }, 150);
  }
  const withoutSamples = ({ samples: _, ...take }) => take;

  async function remove() {
    const take = chosen;
    if (!(await confirmDialog(`Delete take ${take.number}?`, "This recording exists only in this browser.", "Delete"))) return;
    try {
      if (take.id) await removeTake(take.id);
    } catch (error) {
      console.error(error);
      return notify("That recording couldn't be deleted.", true);
    }
    takes = takes.filter((one) => one !== take);
    if (chosen === take) await select(null);
    else drawTakes();
  }

  function save() {
    if (!samples) return;
    const from = Math.round(chosen.delay * RATE);
    const sound = Float32Array.from(samples.subarray(from), (sample) => sample / 32768);
    saveFile(new Blob(wav(sound, sound, RATE), { type: "audio/wav" }), `${job.title} - take ${chosen.number}.wav`);
  }

  // --- Recording

  let pieces = [];
  let first = 0; // the frame at which the song starts
  let last = 0; // the frame after the end
  let from = 0; // where in the song that is
  let level = 0;
  let deadline;

  async function start() {
    if (phase || recordButton.disabled) return;
    if (takes.length >= MANY) return notify(`A song can have ${MANY} takes. Delete one first.`, true);
    setPhase("opening");
    player.pause();
    try {
      recorder = await Recorder.open(player.context, recall("microphone"));
    } catch (error) {
      setPhase("");
      if (!closed) explain(error);
      return;
    }
    if (closed) return recorder.close();
    listMicrophones();
    const { rate, loop, loopOn } = state;
    from = loopOn ? loop.start : player.position >= job.seconds - SHORTEST ? 0 : player.position;
    const until = loopOn ? loop.end : job.seconds;
    pieces = [];
    level = 0;
    first = last = Infinity; // until it is known
    recorder.onpiece = take;
    recorder.onend = stop; // unplugged
    await player.seek(from);
    const heard = await player.play({ beats: state.beats || COUNT, until, wait: 2 }).catch(explain);
    if (closed) return;
    if (!heard) return finish();
    first = Math.round(heard * RATE);
    last = first + Math.round(((until - from) / rate + TAIL) * RATE);
    setPhase("recording");
    draw();
  }

  function take(piece) {
    if (piece.frame + piece.samples.length > first) pieces.push(piece);
    level = Math.max(level * 0.8, piece.peak);
    meter.style.setProperty("--level", Math.min(1, level ** 0.5));
    meter.classList.toggle("high", level >= LOUD);
    if (piece.frame + piece.samples.length >= last) finish();
  }

  // Ends the recording. What was played just now has yet to arrive.
  function stop() {
    if (phase !== "recording") return;
    last = Math.min(last, Math.round((player.context.currentTime + TAIL) * RATE));
    player.pause();
    setPhase("ending");
    deadline = setTimeout(finish, TAIL * 1000 + 700); // in case nothing arrives any more
    draw();
  }

  async function finish() {
    if (!recorder) return;
    clearTimeout(deadline);
    const estimate = recorder.delay;
    recorder.close();
    recorder = null;
    player.pause();
    await player.seek(from);
    const length = Math.min(last, pieces.length ? pieces.at(-1).frame + pieces.at(-1).samples.length : 0) - first;
    const recording = length > (SHORTEST + TAIL) * RATE ? levelTake(joinPieces(pieces, first, length)) : null;
    const distorted = pieces.filter(({ peak }) => peak >= LOUD).length > 3;
    pieces = [];
    setPhase("");
    draw();
    if (closed) return;
    if (!recording) return notify("That was too short, so there is no new take.");
    if (recording.peak < SILENCE) return notify("The microphone picked up nothing. Check that it's on and that the right one is chosen.", true);
    const made = {
      song: job.id, own, number: Math.max(0, ...takes.map(({ number }) => number)) + 1, start: from, rate: state.rate, semitones: state.semitones,
      delay: clamp(estimate + correction(), 0, MAX_DELAY), estimate,
    };
    let problem = distorted ? "Part of the recording is distorted because it was too loud. Turn the microphone down for the next one." : "";
    try {
      made.id = await addTake(made, recording.samples);
    } catch (error) {
      console.error(error);
      made.samples = recording.samples; // as long as the page is open
      problem = "This browser can't keep the recording. Save it as a file before you leave the page.";
    }
    if (closed) return;
    takes.push(made);
    await select(made);
    if (problem) notify(problem, true);
  }

  // --- How late sound arrives

  async function measure() {
    if (!(await confirmDialog("Measure the delay", "Sound takes a moment to come out of your headphones and to get back in from the microphone. This finds out how long, so that your takes line up with the band. Hold your headphones against the microphone, or use loudspeakers, and turn the volume up. You'll hear eight short sounds.", "Start", "main"))) return;
    if (phase || closed) return;
    setPhase("measuring");
    player.pause();
    draw();
    let found = null;
    try {
      recorder = await Recorder.open(player.context, recall("microphone"));
      if (closed) return recorder.close();
      listMicrophones();
      found = await recorder.measure();
      if (closed) return;
      if (found === null) notify("The sounds didn't come back clearly. Turn the volume up, bring the microphone closer and try again.", true);
      else {
        remember("delay", String(found - recorder.delay));
        if (chosen) setDelay(chosen.estimate + correction());
        notify(`Your takes arrive ${Math.round(found * 1000)} ms late. That is taken into account from now on.`);
      }
    } catch (error) {
      if (!closed) explain(error);
    } finally {
      recorder?.close();
      recorder = null;
      if (!closed) setPhase("");
    }
  }

  // --- Drawing

  const recordButton = h("button", { class: "record", title: "Record yourself (R)", disabled: true, onclick: () => (phase ? stop() : start()) }, "Record");
  const meter = h("div", { class: "meter", "aria-hidden": "true", hidden: true });
  const text = h("span", { class: "loop-text", role: "status" });
  const list = h("div", { class: "row", role: "group", "aria-label": "Takes" });
  const microphone = h("select", { "aria-label": "Microphone", hidden: true, onchange: () => remember("microphone", microphone.value) });
  const timing = h("input", { type: "range", min: 0, max: MAX_DELAY * 1000, step: 5, "aria-label": "Move the take earlier, in milliseconds", oninput: () => setDelay(Number(timing.value) / 1000) });
  const timingValue = h("output", {});
  const measureButton = h("button", { class: "quiet", disabled: true, onclick: measure }, "Measure the delay");
  const row = (label, ...content) => h("div", { class: "control" }, h("span", { class: "label" }, label), h("div", { class: "row" }, ...content));
  const details = h("div", { class: "row" }, h("button", { onclick: save }, "Save as a file"), h("button", { class: "quiet", onclick: remove }, "Delete"));
  const timingRow = row("If you hear yourself too late, move your take earlier", timing, timingValue);
  const listRow = row("Your takes", list, details);

  async function listMicrophones() {
    const found = await microphones().catch(() => []);
    microphone.hidden = found.length < 2;
    microphone.replaceChildren(...found.map(({ id, label }) => h("option", { value: id }, label)));
    const wanted = recall("microphone");
    if (found.some(({ id }) => id === wanted)) microphone.value = wanted;
  }

  function setPhase(next) {
    phase = next;
    const recording = phase === "recording";
    recordButton.disabled = Boolean(phase) && !recording;
    recordButton.textContent = recording ? "Stop" : "Record";
    recordButton.setAttribute("aria-pressed", String(recording));
    meter.hidden = !recording;
    microphone.disabled = Boolean(phase);
    measureButton.hidden = Boolean(phase);
    listRow.inert = timingRow.inert = Boolean(phase);
    text.textContent = { opening: "Starting the microphone…", recording: state.loopOn ? "Recording until the end of the loop" : "Recording", ending: "Saving…", measuring: "Listening…" }[phase] ?? "";
    lock(Boolean(phase));
  }
  function drawTakes() {
    list.replaceChildren(...takes.map((take) => h("button", { class: "section", "aria-pressed": String(take === chosen), onclick: () => select(take === chosen ? null : take) }, `Take ${take.number}`)));
    listRow.hidden = !takes.length;
    details.hidden = timingRow.hidden = !chosen;
    if (chosen) drawTiming();
  }
  function drawTiming() {
    timing.value = String(chosen.delay * 1000);
    timingValue.textContent = `${Math.round(chosen.delay * 1000)} ms`;
  }

  const supported = canRecord();
  const element = h("div", { class: "recorder" },
    row("Record yourself", recordButton, meter, microphone, text, measureButton),
    listRow, timingRow,
    h("small", {}, supported ? "Use headphones, or the microphone picks up the band too. Recordings stay in this browser, until you delete them or sign out." : "Recording works only over https, and not in every browser."));
  drawTakes();

  return {
    element,
    get busy() {
      return Boolean(phase);
    },
    // Called once the song can be played.
    async ready() {
      if (!supported) return;
      listMicrophones();
      takes = await takesOf(job.id).catch((error) => (console.error(error), []));
      if (closed) return;
      drawTakes();
      recordButton.disabled = measureButton.disabled = false;
    },
    toggle: () => (phase ? stop() : start()),
    close() {
      closed = true;
      clearTimeout(deadline);
      recorder?.close();
    },
  };
}
