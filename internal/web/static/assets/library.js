// The user's songs, and their setlists.
import { api, askDialog, confirmDialog, h, notify } from "./dom.js";
import { canKeep, keepLabel, lifetime, toggleKeep } from "./keep.js";
import { clock } from "./math.js";
import { recall, remember } from "./memory.js";
import { keyName } from "./music.js";
import { chooseSongs, deleteSetlist, editSong, loadSetlists, newSetlist, saveSetlist } from "./setlists.js";
import { arrange, moved, orders } from "./songs.js";
import { tidyTakes } from "./takes.js";
import { canUpdate, updateText, waiting } from "./update.js";

const SEARCH = 5; // with more songs than this there is something to search

const stages = {
  sending: "Sending to the engine", decoding: "Reading the file", loading: "Warming up the engine",
  separating: "Separating", analysing: "Listening for chords and sections", encoding: "Packing the tracks", receiving: "Fetching the tracks",
};

function status(job) {
  switch (job.state) {
    case "queued":
      if (job.away) return "Starts when the engine is available again";
      return job.ahead ? `Waiting, ${job.ahead} ahead` : "Up next";
    case "running":
      return `${stages[job.stage] ?? "Starting"}${job.stage === "separating" ? ` ${Math.round(job.fraction * 100)}%` : "…"}`;
    case "failed":
      return job.error;
    default:
      if (waiting(job)) return updateText(job.update);
      return `${clock(job.seconds)}${job.bpm ? ` · ${Math.round(job.bpm)} BPM` : ""}${job.key ? ` · ${keyName(job.key)}` : ""} · ${lifetime(job)}${job.shared ? " · shared" : ""}`;
  }
}

// Putting a row back in its place would take the focus from its buttons.
function fill(list, rows) {
  if (rows.length !== list.children.length || rows.some((row, i) => row !== list.children[i])) list.replaceChildren(...rows);
}

const names = (setlists, current) => h("nav", { class: "sets", "aria-label": "Setlists" },
  ...[{ id: "", name: "All songs" }, ...setlists].map(({ id, name }) => h("a", { class: "set", href: id ? `#/set/${id}` : "#/", "aria-current": id === current ? "page" : null }, name)),
  h("button", { class: "quiet", onclick: async () => {
    const setlist = await newSetlist();
    if (setlist) location.hash = `#/set/${setlist.id}`;
  } }, "New setlist"));

let query = ""; // still there after coming back from a song

