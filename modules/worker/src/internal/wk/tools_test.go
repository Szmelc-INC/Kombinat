package wk

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const toolsCfg = `{"tools":{"servers":[
  {"set":"cad","name":"modeller","command":["cat","--stdio"],"env":["HOST=localhost"]},
  {"set":"cad","name":"viewer","url":"http://127.0.0.1:9/mcp"},
  {"set":"other","name":"gone","command":["no-such-program-x"]}]}}`

func TestToolSetsAreTheHumansConfig(t *testing.T) {
	w := testWorker(t, t.TempDir(), "w", toolsCfg)
	claude := Agent{Name: "c", Driver: "claude"}
	s, err := w.pickTools(claude, "cad")
	if err != nil || len(s) != 2 {
		t.Fatalf("got %+v, %v", s, err)
	}
	var doc struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(mcpConfig(s)), &doc); err != nil {
		t.Fatal(err)
	}
	m, v := doc.MCPServers["modeller"], doc.MCPServers["viewer"]
	if len(doc.MCPServers) != 2 || m["command"] != "cat" || m["type"] != "stdio" || v["type"] != "http" || v["url"] != "http://127.0.0.1:9/mcp" {
		t.Fatalf("got %s", mcpConfig(s))
	}
	for name, c := range map[string]struct {
		agent    Agent
		set, raw string
		want     string
	}{
		"no such set":    {claude, "nope", "", "configured: cad, other"},
		"other driver":   {Agent{Name: "x", Driver: "codex"}, "cad", "", "cannot take MCP servers"},
		"no driver":      {Agent{Name: "x"}, "cad", "", "cannot take MCP servers"},
		"other actor":    {claude, "cad", "module:x", "tools.actors"},
		"missing binary": {claude, "other", "", "no-such-program-x"},
	} {
		w.RawActor = c.raw
		if _, err := w.pickTools(c.agent, c.set); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// The default config has no set at all.
	if n := len(testWorker(t, t.TempDir(), "w", "").Cfg.toolSets); n != 0 {
		t.Errorf("the default config has %d sets", n)
	}
	for _, s := range []string{
		`{"name":"a","command":["cat"]}`,
		`{"set":"s","command":["cat"]}`,
		`{"set":"s","name":"a"}`,
		`{"set":"s","name":"a","command":["cat"],"url":"http://127.0.0.1/"}`,
		`{"set":"s","name":"a","command":["./here"]}`,
		`{"set":"s","name":"a","command":["cat","${HOME}"]}`,
		`{"set":"s","name":"a","command":["cat"],"env":["API_KEY=x"]}`,
		`{"set":"s","name":"a","command":["cat"],"env":["KOMBINAT_BUS=x"]}`,
		`{"set":"s","name":"a","command":["cat"],"env":["PLAIN"]}`,
		`{"set":"s","name":"a","url":"file:///etc/passwd"}`,
		`{"set":"s","name":"a","url":"http://me:pw@127.0.0.1/"}`,
		`{"set":"s","name":"a","url":"http://127.0.0.1/?token=x"}`,
		`{"set":"s","name":"a","command":["cat"]},{"set":"s","name":"a","command":["cat"]}`,
	} {
		if _, err := LoadConfig(`{"tools":{"servers":[` + s + `]}}`); exitCode(err) != exitConfig || !strings.HasPrefix(err.Error(), "tools.servers[") {
			t.Errorf("%s: want a config error naming the entry, got %v", s, err)
		}
	}
}

