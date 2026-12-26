// The microphone, or whatever else is plugged in. What it picks up is only handed
// to the page and never sent anywhere.
import { chirp, commonDelay, joinPieces } from "./math.js";

const SOUNDS = 8;
const APART = 0.5; // seconds between two of them
const REACH = 0.45;

export const canRecord = () => Boolean(navigator.mediaDevices?.getUserMedia && window.AudioWorkletNode);

export class Recorder {
  // Asks for the microphone if necessary. It is on until close() is called.
  static async open(context, device) {
    // The browser's improvements are made for calls and ruin music.
    const audio = { echoCancellation: false, noiseSuppression: false, autoGainControl: false };
    if (device) audio.deviceId = device; // or another one, if it isn't plugged in
    const recorder = new Recorder();
    recorder.stream = await navigator.mediaDevices.getUserMedia({ audio });
    try {
      await context.resume();
      await context.audioWorklet.addModule(new URL("./record-worklet.js", import.meta.url).href);
      recorder.context = context;
      recorder.source = context.createMediaStreamSource(recorder.stream);
      recorder.node = new AudioWorkletNode(context, "recorder", { numberOfOutputs: 1 });
      recorder.node.port.onmessage = ({ data }) => recorder.onpiece?.(data);
      recorder.source.connect(recorder.node).connect(context.destination); // silent, but it has to lead somewhere
    } catch (error) {
      recorder.close();
      throw error;
    }
    recorder.track.addEventListener("ended", () => recorder.onend?.());
    return recorder;
  }

  get track() {
    return this.stream.getAudioTracks()[0];
  }

  // How late a recording is, in seconds, as far as the browser knows: the way to
  // the ear and the way from the microphone.
  get delay() {
    const { baseLatency, outputLatency } = this.context;
    return (baseLatency || 0) + (outputLatency || 0) + (this.track.getSettings().latency || 0.02);
  }

  // Plays a few sounds and listens for them. Returns how late they come back, in
  // seconds, or null when they can't be heard.
  async measure() {
    const { context } = this;
    const { sampleRate } = context;
    const sound = chirp(sampleRate);
    const buffer = new AudioBuffer({ length: sound.length, sampleRate });
    buffer.copyToChannel(sound, 0);
    const pieces = [];
    this.onpiece = (piece) => pieces.push(piece);
    const first = Math.round((context.currentTime + 0.7) * sampleRate); // some microphones need a moment
    const starts = Array.from({ length: SOUNDS }, (_, i) => Math.round(i * APART * sampleRate));
    for (const start of starts) {
      const source = new AudioBufferSourceNode(context, { buffer });
      source.connect(context.destination);
      source.start((first + start) / sampleRate);
    }
    await new Promise((resolve) => setTimeout(resolve, (0.7 + SOUNDS * APART + 0.2) * 1000));
    this.onpiece = null;
    const recorded = joinPieces(pieces, first, Math.round(SOUNDS * APART * sampleRate));
    const delay = commonDelay(recorded, sound, starts, Math.round(REACH * sampleRate), 0.008 * sampleRate);
    return delay === null ? null : delay / sampleRate;
  }

  close() {
    this.onpiece = this.onend = null;
    this.stream.getTracks().forEach((track) => track.stop());
    this.source?.disconnect();
    this.node?.disconnect();
    this.node?.port.close();
  }
}

// The microphones to choose from. Browsers name them only once one was used.
export async function microphones() {
  const devices = await navigator.mediaDevices.enumerateDevices();
  return devices.filter(({ kind, deviceId, label }) => kind === "audioinput" && deviceId && label).map(({ deviceId, label }) => ({ id: deviceId, label }));
}
