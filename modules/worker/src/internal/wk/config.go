// Package wk is the worker module: a job queue in KOMBINAT_DATA, a loop that
// claims jobs within limits and runs agent adapters, and the CLI over both.
// Other modules (tasks, approvals) are reached only through the module bus
// (DECISIONS.md 35 and 41).
package wk

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Tiers in order of power.
var Tiers = []string{"read", "write", "exec"}

var (
	nameRe    = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
	labelRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	envNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	// secretNameRe marks variable names that look like they hold a secret.
	secretNameRe = regexp.MustCompile(`(?i)(token|secret|passw|api_?key|private|credential|auth)`)
)

// Agent is one configured adapter until the fleet module keeps the registry.
type Agent struct {
	Name           string   `json:"name"`
	Command        []string `json:"command"`
	Adapter        string   `json:"adapter"`
	Tier           string   `json:"tier"`
	TimeoutSeconds int      `json:"timeout_seconds"`
	PassEnv        []string `json:"pass_env"`
}

// Config mirrors config.default.toml.
type Config struct {
	Limits struct {
		MaxParallel int      `json:"max_parallel"`
		PerAgent    int      `json:"per_agent"`
		PerAdapter  []string `json:"per_adapter"`
	} `json:"limits"`
	Run struct {
		TimeoutSeconds int `json:"timeout_seconds"`
		OutputMaxBytes int `json:"output_max_bytes"`
		PollMS         int `json:"poll_ms"`
		AliveSeconds   int `json:"alive_seconds"`
		SweepSeconds   int `json:"sweep_seconds"`
	} `json:"run"`
	Queue struct {
		PromptMaxBytes int `json:"prompt_max_bytes"`
		MaxActive      int `json:"max_active"`
		KeepFinished   int `json:"keep_finished"`
	} `json:"queue"`
	Gate struct {
		Tiers          []string `json:"tiers"`
		Requester      string   `json:"requester"`
		RecheckSeconds int      `json:"recheck_seconds"`
	} `json:"gate"`
	Tasks struct {
		Sync bool `json:"sync"`
	} `json:"tasks"`
	Redact struct {
		Patterns []string `json:"patterns"`
	} `json:"redact"`
	Agents []Agent `json:"agents"`

	redact     []*regexp.Regexp
	agents     map[string]Agent
	perAdapter map[string]int
}

// Defaults returns the values of config.default.toml.
func Defaults() Config {
	var c Config
	c.Limits.MaxParallel, c.Limits.PerAgent, c.Limits.PerAdapter = 4, 1, []string{}
	c.Run.TimeoutSeconds, c.Run.OutputMaxBytes, c.Run.PollMS = 900, 262144, 500
	c.Run.AliveSeconds, c.Run.SweepSeconds = 15, 30
	c.Queue.PromptMaxBytes, c.Queue.MaxActive, c.Queue.KeepFinished = 12000, 100, 500
	c.Gate.Tiers, c.Gate.Requester, c.Gate.RecheckSeconds = []string{"exec"}, "worker", 60
	c.Tasks.Sync = true
	c.Redact.Patterns = []string{}
	c.Agents = []Agent{{Name: "echo", Command: []string{"cat"}, Adapter: "cat", Tier: "read", TimeoutSeconds: 60, PassEnv: []string{}}}
	return c
}

// LoadConfig merges KOMBINAT_CONFIG (JSON) over the defaults and checks it.
func LoadConfig(raw string) (Config, error) {
	c := Defaults()
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &c); err != nil {
			return c, fail(exitConfig, "KOMBINAT_CONFIG: %v", err)
		}
	}
	return c, c.check()
}

