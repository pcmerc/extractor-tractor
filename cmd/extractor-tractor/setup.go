package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"golang.org/x/term"

	"github.com/pcmerc/extractor-tractor/internal/catalog"
	"github.com/pcmerc/extractor-tractor/internal/engine"
	"github.com/pcmerc/extractor-tractor/internal/media"
	"github.com/pcmerc/extractor-tractor/internal/sandbox"
	"github.com/pcmerc/extractor-tractor/internal/setup"
)

func cmdSetup(ctx context.Context, args []string) error {
	flags := newFlags("setup", "[options]", "Install the AI engine on this machine. Not needed when you use a remote engine or the Docker images.")
	dir := flags.String("engine-dir", filepath.Join(defaultDir(), "engine"), "`folder` to install to")
	python := flags.String("python", "", "Python `program` (3.11 to 3.14) to build the environment with")
	models := flags.String("models", catalog.Default, "comma-separated `models` to download, or \"all\": "+strings.Join(catalog.IDs(), ", "))
	gpu := flags.String("gpu", "", "`kind` of GPU to install for: "+strings.Join(append([]string{setup.Auto}, setup.Builds(runtime.GOOS, runtime.GOARCH)...), ", ")+
		"; by default the same as last time, or auto, which looks at this machine")
	chips := flags.String("amd-chips", "", "comma-separated AMD `chips` to install for, such as gfx1100, instead of those in this machine")
	cpu := flags.Bool("cpu", false, "the same as -gpu none: much smaller, but can't use a GPU")
	only := flags.Bool("models-only", false, "download models without installing the Python environment")
	if err := noArguments(flags, args); err != nil {
		return err
	}
	if *cpu {
		if *gpu != "" && *gpu != setup.None {
			return errors.New("-cpu and -gpu contradict each other")
		}
		*gpu = setup.None
	}
	folder, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	var chosen []catalog.Model
	for name := range strings.SplitSeq(*models, ",") {
		if name = strings.TrimSpace(name); name == "all" {
			chosen = catalog.Models
			break
		}
		model, ok := catalog.Find(name)
		if !ok {
			return fmt.Errorf("unknown model %q: use %s, or all", name, strings.Join(catalog.IDs(), ", "))
		}
		if !slices.ContainsFunc(chosen, func(m catalog.Model) bool { return m.ID == model.ID }) {
			chosen = append(chosen, model)
		}
	}

	if !*only {
		build, note, err := setup.Choose(*gpu, splitList(*chips), folder)
		if err != nil {
			return err
		}
		if note != "" {
			fmt.Fprintln(os.Stderr, note)
		}
		if *python == "" {
			if *python, err = setup.FindPython(ctx); err != nil {
				return err
			}
		} else if err := setup.CheckPython(ctx, *python); err != nil {
			return err
		}
		if err := setup.InstallPython(ctx, *python, folder, build, os.Stderr); err != nil {
			return err
		}
	}
	terminal := term.IsTerminal(int(os.Stderr.Fd()))
	for _, model := range append(slices.Clone(chosen), catalog.Bars) {
		fmt.Fprintf(os.Stderr, "Model %s (%s)\n", model.ID, model.Label)
		last := int64(-1)
		err := setup.InstallModel(ctx, model, setup.Models(folder), func(done, total int64) {
			if percent := done * 100 / max(total, 1); terminal && percent != last {
				last = percent
				fmt.Fprintf(os.Stderr, "\r  %3d%% of %d MB", percent, total>>20)
			}
		})
		if last >= 0 {
			fmt.Fprintln(os.Stderr)
		}
		if err != nil {
			return err
		}
	}
	if _, err := media.Find(); err != nil {
		return fmt.Errorf("the engine is installed, but ffmpeg is missing: %w", err)
	}
	if !*only {
		options := localOptions{dir: folder, device: "auto"}
		local, err := options.open()
		if err != nil {
			return err
		}
		defer local.Close()
		device, notes, err := options.findDevice(ctx, local)
		if err != nil {
			return err
		}
		for _, note := range notes {
			fmt.Fprintln(os.Stderr, "Note:", note)
		}
		fmt.Fprintf(os.Stderr, "Songs will be separated on %s.\n", device)
	}
	fmt.Fprintln(os.Stderr, "Ready. Try: extractor-tractor separate SONG.mp3")
	return nil
}

