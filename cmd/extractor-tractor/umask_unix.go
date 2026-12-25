//go:build unix

package main

import "syscall"

// privateFiles makes everything created from now on readable by this user only.
func privateFiles() { syscall.Umask(0o077) }
