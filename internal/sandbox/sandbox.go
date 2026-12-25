// Package sandbox runs helper programs that touch untrusted data.
//
// ffmpeg is a large body of C code that parses files strangers upload, so every
// run is treated as if it could be taken over. On Linux the child is started
// through a small shim (this same binary) that, before running the real program,
//
//   - limits memory, CPU time, file size and open files,
//   - uses Landlock to hide every file except system libraries and the one job
//     directory, and to forbid TCP connections,
//   - sets no_new_privs, so setuid programs give nothing extra.
//
// On other systems only the time limit and the clean environment apply; run the
// container images there if you accept files from people you do not trust.
package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"time"
)

// Spec describes one run.
type Spec struct {
	Path string   // absolute path of the program
	Args []string // arguments, without the program name
	// Dir is the working directory and the only place the program may write.
	Dir string
	// ReadOnly lists extra files or directories the program may read.
	ReadOnly []string

	Timeout     time.Duration
	MaxFileSize uint64 // largest file it may write, in bytes
	MaxMemory   uint64 // address space, in bytes
}

// ErrTimeout reports that the program ran for too long.
var ErrTimeout = errors.New("helper program timed out")

const maxStdout, maxStderr = 1 << 20, 16 << 10

// Run runs the program and returns what it wrote to standard output.
func Run(ctx context.Context, spec Spec) ([]byte, error) {
	if !filepath.IsAbs(spec.Path) || !filepath.IsAbs(spec.Dir) {
		return nil, errors.New("sandbox: paths must be absolute")
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, spec.Timeout)
	defer cancel()

	cmd, err := command(ctx, spec)
	if err != nil {
		return nil, err
	}
	cmd.Dir = spec.Dir
	// Nothing from our own environment, which may hold secrets.
	cmd.Env = []string{
		"PATH=/usr/bin:/bin", "LANG=C", "HOME=" + spec.Dir, "TMPDIR=" + spec.Dir,
		// glibc reserves 64 MB of addresses for each thread, unused, and that
		// would count towards MaxMemory.
		"MALLOC_ARENA_MAX=2",
	}
	cmd.WaitDelay = 2 * time.Second
	KillGroupOnCancel(cmd)

	stdout, stderr := &capped{limit: maxStdout}, &capped{limit: maxStderr}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err = cmd.Run()
	switch {
	case parent.Err() != nil:
		return nil, parent.Err()
	case ctx.Err() != nil:
		return nil, ErrTimeout
	case err != nil:
		return nil, fmt.Errorf("%s: %w: %s", filepath.Base(spec.Path), err, bytes.TrimSpace(stderr.Bytes()))
	}
	return stdout.Bytes(), nil
}

// capped keeps the first limit bytes and quietly drops the rest, so that a
// chatty child can neither fill memory nor block on a full pipe.
type capped struct {
	bytes.Buffer
	limit int
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.limit - c.Len(); room > 0 {
		c.Buffer.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

var _ io.Writer = (*capped)(nil)

// LookPath finds a helper program and returns its real, absolute path.
func LookPath(name string) (string, error) {
	path, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("%s is not installed or not on PATH", name)
	}
	if path, err = filepath.Abs(path); err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(path)
}
