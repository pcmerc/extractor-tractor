// Remembers how a song is practised: for the user's own songs on the server, so
// that it is the same on all their devices, and for songs behind a link in this
// browser until signing out.
import { api } from "./dom.js";
import { isTransposing } from "./music.js";

const DELAY = 1500; // moving a slider should not send a request for every step

function stored(key) {
  try {
    return JSON.parse(localStorage.getItem(key)) ?? {};
  } catch {
    return {};
  }
}

// Small settings of this device. Some browsers forbid storing anything.
export function recall(key) {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}
export function remember(key, value) {
  try {
    localStorage.setItem(key, value);
  } catch (error) {
    console.warn("not remembered:", error.message);
  }
}

// A trumpet stays a trumpet: the instrument that was chosen last is where a new
// song starts, on this device. A capo is not, because it depends on the song.
export const usualInstrument = () => recall("instrument") ?? "";
export function rememberInstrument(instrument) {
  if (instrument === "" || isTransposing(instrument)) remember("instrument", instrument);
}

export class Memory {
  constructor(job, base, own) {
    this.path = own ? `${base}/practice` : null;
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
  async flush() {
    clearTimeout(this.timer);
    this.timer = undefined;
    if (!this.waiting) return;
    const player = this.waiting;
    this.waiting = null;
    // Not worth a message: the next change tries again.
    await api("PATCH", this.path, { player }, { keepalive: true }).catch((error) => console.warn("saving the settings failed:", error.message));
  }

  // Saves the sections now, or throws.
  async saveSections(sections) {
    if (this.path) await api("PATCH", this.path, { sections });
    else localStorage.setItem(this.key, JSON.stringify({ ...stored(this.key), sections }));
    this.sections = sections;
  }

  // Takes over the sections of a song that was loaded again, in case they were
  // changed on another device.
  refresh(job) {
    this.sections = job.practice?.sections ?? [];
  }

  close() {
    document.removeEventListener("visibilitychange", this.onHide);
    this.flush();
  }
}
