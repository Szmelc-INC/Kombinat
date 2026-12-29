//go:build !windows

package wk

import (
	"os/exec"
	"syscall"
)

// ownGroup starts the adapter in a process group of its own, so that it and
// everything it starts can be stopped together.
func ownGroup(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

// signalGroup asks the group to stop, or kills it.
func signalGroup(pgid int, kill bool) {
	sig := syscall.SIGTERM
	if kill {
		sig = syscall.SIGKILL
	}
	_ = syscall.Kill(-pgid, sig)
}

// systemEnv are variables a child needs on this system beyond the usual ones.
var systemEnv []string
