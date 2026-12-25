//go:build !unix

package web

import "math"

func freeDisk(string) (int64, error) { return math.MaxInt64, nil }
