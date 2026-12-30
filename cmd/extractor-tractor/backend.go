package main

import (
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"

	"github.com/pcmerc/extractor-tractor/internal/engine"
	"github.com/pcmerc/extractor-tractor/internal/setup"
)

// localOptions describe an engine on this machine.
type localOptions struct {
	dir, python, device, work string
	parallel                  int
}

func (o *localOptions) add(flags *flag.FlagSet) {
	flags.StringVar(&o.dir, "engine-dir", filepath.Join(defaultDir(), "engine"), "`folder` where setup installed the engine")
	flags.StringVar(&o.python, "python", "", "Python `program` that has Demucs, instead of the one setup installed")
	flags.StringVar(&o.device, "device", "auto", "where to run the model: auto, cpu, cuda (NVIDIA and AMD), xpu (Intel) or mps (Mac)")
	flags.StringVar(&o.work, "work-dir", "", "`folder` for temporary files, about 200 MB per minute of music")
}

func (o *localOptions) open() (*engine.Local, error) {
	if !slices.Contains(engine.Devices, o.device) {
		return nil, fmt.Errorf("-device must be one of %s", strings.Join(engine.Devices, ", "))
	}
	python := o.python
	if python == "" {
		python = setup.Python(o.dir)
	}
	return engine.NewLocal(engine.Settings{
		Python: python, ModelDir: setup.Models(o.dir), CacheDir: filepath.Join(o.dir, "cache"),
		WorkDir: o.work, Device: o.device, Parallel: o.parallel,
	})
}

// warnWithoutBars tells people who installed the engine with an older version what they
// are missing.
func warnWithoutBars(local *engine.Local) {
	if local.LacksBars() {
		slog.Warn("songs will come without bars, because their model isn't here yet; the setup command downloads it")
	}
}

// backendOptions choose between a local and a remote engine.
type backendOptions struct {
	localOptions
	backend, tokenFile string
	insecure           bool
}

func (o *backendOptions) add(flags *flag.FlagSet) {
	flags.StringVar(&o.backend, "backend", "local", "separation engine: \"local\", or the `address` of a remote one such as https://gpu-box:9443")
	flags.StringVar(&o.tokenFile, "backend-token-file", "", "`file` with the remote engine's token")
	flags.BoolVar(&o.insecure, "backend-insecure", false, "allow an unencrypted http address on another machine (private networks only)")
	o.localOptions.add(flags)
}

// open returns the engine and a function that cleans up after it.
func (o *backendOptions) open() (engine.Backend, func(), error) {
	if o.backend == "local" || o.backend == "" {
		local, err := o.localOptions.open()
		if err != nil {
			return nil, nil, err
		}
		warnWithoutBars(local)
		return local, func() { local.Close() }, nil
	}
	if o.tokenFile == "" {
		return nil, nil, errors.New("a remote engine needs -backend-token-file")
	}
	token, err := readSecret(o.tokenFile)
	if err != nil {
		return nil, nil, err
	}
	remote, err := engine.NewRemote(o.backend, token, o.insecure)
	return remote, func() {}, err
}
