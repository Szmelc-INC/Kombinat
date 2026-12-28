package modules

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Szmelc-INC/Kombinat/core/events"
)

const slowScript = `touch "$KOMBINAT_DATA/began"; sleep "$1"; touch "$KOMBINAT_DATA/ended"; printf '{"action":"slow.end"}\n' >>"$KOMBINAT_EVENTS"`

// busFixture has a module caller with a bus and a module slow to run.
func busFixture(t *testing.T, timeout time.Duration) (r *Runner, bus *Bus) {
	t.Helper()
	root := t.TempDir()
	grantedModule(t, root, "caller", "true\n", "modules.call", "modules.lifecycle")
	shellModule(t, root, "slow", slowScript)
	write(t, root, "config/core.toml", "[modules]\ngrants = [\"caller:*\"]\n")
	r = runFixture(t, root, "caller", timeout)
	ctx := context.Background()
	if _, err := r.Manager.Enable(ctx, "slow", "test"); err != nil {
		t.Fatal(err)
	}
	m, _, _ := r.Manager.Running(ctx, "caller")
	bus, err := r.OpenBus(ctx, m, "web", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return r, bus
}

// hangUp asks for a run of slow and goes away once it began.
func hangUp(t *testing.T, r *Runner, bus *Bus, seconds string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		req, _ := http.NewRequestWithContext(ctx, "POST", "http://bus/modules/slow/run", strings.NewReader(`{"args":["`+seconds+`"]}`))
		if res, err := busClient(bus.Path).Do(req); err == nil {
			res.Body.Close()
			t.Error("the call ended before the client went away")
		}
	}()
	waitFor(t, "the run to begin", 5*time.Second, func() bool {
		_, err := os.Stat(filepath.Join(r.DataDir, "slow", "began"))
		return err == nil
	})
	cancel()
	<-gone
}

func slowRun(t *testing.T, r *Runner) events.Event {
	t.Helper()
	list, _ := r.Manager.Log.List(context.Background(), events.Query{Action: "core.module.run", Subject: "slow", Limit: 5})
	if len(list) != 1 {
		t.Fatalf("%d run events, want 1", len(list))
	}
	return list[0]
}

func TestBusRunOutlivesItsCaller(t *testing.T) {
	r, bus := busFixture(t, 10*time.Second)
	hangUp(t, r, bus, "1")
	bus.Close() // the calling module is gone too
	r.Wait()
	if _, err := os.Stat(filepath.Join(r.DataDir, "slow", "ended")); err != nil {
		t.Fatal("the run was cut in half")
	}
	if e := slowRun(t, r); e.Payload["status"] != StatusOK || e.Payload["events"] != float64(1) || e.Payload["origin"] != "web" {
		t.Fatalf("run event: %+v", e)
	}
	if n := countEvents(r, events.Query{Action: "slow.end"}); n != 1 {
		t.Fatalf("%d events of the module, want 1", n)
	}
}

func TestDetachedRunEndsAtItsTimeout(t *testing.T) {
	r, bus := busFixture(t, time.Second)
	defer bus.Close()
	hangUp(t, r, bus, "30")
	start := time.Now()
	r.Wait()
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("ended after %s", took)
	}
	if e := slowRun(t, r); e.Payload["status"] != StatusTimeout {
		t.Fatalf("run event: %+v", e)
	}
}

func TestHaltStopsAndLogsDetachedRuns(t *testing.T) {
	r, bus := busFixture(t, time.Minute)
	defer bus.Close()
	hangUp(t, r, bus, "50")
	start := time.Now()
	r.Halt()
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("halted after %s", took)
	}
	e := slowRun(t, r)
	if why, _ := e.Payload["error"].(string); e.Payload["status"] != StatusFailed || !strings.Contains(why, "the core is stopping") {
		t.Fatalf("run event: %+v", e)
	}
	if code, _ := busDo(t, busClient(bus.Path), "POST", "/modules/slow/run", "{}"); code == 200 {
		t.Fatal("a halted runner took a new run")
	}
}

// A caller that is gone before the write lands still gets it written.
func TestBusWritesForAGoneCaller(t *testing.T) {
	r, bus := busFixture(t, 5*time.Second)
	defer bus.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for path, body := range map[string]string{"/events": `{"action":"caller.note"}`, "/modules/slow/stop": ""} {
		req, _ := http.NewRequestWithContext(ctx, "POST", "http://bus"+path, strings.NewReader(body))
		bus.srv.Handler.ServeHTTP(discard{http.Header{}}, req)
	}
	for _, action := range []string{"caller.note", "core.module.stop"} {
		if n := countEvents(r, events.Query{Action: action}); n != 1 {
			t.Errorf("%s: %d events, want 1", action, n)
		}
	}
}

type discard struct{ h http.Header }

func (d discard) Header() http.Header         { return d.h }
func (d discard) Write(p []byte) (int, error) { return len(p), nil }
func (d discard) WriteHeader(int)             {}
