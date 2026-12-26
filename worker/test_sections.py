"""Tests for sections.py, with a made-up song whose sections are known."""

import numpy as np
import pytest

import analyze
import sections

RATE = 24000
BEAT = 0.5
random = np.random.default_rng(1)


def tone(midi: float, beats: float) -> np.ndarray:
    time = np.arange(round(beats * BEAT * RATE)) / RATE
    pitch = 440 * 2 ** ((midi - 69) / 12)
    return sum(np.sin(2 * np.pi * pitch * k * time) / k for k in range(1, 7)) * np.exp(-time) * 0.1


def chords(roots: list[int], beats: int) -> np.ndarray:
    """One chord per bar, over and over."""
    bars = [sum(tone(48 + root + interval, 4) for interval in (0, 4, 7)) for root in roots]
    return np.concatenate([bars[i % len(bars)] for i in range(beats // 4)])


def syllables(beats: int) -> np.ndarray:
    """Noise in other bands for every half beat, like words nobody knows."""
    size = round(BEAT * RATE / 2)
    frequencies = np.fft.rfftfreq(size, 1 / RATE)
    parts = []
    for _ in range(beats * 2):
        spectrum = np.zeros(len(frequencies), dtype=complex)
        for centre in random.uniform(np.log(200), np.log(7000), 3):
            near = np.abs(np.log(frequencies + 1) - centre) < 0.2
            spectrum[near] = np.exp(2j * np.pi * random.random(near.sum()))
        part = np.fft.irfft(spectrum, size)
        parts.append(0.3 * part / np.abs(part).max() * np.hanning(size))
    return np.concatenate(parts)


def song(plan: list[tuple[str, int]], voice: bool = True) -> tuple[dict[str, np.ndarray], list[float]]:
    refrain = syllables(32)
    hits = np.zeros(round(BEAT * RATE))
    hits[:1000] = random.normal(size=1000) * np.linspace(0.4, 0, 1000)
    parts: dict[str, list[np.ndarray]] = {"drums": [], "vocals": [], "other": []}
    for kind, beats in plan:
        size = round(beats * BEAT * RATE)
        parts["drums"].append(np.tile(hits, beats) * {"intro": 0.1, "chorus": 1.0}.get(kind, 0.5))
        parts["other"].append(chords([5, 7, 9, 0] if kind == "chorus" else [0, 9], beats) * (1.5 if kind == "chorus" else 0.7))
        sung = {"verse": lambda: syllables(beats) * 0.7, "chorus": lambda: refrain[:size]}.get(kind)
        parts["vocals"].append(sung() if sung and voice else np.zeros(size))
    stems = {name: np.concatenate(audio).astype(np.float32) for name, audio in parts.items()}
    return stems, [i * BEAT for i in range(sum(beats for _, beats in plan))]


def find(stems, beats):
    return sections.find_sections(iter(stems.items()), analyze.find_notes(stems["other"], None, RATE), RATE, beats)


PLAN = [("intro", 16), ("verse", 32), ("chorus", 32), ("verse", 32), ("chorus", 32), ("instrumental", 16), ("chorus", 32), ("outro", 16)]


def test_verses_and_choruses():
    found = find(*song(PLAN))
    starts = [section["start"] for section in found]
    assert starts[0] == 0 and starts == sorted(set(starts))
    at = 0.0
    for kind, beats in PLAN:
        # Every section starts where it should, though one may be found as two.
        assert min(abs(start - at) for start in starts) <= BEAT, (kind, at, found)
        middle = [section["kind"] for section in found if section["start"] <= at + beats * BEAT / 2][-1]
        if kind in ("verse", "chorus"):
            assert middle == kind, (at, found)
        at += beats * BEAT
    assert len(found) <= len(PLAN) + 3


def test_parts_when_nobody_sings():
    found = find(*song(PLAN, voice=False))
    assert len(found) > 2 and {section["kind"] for section in found} == {"part"}


def test_songs_without_sections():
    stems, beats = song(PLAN)
    short = {name: audio[: 20 * RATE] for name, audio in stems.items()}
    assert find(short, beats[:40]) == []
    assert find(short, []) == []
    assert find({name: np.zeros(100 * RATE, np.float32) for name in stems}, []) == []
    assert sections.find_sections(iter([("drums", stems["drums"])]), None, RATE, beats) == []


@pytest.mark.parametrize("quiet", ["other", "drums"])
def test_songs_without_an_instrument(quiet):
    stems, _ = song(PLAN)
    stems[quiet][:] = 0
    notes = analyze.find_notes(stems["other"], None, RATE)
    # No beats either: then there is a step every half second.
    found = sections.find_sections(iter(stems.items()), notes, RATE, [])
    assert "chorus" in {section["kind"] for section in found}
    assert all(np.isfinite(section["start"]) for section in found)


def test_order_of_kinds():
    likely = {kind: np.log(np.where(np.array(sections.KINDS) == kind, 0.6, 0.08)) for kind in sections.KINDS}
    choose = lambda *kinds: sections.choose_kinds(np.array([likely[kind] for kind in kinds]))  # noqa: E731
    assert choose("intro", "verse", "chorus", "outro") == ["intro", "verse", "chorus", "outro"]
    assert "intro" not in choose("verse", "verse", "intro", "chorus")
    assert "outro" not in choose("verse", "outro", "chorus", "verse")
