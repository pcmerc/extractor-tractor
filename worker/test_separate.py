"""Tests for separate.py. They use a tiny random model, so no download is needed.

Run with:  python -m pytest worker
"""

import hashlib
import json
import subprocess
import sys
from pathlib import Path
from types import SimpleNamespace

import numpy as np
import pytest

import separate
from test_analyze import clicks
from test_bars import tiny_network

RATE = separate.SAMPLE_RATE
SCRIPT = Path(separate.__file__)
SOURCES = ["drums", "bass", "other", "vocals", "guitar", "piano"]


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
    mix = np.repeat(clicks(np.arange(0.1, 5, 0.5), 5, noise=0.05)[:, None], 2, axis=1)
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
    assert {"bpm", "beats", "key", "chords"} <= messages[-1].keys()
    assert {stem["name"] for stem in messages[-1]["stems"]} == set(SOURCES)
    size = Path(job["mix"]).stat().st_size
    for name in SOURCES:
        path = Path(job["out"]) / f"{name}.f32"
        assert path.stat().st_size == size
        assert np.abs(np.fromfile(path, "<f4")).max() <= separate.CEILING + 1e-4
    assert [m["gpu"] for m in messages if m["type"] == "device"] == [False, False]
    fractions = [m["fraction"] for m in messages if m.get("stage") == "separating"]
    assert fractions == sorted(fractions) and fractions[-1] <= 1


def test_finds_bars_only_with_intact_weights(job, tmp_path):
    network = tmp_path / "bars.safetensors"
    tiny_network(network)
    digest = hashlib.sha256(network.read_bytes()).hexdigest()

    def once(bars):
        code, messages, errors = run(job | {"bars": bars})
        assert code == 0, errors
        return messages[-1], errors

    result, _ = once({"path": str(network), "sha256": digest})
    assert result["bars"]["beats"] in range(2, 9)
    assert all(0 <= start < len(result["beats"]) for start in result["bars"]["starts"])
    # Songs are worth having without bars, too.
    for bars, reason in (
        ({"path": str(network), "sha256": "0" * 64}, "does not match"),
        ({"path": str(tmp_path / "gone"), "sha256": digest}, "No such file"),
        (None, ""),
    ):
        result, errors = once(bars)
        assert result["bars"] is None and len(result["beats"]) > 5 and reason in errors


def test_gives_the_same_result_every_time(job):
    """Or a song that can be counted at two tempos gets another one each time."""

    def once():
        code, messages, errors = run(job)
        assert code == 0, errors
        return messages[-1], {name: np.fromfile(Path(job["out"]) / f"{name}.f32", "<f4") for name in SOURCES}

    (first, before), (second, after) = once(), once()
    for name in SOURCES:
        assert np.allclose(before[name], after[name], atol=1e-5), name
    assert first == second


def test_splits_the_guitar(tmp_path):
    """The stems of the tiny model are noise, so this looks at the function itself."""
    from test_guitars import LEAD, RHYTHM

    def parts(guitar, sources=("drums", "guitar"), mix_rms=0.1):
        return separate.guitar_parts(dict(zip(sources, [np.zeros_like(guitar), guitar.astype(np.float32)])), mix_rms)

    both, unsplit = parts(RHYTHM + LEAD)
    assert list(both) == ["guitar-middle", "guitar-sides"] and unsplit == ""
    assert parts(np.stack([LEAD, LEAD])) == ({}, "narrow")
    assert parts((RHYTHM + LEAD) / 1000) == ({}, "absent")
    assert parts(RHYTHM + LEAD, sources=("drums", "bass")) == ({}, "")


def test_writes_the_parts_of_the_guitar(job):
    """Whatever the tiny model makes of the song, files and result must agree."""
    song = np.random.default_rng(0).normal(0, 0.1, (2, 5 * RATE)) + clicks(np.arange(0.1, 5, 0.5), 5, noise=0.05)
    Path(job["mix"]).write_bytes(song.T.astype("<f4").tobytes())
    code, messages, errors = run(job)
    assert code == 0, errors
    result = messages[-1]
    written = {path.stem: np.fromfile(path, "<f4") for path in Path(job["out"]).glob("*.f32")}
    assert set(written) == set(SOURCES) | {part["name"] for part in result["parts"]}
    assert bool(result["parts"]) != bool(result["unsplit"])
    assert all(np.abs(samples).max() <= separate.CEILING + 1e-4 for samples in written.values())
    if result["parts"]:
        assert np.allclose(written["guitar-middle"] + written["guitar-sides"], written["guitar"], atol=1e-5)