func (c *Config) check() error {
	bad := func(key, format string, a ...any) error {
		return fail(exitConfig, "%s %s", key, fmt.Sprintf(format, a...))
	}
	ranges := []struct {
		key      string
		v, lo, h int
	}{
		{"limits.max_parallel", c.Limits.MaxParallel, 1, 64},
		{"limits.per_agent", c.Limits.PerAgent, 1, 64},
		{"run.timeout_seconds", c.Run.TimeoutSeconds, 1, 86400},
		{"run.output_max_bytes", c.Run.OutputMaxBytes, 1024, 16 << 20},
		{"run.poll_ms", c.Run.PollMS, 100, 10000},
		{"run.alive_seconds", c.Run.AliveSeconds, 5, 600},
		{"run.sweep_seconds", c.Run.SweepSeconds, 5, 3600},
		{"queue.prompt_max_bytes", c.Queue.PromptMaxBytes, 1, 60000},
		{"queue.max_active", c.Queue.MaxActive, 1, 10000},
		{"queue.keep_finished", c.Queue.KeepFinished, 0, 100000},
		{"gate.recheck_seconds", c.Gate.RecheckSeconds, 5, 3600},
	}
	for _, r := range ranges {
		if r.v < r.lo || r.v > r.h {
			return bad(r.key, "must be %d-%d, got %d", r.lo, r.h, r.v)
		}
	}
	c.perAdapter = map[string]int{}
	for _, e := range c.Limits.PerAdapter {
		k, v, ok := strings.Cut(e, "=")
		n, err := strconv.Atoi(v)
		if !ok || !labelRe.MatchString(k) || err != nil || n < 1 || n > 64 {
			return bad("limits.per_adapter", "%q: want LABEL=N with N 1-64", e)
		}
		if _, dup := c.perAdapter[k]; dup {
			return bad("limits.per_adapter", "names %q twice", k)
		}
		c.perAdapter[k] = n
	}
	for _, t := range c.Gate.Tiers {
		if !slices.Contains(Tiers, t) {
			return bad("gate.tiers", "%q is not read, write or exec", t)
		}
	}
	if !nameRe.MatchString(c.Gate.Requester) {
		return bad("gate.requester", "%q must be a lowercase name", c.Gate.Requester)
	}
	c.redact = nil
	for _, p := range c.Redact.Patterns {
		re, err := regexp.Compile(p)
		if err != nil {
			return bad("redact.patterns", "%q: %v", p, err)
		}
		c.redact = append(c.redact, re)
	}
	c.agents = map[string]Agent{}
	for i, a := range c.Agents {
		name := a.Name
		key := fmt.Sprintf("agents[%d]", i)
		if !nameRe.MatchString(name) {
			return bad(key+".name", "%q is not a kebab-case name", name)
		}
		if _, dup := c.agents[name]; dup {
			return bad(key+".name", "%q is used twice", name)
		}
		if len(a.Command) == 0 || a.Command[0] == "" {
			return bad(key+".command", "needs a program")
		}
		for _, arg := range a.Command {
			if strings.ContainsRune(arg, 0) {
				return bad(key+".command", "holds a NUL byte")
			}
		}
		if a.Adapter == "" {
			a.Adapter = filepath.Base(a.Command[0])
		}
		if !labelRe.MatchString(a.Adapter) {
			return bad(key+".adapter", "%q is not a label", a.Adapter)
		}
		if !slices.Contains(Tiers, a.Tier) {
			return bad(key+".tier", "%q is not read, write or exec", a.Tier)
		}
		if a.TimeoutSeconds < 0 || a.TimeoutSeconds > 86400 {
			return bad(key+".timeout_seconds", "must be 0-86400")
		}
		if a.TimeoutSeconds == 0 {
			a.TimeoutSeconds = c.Run.TimeoutSeconds
		}
		for _, v := range a.PassEnv {
			if !envNameRe.MatchString(v) || strings.HasPrefix(v, "KOMBINAT_") || secretNameRe.MatchString(v) || v == "PATH" {
				return bad(key+".pass_env", "%q is refused (KOMBINAT_*, PATH and secret-shaped names never pass)", v)
			}
		}
		c.agents[name] = a
	}
	return nil
}

// Agent returns a configured agent by name.
func (c *Config) Agent(name string) (Agent, bool) {
	a, ok := c.agents[name]
	return a, ok
}

// AdapterLimit returns the per-adapter limit of label, if any.
func (c *Config) AdapterLimit(label string) (int, bool) {
	n, ok := c.perAdapter[label]
	return n, ok
}

// Gated reports whether jobs of tier t wait for an approval.
func (c *Config) Gated(t string) bool { return slices.Contains(c.Gate.Tiers, t) }
