// Package setup installs what a local engine needs: a private Python
// environment and the model weights. Everything it downloads is checked
// against hashes that are part of this program.
package setup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/catalog"
	"github.com/pcmerc/extractor-tractor/worker"
)

// Python returns the interpreter inside the environment under dir.
func Python(dir string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(dir, "venv", "Scripts", "python.exe")
	}
	return filepath.Join(dir, "venv", "bin", "python")
}

// Models returns the folder with the model weights under dir.
func Models(dir string) string { return filepath.Join(dir, "models") }

// FindPython looks for a Python that the dependencies support. Newer versions
// than those listed usually lack ready-made packages.
func FindPython(ctx context.Context) (string, error) {
	for _, name := range []string{"python3.13", "python3.12", "python3.14", "python3.11", "python3", "python"} {
		path, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		if CheckPython(ctx, path) == nil {
			return path, nil
		}
	}
	return "", errors.New("Python 3.11 to 3.14 is needed and was not found; install it from https://www.python.org or your package manager, or name it with -python")
}

// CheckPython reports why an interpreter can't be used.
func CheckPython(ctx context.Context, python string) error {
	const test = `import sys, venv, ensurepip; sys.exit(not (3, 11) <= sys.version_info[:2] <= (3, 14))`
	if out, err := exec.CommandContext(ctx, python, "-I", "-c", test).CombinedOutput(); err != nil {
		if len(out) > 0 {
			return fmt.Errorf("%s lacks the venv module (on Debian and Ubuntu: apt install python3-venv)", python)
		}
		return fmt.Errorf("%s is not Python 3.11 to 3.14", python)
	}
	return nil
}

// cpuIndex has the builds of PyTorch without GPU support. The lock file's hashes
// decide what is accepted from it, as for every other source.
const cpuIndex = "https://download.pytorch.org/whl/cpu"

// InstallPython creates the environment under dir, or leaves it alone when it
// is complete and matches this version of the program. With cpu set, PyTorch
// comes without GPU support, which makes it much smaller.
func InstallPython(ctx context.Context, python, dir string, cpu bool, out io.Writer) error {
	lock, about, options := worker.Requirements, "several GB", []string(nil)
	if cpu {
		lock, about, options = worker.RequirementsCPU, "about 300 MB", []string{"--extra-index-url", cpuIndex}
	}
	sum := sha256.Sum256(lock)
	want := hex.EncodeToString(sum[:])
	venv := filepath.Join(dir, "venv")
	marker := filepath.Join(venv, "installed")
	if have, err := os.ReadFile(marker); err == nil && string(have) == want {
		fmt.Fprintln(out, "Python environment is up to date.")
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	requirements, err := os.CreateTemp(dir, ".requirements-*.txt")
	if err != nil {
		return err
	}
	defer os.Remove(requirements.Name())
	_, err = requirements.Write(lock)
	if err := errors.Join(err, requirements.Close()); err != nil {
		return err
	}

	fmt.Fprintf(out, "Installing the Python environment. The download is %s.\n", about)
	run := func(name string, args ...string) error {
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Stdout, cmd.Stderr = out, out
		// Another pip configuration could add package sources.
		cmd.Env = append(cleanEnv(), "PIP_CONFIG_FILE="+os.DevNull)
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(name), err)
		}
		return nil
	}
	if err := run(python, "-I", "-m", "venv", "--clear", venv); err != nil {
		return err
	}
	// Ready-made packages only: building one would run its code during install.
	install := append([]string{"-I", "-m", "pip", "install", "--require-hashes", "--only-binary", ":all:", "--no-deps",
		"--no-cache-dir", "--no-input", "--disable-pip-version-check", "-r", requirements.Name()}, options...)
	if err := run(Python(dir), install...); err != nil {
		return err
	}
	return os.WriteFile(marker, []byte(want), 0o644)
}

// cleanEnv is the environment without settings that steer Python or pip.
func cleanEnv() []string {
	var env []string
	for _, entry := range os.Environ() {
		if name := strings.ToUpper(entry); !strings.HasPrefix(name, "PIP_") && !strings.HasPrefix(name, "PYTHON") {
			env = append(env, entry)
		}
	}
	return env
}

