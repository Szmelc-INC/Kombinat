// Package config is the config registry: the core defaults plus every
// module's config.default.toml, overlaid by the Kombinat root's
// config/<name>.toml (tracked, team) and config/<name>.local.toml
// (gitignored, personal). Overrides are validated against the defaults:
// an unknown key or a value of another type is an error naming file and key,
// and nothing from that file is applied.
package config

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

//go:embed core.default.toml
var coreDefaults []byte

// CoreName is the namespace of the core config; no module may use it.
const CoreName = "core"

// Dir is the directory, relative to the root, that holds config overrides.
const Dir = "config"

// DefaultsFile is the file every module ships with its exhaustive defaults.
const DefaultsFile = "config.default.toml"

// Table is one parsed TOML table.
type Table = map[string]any

var nameRe = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

// ValidName reports whether name is a valid kebab-case module name.
func ValidName(name string) bool { return nameRe.MatchString(name) && name != CoreName }

// Error is one config problem, located by file and dotted key.
type Error struct {
	File string
	Key  string
	Msg  string
}

func (e *Error) Error() string {
	if e.Key == "" {
		return e.File + ": " + e.Msg
	}
	return e.File + ": " + e.Key + ": " + e.Msg
}

// Errors is a list of config problems; it is an error when non-empty.
type Errors []*Error

func (es Errors) Error() string {
	lines := make([]string, len(es))
	for i, e := range es {
		lines[i] = e.Error()
	}
	return strings.Join(lines, "\n")
}

// Registry is the merged configuration of one Kombinat root.
type Registry struct {
	Root    string
	Core    Table
	Modules map[string]Table
	// Problems lists module config errors; a module with a problem is left
	// out of Modules, while the core and every other module stay usable.
	Problems Errors
	// ModuleProblems holds the same errors by module directory name.
	ModuleProblems map[string]Errors
}

func (r *Registry) problem(name string, errs ...*Error) {
	r.Problems = append(r.Problems, errs...)
	r.ModuleProblems[name] = append(r.ModuleProblems[name], errs...)
}

// Load reads and validates the core config and every module config under root.
// A core config problem is returned as Errors; module problems land in
// Registry.Problems.
func Load(root string) (*Registry, error) {
	defaults, err := parse("core.default.toml (built in)", coreDefaults)
	if err != nil {
		return nil, err
	}
	core, errs := overlay(root, CoreName, defaults, checkCore)
	if len(errs) > 0 {
		return nil, errs
	}
	return (&Registry{Root: root, Core: core}).Reload()
}

// Reload reads every module config again under the same core config.
func (r *Registry) Reload() (*Registry, error) {
	root, core := r.Root, r.Core
	reg := &Registry{Root: root, Core: core, Modules: map[string]Table{}, ModuleProblems: map[string]Errors{}}

	dir := String(core, "modules.dir")
	entries, err := os.ReadDir(reg.Path(dir))
	if errors.Is(err, os.ErrNotExist) {
		return reg, nil
	}
	if err != nil {
		return nil, Errors{{File: dir, Msg: err.Error()}}
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		rel := filepath.ToSlash(filepath.Join(dir, name, DefaultsFile))
		if !ValidName(name) {
			reg.problem(name, &Error{File: rel, Msg: "module directory name must be kebab-case and not \"core\""})
			continue
		}
		data, err := os.ReadFile(reg.Path(filepath.Join(dir, name, DefaultsFile)))
		if err != nil {
			reg.problem(name, &Error{File: rel, Msg: "cannot read module defaults: " + errMsg(err)})
			continue
		}
		defs, err := parse(rel, data)
		if err != nil {
			reg.problem(name, err.(*Error))
			continue
		}
		merged, errs := overlay(root, name, defs, nil)
		if len(errs) > 0 {
			reg.problem(name, errs...)
			continue
		}
		reg.Modules[name] = merged
	}
	return reg, nil
}

