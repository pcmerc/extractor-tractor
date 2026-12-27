import assert from "node:assert/strict";
import { test } from "node:test";
import { Awake } from "../static/assets/awake.js";
import * as p from "../static/assets/pedal.js";

const key = (code, key, field = null) => ({ code, key, target: { closest: () => field } });

test("keys are told apart by their place, or by what they send", () => {
  assert.equal(p.keyId(key("PageDown", "PageDown")), "PageDown");
  assert.equal(p.keyId(key("", "ArrowUp")), "ArrowUp");
  assert.equal(p.keyLabel(key("Space", " ")), "Space");
  assert.equal(p.keyLabel(key("KeyB", "b")), "B");
  assert.equal(p.keyLabel(key("ArrowUp", "ArrowUp")), "↑");
  assert.ok(p.isUsable(key("Space", " ")));
  for (const bad of [key("Escape", "Escape"), key("Tab", "Tab"), key("ShiftLeft", "Shift"), key("", ""), key("Unidentified", "Unidentified")]) assert.ok(!p.isUsable(bad), bad.key);
});

test("a key does one thing, and the last choice counts", () => {
  let keys = p.assign({}, "play", { id: "PageDown", label: "Page down" });
  keys = p.assign(keys, "back", { id: "PageUp", label: "Page up" });
  assert.equal(p.actionOf(keys, key("PageUp", "PageUp")), "back");
  keys = p.assign(keys, "mark", { id: "PageDown", label: "Page down" });
  assert.equal(p.actionOf(keys, key("PageDown", "PageDown")), "mark");
  assert.deepEqual(Object.keys(keys).sort(), ["back", "mark"]);
  keys = p.assign(keys, "back", { id: "Enter", label: "Enter" });
  assert.equal(p.actionOf(keys, key("PageUp", "PageUp")), undefined);
  assert.deepEqual(Object.keys(p.assign(keys, "back", null)), ["mark"]);
});

test("what was stored is checked", () => {
  assert.deepEqual(p.readPedal(null), {});
  assert.deepEqual(p.readPedal("{"), {});
  assert.deepEqual(p.readPedal('"text"'), {});
  assert.deepEqual(p.readPedal('{"play":{"id":"Space","label":"Space","more":1},"loop":{"id":1},"explode":{"id":"KeyX","label":"X"}}'), { play: { id: "Space", label: "Space" } });
});

test("typing goes on in fields, but other keys belong to the pedal", () => {
  const field = {};
  assert.ok(p.forTyping(key("KeyB", "b", field)));
  assert.ok(p.forTyping(key("ArrowLeft", "ArrowLeft", field)));
  assert.ok(!p.forTyping(key("PageDown", "PageDown", field)));
  assert.ok(!p.forTyping(key("ArrowUp", "ArrowUp", field))); // would change a number
  assert.ok(!p.forTyping(key("KeyB", "b")));
});

test("the screen stays on while playing and a while after", async () => {
  const listeners = new Set();
  const page = { visibilityState: "visible", addEventListener: (_, f) => listeners.add(f), removeEventListener: (_, f) => listeners.delete(f) };
  const locks = [];
  const wakeLock = { request: async () => (locks.push({ released: false, release: async function () { this.released = true; } }), locks.at(-1)) };
  const settle = (ms = 0) => new Promise((resolve) => setTimeout(resolve, ms));
  const on = () => locks.some((lock) => !lock.released);

  const awake = new Awake(wakeLock, page, 40);
  awake.set(true);
  awake.set(true);
  await settle();
  assert.equal(locks.length, 1);
  awake.set(false);
  await settle(10);
  assert.ok(on(), "let go at once");
  awake.set(true); // before the time is over
  await settle(50);
  assert.ok(on() && locks.length === 1);

  // The browser lets go when the page is hidden, and it comes back with the page.
  locks[0].released = true;
  page.visibilityState = "hidden";
  listeners.forEach((f) => f());
  await settle();
  assert.equal(locks.length, 1);
  page.visibilityState = "visible";
  listeners.forEach((f) => f());
  await settle();
  assert.ok(on() && locks.length === 2);

  awake.set(false);
  await settle(60);
  assert.ok(!on());

  // Leaving the page while the browser still thinks about it.
  awake.set(true);
  awake.close();
  await settle();
  assert.ok(!on());
  assert.equal(listeners.size, 0);
  new Awake(undefined, page).set(true); // an old browser, or no https
});
