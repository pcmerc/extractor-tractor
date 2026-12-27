// Setlists: songs in the order in which someone wants to play them.
import { api, askDialog, confirmDialog, h, notify } from "./dom.js";

export const loadSetlists = () => api("GET", "/api/setlists");

// Saves a changed setlist and returns it, or throws.
export const saveSetlist = ({ id, name, songs, version }) => api("PUT", `/api/setlists/${id}`, { name, songs, version });

export async function newSetlist(songs = []) {
  const name = await askDialog("New setlist", "Name", "", "Create");
  if (!name) return null;
  try {
    return await api("POST", "/api/setlists", { name, songs });
  } catch (error) {
    notify(error.message, true);
    return null;
  }
}

export async function deleteSetlist(setlist) {
  if (!(await confirmDialog(`Delete the setlist “${setlist.name}”?`, "Its songs stay in your library.", "Delete setlist"))) return false;
  try {
    await api("DELETE", `/api/setlists/${setlist.id}`);
    return true;
  } catch (error) {
    notify(error.message, true);
    return false;
  }
}

// Opens a dialog with a form and resolves to true once `save` went well, or to
// false when the user gives up. Problems show in the dialog, which stays open.
function formDialog(title, action, content, save) {
  return new Promise((resolve) => {
    let saved = false;
    const problem = h("p", { class: "problem", role: "alert" });
    const button = h("button", { class: "main" }, action);
    const dialog = h("dialog", { onclose: () => (resolve(saved), dialog.remove()) },
      h("form", { onsubmit: async (event) => {
        event.preventDefault();
        problem.textContent = "";
        button.disabled = true;
        try {
          await save();
          saved = true;
          dialog.close();
        } catch (error) {
          problem.textContent = error.message;
          button.disabled = false;
        }
      } },
      h("h2", {}, title), ...content, problem,
      h("div", { class: "actions" }, h("button", { type: "button", class: "quiet", onclick: () => dialog.close() }, "Cancel"), button)));
    document.body.append(dialog);
    dialog.showModal();
  });
}

const checkbox = (label, checked) => {
  const input = h("input", { type: "checkbox", checked });
  return { input, element: h("label", { class: "check" }, input, h("span", {}, label)) };
};

// Changes the title of a song and the setlists that it is in. Resolves to true
// when something may have changed, and updates `job`.
export async function editSong(job) {
  let setlists = [];
  try {
    if (job.state === "done") setlists = await loadSetlists();
  } catch (error) {
    notify(error.message, true);
    return false;
  }
  const title = h("input", { type: "text", maxlength: "120", required: true, value: job.title, autocomplete: "off" });
  const name = h("input", { type: "text", maxlength: "60", autocomplete: "off" });
  const boxes = setlists.map((setlist) => ({ setlist, was: setlist.songs.includes(job.id), ...checkbox(setlist.name, setlist.songs.includes(job.id)) }));
  return formDialog("Edit song", "Save", [
    h("label", { class: "field" }, h("span", {}, "Title"), title),
    job.state === "done" && h("fieldset", { class: "checks" }, h("legend", {}, "Setlists"), ...boxes.map((box) => box.element),
      h("label", { class: "field" }, h("span", {}, "Add to a new one"), name)),
  ].filter(Boolean), async () => {
    if (title.value.trim() !== job.title) job.title = (await api("PATCH", `/api/jobs/${job.id}`, { title: title.value })).title;
    for (const box of boxes) {
      const { setlist, input, was } = box;
      if (input.checked === was) continue;
      const songs = was ? setlist.songs.filter((id) => id !== job.id) : [...setlist.songs, job.id];
      try {
        box.setlist = await saveSetlist({ ...setlist, songs });
      } catch (error) {
        if (error.code !== "changed") throw error;
        // Whether this song is in it doesn't depend on what else has changed.
        const latest = (await loadSetlists()).find((one) => one.id === setlist.id);
        if (latest) box.setlist = await saveSetlist({ ...latest, songs: was ? latest.songs.filter((id) => id !== job.id) : [...latest.songs, job.id] });
      }
      box.was = input.checked;
    }
    if (name.value.trim()) await api("POST", "/api/setlists", { name: name.value, songs: [job.id] });
  });
}

// Chooses the songs of a setlist among all finished ones. Resolves to the IDs in
// their new order, or to null.
export async function chooseSongs(setlist, jobs) {
  const boxes = jobs.map((job) => ({ job, ...checkbox(job.title, setlist.songs.includes(job.id)) }));
  let songs = null;
  await formDialog(`Songs in “${setlist.name}”`, "Save", [
    h("div", { class: "checks scroll" }, ...boxes.map((box) => box.element)),
  ], async () => {
    const chosen = new Set(boxes.filter((box) => box.input.checked).map((box) => box.job.id));
    songs = [...setlist.songs.filter((id) => chosen.has(id)), ...[...chosen].filter((id) => !setlist.songs.includes(id))];
  });
  return songs;
}

// The place of a song in a setlist, with links to its neighbours.
export function setlistBar(setlist, jobs, id) {
  const songs = setlist.songs.map((song) => jobs.find((job) => job.id === song)).filter(Boolean);
  const at = songs.findIndex((job) => job.id === id);
  if (at < 0) return null;
  const link = (job, words, rel) => job && h("a", { class: "button", rel, href: `#/song/${job.id}/${setlist.id}`, title: job.title }, `${words}: `, h("span", { class: "short-title" }, job.title));
  return h("nav", { class: "set-bar", "aria-label": `Setlist ${setlist.name}` },
    h("span", {}, `${at + 1} of ${songs.length}`), link(songs[at - 1], "Before", "prev"), link(songs[at + 1], "Next", "next"));
}
