// Package worker carries the Python side of the program inside the Go binary,
// so that the two can never be out of step with each other.
package worker

import _ "embed"

// Script is separate.py.
//
//go:embed separate.py
var Script []byte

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
