//go:build !unix

package sandbox

import "os/exec"

// KillGroupOnCancel leaves the default, which kills the process itself.
func KillGroupOnCancel(*exec.Cmd) {}
