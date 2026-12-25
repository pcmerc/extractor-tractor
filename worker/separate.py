"""Split one song into stems with Demucs.

This is started by the Go program, once per song. It is not meant to be run by
hand. With the arguments "devices DEVICE" it only reports, as one JSON object,
where it would run. Otherwise the contract is deliberately narrow:

  stdin   one line of JSON describing the job (see `Job`). The pipe then stays
          open: when it closes, the parent is gone and this process exits.
  stdout  one JSON object per line: progress, then a single result or error.
  stderr  free-form diagnostics, for logs only.

Security notes:
  * Audio arrives as raw 32-bit float samples that ffmpeg already decoded in its
    own sandbox. Nothing here parses a file format that a user uploaded.
  * Weights are safetensors, never pickles, and must match a pinned SHA-256
    before they are opened.
  * Nothing here uses the network.
"""

from __future__ import annotations

import hashlib
import json
import os
import re
import sys
import threading
import traceback
from dataclasses import dataclass
from pathlib import Path
from typing import Any

import numpy as np

SAMPLE_RATE = 44100
CHANNELS = 2
# Peaks above this are scaled down, by the same amount for every stem, so that
# the stems still add up to the original balance.
CEILING = 0.98
SOURCE_NAME = re.compile(r"^[a-z]{1,16}$")
DEVICES = ("auto", "cpu", "cuda", "xpu", "mps")
# The only model class a weights file may ask for.
ALLOWED_CLASS = "demucs.htdemucs.HTDemucs"


class JobError(Exception):
    """A failure with a code that the parent understands."""

    def __init__(self, code: str, detail: str):
        super().__init__(detail)
        self.code = code


@dataclass(frozen=True)
class Job:
    mix: Path
    out: Path
    weights: list[dict[str, str]]
    blend: list[list[float]] | None
    sources: list[str]
    device: str
    shifts: int

    @classmethod
    def parse(cls, line: str) -> Job:
        raw = json.loads(line)
        job = cls(
            mix=Path(raw["mix"]),
            out=Path(raw["out"]),
            weights=raw["weights"],
            blend=raw.get("blend"),
            sources=raw["sources"],
            device=raw.get("device", "auto"),
            shifts=int(raw.get("shifts", 1)),
        )
        if not job.weights:
            raise JobError("bad_job", "no weights given")
        if job.device not in DEVICES:
            raise JobError("bad_job", "unknown device")
        if not 0 <= job.shifts <= 10:
            raise JobError("bad_job", "shifts out of range")
        if not all(SOURCE_NAME.match(name) for name in job.sources):
            raise JobError("bad_job", "bad source name")
        return job


def emit(kind: str, **fields: Any) -> None:
    sys.stdout.write(json.dumps({"type": kind, **fields}) + "\n")
    sys.stdout.flush()


def exit_when_parent_dies() -> None:
    """Stop burning CPU or GPU if the Go process is gone."""

    def watch() -> None:
        while sys.stdin.buffer.read(1024):
            pass
        os._exit(3)

    threading.Thread(target=watch, daemon=True).start()


# --------------------------------------------------------------------------
# Tempo


def estimate_tempo(audio: np.ndarray, rate: int = SAMPLE_RATE) -> tuple[float, float] | None:
    """Estimate (beats per minute, time of the first beat in seconds).

    `audio` is mono. Works best on the drum stem. Returns None when there is no
    clear pulse. Like every tempo estimator this can land on half or double the
    tempo a person would tap, so the player lets the user correct it.
    """
    hop, window = 512, 2048
    if len(audio) < rate * 4:
        return None

    # Onset strength: how much each band's energy rises from frame to frame.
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
    if onset.max() < 1e-3:
        return None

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
    if score[best] < 0.15:
        return None
    rough = tempos[best]

    # Refine tempo and phase together: slide a comb of beats over the onsets.
    # Judging against the whole song pins the tempo down far better than one lag.
    times = np.arange(len(onset)) / fps
    duration = times[-1]
    best_fit = (-1.0, rough, 0.0)
    for tempo in np.arange(rough * 0.985, rough * 1.015, max(0.01, rough**2 * 0.01 / (60 * duration))):
        period = 60.0 / tempo
        phase = (times % period) / period
        histogram, _ = np.histogram(phase, bins=48, range=(0, 1), weights=onset)
        smooth = histogram + 0.5 * (np.roll(histogram, 1) + np.roll(histogram, -1))
        peak = int(np.argmax(smooth))
        if smooth[peak] > best_fit[0]:
            best_fit = (float(smooth[peak]), float(tempo), (peak + 0.5) / 48 * period)
    _, tempo, first_beat = best_fit

    # np.diff compares frame n with n+1, and an onset is seen once it is well
    # inside the window, so the sound itself starts a little later than `times`.
    period = 60.0 / tempo
    first_beat = (first_beat + (hop + window / 2) / rate) % period
    return round(tempo, 2), round(first_beat, 4)


