// Uploads songs one after another. A user can only have a few songs in progress,
// so the rest wait here for their turn, also while other pages are open.
import { api, ApiError } from "./dom.js";

const CHECK = 5000; // how often to look for a free place
const BUSY = 30000; // how long to wait when the server refuses one

export class Uploads {
  constructor(limits, onChange) {
    this.limits = limits;
    this.onChange = onChange; // called with true when a song has arrived
    this.items = []; // {file, model, state: "waiting", "sending" or "failed", fraction, message}
    this.warn = (event) => event.preventDefault(); // the browser then asks before leaving
  }

  add(files, model) {
    for (const file of files) {
      const item = { file, model, state: "waiting", fraction: 0, message: "" };
      if (file.size > this.limits.upload_mb * 1048576) Object.assign(item, { state: "failed", final: true, message: `That file is larger than ${this.limits.upload_mb} MB.` });
      this.items.push(item);
    }
    this.changed();
    this.run();
  }

  retry(item) {
    Object.assign(item, { state: "waiting", fraction: 0, message: "" });
    this.changed();
    this.run();
  }

  remove(item) {
    this.items = this.items.filter((one) => one !== item);
    if (item.state === "sending") this.request?.abort();
    this.changed();
  }

  stop() {
    this.items = [];
    this.request?.abort();
    this.changed();
  }

  get pending() {
    return this.items.filter((item) => item.state !== "failed");
  }

  changed(arrived = false) {
    if (this.pending.length) addEventListener("beforeunload", this.warn);
    else removeEventListener("beforeunload", this.warn);
    this.onChange(arrived);
  }

  async run() {
    if (this.running) return;
    this.running = true;
    try {
      while (this.pending.length) await this.next(this.pending[0]);
    } finally {
      this.running = false;
    }
  }

  async next(item) {
    try {
      if (!(await this.free())) {
        if (item.message !== "wait") {
          item.message = "wait";
          this.changed();
        }
        return void (await pause(CHECK));
      }
      if (!this.items.includes(item)) return;
      Object.assign(item, { state: "sending", message: "" });
      this.changed();
      await this.send(item);
      this.items = this.items.filter((one) => one !== item);
      this.changed(true);
    } catch (error) {
      if (!this.items.includes(item)) return; // removed meanwhile
      if (error.code === "busy") {
        Object.assign(item, { state: "waiting", fraction: 0, message: "wait" });
        this.changed();
        return void (await pause(BUSY));
      }
      // When an allowance is used up, the others would fail as well.
      const all = ["quota", "full"].includes(error.code) || error.status === 401 || !error.status;
      for (const one of all ? this.pending : [item]) Object.assign(one, { state: "failed", message: error.message });
      this.changed();
    }
  }

  async free() {
    const jobs = await api("GET", "/api/jobs");
    return jobs.filter((job) => job.state === "queued" || job.state === "running").length < this.limits.active;
  }

  // XMLHttpRequest, because fetch cannot report upload progress.
  send(item) {
    return new Promise((resolve, reject) => {
      const request = (this.request = new XMLHttpRequest());
      request.upload.onprogress = (event) => {
        if (!event.lengthComputable) return;
        item.fraction = event.loaded / event.total;
        item.onProgress?.();
      };
      request.onload = () => {
        if (request.status === 201) return resolve();
        let body = null;
        try {
          body = JSON.parse(request.responseText);
        } catch {
          // Not from our server; the general message will do.
        }
        reject(new ApiError(request.status, body));
      };
      request.onerror = () => reject(new ApiError(0, { message: "The upload was interrupted." }));
      request.onabort = () => reject(new ApiError(0, { message: "The upload was cancelled." }));
      request.open("POST", `/api/jobs?${new URLSearchParams({ model: item.model, name: item.file.name })}`);
      request.send(item.file);
    });
  }
}

const pause = (time) => new Promise((resolve) => setTimeout(resolve, time));
