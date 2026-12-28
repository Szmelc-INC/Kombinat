package modules

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Szmelc-INC/Kombinat/core/events"
)

// issuer is a module with the actors.issue grant and its open bus.
func issuer(t *testing.T, ctx context.Context, maxDepth int, granted bool) (*Runner, *Bus) {
	t.Helper()
	root := t.TempDir()
	grantedModule(t, root, "boss", "true\n", "actors.issue", "modules.call", "modules.lifecycle")
	shellModule(t, root, "target", `printf '%s %s %s' "$KOMBINAT_ACTOR" "${KOMBINAT_ORIGIN:-none}" "${KOMBINAT_DEPTH:-none}"; printf ' %s' "${KOMBINAT_ORIGIN_REF:-none}"`)
	grants := `"boss:modules.call", "boss:modules.lifecycle"`
	if granted {
		grants += `, "boss:actors.issue"`
	}
	write(t, root, "config/core.toml", "[modules]\ngrants = ["+grants+"]\n")
	r := runFixture(t, root, "boss", 5*time.Second)
	if _, err := r.Manager.Enable(ctx, "target", "test"); err != nil {
		t.Fatal(err)
	}
	r.Agents = &AgentTokens{MaxDepth: maxDepth, URL: "http://127.0.0.1:1", Taken: []string{"agent-taken"}}
	m, _, _ := r.Manager.Running(ctx, "boss")
	bus, err := r.OpenBus(ctx, m, "module:boss", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(bus.Close)
	return r, bus
}

const ask = `{"ttl_seconds":60,"depth":1,"ref":"job/7"}`

func TestAgentTokenLife(t *testing.T) {
	r, bus := issuer(t, context.Background(), 2, true)
	c := busClient(bus.Path)
	code, env := busDo(t, c, "POST", "/actors/agent-echo/tokens", ask)
	if code != 201 {
		t.Fatalf("issue: %d %v", code, env)
	}
	d := env["data"].(map[string]any)
	raw := d["token"].(string)
	if len(raw) != len(AgentTokenPrefix)+64 || d["actor"] != "agent-echo" || d["depth"] != float64(1) || d["url"] != "http://127.0.0.1:1" {
		t.Fatalf("answer: %v", d)
	}
	if d, ok := r.Agents.Match(raw); !ok || d != (Delegation{"agent-echo", 1, "job/7"}) {
		t.Fatalf("match: %+v %v", d, ok)
	}
	if _, ok := r.Agents.Match(raw[:len(raw)-1]); ok {
		t.Fatal("a cut token matched")
	}

	// Another bus may not end it, nor may this one under another actor.
	m, _, _ := r.Manager.Running(context.Background(), "boss")
	other, err := r.OpenBus(context.Background(), m, "web", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/actors/agent-echo/tokens/%v", d["id"])
	if code, _ = busDo(t, busClient(other.Path), "DELETE", path, ""); code != 404 {
		t.Fatalf("revoked over another bus: %d", code)
	}
	other.Close()
	if code, _ = busDo(t, c, "DELETE", strings.Replace(path, "echo", "else", 1), ""); code != 404 {
		t.Fatalf("revoked under another actor: %d", code)
	}
	if _, ok := r.Agents.Match(raw); !ok {
		t.Fatal("closing another bus ended the token")
	}
	if code, _ = busDo(t, c, "DELETE", path, ""); code != 200 {
		t.Fatalf("revoke: %d", code)
	}
	if _, ok := r.Agents.Match(raw); ok {
		t.Fatal("a revoked token matches")
	}

	// The log knows both, and never the token.
	list, _ := r.Manager.Log.List(context.Background(), events.Query{Action: "core.agent.token", Limit: 9})
	if len(list) != 2 || list[0].Action != "core.agent.token.issue" || list[0].Actor != "module:boss" || list[0].Subject != "agent-echo" || list[1].Action != "core.agent.token.revoke" {
		t.Fatalf("events: %+v", list)
	}
	if strings.Contains(fmt.Sprintf("%+v", list), AgentTokenPrefix) {
		t.Fatalf("a token in the log: %+v", list)
	}
}

func TestAgentTokenRefusals(t *testing.T) {
	_, bus := issuer(t, context.Background(), 2, true)
	c := busClient(bus.Path)
	for _, x := range []struct {
		actor, body string
		want        int
	}{
		{"cli", ask, 400}, {"web", ask, 400}, {"api", ask, 400}, {"echo", ask, 400},
		{"core:schedule", ask, 400}, {"module:boss", ask, 400}, {"agent-", ask, 400},
		{"agent-Echo", ask, 400}, {"agent-a:b", ask, 400}, {"agent-a%20b", ask, 400}, {"agent-a%0Ab", ask, 400},
		{"agent-taken", ask, 409},
		{"agent-echo", `{"ttl_seconds":60,"depth":3}`, 508},
		{"agent-echo", `{"ttl_seconds":60,"depth":0}`, 400},
		{"agent-echo", `{"ttl_seconds":60,"depth":-1}`, 400},
		{"agent-echo", `{"ttl_seconds":0,"depth":1}`, 400},
		{"agent-echo", `{"ttl_seconds":86401,"depth":1}`, 400},
		{"agent-echo", `{"ttl_seconds":60,"depth":1,"actor":"cli"}`, 400},
		{"agent-echo", `{"ttl_seconds":60,"depth":1,"ref":"a b"}`, 400},
		{"agent-echo", ``, 400},
	} {
		code, env := busDo(t, c, "POST", "/actors/"+x.actor+"/tokens", x.body)
		if code != x.want || strings.Contains(fmt.Sprint(env), AgentTokenPrefix) {
			t.Errorf("%s %s: %d %v, want %d", x.actor, x.body, code, env, x.want)
		}
	}

	_, off := issuer(t, context.Background(), 0, true)
	if code, _ := busDo(t, busClient(off.Path), "POST", "/actors/agent-echo/tokens", ask); code != 409 {
		t.Errorf("max_depth 0: %d", code)
	}
	_, bare := issuer(t, context.Background(), 2, false)
	if code, _ := busDo(t, busClient(bare.Path), "POST", "/actors/agent-echo/tokens", ask); code != 403 {
		t.Errorf("without the grant: %d", code)
	}
	r, cli := issuer(t, context.Background(), 2, true)
	r.Agents = nil
	if code, _ := busDo(t, busClient(cli.Path), "POST", "/actors/agent-echo/tokens", ask); code != 409 {
		t.Errorf("without a server: %d", code)
	}
}

func TestAgentTokenEndsWithItsBusAndTime(t *testing.T) {
	r, bus := issuer(t, context.Background(), 2, true)
	_, env := busDo(t, busClient(bus.Path), "POST", "/actors/agent-echo/tokens", ask)
	raw := env["data"].(map[string]any)["token"].(string)
	bus.Close()
	if _, ok := r.Agents.Match(raw); ok {
		t.Fatal("a token outlived its bus")
	}
	// A request answered while the bus closes gets none.
	if _, _, err := r.Agents.issue(bus.h, Delegation{Actor: "agent-echo", Depth: 1}, time.Minute); err == nil {
		t.Fatal("a closed bus issued")
	}

	h := &busHandler{}
	raw, _, err := r.Agents.issue(h, Delegation{Actor: "agent-echo", Depth: 1}, 20*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(40 * time.Millisecond)
	if _, ok := r.Agents.Match(raw); ok {
		t.Fatal("an expired token matches")
	}
	for i := 0; i < maxBusTokens; i++ {
		if _, _, err := r.Agents.issue(h, Delegation{Actor: "agent-echo", Depth: 1}, time.Minute); err != nil {
			t.Fatalf("token %d (the expired one must not count): %v", i, err)
		}
	}
	if _, _, err := r.Agents.issue(h, Delegation{Actor: "agent-echo", Depth: 1}, time.Minute); err == nil {
		t.Fatal("no cap on the tokens of one bus")
	}
}

// A run that an agent asked for hands its depth on and gains no powers.
func TestAgentChain(t *testing.T) {
	ctx := WithAgent(context.Background(), Delegation{"agent-echo", 2, "job/7"})
	r, bus := issuer(t, context.Background(), 8, true)
	m, _, _ := r.Manager.Running(ctx, "boss")
	inner, err := r.OpenBus(ctx, m, "agent-echo", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer inner.Close()
	c := busClient(inner.Path)
	for _, depth := range []string{"1", "2", "3"} {
		if code, _ := busDo(t, c, "POST", "/actors/agent-echo/tokens", `{"ttl_seconds":60,"depth":`+depth+`}`); code != 403 {
			t.Errorf("an agent's run issued a token of depth %s: %d", depth, code)
		}
	}
	if code, _ := busDo(t, c, "POST", "/modules/target/disable", ""); code != 403 {
		t.Errorf("an agent's run changed a lifecycle: %d", code)
	}
	code, env := busDo(t, c, "POST", "/modules/target/run", "")
	if code != 200 || env["data"].(map[string]any)["stdout"] != "module:boss agent-echo 2 job/7" {
		t.Fatalf("nested run: %d %v", code, env)
	}
	list, _ := r.Manager.Log.List(ctx, events.Query{Action: "core.module.run", Subject: "target", Limit: 1})
	if p := list[0].Payload; p["origin"] != "agent-echo" || p["delegation"] != float64(2) || p["origin_ref"] != "job/7" {
		t.Fatalf("event: %+v", list[0])
	}
	// Without an agent nothing changes.
	if _, env = busDo(t, busClient(bus.Path), "POST", "/modules/target/run", ""); env["data"].(map[string]any)["stdout"] != "module:boss none none none" {
		t.Fatalf("plain run: %v", env)
	}
}

// A worker killed outright leaves no live token, though it revoked nothing.
func TestKilledWorkerLeavesNoToken(t *testing.T) {
	needRuntime(t, "curl")
	root := t.TempDir()
	daemonModule(t, root, "pulse", `"grants": ["worker", "actors.issue"]`, "true\n",
		`curl -s --unix-socket "$KOMBINAT_BUS" -d '{"ttl_seconds":600,"depth":1}' http://bus/actors/agent-echo/tokens >"$KOMBINAT_DATA/answer"
kill -9 $$
`)
	write(t, root, "config/core.toml", "[modules]\ngrants = [\"pulse:*\"]\n")
	r := runFixture(t, root, "pulse", 5*time.Second)
	r.Agents = &AgentTokens{MaxDepth: 1}
	ctx, cancel := context.WithCancel(context.Background())
	d := &Daemons{Runner: r, LogDir: t.TempDir(), Tick: 50 * time.Millisecond}
	done := make(chan struct{})
	go func() { d.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	waitFor(t, "a token", 4*time.Second, func() bool {
		return countEvents(r, events.Query{Action: "core.agent.token.issue"}) > 0
	})
	waitFor(t, "the exit", 4*time.Second, func() bool {
		return countEvents(r, events.Query{Action: "core.module.worker.exit"}) > 0
	})
	r.Agents.mu.Lock()
	defer r.Agents.mu.Unlock()
	if len(r.Agents.live) != 0 {
		t.Fatalf("%d tokens outlived the worker", len(r.Agents.live))
	}
}
