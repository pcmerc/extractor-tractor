// The page where users look after their account.
import { api, confirmDialog, h, notify, saveFile } from "./dom.js";
import { field, form, formDialog, hiddenName, newPasswordField, passwordField } from "./forms.js";
import { createPasskey, hasPasskeys } from "./passkey.js";

const day = (time) => new Date(time).toLocaleDateString(undefined, { day: "numeric", month: "short", year: "numeric" });

const item = (name, text, ...buttons) => h("div", { class: "item" }, h("div", {}, h("strong", {}, name), h("span", {}, text)), h("div", { class: "row" }, ...buttons));

// The server shows recovery codes once, so this dialog can't be left by accident.
function codesDialog(user, codes) {
  return new Promise((resolve) => {
    const text = `Extractor Tractor at ${location.host}\nRecovery codes for ${user}, ${day(Date.now())}\nEach works once.\n\n${codes.join("\n")}\n`;
    const list = h("ol", { class: "codes" }, codes.map((code) => h("li", {}, code)));
    const copy = h("button", { type: "button", onclick: async () => {
      try {
        await navigator.clipboard.writeText(text);
        copy.textContent = "Copied";
      } catch {
        getSelection().selectAllChildren(list); // the browser refused; the user can copy them by hand
      }
    } }, "Copy");
    const dialog = h("dialog", { class: "tall", oncancel: (event) => event.preventDefault(), onclose: () => (resolve(), dialog.remove()) },
      h("h2", {}, "Your recovery codes"),
      h("p", {}, "Each of these gets you in once if you forget your password or lose your phone. Print them or put them in a password manager. They can't be shown again."),
      list,
      h("small", {}, "Keep them like a key: with one of them and your username, anybody can set a new password."),
      h("div", { class: "actions" },
        copy, h("button", { type: "button", onclick: () => saveFile(new Blob([text], { type: "text/plain" }), "extractor-tractor-recovery-codes.txt") }, "Save as a file"),
        h("button", { type: "button", class: "main", onclick: () => dialog.close() }, "I've put them away")));
    document.body.append(dialog);
    dialog.showModal();
  });
}

// Draws a QR code from rows of 1 and 0. It is dark on white in every theme, with a
// margin, because that is what phones look for.
function drawCode(rows) {
  const size = rows.length + 8;
  const scale = 5;
  const canvas = h("canvas", { class: "qr", width: size * scale, height: size * scale, role: "img", "aria-label": "QR code for your authenticator app" });
  const context = canvas.getContext("2d");
  context.fillStyle = "#fff";
  context.fillRect(0, 0, canvas.width, canvas.height);
  context.fillStyle = "#000";
  rows.forEach((row, y) => [...row].forEach((bit, x) => bit === "1" && context.fillRect((x + 4) * scale, (y + 4) * scale, scale, scale)));
  return canvas;
}

