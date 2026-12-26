// Finding and ordering songs in the library.
import { keyName } from "./music.js";

// So that "beyonce" finds "Beyoncé".
const plain = (text) => text.normalize("NFD").replace(/\p{M}/gu, "").toLowerCase();

export const orders = { newest: "Newest first", title: "By title", tempo: "By tempo" };

const compare = {
  newest: () => 0, // as they come from the server
  title: (a, b) => a.title.localeCompare(b.title, undefined, { numeric: true, sensitivity: "base" }),
  tempo: (a, b) => (a.bpm || Infinity) - (b.bpm || Infinity) || 0,
};

// The songs that have every word of `query` in their title or key.
export function arrange(jobs, query, order) {
  const words = plain(query).split(/\s+/).filter(Boolean);
  const found = jobs.filter((job) => {
    const text = plain(`${job.title} ${job.key ? keyName(job.key) : ""}`);
    return words.every((word) => text.includes(word));
  });
  return found.sort(compare[order] ?? compare.newest);
}

// A copy of the list in which one entry has moved by some places.
export function moved(list, entry, by) {
  const from = list.indexOf(entry);
  const to = Math.min(Math.max(from + by, 0), list.length - 1);
  const rest = list.filter((one) => one !== entry);
  return [...rest.slice(0, to), entry, ...rest.slice(to)];
}
