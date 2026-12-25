"""Work out what a player wants to know about a song: where its beats are.

Everything here takes plain samples and returns numbers. It needs only NumPy.
"""

from __future__ import annotations

import numpy as np

# --------------------------------------------------------------------------
# Beats


def onset_strength(audio: np.ndarray, rate: int) -> tuple[np.ndarray, float, float]:
    """Measure how much new sound starts at each moment.

    Returns the strengths, how many there are per second, and the time in
    seconds that belongs to the first one.
    """
    hop, window = 512, 2048
    frames = 1 + (len(audio) - window) // hop
    hann = np.hanning(window).astype(np.float32)
    bands = np.unique(np.geomspace(1, window // 2, 40).astype(int))
    levels = np.empty((frames, len(bands)), dtype=np.float32)
    for start in range(0, frames, 2048):
        stop = min(start + 2048, frames)
        index = np.arange(window)[None, :] + hop * np.arange(start, stop)[:, None]
        spectrum = np.abs(np.fft.rfft(audio[index] * hann, axis=1))
        levels[start:stop] = np.add.reduceat(spectrum, bands, axis=1)
    onset = np.maximum(np.diff(np.log1p(levels), axis=0), 0).mean(axis=1)
    fps = rate / hop

    # Remove slow loudness changes so that only the pulse remains.
    width = int(fps) | 1
    onset = np.maximum(onset - np.convolve(onset, np.ones(width) / width, mode="same"), 0)
    # np.diff compares frame n with n+1, and an onset is seen once it is well
    # inside the window, so the sound itself starts a little later than frame n.
    return onset, fps, (hop + window / 2) / rate


def estimate_tempo(onset: np.ndarray, fps: float) -> float | None:
    """Estimate the beats per minute, or return None when there is no clear pulse.

    Like every tempo estimator this can land on half or double the tempo a
    person would tap, so the player lets the user correct it.
    """
    # Autocorrelation shows which beat spacings repeat.
    size = 2 ** int(np.ceil(np.log2(2 * len(onset))))
    spectrum = np.fft.rfft(onset, size)
    correlation = np.fft.irfft(spectrum * np.conj(spectrum), size)[: len(onset)]
    correlation /= correlation[0]

    tempos = np.arange(50.0, 210.0, 0.1)
    lags = 60.0 * fps / tempos
    positions = np.arange(len(correlation))
    score = np.zeros_like(tempos)
    for multiple in (1, 2, 4):
        score += np.interp(lags * multiple, positions, correlation, right=0.0)
    # Prefer tempos near 120, about an octave wide, to settle half and double.
    score *= np.exp(-0.5 * (np.log2(tempos / 120.0) / 0.9) ** 2)
    best = int(np.argmax(score))
    return float(tempos[best]) if score[best] >= 0.15 else None


def track_beats(onset: np.ndarray, fps: float, tempo: float) -> np.ndarray:
    """Choose the frames that are beats: strong onsets at an even distance.

    This is the dynamic programming method of Ellis (2007). It follows a band
    that speeds up or slows down, and keeps counting where nobody plays.
    """
    period = 60.0 * fps / tempo
    reach = np.arange(-round(2 * period), -round(period / 2) + 1)
    penalty = -100.0 * np.log(-reach / period) ** 2
    spread = np.arange(-round(period), round(period) + 1)
    bump = np.exp(-0.5 * (spread * 32.0 / period) ** 2)
    local = np.convolve(onset / (onset.std() + 1e-9), bump, mode="same")

    # total[i] is the best score of any series of beats that ends at frame i.
    # The padding stands for "nothing before".
    pad = -int(reach[0])
    total = np.zeros(pad + len(local))
    before = np.full(len(local), -1)
    for i in range(len(local)):
        options = penalty + total[pad + i + reach]
        choice = int(np.argmax(options))
        total[pad + i] = local[i] + max(options[choice], 0.0)
        if options[choice] > 0:
            before[i] = i + reach[choice]

    last = len(local) - 1 - int(np.argmax(total[: -round(period) - 1 : -1]))
    beats = [last]
    while before[beats[-1]] >= 0:
        beats.append(int(before[beats[-1]]))
    return np.array(beats[::-1])


def even_out(beats: np.ndarray, reach: int = 6) -> np.ndarray:
    """Take out jitter by fitting a line through each beat and its neighbours."""
    smooth = np.empty(len(beats))
    for i in range(len(beats)):
        low, high = max(0, i - reach), min(len(beats), i + reach + 1)
        slope, middle = np.polyfit(np.arange(low, high) - i, beats[low:high], 1)
        smooth[i] = middle
    return smooth


def find_beats(audio: np.ndarray, rate: int) -> tuple[float, list[float]] | None:
    """Return (beats per minute, times of all beats in seconds) for mono audio.

    Works best on the drum stem. The beats cover the whole song, also where it
    is silent. Returns None when there is no clear pulse.
    """
    duration = len(audio) / rate
    if duration < 4:
        return None
    onset, fps, delay = onset_strength(audio, rate)
    if onset.max() < 1e-3:
        return None
    tempo = estimate_tempo(onset, fps)
    if tempo is None:
        return None
    beats = track_beats(onset, fps, tempo)
    if len(beats) < 4:
        return None
    beats = even_out(beats) / fps + delay

    # Go on in both directions to the start and the end of the recording.
    first, last = np.diff(beats[:9]).mean(), np.diff(beats[-9:]).mean()
    earlier = np.arange(beats[0] - first, 0, -first)[::-1]
    later = np.arange(beats[-1] + last, duration, last)
    beats = np.concatenate([earlier, beats, later])
    beats = beats[(beats >= 0) & (beats < duration)]
    return round(60.0 / float(np.median(np.diff(beats))), 1), [round(float(beat), 3) for beat in beats]