@pytest.fixture
def tracks(tmp_path):
    """The stems of a song, as an older version would have left them."""
    from test_analyze import MAJ, MIN, band
    from test_guitars import LEAD, RHYTHM

    seconds = RHYTHM.shape[1] / RATE
    audio, bass = band([(9, MIN), (5, MAJ), (0, MAJ), (7, MAJ)], seconds / 4, 0.2)
    drums = clicks(np.arange(0.25, seconds, 0.5), seconds, noise=0.01)
    stems = {"drums": drums, "bass": bass, "piano": audio - bass, "guitar": 0.5 * (RHYTHM + LEAD), "vocals": np.zeros_like(drums)}
    length = RHYTHM.shape[1]
    paths = {}
    for name, stem in stems.items():
        stereo = np.zeros((2, length), dtype="<f4")
        stem = np.atleast_2d(stem)[:, :length]
        stereo[:, : stem.shape[1]] = stem
        paths[name] = str(tmp_path / f"{name}.f32")
        stereo.T.tofile(paths[name])
    (tmp_path / "out").mkdir()
    return {"tracks": paths, "out": str(tmp_path / "out")}


def test_updates_a_song_from_its_stems(tracks):
    code, messages, errors = run(tracks)
    assert code == 0, errors
    result = messages[-1]
    assert result["type"] == "result" and {"stage": "analysing", "type": "progress", "fraction": 0.0} in messages
    assert [stem["name"] for stem in result["stems"]] == list(tracks["tracks"])
    assert abs(result["bpm"] - 120) < 1 and result["key"] and len(result["chords"]) >= 4
    assert {part["name"] for part in result["parts"]} == {"guitar-middle", "guitar-sides"} and result["unsplit"] == ""
    # Only what is new gets written, and it adds up to what was there.
    written = {path.stem: np.fromfile(path, "<f4") for path in Path(tracks["out"]).iterdir()}
    assert set(written) == {"guitar-middle", "guitar-sides"}
    assert np.allclose(sum(written.values()), np.fromfile(tracks["tracks"]["guitar"], "<f4"), atol=1e-5)


def test_refuses_to_update_from_tracks_that_do_not_belong_together(tracks):
    path = Path(tracks["tracks"]["bass"])
    path.write_bytes(path.read_bytes()[: 8 * RATE])
    code, messages, _ = run(tracks)
    assert code == 1 and messages[-1] == {"type": "error", "code": "bad_audio"}
    path.write_bytes(np.full(8 * RATE, np.nan, "<f4").tobytes())
    assert run({**tracks, "tracks": {"bass": str(path)}})[1][-1]["code"] == "bad_audio"
    assert run({**tracks, "tracks": {"../bass": str(path)}})[1][-1]["code"] == "bad_job"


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


# --------------------------------------------------------------------------
# Choosing where to run, with a stand-in for PyTorch and its GPUs


def gpu(name, memory=8, built_in=False, chip=""):
    return SimpleNamespace(name=name, total_memory=memory << 30, is_integrated=built_in, is_integrated_gpu=built_in, gcnArchName=chip)


@pytest.fixture
def machine(monkeypatch):
    """Returns a function that installs GPUs. Those named "broken" fail when tried."""

    def install(cuda=(), xpu=(), hip=None, mac=False, chips=("gfx1100", "gfx1201"), packages=()):
        def kind(gpus):
            return SimpleNamespace(
                is_available=lambda: bool(gpus),
                device_count=lambda: len(gpus),
                get_device_properties=lambda index: gpus[index],
                get_arch_list=lambda: list(chips),
            )

        def version(package):
            import importlib.metadata

            if package not in packages:
                raise importlib.metadata.PackageNotFoundError(package)
            return "10.2.0"

        def try_out(device):
            name, _, index = device.partition(":")
            tried.append(device)
            return "it is broken" if "broken" in {"cuda": cuda, "xpu": xpu}[name][int(index)].name else ""

        tried = []
        torch = SimpleNamespace(
            cuda=kind(cuda),
            xpu=kind(xpu),
            version=SimpleNamespace(hip=hip),
            backends=SimpleNamespace(mps=SimpleNamespace(is_available=lambda: mac)),
        )
        monkeypatch.setitem(sys.modules, "torch", torch)
        monkeypatch.setattr("importlib.metadata.version", version)
        monkeypatch.setattr(separate, "try_out", try_out)
        return tried

    return install


