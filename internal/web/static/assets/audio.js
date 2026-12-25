// Plays the stems of one song in sync, with speed, key, loop and count-in.
//
//   stems -> one volume each -> sum -+-> straight through ----+-> output
//                                    +-> pitch shifter -------+
//
// Speed comes from playing the recordings faster or slower, which also changes
// their pitch; the shifter then puts the pitch right. At normal speed and key
// the shifter is left out completely, so nothing touches the sound.
import SignalsmithStretch from "./vendor/signalsmith-stretch-1.3.2.mjs";
import { countIn, gains, pitchCorrection, songPosition } from "./math.js";

const RATE = 44100;
// Load the worklet from its own file. By default the library builds it from a
// string, which the page's security policy rightly forbids.
SignalsmithStretch.moduleUrl = new URL("./vendor/signalsmith-stretch-1.3.2.mjs", import.meta.url).href;

async function makeShifter(context) {
  const node = await SignalsmithStretch(context, { numberOfInputs: 1, numberOfOutputs: 1, outputChannelCount: [2] });
  return { node, latency: await node.latency() };
}

// The part of the graph that playing and exporting share.
class Graph {
  constructor(context, buffers, shifter) {
    this.context = context;
    this.buffers = buffers;
    this.shifter = shifter;
    this.latency = shifter ? shifter.latency : 0;
    this.output = context.createGain();
    this.output.connect(context.destination);
    this.sum = context.createGain();
    if (shifter) this.sum.connect(shifter.node).connect(this.output);
    else this.sum.connect(this.output);
    this.volumes = buffers.map(() => {
      const volume = context.createGain();
      volume.connect(this.sum);
      return volume;
    });
    this.sources = [];
    this.clicks = [];
  }

  setVolumes(levels, soft) {
    levels.forEach((level, i) => {
      const gain = this.volumes[i].gain;
      if (soft) gain.setTargetAtTime(level, this.context.currentTime, 0.015);
      else gain.value = level;
    });
  }

  // Starts the stems at context time `when`. They are heard `latency` later.
  start(when, { offset, rate, semitones, loop, length }) {
    this.shifter?.node.schedule({ active: true, outputTime: 0, output: 0, semitones: pitchCorrection(rate, semitones) });
    this.sources = this.buffers.map((buffer, i) => {
      if (!buffer) return null;
      const source = new AudioBufferSourceNode(this.context, { buffer, playbackRate: rate });
      if (loop && offset < loop.end) Object.assign(source, { loop: true, loopStart: loop.start, loopEnd: loop.end });
      source.connect(this.volumes[i]);
      if (length === undefined) source.start(when, offset);
      else source.start(when, offset, length);
      return source;
    });
  }

  click(when, accent) {
    if (when < 0) return;
    const tone = new OscillatorNode(this.context, { frequency: accent ? 1760 : 1320 });
    const envelope = new GainNode(this.context, { gain: 0 });
    envelope.gain.setValueAtTime(0.5, when);
    envelope.gain.exponentialRampToValueAtTime(0.001, when + 0.05);
    tone.connect(envelope).connect(this.output);
    tone.start(when);
    tone.stop(when + 0.06);
    this.clicks.push(tone);
  }

  stop() {
    for (const node of [...this.sources, ...this.clicks]) {
      try {
        node?.stop();
        node?.disconnect();
      } catch {
        // It had not started, or had already ended.
      }
    }
    this.sources = [];
    this.clicks = [];
  }

  disconnect() {
    this.stop();
    this.output.disconnect();
    this.sum.disconnect();
    this.shifter?.node.disconnect(); // it is used again by the next graph
  }
}

export class Player {
  // `state` is shared with the page: {tracks, rate, semitones, loop, loopOn,
  // beats, bpm, firstBeat}.
  constructor(duration, state) {
    this.duration = duration;
    this.state = state;
    this.context = new AudioContext({ sampleRate: RATE, latencyHint: "interactive" });
    this.buffers = state.tracks.map(() => null);
    this.offset = 0;
    this.playing = false;
    this.token = 0;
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
    return this.state.rate !== 1 || this.state.semitones !== 0;
  }

  get position() {
    if (!this.playing) return this.offset;
    return songPosition(this.anchor.offset, this.context.currentTime - this.anchor.heard, this.anchor.rate, this.anchor.loop, this.duration);
  }

