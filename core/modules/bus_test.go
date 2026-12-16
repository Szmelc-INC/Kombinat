package modules

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Szmelc-INC/Kombinat/core/events"
)

// grantedModule writes a shell module that asks for grants and is granted them.
func grantedModule(t *testing.T, root, name, script string, grants ...string) {
	t.Helper()
	shellModule(t, root, name, script)
	quoted := `"` + strings.Join(grants, `", "`) + `"`
	write(t, root, "modules/"+name+"/module.json", strings.Replace(strings.ReplaceAll(strings.ReplaceAll(manifestTmpl, "NAME", name), "DEPENDS", "[]"),
		`"locales": ["en", "pl"]`, `"locales": ["en", "pl"], "grants": [`+quoted+`]`, 1))
}

func busClient(path string) *http.Client {
	return &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}}}
}

func busDo(t *testing.T, c *http.Client, method, path, body string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, "http://bus"+path, strings.NewReader(body))
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var env map[string]any
	if err := json.Unmarshal(b, &env); err != nil {
		t.Fatalf("%s %s: %s", method, path, b)
	}
	return resp.StatusCode, env
}

func TestBusReadsAndWritesEvents(t *testing.T) {
	root := t.TempDir()
	grantedModule(t, root, "reader", "true\n", "events.read")
	write(t, root, "config/core.toml", "[modules]\ngrants = [\"reader:events.read\"]\n")
	r := runFixture(t, root, "reader", 5*time.Second)
	m, _, _ := r.Manager.Running(context.Background(), "reader")
	if !needsBus(m) {
		t.Fatal("events.read must give a bus")
	}
	bus, err := r.OpenBus(context.Background(), m, "web", 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer bus.Close()
	c := busClient(bus.Path)

	code, env := busDo(t, c, "GET", "/events?action=core.module&subject=reader", "")
	if code != 200 || len(env["data"].([]any)) != 1 {
		t.Fatalf("read: %d %v", code, env)
	}
	if code, env = busDo(t, c, "POST", "/events", `{"action":"reader.seen","summary":"saw it","payload":{"token":"x"}}`); code != 201 {
		t.Fatalf("write: %d %v", code, env)
	}
	e := env["data"].(map[string]any)
	if e["actor"] != "web" || e["subject"] != "reader" || e["payload"].(map[string]any)["token"] != events.Redacted {
		t.Fatalf("written event: %v", e)
	}
	if code, _ = busDo(t, c, "POST", "/events", `{"action":"core.module.enable"}`); code != 403 {
		t.Fatalf("foreign namespace: %d", code)
	}
	if code, _ = busDo(t, c, "POST", "/events", `{"action":"reader.second"}`); code != 201 {
		t.Fatalf("second event: %d", code)
	}
	if code, _ = busDo(t, c, "POST", "/events", `{"action":"reader.third"}`); code != 429 {
		t.Fatalf("over the cap: %d", code)
	}
	if code, _ = busDo(t, c, "GET", "/modules", ""); code != 403 {
		t.Fatalf("modules without modules.call: %d", code)
	}

	// A wait returns as soon as a matching event lands.
	done := make(chan int, 1)
	go func() {
		_, env := busDo(t, c, "GET", "/events?action=reader.late&wait=5", "")
		done <- len(env["data"].([]any))
	}()
	time.Sleep(300 * time.Millisecond)
	start := time.Now()
	if _, err := r.Manager.Log.Append(context.Background(), events.Event{Actor: "test", Action: "reader.late", Summary: "late"}); err != nil {
		t.Fatal(err)
	}
	// The waiter must wake well before its 5 s.
	select {
	case n := <-done:
		if n != 1 || time.Since(start) > 2*time.Second {
			t.Fatalf("waiter got %d events after %s", n, time.Since(start))
		}
	case <-time.After(4 * time.Second):
		t.Fatal("waiter did not wake")
	}
}

func TestBusAbsentWithoutGrant(t *testing.T) {
	root := t.TempDir()
	grantedModule(t, root, "plain", `printf '%s' "${KOMBINAT_BUS:-none}"`, "events.read")
	r := runFixture(t, root, "plain", 5*time.Second)
	res, _ := r.Run(context.Background(), "plain", RunRequest{}, "test")
	if res.Stdout != "none" {
		t.Fatalf("asked but not granted must get no bus: %q", res.Stdout)
	}
}

func TestBusCallsAnotherModule(t *testing.T) {
	needRuntime(t, "curl")
	root := t.TempDir()
	call := `curl -s --unix-socket "$KOMBINAT_BUS" -H 'Content-Type: application/json' -d "{\"args\":[\"$1\"]}" "http://bus/modules/$1/run"`
	grantedModule(t, root, "caller", call+"\n", "modules.call")
	shellModule(t, root, "callee", `printf 'callee %s as %s\n' "$1" "$KOMBINAT_ACTOR"`)
	write(t, root, "config/core.toml", "[modules]\ngrants = [\"caller:*\"]\n")
	r := runFixture(t, root, "caller", 10*time.Second)
	if _, err := r.Manager.Enable(context.Background(), "callee", "test"); err != nil {
		t.Fatal(err)
	}
	res, _ := r.Run(context.Background(), "caller", RunRequest{Args: []string{"callee"}}, "web")
	if !strings.Contains(res.Stdout, `callee callee as module:caller`) {
		t.Fatalf("nested run: %q", res.Stdout)
	}
	list, _ := r.Manager.Log.List(context.Background(), events.Query{Action: "core.module.run", Subject: "callee", Limit: 5})
	if len(list) != 1 || list[0].Actor != "module:caller" || list[0].Payload["origin"] != "web" || list[0].Payload["depth"] != float64(1) {
		t.Fatalf("nested run event: %+v", list)
	}

	// A module that calls itself stops at the depth limit.
	res, _ = r.Run(context.Background(), "caller", RunRequest{Args: []string{"caller"}}, "web")
	if !strings.Contains(res.Stdout, "nest deeper than 3") {
		t.Fatalf("recursion: %q", res.Stdout)
	}
}

func TestBusLifecycle(t *testing.T) {
	root := t.TempDir()
	grantedModule(t, root, "switcher", "true\n", "modules.lifecycle")
	shellModule(t, root, "target", "true\n")
	write(t, root, "config/core.toml", "[modules]\ngrants = [\"switcher:modules.lifecycle\"]\n")
	r := runFixture(t, root, "switcher", 5*time.Second)
	ctx := context.Background()
	m, _, _ := r.Manager.Running(ctx, "switcher")
	bus, err := r.OpenBus(ctx, m, "web", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer bus.Close()
	c := busClient(bus.Path)

	code, env := busDo(t, c, "GET", "/modules", "")
	if code != 200 || !strings.Contains(fmt.Sprint(env["data"]), "target") || !strings.Contains(fmt.Sprint(env["data"]), "disabled") {
		t.Fatalf("list with every status: %d %v", code, env)
	}
	if code, env = busDo(t, c, "POST", "/modules/target/enable", ""); code != 200 {
		t.Fatalf("enable: %d %v", code, env)
	}
	if _, running, _ := r.Manager.Running(ctx, "target"); !running {
		t.Fatal("target must run after enable")
	}
	list, _ := r.Manager.Log.List(ctx, events.Query{Action: "core.module.enable", Subject: "target", Limit: 1})
	if len(list) != 1 || list[0].Actor != "module:switcher" || list[0].Payload["origin"] != "web" {
		t.Fatalf("enable event: %+v", list)
	}
	if code, _ = busDo(t, c, "POST", "/modules/switcher/disable", ""); code != 403 {
		t.Fatalf("self disable: %d", code)
	}
	if code, _ = busDo(t, c, "POST", "/modules/target/explode", ""); code != 404 {
		t.Fatalf("unknown verb: %d", code)
	}
	if code, _ = busDo(t, c, "POST", "/modules/target/run", ""); code != 403 {
		t.Fatalf("run needs modules.call: %d", code)
	}
	if code, _ = busDo(t, c, "POST", "/modules/target/disable", ""); code != 200 {
		t.Fatalf("disable: %d", code)
	}
}
