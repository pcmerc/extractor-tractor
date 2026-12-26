"""Split the guitar track of a song by where it sounds: in the middle or at the sides.

Many recordings have the lead guitar in the middle and rhythm guitars at the
sides. Telling them apart by that needs no AI model, only NumPy, but it works by
place alone: what is played from the same place stays together.
"""

from __future__ import annotations

import numpy as np

FRAME, HOP = 4096, 1024
BLOCK = 256  # frames that are worked on at once, which bounds the memory
# How strictly the middle is taken: 1 leaves more of it at the sides, 4 more of
# the sides in it. Chosen with recordings of two guitars at known places.
STRICT = 2
# The split is worth having if both parts have at least this share of the guitar's
# energy at the same time, for LONG_ENOUGH. A solo in the middle may be short.
SMALLEST = 0.05
WINDOW, LONG_ENOUGH = 5.0, 10.0  # seconds
# Where the guitar is this much quieter than usual, what is left is leakage.
QUIET = 0.05  # of the average energy


def split_guitar(stereo: np.ndarray) -> tuple[np.ndarray, np.ndarray]:
    """Return the middle and the sides, both stereo. They add up to the original.

    What both channels have in common, at each moment and pitch, is the middle.
    """
    length = stereo.shape[1]
    window = np.hanning(FRAME + 1)[:-1].astype(np.float32)
    padded = np.pad(stereo, ((0, 0), (FRAME, FRAME + HOP)))
    frames = (padded.shape[1] - FRAME) // HOP + 1
    out = np.zeros(padded.shape[1], dtype=np.float32)
    for first in range(0, frames, BLOCK):
        last = min(first + BLOCK, frames)
        # One more frame before and after, for the average over neighbours.
        wanted = np.arange(first - 1, last + 1).clip(0, frames - 1)
        left, right = (np.fft.rfft(channel[wanted[:, None] * HOP + np.arange(FRAME)] * window) for channel in padded)
        common = neighbours((left * right.conj()).real)
        total = neighbours(np.abs(left) ** 2 + np.abs(right) ** 2)
        share = np.clip(2 * common / (total + 1e-12), 0, 1) ** STRICT
        middle = np.fft.irfft(share * (left + right)[1:-1] / 2, FRAME) * window
        for i, frame in enumerate(middle.astype(np.float32)):
            start = (first + i) * HOP
            out[start : start + FRAME] += frame
    out = out[FRAME : FRAME + length] / 1.5  # what the overlapping windows add up to
    middle = np.stack([out, out])
    return middle, stereo - middle


def neighbours(values: np.ndarray) -> np.ndarray:
    """Average each value with those around it, leaving out the first and last row."""
    rows = values[:-2] + values[1:-1] + values[2:]
    rows = np.pad(rows, ((0, 0), (1, 1)), mode="edge")
    return (rows[:, :-2] + rows[:, 1:-1] + rows[:, 2:]) / 9


def is_wide(middle: np.ndarray, sides: np.ndarray, rate: int) -> bool:
    """Whether the split is worth having. See SMALLEST."""
    starts = np.arange(0, middle.shape[1], round(WINDOW * rate))
    energy = np.array([np.add.reduceat(np.sum(part**2, axis=0, dtype=np.float64), starts) for part in (middle, sides)])
    total = energy.sum(axis=0)
    both = (energy.min(axis=0) > SMALLEST * total) & (total > QUIET * total.mean())
    return bool(both.sum() * WINDOW >= min(LONG_ENOUGH, middle.shape[1] / rate))