def test_auto_uses_the_best_gpu(machine):
    machine()
    assert separate.pick_device("auto") == ("cpu", "the processor", [])
    machine(mac=True)
    assert separate.pick_device("auto")[0] == "mps"
    machine(cuda=[gpu("small", 4), gpu("large", 24)])
    assert separate.pick_device("auto") == ("cuda:1", "large", [])
    # A GPU inside the processor counts the computer's memory as its own.
    machine(xpu=[gpu("in the processor", 64, built_in=True), gpu("Arc", 12)])
    assert separate.pick_device("auto") == ("xpu:1", "Arc", [])
    machine(cuda=[gpu("a", 24), gpu("b", 24)])
    assert separate.pick_device("auto")[0] in ("cuda:0", "cuda:1")


def test_auto_passes_over_broken_gpus(machine):
    machine(cuda=[gpu("broken", 24), gpu("old", 4)])
    device, name, _ = separate.pick_device("auto")
    assert (device, name) == ("cuda:1", "old")
    machine(xpu=[gpu("broken Arc")])
    assert separate.pick_device("auto") == ("cpu", "the processor", ["broken Arc: it is broken"])


def test_amd_chips_without_support_are_not_even_tried(machine):
    radeon, ryzen = gpu("Radeon", 16, chip="gfx1100"), gpu("Ryzen", 32, built_in=True, chip="gfx1036:xnack-")
    packages = ("rocm-sdk-core", "rocm-sdk-device-gfx1100")
    tried = machine(cuda=[ryzen, radeon], hip="10.2", packages=packages)
    assert separate.pick_device("auto") == ("cuda:1", "Radeon", [])
    assert tried == ["cuda:1"]

    tried = machine(cuda=[ryzen], hip="10.2", packages=packages)
    device, _, problems = separate.pick_device("auto")
    assert device == "cpu" and "gfx1036" in problems[0] and tried == []

    newer = gpu("Radeon", 16, chip="gfx1201")
    tried = machine(cuda=[newer], hip="10.2", packages=packages)
    device, _, problems = separate.pick_device("auto")
    assert device == "cpu" and "installed without support" in problems[0] and tried == []
    # An environment that someone else made may have ROCm in one piece.
    machine(cuda=[newer], hip="10.2")
    assert separate.pick_device("auto")[0] == "cuda:0"


def test_a_gpu_that_was_asked_for_is_not_replaced(machine):
    machine(xpu=[gpu("Arc")], mac=True)
    assert separate.pick_device("xpu")[0] == "xpu:0"
    assert separate.pick_device("cpu")[0] == "cpu"
    assert separate.pick_device("mps")[0] == "mps"
    with pytest.raises(separate.JobError, match="no GPU for cuda"):
        separate.pick_device("cuda")
    machine(cuda=[gpu("broken")])
    with pytest.raises(separate.JobError, match="it is broken") as caught:
        separate.pick_device("cuda")
    assert caught.value.code == "no_gpu"


def test_trying_out_a_device():
    assert separate.try_out("cpu") == ""
    assert separate.try_out("cuda:77") != ""


def test_reports_the_device_as_json():
    process = subprocess.run([sys.executable, "-I", str(SCRIPT), "devices", "cpu"], capture_output=True, text=True, timeout=120)
    assert process.returncode == 0, process.stderr
    assert json.loads(process.stdout) == {"type": "devices", "device": "the processor", "problems": []}


def test_reports_a_missing_gpu(job):
    job["device"] = "cuda"
    import torch

    if torch.cuda.is_available():
        pytest.skip("this machine has one")
    code, messages, _ = run(job)
    assert code == 1 and messages[-1] == {"type": "error", "code": "no_gpu"}


def test_announces_a_gpu_before_trying_it(job, monkeypatch):
    """The parent has to know about it in case that crashes this process."""
    said = []
    monkeypatch.setattr(separate, "emit", lambda kind, **fields: said.append((kind, fields)))
    monkeypatch.setattr(separate, "load_model", lambda job: None)

    def crash(requested):
        raise SystemExit

    monkeypatch.setattr(separate, "pick_device", crash)
    with pytest.raises(SystemExit):
        separate.separate(separate.Job.parse(json.dumps(job | {"device": "auto"})))
    assert said[-1] == ("device", {"gpu": True})
