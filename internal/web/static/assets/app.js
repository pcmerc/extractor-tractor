// Accounts, the song library and moving between pages.
import { $, api, ApiError, confirmDialog, h, notify } from "./dom.js";
import { canKeep, keepLabel, lifetime, toggleKeep } from "./keep.js";
import { clock } from "./math.js";
import { keyName } from "./music.js";
import { songPage } from "./song.js";
import { forgetTakes, tidyTakes } from "./takes.js";

let session;
let leave = () => {}; // cleans up the page being left

function show(title, ...content) {
  document.title = title ? `${title} · Extractor Tractor` : "Extractor Tractor";
  $("main").replaceChildren(...content);
}

function drawBar() {
  $("bar").replaceChildren(
    h("a", { class: "brand", href: "#/" }, h("img", { src: "/assets/icon.svg", alt: "", width: 28, height: 28 }), "Extractor Tractor"),
    session.user
      ? h("nav", {}, h("a", { href: "#/account" }, session.user), h("button", { class: "quiet", onclick: signOut }, "Sign out"))
      : h("span"),
  );
}

async function signOut() {
  leave(); // saves what the player still has to save
  leave = () => {};
  await api("POST", "/api/logout").catch(() => {});
  await forgetTakes().catch(() => {}); // the server asks the browser for this too, but not all of them do it
  location.hash = "#/";
  location.reload();
}

// Runs a form's action, showing problems next to it.
function form({ action, submit, fields, run }) {
  const problem = h("p", { class: "problem", role: "alert" });
  const button = h("button", { class: "main" }, submit);
  const element = h("form", {
    onsubmit: async (event) => {
      event.preventDefault();
      problem.textContent = "";
      button.disabled = true;
      try {
        await run(Object.fromEntries(new FormData(element)), element);
      } catch (error) {
        problem.textContent = error.message;
      } finally {
        button.disabled = false;
      }
    },
    "aria-label": action,
  }, ...fields, problem, button);
  return element;
}

const field = (label, props, hint) =>
  h("label", { class: "field" }, h("span", {}, label), h("input", props), hint && h("small", {}, hint));

function welcome(shared) {
  const canRegister = session.registration !== "closed";
  const box = h("div", { class: "card" });
  const invitation = shared ? h("p", {}, "Someone shared a song with you. Sign in to open it.") : "";
  const signIn = () =>
    box.replaceChildren(
      h("h2", {}, "Sign in"), invitation,
      form({
        action: "Sign in", submit: "Sign in",
        fields: [
          field("Username", { name: "username", autocomplete: "username", required: true, autocapitalize: "none" }),
          field("Password", { name: "password", type: "password", autocomplete: "current-password", required: true }),
        ],
        run: async (data) => signedIn(await api("POST", "/api/login", data)),
      }),
      canRegister ? h("button", { class: "link", onclick: register }, "Create an account") : "",
    );
  const register = () =>
    box.replaceChildren(
      h("h2", {}, "Create an account"),
      form({
        action: "Create an account", submit: "Create account",
        fields: [
          session.registration === "invite" && field("Invite code", { name: "invite", autocomplete: "off", required: true }),
          field("Username", { name: "username", autocomplete: "username", required: true, autocapitalize: "none", pattern: "[A-Za-z0-9][A-Za-z0-9_\\-]{2,31}" }, "3 to 32 letters, digits, dashes or underscores"),
          field("Password", { name: "password", type: "password", autocomplete: "new-password", required: true, minlength: String(session.limits.password) },
            `At least ${session.limits.password} characters. A few unrelated words work well.`),
          h("label", { class: "check" }, h("input", { type: "checkbox", name: "agreed", required: true }),
            h("span", {}, "I'll only upload recordings I have the right to use.")),
        ].filter(Boolean),
        run: async (data) => signedIn(await api("POST", "/api/register", { ...data, agreed: data.agreed === "on" })),
      }),
      h("button", { class: "link", onclick: signIn }, "I already have an account"),
    );
  signIn();
  show("", h("div", { class: "welcome" },
    h("section", {},
      h("h1", {}, "Take a song apart. Play the part that's yours."),
      h("p", { class: "lead" }, "Upload a recording and get vocals, drums, bass, guitar and piano as separate tracks. Mute your instrument, slow it down, loop the hard bit and play along."),
      furrows()),
    box));
}

