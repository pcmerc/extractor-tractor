package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/catalog"
	"github.com/pcmerc/extractor-tractor/internal/media"
	"github.com/pcmerc/extractor-tractor/internal/sandbox"
	"github.com/pcmerc/extractor-tractor/worker"
)

// Local separates songs on this machine.
type Local struct {
	Python   string // interpreter that has Demucs installed
	ModelDir string // where the weights files are
	WorkDir  string // scratch space; empty means the system default
	Device   string // auto, cpu, cuda or mps

	tools  media.Tools
	script string
	slots  chan struct{}
}

// NewLocal prepares a local engine that works on up to parallel songs at once.
// Close must be called to clean up.
func NewLocal(python, modelDir, workDir, device string, parallel int) (*Local, error) {
	tools, err := media.Find()
	if err != nil {
		return nil, &Error{Code: CodeNotReady, Cause: err}
	}
	if python, err = filepath.Abs(python); err != nil {
		return nil, err
	}
	if modelDir, err = filepath.Abs(modelDir); err != nil {
		return nil, err
	}
	if workDir != "" {
		if workDir, err = filepath.Abs(workDir); err != nil {
			return nil, err
		}
	}
	// The script ships inside this binary. A private directory keeps other
	// users of this machine from swapping it.
	dir, err := os.MkdirTemp(workDir, "extractor-engine-")
	if err != nil {
		return nil, err
	}
	script := filepath.Join(dir, "separate.py")
	if err := os.WriteFile(script, worker.Script, 0o600); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	return &Local{
		Python: python, ModelDir: modelDir, WorkDir: workDir, Device: device,
		tools: tools, script: script, slots: make(chan struct{}, max(parallel, 1)),
	}, nil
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

	select {
	case l.slots <- struct{}{}:
		defer func() { <-l.slots }()
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}

	work, err := os.MkdirTemp(filepath.Dir(l.script), "job-")
	if err != nil {
		return Result{}, fail(CodeFailed, "create work directory: %w", err)
	}
	defer os.RemoveAll(work)

	// ffmpeg may write to its own folder only, so that even a hijacked decoder
	// cannot touch the script or another stage's files.
	decoded, separated := filepath.Join(work, "decoded"), filepath.Join(work, "separated")
	for _, dir := range []string{decoded, separated} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			return Result{}, fail(CodeFailed, "create work directory: %w", err)
		}
	}

	progress(Progress{StageDecoding, 0})
	mix := filepath.Join(decoded, "mix.f32")
	duration, err := l.tools.Decode(ctx, input, mix, req.MaxDuration)
	if err != nil {
		return Result{}, decodeError(ctx, err)
	}

	result, err := l.runModel(ctx, req.Model, mix, separated, duration, progress)
	if err != nil {
		return Result{}, err
	}
	result.Seconds = duration.Seconds()
	os.Remove(mix)

	total := float64(len(req.Model.Stems) * len(req.Formats))
	done := 0.0
	for _, stem := range req.Model.Stems {
		raw := filepath.Join(separated, stem+".f32")
		for _, format := range req.Formats {
			progress(Progress{StageEncoding, done / total})
			if err := l.tools.Encode(ctx, raw, filepath.Join(outDir, stem+"."+format.Ext), format); err != nil {
				if ctx.Err() != nil {
					return Result{}, ctx.Err()
				}
				return Result{}, fail(CodeFailed, "encode %s: %w", stem, err)
			}
			done++
		}
		os.Remove(raw)
	}
	progress(Progress{StageEncoding, 1})
	return result, nil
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
	"PATH", "LD_LIBRARY_PATH", "CUDA_VISIBLE_DEVICES", "NVIDIA_VISIBLE_DEVICES", "NVIDIA_DRIVER_CAPABILITIES",
	"OMP_NUM_THREADS", "SYSTEMROOT",
}

