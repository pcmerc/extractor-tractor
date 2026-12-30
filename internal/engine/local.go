package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/catalog"
	"github.com/pcmerc/extractor-tractor/internal/media"
	"github.com/pcmerc/extractor-tractor/internal/music"
	"github.com/pcmerc/extractor-tractor/internal/sandbox"
	"github.com/pcmerc/extractor-tractor/worker"
)

// Devices are the places where a model can run.
var Devices = []string{
	"auto", // the best GPU that works, or else the processor
	"cpu",  // the processor
	"cuda", // an NVIDIA or AMD GPU; PyTorch has the same name for both
	"xpu",  // an Intel GPU
	"mps",  // the GPU in a Mac
}

// Settings describe a local engine.
type Settings struct {
	Python   string // interpreter that has Demucs installed
	ModelDir string // where the weights files are
	CacheDir string // where GPU drivers keep what they compiled; it must be private to this user
	WorkDir  string // scratch space; empty means the system default
	Device   string // one of Devices
	Parallel int    // how many songs to work on at once; at least one
}

// Local separates songs on this machine.
type Local struct {
	Settings
	tools  media.Tools
	script string
	slots  chan struct{}
}

// NewLocal prepares a local engine. Close must be called to clean up.
func NewLocal(settings Settings) (*Local, error) {
	tools, err := media.Find()
	if err != nil {
		return nil, &Error{Code: CodeNotReady, Cause: err}
	}
	for _, path := range []*string{&settings.Python, &settings.ModelDir, &settings.CacheDir, &settings.WorkDir} {
		if *path == "" {
			continue
		}
		if *path, err = filepath.Abs(*path); err != nil {
			return nil, err
		}
	}
	// The script ships inside this binary. A private directory keeps other
	// users of this machine from swapping it.
	dir, err := os.MkdirTemp(settings.WorkDir, "extractor-engine-")
	if err != nil {
		return nil, err
	}
	script := filepath.Join(dir, "separate.py")
	if err := os.CopyFS(dir, worker.Scripts); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	// Without a place to keep compiled GPU code, as in a read-only container,
	// it at least lasts as long as this engine.
	if settings.CacheDir == "" || !writable(settings.CacheDir) {
		settings.CacheDir = filepath.Join(dir, "cache")
		if err := os.Mkdir(settings.CacheDir, 0o700); err != nil {
			os.RemoveAll(dir)
			return nil, err
		}
	}
	return &Local{Settings: settings, tools: tools, script: script, slots: make(chan struct{}, max(settings.Parallel, 1))}, nil
}

// writable creates a private folder, if necessary, and tries to write to it.
func writable(dir string) bool {
	if os.MkdirAll(dir, 0o700) != nil {
		return false
	}
	probe, err := os.MkdirTemp(dir, ".probe-")
	return err == nil && os.Remove(probe) == nil
}

// Close removes the engine's temporary files.
func (l *Local) Close() error { return os.RemoveAll(filepath.Dir(l.script)) }

// Check implements Backend.
func (l *Local) Check(context.Context) error {
	if _, err := os.Stat(l.Python); err != nil {
		return fail(CodeNotReady, "Python environment not found at %s; run the setup command", l.Python)
	}
	for _, model := range catalog.Models {
		if l.has(model) {
			return nil
		}
	}
	return fail(CodeNotReady, "no model weights in %s; run the setup command", l.ModelDir)
}

func (l *Local) has(model catalog.Model) bool {
	for _, file := range model.Files {
		if _, err := os.Stat(filepath.Join(l.ModelDir, file.Name)); err != nil {
			return false
		}
	}
	return true
}

// weights is how the script is told about a file with weights.
type weights struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

func (l *Local) weights(file catalog.File) weights {
	return weights{filepath.Join(l.ModelDir, file.Name), file.SHA256}
}

// bars are the weights for finding out where bars begin, or nil if they are missing.
// Songs then come without bars.
func (l *Local) bars() *weights {
	if !l.has(catalog.Bars) {
		return nil
	}
	file := l.weights(catalog.Bars.Files[0])
	return &file
}

// analysis is the version of what this engine finds out. Without the model for bars it
// is the one from before there were bars, so that songs can still get them later.
func (l *Local) analysis() int {
	if l.bars() == nil {
		return Analysis - 1
	}
	return Analysis
}

