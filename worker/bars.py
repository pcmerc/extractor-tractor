"""Find where the bars of a song begin.

Beats are found by listening for what repeats (see analyze.py). Which of them is
the first of a bar is a question of style as much as of loudness: the snare is on 2
and 4, unless it isn't. So this asks a neural network that was trained on thousands of
songs in which people had marked the bars: "Beat This!" by Francesco Foscarin, Jan
Schlüter and Gerhard Widmer (https://github.com/CPJKU/beat_this). It says for every
fiftieth of a second how likely a bar begins there. The rest is to find the bars that
fit that best and begin on a beat.

What is here runs the network and can't train it. Its parts have the names that they
have in the file with the weights. The design and the weights are used under this licence:

  MIT License

  Copyright (c) 2024 Institute of Computational Perception, JKU Linz, Austria

  Permission is hereby granted, free of charge, to any person obtaining a copy
  of this software and associated documentation files (the "Software"), to deal
  in the Software without restriction, including without limitation the rights
  to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
  copies of the Software, and to permit persons to whom the Software is
  furnished to do so, subject to the following conditions:

  The above copyright notice and this permission notice shall be included in all
  copies or substantial portions of the Software.

  THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
  IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
  FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
  AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
  LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
  OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
  SOFTWARE.
"""

from __future__ import annotations

from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from typing import Any

import numpy as np

# How the network wants to hear a song: the loudness in 128 bands, 50 times a second,
# from windows of 46 ms. It was made for 22050 samples a second. At twice that rate, windows
# with twice the samples give the same.
FRAMES = 50
BANDS = 128
LOWEST, HIGHEST = 30.0, 11000.0  # Hz
WINDOW = 1024 / 22050  # seconds
# It listens to 30 s at once, and is bad at the edges.
CHUNK = 30 * FRAMES
EDGE = 6
HEAD = 32  # numbers per attention head
# How many chunks to work on at once. Each takes about 200 MB.
AT_ONCE = 4

# Bars can have this many beats. How unlikely the others are compared to four beats, as a
# logarithm for each bar, and how unlikely it is that a bar has another number than the last.
# These and DOUBT were chosen with songs whose bars are known; anything near them does as well.
SIZES = {2: -0.8, 3: -0.2, 4: 0.0, 5: -1.5, 6: -0.7, 7: -1.5, 8: -1.0}
CHANGE = -10.0
# The network is never that sure, whatever it says.
DOUBT = 0.1
# How far from a beat, in frames, a bar may begin.
REACH = 3


def find_bars(mix: np.ndarray, rate: int, beats: list[float], weights: Path) -> tuple[list[float], dict[str, Any] | None]:
    """Say on which of the beats bars begin: how many beats most of them have, and the
    indexes of their first beats. The beats are returned too, because they may have to move."""
    if len(beats) < 8:
        return beats, None
    logits = listen(mix, rate, weights)
    beats = settle(logits, beats, len(mix) / rate)
    return beats, fit_bars(chances(logits, beats))


def settle(logits: np.ndarray, beats: list[float], seconds: float) -> list[float]:
    """Move the beats by half of one if bars clearly begin between them. In some songs, what
    is played between the beats is the loudest."""
    times = np.asarray(beats)
    halves = np.diff(times) / 2
    between = np.concatenate([[times[0] - halves[0]], times[:-1] + halves, [times[-1] + halves[-1]]])
    between = between[(between >= 0) & (between < seconds)]
    sure = np.flatnonzero(logits > 0)
    heard = [run[logits[run].argmax()] for run in np.split(sure, np.flatnonzero(np.diff(sure) > 1) + 1) if len(run)]

    def fitting(places: np.ndarray) -> int:
        return sum(np.abs(places * FRAMES - frame).min() <= REACH + 0.5 for frame in heard)

    off = fitting(between)
    return [round(float(time), 3) for time in between] if off >= 4 and off > 2 * fitting(times) else beats


def chances(logits: np.ndarray, beats: list[float]) -> np.ndarray:
    """How likely a bar begins on each of the beats."""
    frames = np.round(np.asarray(beats) * FRAMES).astype(int)
    around = np.clip(frames[:, None] + np.arange(-REACH, REACH + 1), 0, len(logits) - 1)
    return 1 / (1 + np.exp(-logits[around].max(1)))


def fit_bars(chance: np.ndarray) -> dict[str, Any] | None:
    """Find the bars that fit best. Songs may have single bars of another size, and may
    begin and end within a bar."""
    chance = np.clip(chance, DOUBT, 1 - DOUBT)
    first, other = np.log(chance), np.log(1 - chance)
    # Every place in every kind of bar is a state, and each beat leads to the next place,
    # or from the last place of a bar to the first of any.
    sizes = list(SIZES)
    offsets = np.cumsum([0, *sizes])
    firsts, lasts = offsets[:-1], offsets[1:] - 1
    gains = np.full((len(chance), offsets[-1]), 0.0) + other[:, None]
    gains[:, firsts] = first[:, None] + np.array(list(SIZES.values()))
    changes = np.where(np.eye(len(sizes), dtype=bool), 0.0, CHANGE)

    score = gains[0].copy()
    came_from = np.zeros((len(chance), len(sizes)), dtype=int)  # for the first places
    for i in range(1, len(chance)):
        ends = score[lasts][:, None] + changes
        came_from[i] = ends.argmax(0)
        score = np.roll(score, 1)
        score[firsts] = ends.max(0)
        score += gains[i]

    state = int(score.argmax())
    starts, lengths = [], []
    for i in range(len(chance) - 1, -1, -1):
        kind = int(np.searchsorted(offsets, state, side="right")) - 1
        if state == firsts[kind]:
            starts.append(i)
            lengths.append(sizes[kind])
            state = int(lasts[came_from[i, kind]])
        else:
            state -= 1
    if not starts:
        return None
    return {"beats": max(SIZES, key=lengths.count), "starts": starts[::-1]}


# --------------------------------------------------------------------------
# The network