// client downloads weights. It never leaves https, whatever a server says.
var client = &http.Client{
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" {
			return errors.New("refusing a redirect to an unencrypted address")
		}
		if len(via) > 5 {
			return errors.New("too many redirects")
		}
		return nil
	},
}

// InstallModel downloads a model's weights into dir, skipping files that are
// there already and intact.
func InstallModel(ctx context.Context, model catalog.Model, dir string, progress func(done, total int64)) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var total, done int64
	for _, file := range model.Files {
		total += file.Size
	}
	for _, file := range model.Files {
		if err := install(ctx, file, dir, func(n int64) { progress(done+n, total) }); err != nil {
			return fmt.Errorf("%s: %w", file.Name, err)
		}
		done += file.Size
	}
	return nil
}

func install(ctx context.Context, file catalog.File, dir string, progress func(int64)) error {
	target := filepath.Join(dir, file.Name)
	if Verify(target, file) == nil {
		return nil
	}
	// Give up on a server that stops sending, however long the whole takes.
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	const patience = time.Minute
	stalled := time.AfterFunc(patience, func() { cancel(errors.New("the server stopped sending")) })
	defer stalled.Stop()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, file.URL, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		if cause := context.Cause(ctx); cause != nil {
			return cause
		}
		// After a redirect the address is long and holds a temporary signature.
		var failed *url.Error
		if errors.As(err, &failed) {
			if address, parseErr := url.Parse(failed.URL); parseErr == nil {
				return fmt.Errorf("download from %s: %w", address.Host, failed.Err)
			}
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download: server answered %s", resp.Status)
	}
	partial, err := os.CreateTemp(dir, ".download-*")
	if err != nil {
		return err
	}
	defer os.Remove(partial.Name())
	defer partial.Close()

	hash := sha256.New()
	// One byte more than expected is enough to notice a file that is too long.
	body := io.LimitReader(resp.Body, file.Size+1)
	buffer := make([]byte, 256<<10)
	var size int64
	for {
		n, err := body.Read(buffer)
		if n > 0 {
			stalled.Reset(patience)
			size += int64(n)
			hash.Write(buffer[:n])
			if _, err := partial.Write(buffer[:n]); err != nil {
				return err
			}
			progress(size)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return errors.Join(err, context.Cause(ctx))
		}
	}
	if size != file.Size || hex.EncodeToString(hash.Sum(nil)) != file.SHA256 {
		return errors.New("the downloaded file is not the expected one; nothing was installed")
	}
	if err := errors.Join(partial.Chmod(0o644), partial.Close()); err != nil {
		return err
	}
	return os.Rename(partial.Name(), target)
}

// Verify checks an installed weights file.
func Verify(path string, file catalog.File) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || info.Size() != file.Size {
		return errors.Join(err, errors.New("wrong size"))
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return err
	}
	if hex.EncodeToString(hash.Sum(nil)) != file.SHA256 {
		return errors.New("wrong contents")
	}
	return nil
}

// VerifyModel checks all files of a model. The error is os.ErrNotExist when one
// has not been downloaded.
func VerifyModel(model catalog.Model, dir string) error {
	for _, file := range model.Files {
		if err := Verify(filepath.Join(dir, file.Name), file); err != nil {
			return fmt.Errorf("%s: %w", file.Name, err)
		}
	}
	return nil
}

// CheckEngine reports whether an interpreter has what the engine imports.
func CheckEngine(ctx context.Context, python string) error {
	if _, err := os.Stat(python); err != nil {
		return fmt.Errorf("not found at %s; run the setup command", python)
	}
	cmd := exec.CommandContext(ctx, python, "-I", "-c", "import demucs.htdemucs, numpy, safetensors, torch")
	if out, err := cmd.CombinedOutput(); err != nil {
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		return fmt.Errorf("%s (%w)", lines[len(lines)-1], err)
	}
	return nil
}
