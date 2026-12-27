// Accounts and moving between pages.
import { $, api, confirmDialog, h, notify } from "./dom.js";
import { libraryPage, setlistPage } from "./library.js";
import { loadSetlists, setlistBar } from "./setlists.js";
import { songPage } from "./song.js";
import { forgetTakes } from "./takes.js";
import { Uploads } from "./uploads.js";

let session;
let page = null; // the one that is open, if it has something to clean up
let uploads = null; // goes on while the user looks at other pages

function leave() {
  page?.close();
  page = null;
}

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
  uploads?.stop();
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
          uploads?.stop();
          location.hash = "#/";
          location.reload();
        },
      }))));
}

// --- Moving between pages --------------------------------------------------

// Shows a page that may take a while to load, unless the user moves on meanwhile.
async function openPage(loading, problem) {
  const { hash } = location;
  try {
    const loaded = await loading;
    if (location.hash !== hash) return loaded.close();
    page = loaded;
    show(loaded.title, ...loaded.elements);
  } catch (error) {
    if (location.hash !== hash) return;
    if (error.status === 401) return start();
    show("Not found", h("h1", {}, problem), h("p", {}, error.message), h("p", {}, h("a", { href: "#/" }, session.user ? "Back to your songs" : "Go to the start page")));
  }
}

async function songInSetlist(id, setId) {
  const base = `/api/jobs/${encodeURIComponent(id)}`;
  if (!setId) return songPage(base, session, { own: true, reopen: route });
  const [setlists, jobs] = await Promise.all([loadSetlists(), api("GET", "/api/jobs")]);
  const setlist = setlists.find((one) => one.id === setId);
  return songPage(base, session, { own: true, reopen: route, setlist, bar: setlist && setlistBar(setlist, jobs, id) });
}

async function route() {
  leave();
  const [, name, id, setId] = location.hash.split("/");
  const shared = name === "shared" && id;
  if (!session.user && !(shared && session.sharing === "anyone")) return welcome(shared);
  if (name === "account") return account();
  if (shared) return openPage(songPage(`/api/shared/${encodeURIComponent(id)}`, session, { own: false }), "That song isn't here");
  if (name === "song" && id) return openPage(songInSetlist(id, setId), "That song isn't here");
  if (name === "set" && id) return openPage(setlistPage(id, session), "That setlist isn't here");
  uploads ??= new Uploads(session.limits, (arrived) => page?.onUploads?.(arrived));
  page = libraryPage(session, uploads, { onSignedOut: start });
  show(page.title, ...page.elements);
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
