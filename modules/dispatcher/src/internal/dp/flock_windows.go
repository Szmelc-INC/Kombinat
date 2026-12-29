package dp

import (
	"os"
	"syscall"
	"unsafe"
)

// Windows has no flock: LockFileEx on the whole file is its counterpart.
var (
	kernel32         = syscall.NewLazyDLL("kernel32.dll")
	procLockFileEx   = kernel32.NewProc("LockFileEx")
	procUnlockFileEx = kernel32.NewProc("UnlockFileEx")
)

const lockfileExclusiveLock = 0x2

// flockEx waits for an exclusive lock on the whole file.
func flockEx(f *os.File) error {
	var ol syscall.Overlapped
	if r, _, err := procLockFileEx.Call(f.Fd(), lockfileExclusiveLock, 0, 0xffffffff, 0xffffffff, uintptr(unsafe.Pointer(&ol))); r == 0 {
		return err
	}
	return nil
}

// funlock releases it; closing the file does too.
func funlock(f *os.File) {
	var ol syscall.Overlapped
	_, _, _ = procUnlockFileEx.Call(f.Fd(), 0, 0xffffffff, 0xffffffff, uintptr(unsafe.Pointer(&ol)))
}
