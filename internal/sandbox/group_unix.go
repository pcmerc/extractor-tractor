//go:build unix

package sandbox

import (
	"os/exec"
	"syscall"
)

// KillGroupOnCancel puts the command in its own process group and, when its
// context ends, kills the whole group rather than only the first process.
func KillGroupOnCancel(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
