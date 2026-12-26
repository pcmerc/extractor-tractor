"""Guess the sections of a song: where the verses and choruses are.

Everything here takes plain samples and returns numbers. It needs only NumPy.
Having the voice by itself helps a lot: a chorus is where the words come back,
and a verse is where the same tune has new words.
"""

from __future__ import annotations

from collections.abc import Iterable

import numpy as np

from analyze import even_rows

KINDS = ("intro", "verse", "chorus", "bridge", "instrumental", "outro")

# How much each kind of change says that a new section starts, compared over some
# beats before and after. These numbers and the ones below were chosen with songs
# from SongFormBench (Hao et al., 2025), whose sections were marked by experts.
CHANGES = {
    ("loudness", 8): 1.0,
    ("loudness", 16): 0.6,
    ("notes", 8): 0.3,
    ("notes", 16): 0.3,
    ("colour", 8): 0.3,
    ("words again", 4): 0.5,
    ("notes again", 8): 0.3,
}
# What a section costs, so that there are not too many: any, one whose length is
# not a multiple of 16, 8 or 4 beats, one that is not about as long as usual, and
# one that starts on another beat of the bar than the others.
COST, NOT_16, NOT_8, NOT_4, UNUSUAL, USUAL, OFF_BAR = 1.0, 0.3, 0.6, 1.2, 0.5, 17.0, 0.4
SHORTEST = 4.0  # seconds
LONGEST = 160  # beats

# How much each property of a section speaks for each of KINDS.
PROPERTIES = ("always", "words come back", "sung", "loud voice", "gets louder", "middle", "far from middle", "late")
WEIGHTS = np.array([
    [-0.17, 0.93, 0.60, -0.66, 0.33, -1.03],  # always
    [-0.00, -0.81, 1.60, -0.83, 0.02, 0.03],  # words come back
    [-0.41, 0.98, 0.43, -0.01, -0.41, -0.58],  # sung
    [-0.52, 0.90, 0.02, 0.47, -0.53, -0.35],  # loud voice
    [0.26, 0.24, -0.33, 0.29, 0.07, -0.52],  # gets louder
    [-1.14, -0.65, 0.63, 0.06, 0.58, 0.51],  # middle
    [1.34, 0.18, -0.67, -0.48, -1.02, 0.66],  # far from middle
    [-0.67, -0.98, -0.17, 0.84, 0.20, 0.78],  # late
])  # fmt: skip

FEWEST, MOST = 48, 4000  # beats of a song that has sections


def find_sections(stems: Iterable[tuple[str, np.ndarray]], notes: tuple[np.ndarray, np.ndarray, float] | None, rate: int, beats: list[float]) -> list[dict]:
    """Return the sections of a song, each {"start", "kind"}, or none for a very
    short or long one. They cover the whole song.

    `stems` yields names and mono audio, `notes` comes from analyze.find_notes.
    The kind is one of KINDS, or "part" if nobody sings.
    """
    power, words, mix = [], None, None
    steps = np.array(beats)
    for name, audio in stems:
        seconds = len(audio) / rate
        if mix is None:
            if len(steps) < 4:
                steps = np.arange(0, seconds, 0.5)
            if not FEWEST <= len(steps) <= MOST:
                return []
            mix = np.zeros_like(audio)
        mix += audio
        power.append(loudness(audio, rate, steps))
        if name == "vocals":
            power.insert(0, power.pop())
            quarters = np.concatenate([np.linspace(a, b, 4, endpoint=False) for a, b in zip(steps, np.append(steps[1:], seconds))])
            words = per_step(*band_levels(audio, rate, 2048, 1024, np.geomspace(150, 8000, 25)), quarters)
    if mix is None or words is None or float(np.abs(mix).max(initial=0)) < 1e-3:
        return []
    colour = per_step(*band_levels(mix, rate, 4096, 2048, np.geomspace(22, 16000, 33)), steps)
    # Loudness in dB against the loud moments of the song. The voice comes first.
    powers = np.array(power).T
    top = np.percentile(loudness(mix, rate, steps), 95) + 1e-12
    levels = np.clip(10 * np.log10(powers / top + 1e-9), -40, 0)

    singing = spell(words)
    if notes is None:
        pitches = np.zeros((len(steps), 1))
    else:
        upper, lower, fps = notes
        pitches = np.concatenate([centred(even_rows(per_step(row, fps, steps))) for row in (upper, lower)], axis=1)
    colour = centred(np.log(colour + 1e-6 * colour.max()))
    colour /= (colour.std(axis=0) + 1e-6) * np.sqrt(colour.shape[1])
    signals = {
        "loudness": centred(np.maximum(levels, -36) / 12),
        "notes": pitches,
        "colour": colour,
        "words again": by_distance(repeats(singing, 4, 8)),
        "notes again": by_distance(repeats(unit_rows(pitches), 1, 8)),
    }
    change = sum(weight * evened(changes(signals[name], reach)) for (name, reach), weight in CHANGES.items())
    cuts = cut(change, float(np.median(np.diff(steps))))

    whole = np.clip(10 * np.log10(loudness(mix, rate, steps) / top + 1e-9), -40, 0)
    sung = levels[:, 0] > -18
    if sung.mean() < 0.1:
        kinds = ["part"] * (len(cuts) - 1)
    else:
        kinds = choose_kinds(describe(cuts, repeats(singing, 4, 16), levels[:, 0], whole, sung) @ WEIGHTS)
    if len(kinds) < 2:
        return []
    starts = [0.0, *(round(float(steps[i]), 3) for i in cuts[1:-1])]
    return [{"start": start, "kind": kind} for start, kind in zip(starts, kinds)]


