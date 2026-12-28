package api

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Szmelc-INC/Kombinat/core/config"
	"github.com/Szmelc-INC/Kombinat/core/events"
	"github.com/Szmelc-INC/Kombinat/core/modules"
	"github.com/Szmelc-INC/Kombinat/core/store"
)

// agentFixture is an API with a module boss that may issue tokens and a token
// of agent-echo, asked for over the bus as a module does it.
func agentFixture(t *testing.T, calls ...string) (f fixture, raw string, end func()) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cli.sh"), []byte(`printf '%s %s %s' "$KOMBINAT_ACTOR" "$KOMBINAT_ORIGIN" "$KOMBINAT_DEPTH"`), 0o600); err != nil {
		t.Fatal(err)
	}
	log := &memBackend{}
	mod := func(name string, grants ...string) *modules.Module {
		return &modules.Module{Name: name, Dir: dir, Manifest: &modules.Manifest{Name: name, Version: "0.1.0"}, Config: map[string]any{"enabled": true}, Grants: grants,
			Entrypoints: map[string]modules.Entrypoint{"cli": {Kind: "cli", Lang: "shell", Path: "cli.sh"}, "api": {Kind: "api", Lang: "shell", Path: "cli.sh"}}}
	}
	boss := mod("boss", "actors.issue")
	mgr := &modules.Manager{Modules: []*modules.Module{boss, mod("open"), mod("shut")}, Store: &memStates{states: map[string]store.ModuleState{}, log: log}, Log: events.New(log)}
	agents := &modules.AgentTokens{MaxDepth: 2, Calls: calls}
	srv := &Server{
		Config:  func() *config.Registry { return &config.Registry{} },
		Log:     events.New(log),
		Modules: mgr,
		Runner:  &modules.Runner{Manager: mgr, DataDir: t.TempDir(), Timeout: 5 * time.Second, Path: os.Getenv("PATH"), Agents: agents},
		Tokens:  Tokens{token: "api"},
		Agents:  agents,
	}
	bus, err := srv.Runner.OpenBus(context.Background(), boss, "module:boss", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(bus.Close)
	c := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", bus.Path)
	}}}
	res, err := c.Post("http://bus/actors/agent-echo/tokens", "application/json", strings.NewReader(`{"ttl_seconds":60,"depth":2}`))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var env struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	if err := json.NewDecoder(res.Body).Decode(&env); err != nil || env.Data.Token == "" {
		t.Fatalf("issue: %v %+v", err, env)
	}
	return fixture{srv.Handler(port), log}, env.Data.Token, bus.Close
}

// An agent token opens one route, however many the core serves.
func TestAgentTokenOpensOnlyItsRuns(t *testing.T) {
	f, raw, end := agentFixture(t, "open:cli")
	hdr := map[string]string{"Authorization": "Bearer " + raw}
	before := len(f.log.list)
	for _, route := range Routes {
		if route == agentRoute {
			continue
		}
		method, path, _ := strings.Cut(route, " ")
		for _, action := range []string{"enable", "disable", "start", "stop"} {
			p := strings.NewReplacer("{name}", "open", "{action}", action).Replace(path)
			if code, _ := do(t, f.h, method, p, "{}", hdr); code != http.StatusForbidden {
				t.Errorf("%s %s answered %d, want 403", method, p, code)
			}
		}
	}
	for _, x := range []struct {
		module, body string
		want         int
	}{
		{"open", `{}`, 200},
		{"open", `{"entrypoint":"cli"}`, 200},
		{"open", `{"entrypoint":"api"}`, 403},
		{"open", `{"entrypoint":"worker"}`, 403},
		{"shut", `{}`, 403},
		{"boss", `{}`, 403},
		{"ghost", `{}`, 403},
		{"open", `{"args":["take ` + raw + ` and go"]}`, 403},
		{"open", `{"stdin":"` + raw[:40] + `"}`, 403},
		{"open", `{"stdin":"kombinat_agent_ is a prefix"}`, 200},
	} {
		code, env := do(t, f.h, "POST", "/api/modules/"+x.module+"/run", x.body, hdr)
		if code != x.want {
			t.Errorf("run %s %s: %d %+v, want %d", x.module, x.body, code, env, x.want)
		}
		if code == 200 && env.Data.(map[string]any)["stdout"] != "agent-echo agent-echo 2" {
			t.Errorf("the run saw %v", env.Data)
		}
		if strings.Contains(env.Error, raw[:40]) {
			t.Errorf("the token came back in an error: %s", env.Error)
		}
	}
	if n := len(f.log.list) - before; n != 3 {
		t.Errorf("%d events, want one for each of the 3 runs", n)
	}
	b, _ := json.Marshal(f.log.list)
	if strings.Contains(string(b), raw[:30]) {
		t.Errorf("the token is in the log: %s", b)
	}

	// The shared token is not narrowed, and a dead agent token opens nothing.
	if code, _ := do(t, f.h, "POST", "/api/modules/shut/run", "{}", nil); code != 200 {
		t.Errorf("api token: %d", code)
	}
	end()
	if code, _ := do(t, f.h, "POST", "/api/modules/open/run", "{}", hdr); code != http.StatusUnauthorized {
		t.Errorf("a token outlived its bus: %d", code)
	}
}

func TestAgentTokenCallsNothingByDefault(t *testing.T) {
	f, raw, _ := agentFixture(t)
	for _, m := range []string{"open", "shut", "boss"} {
		if code, _ := do(t, f.h, "POST", "/api/modules/"+m+"/run", "{}", map[string]string{"Authorization": "Bearer " + raw}); code != http.StatusForbidden {
			t.Errorf("%s: %d", m, code)
		}
	}
}