// splitList splits a list at commas, without empty entries.
func splitList(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ' ' })
}

// findDevice tries out where songs will be separated. The notes are about GPUs
// that should work but don't.
func (o *localOptions) findDevice(ctx context.Context, local *engine.Local) (device string, notes []string, err error) {
	device, notes, err = local.FindDevice(ctx)
	if err != nil || o.python != "" || o.device != "auto" || device != engine.Processor {
		return device, notes, err
	}
	switch build, _ := setup.Installed(o.dir); build.GPU {
	case setup.NVIDIA:
		notes = append(notes, "the engine is installed for NVIDIA GPUs, but can't use one; check that the NVIDIA driver is installed and not too old")
	case setup.AMD:
		notes = append(notes, "the engine is installed for "+build.String()+", but can't use one; check that this user may use /dev/kfd and /dev/dri, usually as a member of the groups render and video")
	case setup.Intel:
		notes = append(notes, "the engine is installed for Intel GPUs, but can't use one; check that Intel's driver with Level Zero is installed (on Ubuntu: libze1 and libze-intel-gpu1) and that this user may use /dev/dri, usually as a member of the group render")
	}
	return device, notes, nil
}

// logDevice tells the operator of a service what it runs on. This takes a few
// seconds, so the service doesn't wait for it.
func (o *localOptions) logDevice(ctx context.Context, local *engine.Local) {
	device, notes, err := o.findDevice(ctx, local)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		slog.Error("songs can't be separated", "error", err)
		return
	}
	for _, note := range notes {
		slog.Warn("a GPU can't be used", "reason", note)
	}
	slog.Info("songs are separated on " + device)
}

func cmdDoctor(ctx context.Context, args []string) error {
	flags := newFlags("doctor", "[options]", "Check that everything needed is in place.")
	var backend backendOptions
	backend.add(flags)
	if err := noArguments(flags, args); err != nil {
		return err
	}
	bad := false
	report := func(name string, err error, good string) {
		if err != nil {
			bad = true
			fmt.Printf("FAIL  %s: %v\n", name, err)
			return
		}
		fmt.Printf("ok    %s: %s\n", name, good)
	}
	if sandbox.Enforced() {
		report("ffmpeg sandbox", nil, "file, network and resource limits")
	} else {
		fmt.Println("note  ffmpeg sandbox: this system lacks Landlock; ffmpeg runs with fewer restrictions, so use the Docker images for files from strangers")
	}
	if backend.backend == "local" {
		_, err := media.Find()
		report("ffmpeg", err, "found")
		python := backend.python
		if python == "" {
			python = setup.Python(backend.dir)
		}
		err = setup.CheckEngine(ctx, python)
		report("Python environment", err, python)
		if err == nil {
			var device string
			var notes []string
			local, err := backend.localOptions.open()
			if err == nil {
				defer local.Close()
				device, notes, err = backend.findDevice(ctx, local)
			}
			for _, note := range notes {
				fmt.Println("note  GPU:", note)
			}
			report("separating on", err, device)
		}
		if err := setup.VerifyModel(catalog.Bars, setup.Models(backend.dir)); errors.Is(err, os.ErrNotExist) {
			fmt.Println("note  finding bars: not downloaded; run the setup command to get chord charts without counting bars yourself")
		} else {
			report("finding bars", err, "intact")
		}
		installed := 0
		for _, model := range catalog.Models {
			err := setup.VerifyModel(model, setup.Models(backend.dir))
			if errors.Is(err, os.ErrNotExist) {
				fmt.Printf("note  model %s: not downloaded\n", model.ID)
				continue
			}
			installed++
			report("model "+model.ID, err, "intact")
		}
		if installed == 0 {
			report("models", errors.New("none downloaded; run the setup command"), "")
		}
	} else {
		remote, done, err := backend.open()
		if err == nil {
			defer done()
			err = remote.Check(ctx)
		}
		report("remote engine", err, "ready at "+backend.backend)
	}
	if bad {
		return errors.New("some checks failed")
	}
	return nil
}
