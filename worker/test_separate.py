"""Tests for separate.py. They use a tiny random model, so no download is needed.

Run with:  python -m pytest worker
"""

import hashlib
import json
import subprocess
import sys
from pathlib import Path

import numpy as np
import pytest

import separate

RATE = separate.SAMPLE_RATE
SCRIPT = Path(separate.__file__)
SOURCES = ["drums", "bass", "other", "vocals", "guitar", "piano"]


def click_track(bpm: float, first: float, seconds: float, noise: float = 0.0) -> np.ndarray:
    rng = np.random.default_rng(1)
    audio = rng.normal(0, noise, int(seconds * RATE)).astype(np.float32) if noise else np.zeros(int(seconds * RATE), np.float32)
    hit = (rng.normal(0, 0.5, RATE // 20) * np.exp(-np.linspace(0, 8, RATE // 20))).astype(np.float32)
    time = first
    while int(time * RATE) + len(hit) < len(audio):
        start = int(time * RATE)
        audio[start : start + len(hit)] += hit
        time += 60 / bpm
    return audio


@pytest.mark.parametrize("bpm,first", [(72, 0.3), (96.5, 0.1), (120, 0.0), (128, 0.21), (174, 0.05)])
def test_tempo_of_click_track(bpm, first):
    found = separate.estimate_tempo(click_track(bpm, first, 60, noise=0.002))
    assert found is not None
    tempo, beat = found
    assert min(abs(tempo - bpm * factor) for factor in (0.5, 1, 2)) < 0.3
    period = 60 / tempo
    distance = (beat - first) % (60 / bpm)
    assert min(distance, period - distance, abs(60 / bpm - distance)) < 0.03


def test_no_tempo_in_silence_or_short_audio():
    assert separate.estimate_tempo(np.zeros(RATE * 30, np.float32)) is None
    assert separate.estimate_tempo(click_track(120, 0, 2)) is None


def tiny_model(path: Path, klass: str = separate.ALLOWED_CLASS) -> str:
    """Save a very small HTDemucs with random weights in the published format."""
    import torch
    from demucs.htdemucs import HTDemucs
    from safetensors.torch import save_file

    torch.manual_seed(0)
    kwargs = {"channels": 8, "nfft": 4096, "depth": 4, "t_layers": 1, "segment": 2}
    model = HTDemucs(SOURCES, **kwargs)
    state = {key: value.contiguous().clone() for key, value in model.state_dict().items()}
    save_file(state, str(path), metadata={"klass": klass, "args": json.dumps([SOURCES]), "kwargs": json.dumps(kwargs)})
    return hashlib.sha256(path.read_bytes()).hexdigest()


def run(job: dict) -> tuple[int, list[dict], str]:
    process = subprocess.Popen(
        [sys.executable, "-I", str(SCRIPT)], stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True
    )
    process.stdin.write(json.dumps(job) + "\n")
    process.stdin.flush()
    # stdin stays open, as it does under the Go parent.
    output = process.stdout.read()
    errors = process.stderr.read()
    process.wait(60)
    process.stdin.close()
    return process.returncode, [json.loads(line) for line in output.splitlines()], errors


@pytest.fixture
def job(tmp_path):
    weights = tmp_path / "tiny.safetensors"
    digest = tiny_model(weights)
    mix = np.repeat(click_track(120, 0.1, 5, noise=0.05)[:, None], 2, axis=1)
    (tmp_path / "mix.f32").write_bytes(mix.astype("<f4").tobytes())
    (tmp_path / "out").mkdir()
    return {
        "mix": str(tmp_path / "mix.f32"),
        "out": str(tmp_path / "out"),
        "weights": [{"path": str(weights), "sha256": digest}],
        "sources": SOURCES,
        "device": "cpu",
        "shifts": 1,
    }


def test_writes_every_stem_at_full_length(job):
    code, messages, errors = run(job)
    assert code == 0, errors
    assert messages[-1]["type"] == "result"
    assert {stem["name"] for stem in messages[-1]["stems"]} == set(SOURCES)
    size = Path(job["mix"]).stat().st_size
    for name in SOURCES:
        path = Path(job["out"]) / f"{name}.f32"
        assert path.stat().st_size == size
        assert np.abs(np.fromfile(path, "<f4")).max() <= separate.CEILING + 1e-4
    fractions = [m["fraction"] for m in messages if m.get("stage") == "separating"]
    assert fractions == sorted(fractions) and fractions[-1] <= 1


def test_refuses_weights_with_wrong_hash(job):
    with open(job["weights"][0]["path"], "ab") as file:
        file.write(b"\0")
    code, messages, _ = run(job)
    assert code == 1 and messages[-1] == {"type": "error", "code": "bad_weights"}


def test_refuses_weights_naming_another_class(job):
    path = Path(job["weights"][0]["path"])
    job["weights"][0]["sha256"] = tiny_model(path, klass="subprocess.Popen")
    code, messages, _ = run(job)
    assert code == 1 and messages[-1] == {"type": "error", "code": "bad_weights"}


def test_refuses_source_names_that_could_escape(job):
    job["sources"] = ["../../etc/passwd"]
    code, messages, _ = run(job)
    assert code == 1 and messages[-1] == {"type": "error", "code": "bad_job"}


def test_exits_when_parent_goes_away(job):
    process = subprocess.Popen(
        [sys.executable, "-I", str(SCRIPT)], stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True
    )
    process.communicate(json.dumps(job) + "\n", timeout=60)
    assert process.returncode == 3
