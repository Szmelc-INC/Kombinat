// Work files: deletes, after a number of days, the files agents saved in
// directories they marked as work files with a marker file. Nothing is
// deleted for its extension or its age alone: only below a marker, never
// through a symbolic link, inside a git repository, in a protected path or
// matching a protected pattern. Every removal is logged in KOMBINAT_DATA.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	exitOK       = 0
	exitUsage    = 2
	exitNotFound = 3
	exitConflict = 4
	exitConfig   = 5
	exitFailed   = 6
	registryFile = "registry.json"
	logFile      = "removed.log"
	lockFile     = "sweep.lock"
)

// alwaysPatterns are never deleted, whatever the config says: scene files.
var alwaysPatterns = []string{"*.blend", "*.blend[0-9]*"}

// skipNames are directories a sweep and a scan never enter.
var skipNames = map[string]bool{".git": true, "secrets": true}

var markerRe = regexp.MustCompile(`^\.[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

type config struct {
	Sweep struct {
		Days   int  `json:"days"`
		DryRun bool `json:"dry_run"`
	} `json:"sweep"`
	Scan struct {
		Roots    []string `json:"roots"`
		MaxDepth int      `json:"max_depth"`
		Marker   string   `json:"marker"`
	} `json:"scan"`
	Protect struct {
		Paths    []string `json:"paths"`
		Patterns []string `json:"patterns"`
	} `json:"protect"`
	Log struct {
		KeepLines int `json:"keep_lines"`
	} `json:"log"`
}

type failure struct {
	code int
	msg  string
}

func (f failure) Error() string { return f.msg }

func fail(code int, format string, a ...any) error { return failure{code, fmt.Sprintf(format, a...)} }

type env struct {
	cfg    config
	data   string
	events string
	home   string
	root   string // the Kombinat root, when KOMBINAT_DATA shows it
	out    io.Writer
	json   bool
	now    time.Time
}

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	e := &env{out: stdout, now: time.Now()}
	if len(args) > 0 && args[0] == "--json" {
		e.json, args = true, args[1:]
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprint(stdout, help)
		return exitOK
	}
	err := e.setup()
	if err == nil {
		err = e.dispatch(args[0], args[1:])
	}
	if err == nil {
		return exitOK
	}
	fmt.Fprintln(stderr, "workfiles:", err)
	var f failure
	if errors.As(err, &f) {
		return f.code
	}
	return exitFailed
}

const help = `workfiles — deletes agents' work files (screenshots, previews, debug dumps) after some days

A directory holds work files when it has the marker file (scan.marker) in it. Below it, files older than
the marker's days (else sweep.days) are deleted; never through a symbolic link, inside a git repository,
in protect.paths or matching a protected pattern (*.blend always).

  mark DIR [--days N]       create the marker in DIR (an existing directory) and remember DIR
  unmark DIR                delete DIR's marker and forget DIR; its files stay
  list                      the marked directories (remembered and found under scan.roots) and what is due
  sweep [--dry-run]         delete what is due; --dry-run (or sweep.dry_run) only lists it
  log [--last N]            the last N lines of the removal log (default 50)
  config                    the merged config as JSON

  --json before the command prints JSON. Exit codes: 2 usage, 3 not found, 4 busy, 5 config, 6 failed.
`

func (e *env) setup() error {
	c := &e.cfg
	c.Sweep.Days = 7
	c.Scan.Roots, c.Scan.MaxDepth, c.Scan.Marker = []string{}, 6, ".kombinat-workfiles"
	c.Protect.Paths, c.Protect.Patterns = []string{}, []string{}
	c.Log.KeepLines = 20000
	if raw := os.Getenv("KOMBINAT_CONFIG"); raw != "" {
		if err := json.Unmarshal([]byte(raw), c); err != nil {
			return fail(exitConfig, "KOMBINAT_CONFIG: %v", err)
		}
	}
	if c.Sweep.Days < 1 || c.Sweep.Days > 3650 {
		return fail(exitConfig, "sweep.days must be 1-3650, got %d", c.Sweep.Days)
	}
	if c.Scan.MaxDepth < 1 || c.Scan.MaxDepth > 20 {
		return fail(exitConfig, "scan.max_depth must be 1-20, got %d", c.Scan.MaxDepth)
	}
	if !markerRe.MatchString(c.Scan.Marker) || skipNames[c.Scan.Marker] {
		return fail(exitConfig, "scan.marker %q must be a hidden file name such as .kombinat-workfiles", c.Scan.Marker)
	}
	if c.Log.KeepLines < 100 || c.Log.KeepLines > 1000000 {
		return fail(exitConfig, "log.keep_lines must be 100-1000000, got %d", c.Log.KeepLines)
	}
	for _, k := range []struct {
		key   string
		paths []string
	}{{"scan.roots", c.Scan.Roots}, {"protect.paths", c.Protect.Paths}} {
		for _, p := range k.paths {
			if !filepath.IsAbs(p) || filepath.Clean(p) != p || p == "/" {
				return fail(exitConfig, "%s: %q must be a clean absolute path other than /", k.key, p)
			}
		}
	}
	for _, p := range c.Protect.Patterns {
		if _, err := filepath.Match(p, "x"); err != nil || p == "" || strings.Contains(p, "/") {
			return fail(exitConfig, "protect.patterns: %q is not a file name pattern", p)
		}
	}
	e.data = os.Getenv("KOMBINAT_DATA")
	e.events = os.Getenv("KOMBINAT_EVENTS")
	e.home = filepath.Clean(os.Getenv("HOME"))
	if e.data != "" {
		// The core keeps a module's data in ROOT/var/modules/NAME.
		if d := filepath.Dir(e.data); filepath.Base(d) == "modules" && filepath.Base(filepath.Dir(d)) == "var" {
			e.root = filepath.Dir(filepath.Dir(d))
		} else {
			e.root = filepath.Dir(e.data)
		}
	}
	return nil
}

func (e *env) needData() error {
	if e.data == "" {
		return fail(exitConfig, "KOMBINAT_DATA must name the module's data directory: run through kombinat")
	}
	return os.MkdirAll(e.data, 0o700)
}

func (e *env) dispatch(cmd string, args []string) error {
	switch cmd {
	case "config":
		return e.print(e.cfg, func() {
			b, _ := json.MarshalIndent(e.cfg, "", "  ")
			fmt.Fprintln(e.out, string(b))
		})
	case "mark":
		return e.mark(args)
	case "unmark":
		return e.unmark(args)
	case "list":
		if len(args) > 0 {
			return fail(exitUsage, "list takes no arguments")
		}
		return e.list()
	case "sweep":
		dry := e.cfg.Sweep.DryRun
		for _, a := range args {
			if a != "--dry-run" {
				return fail(exitUsage, "unknown argument %s", a)
			}
			dry = true
		}
		return e.sweep(dry)
	case "log":
		return e.showLog(args)
	}
	return fail(exitUsage, "unknown command %s (see help)", cmd)
}

// ---- paths -----------------------------------------------------------------------------

// within reports whether p is base or below it. Case is ignored: on a
// Windows drive two spellings name one directory, and a refusal too many is
// the safe side.
func within(p, base string) bool {
	if base == "" || p == "" {
		return false
	}
	lp, lb := strings.ToLower(p), strings.ToLower(base)
	return lp == lb || strings.HasPrefix(lp, strings.TrimSuffix(lb, "/")+"/")
}

func (e *env) protected(p string) bool {
	for _, b := range e.cfg.Protect.Paths {
		if within(p, b) {
			return true
		}
	}
	return false
}

func (e *env) patternProtected(name string) bool {
	low := strings.ToLower(name)
	for _, list := range [][]string{alwaysPatterns, e.cfg.Protect.Patterns} {
		for _, p := range list {
			if ok, _ := filepath.Match(strings.ToLower(p), low); ok {
				return true
			}
		}
	}
	return false
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

// refusal says why DIR may not hold work files, or "" when it may. It
// does not look at the marker.
func (e *env) refusal(dir string) string {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return "not a clean absolute path"
	}
	parts := strings.Split(strings.Trim(dir, "/"), "/")
	if len(parts) < 3 {
		return "too close to the top of the file system"
	}
	for _, s := range parts {
		if skipNames[strings.ToLower(s)] {
			return "inside a directory named " + s
		}
	}
	st, err := os.Lstat(dir)
	switch {
	case err != nil:
		return "missing"
	case st.Mode()&fs.ModeSymlink != 0:
		return "a symbolic link"
	case !st.IsDir():
		return "not a directory"
	}
	if real, err := filepath.EvalSymlinks(dir); err != nil || real != dir {
		return "reached through a symbolic link"
	}
	if e.protected(dir) {
		return "a protected path (protect.paths)"
	}
	if within(e.home, dir) {
		return "holds the home directory"
	}
	if e.root != "" && (within(dir, e.root) || within(e.root, dir)) {
		return "inside or above the Kombinat root"
	}
	for d := dir; ; d = filepath.Dir(d) {
		if exists(filepath.Join(d, ".git")) {
			return "inside the git repository " + d
		}
		if d == "/" || d == "." {
			break
		}
	}
	return ""
}

// days reads the marker: a line days=N overrides sweep.days.
func (e *env) days(dir string) (int, error) {
	p := filepath.Join(dir, e.cfg.Scan.Marker)
	st, err := os.Lstat(p)
	if err != nil {
		return 0, fail(exitNotFound, "no marker %s", p)
	}
	if !st.Mode().IsRegular() {
		return 0, fail(exitConflict, "the marker %s is not a plain file", p)
	}
	n := e.cfg.Sweep.Days
	f, err := os.Open(p)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	sc := bufio.NewScanner(io.LimitReader(f, 4096))
	for sc.Scan() {
		if v, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), "days="); ok {
			if d, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && d >= 1 && d <= 3650 {
				n = d
			}
		}
	}
	return n, nil
}

// ---- registry --------------------------------------------------------------------------

type registry struct {
	Dirs []string `json:"dirs"`
}

func (e *env) loadRegistry() (registry, error) {
	var r registry
	b, err := os.ReadFile(filepath.Join(e.data, registryFile))
	if errors.Is(err, fs.ErrNotExist) {
		return registry{Dirs: []string{}}, nil
	}
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return r, fail(exitConfig, "%s: %v", registryFile, err)
	}
	if r.Dirs == nil {
		r.Dirs = []string{}
	}
	return r, nil
}

func (e *env) saveRegistry(r registry) error {
	sort.Strings(r.Dirs)
	b, _ := json.MarshalIndent(r, "", "  ")
	tmp := filepath.Join(e.data, registryFile+".tmp")
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(e.data, registryFile))
}

func absArg(a string) (string, error) {
	if a == "" || strings.HasPrefix(a, "-") {
		return "", fail(exitUsage, "needs a directory")
	}
	p, err := filepath.Abs(a)
	if err != nil {
		return "", fail(exitUsage, "%s: %v", a, err)
	}
	return p, nil
}

func (e *env) mark(args []string) error {
	if err := e.needData(); err != nil {
		return err
	}
	if len(args) != 1 && len(args) != 3 {
		return fail(exitUsage, "usage: mark DIR [--days N]")
	}
	days := 0
	if len(args) == 3 {
		n, err := strconv.Atoi(args[2])
		if args[1] != "--days" || err != nil || n < 1 || n > 3650 {
			return fail(exitUsage, "--days needs a number 1-3650")
		}
		days = n
	}
	dir, err := absArg(args[0])
	if err != nil {
		return err
	}
	if why := e.refusal(dir); why != "" {
		e.emit("refused", dir, "work files refused in "+dir+": "+why, map[string]any{"dir": dir, "reason": why})
		return fail(exitConflict, "%s cannot hold work files: %s", dir, why)
	}
	p := filepath.Join(dir, e.cfg.Scan.Marker)
	text := "# Kombinat work files: files below this directory older than the days below are deleted\n# by the workfiles module. Keep nothing here that a human needs.\n"
	if days > 0 {
		text += fmt.Sprintf("days=%d\n", days)
	}
	text += "marked=" + e.now.UTC().Format(time.RFC3339) + "\n"
	if exists(p) {
		if _, err := e.days(dir); err != nil {
			return err
		}
		if days > 0 {
			if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
				return err
			}
		}
	} else if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		return err
	}
	r, err := e.loadRegistry()
	if err != nil {
		return err
	}
	known := false
	for _, d := range r.Dirs {
		known = known || d == dir
	}
	if !known {
		r.Dirs = append(r.Dirs, dir)
		if err := e.saveRegistry(r); err != nil {
			return err
		}
	}
	n, _ := e.days(dir)
	e.emit("marked", dir, fmt.Sprintf("%s holds work files, deleted after %d days", dir, n), map[string]any{"dir": dir, "days": n})
	return e.print(map[string]any{"dir": dir, "days": n, "marker": p}, func() {
		fmt.Fprintf(e.out, "%s: work files, deleted after %d days (marker %s)\n", dir, n, e.cfg.Scan.Marker)
	})
}

func (e *env) unmark(args []string) error {
	if err := e.needData(); err != nil {
		return err
	}
	if len(args) != 1 {
		return fail(exitUsage, "usage: unmark DIR")
	}
	dir, err := absArg(args[0])
	if err != nil {
		return err
	}
	r, err := e.loadRegistry()
	if err != nil {
		return err
	}
	kept, found := r.Dirs[:0], false
	for _, d := range r.Dirs {
		if d == dir {
			found = true
			continue
		}
		kept = append(kept, d)
	}
	p := filepath.Join(dir, e.cfg.Scan.Marker)
	st, err := os.Lstat(p)
	hasMarker := err == nil && st.Mode().IsRegular()
	if !found && !hasMarker {
		return fail(exitNotFound, "%s is not marked", dir)
	}
	if hasMarker {
		if err := os.Remove(p); err != nil {
			return err
		}
	}
	r.Dirs = kept
	if err := e.saveRegistry(r); err != nil {
		return err
	}
	e.emit("unmarked", dir, dir+" no longer holds work files", map[string]any{"dir": dir})
	return e.print(map[string]any{"dir": dir}, func() { fmt.Fprintf(e.out, "%s: no longer work files; its files stay\n", dir) })
}

// ---- finding marked directories ----------------------------------------------------------

type candidate struct {
	Dir        string `json:"dir"`
	Registered bool   `json:"registered"`
	Found      bool   `json:"found"`
	Days       int    `json:"days"`
	Refused    string `json:"refused,omitempty"`
}

// scan looks for markers under the roots: a repository, a skipped name, a
// protected path and a symbolic link are not entered, and nothing below a
// marker is searched further.
func (e *env) scan() (map[string]bool, int) {
	found, errs := map[string]bool{}, 0
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		ents, err := os.ReadDir(dir)
		if err != nil {
			errs++
			return
		}
		var subs []string
		for _, d := range ents {
			switch {
			case d.Name() == ".git":
				return
			case d.Name() == e.cfg.Scan.Marker && d.Type().IsRegular():
				found[dir] = true
				return
			case d.Type()&fs.ModeSymlink != 0 || !d.IsDir() || skipNames[strings.ToLower(d.Name())]:
			default:
				subs = append(subs, filepath.Join(dir, d.Name()))
			}
		}
		if depth >= e.cfg.Scan.MaxDepth {
			return
		}
		for _, s := range subs {
			if !e.protected(s) {
				walk(s, depth+1)
			}
		}
	}
	for _, r := range e.cfg.Scan.Roots {
		if st, err := os.Lstat(r); err != nil || !st.IsDir() || e.protected(r) {
			errs++
			continue
		}
		walk(r, 0)
	}
	return found, errs
}

func (e *env) candidates() ([]candidate, registry, int, error) {
	r, err := e.loadRegistry()
	if err != nil {
		return nil, r, 0, err
	}
	found, errs := e.scan()
	all := map[string]*candidate{}
	for _, d := range r.Dirs {
		all[d] = &candidate{Dir: d, Registered: true}
	}
	for d := range found {
		if c := all[d]; c != nil {
			c.Found = true
		} else {
			all[d] = &candidate{Dir: d, Found: true}
		}
	}
	var out []candidate
	for _, c := range all {
		if c.Refused = e.refusal(c.Dir); c.Refused == "" {
			n, err := e.days(c.Dir)
			if err != nil {
				c.Refused = err.Error()
			}
			c.Days = n
		}
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Dir < out[j].Dir })
	return out, r, errs, nil
}

// ---- sweeping ----------------------------------------------------------------------------

type removal struct {
	Time     string `json:"time"`
	Dir      string `json:"dir"`
	Path     string `json:"path"`
	Bytes    int64  `json:"bytes"`
	Modified string `json:"modified"`
	DryRun   bool   `json:"dry_run,omitempty"`
	Error    string `json:"error,omitempty"`
}

type dirResult struct {
	candidate
	Files     int   `json:"files"`
	Bytes     int64 `json:"bytes"`
	Kept      int   `json:"kept"`
	KeptBytes int64 `json:"kept_bytes"`
	Protected int   `json:"protected"`
	Links     int   `json:"links"`
	Failed    int   `json:"failed"`
	DirsGone  int   `json:"dirs_removed"`
}

// sweepDir walks one marked directory without following links; with apply
// false it only counts and lists.
func (e *env) sweepDir(c candidate, apply bool, record func(removal)) dirResult {
	res := dirResult{candidate: c}
	cutoff := e.now.Add(-time.Duration(c.Days) * 24 * time.Hour)
	// walk reports whether dir is empty now and whether this run removed
	// something below it.
	var walk func(dir string, top bool) (bool, bool)
	walk = func(dir string, top bool) (bool, bool) {
		ents, err := os.ReadDir(dir)
		if err != nil {
			res.Failed++
			return false, false
		}
		for _, d := range ents {
			if d.Name() == ".git" {
				return false, false // a repository below the marker is left whole
			}
		}
		left, touched := 0, false
		for _, d := range ents {
			p := filepath.Join(dir, d.Name())
			switch {
			case top && d.Name() == e.cfg.Scan.Marker:
				left++
			case d.Type()&fs.ModeSymlink != 0:
				res.Links++
				left++
			case d.IsDir():
				if skipNames[strings.ToLower(d.Name())] || e.protected(p) {
					res.Protected++
					left++
					continue
				}
				empty, below := walk(p, false)
				if !empty {
					left++
					touched = touched || below
					continue
				}
				// An empty directory goes when this run emptied it or it is old;
				// one an agent has just made stays.
				st, err := os.Lstat(p)
				if err != nil || !(below || st.ModTime().Before(cutoff)) {
					left++
					continue
				}
				if !apply || os.Remove(p) != nil {
					left++
					continue
				}
				res.DirsGone++
				touched = true
			case !d.Type().IsRegular():
				left++
			case e.patternProtected(d.Name()):
				res.Protected++
				left++
			default:
				st, err := d.Info()
				if err != nil {
					res.Failed++
					left++
					continue
				}
				if !st.ModTime().Before(cutoff) {
					res.Kept++
					res.KeptBytes += st.Size()
					left++
					continue
				}
				rm := removal{Time: e.now.UTC().Format(time.RFC3339), Dir: c.Dir, Path: p, Bytes: st.Size(), Modified: st.ModTime().UTC().Format(time.RFC3339), DryRun: !apply}
				if apply {
					if err := os.Remove(p); err != nil {
						rm.Error = err.Error()
						res.Failed++
						left++
						record(rm)
						continue
					}
					touched = true
				} else {
					left++
				}
				res.Files++
				res.Bytes += st.Size()
				record(rm)
			}
		}
		return left == 0, touched
	}
	walk(c.Dir, true)
	return res
}

func (e *env) lock() (func(), error) {
	f, err := os.OpenFile(filepath.Join(e.data, lockFile), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fail(exitConflict, "another sweep is running")
	}
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

func (e *env) sweep(dry bool) error {
	if err := e.needData(); err != nil {
		return err
	}
	unlock, err := e.lock()
	if err != nil {
		return err
	}
	defer unlock()
	cands, reg, scanErrs, err := e.candidates()
	if err != nil {
		return err
	}
	var lines [][]byte
	record := func(r removal) {
		b, _ := json.Marshal(r)
		lines = append(lines, b)
	}
	results := []dirResult{}
	forgotten := []string{}
	files, dirs, refused := 0, 0, 0
	var bytes int64
	for _, c := range cands {
		if c.Refused != "" {
			refused++
			if c.Registered && !exists(filepath.Join(c.Dir, e.cfg.Scan.Marker)) && !dry {
				forgotten = append(forgotten, c.Dir)
			}
			results = append(results, dirResult{candidate: c})
			continue
		}
		r := e.sweepDir(c, !dry, record)
		results = append(results, r)
		dirs++
		files += r.Files
		bytes += r.Bytes
	}
	if len(forgotten) > 0 {
		kept := reg.Dirs[:0]
		for _, d := range reg.Dirs {
			gone := false
			for _, f := range forgotten {
				gone = gone || f == d
			}
			if !gone {
				kept = append(kept, d)
			}
		}
		reg.Dirs = kept
		if err := e.saveRegistry(reg); err != nil {
			return err
		}
	}
	sum := map[string]any{"time": e.now.UTC().Format(time.RFC3339), "summary": true, "dry_run": dry, "dirs": dirs, "files": files, "bytes": bytes, "refused": refused, "forgotten": forgotten, "scan_errors": scanErrs}
	b, _ := json.Marshal(sum)
	lines = append(lines, b)
	if err := e.appendLog(lines); err != nil {
		return err
	}
	verb := "removed"
	if dry {
		verb = "would remove"
	}
	if !dry || files > 0 {
		e.emit("swept", fmt.Sprintf("%d dirs", dirs), fmt.Sprintf("work files: %s %d files (%s) in %d directories; %d refused", verb, files, size(bytes), dirs, refused),
			map[string]any{"dry_run": dry, "dirs": dirs, "files": files, "bytes": bytes, "refused": refused, "forgotten": len(forgotten)})
	}
	out := map[string]any{"dry_run": dry, "dirs": results, "files": files, "bytes": bytes, "refused": refused, "forgotten": forgotten, "scan_errors": scanErrs}
	return e.print(out, func() {
		for _, r := range results {
			if r.Refused != "" {
				fmt.Fprintf(e.out, "refused  %s: %s\n", r.Dir, r.Refused)
				continue
			}
			fmt.Fprintf(e.out, "%-8s %s: %d files (%s) older than %d days; %d newer files kept (%s)\n", verbShort(dry), r.Dir, r.Files, size(r.Bytes), r.Days, r.Kept, size(r.KeptBytes))
		}
		if dry {
			for _, l := range lines[:len(lines)-1] {
				var r removal
				_ = json.Unmarshal(l, &r)
				fmt.Fprintf(e.out, "  %s (%s, %s)\n", r.Path, size(r.Bytes), r.Modified[:10])
			}
		}
		fmt.Fprintf(e.out, "%s %d files, %s, in %d directories\n", verb, files, size(bytes), dirs)
	})
}

func verbShort(dry bool) string {
	if dry {
		return "due"
	}
	return "swept"
}

func (e *env) list() error {
	if err := e.needData(); err != nil {
		return err
	}
	cands, _, scanErrs, err := e.candidates()
	if err != nil {
		return err
	}
	results := []dirResult{}
	for _, c := range cands {
		if c.Refused != "" {
			results = append(results, dirResult{candidate: c})
			continue
		}
		results = append(results, e.sweepDir(c, false, func(removal) {}))
	}
	return e.print(map[string]any{"dirs": results, "roots": e.cfg.Scan.Roots, "scan_errors": scanErrs}, func() {
		if len(results) == 0 {
			fmt.Fprintln(e.out, "no directory holds work files")
		}
		for _, r := range results {
			if r.Refused != "" {
				fmt.Fprintf(e.out, "refused  %s: %s\n", r.Dir, r.Refused)
				continue
			}
			fmt.Fprintf(e.out, "%2d days  %s: %d files due (%s), %d newer (%s)\n", r.Days, r.Dir, r.Files, size(r.Bytes), r.Kept, size(r.KeptBytes))
		}
	})
}

// ---- log ---------------------------------------------------------------------------------

func (e *env) appendLog(lines [][]byte) error {
	p := filepath.Join(e.data, logFile)
	old, err := os.ReadFile(p)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	all := strings.Split(strings.TrimRight(string(old), "\n"), "\n")
	if len(old) == 0 {
		all = nil
	}
	for _, l := range lines {
		all = append(all, string(l))
	}
	if len(all) > e.cfg.Log.KeepLines {
		all = all[len(all)-e.cfg.Log.KeepLines:]
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, []byte(strings.Join(all, "\n")+"\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func (e *env) showLog(args []string) error {
	if err := e.needData(); err != nil {
		return err
	}
	n := 50
	if len(args) == 2 && args[0] == "--last" {
		v, err := strconv.Atoi(args[1])
		if err != nil || v < 1 {
			return fail(exitUsage, "--last needs a positive number")
		}
		n = v
	} else if len(args) != 0 {
		return fail(exitUsage, "usage: log [--last N]")
	}
	b, err := os.ReadFile(filepath.Join(e.data, logFile))
	if errors.Is(err, fs.ErrNotExist) {
		b, err = nil, nil
	}
	if err != nil {
		return err
	}
	lines := []string{}
	if s := strings.TrimRight(string(b), "\n"); s != "" {
		lines = strings.Split(s, "\n")
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	if e.json {
		raw := make([]json.RawMessage, len(lines))
		for i, l := range lines {
			raw[i] = json.RawMessage(l)
		}
		return e.print(raw, nil)
	}
	for _, l := range lines {
		fmt.Fprintln(e.out, l)
	}
	return nil
}

// ---- output ------------------------------------------------------------------------------

func size(b int64) string {
	switch {
	case b >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(b)/(1<<30))
	case b >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(b)/(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.1f kB", float64(b)/(1<<10))
	}
	return fmt.Sprintf("%d B", b)
}

func (e *env) emit(action, subject, summary string, payload map[string]any) {
	if e.events == "" {
		return
	}
	b, _ := json.Marshal(map[string]any{"action": "workfiles." + action, "subject": subject, "summary": summary, "payload": payload})
	f, err := os.OpenFile(e.events, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

func (e *env) print(v any, text func()) error {
	if e.json || text == nil {
		enc := json.NewEncoder(e.out)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	}
	text()
	return nil
}