def listen(mix: np.ndarray, rate: int, weights: Path) -> np.ndarray:
    """Say for each frame how likely a bar begins there, as a logarithm of the odds."""
    import torch
    from safetensors.torch import load_file

    # The network has many small steps. If threads shared each of them, they would mostly
    # wait for each other, and for minutes when the machine has other work. Chunks don't
    # have to wait.
    workers = ThreadPoolExecutor(min(torch.get_num_threads(), AT_ONCE), initializer=torch.set_num_threads, initargs=(1,))
    network = Network(load_file(weights))
    hop = rate // FRAMES
    length = len(mix) // hop + 1
    window = 2 * round(WINDOW * rate / 2)
    bands = torch.from_numpy(band_filter(rate, window))
    shape = torch.hann_window(window)
    result = np.empty(length, dtype=np.float32)

    def listen_from(start: int) -> None:
        # The last chunk is as long as the others, if the song is.
        begin = max(min(start - EDGE, length + EDGE - CHUNK), -EDGE)
        end = min(begin + CHUNK, length + EDGE)
        sound = cut(mix, begin * hop - window // 2, (end - 1) * hop + window // 2)
        with torch.inference_mode():
            spectrum = torch.stft(torch.from_numpy(sound), window, hop, window=shape, center=False, return_complex=True)
            loudness = torch.log1p(1000 * (spectrum.abs().T @ bands))
            result[start : end - EDGE] = network(loudness).numpy()[start - begin : end - EDGE - begin]

    with workers:
        list(workers.map(listen_from, range(0, length, CHUNK - 2 * EDGE)))
    return result


def cut(audio: np.ndarray, begin: int, end: int) -> np.ndarray:
    """A part of a song, with silence for what is before or after it."""
    part = audio[max(begin, 0) : max(end, 0)]
    before = max(-begin, 0)
    return np.pad(part, (before, end - begin - before - len(part))).astype(np.float32)


def band_filter(rate: int, window: int) -> np.ndarray:
    """What each frequency adds to each band. The bands are evenly spaced up to 1 kHz, and
    get wider and wider above: Slaney's version of the mel scale."""
    step, corner = 200 / 3, 1000.0
    ratio = np.log(6.4) / 27

    def to_mel(hz: float) -> float:
        return hz / step if hz < corner else corner / step + np.log(hz / corner) / ratio

    mels = np.linspace(to_mel(LOWEST), to_mel(HIGHEST), BANDS + 2)
    edges = np.where(mels < corner / step, mels * step, corner * np.exp((mels - corner / step) * ratio))
    hz = np.linspace(0, rate / 2, window // 2 + 1)[:, None]
    rising = (hz - edges[:-2]) / np.diff(edges)[:-1]
    falling = (edges[2:] - hz) / np.diff(edges)[1:]
    # Twice the samples add up to twice as much. The network was given sums that were
    # divided by the root of their number, 1024.
    scale = np.sqrt(1024) / window
    return (np.maximum(0, np.minimum(rising, falling)) * scale).astype(np.float32)


class Network:
    """Turns the loudness of bands (frames × bands) into the odds that a bar begins."""

    def __init__(self, weights: dict[str, Any]):
        self.weights = weights

    def __call__(self, x: Any) -> Any:
        import torch.nn.functional as F

        x = self.batch_norm("frontend.stem.bn1d", x.T[None])[None]  # batch, channel, band, frame
        x = F.gelu(self.batch_norm("frontend.stem.bn2d", self.convolve("frontend.stem.conv2d", x, (4, 1))))
        for i in range(3):
            block = f"frontend.blocks.{i}"
            # Bands listen to each other, and then frames do.
            x = x[0].permute(2, 1, 0)  # frame, band, channel
            x = self.exchange(f"{block}.partial.attnF", f"{block}.partial.ffF", x).transpose(0, 1)
            x = self.exchange(f"{block}.partial.attnT", f"{block}.partial.ffT", x)
            x = x.permute(2, 0, 1)[None]
            x = F.gelu(self.batch_norm(f"{block}.norm", self.convolve(f"{block}.conv2d", x, (2, 1))))
        x = self.linear("frontend.linear", x.flatten(1, 2).transpose(1, 2))
        layer = 0
        while f"transformer_blocks.layers.{layer}.0.norm.gamma" in self.weights:
            x = self.exchange(f"transformer_blocks.layers.{layer}.0", f"transformer_blocks.layers.{layer}.1", x)
            layer += 1
        x = self.scale_norm("transformer_blocks.norm", x)
        return self.linear("task_heads.beat_downbeat_lin", x)[0, :, 1]  # 0 are beats

    def linear(self, name: str, x: Any) -> Any:
        import torch.nn.functional as F

        return F.linear(x, self.weights[f"{name}.weight"], self.weights.get(f"{name}.bias"))

    def convolve(self, name: str, x: Any, stride: tuple[int, int]) -> Any:
        import torch.nn.functional as F

        return F.conv2d(x, self.weights[f"{name}.weight"], stride=stride, padding=(0, 1))

    def batch_norm(self, name: str, x: Any) -> Any:
        import torch.nn.functional as F

        return F.batch_norm(x, *(self.weights[f"{name}.{part}"] for part in ("running_mean", "running_var", "weight", "bias")))

    def scale_norm(self, name: str, x: Any) -> Any:
        import torch.nn.functional as F

        return F.normalize(x, dim=-1) * x.shape[-1] ** 0.5 * self.weights[f"{name}.gamma"]

    def exchange(self, attention: str, feed_forward: str, x: Any) -> Any:
        """One layer of a transformer. x is batch × position × channel."""
        import torch.nn.functional as F

        y = self.scale_norm(f"{attention}.norm", x)
        batch, positions, channels = y.shape
        parts = self.linear(f"{attention}.to_qkv", y).view(batch, positions, 3, channels // HEAD, HEAD)
        query, key, value = parts.permute(2, 0, 3, 1, 4)
        heard = F.scaled_dot_product_attention(turn(query), turn(key), value).transpose(1, 2)
        gates = self.linear(f"{attention}.to_gates", y).sigmoid()
        x = x + self.linear(f"{attention}.to_out.0", (heard * gates[..., None]).flatten(2))
        y = self.linear(f"{feed_forward}.net.1", self.scale_norm(f"{feed_forward}.net.0", x))
        return x + self.linear(f"{feed_forward}.net.4", F.gelu(y))


def turn(x: Any) -> Any:
    """Mark the positions: every pair of numbers is turned by an angle that grows with the
    position, faster for the first pairs than for the last."""
    import torch

    speeds = 10000.0 ** (-torch.arange(0, HEAD, 2) / HEAD)
    angles = torch.arange(x.shape[-2])[:, None] * speeds
    pairs = torch.view_as_complex(x.unflatten(-1, (HEAD // 2, 2)).contiguous())
    return torch.view_as_real(pairs * torch.polar(torch.ones_like(angles), angles)).flatten(-2)