export function libraryPage(session, uploads, { onSignedOut }) {
  const { limits } = session;
  const list = h("ul", { class: "songs" });
  const sets = h("div", {});
  let jobs = null;
  let timer;
  let gone = false;

  // --- Adding songs

  let model = session.models[0];
  const note = h("small", {}, model.note);
  const choice = h("fieldset", { class: "choice" }, h("legend", {}, "Split into"),
    ...session.models.map((one, i) => h("label", {},
      h("input", { type: "radio", name: "model", checked: i === 0, onchange: () => ((model = one), (note.textContent = one.note)) }), h("span", {}, one.label))));
  const add = (files) => files.length && uploads.add([...files], model.id);
  const picker = h("input", { type: "file", multiple: true, accept: "audio/*,.flac,.m4a,.ogg,.opus,.aif,.aiff", class: "hidden", id: "file", onchange: () => {
    add(picker.files);
    picker.value = "";
  } });
  const drop = h("label", { class: "drop", for: "file", tabindex: "0", role: "button",
    onkeydown: (event) => (event.key === "Enter" || event.key === " ") && (event.preventDefault(), picker.click()),
    ondragover: (event) => (event.preventDefault(), drop.classList.add("over")),
    ondragleave: () => drop.classList.remove("over"),
    ondrop: (event) => {
      event.preventDefault();
      drop.classList.remove("over");
      add(event.dataTransfer.files);
    } },
    h("strong", {}, "Choose songs"),
    h("span", {}, "or drop them here"),
    h("small", {}, `MP3, WAV, FLAC, M4A, OGG or AIFF, up to ${limits.upload_mb} MB and ${limits.minutes} minutes each`));

  const uploadRows = new Map();
  function uploadRow(item) {
    let row = uploadRows.get(item);
    if (!row) {
      const state = h("span", {});
      const bar = h("progress", { max: 1, "aria-label": "Upload progress" });
      const again = h("button", { class: "quiet", onclick: () => uploads.retry(item) }, "Try again");
      const remove = h("button", { class: "quiet", onclick: () => uploads.remove(item) });
      row = { state, bar, again, remove, element: h("li", { class: "song" }, h("div", { class: "what" }, h("strong", {}, item.file.name), state), bar, h("div", { class: "row" }, again, remove)) };
      uploadRows.set(item, row);
      item.onProgress = () => (bar.value = item.fraction);
    }
    row.element.classList.toggle("failed", item.state === "failed");
    row.state.textContent = item.state === "failed" ? item.message
      : item.state === "sending" ? "Uploading"
        : item.message === "wait" ? "Uploads when one of your other songs is done. Keep this page open." : "Waiting to upload";
    row.bar.hidden = item.state !== "sending";
    row.bar.value = item.fraction;
    row.again.hidden = item.state !== "failed" || item.final;
    row.remove.textContent = item.state === "failed" ? "Remove" : "Cancel";
    row.remove.setAttribute("aria-label", `${row.remove.textContent} ${item.file.name}`);
    return row.element;
  }

  // --- The songs

  async function remove(job) {
    if (!(await confirmDialog(`Delete “${job.title}”?`, "The separated tracks are removed from the server. This can't be undone.", "Delete song"))) return;
    try {
      await api("DELETE", `/api/jobs/${job.id}`);
    } catch (error) {
      notify(error.message, true);
    }
    refresh();
  }

  const rows = new Map();
  function row(job) {
    const text = status(job);
    const key = JSON.stringify([job.state, job.title]);
    let entry = rows.get(job.id);
    if (entry?.key !== key) {
      const title = job.state === "done" ? h("a", { href: `#/song/${job.id}` }, job.title) : h("strong", {}, job.title);
      const state = h("span", {});
      const bar = job.state === "running" ? h("progress", { max: 1, "aria-label": "Separation progress" }) : null;
      const keep = h("button", { class: "quiet", onclick: () => toggleKeep(entry.job).then(() => refresh()) });
      const edit = h("button", { class: "quiet", "aria-label": `Edit ${job.title}`, onclick: () => editSong(entry.job).then((saved) => saved && refresh(true)) }, "Edit");
      entry = { key, state, bar, keep, element: h("li", { class: `song ${job.state}` }, h("div", { class: "what" }, title, state), bar,
        h("div", { class: "row" }, keep, job.state !== "failed" && edit,
          h("button", { class: "quiet", "aria-label": `${job.state === "done" ? "Delete" : "Remove"} ${job.title}`, onclick: () => remove(job) }, job.state === "running" || job.state === "queued" ? "Cancel" : "Delete"))) };
      rows.set(job.id, entry);
    }
    entry.job = job;
    entry.keep.hidden = !canKeep(job, limits);
    if (entry.keep.textContent !== keepLabel(job)) {
      entry.keep.textContent = keepLabel(job);
      entry.keep.setAttribute("aria-label", `${keepLabel(job)} ${job.title}`);
    }
    if (entry.state.textContent !== text) entry.state.textContent = text;
    if (entry.bar) {
      if (job.stage === "separating") entry.bar.value = job.fraction;
      else entry.bar.removeAttribute("value");
    }
    return entry.element;
  }

  const search = h("input", { type: "search", placeholder: "Title or key", "aria-label": "Search your songs", value: query, oninput: () => ((query = search.value), draw()) });
  const order = h("select", { "aria-label": "Order", onchange: () => (remember("order", order.value), draw()) },
    ...Object.entries(orders).map(([value, label]) => h("option", { value, selected: value === recall("order") }, label)));
  const tools = h("div", { class: "row", hidden: true }, search, order);
  const nothing = h("li", { class: "empty" });
  const outdatedText = h("p", {});
  const updateAll = h("button", { onclick: async () => {
    updateAll.disabled = true;
    try {
      await api("POST", "/api/updates");
      await refresh();
    } catch (error) {
      notify(error.message, true);
    }
    updateAll.disabled = false;
  } }, "Update all");
  const notices = h("section", { class: "note", hidden: !session.notices?.length, "aria-label": "News" },
    h("div", { class: "news" }, (session.notices ?? []).map(({ text }) => h("p", {}, text))),
    h("button", { class: "quiet", onclick: async () => {
      try {
        await api("DELETE", "/api/notices");
        session.notices = [];
        notices.hidden = true;
      } catch (error) {
        notify(error.message, true);
      }
    } }, "OK"));
  const noWayBack = h("section", { class: "note", hidden: session.recoverable || recall("no-way-back") === "fine", "aria-label": "If you forget your password" },
    h("p", {}, "If you forget your password, there is no way back into your account yet. Recovery codes take a minute."),
    h("div", { class: "row" }, h("a", { class: "button", href: "#/account" }, "Set them up"),
      h("button", { class: "quiet", onclick: () => (remember("no-way-back", "fine"), (noWayBack.hidden = true)) }, "Not now")));
  const outdated = h("section", { class: "note", hidden: true, "aria-label": "Update older songs" }, outdatedText, updateAll);

  function draw() {
    if (!jobs || gone) return;
    for (const item of uploadRows.keys()) if (!uploads.items.includes(item)) uploadRows.delete(item);
    tools.hidden = jobs.length <= SEARCH;
    const old = jobs.filter(canUpdate).length;
    outdated.hidden = !old;
    outdatedText.textContent = `${old === 1 ? "One song is" : `${old} songs are`} from an older version. An update adds what is new, such as the tuning. Your sections, corrections and settings stay.`;
    updateAll.textContent = old === 1 ? "Update it" : "Update all";
    const found = tools.hidden ? jobs : arrange(jobs, query, order.value);
    nothing.textContent = jobs.length ? `No song matches “${query.trim()}”.` : "No songs yet. Your separated tracks will show up here.";
    const next = [...uploads.items.map(uploadRow), ...found.map(row)];
    fill(list, next.length ? next : [nothing]);
  }

  // The setlists only change through the user, unlike the songs.
  async function refresh(withSetlists = false) {
    clearTimeout(timer);
    let delay = 5000;
    try {
      const [latest, setlists] = await Promise.all([api("GET", "/api/jobs"), withSetlists ? loadSetlists() : null]);
      if (gone) return;
      if (setlists) sets.replaceChildren(names(setlists, ""));
      jobs = latest;
      draw();
      if (jobs.some((job) => job.state === "running" || job.state === "queued" || waiting(job))) delay = 1500;
      else {
        delay = 0; // nothing will change by itself
        tidyTakes(jobs.map((job) => job.id)).catch(console.warn);
      }
    } catch (error) {
      if (error.status === 401) return onSignedOut();
    }
    if (delay && !gone) timer = setTimeout(() => refresh(!jobs), delay);
  }

  refresh(true);
  return {
    title: "Songs",
    elements: [
      h("section", { class: "add" }, h("h1", {}, "Your songs"), picker, drop, h("div", { class: "options" }, choice, note)),
      h("div", { class: "find" }, sets, tools),
      notices, noWayBack, outdated, list,
      h("p", { class: "fine" }, `Songs are private to you unless you share them, and are deleted after ${limits.keep_days} days${limits.kept ? " unless you keep them" : ""}. You can split ${limits.daily} a day and have ${limits.stored} here${limits.kept ? `, and keep ${Math.min(limits.kept, limits.stored)} of them` : ""}.`),
    ],
    // The uploads changed; `arrived` when there is a new song.
    onUploads: (arrived) => (arrived ? refresh() : draw()),
    close() {
      gone = true;
      clearTimeout(timer);
    },
  };
}