// `onDeleted` is called when the account is gone.
export async function accountPage(session, { onDeleted }) {
  const recovery = h("section", { class: "card" });
  const second = h("section", { class: "card" });
  let account;

  async function load() {
    account = await api("GET", "/api/account");
    session.recoverable = Boolean(account.email) || account.recovery_codes > 0;
    drawRecovery();
    drawSecond();
  }
  // Asks for the password and does something with it.
  const change = async ({ path, done, body = {}, ...rest }) => {
    const reply = await formDialog({ ...rest, fields: [hiddenName(session.user), ...(rest.fields ?? []), passwordField()], run: async ({ username, ...data }) => (await api("POST", path, { ...body, ...data })) ?? true });
    if (!reply) return null;
    if (done) notify(done);
    await load();
    return reply;
  };

  // --- Getting back in

  async function makeCodes() {
    const reply = await change({
      title: account.recovery_codes ? "Make new recovery codes?" : "Make recovery codes", submit: "Make codes", path: "/api/account/codes",
      content: account.recovery_codes ? [h("p", {}, "The ones you have now stop working.")] : [],
    });
    if (reply) await codesDialog(session.user, reply.codes);
  }
  const setAddress = () => change({
    title: account.email ? "Change your address" : "Add your address", submit: "Send the message", path: "/api/account/email",
    content: [h("p", {}, "You'll get a message with a link. The address counts once you have opened it.")],
    fields: [field("E-mail address", { name: "address", type: "email", autocomplete: "email", required: true, maxlength: "254" })],
    done: "The message is on its way. Open the link in it within a day.",
  });
  const removeAddress = () => change({ title: "Remove your address?", submit: "Remove it", path: "/api/account/email/delete", done: "Address removed" });

  function drawRecovery() {
    const { email, mail, recovery_codes: codes } = account;
    recovery.replaceChildren(
      h("h2", {}, "If you forget your password"),
      session.recoverable ? "" : h("p", {}, "There is no way back into your account yet. Set one up now, while you still can."),
      item("Recovery codes", codes ? `${codes === 1 ? "One code" : `${codes} codes`} left. Each works once.` : "You have none.",
        h("button", { onclick: makeCodes }, codes ? "Make new codes" : "Make codes")),
      mail || email ? item("E-mail", email || "A link to a new password can come by e-mail, and news when something here changes.",
        mail && h("button", { onclick: setAddress }, email ? "Change" : "Add your address"), email && h("button", { class: "quiet", onclick: removeAddress }, "Remove")) : "");
  }

  // --- The second step

  async function finished(reply) {
    if (!reply) return;
    await load();
    if (reply.codes?.length) await codesDialog(session.user, reply.codes);
    else notify("Done. Signing in needs a second step now.");
  }
  async function addApp() {
    const setup = await formDialog({
      title: "Use an authenticator app", submit: "Continue", fields: [hiddenName(session.user), passwordField()],
      content: [h("p", {}, "An app on your phone, such as Aegis, 2FAS, Google Authenticator or your password manager, shows a new code every 30 seconds. You'll enter one when you sign in.")],
      run: ({ password }) => api("POST", "/api/account/authenticator/start", { password }),
    });
    if (!setup) return;
    finished(await formDialog({
      title: "Add this to your app", submit: "Turn it on",
      content: [
        drawCode(setup.code),
        h("p", {}, "Scan the code with the app. On the same phone, ", h("a", { href: setup.link }, "open the app"), "."),
        h("details", {}, h("summary", {}, "Type it in instead"), h("code", { class: "secret" }, setup.secret.match(/.{1,4}/g).join(" "))),
      ],
      fields: [field("Code that the app shows now", { name: "code", inputmode: "numeric", autocomplete: "one-time-code", required: true, maxlength: "7" })],
      run: ({ code }) => api("POST", "/api/account/authenticator", { token: setup.token, code }),
    }));
  }
  const addPasskey = async () => finished(await formDialog({
    title: "Add a passkey", submit: "Continue",
    content: [h("p", {}, "Your browser asks for your fingerprint, face, PIN or security key. You'll use the same one when you sign in.")],
    fields: [hiddenName(session.user), field("Name", { name: "name", autocomplete: "off", maxlength: "60", placeholder: "Such as: my phone" }, "So that you recognise it here later"), passwordField()],
    run: async ({ name, password }) => {
      const question = await api("POST", "/api/account/passkeys/start", { password });
      return api("POST", "/api/account/passkeys", { token: question.token, name, ...(await createPasskey(question, session.user)) });
    },
  }));
  const last = () => account.passkeys.length + account.authenticator === 1;
  const warning = () => (last() ? [h("p", {}, "It's your only second step. Your password alone will be enough to sign in.")] : []);
  const removeApp = () => change({ title: "Remove the authenticator app?", submit: "Remove it", content: warning(), path: "/api/account/authenticator/delete", done: "Authenticator app removed" });
  const removePasskey = (key) => change({ title: `Remove “${key.name}”?`, submit: "Remove it", content: warning(), path: "/api/account/passkeys/delete", body: { id: key.id }, done: "Passkey removed" });

  function drawSecond() {
    const { authenticator, passkeys, can_passkeys: possible } = account;
    second.replaceChildren(
      h("h2", {}, "Second step"),
      h("p", {}, authenticator || passkeys.length ? "Signing in needs your password and one of these, or a recovery code." : "Somebody who finds out your password still can't sign in without your phone or security key."),
      item("Authenticator app", authenticator ? "On" : "Codes from an app on your phone",
        authenticator ? h("button", { class: "quiet", onclick: removeApp }, "Remove") : h("button", { onclick: addApp }, "Set up")),
      ...passkeys.map((key) => item(key.name, `Passkey, added ${day(key.created_at)}, ${key.used_at ? `last used ${day(key.used_at)}` : "not used yet"}`,
        h("button", { class: "quiet", "aria-label": `Remove ${key.name}`, onclick: () => removePasskey(key) }, "Remove"))),
      possible ? item(passkeys.length ? "Another passkey" : "Passkey", hasPasskeys() ? "Your fingerprint, face or PIN on this device, your phone or a security key" : "This browser can't make passkeys.",
        hasPasskeys() && h("button", { onclick: addPasskey }, "Add a passkey")) : "");
  }

  await load();
  return {
    title: "Account", close() {},
    elements: [h("h1", {}, session.user), h("div", { class: "columns" }, recovery, second,
      h("section", { class: "card" }, h("h2", {}, "Change password"), form({
        action: "Change password", submit: "Change password",
        fields: [
          hiddenName(session.user),
          field("Current password", { name: "current", type: "password", autocomplete: "current-password", required: true }),
          newPasswordField(session, "New password", "This signs you out everywhere else."),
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
          action: "Delete account", submit: "Delete account", fields: [passwordField("Password")],
          run: async (data) => {
            if (!(await confirmDialog("Delete your account?", "Your account and all your songs will be gone. This can't be undone.", "Delete account"))) return;
            await api("POST", "/api/account/delete", data);
            await onDeleted();
          },
        })))],
  };
}