# --------------------------------------------------------------------------
# What is heard at each beat


def loudness(audio: np.ndarray, rate: int, steps: np.ndarray) -> np.ndarray:
    """Return the mean power from each step to the next."""
    first = np.minimum(np.round(steps * rate).astype(int), len(audio) - 1)
    return np.add.reduceat(audio * audio, first).astype(float) / np.diff(np.append(first, len(audio)))


def band_levels(audio: np.ndarray, rate: int, window: int, hop: int, frequencies: np.ndarray) -> tuple[np.ndarray, float]:
    """Return the power between each two frequencies over time, and how many
    moments there are per second."""
    padded = np.pad(audio, (0, max(0, window - len(audio))))
    frames = 1 + (len(padded) - window) // hop
    hann = np.hanning(window).astype(np.float32)
    edges = np.unique(np.minimum(np.round(frequencies / rate * window).astype(int), window // 2))
    levels = np.empty((frames, len(edges) - 1), dtype=np.float32)
    for start in range(0, frames, 1024):
        stop = min(start + 1024, frames)
        index = np.arange(window)[None, :] + hop * np.arange(start, stop)[:, None]
        spectrum = np.abs(np.fft.rfft(padded[index] * hann, axis=1))[:, : edges[-1]] ** 2
        levels[start:stop] = np.add.reduceat(spectrum, edges[:-1], axis=1)
    return levels, rate / hop


def per_step(rows: np.ndarray, fps: float, steps: np.ndarray) -> np.ndarray:
    """Average rows, of which there are `fps` per second, from each step to the next."""
    first = np.minimum(np.round(steps * fps).astype(int), len(rows) - 1)
    last = np.maximum(np.append(first[1:], len(rows)), first + 1)
    return np.array([rows[a:b].mean(axis=0) for a, b in zip(first, last)])


def centred(rows: np.ndarray) -> np.ndarray:
    return rows - rows.mean(axis=0)


def unit_rows(rows: np.ndarray) -> np.ndarray:
    return rows / (np.linalg.norm(rows, axis=1, keepdims=True) + 1e-9)


def spell(words: np.ndarray) -> np.ndarray:
    """Turn the spectrum of the voice into something that is alike for the same
    words, by how it moves, and not just for the same singer."""
    total = words.sum(axis=1)
    top = np.percentile(total, 95) + 1e-12
    present = np.clip((10 * np.log10(total / top + 1e-9) + 30) / 15, 0, 1)
    shape = np.log(words + 1e-5 * top)
    shape -= shape.mean(axis=1, keepdims=True)
    shape = unit_rows(shape - np.average(shape, axis=0, weights=present + 1e-6))
    around = np.array([np.convolve(column, np.ones(9) / 9, mode="same") for column in shape.T]).T
    return unit_rows(shape - around) * present[:, None]


def repeats(rows: np.ndarray, per_beat: int, span: int) -> np.ndarray:
    """Compare a song to itself. Entry (i, j) says how well the `span` beats around
    beat i match those around beat j: 1 if they are the same, about 0 if not."""
    beats = len(rows) // per_beat
    match = np.zeros((beats, beats), dtype=np.float32)
    reach = span * per_beat // 2
    for distance in range(8, beats - 4):
        alike = np.sum(rows[: -distance * per_beat] * rows[distance * per_beat :], axis=1)
        total = np.concatenate([[0.0], np.cumsum(alike)])
        centre = np.arange(0, len(alike), per_beat)
        mean = (total[np.minimum(centre + reach, len(alike))] - total[np.maximum(centre - reach, 0)]) / (2 * reach)
        i = np.arange(len(mean))
        match[i, i + distance] = match[i + distance, i] = mean
    return match


# --------------------------------------------------------------------------
# Where sections start


def by_distance(match: np.ndarray) -> np.ndarray:
    """Turn (i, j) into (i, j - i). A row then stays the same for as long as a
    passage is repeated."""
    return np.array([np.roll(row, -i) for i, row in enumerate(np.clip(match - 0.25, 0, 1))])


def changes(rows: np.ndarray, reach: int) -> np.ndarray:
    """Say how different the `reach` beats before each beat are from those after."""
    padded = np.pad(rows, ((reach, reach), (0, 0)), mode="edge")
    weights = np.hanning(2 * reach + 1)[:reach] + 0.1  # the closest beats count most
    weights /= weights.sum()
    difference = np.zeros_like(rows, dtype=np.float64)
    for i, weight in enumerate(weights):
        difference += weight * (padded[i : i + len(rows)] - padded[2 * reach - 1 - i : 2 * reach - 1 - i + len(rows)])
    return np.sum(difference**2, axis=1)


def evened(values: np.ndarray) -> np.ndarray:
    """Make the big changes of every song about 1."""
    return values / (np.percentile(values, 95) + 0.05 * values.max() + 1e-9)


def cut(change: np.ndarray, period: float) -> list[int]:
    """Choose the beats where sections start: where much changes, at distances
    that are usual. Returns them with 0 and the number of beats around them."""
    beats = len(change)
    lengths = np.arange(1, LONGEST + 1)
    cost = np.select([lengths % 16 == 0, lengths % 8 == 0, lengths % 4 == 0], [0, NOT_16, NOT_8], NOT_4)
    cost = cost + UNUSUAL * np.log(lengths * period / USUAL) ** 2 + 5 * (lengths * period < SHORTEST)

    found: tuple[float, list[int]] = (-np.inf, [])
    for one in range(4):  # nobody says which beat is the first of the bar
        gain = np.append(change - COST - OFF_BAR * (np.arange(beats) % 4 != one), 0)
        best = np.full(beats + 1, -np.inf)
        best[0] = 0
        before = np.zeros(beats + 1, dtype=int)
        for i in range(1, beats + 1):
            reach = min(i, LONGEST)
            # The first and the last one may have any length.
            costs = np.zeros(reach) if i == beats else cost[:reach]
            options = best[i - reach : i][::-1] - costs
            if reach == i:
                options[-1] = 0
            choice = int(np.argmax(options))
            best[i], before[i] = options[choice] + gain[i], i - 1 - choice
        if best[beats] > found[0]:
            cuts = [beats]
            while cuts[-1] > 0:
                cuts.append(int(before[cuts[-1]]))
            found = float(best[beats]), cuts[::-1]
    return found[1]


# --------------------------------------------------------------------------
# What they are


def describe(cuts: list[int], again: np.ndarray, voice: np.ndarray, whole: np.ndarray, sung: np.ndarray) -> np.ndarray:
    """Return one row of PROPERTIES for each section."""
    first, last = np.array(cuts[:-1]), np.array(cuts[1:])
    lengths = last - first

    def mean(values: np.ndarray) -> np.ndarray:
        return np.array([values[a:b].mean() for a, b in zip(first, last)])

    def relative(values: np.ndarray) -> np.ndarray:
        values = mean(values)
        return values - np.average(values, weights=lengths)

    middle = (first + last) / 2 / cuts[-1]
    return np.column_stack([
        np.ones(len(first)),
        5 * relative(np.sort(again, axis=1)[:, -3:].mean(axis=1)),
        mean(sung),
        relative(voice) / 6,
        np.append(np.diff(mean(whole)), 0) / 4,
        middle,
        4 * (middle - 0.5) ** 2,
        middle > 0.6,
    ]).astype(float)  # fmt: skip


def choose_kinds(score: np.ndarray) -> list[str]:
    """Choose the most likely kind for each section, but no intro after anything
    else and nothing else after an outro."""
    score = score - np.logaddexp.reduce(score, axis=1, keepdims=True)
    intro, outro = KINDS.index("intro"), KINDS.index("outro")
    follows = np.zeros((len(KINDS), len(KINDS)))
    follows[:, intro] = follows[outro, :] = -np.inf
    follows[intro, intro] = follows[outro, outro] = 0
    best, before = score[0], []
    for row in score[1:]:
        options = best[:, None] + follows
        before.append(options.argmax(axis=0))
        best = options.max(axis=0) + row
    path = [int(np.argmax(best))]
    for choice in reversed(before):
        path.append(int(choice[path[-1]]))
    return [KINDS[i] for i in reversed(path)]