// LacksBars reports whether songs will come without bars, because setup was last run
// for a version that didn't look for them.
func (l *Local) LacksBars() bool { return l.Check(context.Background()) == nil && l.bars() == nil }

// Separate implements Backend.
func (l *Local) Separate(ctx context.Context, req Request, progress func(Progress)) (Result, error) {
	if !l.has(req.Model) {
		return Result{}, fail(CodeNotReady, "weights for model %s are not downloaded; run the setup command", req.Model.ID)
	}
	input, err := filepath.Abs(req.Input)
	if err != nil {
		return Result{}, err
	}
	outDir, err := filepath.Abs(req.OutDir)
	if err != nil {
		return Result{}, err
	}

	plain := req.Model.ID == Plain.ID
	if !plain { // converting is quick and needs little memory
		done, err := l.slot(ctx)
		if err != nil {
			return Result{}, err
		}
		defer done()
	}
	decoded, separated, clean, err := l.workspace()
	if err != nil {
		return Result{}, err
	}
	defer clean()

	progress(Progress{StageDecoding, 0})
	mix := filepath.Join(decoded, "mix.f32")
	duration, err := l.tools.Decode(ctx, input, mix, req.MaxDuration)
	if err != nil {
		return Result{}, decodeError(ctx, err)
	}

	var result Result
	var triedGPU bool
	if plain {
		result.Stems = []Stem{{Name: Plain.Stems[0]}}
		err = os.Rename(mix, filepath.Join(separated, Plain.Stems[0]+".f32"))
	} else {
		result, triedGPU, err = l.runModel(ctx, req.Model, l.Device, mix, separated, duration, progress)
	}
	if err != nil && triedGPU && l.Device == "auto" && ctx.Err() == nil && Code(err) != CodeTimeout {
		// A song may need more memory than the GPU has, and some drivers crash.
		slog.Warn("the GPU failed; trying again on the processor", "error", err)
		result, _, err = l.runModel(ctx, req.Model, "cpu", mix, separated, duration, progress)
	}
	if err != nil {
		return Result{}, err
	}
	result.Seconds = duration.Seconds()
	os.Remove(mix)
	if err := l.encode(ctx, separated, outDir, result.tracks(req.Model), req.Formats, progress); err != nil {
		return Result{}, err
	}
	return result, nil
}

// slot waits for its turn to use the machine. The function it returns ends that.
func (l *Local) slot(ctx context.Context) (done func(), err error) {
	select {
	case l.slots <- struct{}{}:
		return func() { <-l.slots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// workspace creates two folders for one song, and a function that removes them.
// ffmpeg may write to its own folder only, so that even a hijacked decoder cannot
// touch the script or another stage's files.
func (l *Local) workspace() (decoded, separated string, clean func(), err error) {
	work, err := os.MkdirTemp(filepath.Dir(l.script), "job-")
	if err != nil {
		return "", "", nil, fail(CodeFailed, "create work directory: %w", err)
	}
	decoded, separated = filepath.Join(work, "decoded"), filepath.Join(work, "separated")
	for _, dir := range []string{decoded, separated} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			os.RemoveAll(work)
			return "", "", nil, fail(CodeFailed, "create work directory: %w", err)
		}
	}
	return decoded, separated, func() { os.RemoveAll(work) }, nil
}

// encode turns the raw samples of tracks into files for the user.
func (l *Local) encode(ctx context.Context, from, to string, tracks []string, formats []media.Format, progress func(Progress)) error {
	total := float64(max(len(tracks)*len(formats), 1))
	done := 0.0
	for _, name := range tracks {
		raw := filepath.Join(from, name+".f32")
		for _, format := range formats {
			progress(Progress{StageEncoding, done / total})
			if err := l.tools.Encode(ctx, raw, filepath.Join(to, name+"."+format.Ext), format); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return fail(CodeFailed, "encode %s: %w", name, err)
			}
			done++
		}
		os.Remove(raw)
	}
	progress(Progress{StageEncoding, 1})
	return nil
}

func decodeError(ctx context.Context, err error) error {
	code := CodeFailed
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, media.ErrUnsupported):
		code = CodeUnsupported
	case errors.Is(err, media.ErrNoAudio):
		code = CodeNoAudio
	case errors.Is(err, media.ErrTooLong):
		code = CodeTooLong
	case errors.Is(err, media.ErrTooShort):
		code = CodeTooShort
	}
	return &Error{Code: code, Cause: err}
}

