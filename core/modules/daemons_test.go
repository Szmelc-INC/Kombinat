package modules

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Szmelc-INC/Kombinat/core/events"
)

// daemonModule writes a shell module with extra manifest keys and a worker script.
func daemonModule(t *testing.T, root, name, extra, cli, workerScript string) {
	t.Helper()
	shellModule(t, root, name, cli)
	man := strings.ReplaceAll(strings.ReplaceAll(manifestTmpl, "NAME", name), "DEPENDS", "[]")
	if workerScript != "" {
		man = strings.Replace(man, `"worker": false`, `"worker": true`, 1)
		write(t, root, "modules/"+name+"/src/worker.sh", workerScript)
	}
	write(t, root, "modules/"+name+"/module.json", strings.Replace(man, `"locales": ["en", "pl"]`, `"locales": ["en", "pl"], `+extra, 1))
}

func waitFor(t *testing.T, what string, d time.Duration, ok func() bool) {
	t.Helper()
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		if ok() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func countEvents(r *Runner, q events.Query) int {
	q.Limit = 100
	list, _ := r.Manager.Log.List(context.Background(), q)
	return len(list)
}

func TestScheduleFiresAsCoreSchedule(t *testing.T) {
	root := t.TempDir()
	daemonModule(t, root, "tidy", `"grants": ["schedule"], "schedule": [{"entrypoint": "cli", "args": ["sweep"], "every_seconds": 60}]`,
		`printf '%s %s\n' "$1" "$KOMBINAT_ACTOR"`, "")
	write(t, root, "config/core.toml", "[modules]\ngrants = [\"tidy:schedule\"]\n")
	r := runFixture(t, root, "tidy", 5*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	d := &Daemons{Runner: r, LogDir: t.TempDir(), Tick: 50 * time.Millisecond}
	done := make(chan struct{})
	go func() { d.Run(ctx); close(done) }()
	q := events.Query{Action: "core.module.run", Subject: "tidy", Actor: "core:schedule"}
	waitFor(t, "the first scheduled run", 3*time.Second, func() bool { return countEvents(r, q) == 1 })
	time.Sleep(300 * time.Millisecond)
	if n := countEvents(r, q); n != 1 {
		t.Fatalf("a 60 s schedule fired %d times in a moment", n)
	}
	list, _ := r.Manager.Log.List(context.Background(), events.Query{Action: "core.module.run", Limit: 1})
	if list[0].Payload["stdout"] != "sweep core:schedule\n" {
		t.Fatalf("scheduled run: %+v", list[0].Payload)
	}
	cancel()
	<-done
}

func TestScheduleNeedsTheGrant(t *testing.T) {
	root := t.TempDir()
	daemonModule(t, root, "tidy", `"grants": ["schedule"], "schedule": [{"entrypoint": "cli", "args": [], "every_seconds": 60}]`, "true\n", "")
	r := runFixture(t, root, "tidy", 5*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	d := &Daemons{Runner: r, LogDir: t.TempDir(), Tick: 50 * time.Millisecond}
	done := make(chan struct{})
	go func() { d.Run(ctx); close(done) }()
	time.Sleep(400 * time.Millisecond)
	cancel()
	<-done
	if n := countEvents(r, events.Query{Action: "core.module.run"}); n != 0 {
		t.Fatalf("ungranted schedule ran %d times", n)
	}
}

func TestWorkerSupervision(t *testing.T) {
	root := t.TempDir()
	daemonModule(t, root, "pulse", `"grants": ["worker"]`, "true\n",
		"echo \"up as $KOMBINAT_ACTOR\"\ntrap 'echo bye; exit 0' TERM\nwhile :; do sleep 0.1; done\n")
	write(t, root, "config/core.toml", "[modules]\ngrants = [\"pulse:worker\"]\n")
	r := runFixture(t, root, "pulse", 5*time.Second)
	logs := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	d := &Daemons{Runner: r, LogDir: logs, Tick: 50 * time.Millisecond, StopGrace: 2 * time.Second}
	done := make(chan struct{})
	go func() { d.Run(ctx); close(done) }()
	waitFor(t, "worker start", 3*time.Second, func() bool {
		return countEvents(r, events.Query{Action: "core.module.worker.start", Subject: "pulse"}) == 1
	})
	waitFor(t, "worker output", 3*time.Second, func() bool {
		b, _ := os.ReadFile(filepath.Join(logs, "pulse.log"))
		return strings.Contains(string(b), "up as module:pulse")
	})
	if st := d.Workers()["pulse"]; st["state"] != "running" {
		t.Fatalf("workers: %+v", d.Workers())
	}
	if _, err := r.Manager.Stop(context.Background(), "pulse", "test"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "worker stop", 4*time.Second, func() bool {
		return countEvents(r, events.Query{Action: "core.module.worker.stop", Subject: "pulse"}) == 1
	})
	b, _ := os.ReadFile(filepath.Join(logs, "pulse.log"))
	if !strings.Contains(string(b), "bye") {
		t.Fatalf("worker must get SIGTERM first: %q", b)
	}
	if n := countEvents(r, events.Query{Action: "core.module.worker.exit"}); n != 0 {
		t.Fatalf("a stop is not a crash: %d exit events", n)
	}
	cancel()
	<-done
}

func TestWorkerRestartsWithBackoff(t *testing.T) {
	root := t.TempDir()
	daemonModule(t, root, "flaky", `"grants": ["worker"]`, "true\n", "echo crash; exit 3\n")
	write(t, root, "config/core.toml", "[modules]\ngrants = [\"flaky:worker\"]\n")
	r := runFixture(t, root, "flaky", 5*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	d := &Daemons{Runner: r, LogDir: t.TempDir(), Tick: 50 * time.Millisecond}
	done := make(chan struct{})
	go func() { d.Run(ctx); close(done) }()
	waitFor(t, "two starts", 4*time.Second, func() bool {
		return countEvents(r, events.Query{Action: "core.module.worker.start", Subject: "flaky"}) >= 2
	})
	list, _ := r.Manager.Log.List(context.Background(), events.Query{Action: "core.module.worker.exit", Limit: 5})
	if len(list) == 0 || list[0].Payload["exit_code"] != float64(3) || list[0].Payload["restart_in_s"] != float64(1) {
		t.Fatalf("exit events: %+v", list)
	}
	if len(list) > 1 && list[1].Payload["restart_in_s"] != float64(2) {
		t.Fatalf("backoff must double: %+v", list[1].Payload)
	}
	cancel()
	<-done
}

func TestBackoff(t *testing.T) {
	for fails, want := range map[int]time.Duration{1: time.Second, 2: 2 * time.Second, 4: 8 * time.Second, 20: 5 * time.Minute} {
		if got := backoff(fails); got != want {
			t.Errorf("backoff(%d) = %s, want %s", fails, got, want)
		}
	}
}

func TestWorkerAndScheduleManifestChecks(t *testing.T) {
	root := t.TempDir()
	daemonModule(t, root, "w", `"grants": []`, "true\n", "true\n")
	daemonModule(t, root, "s", `"grants": ["schedule"], "schedule": [{"entrypoint": "api", "args": [], "every_seconds": 5}]`, "true\n", "")
	mods := discover(t, root)
	if p := strings.Join(byName(mods, "w").Problems, ";"); !strings.Contains(p, `needs "worker" in grants`) {
		t.Errorf("w: %s", p)
	}
	p := strings.Join(byName(mods, "s").Problems, ";")
	if !strings.Contains(p, "must be a declared") || !strings.Contains(p, "at least 60") {
		t.Errorf("s: %s", p)
	}
}