# --------------------------------------------------------------------------
# Loading the model


def verify(path: Path, expected: str) -> None:
    digest = hashlib.sha256()
    with open(path, "rb") as file:
        while block := file.read(1 << 20):
            digest.update(block)
    if digest.hexdigest() != expected:
        raise JobError("bad_weights", f"{path.name} does not match its pinned SHA-256")


def load_model(job: Job) -> Any:
    from demucs.apply import BagOfModels
    from demucs.hf import load_safetensors_model
    from safetensors import safe_open

    models = []
    for item in job.weights:
        path = Path(item["path"])
        verify(path, item["sha256"])
        # Demucs imports whatever class the file names, so check it first.
        with safe_open(str(path), framework="np") as file:
            metadata = file.metadata() or {}
        if metadata.get("klass") != ALLOWED_CLASS or "structure" in metadata:
            raise JobError("bad_weights", f"{path.name} is not a plain HTDemucs model")
        models.append(load_safetensors_model(path))

    model = BagOfModels(models, job.blend)
    model.eval()
    if sorted(model.sources) != sorted(job.sources):
        raise JobError("bad_weights", f"model produces {model.sources}, expected {job.sources}")
    if model.samplerate != SAMPLE_RATE or model.audio_channels != CHANNELS:
        raise JobError("bad_weights", "unexpected sample rate or channel count")
    return model


# --------------------------------------------------------------------------
# Choosing where to run


@dataclass(frozen=True)
class GPU:
    device: str  # PyTorch's name for it
    name: str
    rank: tuple[float, ...]  # higher is probably faster, among GPUs of one kind
    problem: str  # why it should not be used, if there is a reason


def list_gpus(kind: str) -> list[GPU]:
    """List the GPUs of one kind, best first: "cuda" (NVIDIA and AMD) or "xpu" (Intel)."""
    import torch

    module = getattr(torch, kind)
    if not module.is_available():
        return []
    gpus = []
    for index in range(module.device_count()):
        device, info = f"{kind}:{index}", module.get_device_properties(index)
        built_in = info.is_integrated_gpu if kind == "xpu" else info.is_integrated
        problem = ""
        if kind == "cuda" and torch.version.hip:
            problem = missing_chip(info.gcnArchName)
        problem = problem or try_out(device)
        gpus.append(GPU(device, info.name, (not built_in, info.total_memory), problem))
    return sorted(gpus, key=lambda gpu: (not gpu.problem, gpu.rank), reverse=True)


def missing_chip(architecture: str) -> str:
    """Say what is missing for an AMD chip, if anything.

    PyTorch lists every AMD GPU, but has code for some only. Using another one
    may crash the whole process, so it has to be ruled out beforehand.
    """
    import torch
    from importlib.metadata import PackageNotFoundError, version

    chip = architecture.split(":")[0]
    if chip not in torch.cuda.get_arch_list():
        return f"PyTorch does not support its chip, {chip}"
    try:
        version("rocm-sdk-core")
    except PackageNotFoundError:
        return ""  # another edition of ROCm, which has everything in one piece
    try:
        version(f"rocm-sdk-device-{chip}")
    except PackageNotFoundError:
        return f"the engine was installed without support for its chip, {chip}"
    return ""


def try_out(device: str) -> str:
    """Run a small calculation, and return what went wrong, if anything."""
    import torch

    try:
        signal = torch.ones(1, 2, 4096, device=device)
        kernel = torch.ones(4, 2, 8, device=device)
        folded = torch.nn.functional.conv1d(signal, kernel)
        product = (folded @ folded.transpose(1, 2)).cpu()
    except Exception as error:
        return (str(error).strip() or type(error).__name__).splitlines()[0][:300]
    # Every output of the convolution is 16, and there are 4089 of them.
    return "" if bool((product == 16 * 16 * 4089).all()) else "it calculates wrongly"


def pick_device(requested: str) -> tuple[str, str, list[str]]:
    """Return the device to use, its name for people, and problems with others."""
    import torch

    problems: list[str] = []
    for kind in ("cuda", "xpu"):
        if requested not in ("auto", kind):
            continue
        for gpu in list_gpus(kind):
            if not gpu.problem:
                return gpu.device, gpu.name, problems
            problems.append(f"{gpu.name}: {gpu.problem}")
    if requested in ("cuda", "xpu"):
        raise JobError("no_gpu", "; ".join(problems) or f"PyTorch finds no GPU for {requested}")
    if requested == "mps" or (requested == "auto" and torch.backends.mps.is_available()):
        return "mps", "the GPU of this Mac", problems
    return "cpu", "the processor", problems


