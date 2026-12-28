package wk

import (
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const testToken = "kombinat_agent_00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"

// fakeBus serves one answer to POST /actors/... and counts revocations.
func fakeBus(t *testing.T, status int, body string) (*Bus, *[]string) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "bus.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	asked := &[]string{}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*asked = append(*asked, r.Method+" "+r.URL.Path)
		if r.Method == http.MethodDelete {
			_, _ = w.Write([]byte(`{"ok":true,"data":{}}`))
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})}
	go srv.Serve(ln) //nolint:errcheck
	t.Cleanup(func() { srv.Close() })
	t.Setenv("KOMBINAT_BUS", sock)
	return NewBus(), asked
}

func TestAskToken(t *testing.T) {
	good := `{"ok":true,"data":{"id":7,"token":"` + testToken + `","url":"http://127.0.0.1:2138"}}`
	j := &Job{ID: 1, Agent: "coder", API: true, Depth: 1, TimeoutSeconds: 60}

	w := testWorker(t, t.TempDir(), "w", "")
	var asked *[]string
	w.Bus, asked = fakeBus(t, 201, good)
	if tok, why := w.askToken(&Job{ID: 1, Agent: "coder"}); tok != nil || why != "" || len(*asked) != 0 {
		t.Fatalf("an agent without api was given a token: %v %q", tok, why)
	}
	tok, why := w.askToken(j)
	if tok == nil || why != "" {
		t.Fatalf("no token: %q", why)
	}
	env := tok.env([]string{"PATH=/bin", "WSLENV=X/p"})
	for _, want := range []string{"KOMBINAT_API_TOKEN=" + testToken, "KOMBINAT_API_URL=http://127.0.0.1:2138", "WSLENV=X/p:KOMBINAT_API_URL/w:KOMBINAT_API_TOKEN/w"} {
		if !slices.Contains(env, want) {
			t.Errorf("the environment lacks %s: %q", want, env)
		}
	}
	tok.revoke()
	tok.revoke()
	if want := []string{"POST /actors/agent-coder/tokens", "DELETE /actors/agent-coder/tokens/7"}; !slices.Equal(*asked, want) {
		t.Fatalf("asked %q, want %q", *asked, want)
	}

	// Whatever the core answers, the job runs; a bad answer is revoked and not shown.
	for name, x := range map[string]struct {
		status int
		body   string
	}{
		"refused":       {508, `{"ok":false,"error":"delegation is too deep"}`},
		"foreign url":   {201, strings.Replace(good, "127.0.0.1", "evil.example", 1)},
		"short token":   {201, strings.Replace(good, "ddeeff\"", "\"", 1)},
		"not even JSON": {201, testToken},
	} {
		w.Bus, asked = fakeBus(t, x.status, x.body)
		tok, why := w.askToken(j)
		if tok != nil || !strings.Contains(why, "without a token") || strings.Contains(why, testToken[:30]) {
			t.Errorf("%s: %v %q", name, tok, why)
		}
		if strings.Contains(x.body, `"id":7`) && len(*asked) != 2 {
			t.Errorf("%s: not revoked: %q", name, *asked)
		}
	}
	var none *apiToken
	none.revoke()
	if got := none.env([]string{"A=1"}); len(got) != 1 {
		t.Fatalf("no token, yet %q", got)
	}
}

func TestTokenIsClearedFromText(t *testing.T) {
	c := Defaults()
	tok := &apiToken{value: testToken}
	for _, s := range []string{"x " + testToken + " y", "x " + testToken[:30]} {
		if got := c.Scrub(s); strings.Contains(got, "00112233") {
			t.Errorf("Scrub(%q) = %q", s, got)
		}
	}
	for _, cut := range []int{1, 14, 20, 60} {
		if got := tok.trimTail(testToken[cut:] + " rest"); got != redacted+" rest" {
			t.Errorf("a tail cut at %d: %q", cut, got)
		}
	}
	if got := tok.trimTail("plain"); got != "plain" {
		t.Errorf("plain text changed: %q", got)
	}
}