// The motif of the site: a song as ploughed rows, one per instrument.
function furrows() {
  const rows = ["vocals", "drums", "bass", "guitar", "piano", "other"].map((name, row) =>
    h("div", { class: "furrow", "data-stem": name }, ...Array.from({ length: 40 }, (_, i) => {
      const height = Math.abs(Math.sin(i * (0.35 + row * 0.13) + row) * Math.cos(i * 0.11 * (row + 1)));
      return h("i", { vars: { "--h": `${10 + 90 * height}%` } });
    })));
  return h("div", { class: "furrows", "aria-hidden": "true" }, rows);
}

function signedIn(info) {
  session = info;
  drawBar();
  route();
}

// --- Library ---------------------------------------------------------------

const stages = {
  sending: "Sending to the engine", decoding: "Reading the file", loading: "Warming up the engine",
  separating: "Separating", encoding: "Packing the tracks", receiving: "Fetching the tracks",
};

function status(job) {
  switch (job.state) {
    case "queued":
      return job.ahead ? `Waiting, ${job.ahead} ahead` : "Up next";
    case "running":
      return `${stages[job.stage] ?? "Starting"}${job.stage === "separating" ? ` ${Math.round(job.fraction * 100)}%` : "…"}`;
    case "failed":
      return job.error;
    default:
      return `${clock(job.seconds)}${job.bpm ? ` · ${Math.round(job.bpm)} BPM` : ""}${job.key ? ` · ${keyName(job.key)}` : ""} · ${lifetime(job)}${job.shared ? " · shared" : ""}`;
  }
}

