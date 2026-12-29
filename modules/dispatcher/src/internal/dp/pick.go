package dp

import (
	"fmt"
	"math"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// ---- what the work needs ------------------------------------------------------------

// Need is the role, complexity (1–5) and tools of one piece of work, and the
// capabilities its agent must be registered for. Hold says why it cannot go to
// an agent as it is ("" = it can).
type Need struct {
	Hint       string   `json:"hint,omitempty"`
	Role       string   `json:"role"`
	Complexity int      `json:"complexity"`
	Needs      string   `json:"needs"`
	Can        []string `json:"can,omitempty"`
	Downgraded bool     `json:"downgraded,omitempty"`
	Hold       string   `json:"hold,omitempty"`
}

// NeedIn is what a caller says about the work: a hint, a category and a size
// (a proposal's), or a role, complexity and tools given directly; Dir says the
// caller gave a working directory (enqueue --dir).
type NeedIn struct {
	Hint, Category, Size string
	Role                 string
	Complexity           int
	Needs                string
	Dir                  bool
}

// NeedFor turns what the caller said into a need. Work that changes files runs
// only in a working directory the caller gave (enqueue --dir, checked again by
// the worker); without one it is held, or downgraded to a read-only plan when
// need.no_workdir says so. A directory goes only with such work: the worker
// gives one only to a full-access agent.
func (c Config) NeedFor(in NeedIn) (Need, error) {
	cx := 3
	if in.Size != "" {
		v, ok := c.SizeComplexity[in.Size]
		if !ok {
			return Need{}, fail(exitUsage, "--size %q is not one of %s", in.Size, strings.Join(sortedKeys(c.SizeComplexity), ", "))
		}
		cx = v
	}
	if in.Complexity != 0 {
		if in.Complexity < 1 || in.Complexity > 5 {
			return Need{}, fail(exitUsage, "--complexity must be 1–5")
		}
		cx = in.Complexity
	}
	var n Need
	if in.Role != "" {
		if in.Hint != "" || in.Category != "" {
			return Need{}, fail(exitUsage, "--role replaces --hint and --category; give one or the other")
		}
		if _, ok := c.Roles[in.Role]; !ok {
			return Need{}, fail(exitUsage, "--role %q is not one of %s", in.Role, strings.Join(sortedKeys(c.Roles), ", "))
		}
		needs := in.Needs
		if needs == "" {
			needs = "none"
		}
		if _, ok := Tools[needs]; !ok {
			return Need{}, fail(exitUsage, "--needs %q is not none, read or full", needs)
		}
		n = Need{Role: in.Role, Complexity: cx, Needs: needs}
	} else {
		if in.Needs != "" {
			return Need{}, fail(exitUsage, "--needs goes with --role")
		}
		hint := in.Hint
		if hint == "" && in.Category != "" {
			hint = c.CategoryHints[in.Category]
		}
		if hint == "" {
			hint = c.Need.DefaultHint
		}
		if hint == "human" {
			return Need{Hint: "human", Hold: "the work is for the human (agent hint human)"}, nil
		}
		h, ok := c.Hints[hint]
		if !ok {
			return Need{}, fail(exitUsage, "--hint %q is not one of %s", hint, strings.Join(append(sortedKeys(c.Hints), "human"), ", "))
		}
		n = Need{Hint: hint, Role: h.Role, Complexity: cx, Needs: h.Needs, Can: joinCan(nil, h.Can)}
	}
	if in.Dir && n.Needs != "full" {
		return Need{}, fail(exitUsage, "--dir goes with work that changes files (needs full); this work needs %s", n.Needs)
	}
	if n.Needs == "full" && !in.Dir {
		if c.Need.NoWorkdir == "plan" {
			n.Role, n.Needs, n.Downgraded = "plan", "read", true
		} else {
			n.Hold = "the work changes files: give it a working directory the human chose (--dir)"
		}
	}
	return n, nil
}

// canRe is the shape of a capability's name, as the capabilities plugin takes it.
var canRe = regexp.MustCompile(`^[a-z][a-z0-9]*([.-][a-z0-9]+)*(:[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,127})?$`)

// ownFlag are the capabilities with a flag of their own. That flag also gives
// the job what it asks for; the bare capability would only pick an agent that
// could have it.
var ownFlag = map[string]string{"model": "--model", "effort": "--effort", "tools": "--tools", "conversation": "--keep-session"}

// maxCan is how many capabilities one piece of work may name.
const maxCan = 10

func checkCan(can []string) error {
	if len(can) > maxCan {
		return fmt.Errorf("at most %d capabilities", maxCan)
	}
	for _, v := range can {
		if !canRe.MatchString(v) {
			return fmt.Errorf("%q is not a capability's name", v)
		}
		family, _, _ := strings.Cut(v, ":")
		if f := ownFlag[family]; f != "" {
			return fmt.Errorf("%q is asked for with %s, which also gives it to the job", v, f)
		}
	}
	return nil
}

// joinCan adds capabilities to a list of its own, each once.
func joinCan(have, more []string) []string {
	out := slices.Clone(have)
	for _, v := range more {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// ---- what the fleet says --------------------------------------------------------------

// FleetAgent is one agent of `fleet --json agents --all`.
type FleetAgent struct {
	Name    string   `json:"name"`
	Kind    string   `json:"kind"`
	Model   string   `json:"model"`
	Effort  string   `json:"effort"`
	Access  string   `json:"access"`
	Pool    string   `json:"pool"`
	Adapter string   `json:"adapter"`
	Driver  string   `json:"driver"`
	Models  []string `json:"models"`
	Efforts []string `json:"efforts"`
	Found   bool     `json:"found"`
	Missing string   `json:"missing"`
	Desc    string   `json:"description"`
	// Shares is the fleet's shares_prompts; nil = the fleet does not say.
	Shares *bool `json:"shares_prompts"`
}

// sharing says why an agent counts as a free service, whatever the catalog or
// its kind says ("" = the fleet states that it does not share prompts). Only a
// stated false clears it: a module's agent or an older fleet that says nothing
// must not look safe.
func (a FleetAgent) sharing() string {
	switch {
	case a.Shares == nil:
		return "the fleet does not say whether it shares prompts (shares_prompts)"
	case *a.Shares:
		return "it shares prompts with third parties"
	}
	return ""
}

// FleetPool is one pool of `fleet --json meter`.
type FleetPool struct {
	Pool     string   `json:"pool"`
	Agents   []string `json:"agents"`
	State    string   `json:"state"`
	Why      string   `json:"why"`
	Day      int      `json:"day"`
	Headroom *float64 `json:"headroom"`
	// Until when a pool that is out rests, as far as the fleet knows, and the
	// models that are out by a limit of their own.
	CooldownUntil *time.Time           `json:"cooldown_until"`
	ModelsOut     map[string]time.Time `json:"models_out"`
	Usage         []struct {
		Blocks bool       `json:"blocks"`
		Resets *time.Time `json:"resets_at"`
	} `json:"usage"`
}

// until is when a pool that is out can be used again; zero = not known, for
// example when a cap on jobs is reached.
func (p *FleetPool) until() time.Time {
	var t time.Time
	if p.CooldownUntil != nil {
		t = *p.CooldownUntil
	}
	for _, w := range p.Usage {
		if w.Blocks && w.Resets != nil && w.Resets.After(t) {
			t = *w.Resets
		}
	}
	return t
}

// Limit is a usage limit this very work ran into. The dispatcher knows it
// before the fleet's meter has read the job's event.
type Limit struct {
	Pool  string
	Model string // "" = everything of the pool
	Until time.Time
}

// limited says which usage limit keeps an agent with these params from work,
// and until when.
func limited(a FleetAgent, pool *FleetPool, params map[string]string, limits []Limit) (string, time.Time) {
	if pool.State == "out" {
		return fmt.Sprintf("pool %s: %s", pool.Pool, pool.Why), pool.until()
	}
	model := strings.ToLower(a.Model)
	if m := params["model"]; m != "" {
		model = strings.ToLower(m)
	}
	// An agent without a model runs the default of its program, which may be the one that is out.
	hits := func(limit string) bool { return model == "" || strings.Contains(model, limit) }
	for _, m := range sortedKeys(pool.ModelsOut) {
		if hits(m) {
			return fmt.Sprintf("pool %s: the usage limit of %s is reached until %s", pool.Pool, m, stamp(pool.ModelsOut[m])), pool.ModelsOut[m]
		}
	}
	for _, l := range limits {
		switch {
		case l.Pool != pool.Pool:
		case l.Model == "":
			return fmt.Sprintf("pool %s: this work hit its usage limit, until %s", pool.Pool, stamp(l.Until)), l.Until
		case hits(l.Model):
			return fmt.Sprintf("pool %s: this work hit the usage limit of %s, until %s", pool.Pool, l.Model, stamp(l.Until)), l.Until
		}
	}
	return "", time.Time{}
}

// FleetBusy is one agent of `fleet --json now`.
type FleetBusy struct {
	Agent        string  `json:"agent"`
	Running      []int64 `json:"running"`
	Queued       int     `json:"queued"`
	WaitingStamp int     `json:"waiting_stamp"`
}

// FleetStat is one agent of `fleet --json stats`.
type FleetStat struct {
	Agent     string   `json:"agent"`
	Done      int      `json:"done"`
	Failed    int      `json:"failed"`
	Success   *float64 `json:"success"`
	LastProbe string   `json:"last_probe"`
}

// Snapshot is the fleet at one moment: who exists, each pool's allowance,
// who is busy and how each agent did.
type Snapshot struct {
	Agents []FleetAgent
	Pools  []FleetPool
	Busy   []FleetBusy
	Stats  []FleetStat
	// Quality is the value per agent, 0 to 1, of the module in modules.quality; an agent without one is absent.
	Quality map[string]float64
	// Can is what modules.capabilities says per agent and capability, read only for work that
	// names one; CanErr says why there is no answer.
	Can    map[string]map[string]Able
	CanErr error
	Notes  []string
}

// Able is the answer about one capability of one agent.
type Able struct {
	May bool
	Why string
}

// lacks says why the agent does not count as able to do what the work names
// ("" = it is registered for all of it). Only a yes counts: no answer, an
// agent or a capability the answer leaves out, is a no.
func (s Snapshot) lacks(agent string, can []string) string {
	if len(can) == 0 {
		return ""
	}
	if s.CanErr != nil {
		return fmt.Sprintf("%s cannot be checked: %s", strings.Join(can, ", "), short(plain(s.CanErr.Error()), 200))
	}
	var no []string
	for _, v := range can {
		switch a, ok := s.Can[agent][v]; {
		case !ok:
			no = append(no, "not cleared for "+v+": the answer does not list it")
		case !a.May:
			no = append(no, fmt.Sprintf("not cleared for %s: %s", v, short(plain(a.Why), 120)))
		}
	}
	return strings.Join(no, "; ")
}

// plain keeps another module's words on one line and away from the terminal's controls.
func plain(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, s))
}

func (s Snapshot) poolOf(a FleetAgent) *FleetPool {
	for i := range s.Pools {
		if slices.Contains(s.Pools[i].Agents, a.Name) {
			return &s.Pools[i]
		}
	}
	name := a.Pool
	if name == "" {
		name = a.Adapter
	}
	for i := range s.Pools {
		if s.Pools[i].Pool == name {
			return &s.Pools[i]
		}
	}
	return &FleetPool{Pool: name, State: "ok"}
}

// ---- who can do it ----------------------------------------------------------------------

var sizeRe = regexp.MustCompile(`(?i)(?:^|[^a-z0-9.])e?(\d+(?:\.\d+)?)b(?:[^a-z]|$)`)
var gbRe = regexp.MustCompile(`\((\d+(?:\.\d+)?) GB\)`)

func matchAny(globs []string, name string) bool {
	for _, g := range globs {
		if ok, _ := path.Match(g, name); ok {
			return true
		}
	}
	return false
}

// reach is what an agent can really touch. The fleet's access "read" says only
// that the agent changes nothing: codex and gemini still read files then,
// Claude Code gets no tools at all, and nobody knows about a plain command.
func (a FleetAgent) reach() string {
	switch {
	case a.Access == "full":
		return "full"
	case a.Access == "look", a.Driver == "codex", a.Driver == "gemini":
		return "read"
	}
	return "none"
}

// autoEntry is an entry for an agent the catalog does not know, guessed from its kind.
func (c Config) autoEntry(a FleetAgent) Entry {
	e := Entry{ID: "auto-" + a.Name, Agent: a.Name, Source: "auto"}
	switch a.Kind {
	case "local":
		b := 4.0
		if m := sizeRe.FindStringSubmatch(a.Model); m != nil {
			b, _ = strconv.ParseFloat(m[1], 64)
		} else if m := gbRe.FindStringSubmatch(a.Desc); m != nil {
			g, _ := strconv.ParseFloat(m[1], 64)
			b = g * 1.6
		}
		e.Tier, e.Speed = 1, 3
		if b >= 25 {
			e.Tier, e.Speed = 3, 1
		} else if b >= 7 {
			e.Tier, e.Speed = 2, 2
		}
		e.Tools, e.Where = "none", "local"
		e.GoodAt = []string{"chat", "summarize", "translate", "write"}
		if e.Tier == 1 {
			e.GoodAt = []string{"classify", "extract", "chat"}
		}
		e.Note = fmt.Sprintf("auto: a local model, about %gB", b)
	case "api":
		free := strings.HasSuffix(a.Model, ":free")
		e.Tier, e.Cost, e.Speed, e.Tools, e.Where = 2, 1, 3, "none", "cloud"
		if free {
			e.Cost, e.Where = 0, "free"
		}
		e.GoodAt = []string{"chat", "summarize", "write", "translate"}
		e.Note = "auto: a model behind an API"
	default: // harness, test
		e.Tier, e.Cost, e.Speed, e.Tools, e.Where = 3, 3, 2, a.reach(), "cloud"
		switch e.Tools {
		case "full":
			e.Tier, e.Cost, e.Speed = 4, 4, 1
			e.GoodAt = []string{"code"}
			e.Note = "auto: a harness with full access"
		case "read":
			e.GoodAt = []string{"research", "review", "code", "write", "summarize"}
			e.Note = "auto: a harness that reads"
		default:
			e.GoodAt = []string{"write", "review", "plan", "summarize", "chat"}
			e.Note = "auto: a harness without tools"
		}
	}
	if t, ok := c.Tiers[a.Name]; ok {
		e.Tier = t
		e.Note += fmt.Sprintf(", tier %d set in config tiers", t)
	} else if matchAny(c.Untrusted, a.Name) {
		e.Tier, e.GoodAt = 1, []string{"chat"}
		e.Note += ", untrusted until given a tier in config tiers"
	}
	return e
}

// entries are the catalog entries of agents the fleet knows, then an automatic one for every agent
// no usable catalog entry covers. The place of an agent that shares prompts is always free.
func (c Config) entries(snap Snapshot) ([]Entry, map[string]FleetAgent) {
	agents := map[string]FleetAgent{}
	for _, a := range snap.Agents {
		agents[a.Name] = a
	}
	var out []Entry
	covered := map[string]bool{}
	for _, e := range c.Catalog {
		if a, ok := agents[e.Agent]; ok {
			e.Source = "catalog"
			// A driver without tools at this access has none, whatever the entry says.
			if e.Tools == "read" && slices.Contains(toolless, a.Driver) && a.reach() == "none" {
				e.Tools = "none"
			}
			out = append(out, e)
			// Only an entry the agent can take covers it: an agent whose entries all need
			// params its fleet lists lack still gets an automatic entry without params.
			if e.On() && paramsProblem(a, e.Params) == "" {
				covered[e.Agent] = true
			}
		}
	}
	for _, a := range snap.Agents {
		if !covered[a.Name] {
			out = append(out, c.autoEntry(a))
		}
	}
	for i := range out {
		if agents[out[i].Agent].sharing() != "" {
			out[i].Where = "free"
		}
	}
	return out, agents
}

// paramsProblem checks job params against what the fleet lets the agent take.
func paramsProblem(a FleetAgent, params map[string]string) string {
	for _, k := range []string{"model", "effort"} {
		v, ok := params[k]
		if !ok || v == "" {
			continue
		}
		own, list := a.Model, a.Models
		if k == "effort" {
			own, list = a.Effort, a.Efforts
		}
		if v != own && !slices.Contains(list, v) {
			return fmt.Sprintf("params: %s %s is not in the agent's %ss (fleet)", k, v, k)
		}
	}
	return ""
}

// What a driver can do beyond one prompt. The worker decides (it holds the
// same two lists and asks the adapter); these only keep the pick from sending
// it an agent it would refuse. An agent without a driver can do neither.
var (
	mcpDrivers     = []string{"claude"}
	sessionDrivers = []string{"claude"}
)

// toolless are the drivers whose agents have no tools at the access read.
var toolless = []string{"claude", "ollama", "echo"}

// driverProblem says why the agent's driver cannot give this work what it asks for ("" = it can).
func driverProblem(a FleetAgent, o PickOpts) string {
	switch {
	case o.Tools && a.Access == "look":
		return "it only looks (access look) and takes no set of tools"
	case o.Tools && !slices.Contains(mcpDrivers, a.Driver):
		return "it cannot take a set of tools (drivers that can: " + strings.Join(mcpDrivers, ", ") + ")"
	case o.Keep && !slices.Contains(sessionDrivers, a.Driver):
		return "it cannot keep a conversation (drivers that can: " + strings.Join(sessionDrivers, ", ") + ")"
	}
	return ""
}

// PickOpts are the limits of one pick: an agent the human chose, agents that
// already failed this work, the attempt (0 = first) and the caller's params.
// Tools and Keep say what the agent's driver must be able to do; Entry is the
// one a conversation began with, taken again when it still can do the work.
type PickOpts struct {
	Tools   bool
	Keep    bool
	Entry   string
	Forced  string
	Exclude []string
	// Tried is the strongest tier at which an agent already failed this work;
	// only a stronger entry of that agent may try again.
	Tried   map[string]int
	Limits  []Limit
	Attempt int
	Params  map[string]string
}

// Candidate is one entry with its score parts, or why it cannot take the work.
type Candidate struct {
	Entry  string             `json:"entry"`
	Agent  string             `json:"agent"`
	Pool   string             `json:"pool"`
	Tier   int                `json:"tier"`
	Source string             `json:"source"`
	Where  string             `json:"where"`
	Tools  string             `json:"tools"`
	OK     bool               `json:"ok"`
	Why    string             `json:"why,omitempty"`
	Score  float64            `json:"score,omitempty"`
	Parts  map[string]float64 `json:"parts,omitempty"`
	Params map[string]string  `json:"params,omitempty"`
	// Keeps says that the agent's driver can save a conversation and go on with it.
	Keeps bool `json:"keeps_session"`
	// Quality is the agent's value from modules.quality, shown also when it adds nothing to the score.
	Quality *float64 `json:"quality,omitempty"`
	cost    int
	under   bool
	lacks   bool // refused only for a capability the work names
	// until is set when only a usage limit refuses the entry: when it resets.
	until time.Time
}

// Pick is the chosen agent and why.
type Pick struct {
	Agent      string             `json:"agent"`
	Entry      string             `json:"entry"`
	Pool       string             `json:"pool"`
	Params     map[string]string  `json:"params"`
	Tier       int                `json:"tier"`
	Required   int                `json:"required_tier"`
	Score      float64            `json:"score"`
	Parts      map[string]float64 `json:"parts"`
	Reason     string             `json:"reason"`
	Keeps      bool               `json:"keeps_session"`
	Candidates []Candidate        `json:"candidates"`
}

// NobodyError says that no agent can take the work now, with every candidate's reason.
type NobodyError struct {
	Msg string
	// Until is when the first usage limit that alone keeps an agent from the
	// work resets; zero = no agent waits only for that.
	Until      time.Time
	Candidates []Candidate
}

func (e *NobodyError) Error() string { return e.Msg }

func (c Config) ruleMatches(r Rule, n Need) bool {
	w := r.When
	return (len(w.Role) == 0 || slices.Contains(w.Role, n.Role)) &&
		(len(w.Needs) == 0 || slices.Contains(w.Needs, n.Needs)) &&
		(w.ComplexityMin == 0 || n.Complexity >= w.ComplexityMin) &&
		(w.ComplexityMax == 0 || n.Complexity <= w.ComplexityMax) &&
		(w.Share == nil || *w.Share == c.Share) &&
		(w.LocalOnly == nil || *w.LocalOnly == c.LocalOnly)
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

// Choose picks the agent for one need: every entry is refused for a reason or
// scored part by part, the strongest-enough one with the best score wins.
func (c Config) Choose(snap Snapshot, n Need, o PickOpts) (Pick, error) {
	if n.Hold != "" {
		return Pick{}, fail(exitConflict, "%s", n.Hold)
	}
	cx := max(1, min(5, n.Complexity))
	required := c.Roles[n.Role] + c.Complexity[cx-1] + o.Attempt
	var rules []Rule
	lo, hi := 1, 5
	var prefer []string
	for _, r := range c.Rules {
		if !c.ruleMatches(r, n) {
			continue
		}
		rules = append(rules, r)
		if r.MinTier > 0 {
			lo = max(lo, r.MinTier)
		}
		if r.MaxTier > 0 {
			hi = min(hi, r.MaxTier)
		}
		for _, p := range r.Prefer {
			if !slices.Contains(prefer, p) {
				prefer = append(prefer, p)
			}
		}
	}
	required = max(lo, min(hi, max(1, min(5, required))))
	if o.Forced != "" {
		lo, hi = 1, 5
	}
	entries, agents := c.entries(snap)
	busy := map[string]int{}
	for _, b := range snap.Busy {
		if a, ok := agents[b.Agent]; ok {
			busy[snap.poolOf(a).Pool] += len(b.Running) + b.Queued + b.WaitingStamp
		}
	}
	stats := map[string]FleetStat{}
	for _, s := range snap.Stats {
		stats[s.Agent] = s
	}
	w := c.weight
	var cands []Candidate
	for _, e := range entries {
		a := agents[e.Agent]
		pool := snap.poolOf(a)
		params := map[string]string{}
		for k, v := range e.Params {
			params[k] = v
		}
		for k, v := range o.Params {
			if v != "" {
				params[k] = v
			}
		}
		cd := Candidate{Entry: e.ID, Agent: e.Agent, Pool: pool.Pool, Tier: e.Tier, Source: e.Source, Where: e.Where, Tools: e.Tools, Params: params, Keeps: slices.Contains(sessionDrivers, a.Driver), cost: e.Cost}
		if q, ok := snap.Quality[e.Agent]; ok {
			cd.Quality = &q
		}
		why := ""
		switch {
		case o.Forced != "" && e.Agent != o.Forced:
			why = "the caller chose " + o.Forced
		case !e.On():
			why = "turned off in the catalog (enabled = false)"
		case !a.Found:
			why = a.Missing
			if why == "" {
				why = "the fleet cannot run it here"
			}
		case a.Kind == "test" && o.Forced == "":
			why = "a test agent"
		case matchAny(c.Exclude, a.Name) && o.Forced == "":
			why = "excluded in config (exclude)"
		case slices.Contains(o.Exclude, e.Agent) || slices.Contains(o.Exclude, e.ID):
			why = "already failed this work"
		case o.Tried[e.Agent] >= e.Tier:
			why = fmt.Sprintf("already failed this work at tier %d", o.Tried[e.Agent])
		default:
			why = paramsProblem(a, params)
		}
		if why == "" {
			why = driverProblem(a, o)
		}
		if why == "" {
			why = c.refusal(e, a, n, rules, lo, hi)
		}
		// Files and the web stay closed for work that asks for neither, unless the caller chose the agent.
		if why == "" && a.Access == "look" && n.Needs == "none" && o.Forced == "" {
			why = "it reads files or the web, the work does not need it"
		}
		if why == "" {
			if e.Source == "auto" && matchAny(c.Untrusted, a.Name) && slices.Contains(JudgmentRoles, n.Role) && c.Tiers[a.Name] == 0 {
				why = fmt.Sprintf("untrusted for %s (give it a tier in config tiers)", n.Role)
			} else if text, until := limited(a, pool, params, o.Limits); text != "" {
				why = text
				if snap.lacks(e.Agent, n.Can) == "" {
					cd.until = until
				}
			}
		}
		if why == "" {
			why = snap.lacks(e.Agent, n.Can)
			cd.lacks = why != ""
		}
		cd.Why, cd.OK = why, why == ""
		if cd.OK {
			parts := map[string]float64{}
			d := e.Tier - required
			switch {
			case d == 0:
				parts["fit"] = w("fit")
			case d > 0:
				parts["fit"] = w("fit") - w("over_tier")*float64(d)
			default:
				parts["fit"] = -w("under_tier") * float64(-d)
			}
			if slices.Contains(e.GoodAt, n.Role) {
				parts["good_at"] = w("good_at")
			}
			parts["cost"] = -w("cost") * float64(e.Cost)
			head := 1.0
			if pool.Headroom != nil {
				head = *pool.Headroom
			}
			parts["headroom"] = w("headroom") * head
			parts["load"] = -w("load") * float64(busy[pool.Pool])
			parts["spread"] = -w("spread") * float64(pool.Day)
			if s, ok := stats[e.Agent]; ok {
				if s.Done+s.Failed >= 3 && s.Success != nil {
					parts["success"] = w("success") * (*s.Success - 0.75)
				}
				if s.LastProbe == "failed" {
					parts["success"] -= w("success")
				}
			}
			if cd.Quality != nil {
				parts["quality"] = c.Score.Quality * (*cd.Quality - 0.75)
			}
			if slices.Contains(prefer, e.ID) || slices.Contains(prefer, e.Agent) {
				parts["prefer"] = w("prefer")
			}
			if e.Source == "catalog" {
				parts["curated"] = w("curated")
			}
			cd.Parts = map[string]float64{}
			for k, v := range parts {
				if v = round2(v); v != 0 {
					cd.Parts[k] = v
					cd.Score += v
				}
			}
			cd.Score = round2(cd.Score)
			cd.under = e.Tier < required
		}
		cands = append(cands, cd)
	}
	// Just enough, but enough: when somebody reaches the required tier, weaker agents don't get it.
	reach := false
	for _, cd := range cands {
		if cd.OK && !cd.under {
			reach = true
		}
	}
	ok := 0
	for i := range cands {
		if reach && cands[i].OK && cands[i].under {
			cands[i].OK, cands[i].Why, cands[i].Parts, cands[i].Score = false, fmt.Sprintf("tier %d is below the required %d", cands[i].Tier, required), nil, 0
		}
		if cands[i].OK {
			ok++
		}
	}
	head := fmt.Sprintf("role %s, complexity %d, needs %s", n.Role, cx, n.Needs)
	if len(n.Can) > 0 {
		head += ", can " + strings.Join(n.Can, ", ")
	}
	if o.Attempt > 0 {
		head += fmt.Sprintf(", attempt %d", o.Attempt+1)
	}
	head += fmt.Sprintf(" → tier %d", required)
	if len(rules) > 0 {
		ids := make([]string, len(rules))
		for i, r := range rules {
			ids[i] = r.ID
		}
		head += " (rules: " + strings.Join(ids, ", ") + ")"
	}
	// Ties: the cheaper, then the catalog's, then by name, so the same state always gives the same pick.
	sort.SliceStable(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		if a.OK != b.OK {
			return a.OK
		}
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if a.cost != b.cost {
			return a.cost < b.cost
		}
		if (a.Source == "catalog") != (b.Source == "catalog") {
			return a.Source == "catalog"
		}
		return a.Entry < b.Entry
	})
	if o.Entry != "" {
		if i := slices.IndexFunc(cands, func(cd Candidate) bool { return cd.OK && cd.Entry == o.Entry }); i > 0 {
			first := cands[i]
			copy(cands[1:i+1], cands[:i])
			cands[0] = first
		}
	}
	if ok == 0 {
		counts := map[string]int{}
		var order []string
		// Agents that only lack a capability come first and by name: they are what the human can act on.
		missing := map[string][]string{}
		var reasons []string
		for _, cd := range cands {
			if cd.lacks {
				if missing[cd.Why] == nil {
					reasons = append(reasons, cd.Why)
				}
				if !slices.Contains(missing[cd.Why], cd.Agent) {
					missing[cd.Why] = append(missing[cd.Why], cd.Agent)
				}
				continue
			}
			if counts[cd.Why] == 0 {
				order = append(order, cd.Why)
			}
			counts[cd.Why]++
		}
		sort.SliceStable(order, func(i, j int) bool { return counts[order[i]] > counts[order[j]] })
		var lines []string
		for _, why := range reasons {
			lines = append(lines, strings.Join(missing[why], ", ")+": "+why)
		}
		for _, why := range order[:min(8, len(order))] {
			if counts[why] > 1 {
				why = fmt.Sprintf("%s (×%d)", why, counts[why])
			}
			lines = append(lines, why)
		}
		msg := "no agent can take it now (" + head + ")"
		if len(lines) > 0 {
			msg += ": " + strings.Join(lines, "; ")
		} else {
			msg += ": the fleet lists no agent"
		}
		nobody := &NobodyError{Msg: msg, Candidates: cands}
		for _, cd := range cands {
			if !cd.until.IsZero() && (nobody.Until.IsZero() || cd.until.Before(nobody.Until)) {
				nobody.Until = cd.until
			}
		}
		return Pick{Candidates: cands}, nobody
	}
	win := cands[0]
	keys := sortedKeys(win.Parts)
	sort.SliceStable(keys, func(i, j int) bool { return win.Parts[keys[i]] > win.Parts[keys[j]] })
	var top []string
	for _, k := range keys[:min(3, len(keys))] {
		top = append(top, fmt.Sprintf("%s %+.1f", k, win.Parts[k]))
	}
	reason := fmt.Sprintf("%s; %s (pool %s, score %g: %s)", head, win.Entry, win.Pool, win.Score, strings.Join(top, ", "))
	if win.Quality != nil {
		reason += fmt.Sprintf("; quality %g", round2(*win.Quality))
	}
	if len(cands) > 1 && cands[1].OK {
		reason += fmt.Sprintf("; next %s (%g)", cands[1].Entry, cands[1].Score)
	}
	return Pick{Agent: win.Agent, Entry: win.Entry, Pool: win.Pool, Params: win.Params, Tier: win.Tier, Required: required,
		Score: win.Score, Parts: win.Parts, Reason: reason, Keeps: win.Keeps, Candidates: cands}, nil
}

// refusal says why an entry cannot do this work ("" = it can): the router's rules.
func (c Config) refusal(e Entry, a FleetAgent, n Need, rules []Rule, lo, hi int) string {
	if Tools[e.Tools] < Tools[n.Needs] {
		return fmt.Sprintf("tools %s, the work needs %s", e.Tools, n.Needs)
	}
	if n.Needs == "full" && a.Access != "full" {
		return "no full access"
	}
	// An agent that may change files and run commands only gets work that needs it.
	if n.Needs != "full" && a.Access == "full" {
		return "full access, the work does not need it"
	}
	if e.Where == "free" && !c.Share {
		if why := a.sharing(); why != "" {
			return why + ": share is off"
		}
		return "a free external service: share is off"
	}
	if c.LocalOnly && (e.Where != "local" || (a.Kind != "local" && a.Kind != "test")) {
		return "not on this machine (local_only)"
	}
	for _, r := range rules {
		if slices.Contains(r.Avoid, e.ID) || slices.Contains(r.Avoid, e.Agent) {
			return "avoided by rule " + r.ID
		}
		if len(r.OnlyWhere) > 0 && !slices.Contains(r.OnlyWhere, e.Where) {
			return fmt.Sprintf("rule %s allows only %s", r.ID, strings.Join(r.OnlyWhere, ", "))
		}
	}
	if e.Tier < lo {
		return fmt.Sprintf("tier %d is below the rules' minimum %d", e.Tier, lo)
	}
	if e.Tier > hi {
		return fmt.Sprintf("tier %d is above the rules' maximum %d", e.Tier, hi)
	}
	return ""
}
