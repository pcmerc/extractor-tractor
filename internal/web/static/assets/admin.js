// The pages for admins: reported songs, accounts and invites.
import { api, confirmDialog, h, notify } from "./dom.js";
import { field, form, formDialog, passwordField } from "./forms.js";
import { clock } from "./math.js";
import { reasons } from "./report.js";
import { songPage } from "./song.js";

const day = (time) => new Date(time).toLocaleDateString(undefined, { day: "numeric", month: "short", year: "numeric" });
const count = (number, one, many) => (number === 1 ? `1 ${one}` : `${number} ${many}`);
export const size = (bytes) => (bytes >= 1e9 ? `${(bytes / 1e9).toFixed(1)} GB` : `${Math.ceil(bytes / 1e6)} MB`);
const userPath = (name, what) => `/api/admin/users/${encodeURIComponent(name)}/${what}`;

// Shows something that can't be shown again.
function secretDialog(title, text, value) {
  const input = h("input", { type: "text", readOnly: true, value, "aria-label": title, onfocus: () => input.select() });
  const copy = h("button", { type: "button", class: "main", onclick: async () => {
    try {
      await navigator.clipboard.writeText(value);
      copy.textContent = "Copied";
    } catch {
      input.select(); // the browser refused; the admin can copy it by hand
    }
  } }, "Copy");
  const dialog = h("dialog", { class: "tall", onclose: () => dialog.remove() }, h("h2", {}, title), h("p", {}, text), h("div", { class: "share-link" }, input, copy),
    h("div", { class: "actions" }, h("button", { type: "button", class: "quiet", onclick: () => dialog.close() }, "Close")));
  document.body.append(dialog);
  dialog.showModal();
}

async function attempt(action, done) {
  try {
    await action();
    notify(done);
    return true;
  } catch (error) {
    notify(error.message, true);
    return error.status === 404; // it is dealt with already
  }
}

async function block(name) {
  if (!(await confirmDialog(`Block ${name}?`, "They are signed out and can't sign in, and links to their songs stop working. Nothing is deleted, and you can undo this.", "Block"))) return false;
  return attempt(() => api("POST", userPath(name, "block")), `${name} is blocked`);
}

// What can be done about a reported song. `after` is called once it is done.
function decisions(song, after) {
  const path = (what) => `/api/admin/songs/${encodeURIComponent(song.id)}/${what}`;
  const then = async (done) => (await done) && after();
  return h("div", { class: "row" },
    h("button", { onclick: () => then(attempt(() => api("POST", path("dismiss")), "The report is closed")) }, "Nothing wrong"),
    h("button", { onclick: async () => {
      if (await confirmDialog("End the link?", `Nobody can open it any more, and ${song.owner} can't make a new one for this song. They keep the song and are told why.`, "End the link")) then(attempt(() => api("POST", path("bar")), "The link has ended"));
    } }, "End the link"),
    h("button", { onclick: async () => {
      if (await confirmDialog(`Delete “${song.title}”?`, `The song is removed from the library of ${song.owner}, who is told why. This can't be undone.`, "Delete song")) then(attempt(() => api("POST", path("delete")), "The song is deleted"));
    } }, "Delete song"),
    !song.admin && !song.blocked && h("button", { class: "quiet", onclick: () => then(block(song.owner)) }, `Block ${song.owner}`));
}

const report = ({ reason, text, contact, reporter, created }) => h("li", {},
  h("strong", {}, reasons[reason] ?? "Something else"), h("span", {}, `${day(created)}, ${reporter ? `by ${reporter}` : "by somebody who wasn't signed in"}`),
  text && h("p", { class: "said" }, text), contact && h("span", {}, `Can be reached at: ${contact}`));

// A reported song in the player, with what people said about it.
export async function reportedPage(id, session) {
  const { reports } = await api("GET", "/api/admin");
  const song = reports.find((one) => one.id === id);
  if (!song) throw new Error("There is no open report about this song any more.");
  const loaded = await songPage(`/api/admin/songs/${encodeURIComponent(id)}`, session, { own: false, from: { href: "#/admin", name: "Admin" }, note: `Shared by ${song.owner}`,
    top: h("section", { class: "card wide" }, h("ul", { class: "reports" }, song.reports.map(report)), decisions(song, () => (location.hash = "#/admin"))) });
  return loaded;
}