func TestCallerFromEnv(t *testing.T) {
	for _, x := range []struct {
		origin, depth string
		ok            bool
	}{{"", "", true}, {"agent-a", "1", true}, {"agent-a", "", false}, {"agent-a", "0", false}, {"agent-a", "x", false}, {"", "2", false}} {
		t.Setenv("KOMBINAT_ORIGIN", x.origin)
		t.Setenv("KOMBINAT_DEPTH", x.depth)
		if _, err := callerFromEnv(); (err == nil) != x.ok {
			t.Errorf("%+v: %v", x, err)
		}
	}
}

func TestWhatAnAgentMayQueue(t *testing.T) {
	dir := t.TempDir()
	cfg := `{"queue": {"max_active_per_agent": 2}, "gate": {"tiers": []}, "workdir": {"actors": ["agent-a", "module:m"]}, "tools": {"actors": ["agent-a", "module:m"]},
	  "agents": [{"name": "r", "command": ["cat"], "tier": "read"}, {"name": "w", "command": ["cat"], "tier": "write"}]}`
	human := testWorker(t, dir, "w", cfg)
	theirs, err := human.Enqueue(EnqueueRequest{Agent: "r", Prompt: "x", Priority: 5})
	if err != nil {
		t.Fatal(err)
	}
	agent := testWorker(t, dir, "w", cfg)
	agent.Actor, agent.RawActor, agent.Caller = "agent-a", "agent-a", Caller{"agent-a", 2}
	// Neither its own name on a list nor a listed module on its behalf helps.
	for _, actor := range []string{"agent-a", "module:m", ""} {
		agent.RawActor = actor
		if agent.Human() || agent.listed(agent.Cfg.Tools.Actors) {
			t.Errorf("an agent counts as listed through %q", actor)
		}
	}
	for name, r := range map[string]EnqueueRequest{
		"task": {Agent: "r", Task: 1}, "priority": {Agent: "r", Prompt: "x", Priority: 1}, "tools": {Agent: "r", Prompt: "x", Tools: "cad"},
		"write tier": {Agent: "w", Prompt: "x"}, // wants a stamp, and there is no bus here
		"a token":    {Agent: "r", Prompt: "use " + testToken},
		"continue":   {Agent: "r", Prompt: "x", Continue: theirs.ID},
	} {
		if _, err := agent.Enqueue(r); err == nil || strings.Contains(err.Error(), testToken[:30]) {
			t.Errorf("%s: %v", name, err)
		}
	}
	mine, err := agent.Enqueue(EnqueueRequest{Agent: "r", Prompt: "x", Title: "t " + testToken})
	if err != nil {
		t.Fatal(err)
	}
	if mine.Origin != "agent-a" || mine.Depth != 2 || strings.Contains(mine.Title, "kombinat_agent_") {
		t.Fatalf("job: %+v", mine)
	}
	// The bound counts the agent behind a module too, and nobody else's jobs.
	via := testWorker(t, dir, "w", cfg)
	via.Actor, via.Caller = "module:m", Caller{"agent-a", 1}
	if _, err := via.Enqueue(EnqueueRequest{Agent: "r", Prompt: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.Enqueue(EnqueueRequest{Agent: "r", Prompt: "x"}); err == nil || !strings.Contains(err.Error(), "max_active_per_agent") {
		t.Fatalf("a third active job: %v", err)
	}
	if _, err := human.Enqueue(EnqueueRequest{Agent: "r", Prompt: "x"}); err != nil {
		t.Fatalf("the bound of an agent stopped the human: %v", err)
	}
	if _, _, err := agent.Cancel(theirs.ID, ""); exitCode(err) != exitNotFound {
		t.Fatalf("an agent cancelled another's job: %v", err)
	}
	if _, _, err := agent.Cancel(mine.ID, ""); err != nil {
		t.Fatal(err)
	}
}

func TestOnlyTheHumansConfigGivesAPI(t *testing.T) {
	w := testWorker(t, t.TempDir(), "w", "")
	raw := `{"name":"c","source":"SRC","command":["x"],"tier":"read","access":"read","api":true,"found":true}`
	if a, err := w.fromFleet("c", strings.Replace(raw, "SRC", "config", 1)); err != nil || !a.API {
		t.Fatalf("config: %+v %v", a, err)
	}
	for _, src := range []string{"module:kit", "discovered", ""} {
		if _, err := w.fromFleet("c", strings.Replace(raw, "SRC", src, 1)); err == nil {
			t.Errorf("api from %q was accepted", src)
		}
	}
}
