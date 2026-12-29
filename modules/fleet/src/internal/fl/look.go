package fl

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Access look: an agent with reading tools only. It reads the web, or files in
// the folders of read_dirs and nowhere else, or both when the human says so.
// The program itself enforces the folders (adapters/claude.sh); the fleet
// refuses folders that would open too much and links that lead elsewhere.

// lookDrivers have an adapter that can keep an agent to reading tools and folders.
var lookDrivers = []string{"claude"}

// looksAtWeb reports whether a look agent may use the web. Files and the web
// in one agent are a way out for what the files hold, so with folders it is
// off unless the human turns it on.
func (a *Spec) looksAtWeb() bool {
	if a.Web != nil {
		return *a.Web
	}
	return len(a.ReadDirs) == 0
}

// checkLook checks the fields that only a look agent has.
func (a *Spec) checkLook() error {
	if a.Access != "look" {
		if len(a.ReadDirs) > 0 || a.Web != nil {
			return fmt.Errorf("%s: read_dirs and web are only for access look", a.Name)
		}
		return nil
	}
	if !slices.Contains(lookDrivers, a.Driver) {
		return fmt.Errorf("%s: access look needs a driver that can keep to reading (%s)", a.Name, strings.Join(lookDrivers, ", "))
	}
	if len(a.ReadDirs) > 32 {
		return fmt.Errorf("%s: read_dirs holds %d folders, more than 32", a.Name, len(a.ReadDirs))
	}
	for _, d := range a.ReadDirs {
		if !filepath.IsAbs(d) || filepath.Clean(d) != d || len(d) > 1024 || strings.ContainsFunc(d, func(r rune) bool { return !unicode.IsPrint(r) }) {
			return fmt.Errorf("%s: read_dirs %q is not an absolute, clean path", a.Name, d)
		}
	}
	if len(a.ReadDirs) == 0 && !a.looksAtWeb() {
		return fmt.Errorf("%s: access look with web = false and no read_dirs can look at nothing", a.Name)
	}
	return nil
}

// tooWide are folders that hold whole disks or whole homes, also a Windows
// disk and profile as WSL shows them.
var tooWide = regexp.MustCompile(`(?i)^/(?:[^/]+|home/[^/]+|mnt/[^/]+|mnt/[a-z]/(?:users|documents and settings)(?:/[^/]+)?)?$`)

func inside(p, dir string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

// readDirProblem says why a folder may not be opened to an agent ("" = it may).
func readDirProblem(d string) string {
	real, err := filepath.EvalSymlinks(d)
	if err != nil {
		return fmt.Sprintf("read_dirs: %s cannot be read", d)
	}
	if real != d {
		return fmt.Sprintf("read_dirs: %s is a link to %s; list the real folder", d, real)
	}
	if st, err := os.Stat(d); err != nil || !st.IsDir() {
		return fmt.Sprintf("read_dirs: %s is not a folder", d)
	}
	if tooWide.MatchString(d) {
		return fmt.Sprintf("read_dirs: %s is too wide, list folders inside it", d)
	}
	for name, p := range map[string]string{"your home directory": os.Getenv("HOME"), "the Kombinat root": os.Getenv("KOMBINAT_ROOT")} {
		if !filepath.IsAbs(p) {
			continue
		}
		if r, err := filepath.EvalSymlinks(p); err == nil {
			p = r
		}
		if inside(p, d) || (name == "the Kombinat root" && inside(d, p)) {
			return fmt.Sprintf("read_dirs: %s would open %s", d, name)
		}
	}
	return ""
}
