import assert from "node:assert/strict";
import { test } from "node:test";
import { gains } from "../static/assets/math.js";
import { dollars, isOff, offered, splitNote, stageText } from "../static/assets/split.js";

const sides = [{ name: "guitar-middle" }, { name: "guitar-sides" }];
const lead = [{ name: "guitar-lead" }, { name: "guitar-rhythm" }];

test("only one way to split the guitar is on the page", () => {
  const all = ["vocals", "guitar", "guitar-middle", "guitar-sides", "guitar-lead", "guitar-rhythm", "you"];
  const shown = (split) => all.filter((name) => !isOff(name, split));
  assert.deepEqual(shown(""), ["vocals", "guitar", "you"]);
  assert.deepEqual(shown("sides"), ["vocals", "guitar-middle", "guitar-sides", "you"]);
  assert.deepEqual(shown("lead"), ["vocals", "guitar-lead", "guitar-rhythm", "you"]);
});

test("a song offers what it has", () => {
  assert.deepEqual(offered([]), [""]);
  assert.deepEqual(offered(sides), ["", "sides"]);
  assert.deepEqual(offered([...sides, ...lead]), ["", "sides", "lead"]);
  assert.deepEqual(offered(sides.slice(1)), [""]);
});

test("tracks that are off make no sound and silence nobody", () => {
  const track = (more) => ({ mute: false, solo: false, volume: 1, ...more });
  assert.deepEqual(gains([track(), track({ off: true })]), [1, 0]);
  assert.deepEqual(gains([track(), track({ off: true, solo: true })]), [1, 0]);
  assert.deepEqual(gains([track(), track({ solo: true, volume: 0.5 })]), [0, 0.25]);
});

test("says why a guitar can't be split", () => {
  assert.match(splitNote({ unsplit: "narrow" }, "", false), /same place.*can't be split here\.$/);
  assert.match(splitNote({ unsplit: "narrow" }, "", true), /Music\.AI may be able to\.$/);
  assert.match(splitNote({ outdated: true }, "", true), /^Update this song/);
  assert.equal(splitNote({ parts: sides }, "", true), "");
  assert.match(splitNote({ parts: sides }, "sides", true), /often in the middle/);
});

test("says what it costs and what happens", () => {
  assert.equal(dollars(254, 0.1), "$0.42");
  assert.equal(dollars(1, 0.1), "$0.01");
  assert.equal(stageText({ state: "running" }), "Waiting for its turn…");
  assert.equal(stageText({ state: "running", stage: "splitting" }), "Waiting for Music.AI…");
});