func (l *Local) runModel(ctx context.Context, model catalog.Model, mix, out string, duration time.Duration, progress func(Progress)) (Result, error) {
	type weights struct {
		Path   string `json:"path"`
		SHA256 string `json:"sha256"`
	}
	job := struct {
		Mix     string      `json:"mix"`
		Out     string      `json:"out"`
		Weights []weights   `json:"weights"`
		Blend   [][]float64 `json:"blend"`
		Sources []string    `json:"sources"`
		Device  string      `json:"device"`
		Shifts  int         `json:"shifts"`
	}{Mix: mix, Out: out, Blend: model.Blend, Sources: model.Stems, Device: l.Device, Shifts: 1}
	for _, file := range model.Files {
		job.Weights = append(job.Weights, weights{filepath.Join(l.ModelDir, file.Name), file.SHA256})
	}
	line, err := json.Marshal(job)
	if err != nil {
		return Result{}, err
	}

	// Generous: a slow CPU with the best model needs several times real time.
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute+40*duration)
	defer cancel()

	// -I ignores the user's Python settings and never imports from the current
	// directory; -B leaves no cache files behind.
	cmd := exec.CommandContext(ctx, l.Python, "-I", "-B", l.script)
	cmd.Dir = out
	cmd.Env = []string{
		"HOME=" + out, "TMPDIR=" + out, "LANG=C.UTF-8", "PYTHONUTF8=1",
		"HF_HUB_OFFLINE=1", "PYTORCH_ENABLE_MPS_FALLBACK=1",
	}
	for _, name := range passThrough {
		if value, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+value)
		}
	}
	cmd.WaitDelay = 5 * time.Second
	sandbox.KillGroupOnCancel(cmd)

	stderr := &tail{limit: 8 << 10}
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Result{}, fail(CodeFailed, "%w", err)
	}
	// Kept open until the end: the script exits if this pipe closes, so it
	// cannot outlive this process.
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return Result{}, fail(CodeFailed, "%w", err)
	}
	if err := cmd.Start(); err != nil {
		return Result{}, fail(CodeNotReady, "start Python: %w", err)
	}
	stdin.Write(append(line, '\n'))

	var result *Result
	code := CodeFailed
	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() {
		var message struct {
			Type      string   `json:"type"`
			Stage     string   `json:"stage"`
			Fraction  float64  `json:"fraction"`
			Code      string   `json:"code"`
			Stems     []Stem   `json:"stems"`
			BPM       *float64 `json:"bpm"`
			FirstBeat *float64 `json:"first_beat"`
			Device    string   `json:"device"`
		}
		if json.Unmarshal(scanner.Bytes(), &message) != nil {
			continue // a library printed something of its own
		}
		switch message.Type {
		case "progress":
			if message.Stage == StageLoading || message.Stage == StageSeparating {
				progress(Progress{message.Stage, min(max(message.Fraction, 0), 1)})
			}
		case "error":
			switch message.Code {
			case "out_of_memory":
				code = CodeMemory
			case "bad_weights":
				code = CodeNotReady
			}
		case "result":
			result = &Result{Stems: message.Stems}
			if message.BPM != nil && message.FirstBeat != nil {
				result.BPM, result.FirstBeat = *message.BPM, *message.FirstBeat
			}
			slog.Debug("model finished", "device", message.Device)
		}
	}
	err = cmd.Wait()
	stdin.Close()
	switch {
	case parent.Err() != nil:
		return Result{}, parent.Err()
	case ctx.Err() != nil:
		return Result{}, fail(CodeTimeout, "stopped after %v", 10*time.Minute+40*duration)
	case err != nil || result == nil:
		if strings.Contains(fmt.Sprint(err), "signal: killed") {
			code = CodeMemory // the kernel's out-of-memory killer
		}
		return Result{}, fail(code, "Python: %v: %s", err, stderr)
	}
	if err := result.validate(model); err != nil {
		return Result{}, fail(CodeFailed, "%w", err)
	}
	return *result, nil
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
