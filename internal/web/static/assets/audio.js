// Plays the stems of one song in sync, with speed, key, loop, count-in,
// metronome and speed trainer.
//
//   stems -> one volume each -> sum -+-> straight through ----+-> output
//                                    +-> pitch shifter -------+
//   take, a recording of the player -+-> straight through ----+
//                                    +-> its own shifter -----+
//
//   clicks -> their volume -> output
//
// Speed comes from playing the recordings faster or slower, which also changes
// their pitch; the shifter then puts the pitch right. At normal speed and key
// the shifter is left out completely, so nothing touches the sound. The same goes
// for a take at the speed and in the key at which it was recorded.
import SignalsmithStretch from "./vendor/signalsmith-stretch-1.3.2.mjs";
import { countIn, gains, heardBeats, nextSpeed, passes, pitchCorrection, songPosition } from "./math.js";

export const RATE = 44100;
export const MAX_DELAY = 0.5; // seconds that a take can be late
// How many seconds of clicks are planned in advance. Browsers slow the timers of
// hidden pages down to one call a second.
const AHEAD = 1.5;
const FADE = 0.005;
// Load the worklet from its own file. By default the library builds it from a
// string, which the page's security policy rightly forbids.
SignalsmithStretch.moduleUrl = new URL("./vendor/signalsmith-stretch-1.3.2.mjs", import.meta.url).href;

async function makeShifter(context) {
  const node = await SignalsmithStretch(context, { numberOfInputs: 1, numberOfOutputs: 1, outputChannelCount: [2] });
  return { node, latency: await node.latency() };
}

function beep(context, output, when, accent) {
  const tone = new OscillatorNode(context, { frequency: accent ? 1760 : 1320 });
  const envelope = new GainNode(context, { gain: 0 });
  envelope.gain.setValueAtTime(1, when);
  envelope.gain.exponentialRampToValueAtTime(0.002, when + 0.05);
  tone.connect(envelope).connect(output);
  tone.start(when);
  tone.stop(when + 0.06);
  return tone;
}

// Whether a take needs a shifter to go with the band.
const shifted = (take, rate, semitones) => Boolean(take) && (take.rate !== rate || take.semitones !== semitones);

// Makes the buffer from which a take is played. It begins where the song does, so
// that it can be used like a stem; the seconds in it are those of the recording,
// at the speed at which the band played. The end leaves room for the delay.
export function takeBuffer({ start, rate }, samples, duration) {
  const buffer = new AudioBuffer({ length: Math.ceil((duration / rate + MAX_DELAY) * RATE), sampleRate: RATE });
  const channel = buffer.getChannelData(0);
  const at = Math.round((start / rate) * RATE);
  for (let i = Math.min(samples.length, channel.length - at) - 1; i >= 0; i--) channel[at + i] = samples[i] / 32768;
  return buffer;
}

// The part of the graph that playing and exporting share. `take` is null or
// {buffer, rate, semitones, delay}; its volume is the last one.
class Graph {
  constructor(context, buffers, shifter, take, takeShifter) {
    this.context = context;
    this.buffers = buffers;
    this.take = take;
    this.shifter = shifter;
    this.takeShifter = takeShifter;
    this.shifters = [shifter, takeShifter].filter(Boolean);
    this.latency = Math.max(0, ...this.shifters.map((one) => one.latency));
    this.output = context.createGain();
    this.output.connect(context.destination);
    this.sum = this.join(shifter);
    this.takeSum = this.join(takeShifter);
    this.volumes = [...buffers.map(() => this.sum), this.takeSum].map((sum) => {
      const volume = context.createGain();
      volume.connect(sum);
      return volume;
    });
    this.sources = [];
  }

  join(shifter) {
    const sum = this.context.createGain();
    if (shifter) sum.connect(shifter.node).connect(this.output);
    else sum.connect(this.output);
    return sum;
  }

  setVolumes(levels, soft) {
    levels.forEach((level, i) => {
      const gain = this.volumes[i].gain;
      if (soft) gain.setTargetAtTime(level, this.context.currentTime, 0.015);
      else gain.value = level;
    });
  }

  // Starts everything so that it is heard at context time `heard`, which has to
  // be at least `latency` away.
  start(heard, { offset, rate, semitones, loop, length }) {
    this.shift(0, rate, semitones);
    // `place` turns a time in the song into one in the buffer, where a second of
    // the song lasts `scale`.
    const play = (buffer, volume, shifter, playbackRate, scale = 1, place = (time) => time) => {
      if (!buffer) return null;
      const source = new AudioBufferSourceNode(this.context, { buffer, playbackRate });
      if (loop && offset < loop.end) Object.assign(source, { loop: true, loopStart: place(loop.start), loopEnd: place(loop.end) });
      source.connect(volume);
      const when = heard - (shifter?.latency ?? 0);
      if (length === undefined) source.start(when, place(offset));
      else source.start(when, place(offset), length * scale);
      return source;
    };
    this.sources = this.buffers.map((buffer, i) => play(buffer, this.volumes[i], this.shifter, rate));
    const { take } = this;
    this.takeSource = take && play(take.buffer, this.volumes.at(-1), this.takeShifter, rate / take.rate, 1 / take.rate, (time) => time / take.rate + take.delay);
  }

