// Hands what the microphone picks up to the page, in one channel, together with
// the moment on the clock that the player uses too and the highest sample in any
// channel.
const PIECE = 1024;

registerProcessor("recorder", class extends AudioWorkletProcessor {
  constructor() {
    super();
    this.samples = new Float32Array(PIECE);
    this.filled = 0;
    this.peak = 0;
  }

  // Without any input yet, the channels are missing: that counts as silence.
  process([channels]) {
    const length = channels[0]?.length ?? 128;
    if (!this.filled) this.frame = currentFrame;
    for (let i = 0; i < length; i++) {
      let sum = 0;
      for (const channel of channels) {
        sum += channel[i];
        this.peak = Math.max(this.peak, Math.abs(channel[i]));
      }
      this.samples[this.filled + i] = channels.length ? sum / channels.length : 0;
    }
    this.filled += length;
    if (this.filled >= PIECE) {
      this.port.postMessage({ frame: this.frame, samples: this.samples, peak: this.peak }, [this.samples.buffer]);
      this.samples = new Float32Array(PIECE);
      this.filled = this.peak = 0;
    }
    return true;
  }
});
