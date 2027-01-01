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
	"unicode/utf8"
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

// Agent is one agent the worker can run: an entry of its own agents list
// (the fallback) or one the fleet registry answered with (DECISIONS.md 43).
type Agent struct {
	Name           string   `json:"name"`
	Command        []string `json:"command"`
	Adapter        string   `json:"adapter"`
	Tier           string   `json:"tier"`
	TimeoutSeconds int      `json:"timeout_seconds"`
	PassEnv        []string `json:"pass_env"`

	// Known only for fleet agents; never read from the worker's own config.
	Source  string   `json:"-"`
	Driver  string   `json:"-"`
	Access  string   `json:"-"`
	Models  []string `json:"-"`
	Efforts []string `json:"-"`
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
		// What a usage limit looks like, and whose jobs wait for its reset.
		LimitPattern     string   `json:"limit_pattern"`
		LimitWaitMinutes int      `json:"limit_wait_minutes"`
		LimitWaitActors  []string `json:"limit_wait_actors"`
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
		// ConversationMinutes is how long one stamp covers the human's own next
		// messages in the same conversation; 0 = every message needs its own.
		ConversationMinutes int `json:"conversation_minutes"`
		// RunMinutes is how long one stamp may cover all the jobs of a run that
		// a module of RunActors asks for; 0 = every job needs its own.
		RunMinutes int      `json:"run_minutes"`
		RunActors  []string `json:"run_actors"`
		// HumanActors are the places the one human works from: what one of them
		// started, another may continue. Never a module (DECISIONS.md 88).
		HumanActors []string `json:"human_actors"`
	} `json:"gate"`
	Tasks struct {
		Sync bool `json:"sync"`
	} `json:"tasks"`
	Redact struct {
		Patterns []string `json:"patterns"`
	} `json:"redact"`
	Fleet struct {
		Module string `json:"module"`
	} `json:"fleet"`
	Sessions struct {
		Module string `json:"module"`
		// Keep saves the conversation of every full-access agent that can, so that the human can read it.
		Keep bool `json:"keep"`
	} `json:"sessions"`
	// Messages are what the human writes to a job after it was queued (inbox.go).
	Messages struct {
		Live      bool     `json:"live"`
		Actors    []string `json:"actors"`
		MaxBytes  int      `json:"max_bytes"`
		MaxPerJob int      `json:"max_per_job"`
	} `json:"messages"`
	// Projects names the module that keeps a card per project; "" = none.
	Projects struct {
		Module string `json:"module"`
	} `json:"projects"`
	Page struct {
		// Talks are the requesters whose jobs are turns of a conversation, not work.
		Talks []string `json:"talks"`
	} `json:"page"`
	Prompt struct {
		Rules string `json:"rules"`
	} `json:"prompt"`
	Workdir struct {
		Exclude []string `json:"exclude"`
		Roots   []string `json:"roots"`
		Actors  []string `json:"actors"`
	} `json:"workdir"`
	Tools struct {
		Actors  []string     `json:"actors"`
		Servers []ToolServer `json:"servers"`
	} `json:"tools"`
	Agents []Agent `json:"agents"`

	redact     []*regexp.Regexp
	limitRe    *regexp.Regexp
	agents     map[string]Agent
	perAdapter map[string]int
	toolSets   map[string][]ToolServer
}

