// Bringing songs from older versions up to date, without uploading them again.
import { api, h } from "./dom.js";

// What a newer version adds to a song, for people.
export function additions(job) {
  const guitar = job.stems.some((stem) => stem.name === "guitar") && !job.parts?.length && !job.unsplit;
  return [
    !job.key && "chords",
    !job.bars && Boolean(job.beats?.length) && "bars for a chord chart",
    !job.suggested?.length && "suggested sections",
    job.tuning === undefined && "the tuning",
    guitar && "the guitar in two parts",
  ].filter(Boolean);
}

export const waiting = (job) => Boolean(job.update) && job.update.state !== "failed";
export const canUpdate = (job) => Boolean(job.outdated) && !job.update;

const stages = { sending: "sending the tracks to the engine", decoding: "reading the tracks", analysing: "listening", encoding: "writing new tracks", receiving: "fetching new tracks" };
export const updateText = ({ state, stage }) => (state === "queued" ? "Waiting to be updated\u2026" : `Updating${stages[stage] ? `: ${stages[stage]}` : ""}\u2026`);

const list = (words) => new Intl.ListFormat("en").format(words);

// The note on the page of an older song. `finished` is called when it is up to date,
// and resolves to whether the page shows that by itself.
export function updatePanel(job, base, { signal, finished }) {
  const text = h("p", { role: "status" });
  const button = h("button", { onclick: () => action() });
  const element = h("section", { class: "note", "aria-label": "Update this song" }, text, button);
  let action = start;

  function draw() {
    element.hidden = !job.outdated && !job.update;
    button.hidden = waiting(job);
    if (waiting(job)) text.textContent = `${updateText(job.update)} You can go on playing.`;
    else if (job.update) text.textContent = job.update.error;
    else {
      const added = additions(job);
      text.textContent = `This song is from an older version. An update ${added.length ? `can add ${list(added)}` : "looks at it again"}. Your sections, corrections and settings stay.`;
    }
    button.textContent = job.update ? "Try again" : "Update";
  }
  async function start() {
    button.disabled = true;
    try {
      job.update = await api("POST", `${base}/update`);
      watch();
    } catch (error) {
      text.textContent = error.message;
      button.disabled = false;
      return;
    }
    button.disabled = false;
    draw();
  }
  async function watch() {
    while (waiting(job)) {
      await new Promise((resolve) => setTimeout(resolve, 1500));
      if (signal.aborted) return;
      const latest = await api("GET", base, undefined, { signal }).catch(() => null);
      if (signal.aborted) return;
      if (!latest) continue;
      job.update = latest.update;
      job.outdated = latest.outdated;
      if (!latest.update && !latest.outdated) {
        element.hidden = false;
        if (await finished()) return;
        text.textContent = "This song is up to date now.";
        button.textContent = "Show what's new";
        button.hidden = false;
        action = () => finished(true);
        return;
      }
      draw();
    }
  }
  draw();
  if (waiting(job)) watch();
  return element;
}