  // Sets the shifters for what is heard from context time `heard` on, or 0 for
  // everything.
  shift(heard, rate, semitones) {
    const set = (shifter, amount) => shifter?.node.schedule({ active: true, outputTime: heard, output: heard, semitones: amount });
    set(this.shifter, pitchCorrection(rate, semitones));
    set(this.takeShifter, this.take && pitchCorrection(rate / this.take.rate, semitones - this.take.semitones));
  }

  setRate(when, rate) {
    this.sources.forEach((source) => source?.playbackRate.setValueAtTime(rate, when));
    this.takeSource?.playbackRate.setValueAtTime(rate / this.take.rate, when);
  }

  // Becomes silent or audible just before time `when`.
  fade(when, audible) {
    const { gain } = this.output;
    gain.value = audible ? 0 : 1;
    gain.setValueAtTime(audible ? 0 : 1, when - FADE);
    gain.linearRampToValueAtTime(audible ? 1 : 0, when);
  }

  disconnect() {
    for (const source of [...this.sources, this.takeSource]) {
      source?.stop(); // or a loop would go on unheard for ever
      source?.disconnect();
    }
    this.output.disconnect();
    this.sum.disconnect();
    this.takeSum.disconnect();
    this.shifters.forEach(({ node }) => node.disconnect()); // they are used again by the next graph
  }
}

export class Player {
  // `state` is shared with the page: {tracks, rate, shift, loop, loopOn, beats,
  // grid, metronome, click, trainer: {on, to, step, every}}. `shift` is how much
  // higher than recorded the song sounds, in semitones and parts of them. The speed
  // trainer changes `rate`; everything else is only read. The last of the tracks
  // is for the take.
  constructor(duration, state) {
    this.duration = duration;
    this.state = state;
    this.context = new AudioContext({ sampleRate: RATE, latencyHint: "interactive" });
    this.buffers = state.tracks.slice(0, -1).map(() => null);
    this.take = null;
    this.until = null; // where to stop, while a take is being recorded
    this.offset = 0;
    this.playing = false;
    this.token = 0;
    this.shifters = [];
    // What is playing now and, shortly before the speed trainer goes on, what
    // comes next. The pitch shifter can't change at an exact moment in the
    // future, so every speed gets a graph of its own.
    this.runs = []; // {graph, anchor: {offset, heard, rate, loop, passes}}
    this.passes = 0; // of the loop at this speed, before `offset`
    this.clicks = []; // {time, tone, lead}
    this.clickVolume = this.context.createGain();
    this.clickVolume.connect(this.context.destination);
    this.applyClick();
  }

  async load(index, url, signal) {
    const response = await fetch(url, { signal });
    if (!response.ok) throw new Error(`loading a track failed (${response.status})`);
    this.buffers[index] = await this.context.decodeAudioData(await response.arrayBuffer());
    if (this.playing) await this.restart();
    return this.buffers[index];
  }

  get activeLoop() {
    return this.state.loopOn ? this.state.loop : null;
  }

  get needsShifter() {
    return this.state.rate !== 1 || this.state.shift !== 0;
  }

  get position() {
    if (!this.playing) return this.offset;
    this.advance();
    const { offset, heard, rate, loop } = this.runs[0].anchor;
    return songPosition(offset, this.context.currentTime - heard, rate, loop, this.until ?? this.duration);
  }

  // How often the loop has been played at this speed.
  get passesDone() {
    if (!this.playing) return this.passes;
    this.advance();
    const { offset, heard, rate, loop, passes: before } = this.runs[0].anchor;
    return before + passes(offset, this.context.currentTime - heard, rate, loop);
  }

  // Beats left before the music starts, or 0.
  get counting() {
    const now = this.context.currentTime;
    return this.playing && this.runs[0].anchor.heard > now ? this.clicks.filter((click) => click.lead && click.time > now - 0.05).length : 0;
  }

