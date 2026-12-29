package dp

import "testing"

// "read" at the fleet says that an agent changes nothing, not that it reads: a
// research job must not land at a Claude without tools.
func TestReadersAndToolless(t *testing.T) {
	c := Defaults()
	mk := func(name, access, driver string) FleetAgent {
		a := harness(name, access)
		a.Driver = driver
		return a
	}
	look := mk("claude-look", "look", "claude")
	look.Models, look.Efforts = []string{"sonnet", "opus"}, []string{"medium"}
	research, write := Need{Role: "research", Complexity: 3, Needs: "read"}, Need{Role: "write", Complexity: 3, Needs: "none"}

	s := snap(mk("claude", "read", "claude"), mk("helper", "read", "claude"), mk("own", "read", ""))
	p, err := c.Choose(s, research, PickOpts{})
	if err == nil {
		t.Errorf("a research job went to %s, which has no tools", p.Agent)
	}
	if w := why(p, "auto-helper"); w != "tools none, the work needs read" {
		t.Errorf("auto-helper: %s", w)
	}
	for _, reader := range []FleetAgent{mk("codex", "read", "codex"), mk("gemini", "read", "gemini"), mk("peek", "look", "claude"), look} {
		p, err := c.Choose(snap(mk("claude", "read", "claude"), reader), research, PickOpts{})
		if err != nil || p.Agent != reader.Name {
			t.Errorf("research at %s: %+v %v", reader.Name, p.Agent, err)
		}
	}
	p, err = c.Choose(snap(mk("helper", "read", "claude"), look), write, PickOpts{})
	if err != nil || p.Agent != "helper" {
		t.Errorf("writing went to %s: %v", p.Agent, err)
	}
	if w := why(p, "claude-look-sonnet-medium"); w != "it reads files or the web, the work does not need it" {
		t.Errorf("claude-look for writing: %s", w)
	}
	if p, err := c.Choose(snap(look), write, PickOpts{Forced: "claude-look"}); err != nil || p.Agent != "claude-look" {
		t.Errorf("the caller named it: %v", err)
	}
	if _, err := c.Choose(snap(look), research, PickOpts{Tools: true}); err == nil {
		t.Error("a look agent took a set of MCP servers")
	}
	if _, err := c.Choose(snap(look), Need{Role: "code", Complexity: 3, Needs: "full"}, PickOpts{}); err == nil {
		t.Error("a look agent took work that changes files")
	}
	// an entry somebody wrote for a Claude without tools does not give it any
	c.Catalog = []Entry{{ID: "wrong", Agent: "claude", Tier: 3, Tools: "read", Where: "cloud"}}
	if p, err := c.Choose(snap(mk("claude", "read", "claude")), research, PickOpts{}); err == nil {
		t.Errorf("the entry %s claims tools the agent has not", p.Entry)
	}
}
