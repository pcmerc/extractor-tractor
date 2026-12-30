// Foot pedals. They send keys like a keyboard does, and which ones differs from pedal to
// pedal. So the player shows which key does what, on this device.
import { h } from "./dom.js";
import { recall, remember } from "./memory.js";

export const actions = {
  play: "Play or pause",
  back: "Back to the start of the loop or song",
  mark: "Mark a loop: start, end, then off",
  loop: "Turn the loop on or off",
  earlier: "Section before",
  later: "Next section",
  slower: "Slower by 5%",
  faster: "Faster by 5%",
  one: "Beat 1 is now",
  stage: "Stage mode on or off",
  record: "Record or stop",
  previous: "Song before in the setlist",
  next: "Next song in the setlist",
};

// What tells keys apart. Some devices don't send a code.
export const keyId = (event) => (event.code && event.code !== "Unidentified" ? event.code : event.key);

const plain = { " ": "Space", ArrowLeft: "←", ArrowRight: "→", ArrowUp: "↑", ArrowDown: "↓", PageUp: "Page up", PageDown: "Page down" };
export const keyLabel = ({ key, code }) => plain[key] ?? (key.length === 1 ? key.toUpperCase() : key === "Unidentified" ? code : key);

// Keys that leave dialogs, move the focus or only change other keys.
const taken = new Set(["Escape", "Tab", "Shift", "Control", "Alt", "Meta", "AltGraph", "CapsLock", "Fn", "Dead", "Process"]);
export const isUsable = (event) => !taken.has(event.key) && ![undefined, "", "Unidentified"].includes(keyId(event));

// Reads what was stored: {action: {id, label}}. Anything else in it is left out.
export function readPedal(text) {
  let stored;
  try {
    stored = JSON.parse(text);
  } catch {
    stored = null;
  }
  const keys = {};
  for (const action of Object.keys(actions)) {
    const { id, label } = stored?.[action] ?? {};
    if (typeof id === "string" && id && typeof label === "string") keys[action] = { id, label };
  }
  return keys;
}

// Gives a key to an action, and takes it from the one that had it.
export function assign(keys, action, key) {
  const others = Object.entries(keys).filter(([name, { id }]) => name !== action && id !== key?.id);
  return Object.fromEntries(key ? [...others, [action, key]] : others);
}

export const actionOf = (keys, event) => Object.keys(keys).find((action) => keys[action].id === keyId(event));

// Whether a key belongs to the field that has the focus rather than to the pedal.
// Whoever types wants letters and to move in the text.
export function forTyping(event) {
  if (!event.target.closest("input:not([type=range]):not([type=checkbox]), textarea")) return false;
  return event.key.length === 1 || ["Enter", "Backspace", "Delete", "ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key);
}

export class Pedal {
  constructor() {
    this.keys = readPedal(recall("pedal"));
  }

  get count() {
    return Object.keys(this.keys).length;
  }

  // The action for an event, or undefined.
  action(event) {
    return forTyping(event) ? undefined : actionOf(this.keys, event);
  }

  set(action, key) {
    this.keys = assign(this.keys, action, key);
    remember("pedal", JSON.stringify(this.keys));
  }

  // Resolves when the dialog is closed.
  dialog() {
    let listening = null; // the action that waits for its key
    let pressed = ""; // the key that was just chosen, until it is let go
    const rows = Object.entries(actions).map(([action, name]) => {
      const learn = h("button", { type: "button", onclick: () => ((listening = listening === action ? null : action), draw()) });
      const clear = h("button", { type: "button", class: "quiet", "aria-label": `No key for: ${name}`, onclick: () => (this.set(action, null), draw(), learn.focus()) }, "×");
      return { action, name, learn, clear, element: h("li", {}, h("span", {}, name), learn, clear) };
    });
    const problem = h("p", { class: "problem", role: "alert" });
    const draw = () => {
      for (const { action, name, learn, clear } of rows) {
        const mine = this.keys[action];
        clear.disabled = !mine;
        learn.textContent = listening === action ? "Press the pedal…" : mine?.label ?? "Choose";
        learn.classList.toggle("none", !mine);
        learn.setAttribute("aria-label", listening === action ? `Press the pedal for: ${name}` : mine ? `${mine.label}: change the key for: ${name}` : `Choose the key for: ${name}`);
        learn.setAttribute("aria-pressed", String(listening === action));
      }
    };
    const onKey = (event) => {
      if (!listening) return;
      if (event.key === "Tab") {
        listening = null;
        return draw();
      }
      event.preventDefault();
      event.stopPropagation();
      problem.textContent = "";
      if (event.key === "Escape") listening = null;
      else if (event.repeat || (taken.has(event.key) && event.key !== "Unidentified")) return;
      else if (!isUsable(event)) problem.textContent = "The browser doesn't say which key this is. Try another mode of the pedal.";
      else {
        pressed = keyId(event);
        this.set(listening, { id: pressed, label: keyLabel(event) });
        listening = null;
      }
      draw();
    };
    // Letting go of Space would press the button that has the focus.
    const onKeyUp = (event) => {
      if (keyId(event) === pressed) event.preventDefault();
      pressed = "";
    };
    return new Promise((resolve) => {
      const dialog = h("dialog", { class: "tall", onclose: () => {
        document.removeEventListener("keydown", onKey, true);
        document.removeEventListener("keyup", onKeyUp, true);
        dialog.remove();
        resolve();
      } },
        h("h2", {}, "Foot pedal"),
        h("p", {}, "Connect a Bluetooth or USB pedal that turns pages; it works like a keyboard. Choose what you want to do with your foot, then press the pedal. Any key of a keyboard works too."),
        h("ul", { class: "pedal" }, ...rows.map((row) => row.element)), problem,
        h("p", { class: "fine" }, "This is kept on this device. While you play, the keys do only this, and not what they usually do."),
        h("div", { class: "actions" }, h("button", { type: "button", class: "main", onclick: () => dialog.close() }, "Done")));
      document.addEventListener("keydown", onKey, true);
      document.addEventListener("keyup", onKeyUp, true);
      draw();
      document.body.append(dialog);
      dialog.showModal();
    });
  }
}
