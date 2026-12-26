// Correcting the key and the chords of one's own song by hand.
import { api, confirmDialog, h, notify } from "./dom.js";
import { clock } from "./math.js";
import { changeChord, chordAt, chordName, keyName, kinds, moveChord, movedStart, note, removeChord, sameChord, splitChord, splitTime, up, usualChords } from "./music.js";

const QUICK = 10; // chords of the song to choose from with one click

const kindNames = { maj: "major", min: "minor (m)", 5: "5 (power chord)", min7b5: "m7♭5", none: "no chord" };
const label = (kind) => kindNames[kind] ?? chordName({ root: 0, minor: false }, { root: 0, kind })[1];
const hold = 60000; // bytes that a browser sends even when the page is being closed

// Changes job.key and job.chords and saves them. `changed` is called after each
// change, `pick` with the chord that is being corrected, or -1, and `position`
// returns the time at which the player is.
export function chordEditor(job, base, { changed, pick, go, position }) {
  let semitones = 0; // from the chords of the song to what the page shows
  let grid = [];
  let selected = -1;
  let history = [];

  // --- Saving

  let saving = false;
  let unsaved = false;
  let failed = false; // the last time
  const state = h("span", { class: "loop-text", role: "status" });
  const retry = h("button", { class: "link", onclick: () => save(), hidden: true }, "Try again");
  // Sends everything. Changes made meanwhile wait, because the answer has the
  // version that the next request needs.
  async function save() {
    unsaved = true;
    if (saving) return;
    saving = resetButton.disabled = true;
    state.textContent = "Saving…";
    retry.hidden = true;
    let problem = null;
    while (unsaved && !problem) {
      unsaved = false;
      const body = { version: job.chords_version ?? 0, key: job.key, chords: job.chords };
      try {
        job.chords_version = (await api("PUT", `${base}/chords`, body, { keepalive: JSON.stringify(body).length < hold })).version;
      } catch (error) {
        problem = error;
        unsaved = true;
      }
    }
    // Nothing else is drawn again: the user may be about to click something.
    saving = resetButton.disabled = false;
    state.textContent = problem ? "Not saved." : "Saved";
    retry.hidden = !problem;
    if (problem?.code === "changed") return load();
    if (problem) notify(`Your corrections aren't saved yet. ${problem.message}`, true);
    else if (failed) notify("Your corrections are saved now.");
    failed = Boolean(problem);
  }
  // Another device was faster: continue with what it saved.
  async function load() {
    try {
      replace(await api("GET", base));
      notify("The chords were changed on another device. Here they are; make your last change again.", true);
    } catch (error) {
      notify(error.message, true);
    }
  }
  function replace(latest) {
    unsaved = failed = false;
    history = [];
    state.textContent = "";
    retry.hidden = true;
    Object.assign(job, { key: latest.key, chords: latest.chords, corrected: latest.corrected === true, chords_version: latest.chords_version });
    reselect();
    changed();
  }

  // --- Changing

  function apply(change) {
    history.push({ key: job.key, chords: job.chords });
    Object.assign(job, change, { corrected: true });
    reselect();
    changed();
    save();
  }
  // Stays at the same place in the song when the chords around it change.
  let place = 0;
  function reselect() {
    if (selected >= 0) select(Math.max(0, chordAt(job.chords, place + 0.001)));
    else draw();
  }
  function select(index) {
    selected = index;
    place = job.chords[index]?.start ?? 0;
    everywhere.checked = false;
    pick(selected);
    draw();
  }
  function rename(to) {
    apply({ chords: changeChord(job.chords, selected, to, everywhere.checked) });
  }
  function move(direction) {
    const start = movedStart(job.chords, selected, grid, job.seconds, direction);
    if (start === null) return;
    place = start;
    apply({ chords: moveChord(job.chords, selected, start) });
  }
  function split() {
    const time = splitTime(job.chords, selected, grid, job.seconds, position());
    if (time === null) return;
    place = time;
    apply({ chords: splitChord(job.chords, selected, time) });
  }
  function undo() {
    Object.assign(job, history.pop());
    reselect();
    changed();
    save();
  }
  async function reset() {
    if (!(await confirmDialog("Go back to the estimates?", "All your corrections to the key and the chords of this song will be gone.", "Go back"))) return;
    try {
      const { version, key, chords } = await api("DELETE", `${base}/chords`);
      replace({ key, chords, chords_version: version });
    } catch (error) {
      notify(error.message, true);
    }
  }

  // --- Drawing

  const step = (by) => {
    select(selected + by);
    go(job.chords[selected].start);
  };
  const before = h("button", { "aria-label": "Previous chord", onclick: () => step(-1) }, "‹");
  const after = h("button", { "aria-label": "Next chord", onclick: () => step(1) }, "›");
  const title = h("strong", { role: "status" });
  const quick = h("div", { class: "row", role: "group", "aria-label": "Chords of this song" });
  const root = h("select", { "aria-label": "Note" });
  const kind = h("select", { "aria-label": "Type", onchange: () => (root.disabled = kind.value === "none") }, ...kinds.map((one) => h("option", { value: one }, label(one))));
  const shown = (thing) => up(thing, semitones);
  const name = (chord) => (chord.kind === "none" ? "No chord" : chordName(shown(job.key), shown(chord)).join(""));
  const everywhere = h("input", { type: "checkbox" });
  const everywhereText = h("span", {});
  const everywhereLabel = h("label", { class: "check" }, everywhere, everywhereText);
  const earlier = h("button", { onclick: () => move(-1) }, "A beat earlier");
  const later = h("button", { onclick: () => move(1) }, "A beat later");
  const splitButton = h("button", { title: "At the current position, or else in the middle", onclick: split }, "Split in two");
  const removeButton = h("button", { title: "The chord before it goes on", onclick: () => apply({ chords: removeChord(job.chords, selected) }) }, "Remove");
  const key = h("select", { "aria-label": "Key of these chords", onchange: () => {
    const [value, minor] = key.value.split(" ");
    apply({ key: up({ root: Number(value), minor: minor === "minor" }, -semitones) });
  } });
  const undoButton = h("button", { onclick: undo }, "Undo");
  const resetButton = h("button", { class: "quiet", onclick: reset }, "Back to the estimates");

  function draw() {
    if (element.hidden) return;
    const chord = job.chords[selected];
    const inKey = shown(job.key);
    before.disabled = selected < 1;
    after.disabled = selected >= job.chords.length - 1;
    title.textContent = `${name(chord)} at ${clock(chord.start)}`;
    const others = usualChords(job.chords, job.seconds).filter((one) => !sameChord(one, chord)).slice(0, QUICK);
    quick.replaceChildren(...others.map((one) => h("button", { onclick: () => rename(one) }, name(one))));
    root.replaceChildren(...Array.from({ length: 12 }, (_, i) => h("option", { value: String(i) }, note(inKey, i))));
    root.value = String(shown(chord).root);
    root.disabled = chord.kind === "none";
    kind.value = chord.kind;
    const same = job.chords.filter((one) => sameChord(one, chord)).length;
    everywhereLabel.hidden = same < 2;
    everywhereText.textContent = `All ${same} × ${name(chord)}`;
    earlier.disabled = movedStart(job.chords, selected, grid, job.seconds, -1) === null;
    later.disabled = movedStart(job.chords, selected, grid, job.seconds, 1) === null;
    splitButton.disabled = splitTime(job.chords, selected, grid, job.seconds, position()) === null;
    removeButton.disabled = job.chords.length < 2;
    key.replaceChildren(...[false, true].map((minor) => h("optgroup", { label: minor ? "Minor" : "Major" },
      ...Array.from({ length: 12 }, (_, i) => h("option", { value: `${i} ${minor ? "minor" : "major"}` }, keyName({ root: i, minor }))))));
    key.value = `${inKey.root} ${inKey.minor ? "minor" : "major"}`;
    undoButton.disabled = !history.length;
    resetButton.disabled = saving || !job.corrected;
  }

  const row = (text, ...content) => h("div", { class: "control" }, h("span", { class: "label" }, text), h("div", { class: "row" }, ...content));
  const element = h("div", { class: "chord-editor", role: "group", "aria-label": "Correct the chords", hidden: true,
    // Not taking the focus keeps Space for playing.
    onmousedown: (event) => event.target.closest("button") && event.preventDefault() },
    row("Click a chord above to correct it", before, title, after),
    row("Change it to", quick, root, kind, h("button", { onclick: () => rename({ root: up({ root: Number(root.value) }, -semitones).root, kind: kind.value }) }, "Change"), everywhereLabel),
    row("Move it", earlier, later, splitButton, removeButton),
    row("Key of these chords", key),
    h("div", { class: "row" }, undoButton, resetButton, state, retry));

  return {
    element,
    get open() {
      return !element.hidden;
    },
    show(on) {
      element.hidden = !on;
      if (on) select(Math.max(0, chordAt(job.chords, position() + 0.02)));
      else {
        selected = -1;
        pick(-1);
        if (unsaved) save();
      }
    },
    select,
    transpose: (by) => ((semitones = by), draw()),
    beats: (beats) => ((grid = beats), draw()),
    // Takes over what the server had, in case it was changed on another device.
    // An answer can also be older than the last correction that was made here.
    refresh(latest) {
      if (!saving && !unsaved && latest.chords && (latest.chords_version ?? 0) > (job.chords_version ?? 0)) replace(latest);
    },
    close: () => unsaved && !saving && save(),
  };
}
