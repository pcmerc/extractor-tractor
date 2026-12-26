//go:build linux

package sandbox

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	MaybeRunChild()
	os.Exit(m.Run())
}

func shell(t *testing.T, dir, script string) (string, error) {
	t.Helper()
	bash, err := LookPath("bash")
	if err != nil {
		t.Skip(err)
	}
	out, err := Run(context.Background(), Spec{
		Path: bash, Args: []string{"-c", script}, Dir: dir,
		Timeout: 2 * time.Second, MaxFileSize: 1 << 20, MaxMemory: 1 << 30,
	})
	return string(out), err
}

func TestJobDirectoryIsWritable(t *testing.T) {
	out, err := shell(t, t.TempDir(), "echo hello > file && cat file")
	if err != nil || out != "hello\n" {
		t.Fatalf("got %q, %v", out, err)
	}
}

func TestOtherFilesAreHidden(t *testing.T) {
	if !Enforced() {
		t.Skip("kernel has no Landlock")
	}
	root := t.TempDir()
	mine, theirs := filepath.Join(root, "mine"), filepath.Join(root, "theirs")
	os.Mkdir(mine, 0o700)
	os.Mkdir(theirs, 0o700)
	secret := filepath.Join(theirs, "secret")
	os.WriteFile(secret, []byte("private"), 0o600)

	for _, script := range []string{
		"cat " + secret,
		"ls " + theirs,
		"echo x > " + filepath.Join(theirs, "new"),
		"cat /etc/passwd",
		"cat /proc/self/environ",
	} {
		if out, err := shell(t, mine, script); err == nil {
			t.Errorf("%q succeeded: %q", script, out)
		}
	}
}

func TestNoTCP(t *testing.T) {
	if !Enforced() {
		t.Skip("kernel has no Landlock")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	if _, err := shell(t, t.TempDir(), "exec 3<>/dev/tcp/127.0.0.1/"+port); err == nil {
		t.Error("connection was allowed")
	}
}

func TestLimits(t *testing.T) {
	// printf is part of bash and needs no device that the sandbox hides.
	dir := t.TempDir()
	if _, err := shell(t, dir, "printf '%*s' 5000000 '' > big"); err == nil {
		t.Error("writing a big file succeeded")
	}
	if info, err := os.Stat(filepath.Join(dir, "big")); err != nil || info.Size() != 1<<20 {
		t.Errorf("got %v, %v; want a file that was cut off at 1 MB", info, err)
	}
	start := time.Now()
	if _, err := shell(t, t.TempDir(), "sleep 30 & sleep 30"); !errors.Is(err, ErrTimeout) {
		t.Errorf("got %v, want a timeout", err)
	}
	if time.Since(start) > 6*time.Second {
		t.Error("timeout was slow")
	}
}

func TestSecretsStayOutOfTheEnvironment(t *testing.T) {
	t.Setenv("ET_SECRET", "hunter2")
	out, err := shell(t, t.TempDir(), "env")
	if err != nil || strings.Contains(out, "hunter2") {
		t.Fatalf("got %q, %v", out, err)
	}
}

func TestMemoryLimit(t *testing.T) {
	if out, err := shell(t, t.TempDir(), "ulimit -v"); err != nil || out != "1048576\n" {
		t.Errorf("got %q, %v; want the limit of 1 GB", out, err)
	}
	for megabytes, works := range map[int]bool{100: true, 1500: false} {
		_, err := shell(t, t.TempDir(), fmt.Sprintf("printf -v x '%%*s' %d000000 ''; echo ${#x}", megabytes))
		if (err == nil) != works || errors.Is(err, ErrTimeout) {
			t.Errorf("using %d MB: got %v", megabytes, err)
		}
	}
}
