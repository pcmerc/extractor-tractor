"""Tests for guitars.py, with two made-up guitars whose places are known."""

import numpy as np
import pytest

import guitars

RATE = 44100
SECONDS = 20
time = np.arange(SECONDS * RATE) / RATE


def pluck(pitches: list[float], every: float) -> np.ndarray:
    """Play the pitches (in Hz) over and over, a note every so many seconds."""
    since = time % every
    pitch = np.array(pitches)[(time // every).astype(int) % len(pitches)]
    return 0.1 * np.exp(-3 * since) * sum(np.sin(2 * np.pi * pitch * k * since) / k for k in range(1, 6))


LEAD = pluck([659.3, 784, 880, 987.8, 1174.7], 0.37)
RHYTHM = np.stack([pluck([110, 146.8], 0.5), np.roll(pluck([110.4, 147.3], 0.5), 700)])


def level(part: np.ndarray) -> float:
    return 10 * np.log10(np.mean(part**2) + 1e-20)


def test_parts_add_up():
    for length in (RATE * SECONDS, 100_001, guitars.HOP * guitars.BLOCK, 5):
        song = (RHYTHM + LEAD)[:, :length].astype(np.float32)
        middle, sides = guitars.split_guitar(song)
        assert middle.shape == sides.shape == song.shape
        assert np.abs(middle + sides - song).max() < 1e-6
        assert np.array_equal(middle[0], middle[1])


def test_tells_the_middle_from_the_sides():
    middle, sides = guitars.split_guitar((RHYTHM + LEAD).astype(np.float32))
    assert level(middle - LEAD) < level(LEAD) - 10
    assert level(sides - RHYTHM) < level(RHYTHM) - 10
    assert guitars.is_wide(middle, sides, RATE)


@pytest.mark.parametrize(
    ("song", "wide"),
    [
        (np.stack([LEAD + RHYTHM[0]] * 2), False),
        (np.stack([LEAD, 0.8 * LEAD]), False),
        (RHYTHM, False),
        (np.zeros((2, RATE * SECONDS)), False),
        (RHYTHM + LEAD * (time > SECONDS - 11), True),
        (RHYTHM + LEAD * (time > SECONDS - 4), False),
    ],
    ids=["both in the middle", "one guitar slightly to the left", "nothing in the middle", "silence", "a solo", "a few notes"],
)
def test_says_whether_it_is_worth_it(song, wide):
    assert guitars.is_wide(*guitars.split_guitar(song.astype(np.float32)), RATE) is wide


def test_silence_stays_silent():
    middle, sides = guitars.split_guitar(np.zeros((2, RATE), dtype=np.float32))
    assert not middle.any() and not sides.any()
