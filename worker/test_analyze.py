"""Tests for analyze.py, with sounds whose beats are known."""

import numpy as np
import pytest

import analyze

RATE = 44100


def clicks(times, seconds: float, noise: float = 0.002) -> np.ndarray:
    rng = np.random.default_rng(1)
    audio = rng.normal(0, noise, int(seconds * RATE)).astype(np.float32) if noise else np.zeros(int(seconds * RATE), np.float32)
    hit = (rng.normal(0, 0.5, RATE // 20) * np.exp(-np.linspace(0, 8, RATE // 20))).astype(np.float32)
    for time in times:
        part = audio[int(time * RATE) :][: len(hit)]
        part += hit[: len(part)]
    return audio


def distances(found, beats) -> np.ndarray:
    """How far each true beat is from the nearest one that was found."""
    return np.abs(np.subtract.outer(np.array(beats), np.array(found))).min(axis=1)


@pytest.mark.parametrize("bpm,first", [(72, 0.3), (96.5, 0.1), (120, 0.0), (128, 0.21), (174, 0.05)])
def test_steady_beats(bpm, first):
    beats = np.arange(first, 60, 60 / bpm)
    tempo, found = analyze.find_beats(clicks(beats, 60), RATE)
    assert min(abs(tempo - bpm * factor) for factor in (0.5, 1, 2)) < 0.3
    # At half the tempo, every other beat is enough.
    assert distances(beats, [beat for beat in found if beat < 59]).max() < 0.03
    assert abs(len(found) - 60 * tempo / 60) <= 2


def test_beats_follow_a_band_that_speeds_up():
    beats = np.cumsum(60 / np.linspace(100, 112, 100))
    _, found = analyze.find_beats(clicks(beats, beats[-1] + 1), RATE)
    assert np.mean(distances(found, beats) < 0.05) > 0.95


def test_beats_go_on_while_nobody_plays():
    beats = np.arange(4, 56, 0.5)
    played = beats[(beats < 25) | (beats > 33)]
    _, found = analyze.find_beats(clicks(played, 60), RATE)
    assert distances(found, np.arange(0.5, 59.5, 0.5)).max() < 0.05
    assert np.diff(found).min() > 0.4 and found[0] >= 0 and found[-1] < 60


def test_no_beats_in_silence_or_short_audio():
    assert analyze.find_beats(np.zeros(RATE * 30, np.float32), RATE) is None
    assert analyze.find_beats(clicks(np.arange(0, 2, 0.5), 2), RATE) is None


def band(chords, seconds_each: float, detune: float = 0.0) -> tuple[np.ndarray, np.ndarray]:
    """Play chords, given as (root, intervals), with overtones. Returns the
    whole band and the bass alone."""
    time = np.arange(int(seconds_each * RATE)) / RATE

    def note(midi: float) -> np.ndarray:
        pitch = 440 * 2 ** ((midi + detune - 69) / 12)
        return sum(np.sin(2 * np.pi * pitch * k * time) / k for k in range(1, 9)) * np.exp(-1.5 * time) * 0.1

    bass = np.concatenate([note(36 + root) for root, _ in chords])
    rest = np.concatenate([sum(note(60 + (root + interval) % 12) for interval in intervals) for root, intervals in chords])
    return (bass + rest).astype(np.float32), bass.astype(np.float32)


def chords_of(audio, bass, beats):
    return analyze.find_chords(audio, analyze.find_notes(audio, bass, RATE), RATE, beats)


MAJ, MIN, SEVEN, MIN7, MAJ7 = ((0, 4, 7), (0, 3, 7), (0, 4, 7, 10), (0, 3, 7, 10), (0, 4, 7, 11))


@pytest.mark.parametrize("detune", [0, 0.3, -0.4])
def test_chords_and_key(detune):
    # A minor: Am, F, C, G, and then E7 back to Am.
    played = [(9, MIN), (5, MAJ), (0, MAJ), (7, MAJ), (9, MIN), (5, MAJ), (4, SEVEN), (9, MIN)]
    audio, bass = band(played, 2, detune)
    key, chords = chords_of(audio, bass, list(np.arange(0, 16, 0.5)))
    assert key == {"root": 9, "minor": True}
    assert [(c["root"], c["kind"]) for c in chords] == [(9, "min"), (5, "maj"), (0, "maj"), (7, "maj"), (9, "min"), (5, "maj"), (4, "7"), (9, "min")]
    assert np.abs(np.array([c["start"] for c in chords]) - np.arange(0, 16, 2)).max() < 0.3


@pytest.mark.parametrize("detune", [0, 0.2, -0.35])
def test_tuning(detune):
    audio, bass = band([(9, MIN), (5, MAJ), (0, MAJ), (7, MAJ)], 2, detune)
    # Some overtones are naturally flat, which pulls the result down a little.
    assert abs(analyze.find_notes(audio, bass, RATE).tuning - 100 * detune) <= 3


def test_no_tuning_when_the_notes_disagree():
    noise = np.random.default_rng(1).normal(0, 0.1, RATE * 10).astype(np.float32)
    assert analyze.find_notes(noise, None, RATE).tuning is None
    # Notes between the keys of a piano, such as those of an out-of-tune one.
    audio = sum(band([(0, MAJ)], 8, detune)[0] for detune in (0, 0.25, 0.5, 0.75))
    assert analyze.find_notes(audio, None, RATE).tuning is None


def test_sevenths_and_no_beats():
    audio, _ = band([(2, MIN7), (7, SEVEN), (0, MAJ7), (0, MAJ7)], 2)
    key, chords = chords_of(audio, None, [])
    assert [(c["root"], c["kind"]) for c in chords] == [(2, "min7"), (7, "7"), (0, "maj7")]
    assert key == {"root": 0, "minor": False}


def test_no_chords_where_nothing_is_played():
    audio, bass = band([(0, MAJ), (7, MAJ), (0, MAJ), (7, MAJ)], 2)
    audio[4 * RATE : 6 * RATE] = 0
    _, chords = chords_of(audio, bass, list(np.arange(0, 8, 0.5)))
    assert [c["kind"] for c in chords] == ["maj", "maj", "none", "maj"]
    assert chords_of(np.zeros(RATE * 10, np.float32), None, []) == (None, [])
    assert chords_of(audio[: 2 * RATE], None, []) == (None, [])


def test_song_that_is_nearly_all_silence():
    song = np.zeros(RATE * 60, np.float32)
    song[30 * RATE : 32 * RATE], _ = band([(0, MAJ)], 2)
    _, chords = chords_of(song, None, [])
    assert [(c["start"], c["root"], c["kind"]) for c in chords] == [(0.0, 0, "none"), (30.0, 0, "maj"), (32.0, 0, "none")]
