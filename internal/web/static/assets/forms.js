// Forms that show problems next to the button that caused them.
import { h } from "./dom.js";

// `cancel` is another button beside the one that sends the form.
export function form({ action, submit, fields, run, cancel }) {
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
  }, ...fields.filter(Boolean), problem, cancel ? h("div", { class: "actions" }, cancel, button) : button);
  return element;
}

export const field = (label, props, hint) =>
  h("label", { class: "field" }, h("span", {}, label), h("input", props), hint && h("small", {}, hint));

export const passwordField = (label = "Your password") =>
  field(label, { name: "password", type: "password", autocomplete: "current-password", required: true });

export const newPasswordField = (session, label, hint) =>
  field(label, { name: "new", type: "password", autocomplete: "new-password", required: true, minlength: String(session.limits.password) }, hint);

// Lets a password manager know whose password it is.
export const hiddenName = (user) =>
  h("input", { type: "text", name: "username", autocomplete: "username", value: user, class: "hidden", tabindex: "-1", "aria-hidden": "true" });

// Opens a dialog with a form. It stays open until `run` succeeds, and resolves to
// what that returned, or to undefined when the user gives up.
export function formDialog({ title, content = [], ...rest }) {
  return new Promise((resolve) => {
    let result;
    const cancel = h("button", { type: "button", class: "quiet", onclick: () => dialog.close() }, "Cancel");
    const element = form({ action: title, ...rest, cancel, run: async (data) => {
      result = await rest.run(data);
      dialog.close();
    } });
    const dialog = h("dialog", { class: "tall", onclose: () => (resolve(result), dialog.remove()) }, h("h2", {}, title), ...content, element);
    document.body.append(dialog);
    dialog.showModal();
  });
}