  // Beats left before the music starts, or 0.
  get counting() {
    if (!this.playing) return 0;
    const now = this.context.currentTime;
    return this.anchor.heard > now ? this.anchor.clicks.filter((time) => time > now - 0.05).length : 0;
  }

  async play({ count = true } = {}) {
    const token = ++this.token;
    await this.context.resume();
    const shifted = this.needsShifter;
    if (shifted && !this.shifter) this.shifter = await makeShifter(this.context);
    if (token !== this.token) return; // paused or changed while waiting

    this.graph?.disconnect();
    this.graph = new Graph(this.context, this.buffers, shifted ? this.shifter : null);
    this.graph.setVolumes(gains(this.state.tracks));

    const { rate, semitones, beats, bpm, firstBeat } = this.state;
    const loop = this.activeLoop;
    if (loop && this.offset >= loop.end) this.offset = loop.start;
    if (!loop && this.offset >= this.duration - 0.05) this.offset = 0;
    const lead = countIn({ position: this.offset, bpm, firstBeat, beats: count ? beats : 0, rate });
    const heard = this.context.currentTime + Math.max(0.05 + this.graph.latency, 0.1 + lead.wait);
    this.graph.start(heard - this.graph.latency, { offset: this.offset, rate, semitones, loop });
    const clicks = lead.clicks.map((time) => heard + time);
    clicks.forEach((time, i) => this.graph.click(time, i === 0));
    this.anchor = { offset: this.offset, heard, rate, loop, clicks };
    this.playing = true;
  }

  pause() {
    this.token++;
    if (!this.playing) return;
    this.offset = this.position;
    this.playing = false;
    this.graph.stop();
  }

  // Continues from the same place with changed settings.
  async restart() {
    if (!this.playing) return;
    this.offset = this.position;
    await this.play({ count: false });
  }

  async seek(position) {
    this.offset = Math.min(Math.max(position, 0), this.duration);
    if (this.playing) await this.play({ count: false });
  }

  applyVolumes() {
    this.graph?.setVolumes(gains(this.state.tracks), true);
  }

  // Speed and key. Without a restart when the shifter is already running, so
  // that dragging the slider sounds smooth.
  async applyPitch() {
    if (!this.playing) return;
    if (this.needsShifter !== Boolean(this.graph.shifter) || this.counting) return this.restart();
    if (!this.graph.shifter) return;
    const { rate, semitones } = this.state;
    const when = this.context.currentTime + 0.02;
    const heard = when + this.graph.latency;
    const { anchor } = this;
    const offset = songPosition(anchor.offset, heard - anchor.heard, anchor.rate, anchor.loop, this.duration);
    this.graph.sources.forEach((source) => source?.playbackRate.setValueAtTime(rate, when));
    this.graph.shifter.node.schedule({ active: true, outputTime: heard, output: heard, semitones: pitchCorrection(rate, semitones) });
    // Until the change is heard, the position is slightly ahead: not noticeable.
    this.anchor = { ...anchor, offset, heard, rate };
  }

  // Renders the current mix, or only the loop, to a stereo buffer.
  async render({ loopOnly, count }) {
    const { rate, semitones, beats, bpm, firstBeat, loop, tracks } = this.state;
    const offset = loopOnly && loop ? loop.start : 0;
    const length = loopOnly && loop ? loop.end - loop.start : this.duration;
    const lead = countIn({ position: offset, bpm, firstBeat, beats: count ? beats : 0, rate });
    const total = lead.wait + length / rate + 0.05;

    const probe = this.needsShifter ? (this.shifter ??= await makeShifter(this.context)).latency : 0;
    const context = new OfflineAudioContext(2, Math.ceil((total + probe) * RATE), RATE);
    const graph = new Graph(context, this.buffers, this.needsShifter ? await makeShifter(context) : null);
    graph.setVolumes(gains(tracks));
    graph.start(lead.wait, { offset, rate, semitones, loop: null, length });
    lead.clicks.forEach((time, i) => graph.click(graph.latency + lead.wait + time, i === 0));
    const rendered = await context.startRendering();
    // Cut off the silence that the shifter puts first.
    const skip = Math.round(graph.latency * RATE);
    const end = skip + Math.ceil(total * RATE);
    return [0, 1].map((channel) => rendered.getChannelData(channel).subarray(skip, end));
  }

  async close() {
    this.token++;
    this.playing = false;
    this.graph?.disconnect();
    this.buffers = [];
    await this.context.close();
  }
}