function library() {
  const list = h("ul", { class: "songs" });
  let models = session.models[0].id;
  let timer;
  let gone = false;
  let uploading = null;

  const note = h("small", {});
  const setModel = (model) => {
    models = model.id;
    note.textContent = model.note;
  };
  const choice = h("fieldset", { class: "choice" }, h("legend", {}, "Split into"),
    ...session.models.map((model, i) => h("label", {},
      h("input", { type: "radio", name: "model", checked: i === 0, onchange: () => setModel(model) }), h("span", {}, model.label))));
  setModel(session.models[0]);

  const picker = h("input", { type: "file", accept: "audio/*,.flac,.m4a,.ogg,.opus,.aif,.aiff", class: "hidden", id: "file", onchange: () => {
    if (picker.files[0]) upload(picker.files[0]);
    picker.value = "";
  } });
  const { limits } = session;
  const drop = h("label", { class: "drop", for: "file", tabindex: "0", role: "button",
    onkeydown: (event) => (event.key === "Enter" || event.key === " ") && (event.preventDefault(), picker.click()),
    ondragover: (event) => (event.preventDefault(), drop.classList.add("over")),
    ondragleave: () => drop.classList.remove("over"),
    ondrop: (event) => {
      event.preventDefault();
      drop.classList.remove("over");
      if (event.dataTransfer.files[0]) upload(event.dataTransfer.files[0]);
    } },
    h("strong", {}, "Choose a song"),
    h("span", {}, "or drop it here"),
    h("small", {}, `MP3, WAV, FLAC, M4A, OGG or AIFF, up to ${limits.upload_mb} MB and ${limits.minutes} minutes`));

  // XMLHttpRequest, because fetch cannot report upload progress.
  function upload(file) {
    if (uploading) return notify("Wait for the current upload to finish.", true);
    if (file.size > limits.upload_mb * 1048576) return notify(`That file is larger than ${limits.upload_mb} MB.`, true);
    const bar = h("progress", { max: 1, value: 0 });
    const row = h("li", { class: "song busy" }, h("div", { class: "what" }, h("strong", {}, file.name), h("span", {}, "Uploading")), bar,
      h("button", { class: "quiet", onclick: () => uploading.abort() }, "Cancel"));
    list.prepend(row);
    const request = (uploading = new XMLHttpRequest());
    const finish = (message) => {
      uploading = null;
      row.remove();
      if (message) notify(message, true);
      refresh();
    };
    request.upload.onprogress = (event) => event.lengthComputable && (bar.value = event.loaded / event.total);
    request.onload = () => {
      if (request.status === 201) return finish();
      let body = null;
      try {
        body = JSON.parse(request.responseText);
      } catch {
        // Not from our server; the general message will do.
      }
      finish(new ApiError(request.status, body).message);
    };
    request.onerror = () => finish("The upload was interrupted. Try again.");
    request.onabort = () => finish();
    request.open("POST", `/api/jobs?${new URLSearchParams({ model: models, name: file.name })}`);
    request.send(file);
  }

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
      const keep = h("button", { class: "quiet", onclick: () => toggleKeep(entry.job).then(refresh) });
      entry = { key, state, bar, keep, element: h("li", { class: `song ${job.state}` }, h("div", { class: "what" }, title, state), bar,
        h("div", { class: "row" }, keep,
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

  async function refresh() {
    clearTimeout(timer);
    let delay = 5000;
    try {
      const jobs = await api("GET", "/api/jobs");
      if (gone) return;
      const elements = jobs.map(row);
      const busy = list.querySelector(".busy");
      const next = [...(busy ? [busy] : []), ...elements,
        ...(jobs.length || busy ? [] : [h("li", { class: "empty" }, "No songs yet. Your separated tracks will show up here.")])];
      // Putting a row back in its place would take the focus from its buttons.
      if (next.length !== list.children.length || next.some((element, i) => element !== list.children[i])) list.replaceChildren(...next);
      if (jobs.some((job) => job.state === "running" || job.state === "queued")) delay = 1500;
      else {
        delay = 0; // nothing will change by itself
        tidyTakes(jobs.map((job) => job.id)).catch(console.warn);
      }
    } catch (error) {
      if (error.status === 401) return start();
    }
    if (delay && !gone) timer = setTimeout(refresh, delay);
  }

  leave = () => {
    gone = true;
    clearTimeout(timer);
    uploading?.abort();
  };
  show("Songs",
    h("section", { class: "add" }, h("h1", {}, "Your songs"), picker, drop, h("div", { class: "options" }, choice, note)),
    list,
    h("p", { class: "fine" }, `Songs are private to you unless you share them, and are deleted after ${limits.keep_days} days${limits.kept ? " unless you keep them" : ""}. You can split ${limits.daily} a day and have ${limits.stored} here${limits.kept ? `, and keep ${Math.min(limits.kept, limits.stored)} of them` : ""}.`));
  refresh();
}

// --- Account ---------------------------------------------------------------

function account() {
  show("Account", h("h1", {}, session.user), h("div", { class: "columns" },
    h("section", { class: "card" }, h("h2", {}, "Change password"), form({
      action: "Change password", submit: "Change password",
      fields: [
        h("input", { type: "text", name: "username", autocomplete: "username", value: session.user, class: "hidden", tabindex: "-1", "aria-hidden": "true" }),
        field("Current password", { name: "current", type: "password", autocomplete: "current-password", required: true }),
        field("New password", { name: "new", type: "password", autocomplete: "new-password", required: true, minlength: String(session.limits.password) }, "This signs you out everywhere else."),
      ],
      run: async ({ current, new: next }, element) => {
        await api("POST", "/api/account/password", { current, new: next });
        element.reset();
        notify("Password changed");
      },
    })),
    h("section", { class: "card" }, h("h2", {}, "Delete account"),
      h("p", {}, "Removes your account and every song in it, right away."),
      form({
        action: "Delete account", submit: "Delete account",
        fields: [field("Password", { name: "password", type: "password", autocomplete: "current-password", required: true })],
        run: async (data) => {
          if (!(await confirmDialog("Delete your account?", "Your account and all your songs will be gone. This can't be undone.", "Delete account"))) return;
          await api("POST", "/api/account/delete", data);
          await forgetTakes().catch(() => {});
          location.hash = "#/";
          location.reload();
        },
      }))));
}

// --- Moving between pages --------------------------------------------------

async function route() {
  leave();
  leave = () => {};
  const [, page, id] = location.hash.split("/");
  const shared = page === "shared" && id;
  if (!session.user && !(shared && session.sharing === "anyone")) return welcome(shared);
  if (page === "account") return account();
  if ((page === "song" || shared) && id) {
    try {
      const base = `/api/${shared ? "shared" : "jobs"}/${encodeURIComponent(id)}`;
      const { elements, title, close } = await songPage(base, session, { own: !shared });
      if (location.hash.split("/")[2] !== id) return close(); // moved on meanwhile
      leave = close;
      show(title, ...elements);
    } catch (error) {
      if (error.status === 401) return start();
      show("Not found", h("h1", {}, "That song isn't here"), h("p", {}, error.message), h("p", {}, h("a", { href: "#/" }, session.user ? "Back to your songs" : "Go to the start page")));
    }
    return;
  }
  library();
}

async function start() {
  try {
    session = await api("GET", "/api/session");
  } catch (error) {
    show("", h("h1", {}, "Can't reach the server"), h("p", {}, error.message), h("button", { class: "main", onclick: start }, "Try again"));
    return;
  }
  drawBar();
  route();
}

window.addEventListener("hashchange", () => {
  route();
  $("main").focus({ preventScroll: true });
  scrollTo(0, 0);
});
start();
