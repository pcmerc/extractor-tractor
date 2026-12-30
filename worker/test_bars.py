"""Tests for bars.py. The network has random weights, so no download is needed: what it
says is meaningless, but has to fit the sound in time."""

import numpy as np
import pytest

import bars

RATE = 44100


def song(*sizes: int, sure: float = 0.9) -> np.ndarray:
    """The chances for a song whose bars have so many beats."""
    return np.concatenate([[sure, *[1 - sure] * (size - 1)] for size in sizes])


@pytest.mark.parametrize("size", [2, 3, 4, 5, 6, 7])
def test_counts_the_beats_of_a_bar(size):
    assert bars.fit_bars(song(*[size] * 12)) == {"beats": size, "starts": list(range(0, 12 * size, size))}


def test_begins_within_a_bar():
    assert bars.fit_bars(song(*[4] * 10)[3:]) == {"beats": 4, "starts": list(range(1, 37, 4))}


def test_follows_a_song_with_other_bars_in_between():
    sizes = [4] * 6 + [2] + [4] * 6 + [3] * 8
    assert bars.fit_bars(song(*sizes, sure=0.98)) == {"beats": 4, "starts": np.cumsum([0, *sizes[:-1]]).tolist()}


def test_isn_t_confused_by_single_mistakes():
    chance = song(*[4] * 16)
    chance[[20, 41]] = 0.1, 0.9  # a bar that nobody heard, and one that isn't there
    assert bars.fit_bars(chance) == {"beats": 4, "starts": list(range(0, 64, 4))}


def test_says_something_when_there_is_nothing_to_hear():
    found = bars.fit_bars(np.full(40, 0.01))
    assert found["beats"] in bars.SIZES and all(0 <= start < 40 for start in found["starts"])


def test_looks_close_to_every_beat():
    logits = np.full(500, -5.0)
    logits[[100, 203, 304]] = 5.0  # exactly on a beat, 60 ms late, and 80 ms late
    assert (bars.chances(logits, [2.0, 4.0, 6.0, 60.0]) > 0.5).tolist() == [True, True, False, False]


def test_moves_beats_that_are_between_the_real_ones():
    beats = [0.3 + 0.5 * i for i in range(40)]
    logits = np.full(1100, -5.0)
    logits[np.round((np.arange(0.55, 20, 2)) * bars.FRAMES).astype(int)] = 3.0
    moved = bars.settle(logits, beats, 21.0)
    assert moved == pytest.approx([0.05 + 0.5 * i for i in range(41)])
    assert bars.fit_bars(bars.chances(logits, moved)) == {"beats": 4, "starts": list(range(1, 41, 4))}
    # Not without good reason: when it is the other way round, unclear, or silent.
    assert bars.settle(logits, moved, 21.0) is moved
    logits[np.round((np.arange(0.8, 12, 2)) * bars.FRAMES).astype(int)] = 3.0
    assert bars.settle(logits, beats, 21.0) is beats
    assert bars.settle(np.full(1100, -5.0), beats, 21.0) is beats


def test_hears_the_same_at_both_rates():
    """The network was made for half the rate that songs have here."""
    import torch

    seconds = np.arange(2 * RATE) / RATE
    tone = np.sin(2 * np.pi * 440 * seconds) + 0.5 * np.sin(2 * np.pi * 3000 * seconds)

    def loudness(audio, rate):
        window = 2 * round(bars.WINDOW * rate / 2)
        spectrum = torch.stft(torch.from_numpy(audio.astype(np.float32)), window, rate // 50, window=torch.hann_window(window), return_complex=True, center=False)
        return (spectrum.abs().T @ torch.from_numpy(bars.band_filter(rate, window))).numpy()

    ours, theirs = loudness(tone, RATE), loudness(tone[::2], RATE // 2)
    assert ours.shape[1] == bars.BANDS and np.allclose(ours[:90], theirs[:90], atol=1e-3)
    assert ours.max() > 1


def tiny_network(path) -> None:
    """A network of the same shape as the real one, but narrower, with random weights."""
    import torch
    from safetensors.torch import save_file

    generator = torch.Generator().manual_seed(0)
    state = {}

    def add(name, *shape):
        state[name] = torch.randn(*shape, generator=generator) / shape[-1] ** 0.5

    def batch_norm(name, channels):
        state.update({f"{name}.{part}": torch.ones(channels) for part in ("weight", "running_var")})
        state.update({f"{name}.{part}": torch.zeros(channels) for part in ("bias", "running_mean")})

    def layer(attention, feed_forward, channels):
        heads = channels // bars.HEAD
        state[f"{attention}.norm.gamma"] = torch.ones(channels)
        add(f"{attention}.to_qkv.weight", 3 * channels, channels)
        add(f"{attention}.to_gates.weight", heads, channels)
        state[f"{attention}.to_gates.bias"] = torch.zeros(heads)
        add(f"{attention}.to_out.0.weight", channels, channels)
        state[f"{feed_forward}.net.0.gamma"] = torch.ones(channels)
        for part, shape in (("1", (channels, channels)), ("4", (channels, channels))):
            add(f"{feed_forward}.net.{part}.weight", *shape)
            state[f"{feed_forward}.net.{part}.bias"] = torch.zeros(shape[0])

    batch_norm("frontend.stem.bn1d", bars.BANDS)
    add("frontend.stem.conv2d.weight", 32, 1, 4, 3)
    batch_norm("frontend.stem.bn2d", 32)
    for i, channels in enumerate((32, 64, 128)):
        block = f"frontend.blocks.{i}"
        layer(f"{block}.partial.attnF", f"{block}.partial.ffF", channels)
        layer(f"{block}.partial.attnT", f"{block}.partial.ffT", channels)
        add(f"{block}.conv2d.weight", 2 * channels, channels, 2, 3)
        batch_norm(f"{block}.norm", 2 * channels)
    add("frontend.linear.weight", 64, 256 * 4)
    state["frontend.linear.bias"] = torch.zeros(64)
    layer("transformer_blocks.layers.0.0", "transformer_blocks.layers.0.1", 64)
    state["transformer_blocks.norm.gamma"] = torch.ones(64)
    add("task_heads.beat_downbeat_lin.weight", 2, 64)
    state["task_heads.beat_downbeat_lin.bias"] = torch.zeros(2)
    save_file(state, str(path))


def test_listens_to_every_part_of_a_song(tmp_path, monkeypatch):
    """Long songs are heard in pieces, which must fit together."""
    weights = tmp_path / "bars.safetensors"
    tiny_network(weights)
    noise = np.random.default_rng(0).normal(0, 0.1, 5 * RATE).astype(np.float32)
    whole = bars.listen(noise, RATE, weights)
    assert len(whole) == 5 * bars.FRAMES + 1 and np.isfinite(whole).all() and whole.std() > 0

    heard = []

    def nothing_but_time(self, loudness):
        heard.append(len(loudness))
        return loudness.sum(1)

    monkeypatch.setattr(bars.Network, "__call__", nothing_but_time)
    whole = bars.listen(noise, RATE, weights)
    monkeypatch.setattr(bars, "CHUNK", 100)
    assert np.allclose(bars.listen(noise, RATE, weights), whole, atol=1e-3)
    assert heard[0] == 5 * bars.FRAMES + 1 + 2 * bars.EDGE and set(heard[1:]) == {100}


def test_needs_a_few_beats():
    assert bars.find_bars(np.zeros(RATE, dtype=np.float32), RATE, [0.1, 0.6], "no-such-file") == ([0.1, 0.6], None)
