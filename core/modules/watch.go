package modules

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/Szmelc-INC/Kombinat/core/config"
)

// Prints names what discovery and the interfaces read: the names, sizes and
// times of the files of every module directory, under its name, and of the
// config directory, under "". Equal prints mean nothing has to be discovered
// again.
func Prints(reg *config.Registry) map[string]string {
	out := map[string]string{"": printDir(filepath.Join(reg.Root, config.Dir), 0)}
	dir := reg.Path(config.String(reg.Core, "modules.dir"))
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.IsDir() {
			out[e.Name()] = printDir(filepath.Join(dir, e.Name()), 2)
		}
	}
	return out
}

// printDir lists the files of dir and, depth levels down, of its directories.
// Hidden names (editor files, checkouts) are left out.
func printDir(dir string, depth int) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err.Error()
	}
	var b strings.Builder
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		info, err := os.Stat(path)
		switch {
		case err != nil:
			fmt.Fprintf(&b, "%q!", e.Name())
		case !info.IsDir():
			fmt.Fprintf(&b, "%q:%d:%d;", e.Name(), info.Size(), info.ModTime().UnixNano())
		case depth > 0:
			fmt.Fprintf(&b, "%q{%s}", e.Name(), printDir(path, depth-1))
		}
	}
	return b.String()
}

// Change names the modules that differ between two discoveries.
type Change struct {
	Added   []string
	Removed []string
	Changed []string
	// Invalid are modules with problems they did not have before.
	Invalid []*Module
}

// Empty reports whether nothing differs.
func (c Change) Empty() bool { return len(c.Added)+len(c.Removed)+len(c.Changed) == 0 }

// Compare lists what changed from old to now; the prints tell apart a module
// whose files changed but whose description did not.
func Compare(old, now []*Module, oldPrints, nowPrints map[string]string) Change {
	c := Change{Added: []string{}, Removed: []string{}, Changed: []string{}}
	was := make(map[string]*Module, len(old))
	for _, m := range old {
		was[m.Name] = m
	}
	for _, m := range now {
		o, ok := was[m.Name]
		delete(was, m.Name)
		if !ok {
			c.Added = append(c.Added, m.Name)
		} else if oldPrints[m.Name] != nowPrints[m.Name] || !reflect.DeepEqual(o, m) {
			c.Changed = append(c.Changed, m.Name)
		}
		if !m.Valid() && (!ok || !reflect.DeepEqual(o.Problems, m.Problems)) {
			c.Invalid = append(c.Invalid, m)
		}
	}
	for _, m := range old {
		if _, gone := was[m.Name]; gone {
			c.Removed = append(c.Removed, m.Name)
		}
	}
	return c
}
