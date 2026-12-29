package dp

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func claudeAgent() FleetAgent {
	a := harness("claude", "read")
	a.Driver, a.Models, a.Efforts = "claude", []string{"haiku", "sonnet", "opus"}, []string{"low", "medium", "high", "xhigh"}
	return a
}

// A stronger entry of an agent that failed may try again; the same or a weaker one may not.
func TestRetryStronger(t *testing.T) {
	c := Defaults()
	s := snap(claudeAgent())
	n := Need{Role: "write", Complexity: 3, Needs: "none"}
	p, err := c.Choose(s, n, PickOpts{Attempt: 1, Tried: map[string]int{"claude": 3}})
	if err != nil {
		t.Fatal(err)
	}
	if p.Agent != "claude" || p.Tier != 4 {
		t.Errorf("retry: %s at tier %d", p.Entry, p.Tier)
	}
	for _, e := range []string{"claude-haiku-low", "claude-sonnet-medium"} {
		if w := why(p, e); w != "already failed this work at tier 3" {
			t.Errorf("%s: %s", e, w)
		}
	}
	if _, err := c.Choose(s, n, PickOpts{Attempt: 1, Tried: map[string]int{"claude": 5}}); err == nil {
		t.Error("nothing is stronger than tier 5")
	}
	if _, err := c.Choose(s, n, PickOpts{Attempt: 1, Exclude: []string{"claude"}}); err == nil {
		t.Error("an excluded agent was picked")
	}
}

func TestLimits(t *testing.T) {
	c := Defaults()
	now := time.Now().UTC().Truncate(time.Second)
	soon, later := now.Add(time.Hour), now.Add(50*time.Hour)
	n := Need{Role: "write", Complexity: 3, Needs: "none"}
	until := func(s Snapshot, o PickOpts) time.Time {
		t.Helper()
		_, err := c.Choose(s, n, o)
		var nb *NobodyError
		if !errors.As(err, &nb) {
			t.Fatalf("somebody took it: %v", err)
		}
		return nb.Until
	}
	s := snap(claudeAgent())
	if got := until(s, PickOpts{Limits: []Limit{{Pool: "claude", Until: soon}}}); !got.Equal(soon) {
		t.Errorf("this work's own limit: %v", got)
	}
	if _, err := c.Choose(s, n, PickOpts{Limits: []Limit{{Pool: "other", Until: soon}}}); err != nil {
		t.Errorf("another pool's limit: %v", err)
	}
	s.Pools[0].State, s.Pools[0].CooldownUntil = "out", &later
	if got := until(s, PickOpts{}); !got.Equal(later) {
		t.Errorf("a resting pool: %v", got)
	}
	s.Pools[0].CooldownUntil = nil
	if got := until(s, PickOpts{}); !got.IsZero() {
		t.Errorf("a cap has no reset time: %v", got)
	}
	// one model out: the others go on, and an agent whose model nobody states does not
	s = snap(claudeAgent())
	s.Pools[0].ModelsOut = map[string]time.Time{"sonnet": later}
	p, err := c.Choose(s, n, PickOpts{})
	if err != nil || p.Params["model"] == "sonnet" || !strings.Contains(why(p, "claude-sonnet-medium"), "usage limit of sonnet") {
		t.Errorf("sonnet is out: %+v %v", p.Entry, err)
	}
	plain := harness("claude", "read")
	s = snap(plain)
	s.Pools[0].ModelsOut = map[string]time.Time{"sonnet": later}
	if got := until(s, PickOpts{}); !got.Equal(later) {
		t.Errorf("an unknown model: %v", got)
	}
}

// Waits for a limit count for nothing; other waits still end the work.
func TestPostponeForALimit(t *testing.T) {
	m := &Module{Cfg: Defaults(), Store: Store{Dir: t.TempDir()}, Actor: "test"}
	m.Cfg.Retry.MaxPostpones = 1
	now := time.Now().UTC().Truncate(time.Second)
	d := &Dispatch{ID: 1, Status: StWaiting}
	for range 5 {
		m.postpone(d, now, "out", now.Add(time.Hour))
	}
	if d.Status != StWaiting || d.Postpones != 0 || d.NextTry != stamp(now.Add(time.Hour+time.Minute)) {
		t.Errorf("a known reset: %+v", d)
	}
	m.postpone(d, now, "out", now.Add(72*time.Hour))
	if d.NextTry != stamp(now.Add(limitCheck)) {
		t.Errorf("a far reset is looked at again: %s", d.NextTry)
	}
	m.postpone(d, now, "nobody", time.Time{})
	m.postpone(d, now, "nobody", time.Time{})
	if d.Status != StFailed {
		t.Errorf("an ordinary wait counts: %+v", d)
	}
}