// Settings that help Python find a GPU. Nothing else is passed on.
var passThrough = []string{
	"PATH", "LD_LIBRARY_PATH", "OMP_NUM_THREADS", "SYSTEMROOT",
	"CUDA_VISIBLE_DEVICES", "NVIDIA_VISIBLE_DEVICES", "NVIDIA_DRIVER_CAPABILITIES",
	"HIP_VISIBLE_DEVICES", "ROCR_VISIBLE_DEVICES", "HSA_OVERRIDE_GFX_VERSION", // AMD
	"ONEAPI_DEVICE_SELECTOR", "ZE_AFFINITY_MASK", // Intel
}

// command prepares to run the script, with dir as its place for temporary files.
func (l *Local) command(ctx context.Context, dir string, args ...string) *exec.Cmd {
	// -I ignores the user's Python settings and never imports from the current
	// directory; -B leaves no cache files behind.
	cmd := exec.CommandContext(ctx, l.Python, append([]string{"-I", "-B", l.script}, args...)...)
	cmd.Dir = dir
	// GPU drivers compile code for the chip, which can take minutes, and keep
	// the result somewhere below the home folder. Intel's needs to be asked to.
	cmd.Env = []string{
		"HOME=" + l.CacheDir, "TMPDIR=" + dir, "LANG=C.UTF-8", "PYTHONUTF8=1",
		"HF_HUB_OFFLINE=1", "PYTORCH_ENABLE_MPS_FALLBACK=1", "SYCL_CACHE_PERSISTENT=1",
	}
	if runtime.GOOS == "windows" {
		cmd.Env = append(cmd.Env, "APPDATA="+l.CacheDir, "LOCALAPPDATA="+l.CacheDir, "TEMP="+dir, "TMP="+dir)
	}
	for _, name := range passThrough {
		if value, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+value)
		}
	}
	cmd.WaitDelay = 5 * time.Second
	sandbox.KillGroupOnCancel(cmd)
	return cmd
}

// Processor is what FindDevice returns when no GPU can be used.
const Processor = "the processor"

// FindDevice tries out the GPUs and reports where songs will be separated, and
// what is wrong with GPUs that can't be used.
func (l *Local) FindDevice(ctx context.Context) (device string, problems []string, err error) {
	device, problems, err = l.findDevice(ctx, l.Device)
	if err != nil && l.Device == "auto" && ctx.Err() == nil {
		// As in Separate: a crash may be the fault of a GPU driver.
		var failure error
		if device, _, failure = l.findDevice(ctx, "cpu"); failure == nil {
			return device, []string{fmt.Sprintf("trying it out failed: %v", errors.Unwrap(err))}, nil
		}
	}
	return device, problems, err
}

