import assert from "node:assert/strict";
import { test } from "node:test";
import { additions, canUpdate, updateText, waiting } from "../static/assets/update.js";

const stems = [{ name: "vocals" }, { name: "guitar" }];

test("says what an update adds", () => {
  assert.deepEqual(additions({ stems }), ["chords", "suggested sections", "the tuning", "the guitar in two parts"]);
  assert.deepEqual(additions({ stems, key: {}, suggested: [{}], unsplit: "narrow" }), ["the tuning"]);
  assert.deepEqual(additions({ stems, key: {}, beats: [1, 2], suggested: [{}], unsplit: "narrow", tuning: 0 }), ["bars for a chord chart"]);
  assert.deepEqual(additions({ stems, key: {}, beats: [1, 2], bars: {}, suggested: [{}], unsplit: "narrow", tuning: 0 }), []);
  assert.deepEqual(additions({ stems: stems.slice(0, 1), key: {}, suggested: [{}], tuning: 0 }), []);
});

test("knows which songs can be updated", () => {
  assert.equal(canUpdate({ outdated: true }), true);
  assert.equal(canUpdate({ outdated: true, update: { state: "failed" } }), false); // it has a button of its own
  assert.equal(canUpdate({}), false);
  assert.equal(waiting({ update: { state: "queued" } }), true);
  assert.equal(waiting({ update: { state: "failed" } }), false);
  assert.equal(waiting({}), false);
});

test("tells how far an update is", () => {
  assert.equal(updateText({ state: "queued" }), "Waiting to be updated\u2026");
  assert.equal(updateText({ state: "running" }), "Updating\u2026");
  assert.equal(updateText({ state: "running", stage: "analysing" }), "Updating: listening\u2026");
});