// Defaults returns the values of config.default.toml.
func Defaults() Config {
	var c Config
	c.Limits.MaxParallel, c.Limits.PerAgent, c.Limits.PerAdapter = 4, 1, []string{}
	c.Run.TimeoutSeconds, c.Run.OutputMaxBytes, c.Run.PollMS = 900, 262144, 500
	c.Run.AliveSeconds, c.Run.SweepSeconds = 15, 30
	c.Run.LimitPattern = `(?i)(\byou['’]?ve (?:hit|reached) (?:your|the|a) (?:[\w'’-]+ ){0,5}?(?:limit|budget)\b|\b(?:usage|session|weekly|5-hour|spend) limit reached|\bout of (?:extra usage|usage credits)|\bcredit balance is too low|rate.?limit|temporarily limiting requests|too many requests|\bquota\b|\b429\b)`
	c.Run.LimitWaitMinutes, c.Run.LimitWaitActors = 30, []string{"cli", "web", "tui"}
	c.Queue.PromptMaxBytes, c.Queue.MaxActive, c.Queue.KeepFinished = 12000, 100, 500
	c.Gate.Tiers, c.Gate.Requester, c.Gate.RecheckSeconds = []string{"exec"}, "worker", 60
	c.Gate.RunActors = []string{"module:workflows"}
	c.Gate.HumanActors = []string{"cli", "web", "tui"}
	c.Tasks.Sync = true
	c.Redact.Patterns = []string{}
	c.Fleet.Module = "fleet"
	c.Sessions.Module = "sessions"
	c.Messages.Actors, c.Messages.MaxBytes, c.Messages.MaxPerJob = []string{"web", "tui"}, 4000, 20
	c.Page.Talks = []string{"module:assistant"}
	c.Workdir.Roots, c.Workdir.Actors = []string{}, []string{"cli", "web", "tui"}
	c.Workdir.Exclude = []string{}
	c.Tools.Actors = []string{"cli", "web", "tui"}
	c.Tools.Servers = []ToolServer{{Command: []string{}, Env: []string{}}}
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
		{"run.limit_wait_minutes", c.Run.LimitWaitMinutes, 1, 1440},
		{"queue.prompt_max_bytes", c.Queue.PromptMaxBytes, 1, 60000},
		{"queue.max_active", c.Queue.MaxActive, 1, 10000},
		{"queue.keep_finished", c.Queue.KeepFinished, 0, 100000},
		{"gate.recheck_seconds", c.Gate.RecheckSeconds, 5, 3600},
		{"gate.conversation_minutes", c.Gate.ConversationMinutes, 0, 1440},
		{"gate.run_minutes", c.Gate.RunMinutes, 0, 43200},
		{"messages.max_bytes", c.Messages.MaxBytes, 1, 8000},
		{"messages.max_per_job", c.Messages.MaxPerJob, 0, 200},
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
	for _, a := range c.Gate.RunActors {
		if a == "" || strings.ContainsAny(a, " \t\n") {
			return bad("gate.run_actors", "%q is not an actor name", a)
		}
	}
	for key, list := range map[string][]string{"gate.human_actors": c.Gate.HumanActors, "messages.actors": c.Messages.Actors} {
		for _, a := range list {
			// A colon stands only in the names of programs: module:NAME, core:schedule.
			if a == "" || strings.ContainsAny(a, " \t\n:") {
				return bad(key, "%q is not a place the human works from, such as cli, web or tui; a module never is", a)
			}
		}
	}
	re, err := regexp.Compile(c.Run.LimitPattern)
	if err != nil || c.Run.LimitPattern == "" {
		return bad("run.limit_pattern", "is not a non-empty RE2 pattern")
	}
	c.limitRe = re
	for _, a := range c.Run.LimitWaitActors {
		if a == "" || strings.ContainsAny(a, " \t\n") {
			return bad("run.limit_wait_actors", "%q is not an actor name", a)
		}
	}
	c.redact = nil
	for _, p := range c.Redact.Patterns {
		re, err := regexp.Compile(p)
		if err != nil {
			return bad("redact.patterns", "%q: %v", p, err)
		}
		c.redact = append(c.redact, re)
	}
	if c.Fleet.Module != "" && !nameRe.MatchString(c.Fleet.Module) {
		return bad("fleet.module", "%q must be a module name or \"\"", c.Fleet.Module)
	}
	if len(c.Prompt.Rules) > 4000 || !utf8.ValidString(c.Prompt.Rules) || strings.ContainsRune(c.Prompt.Rules, 0) {
		return bad("prompt.rules", "must be UTF-8 text without NUL bytes of at most 4000 bytes")
	}
	if c.Sessions.Module != "" && !nameRe.MatchString(c.Sessions.Module) {
		return bad("sessions.module", "%q must be a module name or \"\"", c.Sessions.Module)
	}
	if c.Projects.Module != "" && !nameRe.MatchString(c.Projects.Module) {
		return bad("projects.module", "%q must be a module name or \"\"", c.Projects.Module)
	}
	for _, x := range c.Workdir.Exclude {
		if !filepath.IsAbs(x) || filepath.Clean(x) != x || x == "/" {
			return bad("workdir.exclude", "%q must be a clean absolute path other than /", x)
		}
	}
	for _, a := range c.Page.Talks {
		if a == "" || strings.ContainsAny(a, " \t\n") {
			return bad("page.talks", "%q is not an actor name", a)
		}
	}
	for _, r := range c.Workdir.Roots {
		if !filepath.IsAbs(r) || filepath.Clean(r) != r {
			return bad("workdir.roots", "%q must be a clean absolute path", r)
		}
	}
	for _, a := range c.Workdir.Actors {
		if a == "" || strings.ContainsAny(a, " \t\n") {
			return bad("workdir.actors", "%q is not an actor name", a)
		}
	}
	if err := c.checkTools(); err != nil {
		return err
	}
	c.agents = map[string]Agent{}
	for i, a := range c.Agents {
		key := fmt.Sprintf("agents[%d]", i)
		a.Source, a.Driver, a.Access, a.Models, a.Efforts = "worker", "", "", nil, nil
		if err := checkAgent(&a, c.Run.TimeoutSeconds); err != nil {
			return bad(key, "%v", err)
		}
		if _, dup := c.agents[a.Name]; dup {
			return bad(key+".name", "%q is used twice", a.Name)
		}
		c.agents[a.Name] = a
	}
	return nil
}

// checkAgent applies the worker's rules to one agent, from its own config or
// from the fleet, and fills the adapter label and the timeout.
func checkAgent(a *Agent, defTimeout int) error {
	if !nameRe.MatchString(a.Name) {
		return fmt.Errorf("name %q is not a kebab-case name", a.Name)
	}
	if len(a.Command) == 0 || a.Command[0] == "" {
		return fmt.Errorf("%s: command needs a program", a.Name)
	}
	for _, arg := range a.Command {
		if strings.ContainsRune(arg, 0) {
			return fmt.Errorf("%s: command holds a NUL byte", a.Name)
		}
	}
	if a.Adapter == "" {
		a.Adapter = filepath.Base(a.Command[0])
	}
	if !labelRe.MatchString(a.Adapter) {
		return fmt.Errorf("%s: adapter %q is not a label", a.Name, a.Adapter)
	}
	if !slices.Contains(Tiers, a.Tier) {
		return fmt.Errorf("%s: tier %q is not read, write or exec", a.Name, a.Tier)
	}
	if a.TimeoutSeconds < 0 || a.TimeoutSeconds > 86400 {
		return fmt.Errorf("%s: timeout_seconds must be 0-86400", a.Name)
	}
	if a.TimeoutSeconds == 0 {
		a.TimeoutSeconds = defTimeout
	}
	if a.PassEnv == nil {
		a.PassEnv = []string{}
	}
	for _, v := range a.PassEnv {
		if !envNameRe.MatchString(v) || strings.HasPrefix(v, "KOMBINAT_") || secretNameRe.MatchString(v) || v == "PATH" {
			return fmt.Errorf("%s: pass_env %q is refused (KOMBINAT_*, PATH and secret-shaped names never pass)", a.Name, v)
		}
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
