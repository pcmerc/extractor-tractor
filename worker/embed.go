// Package worker carries the Python side of the program inside the Go binary,
// so that the two can never be out of step with each other.
package worker

import "embed"

// Scripts holds the Python code. separate.py is the one to run.
//
//go:embed separate.py analyze.py bars.py guitars.py sections.py
var Scripts embed.FS

// Hash-pinned dependency lists for the Python environment. They differ in what
// PyTorch is built for.
var (
	// Requirements is for NVIDIA GPUs, and for Macs.
	//
	//go:embed requirements.lock
	Requirements []byte

	// RequirementsROCm is for AMD GPUs, on Linux.
	//
	//go:embed requirements-rocm.lock
	RequirementsROCm []byte

	// RequirementsXPU is for Intel GPUs, on Linux and Windows.
	//
	//go:embed requirements-xpu.lock
	RequirementsXPU []byte

	// RequirementsCPU has no GPU support and is much smaller, for Linux and
	// Windows.
	//
	//go:embed requirements-cpu.lock
	RequirementsCPU []byte
)