  // Plays from the current position after counting `beats`. For a recording it
  // plays once until time `until`, without the take, and after a pause of at least
  // `wait` seconds. Returns the context time at which the song starts, or null
  // when it was paused or changed meanwhile.
  async play({ beats = this.state.beats, until = null, wait = 0 } = {}) {
    const token = ++this.token;
    await this.context.resume();
    const take = until === null ? this.take : null;
    const wanted = this.state.trainer.on ? (take ? 4 : 2) : this.needsShifter + shifted(take, this.state.rate, this.state.shift);
    while (this.shifters.length < wanted) this.shifters.push(await makeShifter(this.context));
    if (token !== this.token) return null;

    this.clear();
    this.until = until;
    const { rate, shift: semitones, grid } = this.state;
    const loop = until === null ? this.activeLoop : null;
    if (loop && this.offset >= loop.end) this.offset = loop.start;
    if (!loop && this.offset >= this.duration - 0.05) this.offset = 0;
    const graph = this.build(rate);
    const lead = countIn({ position: this.offset, grid, count: beats, rate });
    const heard = this.context.currentTime + Math.max(0.05 + graph.latency, 0.1 + lead.wait, wait);
    graph.start(heard, { offset: this.offset, rate, semitones, loop, length: until === null ? undefined : until - this.offset });
    this.runs = [{ graph, anchor: { offset: this.offset, heard, rate, loop, passes: this.passes } }];
    lead.clicks.forEach((time, i) => this.click(heard + time, { accent: i === 0, lead: true }));
    this.clicked = heard - 0.001;
    this.playing = true;
    this.timer = setInterval(() => this.plan(), 250);
    this.plan();
    return heard;
  }

  // The graph for playing at a speed, with shifters that no run is using, or null
  // when there are none left.
  build(rate) {
    const { shift: semitones, tracks } = this.state;
    const free = this.shifters.filter((one) => !this.runs.some(({ graph }) => graph.shifters.includes(one)));
    const take = this.until === null ? this.take : null;
    const shifter = rate !== 1 || semitones !== 0 ? free.pop() : null;
    const takeShifter = shifted(take, rate, semitones) ? free.pop() : null;
    if (shifter === undefined || takeShifter === undefined) return null;
    const graph = new Graph(this.context, this.buffers, shifter, take, takeShifter);
    graph.setVolumes(gains(tracks));
    return graph;
  }

  // Goes over to the next run once it is heard.
  advance() {
    while (this.runs[1]?.anchor.heard <= this.context.currentTime) {
      this.runs.shift().graph.disconnect();
      this.state.rate = this.runs[0].anchor.rate;
    }
  }

  // Prepares what will be heard soon.
  plan() {
    this.advance();
    this.planStep();
    if (!this.state.metronome) return;
    const now = this.context.currentTime;
    this.runs.forEach(({ anchor }, i) => {
      const until = Math.min(now + AHEAD, this.runs[i + 1]?.anchor.heard - 0.001 || Infinity);
      for (const time of heardBeats(this.state.grid, anchor, this.clicked, until, this.until ?? this.duration)) {
        if (time > now && !(time - this.clicks.at(-1)?.time < 0.08)) this.click(time);
      }
      this.clicked = Math.max(this.clicked, until);
    });
  }

  // The next step of the speed trainer: when the loop has been played often
  // enough, a faster run takes over exactly where it starts again.
  planStep() {
    const { trainer, shift: semitones } = this.state;
    const { graph: current, anchor } = this.runs[0];
    const { loop } = anchor;
    if (!trainer.on || this.runs.length > 1 || !loop || anchor.offset >= loop.end || anchor.rate >= trainer.to) return;
    const rate = nextSpeed(anchor.rate, trainer);
    const now = this.context.currentTime;
    const pass = (loop.end - loop.start) / anchor.rate;
    let heard = anchor.heard + (loop.end - anchor.offset) / anchor.rate + Math.max(0, trainer.every - anchor.passes - 1) * pass;
    // A shifter needs a moment to let go of what it played last.
    const earliest = now + (this.shifters[0]?.latency ?? 0) + 0.3;
    if (heard < earliest) heard += Math.ceil((earliest - heard) / pass) * pass;
    // Later than the clicks are planned, so that they know the new speed.
    if (heard > now + AHEAD + 1) return;
    const graph = this.build(rate);
    if (!graph) return;
    graph.fade(heard, true);
    current.fade(heard, false);
    graph.start(heard, { offset: loop.start, rate, semitones, loop });
    this.runs.push({ graph, anchor: { offset: loop.start, heard, rate, loop, passes: 0 } });
    this.dropClicks(heard - 0.001);
  }

  click(time, { accent = false, lead = false } = {}) {
    this.clicks = this.clicks.filter((click) => click.time > this.context.currentTime - 1);
    this.clicks.push({ time, lead, tone: beep(this.context, this.clickVolume, time, accent) });
  }

  // Forgets the clicks of the metronome from time `from` on.
  dropClicks(from) {
    this.clicks = this.clicks.filter((click) => {
      if (click.lead || click.time < from) return true;
      click.tone.disconnect();
      return false;
    });
    this.clicked = Math.min(this.clicked, from);
  }