def report_device(requested: str) -> None:
    import demucs.htdemucs  # noqa: F401  only to see that it is there
    import safetensors  # noqa: F401

    _, name, problems = pick_device(requested)
    emit("devices", device=name, problems=problems)


# --------------------------------------------------------------------------
# Separation


def separate(job: Job) -> None:
    import torch
    from demucs.apply import apply_model

    samples = np.fromfile(job.mix, dtype="<f4")
    if len(samples) < SAMPLE_RATE * CHANNELS // 10 or len(samples) % CHANNELS:
        raise JobError("bad_audio", "too little audio")
    if not np.isfinite(samples).all():
        raise JobError("bad_audio", "audio contains invalid samples")
    mix = torch.from_numpy(samples.reshape(-1, CHANNELS).T.copy())
    del samples
    length = mix.shape[-1]

    emit("progress", stage="loading", fraction=0.0)
    model = load_model(job)
    # Said beforehand, because merely trying out a GPU can crash the process. The
    # parent then knows that it is worth another attempt without one.
    emit("device", gpu=job.device != "cpu")
    device, device_name, _ = pick_device(job.device)
    emit("device", gpu=device != "cpu")
    print(f"device={device} ({device_name}) seconds={length / SAMPLE_RATE:.1f}", file=sys.stderr)

    # The same normalisation that Demucs applies in its own command line tool.
    reference = mix.mean(0)
    mean, spread = reference.mean(), reference.std() + 1e-8

    passes = len(job.weights) * max(job.shifts, 1)

    def report(state: dict[str, Any]) -> None:
        if state.get("state") != "end":
            return
        finished = state["model_idx_in_bag"] * max(job.shifts, 1) + state["shift_idx"]
        within = min(state["segment_offset"] / length, 1.0)
        emit("progress", stage="separating", fraction=round((finished + within) / passes, 4))

    emit("progress", stage="separating", fraction=0.0)
    with torch.no_grad():
        stems = apply_model(
            model, ((mix - mean) / spread)[None], device=device, shifts=job.shifts, split=True, overlap=0.25, callback=report
        )[0]
    # In place: at this point the stems are most of the memory in use.
    stems.mul_(spread).add_(mean)
    if not torch.isfinite(stems).all():
        raise JobError("separation_failed", "model produced invalid samples")

    mix_rms = float(mix.square().mean().sqrt()) + 1e-12
    peak = float(stems.abs().max())
    gain = min(1.0, CEILING / peak) if peak > 0 else 1.0
    stems.mul_(gain)

    emit("progress", stage="writing", fraction=0.0)
    result: list[dict[str, Any]] = []
    tempo = None
    for name, stem in zip(model.sources, stems):
        rms = float(stem.square().mean().sqrt()) / gain
        result.append(
            {
                "name": name,
                # Loudness against the full mix. Very low values mean that the
                # instrument is probably not in the song at all.
                "level_db": round(20 * float(np.log10(max(rms / mix_rms, 1e-6))), 1),
            }
        )
        stem.T.contiguous().numpy().astype("<f4", copy=False).tofile(job.out / f"{name}.f32")
        if name == "drums" and result[-1]["level_db"] > -30:
            tempo = estimate_tempo(stem.mean(0).numpy())
    if tempo is None:
        tempo = estimate_tempo(mix.mean(0).numpy())

    emit(
        "result",
        stems=result,
        gain=round(gain, 6),
        bpm=tempo[0] if tempo else None,
        first_beat=tempo[1] if tempo else None,
    )


def main() -> int:
    try:
        if len(sys.argv) == 3 and sys.argv[1] == "devices" and sys.argv[2] in DEVICES:
            report_device(sys.argv[2])
            return 0
        job = Job.parse(sys.stdin.buffer.readline(1 << 20).decode())
        exit_when_parent_dies()
        separate(job)
        return 0
    except JobError as error:
        emit("error", code=error.code)
        print(f"{error.code}: {error}", file=sys.stderr)
    except Exception as error:
        text = str(error).lower()
        out_of_memory = isinstance(error, MemoryError) or any(
            sign in text for sign in ("out of memory", "can't allocate", "out_of_device_memory", "out_of_host_memory")
        )
        emit("error", code="out_of_memory" if out_of_memory else "separation_failed")
        traceback.print_exc()
    return 1


if __name__ == "__main__":
    status = main()
    sys.stdout.flush()
    # Skip interpreter teardown: the watcher thread is blocked on stdin.
    os._exit(status)
