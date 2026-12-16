//go:build !unix

package modules

import "os/exec"

// isolate falls back to killing the child alone where process groups are not
// available; Kombinat targets POSIX hosts (Windows through WSL).
func isolate(cmd *exec.Cmd) {}

// terminate stops the child where process groups are not available.
func terminate(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
