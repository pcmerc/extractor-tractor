// Package enginetest provides a stand-in for Python and Demucs, so that tests
// run the real engine, sandbox and ffmpeg without any model weights.
package enginetest

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/catalog"
	"github.com/pcmerc/extractor-tractor/internal/engine"
	"github.com/pcmerc/extractor-tractor/internal/sandbox"
)

const flag = "__fakepython"

// Main is a TestMain body that lets the test binary also act as the sandbox
// shim and as the fake interpreter.
func Main(m *testing.M) {
	sandbox.MaybeRunChild()
	if len(os.Args) > 2 && os.Args[1] == flag {
		os.Exit(fake(os.Args[2]))
	}
	os.Exit(m.Run())
}

// Modes for New.
const (
	Works = "works"
	Hangs = "hangs"
	Fails = "fails"
	OOM   = "oom"
	Lies  = "lies" // reports a stem that the model does not have
)

func fake(mode string) int {
	var job struct {
		Mix, Out string
		Sources  []string
	}
	line, _ := bufio.NewReader(os.Stdin).ReadBytes('\n')
	if json.Unmarshal(line, &job) != nil {
		return 2
	}
	fmt.Println(`{"type":"progress","stage":"loading","fraction":0}`)
	fmt.Println(`noise from a library`)
	fmt.Println(`{"type":"progress","stage":"separating","fraction":0.5}`)
	switch mode {
	case Hangs:
		time.Sleep(time.Minute)
	case Fails:
		fmt.Fprintln(os.Stderr, "Traceback: secret internal detail")
		fmt.Println(`{"type":"error","code":"separation_failed"}`)
		return 1
	case OOM:
		fmt.Println(`{"type":"error","code":"out_of_memory"}`)
		return 1
	}
	data, err := os.ReadFile(job.Mix)
	if err != nil {
		return 2
	}
	var stems []engine.Stem
	for i, name := range job.Sources {
		if os.WriteFile(filepath.Join(job.Out, name+".f32"), data, 0o600) != nil {
			return 2
		}
		if mode == Lies && i == 0 {
			name = "../../evil"
		}
		level := -6.0
		if name == "piano" {
			level = -58
		}
		stems = append(stems, engine.Stem{Name: name, LevelDB: level})
	}
	json.NewEncoder(os.Stdout).Encode(map[string]any{"type": "result", "stems": stems, "bpm": 120, "first_beat": 0.25})
	return 0
}

// New returns a local engine that runs the fake interpreter.
func New(t *testing.T, mode string) *engine.Local {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	python := filepath.Join(dir, "python")
	script := fmt.Sprintf("#!/bin/sh\nexec '%s' %s %s\n", self, flag, mode)
	if err := os.WriteFile(python, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, model := range catalog.Models {
		for _, file := range model.Files {
			os.WriteFile(filepath.Join(dir, file.Name), nil, 0o600)
		}
	}
	local, err := engine.NewLocal(python, dir, t.TempDir(), "cpu", 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { local.Close() })
	return local
}

// Song creates a short audio file and returns its path.
func Song(t *testing.T, ext string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "song."+ext)
	cmd := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=440:d=3", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("ffmpeg: %v %s", err, out)
	}
	return path
}
