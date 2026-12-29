//go:build !windows

package dp

import (
	"os"
	"syscall"
)

// flockEx waits for an exclusive lock on the whole file.
func flockEx(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX) }

// funlock releases it; closing the file does too.
func funlock(f *os.File) { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }
