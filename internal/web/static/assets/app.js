// Accounts and moving between pages.
import { accountPage } from "./account.js";
import { adminPage, reportedPage } from "./admin.js";
import { $, api, h } from "./dom.js";
import { libraryPage, setlistPage } from "./library.js";
import { loadSetlists, setlistBar } from "./setlists.js";
import { emailPage, forgottenPage, resetPage, welcomePage } from "./signin.js";
import { songPage } from "./song.js";
import { forgetTakes } from "./takes.js";
import { Uploads } from "./uploads.js";

let session;
let page = null; // the one that is open, if it has something to clean up
let uploads = null; // goes on while the user looks at other pages

function leave() {
  for (const dialog of document.querySelectorAll("dialog[open]")) dialog.close();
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
      ? h("nav", {}, session.admin && h("a", { class: "fixed", href: "#/admin" }, session.reported ? `Admin (${session.reported})` : "Admin"), h("a", { href: "#/account" }, session.user), h("button", { class: "quiet", onclick: signOut }, "Sign out"))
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

function signedIn(info) {
  session = info;
  drawBar();
  route();
}

async function accountDeleted() {
  await forgetTakes().catch(() => {});
  uploads?.stop();
  location.hash = "#/";
  location.reload();
}

// Leaves a page that a link in a mail led to. The link is not kept in the history, and
// the session may have ended.
function startOver() {
  history.replaceState(null, "", "#/");
  start();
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
  if (name === "reset") return openPage(id ? resetPage(session, id, startOver) : forgottenPage(session, startOver), "That link doesn't work");
  if (name === "email" && id) return openPage(emailPage(id, startOver), "That link doesn't work");
  if (!session.user && !(shared && session.sharing === "anyone")) return show("", welcomePage(session, shared, signedIn));
  if (name === "account") return openPage(accountPage(session, { onDeleted: accountDeleted }), "Your account can't be shown");
  if (shared) return openPage(songPage(`/api/shared/${encodeURIComponent(id)}`, session, { own: false }), "That song isn't here");
  if (name === "admin" && session.admin) return id === "song" ? openPage(reportedPage(setId, session), "That song isn't here") : openPage(adminPage(session, { changed: drawBar }), "This page can't be shown");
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
