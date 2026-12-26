// Builds page elements. Text always goes in as text, never as HTML, so nothing
// a user or a model wrote can become markup.
export function h(tag, props = {}, ...children) {
  const element = document.createElement(tag);
  for (const [key, value] of Object.entries(props ?? {})) {
    if (value === undefined || value === null || value === false) continue;
    if (key.startsWith("on")) element.addEventListener(key.slice(2), value);
    else if (key === "class") element.className = value;
    else if (key === "vars") for (const [name, v] of Object.entries(value)) element.style.setProperty(name, v);
    else if (key in element && typeof value !== "string") element[key] = value;
    else element.setAttribute(key, value === true ? "" : value);
  }
  element.append(...children.flat().filter((child) => child !== null && child !== undefined && child !== false));
  return element;
}

export const $ = (id) => document.getElementById(id);

// Offers something made in the page as a download.
export function saveFile(blob, name) {
  const url = URL.createObjectURL(blob);
  h("a", { href: url, download: name.replace(/[\\/:*?"<>|]/g, "_") }).click();
  setTimeout(() => URL.revokeObjectURL(url), 60000);
}

let timer;
export function notify(message, isError = false) {
  const box = $("notice");
  box.textContent = message;
  box.className = isError ? "show bad" : "show";
  clearTimeout(timer);
  timer = setTimeout(() => (box.className = ""), isError ? 8000 : 4000);
}

export class ApiError extends Error {
  constructor(status, body) {
    super(body?.message ?? "The server could not be reached. Try again.");
    this.status = status;
    this.code = body?.error;
  }
}

export async function api(method, path, body, options = {}) {
  let response;
  try {
    response = await fetch(path, {
      method,
      headers: body === undefined ? {} : { "Content-Type": "application/json" },
      body: body === undefined ? undefined : JSON.stringify(body),
      ...options,
    });
  } catch (error) {
    if (error.name === "AbortError") throw error;
    throw new ApiError(0);
  }
  if (!response.ok) throw new ApiError(response.status, await response.json().catch(() => null));
  if (options.raw) return response;
  return response.status === 204 ? null : response.json();
}

// Asks for a line of text and resolves to it, or to "" when the user gives up.
export function askDialog(title, label, value, action) {
  return new Promise((resolve) => {
    const input = h("input", { type: "text", maxlength: "60", required: true, value, autocomplete: "off" });
    const dialog = h("dialog", { onclose: () => (resolve(dialog.returnValue === "yes" ? input.value.trim() : ""), dialog.remove()) },
      h("form", { method: "dialog" },
        h("h2", {}, title),
        h("label", { class: "field" }, h("span", {}, label), input),
        h("div", { class: "actions" },
          h("button", { type: "button", class: "quiet", onclick: () => dialog.close() }, "Cancel"),
          h("button", { value: "yes", class: "main" }, action))));
    document.body.append(dialog);
    dialog.showModal();
    input.select();
  });
}

// Opens a small dialog and resolves to true when the user goes ahead.
export function confirmDialog(title, text, action, style = "danger") {
  return new Promise((resolve) => {
    const dialog = h("dialog", { onclose: () => (resolve(dialog.returnValue === "yes"), dialog.remove()) },
      h("form", { method: "dialog" },
        h("h2", {}, title),
        h("p", {}, text),
        h("div", { class: "actions" },
          h("button", { value: "no", class: "quiet" }, "Cancel"),
          h("button", { value: "yes", class: style }, action))));
    document.body.append(dialog);
    dialog.showModal();
  });
}