func (l *Local) findDevice(ctx context.Context, wanted string) (device string, problems []string, err error) {
	dir, err := os.MkdirTemp(filepath.Dir(l.script), "devices-")
	if err != nil {
		return "", nil, err
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	cmd := l.command(ctx, dir, "devices", wanted)
	stderr := &tail{limit: 2 << 10}
	cmd.Stderr = stderr
	out, err := cmd.Output()
	for line := range bytes.Lines(out) {
		var message struct {
			Type     string   `json:"type"`
			Device   string   `json:"device"`
			Problems []string `json:"problems"`
		}
		if json.Unmarshal(line, &message) == nil && message.Type == "devices" {
			device, problems = message.Device, message.Problems
		}
	}
	if err != nil || device == "" {
		return "", nil, fail(CodeNotReady, "Python: %v: %s", err, stderr)
	}
	return device, problems, nil
}

// runModel also reports whether it got as far as trying a GPU.
func (l *Local) runModel(ctx context.Context, model catalog.Model, device, mix, out string, duration time.Duration, progress func(Progress)) (_ Result, triedGPU bool, _ error) {
	job := struct {
		Mix     string      `json:"mix"`
		Out     string      `json:"out"`
		Weights []weights   `json:"weights"`
		Blend   [][]float64 `json:"blend"`
		Sources []string    `json:"sources"`
		Device  string      `json:"device"`
		Shifts  int         `json:"shifts"`
		Bars    *weights    `json:"bars"`
	}{Mix: mix, Out: out, Blend: model.Blend, Sources: model.Stems, Device: device, Shifts: 1, Bars: l.bars()}
	for _, file := range model.Files {
		job.Weights = append(job.Weights, l.weights(file))
	}
	// Generous: a slow CPU with the best model needs several times real time.
	return l.runScript(ctx, job, model, out, 10*time.Minute+40*duration, progress)
}

// runScript has the script do a job, whose results go into out.
func (l *Local) runScript(ctx context.Context, job any, model catalog.Model, out string, limit time.Duration, progress func(Progress)) (_ Result, triedGPU bool, _ error) {
	line, err := json.Marshal(job)
	if err != nil {
		return Result{}, triedGPU, err
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()

	cmd := l.command(ctx, out)
	stderr := &tail{limit: 8 << 10}
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Result{}, triedGPU, fail(CodeFailed, "%w", err)
	}
	// Kept open until the end: the script exits if this pipe closes, so it
	// cannot outlive this process.
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return Result{}, triedGPU, fail(CodeFailed, "%w", err)
	}
	if err := cmd.Start(); err != nil {
		return Result{}, triedGPU, fail(CodeNotReady, "start Python: %w", err)
	}
	stdin.Write(append(line, '\n'))

	var result *Result
	code := CodeFailed
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(nil, maxResult)
	for scanner.Scan() {
		var message struct {
			Type      string          `json:"type"`
			Stage     string          `json:"stage"`
			Fraction  float64         `json:"fraction"`
			Code      string          `json:"code"`
			Stems     []Stem          `json:"stems"`
			BPM       *float64        `json:"bpm"`
			FirstBeat *float64        `json:"first_beat"`
			Beats     []float64       `json:"beats"`
			Bars      *music.Bars     `json:"bars"`
			Key       *music.Key      `json:"key"`
			Chords    []music.Chord   `json:"chords"`
			Sections  []music.Section `json:"sections"`
			Parts     []Stem          `json:"parts"`
			Unsplit   string          `json:"unsplit"`
			Tuning    *int            `json:"tuning"`
			GPU       bool            `json:"gpu"`
		}
		if json.Unmarshal(scanner.Bytes(), &message) != nil {
			continue // a library printed something of its own
		}
		switch message.Type {
		case "progress":
			if message.Stage == StageLoading || message.Stage == StageSeparating || message.Stage == StageAnalysing {
				progress(Progress{message.Stage, min(max(message.Fraction, 0), 1)})
			}
		case "device":
			triedGPU = message.GPU
		case "error":
			switch message.Code {
			case "out_of_memory":
				code = CodeMemory
			case "bad_weights", "no_gpu":
				code = CodeNotReady
			}
		case "result":
			result = &Result{Analysis: l.analysis(), Stems: message.Stems, Key: message.Key, Chords: message.Chords, Sections: message.Sections, Parts: message.Parts, Unsplit: message.Unsplit, Tuning: message.Tuning}
			if message.BPM != nil && message.FirstBeat != nil {
				result.BPM, result.FirstBeat, result.Beats, result.Bars = *message.BPM, *message.FirstBeat, message.Beats, message.Bars
			}
		}
	}
	err = cmd.Wait()
	stdin.Close()
	switch {
	case parent.Err() != nil:
		return Result{}, triedGPU, parent.Err()
	case ctx.Err() != nil:
		return Result{}, triedGPU, fail(CodeTimeout, "stopped after %v", limit)
	case err != nil || result == nil:
		if strings.Contains(fmt.Sprint(err), "signal: killed") {
			code = CodeMemory // the kernel's out-of-memory killer
		}
		return Result{}, triedGPU, fail(code, "Python: %v: %s", err, stderr)
	}
	if err := result.validate(model); err != nil {
		return Result{}, triedGPU, fail(CodeFailed, "%w", err)
	}
	return *result, triedGPU, nil
}

// tail keeps the last limit bytes written to it: Python errors end with the
// part that matters.
type tail struct {
	data  []byte
	limit int
}

func (t *tail) Write(p []byte) (int, error) {
	t.data = append(t.data, p...)
	if extra := len(t.data) - t.limit; extra > 0 {
		t.data = append(t.data[:0], t.data[extra:]...)
	}
	return len(p), nil
}

func (t *tail) String() string { return strings.TrimSpace(string(t.data)) }
