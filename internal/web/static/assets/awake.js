// Keeps the screen on while somebody plays along, and for some minutes after that: with
// an instrument in their hands they can't touch it. Browsers offer this only over https.
const AFTER = 5 * 60 * 1000;

export class Awake {
  constructor(wakeLock = navigator.wakeLock, page = document, after = AFTER) {
    Object.assign(this, { wakeLock, page, after, wanted: false, playing: false, lock: null });
    this.onVisible = () => this.apply(); // the browser lets go of it when the page is hidden
    page.addEventListener("visibilitychange", this.onVisible);
  }

  set(playing) {
    if (playing === this.playing) return;
    this.playing = playing;
    clearTimeout(this.timer);
    if (playing) {
      this.wanted = true;
      this.apply();
    } else this.timer = setTimeout(() => this.stop(), this.after);
  }

  async apply() {
    if (!this.wakeLock || !this.wanted || this.asking || this.page.visibilityState !== "visible" || (this.lock && !this.lock.released)) return;
    this.asking = true;
    try {
      this.lock = await this.wakeLock.request("screen");
    } catch (error) {
      console.warn("the screen may turn off:", error.message); // such as when the battery is low
    } finally {
      this.asking = false;
    }
    if (!this.wanted) this.stop(); // it took a while
  }

  stop() {
    this.wanted = false;
    this.lock?.release().catch(() => {});
    this.lock = null;
  }

  close() {
    clearTimeout(this.timer);
    this.page.removeEventListener("visibilitychange", this.onVisible);
    this.stop();
  }
}