// checkCore enforces the core value ranges that types alone cannot express,
// on one override file.
func checkCore(file string, over Table) Errors {
	var errs Errors
	if v, ok := Lookup(over, "api.port"); ok {
		if p := v.(int64); p < 0 || p > 65535 {
			errs = append(errs, &Error{File: file, Key: "api.port", Msg: fmt.Sprintf("must be 0-65535, got %d", p)})
		}
	}
	if v, ok := Lookup(over, "runtime.timeout_seconds"); ok {
		if n := v.(int64); n < 1 || n > 3600 {
			errs = append(errs, &Error{File: file, Key: "runtime.timeout_seconds", Msg: fmt.Sprintf("must be 1-3600, got %d", n)})
		}
	}
	for _, key := range []string{"modules.dir", "store.path"} {
		if v, ok := Lookup(over, key); ok && v.(string) == "" {
			errs = append(errs, &Error{File: file, Key: key, Msg: "must not be empty"})
		}
	}
	if v, ok := Lookup(over, "modules.grants"); ok {
		for i, e := range v.([]any) {
			key := fmt.Sprintf("modules.grants[%d]", i)
			s, isStr := e.(string)
			if !isStr {
				errs = append(errs, &Error{File: file, Key: key, Msg: "want string, got " + kind(e)})
				continue
			}
			name, grant, found := strings.Cut(s, ":")
			if !found || !ValidName(name) || (grant != "*" && !IsGrant(grant)) {
				errs = append(errs, &Error{File: file, Key: key, Msg: fmt.Sprintf("%q must be NAME:GRANT with a kebab-case module name and one of %s or *", s, strings.Join(Grants, ", "))})
			}
		}
	}
	if v, ok := Lookup(over, "agents.max_depth"); ok {
		if n := v.(int64); n < 0 || n > MaxAgentDepth {
			errs = append(errs, &Error{File: file, Key: "agents.max_depth", Msg: fmt.Sprintf("must be 0-%d, got %d", MaxAgentDepth, n)})
		}
	}
	if v, ok := Lookup(over, "agents.calls"); ok {
		for i, e := range v.([]any) {
			s, _ := e.(string)
			name, kind, _ := strings.Cut(s, ":")
			if !ValidName(name) || (kind != "cli" && kind != "api") {
				errs = append(errs, &Error{File: file, Key: fmt.Sprintf("agents.calls[%d]", i), Msg: fmt.Sprintf("%v must be \"NAME:cli\" or \"NAME:api\" with a kebab-case module name", e)})
			}
		}
	}
	if v, ok := Lookup(over, "runtime.pass_env"); ok {
		for i, e := range v.([]any) {
			key := fmt.Sprintf("runtime.pass_env[%d]", i)
			s, _ := e.(string) // element types are checked against the default
			if !envNameRe.MatchString(s) || s == "PATH" || strings.HasPrefix(s, "KOMBINAT_") || secretNameRe.MatchString(s) {
				errs = append(errs, &Error{File: file, Key: key, Msg: fmt.Sprintf("%q must be an upper-case variable name other than PATH, KOMBINAT_* or a secret-shaped name", s)})
			}
		}
	}
	return errs
}

// MaxAgentDepth is the highest agents.max_depth.
const MaxAgentDepth = 8

// Grants are the powers an operator may grant a module (modules.grants).
var Grants = []string{"actors.issue", "env", "events.read", "modules.call", "modules.lifecycle", "schedule", "worker"}

// IsGrant reports whether g is one of Grants.
func IsGrant(g string) bool {
	for _, x := range Grants {
		if x == g {
			return true
		}
	}
	return false
}

var (
	envNameRe    = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)
	secretNameRe = regexp.MustCompile(`(?i)(TOKEN|SECRET|PASSWORD|PASSWD|API_?KEY|CREDENTIAL|PRIVATE_?KEY|COOKIE|AUTH)`)
)

// GrantsFor returns what the core config grants the module name: grant names,
// or "*" for everything the module asks for. Validated config only.
func GrantsFor(core Table, name string) []string {
	v, _ := Lookup(core, "modules.grants")
	list, _ := v.([]any)
	var out []string
	for _, e := range list {
		s, _ := e.(string)
		if n, g, ok := strings.Cut(s, ":"); ok && n == name {
			out = append(out, g)
		}
	}
	return out
}

