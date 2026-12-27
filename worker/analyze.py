"""Work out what a player wants to know about a song: beats, chords and key.

Everything here takes plain samples and returns numbers. It needs only NumPy.
"""

from __future__ import annotations

from typing import NamedTuple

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


# --------------------------------------------------------------------------
# Chords and key

LOWEST, HIGHEST = 28, 88  # MIDI notes looked for: E1 to E6
# How much the notes of a recording have to agree about its tuning, from 0 to 1.
IN_TUNE = 0.25
STEPS = 3  # spectrum lines per semitone
# The notes of each kind of chord, counted from its root, and how much better
# than a plain chord it has to fit. Singers and solos add notes of their own, so
# without that there would be a seventh in every other chord.
KINDS = {
    "maj": ((0, 4, 7), 0.0),
    "min": ((0, 3, 7), 0.0),
    "7": ((0, 4, 7, 10), 0.06),
    "min7": ((0, 3, 7, 10), 0.06),
    "maj7": ((0, 4, 7, 11), 0.1),
}
# How much the fit counts, and how likely a chord goes on. Chosen, like the other
# weights, with 180 recordings of guitarists from GuitarSet (Xi et al., 2018).
SHARPNESS, STAY = 12.5, 0.95
# How well each note fits a major and a minor key on C (Albrecht and Shanahan, 2013).
MAJOR = np.array([0.238, 0.006, 0.111, 0.006, 0.137, 0.094, 0.016, 0.214, 0.009, 0.080, 0.008, 0.081])
MINOR = np.array([0.220, 0.006, 0.104, 0.123, 0.019, 0.103, 0.012, 0.214, 0.062, 0.022, 0.061, 0.052])