func TestContinueRefusals(t *testing.T) {
	dir := t.TempDir()
	work, _ := filepath.EvalSymlinks(t.TempDir())
	adapter := filepath.Join(dir, "adapter.sh")
	// Knows a conversation when a file with its id lies next to it.
	if err := os.WriteFile(adapter, []byte("#!/bin/sh\n[ \"$1 $3\" = \"--resume --check\" ] || exit 9\n[ -e \"$(dirname \"$0\")/$2\" ] || { echo 'adapter: gone' >&2; exit 4; }\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	a := Agent{Name: "c", Driver: "claude", Command: []string{adapter}}
	w := testWorker(t, filepath.Join(dir, "data"), "w", "")
	id := make([]string, 7)
	for i := range id {
		if id[i] = newSession(); !sessionRe.MatchString(id[i]) {
			t.Fatalf("session id %q", id[i])
		}
	}
	add := func(n int64, s, state, started, wd string, more func(*Job)) *Job {
		j := &Job{ID: n, Agent: "c", State: state, Started: started, Session: s, Dir: wd, RequestedBy: "test"}
		if more != nil {
			more(j)
		}
		return j
	}
	jobs := []*Job{
		add(1, id[0], StateDone, "x", work, func(j *Job) { j.Tools, j.Model = "cad", "opus" }),
		add(2, "", StateDone, "x", work, nil),
		add(3, id[1], StateRunning, "x", work, nil),
		add(4, id[2], StateCancelled, "", work, nil),
		add(5, id[3], StateDone, "x", work, nil), // its conversation is gone
		add(6, id[4], StateDone, "x", "", nil),   // no directory of its own left
		add(7, id[5], StateDone, "x", work, nil), // continued by 8
		add(8, id[5], StateFailed, "x", work, nil),
		add(9, id[6], StateDone, "x", work, nil), // 10 was refused its stamp, so 9 is still the last
		add(10, id[6], StateCancelled, "", work, nil),
		add(11, id[0], StateCancelled, "", filepath.Join(work, "missing"), nil),
	}
	_ = w.Store.Update(func(d *storeDoc) (bool, error) { d.Jobs, d.NextID = jobs, 12; return true, nil })
	for _, i := range []int{0, 5, 6} {
		_ = os.WriteFile(filepath.Join(dir, id[i]), []byte("x"), 0o600)
	}
	r := EnqueueRequest{Continue: 1}
	if _, err := w.earlier(&r, a); err != nil || r.Dir != work || r.Tools != "cad" || r.Model != "opus" {
		t.Fatalf("got %+v, %v", r, err)
	}
	for _, n := range []int64{8, 9} {
		if _, err := w.earlier(&EnqueueRequest{Continue: n, Dir: work}, a); err != nil {
			t.Errorf("job %d: %v", n, err)
		}
	}
	for name, c := range map[string]struct {
		r     EnqueueRequest
		agent Agent
		actor string
		want  string
	}{
		"unknown":        {EnqueueRequest{Continue: 99}, a, "test", "no job 99"},
		"not kept":       {EnqueueRequest{Continue: 2}, a, "test", "kept no conversation"},
		"running":        {EnqueueRequest{Continue: 3}, a, "test", "not finished"},
		"never ran":      {EnqueueRequest{Continue: 4}, a, "test", "never ran"},
		"gone":           {EnqueueRequest{Continue: 5}, a, "test", "adapter: gone"},
		"own dir gone":   {EnqueueRequest{Continue: 6}, a, "test", "is gone"},
		"continued":      {EnqueueRequest{Continue: 7}, a, "test", "continue job 8"},
		"other actor":    {EnqueueRequest{Continue: 1}, a, "module:x", "only its requester"},
		"other agent":    {EnqueueRequest{Continue: 1}, Agent{Name: "d", Driver: "claude"}, "test", "ran agent c"},
		"other driver":   {EnqueueRequest{Continue: 1}, Agent{Name: "c", Driver: "codex"}, "test", "cannot continue"},
		"other dir":      {EnqueueRequest{Continue: 1, Dir: dir}, a, "test", "not in " + dir},
		"dir for no dir": {EnqueueRequest{Continue: 6, Dir: work}, a, "test", "empty directory"},
	} {
		w.Actor = c.actor
		if _, err := w.earlier(&c.r, c.agent); err == nil || !strings.HasPrefix(err.Error(), "--continue: ") || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	w.Actor = "test"
	if err := os.Rename(work, work+".old"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.earlier(&EnqueueRequest{Continue: 1}, a); err == nil || !strings.Contains(err.Error(), "directory of job 1 changed") {
		t.Errorf("a directory that is gone: %v", err)
	}
}

// Who may go on with whose job, under which stamp, and what a page learns of it.
func TestAnotherPlace(t *testing.T) {
	// The module may choose a directory, which makes it no place of the human.
	w := testWorker(t, t.TempDir(), "w", `{"gate": {"conversation_minutes": 60}, "workdir": {"actors": ["cli", "web", "tui", "module:workflows"]}}`)
	until := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	for _, c := range []struct {
		from, to string
		ok       bool
	}{
		{"cli", "cli", true}, {"cli", "web", true}, {"web", "cli", true}, {"tui", "web", true}, {"web", "tui", true},
		{"module:workflows", "module:workflows", true}, {"api", "api", true},
		{"module:workflows", "web", false}, {"module:assistant", "cli", false}, {"cli", "module:workflows", false}, {"web", "module:assistant", false},
		{"module:workflows", "module:assistant", false}, {"api", "web", false}, {"cli", "api", false}, {"local", "cli", false}, {"cli", "", false},
	} {
		w.Actor, w.RawActor = c.to, c.to
		j := &Job{ID: 1, Agent: "c", Tier: "exec", State: StateDone, Started: "x", Session: "s", Dir: "/p", RequestedBy: c.from, Approval: 7, StampUntil: until}
		same := c.from == c.to
		if err := w.goesOn(j, []*Job{j}); (err == nil) != c.ok {
			t.Errorf("%s goes on with a job of %s: %v", c.to, c.from, err)
		}
		if by := w.covers(j, &Job{Agent: "c", Tier: "exec", Session: "s", Dir: "/p"}); by != 0 && !same {
			t.Errorf("the stamp of %s covers %s", c.from, c.to)
		}
		want := Reply{Why: whyRequester}
		switch {
		case c.to == "api" && same: // its own job, but it may choose no directory
			want = Reply{Why: whySettings}
		case same:
			want = Reply{OK: true, Until: until}
		case c.ok:
			want = Reply{OK: true, Gated: true}
		}
		if got := w.reply(j, []*Job{j}); *got != want {
			t.Errorf("reply of a job of %s to %s: %+v, want %+v", c.from, c.to, *got, want)
		}
	}
	// the directory and the tools go along, so who may choose neither gets no box
	for _, c := range []struct{ cfg, tools, why string }{
		{`{"workdir": {"actors": ["cli"]}}`, "", whySettings},
		{`{"tools": {"actors": ["cli"]}}`, "cad", whySettings},
		{`{"tools": {"actors": ["cli"]}}`, "", ""},
	} {
		x := testWorker(t, t.TempDir(), "w", c.cfg)
		x.Actor, x.RawActor = "web", "web"
		if got := x.reply(&Job{ID: 1, State: StateDone, Started: "x", Session: "s", Dir: "/p", Tools: c.tools, RequestedBy: "cli"}, nil); got.Why != c.why || got.OK != (c.why == "") {
			t.Errorf("%s with tools %q: %+v", c.cfg, c.tools, *got)
		}
	}
	// a module's own turn is refused as such whatever else is wrong with it
	w.Actor, w.RawActor = "web", "web"
	for _, state := range States {
		if got := w.reply(&Job{ID: 1, State: state, Session: "s", RequestedBy: "module:workflows"}, nil); got.OK || got.Why != whyRequester {
			t.Errorf("a %s job of a module: %+v", state, *got)
		}
	}
	for _, list := range []string{`["cli", "module:workflows"]`, `["core:schedule"]`, `[""]`, `["a b"]`} {
		if _, err := LoadConfig(`{"gate": {"human_actors": ` + list + `}}`); exitCode(err) != exitConfig || !strings.HasPrefix(err.Error(), "gate.human_actors ") {
			t.Errorf("%s: want a config error naming the key, got %v", list, err)
		}
	}
	// an empty list: each place for itself, as before
	w = testWorker(t, t.TempDir(), "w", `{"gate": {"human_actors": []}}`)
	w.Actor = "web"
	if w.mayContinue(&Job{RequestedBy: "cli"}) || !w.mayContinue(&Job{RequestedBy: "web"}) {
		t.Error("an empty list must leave each actor its own jobs only")
	}
}

// The directory of a conversation goes with the last job that holds it.
func TestPruneDropsSessionDirectories(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	a, b := newSession(), newSession()
	for _, id := range []string{a, b} {
		if err := os.MkdirAll(s.sessionDir(id), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	d := &storeDoc{Jobs: []*Job{{ID: 1, State: StateDone, Session: a}, {ID: 2, State: StateDone, Session: b}, {ID: 3, State: StateQueued, Session: b}}}
	s.prune(d, 0)
	if _, err := os.Stat(s.sessionDir(a)); !os.IsNotExist(err) {
		t.Errorf("the directory of a dropped conversation stayed: %v", err)
	}
	if _, err := os.Stat(s.sessionDir(b)); err != nil {
		t.Errorf("a directory that job 3 still needs is gone: %v", err)
	}
}
