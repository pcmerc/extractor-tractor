package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"golang.org/x/term"

	"github.com/pcmerc/extractor-tractor/internal/catalog"
	"github.com/pcmerc/extractor-tractor/internal/media"
	"github.com/pcmerc/extractor-tractor/internal/sandbox"
	"github.com/pcmerc/extractor-tractor/internal/setup"
)

func cmdSetup(ctx context.Context, args []string) error {
	flags := newFlags("setup", "[options]", "Install the AI engine on this machine. Not needed when you use a remote engine or the Docker images.")
	dir := flags.String("engine-dir", filepath.Join(defaultDir(), "engine"), "`folder` to install to")
	python := flags.String("python", "", "Python `program` (3.11 to 3.14) to build the environment with")
	models := flags.String("models", catalog.Default, "comma-separated `models` to download, or \"all\": "+strings.Join(catalog.IDs(), ", "))
	cpu := flags.Bool("cpu", runtime.GOOS == "windows", "on Linux and Windows, install a much smaller PyTorch that can't use a GPU")
	only := flags.Bool("models-only", false, "download models without installing the Python environment")
	if err := noArguments(flags, args); err != nil {
		return err
	}
	if *cpu && runtime.GOOS == "darwin" {
		return errors.New("-cpu is for Linux and Windows; the Mac version is small already")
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
		if *python == "" {
			if *python, err = setup.FindPython(ctx); err != nil {
				return err
			}
		} else if err := setup.CheckPython(ctx, *python); err != nil {
			return err
		}
		if err := setup.InstallPython(ctx, *python, folder, *cpu, os.Stderr); err != nil {
			return err
		}
	}
	terminal := term.IsTerminal(int(os.Stderr.Fd()))
	for _, model := range chosen {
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
	fmt.Fprintln(os.Stderr, "Ready. Try: extractor-tractor separate SONG.mp3")
	return nil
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
		report("Python environment", setup.CheckEngine(ctx, python), python)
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