def note_strengths(audio: np.ndarray, rate: int) -> tuple[np.ndarray, float, tuple[float, float]]:
    """Measure how strongly each note from LOWEST to HIGHEST sounds over time.

    Returns one row per moment, how many there are per second, and the tuning. The strings
    and pipes of real instruments sound at many frequencies at once, so the
    spectrum is explained as a sum of whole notes with their overtones. Otherwise
    a single C would look like a C major chord.
    """
    window, hop = 16384, 4096
    padded = np.pad(audio, (window // 2, window // 2))
    frames = 1 + (len(padded) - window) // hop
    hann = np.hanning(window).astype(np.float32)
    top = HIGHEST + 24
    lines = np.arange((top - LOWEST) * STEPS + 2 * STEPS) / STEPS + LOWEST - 1  # as MIDI notes
    frequencies = np.fft.rfftfreq(window, 1 / rate)
    limit = int(np.searchsorted(frequencies, 440 * 2 ** ((top + 2 - 69) / 12)))

    magnitudes = np.empty((frames, limit), dtype=np.float32)
    for start in range(0, frames, 256):
        stop = min(start + 256, frames)
        index = np.arange(window)[None, :] + hop * np.arange(start, stop)[:, None]
        magnitudes[start:stop] = np.abs(np.fft.rfft(padded[index] * hann, axis=1))[:, :limit]

    tuned = tuning(magnitudes, frequencies[:limit])
    lines = lines + tuned[0]
    wanted = 440 * 2 ** ((lines - 69) / 12)
    position = wanted / frequencies[1]
    left = position.astype(int)
    part = (position - left).astype(np.float32)
    spectrum = magnitudes[:, left] * (1 - part) + magnitudes[:, left + 1] * part

    # Even out loud and quiet registers: keep what stands out from its surroundings.
    reach = 6 * STEPS + 1
    near = np.subtract.outer(np.arange(len(lines)), np.arange(len(lines))) / reach
    around = (0.5 + 0.5 * np.cos(np.pi * np.clip(near, -1, 1))).astype(np.float32)
    around /= around.sum(axis=0)
    mean = spectrum @ around
    spread = np.sqrt(np.maximum(spectrum**2 @ around - mean**2, 0)) + 1e-6 + 1e-3 * spectrum.max(initial=0)
    spectrum = np.maximum(spectrum - mean, 0) / spread**0.7

    # What a note looks like: overtones that get weaker, each a little blurred.
    notes = np.arange(LOWEST, HIGHEST + 1)
    shapes = np.zeros((len(notes), len(lines)), dtype=np.float32)
    offsets = np.arange(len(lines)) / STEPS + LOWEST - 1
    for row, note in enumerate(notes):
        for overtone in range(1, 21):
            distance = offsets - (note + 12 * np.log2(overtone))
            shapes[row] += 0.7 ** (overtone - 1) * np.maximum(1 - np.abs(distance) * STEPS / 2, 0)
    shapes /= np.linalg.norm(shapes, axis=1, keepdims=True)

    # Find the strengths that add up to the spectrum best, none below zero
    # (Lee and Seung's multiplicative updates).
    target = spectrum @ shapes.T
    overlap = shapes @ shapes.T
    strengths = target.copy()
    for _ in range(60):
        strengths *= target / (strengths @ overlap + 1e-6)
    return strengths, rate / hop, tuned


def tuning(magnitudes: np.ndarray, frequencies: np.ndarray) -> tuple[float, float]:
    """Return how far the recording is from concert pitch, in semitones, and how
    much its notes agree about that, from 0 to 1."""
    total = magnitudes.sum(axis=0)
    inner = total[1:-1]
    peaks = 1 + np.flatnonzero((inner > total[:-2]) & (inner > total[2:]) & (frequencies[1:-1] > 100))
    if len(peaks) == 0:
        return 0.0, 0.0
    # The true top lies between the measured frequencies: fit a parabola.
    a, b, c = np.log(total[peaks - 1] + 1e-9), np.log(total[peaks] + 1e-9), np.log(total[peaks + 1] + 1e-9)
    exact = (peaks + 0.5 * (a - c) / (a - 2 * b + c - 1e-12)) * frequencies[1]
    angle = 2j * np.pi * (69 + 12 * np.log2(exact / 440))
    mean = np.sum(total[peaks] * np.exp(angle)) / np.sum(total[peaks])
    return float(np.angle(mean) / (2 * np.pi)), float(np.abs(mean))


def fold(strengths: np.ndarray, weights: np.ndarray) -> np.ndarray:
    """Add up all octaves of each note. Column 0 is C."""
    folded = np.zeros((len(strengths), 12))
    for column, note in enumerate(range(LOWEST, HIGHEST + 1)):
        folded[:, note % 12] += strengths[:, column] * weights[column]
    return folded


def even_rows(rows: np.ndarray) -> np.ndarray:
    """Make quiet and loud moments, and quiet and loud notes, count more alike."""
    rows = np.sqrt(rows)
    return rows / (np.linalg.norm(rows, axis=1, keepdims=True) + 1e-9)


def find_key(notes: np.ndarray) -> int:
    """Return the key that fits how much each note is heard: 0 to 11 for C major
    to B major, 12 to 23 for C minor to B minor."""
    profiles = [np.roll(profile, root) for profile in (MAJOR, MINOR) for root in range(12)]
    return int(np.argmax([np.corrcoef(profile, notes)[0, 1] for profile in profiles]))


class Notes(NamedTuple):
    """How strongly each of the twelve notes sounds over time."""

    upper: np.ndarray  # in the middle and high registers
    lower: np.ndarray  # in the low one
    fps: float  # rows per second
    tuning: int | None  # cents from concert pitch, if the notes agree about it


def find_notes(harmony: np.ndarray, bass: np.ndarray | None, rate: int) -> Notes | None:
    """Return the notes in mono audio, or None if there is next to nothing to hear.

    `harmony` is everything but drums and voices. `bass` is the bass alone, if
    there is one: its notes tell C major seven from E minor.
    """
    if len(harmony) / rate < 4 or float(np.abs(harmony).max(initial=0)) < 1e-3:
        return None
    strengths, fps, (tuned, agreement) = note_strengths(harmony, rate)
    low = strengths if bass is None else note_strengths(bass, rate)[0]
    notes = np.arange(LOWEST, HIGHEST + 1)
    upper = fold(strengths, np.clip((notes - 45) / 12, 0, 1) * np.clip((HIGHEST - notes) / 12, 0, 1))
    lower = fold(low, np.clip((57 - notes) / 12, 0, 1))
    return Notes(upper, lower, fps, round(100 * tuned) if agreement > IN_TUNE else None)


def find_chords(harmony: np.ndarray, notes: Notes | None, rate: int, beats: list[float]) -> tuple[dict | None, list[dict]]:
    """Return the key and the chords of a song.

    `harmony` is the same audio that `notes` was found in, with find_notes. Chords
    change on the beat or half-way between two.

    The key is {"root", "minor"} and each chord {"start", "root", "kind"}, where
    root 0 is C and kind is one of KINDS or "none". Where nothing is played there
    is no chord.
    """
    if notes is None:
        return None, []
    upper, lower, fps, _ = notes
    seconds = len(harmony) / rate

    # One row per half beat, or per quarter of a second.
    if len(beats) > 3:
        steps = np.array(beats)
        steps = np.sort(np.concatenate([steps, (steps[1:] + steps[:-1]) / 2]))
    else:
        steps = np.arange(0, seconds, 0.25)
    steps = np.concatenate([[0.0], steps[(steps > 0.1) & (steps < seconds - 0.1)]])
    first = np.minimum(np.round(steps * fps).astype(int), len(upper) - 1)
    last = np.maximum(np.append(first[1:], len(upper)), first + 1)
    upper = even_rows(np.array([upper[a:b].mean(axis=0) for a, b in zip(first, last)]))
    lower = even_rows(np.array([lower[a:b].mean(axis=0) for a, b in zip(first, last)]))
    ends = np.append(steps[1:], seconds)
    loudness = np.array([np.sqrt(np.mean(harmony[int(a * rate) : int(b * rate)] ** 2)) for a, b in zip(steps, ends)])
    silent = loudness < max(0.01 * np.percentile(loudness, 95), 1e-4)
    if silent.all():
        return None, []

    key = find_key((upper + 0.7 * lower)[~silent].mean(axis=0))
    scale = np.roll((MAJOR, MINOR)[key // 12], key % 12)

    # How well every chord fits every row: its notes, its root in the bass, and
    # a little whether it belongs to the key.
    chords = [(root, kind) for kind in KINDS for root in range(12)]
    fit = np.empty((len(steps), len(chords)))
    for column, (root, kind) in enumerate(chords):
        intervals, handicap = KINDS[kind]
        members = [(root + interval) % 12 for interval in intervals]
        fit[:, column] = upper[:, members].sum(axis=1) / np.sqrt(len(members)) + 0.4 * lower[:, root] - handicap
        fit[:, column] += 0.1 * scale[members].mean() / scale.max()

    path = steady_path(SHARPNESS * fit, STAY)
    result: list[dict] = []
    for start, choice, quiet in zip(steps, path, silent):
        root, kind = (0, "none") if quiet else chords[choice]
        if not result or (result[-1]["root"], result[-1]["kind"]) != (root, kind):
            result.append({"start": round(float(start), 3), "root": root, "kind": kind})
    return {"root": key % 12, "minor": key >= 12}, result


def steady_path(score: np.ndarray, stay: float) -> list[int]:
    """Choose one column per row with the highest total, when changing columns
    costs something (the Viterbi algorithm). `stay` is how likely it is that the
    next row has the same column."""
    columns = score.shape[1]
    change = np.log((1 - stay) / (columns - 1)) - np.log(stay)
    best = score[0]
    before = np.empty(score.shape, dtype=int)
    for row in range(1, len(score)):
        leader = int(np.argmax(best))
        moved = best[leader] + change
        before[row] = np.where(best >= moved, np.arange(columns), leader)
        best = np.maximum(best, moved) + score[row]
    path = [int(np.argmax(best))]
    for row in range(len(score) - 1, 0, -1):
        path.append(int(before[row, path[-1]]))
    return path[::-1]
