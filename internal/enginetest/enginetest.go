// Package enginetest provides a stand-in for Python and Demucs, so that tests
// run the real engine, sandbox and ffmpeg without any model weights.
package enginetest

import (
	"bufio"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/catalog"
	"github.com/pcmerc/extractor-tractor/internal/engine"
	"github.com/pcmerc/extractor-tractor/internal/music"
	"github.com/pcmerc/extractor-tractor/internal/sandbox"
)

const flag = "__fakepython"

// Main is a TestMain body that lets the test binary also act as the sandbox
// shim and as the fake interpreter.
func Main(m *testing.M) {
	sandbox.MaybeRunChild()
	if len(os.Args) > 2 && os.Args[1] == flag {
		os.Exit(fake(os.Args[2], os.Args[3:]))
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
	// Narrow can't split the guitar track.
	Narrow = "narrow"
	// These have a GPU, and the engine is allowed to use it.
	GPU        = "gpu"
	GPUCrashes = "gpu-crashes" // works on the processor only
)

func fake(mode string, args []string) int {
	if n := len(args); n > 1 && args[n-2] == "devices" {
		fmt.Println(`noise from a library`)
		if mode == GPUCrashes && args[n-1] != "cpu" {
			crash()
		}
		fmt.Printf("{\"type\":\"devices\",\"device\":\"Fake GPU for %s\",\"problems\":[\"Old GPU: too old\"]}\n", args[n-1])
		return 0
	}
	var job struct {
		Mix, Out, Device string
		Sources          []string
		Tracks           map[string]string
		Bars             *struct{ Path, SHA256 string }
	}
	line, _ := bufio.NewReader(os.Stdin).ReadBytes('\n')
	if json.Unmarshal(line, &job) != nil {
		return 2
	}
	if job.Tracks != nil { // an update
		fmt.Println(`{"type":"progress","stage":"analysing","fraction":0}`)
		job.Sources = slices.Sorted(maps.Keys(job.Tracks))
		job.Mix = job.Tracks[job.Sources[0]]
	}
	fmt.Println(`{"type":"progress","stage":"loading","fraction":0}`)
	fmt.Println(`noise from a library`)
	if job.Device == "auto" {
		fmt.Println(`{"type":"device","gpu":true}`)
	}
	fmt.Println(`{"type":"progress","stage":"separating","fraction":0.5}`)
	switch mode {
	case GPUCrashes:
		if job.Device != "cpu" {
			crash()
		}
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
		if job.Tracks == nil && os.WriteFile(filepath.Join(job.Out, name+".f32"), data, 0o600) != nil {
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
	var parts []engine.Stem
	unsplit := ""
	if slices.Contains(job.Sources, "guitar") {
		if mode == Narrow {
			unsplit = engine.UnsplitNarrow
		} else {
			for _, name := range []string{engine.GuitarMiddle, engine.GuitarSides} {
				if os.WriteFile(filepath.Join(job.Out, name+".f32"), data, 0o600) != nil {
					return 2
				}
				parts = append(parts, engine.Stem{Name: name, LevelDB: -9})
			}
		}
	}
	var bars *music.Bars
	if job.Bars != nil {
		bars = &music.Bars{Beats: 4, Starts: []int{1, 5}}
	}
	json.NewEncoder(os.Stdout).Encode(map[string]any{
		"type": "result", "bars": bars, "stems": stems, "parts": parts, "unsplit": unsplit, "bpm": 120, "first_beat": 0.25, "beats": []float64{0.25, 0.75, 1.25, 1.75, 2.25, 2.75},
		"key": music.Key{Root: 9, Minor: true}, "chords": []music.Chord{{Start: 0, Root: 9, Kind: music.Min}, {Start: 1.25, Root: 5, Kind: music.Maj}},
		"sections": []music.Section{{Start: 0, Kind: music.Intro}, {Start: 1, Kind: music.Verse}}, "tuning": -20,
	})
	return 0
}

// crash ends the process as a faulty driver might, without a word.
func crash() {
	self, _ := os.FindProcess(os.Getpid())
	self.Kill()
	time.Sleep(time.Minute)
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
	script := fmt.Sprintf("#!/bin/sh\nexec '%s' %s %s \"$@\"\n", self, flag, mode)
	if err := os.WriteFile(python, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, model := range append(slices.Clone(catalog.Models), catalog.Bars) {
		for _, file := range model.Files {
			os.WriteFile(filepath.Join(dir, file.Name), nil, 0o600)
		}
	}
	device := "cpu"
	if mode == GPU || mode == GPUCrashes {
		device = "auto"
	}
	local, err := engine.NewLocal(engine.Settings{
		Python: python, ModelDir: dir, CacheDir: filepath.Join(dir, "cache"), WorkDir: t.TempDir(), Device: device,
	})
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
