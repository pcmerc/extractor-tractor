// Keeps recordings of the player in this browser. They never go to the server.
//
// A take is {id, song, own, number, start, rate, semitones, delay, estimate, used}:
// where in the song it starts, at which speed and key the band played, how late it
// was recorded, in seconds, and how late the browser believed. Its samples are
// stored apart, because they are large.
const NAME = "takes";
const UNUSED = 30 * 24 * 3600 * 1000; // for songs of other people

const answer = (request) => new Promise((resolve, reject) => {
  request.onsuccess = () => resolve(request.result);
  request.onerror = request.onblocked = () => reject(request.error ?? new Error("blocked"));
});

function open() {
  const request = indexedDB.open(NAME, 1);
  request.onupgradeneeded = () => {
    request.result.createObjectStore("takes", { keyPath: "id", autoIncrement: true });
    request.result.createObjectStore("samples");
  };
  return answer(request);
}

// Runs `work` with both stores and resolves once everything is on the disk.
async function change(mode, work) {
  const database = await open();
  try {
    const transaction = database.transaction(["takes", "samples"], mode);
    const done = new Promise((resolve, reject) => {
      transaction.oncomplete = resolve;
      transaction.onabort = transaction.onerror = () => reject(transaction.error ?? new Error("not stored"));
    });
    const [result] = await Promise.all([work(transaction.objectStore("takes"), transaction.objectStore("samples")), done]);
    return result;
  } finally {
    database.close();
  }
}

export const takesOf = (song) => change("readwrite", async (takes) => {
  const mine = (await answer(takes.getAll())).filter((take) => take.song === song);
  for (const take of mine) takes.put({ ...take, used: Date.now() });
  return mine;
});

export const samplesOf = (id) => change("readonly", (_, samples) => answer(samples.get(id)));

export const addTake = (take, data) => change("readwrite", async (takes, samples) => {
  const id = await answer(takes.add({ ...take, used: Date.now() }));
  samples.put(data, id);
  return id;
});

export const saveTake = (take) => change("readwrite", async (takes) => void takes.put({ ...take, used: Date.now() }));

export const removeTake = (id) => change("readwrite", async (takes, samples) => {
  takes.delete(id);
  samples.delete(id);
});

// Deletes the takes for songs that are gone. `songs` are the ids of all songs of
// the user. Whether someone else's song still exists can't be known, so those
// takes go when they haven't been used for a month.
export const tidyTakes = (songs) => change("readwrite", async (takes, samples) => {
  for (const take of await answer(takes.getAll())) {
    if (take.own ? songs.includes(take.song) : take.used > Date.now() - UNUSED) continue;
    takes.delete(take.id);
    samples.delete(take.id);
  }
});

export const forgetTakes = () => answer(indexedDB.deleteDatabase(NAME));
