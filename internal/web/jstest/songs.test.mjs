import assert from "node:assert/strict";
import { test } from "node:test";
import { arrange, moved } from "../static/assets/songs.js";

const songs = [
  { title: "Halo", bpm: 80, key: { root: 9, minor: false } },
  { title: "Déjà Vu (Beyoncé)", bpm: 0 },
  { title: "2 Become 1", bpm: 144, key: { root: 5, minor: false } },
  { title: "10 Years", bpm: 95, key: { root: 9, minor: true } },
];
const titles = (list) => list.map((song) => song.title);

test("search finds words in any order, without accents, in title and key", () => {
  assert.deepEqual(titles(arrange(songs, " beyonce DEJA ", "newest")), ["Déjà Vu (Beyoncé)"]);
  assert.deepEqual(titles(arrange(songs, "a minor", "newest")), ["10 Years"]);
  assert.deepEqual(arrange(songs, "halo minor", "newest"), []);
  assert.equal(arrange(songs, "  ", "newest").length, 4);
});

test("songs are ordered without changing the list", () => {
  const before = titles(songs);
  assert.deepEqual(titles(arrange(songs, "", "title")), ["2 Become 1", "10 Years", "Déjà Vu (Beyoncé)", "Halo"]);
  assert.deepEqual(titles(arrange(songs, "", "tempo")), ["Halo", "10 Years", "2 Become 1", "Déjà Vu (Beyoncé)"]);
  assert.deepEqual(titles(arrange(songs, "", "anything")), before);
  assert.deepEqual(titles(songs), before);
});

test("an entry moves within the list and not beyond", () => {
  assert.deepEqual(moved(["a", "b", "c"], "c", -1), ["a", "c", "b"]);
  assert.deepEqual(moved(["a", "b", "c"], "a", 1), ["b", "a", "c"]);
  assert.deepEqual(moved(["a", "b", "c"], "a", -1), ["a", "b", "c"]);
  assert.deepEqual(moved(["a", "b", "c"], "a", 9), ["b", "c", "a"]);
});