// One setlist. `id` may be of one that no longer exists.
export async function setlistPage(id, session) {
  const { limits } = session;
  let [setlists, jobs] = await Promise.all([loadSetlists(), api("GET", "/api/jobs")]);
  let setlist = setlists.find((one) => one.id === id);
  if (!setlist) throw new Error("That setlist is gone.");

  const heading = h("h1", {}, setlist.name);
  const list = h("ol", { class: "songs" });
  const summary = h("p", { class: "fine" });
  const warning = h("p", {});
  const sets = h("div", {});
  const songs = () => setlist.songs.map((song) => jobs.find((job) => job.id === song)).filter(Boolean);

  // Changes show at once and are saved one after the other.
  let saving = Promise.resolve();
  function change(changes) {
    setlist = { ...setlist, ...changes };
    draw();
    saving = saving.then(async () => {
      try {
        const { version } = await saveSetlist(setlist);
        setlist = { ...setlist, version };
      } catch (error) {
        notify(error.message, true);
        await load();
      }
    });
    return saving;
  }
  async function load() {
    try {
      [setlists, jobs] = await Promise.all([loadSetlists(), api("GET", "/api/jobs")]);
    } catch {
      return; // still shows what was there
    }
    const latest = setlists.find((one) => one.id === id);
    if (latest) setlist = latest;
    else if (location.hash === `#/set/${id}`) location.hash = "#/";
    draw();
  }

  const rows = new Map();
  function row(job) {
    let entry = rows.get(job.id);
    if (!entry) {
      const move = (by) => (event) => {
        const songs = moved(setlist.songs, job.id, by);
        if (songs.join() !== setlist.songs.join()) change({ songs });
        event.currentTarget.focus(); // moving the row took it away
      };
      const state = h("span", {});
      const before = h("button", { "aria-label": `Play ${job.title} earlier`, title: "Earlier", onclick: move(-1) }, "↑");
      const after = h("button", { "aria-label": `Play ${job.title} later`, title: "Later", onclick: move(1) }, "↓");
      entry = { state, before, after, element: h("li", { class: "song" }, h("div", { class: "what" }, h("a", { href: `#/song/${job.id}/${id}` }, job.title), state),
        h("div", { class: "row" }, before, after,
          h("button", { class: "quiet", "aria-label": `Take ${job.title} out of this setlist`, onclick: () => change({ songs: setlist.songs.filter((song) => song !== job.id) }) }, "Take out"))) };
      rows.set(job.id, entry);
    }
    entry.state.textContent = status(job);
    // Not `disabled`, which would pass the focus on to something else.
    entry.before.setAttribute("aria-disabled", String(setlist.songs[0] === job.id));
    entry.after.setAttribute("aria-disabled", String(setlist.songs.at(-1) === job.id));
    return entry.element;
  }

  const empty = h("li", { class: "empty" }, "No songs in this setlist yet.");
  function draw() {
    const all = songs();
    setlist = { ...setlist, songs: all.map((job) => job.id) };
    sets.replaceChildren(names(setlists.map((one) => (one.id === id ? setlist : one)), id));
    heading.textContent = setlist.name;
    summary.textContent = all.length ? `${all.length} song${all.length === 1 ? "" : "s"}, ${clock(all.reduce((sum, job) => sum + job.seconds, 0))} in all` : "";
    fill(list, all.length ? all.map(row) : [empty]);
    const leaving = all.filter((job) => !job.kept);
    const first = leaving.reduce((soonest, job) => (soonest && soonest.expires < job.expires ? soonest : job), null);
    warning.hidden = !first;
    if (first) {
      warning.replaceChildren(leaving.length === 1 ? `“${first.title}” will be ${lifetime(first)}. ` : `${leaving.length} of these songs will be deleted, the first one ${lifetime(first).replace("deleted ", "")}. `,
        limits.kept ? h("button", { class: "link", onclick: () => keepAll(leaving) }, leaving.length === 1 ? "Keep it" : "Keep them all") : "");
    }
  }
  async function keepAll(leaving) {
    try {
      for (const job of leaving) Object.assign(job, { expires: undefined }, await api("PUT", `/api/jobs/${job.id}/keep`));
      notify("These songs stay until you delete them.");
    } catch (error) {
      notify(error.message, true);
    }
    draw();
  }

  const onReturn = () => document.visibilityState === "visible" && !document.querySelector("dialog[open]") && saving.then(load);
  document.addEventListener("visibilitychange", onReturn);
  draw();
  return {
    title: setlist.name,
    elements: [
      h("div", { class: "title-row" }, heading, h("div", { class: "row" },
        h("button", { onclick: async () => {
          const chosen = await chooseSongs(setlist, arrange(jobs.filter((job) => job.state === "done"), "", "title"));
          if (chosen) change({ songs: chosen });
        } }, "Choose songs"),
        h("button", { class: "quiet", onclick: async () => {
          const name = await askDialog("Rename setlist", "Name", setlist.name, "Rename");
          if (name && name !== setlist.name) change({ name });
        } }, "Rename"),
        h("button", { class: "quiet", onclick: async () => (await deleteSetlist(setlist)) && (location.hash = "#/") }, "Delete"))),
      sets, list, summary, warning,
    ],
    close: () => document.removeEventListener("visibilitychange", onReturn),
  };
}
