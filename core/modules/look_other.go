//go:build !windows

package modules

import "os"

// exeSuffix ends the name of a built program.
const exeSuffix = ""

// progNames are the file names a program may have on PATH.
func progNames(prog string) []string { return []string{prog} }

// runnable reports whether a file on PATH can be run.
func runnable(info os.FileInfo) bool { return info.Mode()&0o111 != 0 }

// fallbackProg finds a program outside PATH; only Windows needs one.
func fallbackProg(string) string { return "" }

// systemEnv are variables a child needs on this system beyond the usual ones.
var systemEnv []string