// Strings returns the strings at a dotted key; validated keys always exist.
func Strings(t Table, dotted string) []string {
	v, _ := Lookup(t, dotted)
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, e := range list {
		if s, ok := e.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// Path resolves p against the root unless it is absolute.
func (r *Registry) Path(p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(r.Root, p)
}

// overlay applies config/<name>.toml, then config/<name>.local.toml, onto
// defaults; check, when set, adds value checks per override file.
func overlay(root, name string, defaults Table, check func(file string, over Table) Errors) (Table, Errors) {
	merged := defaults
	var errs Errors
	for _, file := range []string{name + ".toml", name + ".local.toml"} {
		rel := Dir + "/" + file
		data, err := os.ReadFile(filepath.Join(root, Dir, file))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			errs = append(errs, &Error{File: rel, Msg: errMsg(err)})
			continue
		}
		over, err := parse(rel, data)
		if err != nil {
			errs = append(errs, err.(*Error))
			continue
		}
		ve := validate(rel, "", defaults, over)
		if len(ve) == 0 && check != nil {
			ve = check(rel, over)
		}
		if len(ve) > 0 {
			errs = append(errs, ve...)
			continue
		}
		merged = merge(merged, over)
	}
	return merged, errs
}

func errMsg(err error) string {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

func parse(file string, data []byte) (Table, error) {
	t := Table{}
	if _, err := toml.Decode(string(data), &t); err != nil {
		var pe toml.ParseError
		if errors.As(err, &pe) {
			return nil, &Error{File: file, Key: pe.LastKey, Msg: fmt.Sprintf("line %d: %s", pe.Position.Line, pe.Message)}
		}
		return nil, &Error{File: file, Msg: err.Error()}
	}
	return t, nil
}

// kind names a TOML value type the way errors show it.
func kind(v any) string {
	switch v.(type) {
	case string:
		return "string"
	case int64:
		return "integer"
	case float64:
		return "float"
	case bool:
		return "boolean"
	case time.Time: // offset and local date-times alike
		return "datetime"
	case []map[string]any:
		return "array of tables"
	case []any:
		return "array"
	case map[string]any:
		return "table"
	}
	return fmt.Sprintf("%T", v)
}

func sortedKeys(t Table) []string {
	keys := make([]string, 0, len(t))
	for k := range t {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// validate checks over against the shape and types of def.
func validate(file, prefix string, def, over Table) Errors {
	var errs Errors
	for _, k := range sortedKeys(over) {
		key := k
		if prefix != "" {
			key = prefix + "." + k
		}
		v := over[k]
		d, ok := def[k]
		if !ok {
			errs = append(errs, &Error{File: file, Key: key, Msg: "unknown key"})
			continue
		}
		if dk, vk := kind(d), kind(v); dk != vk {
			errs = append(errs, &Error{File: file, Key: key, Msg: "want " + dk + ", got " + vk})
			continue
		}
		switch dv := d.(type) {
		case map[string]any:
			errs = append(errs, validate(file, key, dv, v.(map[string]any))...)
		case []any:
			if len(dv) == 0 {
				continue
			}
			want := kind(dv[0])
			for i, e := range v.([]any) {
				if got := kind(e); got != want {
					errs = append(errs, &Error{File: file, Key: fmt.Sprintf("%s[%d]", key, i), Msg: "want " + want + ", got " + got})
				}
			}
		case []map[string]any:
			if len(dv) == 0 {
				continue
			}
			for i, e := range v.([]map[string]any) {
				errs = append(errs, validate(file, fmt.Sprintf("%s[%d]", key, i), dv[0], e)...)
			}
		}
	}
	return errs
}

// merge returns dst overlaid by src: tables merge, arrays and scalars replace.
func merge(dst, src Table) Table {
	out := make(Table, len(dst))
	for k, v := range dst {
		out[k] = v
	}
	for k, v := range src {
		if st, ok := v.(map[string]any); ok {
			if dt, ok := out[k].(map[string]any); ok {
				out[k] = merge(dt, st)
				continue
			}
		}
		out[k] = v
	}
	return out
}

// Lookup returns the value at a dotted key.
func Lookup(t Table, dotted string) (any, bool) {
	var cur any = t
	for _, part := range strings.Split(dotted, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = m[part]; !ok {
			return nil, false
		}
	}
	return cur, true
}

// String returns the string at a dotted key; validated keys always exist.
func String(t Table, dotted string) string {
	v, _ := Lookup(t, dotted)
	s, _ := v.(string)
	return s
}

// Int returns the integer at a dotted key; validated keys always exist.
func Int(t Table, dotted string) int64 {
	v, _ := Lookup(t, dotted)
	n, _ := v.(int64)
	return n
}
