// Package worker carries the Python side of the program inside the Go binary,
// so that the two can never be out of step with each other.
package worker

import _ "embed"

// Script is separate.py.
//
//go:embed separate.py
var Script []byte

// Requirements is the hash-pinned dependency list for the Python environment.
//
//go:embed requirements.lock
var Requirements []byte

// RequirementsCPU is the same with a much smaller PyTorch that has no GPU
// support, for Linux and Windows.
//
//go:embed requirements-cpu.lock
var RequirementsCPU []byte
