//go:build linux

package sandbox

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"syscall"
	"unsafe"

	"github.com/landlock-lsm/go-landlock/landlock"
	"golang.org/x/sys/unix"
)

const childFlag = "__sandbox"

// Enforced says whether file and network isolation is available here.
func Enforced() bool {
	version, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	return errno == 0 && version > 0
}

func command(ctx context.Context, spec Spec) (*exec.Cmd, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	return exec.CommandContext(ctx, self, childFlag, string(encoded)), nil
}

// MaybeRunChild must be the first thing main does. In the shim process it
// applies the limits and becomes the target program; it does not return.
func MaybeRunChild() {
	if len(os.Args) != 3 || os.Args[1] != childFlag {
		return
	}
	err := runChild(os.Args[2])
	fmt.Fprintln(os.Stderr, "sandbox:", err)
	os.Exit(126)
}

func runChild(encoded string) error {
	debug.SetGCPercent(-1) // collecting garbage at the end could need memory; see execWithin
	var spec Spec
	if err := json.Unmarshal([]byte(encoded), &spec); err != nil {
		return err
	}
	limits := []struct {
		resource int
		value    uint64
	}{
		{unix.RLIMIT_CORE, 0},
		{unix.RLIMIT_NOFILE, 256},
		{unix.RLIMIT_FSIZE, spec.MaxFileSize},
		// A backstop, in case the parent dies and cannot enforce its timeout.
		{unix.RLIMIT_CPU, uint64(spec.Timeout.Seconds())*4 + 1},
	}
	for _, l := range limits {
		if err := unix.Setrlimit(l.resource, &unix.Rlimit{Cur: l.value, Max: l.value}); err != nil {
			return fmt.Errorf("set limit %d: %w", l.resource, err)
		}
	}

	readOnlyDirs := []string{"/usr", "/lib", "/lib64", "/bin", "/etc/alternatives", "/sys/devices/system/cpu"}
	readOnlyFiles := []string{"/etc/ld.so.cache", "/proc/cpuinfo", "/proc/meminfo", "/dev/urandom", spec.Path}
	for _, path := range spec.ReadOnly {
		if info, err := os.Stat(path); err != nil {
			return err
		} else if info.IsDir() {
			readOnlyDirs = append(readOnlyDirs, path)
		} else {
			readOnlyFiles = append(readOnlyFiles, path)
		}
	}
	// BestEffort: older kernels lack some or all of this. `doctor` reports it,
	// and the worker container adds its own isolation around it.
	err := landlock.V6.BestEffort().Restrict(
		landlock.RODirs(readOnlyDirs...).IgnoreIfMissing(),
		landlock.ROFiles(readOnlyFiles...).IgnoreIfMissing(),
		landlock.RWFiles("/dev/null").IgnoreIfMissing(),
		landlock.RWDirs(spec.Dir),
	)
	if err != nil {
		return fmt.Errorf("landlock: %w", err)
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("no_new_privs: %w", err)
	}
	return execWithin(spec.MaxMemory, spec.Path, append([]string{filepath.Base(spec.Path)}, spec.Args...))
}

// execWithin limits the address space and becomes another program.
//
// Go reserves more address space than the limit may allow, so as soon as it is
// set, this process crashes when the runtime wants any more. Everything is
// therefore prepared first, and nothing happens between the two system calls.
// unix.Exec would allocate.
func execWithin(memory uint64, path string, args []string) error {
	file, err := unix.BytePtrFromString(path)
	if err != nil {
		return err
	}
	argv, err := syscall.SlicePtrFromStrings(args)
	if err != nil {
		return err
	}
	env, err := syscall.SlicePtrFromStrings(os.Environ())
	if err != nil {
		return err
	}
	limit := &unix.Rlimit{Cur: memory, Max: memory}
	_, _, errno := unix.RawSyscall6(unix.SYS_PRLIMIT64, 0, unix.RLIMIT_AS, uintptr(unsafe.Pointer(limit)), 0, 0, 0)
	if errno != 0 {
		return fmt.Errorf("set memory limit: %w", errno)
	}
	_, _, errno = unix.RawSyscall(unix.SYS_EXECVE, uintptr(unsafe.Pointer(file)), uintptr(unsafe.Pointer(&argv[0])), uintptr(unsafe.Pointer(&env[0])))
	return fmt.Errorf("exec %s: %w", path, errno)
}
