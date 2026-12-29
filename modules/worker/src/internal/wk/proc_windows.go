package wk

import (
	"os/exec"
	"strconv"
	"syscall"
)

// ownGroup starts the adapter in a process group of its own: a Ctrl+C meant
// for the worker does not reach it.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

// signalGroup ends the adapter and the processes it started. Console programs
// on Windows have no polite stop signal, so asking and killing are the same.
func signalGroup(pid int, _ bool) {
	_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid)).Run()
}

// systemEnv are the variables Windows programs cannot do without: with no
// SystemRoot, for one, a Go program has no network or crypto.
var systemEnv = []string{"SystemRoot", "SystemDrive", "WINDIR", "ComSpec", "PATHEXT", "TEMP", "TMP", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "ProgramData"}