export async function adminPage(session, { changed }) {
  let gone = false;

  // --- Reports

  const overview = h("p", { class: "lead" });
  const reported = h("div", { class: "stack" });
  const more = h("p", { class: "fine" });
  let invited = false;
  async function loadReports() {
    const view = await api("GET", "/api/admin");
    if (gone) return;
    invited = view.invites;
    session.reported = view.reported;
    changed();
    overview.textContent = [count(view.users, "account", "accounts"), count(view.songs, "song", "songs"), view.waiting ? `${view.waiting} in progress` : "", view.free ? `${size(view.free)} free` : ""].filter(Boolean).join(" · ");
    reported.replaceChildren(...view.reports.map((song) => h("section", { class: "card wide", "aria-label": `Report about ${song.title}` },
      h("div", { class: "what" }, h("a", { href: `#/admin/song/${song.id}` }, song.title), h("span", {}, `${clock(song.seconds)} · from ${song.owner}${song.blocked ? ", who is blocked" : ""} · ${song.shared ? "the link works" : "no longer shared"}`)),
      h("ul", { class: "reports" }, song.reports.map(report)), decisions(song, reload))));
    if (!view.reports.length) reported.append(h("p", { class: "empty" }, "Nobody has reported a song."));
    more.textContent = view.reported > view.reports.length ? `And ${view.reported - view.reports.length} more songs.` : "";
  }

  // --- Accounts

  const accounts = h("ul", { class: "songs" });
  const search = h("input", { type: "search", placeholder: "Username", "aria-label": "Search accounts", oninput: () => {
    clearTimeout(timer);
    timer = setTimeout(() => loadAccounts().catch(problem), 250);
  } });
  const next = h("button", { hidden: true, onclick: () => loadAccounts(next.dataset.after).catch(problem) }, "Show more");
  let timer;
  let latest = 0;
  const problem = (error) => notify(error.message, true);
  async function loadAccounts(after = "") {
    const turn = ++latest;
    const { users, more: rest } = await api("GET", `/api/admin/users?${new URLSearchParams({ search: search.value.trim(), after })}`);
    if (gone || turn !== latest) return; // another search was quicker
    if (!after) accounts.replaceChildren();
    accounts.append(...users.map(account));
    if (!accounts.children.length) accounts.append(h("li", { class: "empty" }, "No account has a name like this."));
    next.hidden = !rest;
    next.dataset.after = users.at(-1)?.name ?? "";
  }
  function account(user) {
    const facts = [user.admin && "Admin", user.blocked && "Blocked", `${count(user.songs, "song", "songs")}${user.songs ? `, ${size(user.bytes)}` : ""}`,
      user.seen ? `last here ${day(user.seen)}` : "not seen lately", `since ${day(user.created)}`, user.second_step && "second step", user.email && "has an e-mail address"];
    const act = (label, onclick) => h("button", { class: "quiet", "aria-label": `${label}: ${user.name}`, onclick }, label);
    return h("li", { class: `song person${user.blocked ? " failed" : ""}` }, h("div", { class: "what" }, h("strong", {}, user.name), h("span", {}, facts.filter(Boolean).join(" · "))),
      !user.admin && h("div", { class: "row" },
        !user.blocked && act("New password", () => newPassword(user)),
        user.blocked ? act("Unblock", async () => (await attempt(() => api("POST", userPath(user.name, "unblock")), `${user.name} can sign in again`)) && reload())
          : act("Block", async () => (await block(user.name)) && reload()),
        act("Delete", () => remove(user))));
  }
  async function newPassword({ name, second_step: second }) {
    const reply = await formDialog({
      title: `A new password for ${name}`, submit: "Make a link", fields: [passwordField()],
      content: [h("p", {}, `You get a link with which ${name} can choose a new password. Make sure that it is really them who asks. ${second ? "They still need their second step." : "Whoever has the link can open the account."} They'll be told about it.`)],
      run: (data) => api("POST", userPath(name, "link"), data),
    });
    if (reply) secretDialog("The link", `Give it to ${name} in a way that only they can read. It works once, within a day, and can't be shown again.`, reply.link);
  }
  async function remove({ name, songs }) {
    const done = await formDialog({
      title: `Delete ${name}?`, submit: "Delete account", fields: [passwordField()],
      content: [h("p", {}, `The account${songs ? ` and ${count(songs, "song", "songs")}` : ""} will be gone. This can't be undone.`)],
      run: async (data) => (await api("POST", userPath(name, "delete"), data)) ?? true,
    });
    if (!done) return;
    notify(`${name} is deleted`);
    reload();
  }

  // --- Invites

  const invites = h("ul", { class: "songs" });
  async function loadInvites() {
    const list = await api("GET", "/api/admin/invites");
    invites.replaceChildren(...list.map((invite) => h("li", { class: "song person" },
      h("div", { class: "what" }, h("strong", {}, invite.note || "No note"),
        h("span", {}, invite.used ? `Used ${day(invite.used)}${invite.used_by ? ` by ${invite.used_by}` : ", the account is gone"}` : `Made ${day(invite.created)}, valid until ${day(invite.expires)}`)),
      !invite.used && h("div", { class: "row" }, h("button", { class: "quiet", "aria-label": `Delete the invite ${invite.note}`, onclick: async () => {
        if (await attempt(() => api("DELETE", `/api/admin/invites/${invite.id}`), "The invite no longer works")) loadInvites().catch(problem);
      } }, "Delete")))));
    if (!list.length) invites.append(h("li", { class: "empty" }, "There are no open invites."));
  }
  const newInvite = form({
    action: "Make an invite", submit: "Make an invite",
    fields: [field("Who is it for?", { name: "note", type: "text", maxlength: "100", autocomplete: "off" }, "A note for yourself"),
      h("label", { class: "field" }, h("span", {}, "Valid for"), h("select", { name: "days" }, ...[[1, "1 day"], [7, "1 week"], [30, "1 month"]].map(([value, text]) => h("option", { value: String(value), defaultSelected: value === 7 }, text))))],
    run: async ({ note, days }, element) => {
      const { code } = await api("POST", "/api/admin/invites", { note, days: Number(days) });
      element.reset();
      secretDialog("The invite code", "It makes one account and can't be shown again. Whoever gets it enters it at “Create an account”.", code);
      await loadInvites();
    },
  });

  const reload = () => Promise.all([loadReports(), loadAccounts()]).catch(problem);
  await Promise.all([loadReports(), loadAccounts()]);
  if (invited) await loadInvites();
  return {
    title: "Admin",
    elements: [
      h("h1", {}, "Admin"), overview,
      h("h2", {}, "Reported songs"), reported, more,
      h("div", { class: "find" }, h("h2", {}, "Accounts"), search), accounts, h("div", {}, next),
      ...(invited ? [h("h2", {}, "Invites"), h("div", { class: "columns" }, h("section", { class: "card" }, newInvite), invites)] : []),
    ],
    close() {
      gone = true;
      clearTimeout(timer);
    },
  };
}