  clear() {
    clearInterval(this.timer);
    this.runs.forEach(({ graph }) => graph.disconnect());
    this.clicks.forEach(({ tone }) => tone.disconnect());
    this.runs = [];
    this.clicks = [];
  }

  pause() {
    this.token++;
    if (!this.playing) return;
    this.remember();
    this.playing = false;
    this.until = null;
    this.clear();
  }

  remember() {
    this.passes = this.passesDone;
    this.offset = this.position;
  }

  // Continues from the same place with changed settings. A recording goes on as it
  // is, or it would no longer fit the song.
  async restart() {
    if (!this.playing || this.until !== null) return;
    this.remember();
    await this.play({ beats: 0 });
  }

  // Chooses the take to play along, or null. See Graph.
  async setTake(take) {
    this.take = take;
    await this.restart();
  }

  async seek(position) {
    if (this.playing) this.remember();
    this.offset = Math.min(Math.max(position, 0), this.duration);
    if (this.playing) await this.play({ beats: 0 });
  }

  // Starts counting the passes of the loop again.
  forgetPasses() {
    if (this.playing) this.runs[0].anchor.passes -= this.passesDone;
    this.passes = 0;
  }

  applyVolumes() {
    this.runs.forEach(({ graph }) => graph.setVolumes(gains(this.state.tracks), true));
  }

  // Metronome on or off, and the volume of all clicks.
  applyClick() {
    this.clickVolume.gain.value = this.state.click ** 2;
    if (!this.playing) return;
    this.dropClicks(this.context.currentTime);
    this.clicked = Math.max(this.context.currentTime + 0.02, this.runs[0].anchor.heard - 0.001);
    this.plan();
  }

  // Speed and key. Without a restart when the shifter is already running, so
  // that dragging the slider sounds smooth.
  async applyPitch() {
    if (!this.playing) return;
    this.advance();
    const { graph, anchor } = this.runs[0];
    const { rate, shift: semitones } = this.state;
    if (this.needsShifter !== Boolean(graph.shifter) || shifted(graph.take, rate, semitones) !== Boolean(graph.takeShifter) || this.counting || this.runs.length > 1) return this.restart();
    if (!graph.shifter && !graph.takeShifter) return;
    const when = this.context.currentTime + 0.02;
    const heard = when + graph.latency;
    const elapsed = heard - anchor.heard;
    const offset = songPosition(anchor.offset, elapsed, anchor.rate, anchor.loop, this.duration);
    graph.setRate(when, rate);
    graph.shift(heard, rate, semitones);
    // Until the change is heard, the position is slightly ahead: not noticeable.
    this.runs[0].anchor = { ...anchor, offset, heard, rate, passes: anchor.passes + passes(anchor.offset, elapsed, anchor.rate, anchor.loop) };
    this.dropClicks(heard);
    this.plan();
  }

  // Renders the current mix, or only the loop, to a stereo buffer.
  async render({ loopOnly, count }) {
    const { rate, shift: semitones, beats, grid, metronome, click, loop, tracks } = this.state;
    const offset = loopOnly && loop ? loop.start : 0;
    const length = loopOnly && loop ? loop.end - loop.start : this.duration;
    const lead = countIn({ position: offset, grid, count: count ? beats : 0, rate });
    const total = lead.wait + length / rate + 0.05;

    const takeNeeds = shifted(this.take, rate, semitones);
    if ((this.needsShifter || takeNeeds) && !this.shifters.length) this.shifters.push(await makeShifter(this.context));
    const probe = this.needsShifter || takeNeeds ? this.shifters[0].latency : 0;
    const context = new OfflineAudioContext(2, Math.ceil((total + probe) * RATE), RATE);
    const graph = new Graph(context, this.buffers, this.needsShifter ? await makeShifter(context) : null, this.take, takeNeeds ? await makeShifter(context) : null);
    graph.setVolumes(gains(tracks));
    const heard = graph.latency + lead.wait;
    graph.start(heard, { offset, rate, semitones, loop: null, length });
    const clickVolume = new GainNode(context, { gain: click ** 2 });
    clickVolume.connect(context.destination);
    lead.clicks.forEach((time, i) => beep(context, clickVolume, heard + time, i === 0));
    if (metronome) {
      const anchor = { offset, heard, rate, loop: null };
      heardBeats(grid, anchor, heard - 0.001, heard + length / rate - 0.001, this.duration).forEach((time) => beep(context, clickVolume, time, false));
    }
    const rendered = await context.startRendering();
    // Cut off the silence that the shifter puts first.
    const skip = Math.round(graph.latency * RATE);
    const end = skip + Math.ceil(total * RATE);
    return [0, 1].map((channel) => rendered.getChannelData(channel).subarray(skip, end));
  }

  async close() {
    this.token++;
    this.playing = false;
    this.clear();
    this.buffers = [];
    this.take = null;
    await this.context.close();
  }
}
