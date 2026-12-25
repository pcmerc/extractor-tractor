// Remembers how a song is practised: for the user's own songs on the server, so
// that it is the same on all their devices, and for songs behind a link in this
// browser until signing out.
import { api } from "./dom.js";

const DELAY = 1500; // moving a slider should not send a request for every step

function stored(key) {
  try {
    return JSON.parse(localStorage.getItem(key)) ?? {};
  } catch {
    return {};
  }
}

export class Memory {
  constructor(job, base, own) {
    this.path = own ? `${base}/practice` : null;
    this.base = base;
    this.key = `song:${job.id}`;
    const old = stored(this.key); // also for own songs, from before the server kept it
    this.player = job.practice?.player ?? old;
    this.sections = job.practice?.sections ?? (Array.isArray(old.sections) ? old.sections : []);
    this.onHide = () => document.visibilityState === "hidden" && this.flush();
    document.addEventListener("visibilitychange", this.onHide);
  }

  // Saves the settings of the player soon.
  savePlayer(settings) {
    if (!this.path) {
      localStorage.setItem(this.key, JSON.stringify({ ...settings, sections: this.sections }));
      return;
    }
    this.waiting = settings;
    this.timer ??= setTimeout(() => this.flush(), DELAY);
  }

  // Sends what is waiting. The page may be about to go away.
  flush() {
    clearTimeout(this.timer);
    this.timer = undefined;
    if (!this.waiting) return;
    const player = this.waiting;
    this.waiting = null;
    // Not worth a message: the next change tries again.
    api("PATCH", this.path, { player }, { keepalive: true }).catch((error) => console.warn("saving the settings failed:", error.message));
  }

  // Saves the sections now, or throws.
  async saveSections(sections) {
    if (this.path) await api("PATCH", this.path, { sections });
    else localStorage.setItem(this.key, JSON.stringify({ ...stored(this.key), sections }));
    this.sections = sections;
  }

  // Gets the sections that were changed on another device.
  async refresh() {
    if (this.path) this.sections = (await api("GET", this.base)).practice?.sections ?? [];
    return this.sections;
  }

  close() {
    document.removeEventListener("visibilitychange", this.onHide);
    this.flush();
  }
}
