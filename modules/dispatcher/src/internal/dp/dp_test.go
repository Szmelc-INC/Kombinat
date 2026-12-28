package dp

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"
)

func harness(name, access string) FleetAgent {
	return FleetAgent{Name: name, Kind: "harness", Access: access, Pool: name, Found: true, Shares: new(bool)}
}

func snap(agents ...FleetAgent) Snapshot {
	s := Snapshot{Agents: agents}
	for _, a := range agents {
		s.Pools = append(s.Pools, FleetPool{Pool: a.Pool, Agents: []string{a.Name}, State: "ok"})
	}
	return s
}

func why(p Pick, entry string) string {
	for _, c := range p.Candidates {
		if c.Entry == entry {
			if c.OK {
				return "ok"
			}
			return c.Why
		}
	}
	return "absent"
}

func TestNeedFor(t *testing.T) {
	c := Defaults()
	for _, tc := range []struct {
		in   NeedIn
		want string
	}{
		{NeedIn{}, "write/3/none/"},
		{NeedIn{Category: "research", Size: "XL"}, "research/5/read/"},
		{NeedIn{Hint: "code"}, "code/3/full/hold"},
		{NeedIn{Hint: "human"}, "/0//hold"},
		{NeedIn{Role: "chat", Complexity: 1}, "chat/1/none/"},
	} {
		n, err := c.NeedFor(tc.in)
		if err != nil {
			t.Fatal(err)
		}
		got := n.Role + "/" + string(rune('0'+n.Complexity)) + "/" + n.Needs + "/"
		if n.Hold != "" {
			got += "hold"
		}
		if got != tc.want {
			t.Errorf("%+v: got %s, want %s", tc.in, got, tc.want)
		}
	}
	c.Need.NoWorkdir = "plan"
	n, _ := c.NeedFor(NeedIn{Hint: "code"})
	if n.Role != "plan" || n.Needs != "read" || !n.Downgraded || n.Hold != "" {
		t.Errorf("no_workdir plan: %+v", n)
	}
	if _, err := c.NeedFor(NeedIn{Size: "XXL"}); err == nil {
		t.Error("a bad size passed")
	}
	// A working directory lets work that changes files through, and goes with nothing else.
	c.Need.NoWorkdir = "hold"
	if n, err := c.NeedFor(NeedIn{Hint: "code", Dir: true}); err != nil || n.Hold != "" || n.Needs != "full" || n.Downgraded {
		t.Errorf("code with a dir: %+v %v", n, err)
	}
	if _, err := c.NeedFor(NeedIn{Hint: "write", Dir: true}); err == nil || !strings.Contains(err.Error(), "needs full") {
		t.Errorf("a dir with work that needs no full tools: %v", err)
	}
}

func TestAskRefusal(t *testing.T) {
	d := &Dispatch{Dir: "/home/me/app", Tools: "cad"}
	for _, tc := range []struct {
		code int
		msg  string
		want bool
	}{
		{exitConfig, "worker: --dir: actor module:dispatcher may not choose a directory (workdir.actors)", true},
		{exitConfig, "worker: workdir.roots is empty, so no job runs in a directory of its own", true},
		{exitUsage, "worker: --dir /x is not a directory", true},
		{exitConfig, "worker: agent coder cannot run here: claude not on PATH", false},
		{exitInternal, "worker: --dir oddly", false},
		{exitConfig, "worker: --tools: actor module:dispatcher may not choose tools (tools.actors)", true},
		{exitUsage, "worker: --tools: no set \"cad\" in tools.servers (configured: none)", true},
		{exitUsage, "worker: agent coder cannot take MCP servers (drivers that can: claude)", false},
		{exitUsage, "worker: --keep-session: agent coder cannot continue a conversation (drivers that can: claude)", false},
		{exitUsage, "worker: unknown flag --tools", true},
	} {
		if got := askRefusal(d, &RunError{Module: "worker", Code: tc.code, Msg: tc.msg}); got != tc.want {
			t.Errorf("%d %q: got %v", tc.code, tc.msg, got)
		}
	}
	for _, msg := range []string{"worker: --dir: x", "worker: --tools: x"} {
		if askRefusal(&Dispatch{}, &RunError{Code: exitConfig, Msg: msg}) {
			t.Errorf("%q for a dispatch that asked for neither", msg)
		}
	}
	for _, p := range []string{"", "app", "/a/../b", "/a/", "/a\nb"} {
		if checkDir(p) == nil {
			t.Errorf("checkDir(%q) passed", p)
		}
	}
	if err := checkDir("/home/me/app"); err != nil {
		t.Error(err)
	}
}

