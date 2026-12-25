//go:build !linux

package sandbox

import (
	"context"
	"os/exec"
)

// Enforced says whether file and network isolation is available here.
func Enforced() bool { return false }

func command(ctx context.Context, spec Spec) (*exec.Cmd, error) {
	return exec.CommandContext(ctx, spec.Path, spec.Args...), nil
}

// MaybeRunChild does nothing on this system.
func MaybeRunChild() {}
