package modules

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// exeSuffix ends the name of a built program: Windows runs only .exe files
// as programs.
const exeSuffix = ".exe"

// progNames are the file names a program may have on PATH: Windows finds
// "go" as go.exe, by the extensions in PATHEXT.
func progNames(prog string) []string {
	exts := strings.Split(strings.ToLower(os.Getenv("PATHEXT")), ";")
	if len(exts) == 1 && exts[0] == "" {
		exts = []string{".com", ".exe", ".bat", ".cmd"}
	}
	out := []string{}
	for _, e := range exts {
		if e != "" {
			out = append(out, prog+e)
		}
	}
	return out
}

// runnable: Windows has no execute bit; the extension decides.
func runnable(os.FileInfo) bool { return true }

// fallbackProg finds the sh of Git for Windows, which is not on PATH: shell
// modules run with it. The sh.exe of WSL (System32, WindowsApps) is never used.
func fallbackProg(prog string) string {
	if prog != "sh" && prog != "bash" {
		return ""
	}
	g, err := exec.LookPath("git")
	if err != nil {
		return ""
	}
	root := filepath.Dir(filepath.Dir(g)) // Git\cmd\git.exe or Git\bin\git.exe
	for _, p := range []string{filepath.Join(root, "usr", "bin", prog+".exe"), filepath.Join(root, "bin", prog+".exe")} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// systemEnv are the variables Windows programs cannot do without: with no
// SystemRoot, for one, a Go program has no network or crypto.
var systemEnv = []string{"SystemRoot", "SystemDrive", "WINDIR", "ComSpec", "PATHEXT", "TEMP", "TMP", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "ProgramData"}