func TestChooseRefusesAndScores(t *testing.T) {
	c := Defaults()
	full := harness("coder-full", "full")
	out := harness("tired", "read")
	s := snap(harness("alpha", "read"), full, out, FleetAgent{Name: "tiny-0.6b", Kind: "local", Model: "tiny-0.6b", Pool: "gpu", Found: true, Shares: new(bool)})
	s.Pools[2].State, s.Pools[2].Why = "out", "8 of 8 jobs in the last 24 h"
	p, err := c.Choose(s, Need{Role: "review", Complexity: 3, Needs: "none"}, PickOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if p.Agent != "alpha" || p.Required != 4 {
		t.Fatalf("pick %s at tier %d", p.Agent, p.Required)
	}
	if w := why(p, "auto-coder-full"); w != "full access, the work does not need it" {
		t.Errorf("full: %s", w)
	}
	if w := why(p, "auto-tired"); !strings.HasPrefix(w, "pool tired: 8 of 8") {
		t.Errorf("out pool: %s", w)
	}
	if w := why(p, "auto-tiny-0.6b"); w != "untrusted for review (give it a tier in config tiers)" {
		t.Errorf("untrusted: %s", w)
	}
	if p.Parts["fit"] != -4 || p.Parts["good_at"] != 1.5 {
		t.Errorf("parts: %v", p.Parts)
	}
	// Just enough: once someone reaches the tier, weaker agents drop out.
	c.Tiers = map[string]int{"tiny-0.6b": 4}
	p, _ = c.Choose(s, Need{Role: "review", Complexity: 3, Needs: "none"}, PickOpts{})
	if p.Agent != "tiny-0.6b" || why(p, "auto-alpha") != "tier 3 is below the required 4" {
		t.Errorf("just enough: %s, alpha %s", p.Agent, why(p, "auto-alpha"))
	}
}

func TestChooseCatalogRulesAndRetry(t *testing.T) {
	c := Defaults()
	cl := harness("claude", "read")
	cl.Models, cl.Efforts = []string{"sonnet", "opus", "haiku"}, []string{"low", "medium", "high", "xhigh"}
	clf := harness("claude-full", "full")
	clf.Pool = "claude"
	s := snap(cl, clf)
	p, err := c.Choose(s, Need{Role: "plan", Complexity: 5, Needs: "none"}, PickOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if p.Entry != "claude-opus-xhigh" || p.Parts["prefer"] != 2 || p.Params["model"] != "opus" {
		t.Errorf("hardest plan: %s %v %v", p.Entry, p.Parts, p.Params)
	}
	if w := why(p, "claude-fable"); w != "turned off in the catalog (enabled = false)" {
		t.Errorf("fable: %s", w)
	}
	if why(p, "auto-claude") != "absent" {
		t.Error("a covered agent got an automatic entry")
	}
	// The caller's params replace the entry's and are checked the same way.
	_, err = c.Choose(s, Need{Role: "write", Complexity: 3, Needs: "none"}, PickOpts{Params: map[string]string{"model": "gpt"}})
	var nb *NobodyError
	if !errors.As(err, &nb) || !strings.Contains(err.Error(), "params: model gpt") {
		t.Errorf("caller params: %v", err)
	}
	// A retry excludes the agents that tried and asks one tier more.
	p, err = c.Choose(s, Need{Role: "write", Complexity: 3, Needs: "none"}, PickOpts{Exclude: []string{"claude"}, Attempt: 1})
	if err == nil || p.Agent != "" {
		t.Errorf("retry with nobody left picked %s", p.Agent)
	}
	if !strings.Contains(err.Error(), "attempt 2 → tier 4") || !strings.Contains(err.Error(), "already failed this work") {
		t.Errorf("retry message: %v", err)
	}
	// Forced: only that agent, the rules' tier bounds relax.
	c.Rules = append(c.Rules, Rule{ID: "cap", When: When{Role: []string{"write"}}, MaxTier: 2})
	p, err = c.Choose(s, Need{Role: "write", Complexity: 3, Needs: "none"}, PickOpts{Forced: "claude"})
	if err != nil || p.Agent != "claude" {
		t.Errorf("forced: %v %s", err, p.Agent)
	}
}

// A human's catalog and rules replace the defaults whole: nothing of the default at the same index stays.
func TestArraysReplaceWhole(t *testing.T) {
	entry := `{"id": "mine", "agent": "mine", "tier": 3, "tools": "none", "where": "cloud"}`
	c, err := LoadConfig(`{"catalog": [` + entry + `], "rules": [{"id": "r"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if e := c.Catalog[0]; len(c.Catalog) != 1 || e.Params != nil || e.Cost != 0 || e.GoodAt != nil || e.Note != "" {
		t.Errorf("the entry inherited from a default: %+v", e)
	}
	if r := c.Rules[0]; len(c.Rules) != 1 || r.When.Role != nil || r.When.ComplexityMax != 0 || r.MaxTier != 0 || r.Note != "" {
		t.Errorf("the rule inherited from a default: %+v", r)
	}
	if c, err := LoadConfig(`{"share": true}`); err != nil || len(c.Catalog) != len(Defaults().Catalog) || len(c.Rules) != len(Defaults().Rules) {
		t.Errorf("without the keys the defaults stay: %v", err)
	}
}

// An agent that shares prompts is a free service whatever its catalog entry or kind says, and one
// the fleet says nothing about is too: a missing field must not open anything.
func TestSharesPrompts(t *testing.T) {
	yes := true
	for _, tc := range []struct {
		shares *bool
		why    string
	}{
		{&yes, "it shares prompts with third parties: share is off"},
		{nil, "the fleet does not say whether it shares prompts (shares_prompts): share is off"},
	} {
		c := Defaults()
		cat, loc := harness("claude", "read"), FleetAgent{Name: "near", Kind: "local", Model: "near:8b", Pool: "gpu", Found: true, Shares: tc.shares}
		cat.Models, cat.Efforts, cat.Shares = []string{"sonnet"}, []string{"medium", "high"}, tc.shares
		s, n := snap(cat, loc), Need{Role: "summarize", Complexity: 3, Needs: "none"}
		for _, o := range []PickOpts{{}, {Forced: "claude"}} {
			p, err := c.Choose(s, n, o)
			if err == nil {
				t.Fatalf("%s got the work with share off", p.Agent)
			}
			if w := why(p, "claude-sonnet-medium"); w != tc.why {
				t.Errorf("catalog entry: %s", w)
			}
		}
		p, _ := c.Choose(s, n, PickOpts{})
		if w := why(p, "auto-near"); w != tc.why {
			t.Errorf("automatic entry: %s", w)
		}
		c.Share = true
		p, err := c.Choose(s, n, PickOpts{})
		if err != nil {
			t.Fatal(err)
		}
		for _, cd := range p.Candidates {
			if cd.Where != "free" {
				t.Errorf("%s: where %s", cd.Entry, cd.Where)
			}
		}
		if p, err := c.Choose(s, Need{Role: "review", Complexity: 3, Needs: "none"}, PickOpts{}); err == nil {
			t.Errorf("judgment went to %s", p.Agent)
		}
		c.LocalOnly = true
		if p, err := c.Choose(s, n, PickOpts{}); err == nil {
			t.Errorf("local_only let %s through", p.Agent)
		}
	}
}

// A quality moves the score by weight × (value − 0.75) and shows even when it adds nothing; without a
// value nothing changes, and it never lifts a refusal.
func TestQuality(t *testing.T) {
	c, n := Defaults(), Need{Role: "write", Complexity: 3, Needs: "none"}
	s := snap(harness("alpha", "read"), harness("beta", "read"), harness("full", "full"))
	plain, err := c.Choose(s, n, PickOpts{})
	if err != nil || plain.Agent != "alpha" || strings.Contains(plain.Reason, "quality") {
		t.Fatalf("without a quality: %v %s", err, plain.Reason)
	}
	s.Quality = map[string]float64{"beta": 0.95, "full": 1, "gone": 1}
	p, _ := c.Choose(s, n, PickOpts{})
	if p.Agent != "beta" || p.Parts["quality"] != 0.2 || !strings.Contains(p.Reason, "; quality 0.95") {
		t.Errorf("a better agent: %s %v %s", p.Agent, p.Parts, p.Reason)
	}
	if p.Candidates[1].Score != plain.Score || p.Candidates[1].Quality != nil {
		t.Errorf("an agent without a value changed: %+v", p.Candidates[1])
	}
	if w := why(p, "auto-full"); w != "full access, the work does not need it" {
		t.Errorf("a quality lifted a refusal: %s", w)
	}
	s.Quality = map[string]float64{"alpha": 0}
	if p, _ = c.Choose(s, n, PickOpts{}); p.Agent != "beta" {
		t.Errorf("bad work was not counted: %s", p.Reason)
	}
	s.Quality = map[string]float64{"alpha": 0.75}
	p, _ = c.Choose(s, n, PickOpts{})
	if _, in := p.Parts["quality"]; in || p.Agent != "alpha" || p.Score != plain.Score || *p.Candidates[0].Quality != 0.75 || !strings.Contains(p.Reason, "; quality 0.75") {
		t.Errorf("a value that adds nothing: %+v", p.Candidates[0])
	}
	c.Score.Quality, s.Quality = 0, map[string]float64{"beta": 1}
	if p, _ = c.Choose(s, n, PickOpts{}); p.Agent != "alpha" {
		t.Errorf("weight 0: %s", p.Reason)
	}
}

func TestConfigChecks(t *testing.T) {
	for _, raw := range []string{
		`{"auto": "Auto"}`, `{"need": {"no_workdir": "skip"}}`, `{"complexity": [0, 0]}`,
		`{"hints": {"x": {"role": "dance", "needs": "none"}}}`, `{"exclude": ["["]}`,
		`{"rules": [{"id": "r", "when": {"role": ["nope"]}}]}`, `{"modules": {"worker": "dispatcher"}}`,
		`{"hints": {"write": {"role": "write", "needs": "none", "can": ["network"]}}}`,
		`{"modules": {"capabilities": "caps"}, "hints": {"write": {"role": "write", "needs": "none", "can": ["tools:cad"]}}}`,
		`{"modules": {"capabilities": "dispatcher"}}`,
		`{"score": {"quality": -1}}`, `{"modules": {"quality": "dispatcher"}}`,
	} {
		if _, err := LoadConfig(raw); err == nil {
			t.Errorf("%s passed", raw)
		}
	}
	if _, err := LoadConfig(`{"tiers": {"qwen": 3}, "weights": {"cost": 0}}`); err != nil {
		t.Error(err)
	}
}

func TestChooseAsksTheDriver(t *testing.T) {
	c := Defaults()
	able := harness("able", "read")
	able.Driver = "claude"
	other := harness("other", "read")
	other.Driver = "codex"
	n := Need{Role: "write", Complexity: 3, Needs: "none"}
	for _, o := range []PickOpts{{Tools: true}, {Keep: true}} {
		p, err := c.Choose(snap(harness("alone", "read"), able, other), n, o)
		if err != nil || p.Agent != "able" || !p.Keeps {
			t.Fatalf("%+v: %s, %v", o, p.Agent, err)
		}
		for _, e := range []string{"auto-alone", "auto-other"} {
			if w := why(p, e); !strings.Contains(w, "drivers that can: claude") {
				t.Errorf("%+v, %s: %s", o, e, w)
			}
		}
	}
	if p, err := c.Choose(snap(other), n, PickOpts{}); err != nil || p.Keeps {
		t.Errorf("without either every driver may work: %+v, %v", p.Keeps, err)
	}
	// A conversation stays with the entry it began with, though another scores higher.
	c.Catalog = []Entry{entry("best", "able", "", "", 3, 1, 3, "read", []string{"write"}, ""), entry("began", "able", "", "", 3, 9, 1, "read", nil, "")}
	if p, _ := c.Choose(snap(able), n, PickOpts{}); p.Entry != "best" {
		t.Errorf("the better entry wins: %s", p.Entry)
	}
	p, err := c.Choose(snap(able), n, PickOpts{Forced: "able", Entry: "began"})
	if err != nil || p.Entry != "began" || p.Candidates[1].Entry != "best" {
		t.Errorf("entry of a conversation: %s, %v", p.Entry, err)
	}
}

func TestContinueIsTheRequestersOwn(t *testing.T) {
	m := &Module{Cfg: Defaults(), Actor: "module:stages"}
	ran := []Attempt{{Agent: "first", Job: 4}, {Agent: "able", Job: 5}}
	doc := &storeDoc{Dispatches: []*Dispatch{
		{ID: 1, Status: StDone, Keep: true, RequestedBy: "module:stages", Attempts: ran},
		{ID: 2, Status: StDone, Keep: true, RequestedBy: "cli", Attempts: ran},
		{ID: 3, Status: StDone, RequestedBy: "module:stages", Attempts: ran},
		{ID: 4, Status: StSent, Keep: true, RequestedBy: "module:stages", Attempts: ran},
		{ID: 5, Status: StFailed, Keep: true, RequestedBy: "module:stages", Attempts: []Attempt{{Agent: "able", JobState: "refused"}}},
		{ID: 6, Status: StDone, Keep: true, RequestedBy: "module:stages", Attempts: ran},
		{ID: 7, Status: StDone, Keep: true, Continues: 6, RequestedBy: "module:stages", Attempts: ran},
		{ID: 8, Status: StWaiting, Keep: true, Continues: 7, RequestedBy: "module:stages"},
		{ID: 9, Status: StFailed, Keep: true, RequestedBy: "module:stages", Attempts: ran},
	}}
	for _, tc := range []struct {
		id    int64
		agent string
		code  int
		say   string
	}{
		{1, "auto", 0, ""}, {1, "able", 0, ""}, {9, "auto", 0, ""},
		{1, "first", exitConflict, "ran agent able"},
		{2, "auto", exitDenied, "only its requester"},
		{3, "auto", exitConflict, "kept no conversation"},
		{4, "auto", exitConflict, "not finished"},
		{5, "auto", exitConflict, "never ran"},
		{6, "auto", exitConflict, "continue dispatch 7"},
		{7, "auto", exitConflict, "dispatch 8 continues dispatch 7 already"},
		{10, "auto", exitNotFound, "no dispatch 10"},
	} {
		_, err := m.continuable(doc, tc.id, tc.agent)
		if tc.code == 0 {
			if err != nil {
				t.Errorf("%d at %s: %v", tc.id, tc.agent, err)
			}
			continue
		}
		if err == nil || exitCode(err) != tc.code || !strings.HasPrefix(err.Error(), "--continue: ") || !strings.Contains(err.Error(), tc.say) {
			t.Errorf("%d at %s: %v, want %d %q", tc.id, tc.agent, err, tc.code, tc.say)
		}
	}
	// The human is no exception: the conversation is its requester's.
	m.Actor, m.Human = "web", true
	if _, err := m.continuable(doc, 2, "auto"); exitCode(err) != exitDenied {
		t.Errorf("another interface of the human: %v", err)
	}
}

// What a continuing dispatch takes over passes the same gates as a value given now.
func TestContinueTakesOverBehindTheGates(t *testing.T) {
	dir := t.TempDir()
	st := Store{Dir: dir}
	if err := st.Update(func(d *storeDoc) (bool, error) {
		d.NextID = 2
		d.Dispatches = []*Dispatch{{ID: 1, Status: StDone, Keep: true, Tools: "cad", Dir: "/home/me/app", RequestedBy: "module:stages", Created: stamp(time.Now()),
			Need: Need{Role: "code", Complexity: 3, Needs: "full"}, Attempts: []Attempt{{Agent: "able", Job: 5}}}}
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KOMBINAT_DATA", dir)
	t.Setenv("KOMBINAT_ACTOR", "module:stages")
	t.Setenv("KOMBINAT_BUS", "")
	for _, tc := range []struct {
		cfg, say string
		code     int
	}{
		{`{}`, "gates.tools_actors", exitDenied},
		{`{"gates": {"tools_actors": ["module:stages"]}}`, "gates.dir_actors", exitDenied},
		{`{"gates": {"tools_actors": ["module:stages"], "dir_actors": ["module:stages"]}}`, "module bus", exitConfig},
	} {
		t.Setenv("KOMBINAT_CONFIG", tc.cfg)
		var out, errOut bytes.Buffer
		if code := Main([]string{"enqueue", "auto", "--prompt", "again", "--continue", "1"}, strings.NewReader(""), &out, &errOut); code != tc.code || !strings.Contains(errOut.String(), tc.say) {
			t.Errorf("%s: %d %s", tc.cfg, code, errOut.String())
		}
	}
}

// Work that names a capability goes only to an agent with a clear yes for it, also when it was named or
// is the only one strong enough; whoever lacks only that comes first in the message, by name.
func TestCapabilities(t *testing.T) {
	c := Defaults()
	c.Tiers = map[string]int{"strong": 4}
	s := snap(harness("strong", "read"), harness("web", "read"), harness("mute", "read"), harness("full", "full"))
	yes, no := Able{May: true}, Able{Why: "nobody\x1b[31m registered it"}
	s.Can = map[string]map[string]Able{"strong": {"network": no, "commands": yes}, "web": {"network": yes}, "full": {"network": yes}}
	n := Need{Role: "review", Complexity: 3, Needs: "none"}
	if p, err := c.Choose(s, n, PickOpts{}); err != nil || p.Agent != "strong" || strings.Contains(p.Reason, "can ") {
		t.Fatalf("work that names nothing: %v %s", err, p.Reason)
	}
	n.Can = []string{"network"}
	p, err := c.Choose(s, n, PickOpts{})
	if err != nil || p.Agent != "web" || !strings.Contains(p.Reason, "needs none, can network → tier 4") {
		t.Fatalf("pick: %v %s", err, p.Reason)
	}
	for e, want := range map[string]string{"auto-strong": "not cleared for network: nobody [31m registered it", "auto-mute": "not cleared for network: the answer does not list it", "auto-full": "full access, the work does not need it"} {
		if w := why(p, e); w != want {
			t.Errorf("%s: %q", e, w)
		}
	}
	if _, err := c.Choose(s, n, PickOpts{Forced: "strong"}); err == nil {
		t.Error("a named agent got it unregistered")
	}
	n.Can = []string{"network", "commands"}
	_, err = c.Choose(s, n, PickOpts{})
	if err == nil {
		t.Fatal("half of what the work names was enough")
	}
	msg := err.Error()
	at := -1
	for _, part := range []string{"web: not cleared for commands", "strong: not cleared for network", "full access"} {
		i := strings.Index(msg, part)
		if i <= -1 || (part == "full access" && i < at) {
			t.Errorf("%q in %s", part, msg)
		}
		at = max(at, i)
	}
	s.CanErr = errors.New("caps exited 1: broken")
	if _, err = c.Choose(s, n, PickOpts{}); err == nil || !strings.Contains(err.Error(), "network, commands cannot be checked: caps exited 1: broken") {
		t.Errorf("no answer: %v", err)
	}
	n.Can = nil
	if p, err := c.Choose(s, n, PickOpts{}); err != nil || p.Agent != "strong" {
		t.Errorf("no answer and nothing named: %v", err)
	}
}

// A hint brings its own capabilities, and what a caller adds never changes the config's list.
func TestHintCapabilities(t *testing.T) {
	c, err := LoadConfig(`{"modules": {"capabilities": "caps"}, "hints": {"write": {"role": "write", "needs": "none", "can": ["network"]}}}`)
	if err != nil {
		t.Fatal(err)
	}
	n, err := (&cli{m: &Module{Cfg: c}}).can(Need{Can: joinCan(nil, c.Hints["write"].Can)}, map[string]string{"--can": "commands,network"})
	if err != nil || strings.Join(n.Can, " ") != "network commands" || len(c.Hints["write"].Can) != 1 {
		t.Errorf("%v %v, config %v", n.Can, err, c.Hints["write"].Can)
	}
	if n, err := c.NeedFor(NeedIn{Category: "concept"}); err != nil || strings.Join(n.Can, " ") != "network" {
		t.Errorf("through a category: %+v %v", n, err)
	}
}
