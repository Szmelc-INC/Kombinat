package dp

import (
	"errors"
	"strings"
	"testing"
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

func TestDirRefusal(t *testing.T) {
	d := &Dispatch{Dir: "/home/me/app"}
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
	} {
		if got := dirRefusal(d, &RunError{Module: "worker", Code: tc.code, Msg: tc.msg}); got != tc.want {
			t.Errorf("%d %q: got %v", tc.code, tc.msg, got)
		}
	}
	if dirRefusal(&Dispatch{}, &RunError{Code: exitConfig, Msg: "worker: --dir: x"}) {
		t.Error("a dispatch without a dir never has a dir refusal")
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
