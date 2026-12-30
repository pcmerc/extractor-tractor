"""Split one song into stems with Demucs, or look again at the stems of one.

This is started by the Go program, once per song. It is not meant to be run by
hand. With the arguments "devices DEVICE" it only reports, as one JSON object,
where it would run. Otherwise the contract is deliberately narrow:

  stdin   one line of JSON describing the job (see `Job` and `Update`). The pipe
          then stays open: when it closes, the parent is gone and this process
          exits.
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
import random
import re
import sys
import threading
import traceback
from dataclasses import dataclass
from pathlib import Path
from typing import Any

import numpy as np

# Python runs isolated from the folder it was started in, and so doesn't look for
# the other files by itself. Last in line, this folder can't replace a library.
sys.path.append(str(Path(__file__).resolve().parent))

import analyze  # noqa: E402
import bars  # noqa: E402
import guitars  # noqa: E402
import sections  # noqa: E402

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
    bars: dict[str, str] | None  # the weights for finding bars, if they are there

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
            bars=raw.get("bars"),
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


@dataclass(frozen=True)
class Update:
    """A song that was separated before, whose stems can tell more by now."""

    tracks: dict[str, Path]
    out: Path
    bars: dict[str, str] | None

    @classmethod
    def parse(cls, line: str) -> Update | None:
        raw = json.loads(line)
        if "tracks" not in raw:
            return None
        if not raw["tracks"] or not all(SOURCE_NAME.match(name) for name in raw["tracks"]):
            raise JobError("bad_job", "bad source name")
        return cls({name: Path(path) for name, path in raw["tracks"].items()}, Path(raw["out"]), raw.get("bars"))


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
    # Demucs moves the song by a random fraction of a second. Without a fixed seed, the
    # same song would sound slightly different each time, and where two tempos fit
    # about equally well, that decided between them.
    random.seed(0)
    with torch.no_grad():
        stems = apply_model(
            model, ((mix - mean) / spread)[None], device=device, shifts=job.shifts, split=True, overlap=0.25, callback=report
        )[0]
    # In place: at this point the stems are most of the memory in use.
    stems.mul_(spread).add_(mean)
    if not torch.isfinite(stems).all():
        raise JobError("separation_failed", "model produced invalid samples")

    mix_rms = float(mix.square().mean().sqrt()) + 1e-12
    parts, unsplit = guitar_parts({name: stem.numpy() for name, stem in zip(model.sources, stems)}, mix_rms)
    peak = max(float(stems.abs().max()), *(float(np.abs(part).max()) for part in parts.values()), 0.0)
    gain = min(1.0, CEILING / peak) if peak > 0 else 1.0
    stems.mul_(gain)
    emit("progress", stage="analysing", fraction=0.0)

    tracks = {name: stem.numpy() for name, stem in zip(model.sources, stems)}
    for name, track in tracks.items():
        write(track, job.out / f"{name}.f32")
    loudness = Loudness(mix_rms * gain)
    pieces = write_parts(parts, gain, loudness, job.out)
    emit("result", gain=round(gain, 6), parts=pieces, unsplit=unsplit, **describe(tracks, mix.mean(0).numpy(), loudness, job.bars))


def update(job: Update) -> None:
    """Do everything that comes after the separation again."""
    emit("progress", stage="analysing", fraction=0.0)
    # Mapped rather than read: all tracks of a long song take gigabytes.
    tracks = {name: np.memmap(path, dtype="<f4", mode="r").reshape(-1, CHANNELS).T for name, path in job.tracks.items()}
    lengths = {track.shape[1] for track in tracks.values()}
    if min(lengths) < SAMPLE_RATE // 10 or max(lengths) - min(lengths) > SAMPLE_RATE:
        raise JobError("bad_audio", "too little audio, or tracks of different songs")
    tracks = {name: track[:, : min(lengths)] for name, track in tracks.items()}
    mix = np.zeros((CHANNELS, min(lengths)), dtype=np.float32)
    for track in tracks.values():
        if not np.isfinite(track).all():
            raise JobError("bad_audio", "audio contains invalid samples")
        mix += track

    mix_rms = root_mean_square(mix) + 1e-12
    parts, unsplit = guitar_parts(tracks, mix_rms)
    peak = max((float(np.abs(part).max()) for part in parts.values()), default=0.0)
    # The guitar was scaled together with everything else when it was separated.
    # Its parts hardly ever go higher than all of it does.
    gain = min(1.0, CEILING / peak) if peak > 1 else 1.0
    loudness = Loudness(mix_rms)
    pieces = write_parts(parts, gain, loudness, job.out)
    emit("result", parts=pieces, unsplit=unsplit, **describe(tracks, mix.mean(0), loudness, job.bars))


def root_mean_square(audio: np.ndarray) -> float:
    return float(np.sqrt(np.mean(np.square(audio))))


@dataclass(frozen=True)
class Loudness:
    """Measures loudness against the full mix. Very low values mean that an
    instrument is probably not in the song at all."""

    mix_rms: float

    def __call__(self, audio: np.ndarray) -> float:
        return round(20 * float(np.log10(max(root_mean_square(audio) / self.mix_rms, 1e-6))), 1)


def write(audio: np.ndarray, path: Path) -> None:
    np.ascontiguousarray(audio.T).astype("<f4", copy=False).tofile(path)


def write_parts(parts: dict[str, np.ndarray], gain: float, loudness: Loudness, out: Path) -> list[dict[str, Any]]:
    written = []
    for name in list(parts):
        part = parts.pop(name) * gain
        written.append({"name": name, "level_db": loudness(part)})
        write(part, out / f"{name}.f32")
    return written


def describe(
    tracks: dict[str, np.ndarray], mix: np.ndarray, loudness: Loudness, weights: dict[str, str] | None
) -> dict[str, Any]:
    """Say all that can be told about a song from its stems and its mono mix."""
    levels = {name: loudness(track) for name, track in tracks.items()}
    rhythm = None
    harmony, bass = np.zeros(len(mix), dtype=np.float32), None
    for name, track in tracks.items():
        if name == "drums" and levels[name] > -30:
            rhythm = analyze.find_beats(track.mean(0), SAMPLE_RATE)
        if name not in ("drums", "vocals"):
            harmony += track.mean(0)
        if name == "bass" and levels[name] > -30:
            bass = track.mean(0)
    if rhythm is None:
        rhythm = analyze.find_beats(mix, SAMPLE_RATE)
    bpm, beats = rhythm or (None, [])
    beats, bars_found = find_bars(mix, beats, weights)
    # Songs with nothing but drums or voices have no chords. What leaks from them
    # into the other tracks added up to -17 dB and less when measured.
    notes = None
    if loudness(harmony) > -15:
        notes = analyze.find_notes(harmony, bass, SAMPLE_RATE)
    key, chords = analyze.find_chords(harmony, notes, SAMPLE_RATE, beats)
    mono = ((name, track.mean(0)) for name, track in tracks.items())
    return {
        "stems": [{"name": name, "level_db": level} for name, level in levels.items()],
        "bpm": bpm,
        "first_beat": beats[0] if beats else None,
        "beats": beats,
        "bars": bars_found,
        "key": key,
        "chords": chords,
        "sections": sections.find_sections(mono, notes, SAMPLE_RATE, beats),
        "tuning": notes and notes.tuning,
    }


def find_bars(mix: np.ndarray, beats: list[float], weights: dict[str, str] | None) -> tuple[list[float], dict[str, Any] | None]:
    """Find the bars, unless that is impossible. It is no reason to give up on a song.
    What is returned first are the beats, which may have moved."""
    if not weights or not beats:
        return beats, None
    path = Path(weights["path"])
    try:
        verify(path, weights["sha256"])
        return bars.find_bars(mix, SAMPLE_RATE, beats, path)
    except Exception:
        traceback.print_exc()
        return beats, None


def guitar_parts(tracks: dict[str, np.ndarray], mix_rms: float) -> tuple[dict[str, np.ndarray], str]:
    """Split the guitar, or say why not: "absent" or "narrow". See guitars.py."""
    if "guitar" not in tracks:
        return {}, ""
    guitar = np.asarray(tracks["guitar"])
    if np.sqrt(np.mean(guitar**2)) < 10 ** (-30 / 20) * mix_rms:
        return {}, "absent"
    middle, sides = guitars.split_guitar(guitar)
    if not guitars.is_wide(middle, sides, SAMPLE_RATE):
        return {}, "narrow"
    return {"guitar-middle": middle, "guitar-sides": sides}, ""


def main() -> int:
    try:
        if len(sys.argv) == 3 and sys.argv[1] == "devices" and sys.argv[2] in DEVICES:
            report_device(sys.argv[2])
            return 0
        line = sys.stdin.buffer.readline(1 << 20).decode()
        again = Update.parse(line)
        job = Job.parse(line) if again is None else None
        exit_when_parent_dies()
        if job:
            separate(job)
        elif again:
            update(again)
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
