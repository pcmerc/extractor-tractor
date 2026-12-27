// What somebody sees who isn't signed in: the start page with its forms, and the
// pages that links in mails lead to.
import { api, h, notify } from "./dom.js";
import { field, form, newPasswordField, passwordField } from "./forms.js";
import { hasPasskeys, usePasskey } from "./passkey.js";

const nameField = (props, hint) => field("Username", { name: "username", autocomplete: "username", required: true, autocapitalize: "none", ...props }, hint);
const link = (text, onclick) => h("button", { type: "button", class: "link", onclick }, text);

// `onSignedIn` gets the new session.
export function welcomePage(session, shared, onSignedIn) {
  const canRegister = session.registration !== "closed";
  const box = h("div", { class: "card" });
  const invitation = shared && h("p", {}, "Someone shared a song with you. Sign in to open it.");
  const draw = (...content) => box.replaceChildren(...content.filter(Boolean));

  const signIn = (problem) => draw(
    h("h2", {}, "Sign in"), invitation, typeof problem === "string" && h("p", { class: "problem", role: "alert" }, problem),
    form({
      action: "Sign in", submit: "Sign in", fields: [nameField(), passwordField("Password")],
      run: async (data) => {
        const reply = await api("POST", "/api/login", data);
        if (reply.second) secondStep(reply.second);
        else onSignedIn(reply);
      },
    }),
    h("a", { href: "#/reset" }, "Forgot your password?"),
    canRegister && link("Create an account", register));

  function secondStep({ authenticator, passkey }) {
    const finish = async (body) => {
      try {
        onSignedIn(await api("POST", "/api/login/second", body));
      } catch (error) {
        if (error.code !== "again") throw error;
        signIn(error.message);
      }
    };
    const usable = passkey && hasPasskeys();
    const code = field(authenticator ? "Code" : "Recovery code", { name: "code", autocomplete: "one-time-code", autocapitalize: "none", spellcheck: "false", required: true, maxlength: "40" },
      authenticator ? "6 digits from your authenticator app, or one of your recovery codes" : "One of those you put away when you set up the second step");
    const codeForm = form({ action: "Enter a code", submit: "Sign in", fields: [code], run: finish });
    draw(
      h("h2", {}, "One more step"),
      usable && form({ action: "Use a passkey", submit: "Use your passkey", fields: [], run: async () => finish({ passkey: await usePasskey(passkey) }) }),
      passkey && !usable && h("p", {}, "This browser can't use your passkey."),
      usable && h("p", {}, "Or without it:"),
      codeForm,
      link("Start again", signIn));
    if (usable) codeForm.querySelector("button").className = "";
    else code.querySelector("input").focus();
  }

  const register = () => draw(
    h("h2", {}, "Create an account"),
    form({
      action: "Create an account", submit: "Create account",
      fields: [
        session.registration === "invite" && field("Invite code", { name: "invite", autocomplete: "off", required: true }),
        nameField({ pattern: "[A-Za-z0-9][A-Za-z0-9_\\-]{2,31}" }, "3 to 32 letters, digits, dashes or underscores"),
        newPasswordField(session, "Password", `At least ${session.limits.password} characters. A few unrelated words work well.`),
        h("label", { class: "check" }, h("input", { type: "checkbox", name: "agreed", required: true }),
          h("span", {}, "I'll only upload recordings I have the right to use.")),
      ],
      run: async ({ new: password, agreed, ...data }) => onSignedIn(await api("POST", "/api/register", { ...data, password, agreed: agreed === "on" })),
    }),
    link("I already have an account", signIn));

  signIn();
  return h("div", { class: "welcome" },
    h("section", {},
      h("h1", {}, "Take a song apart. Play the part that's yours."),
      h("p", { class: "lead" }, "Upload a recording and get vocals, drums, bass, guitar and piano as separate tracks. Mute your instrument, slow it down, loop the hard bit and play along."),
      furrows()),
    box);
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

const page = (title, ...elements) => ({ title, elements: [h("h1", {}, title), h("div", { class: "columns narrow" }, ...elements)], close() {} });

// --- A new password --------------------------------------------------------------

// `onDone` goes to the start page and forgets who was signed in.
export function forgottenPage(session, onDone) {
  const sent = h("p", { role: "status" });
  return page("A new password",
    session.mail && h("section", { class: "card" }, h("h2", {}, "By e-mail"),
      h("p", {}, "This works if you added your address to your account."),
      form({
        action: "Send a link", submit: "Send me a link",
        fields: [field("E-mail address", { name: "address", type: "email", autocomplete: "email", required: true, maxlength: "254" })],
        run: async (data, element) => {
          await api("POST", "/api/reset/request", data);
          element.reset();
          sent.textContent = "If an account has this address, a link is on its way. It works for 30 minutes.";
        },
      }), sent),
    h("section", { class: "card" }, h("h2", {}, "With a recovery code"),
      h("p", {}, "One of the codes that you made on your account page and put away."),
      form({
        action: "Use a recovery code", submit: "Set new password",
        fields: [
          nameField(),
          field("Recovery code", { name: "code", autocomplete: "off", autocapitalize: "none", spellcheck: "false", required: true, maxlength: "40", placeholder: "xxxx-xxxx-xxxx-xxxx" }),
          newPasswordField(session, "New password", "This signs you out everywhere."),
        ],
        run: async ({ new: password, ...data }) => {
          await api("POST", "/api/reset", { ...data, password });
          notify("Password changed. Sign in with the new one.");
          onDone();
        },
      })),
    h("section", { class: "card" }, h("h2", {}, "Neither of them?"),
      h("p", {}, "Ask whoever runs this site. They can make a link for you with which you choose a new password.")));
}

export async function resetPage(session, token, onDone) {
  const { user } = await api("POST", "/api/reset/check", { token });
  return page("A new password", h("section", { class: "card" }, form({
    action: "Set new password", submit: "Set new password",
    fields: [
      field("Username", { name: "username", autocomplete: "username", value: user, readOnly: true }),
      newPasswordField(session, "New password", `At least ${session.limits.password} characters. This signs you out everywhere.`),
    ],
    run: async ({ new: password }) => {
      await api("POST", "/api/reset", { token, password });
      notify("Password changed. Sign in with the new one.");
      onDone();
    },
  })));
}

// --- An address -------------------------------------------------------------------

// Asks before it confirms, because some mail programs open links by themselves.
export async function emailPage(token, onDone) {
  const { user, address } = await api("POST", "/api/email/check", { token });
  return page("Confirm your address", h("section", { class: "card" },
    h("p", { class: "breaks" }, "Use ", h("strong", {}, address), " for the account ", h("strong", {}, user), "? A link to a new password will go there when somebody asks for one."),
    form({
      action: "Confirm your address", submit: "Yes, use it", fields: [],
      run: async () => {
        await api("POST", "/api/email/confirm", { token });
        notify("Your address is confirmed");
        onDone();
      },
    })));
}
