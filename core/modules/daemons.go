package modules

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Szmelc-INC/Kombinat/core/events"
)

// Daemons runs what a serving core keeps going by itself (DECISIONS.md 36):
// the schedules of modules granted "schedule" and the worker entrypoints of
// modules granted "worker". It looks at the modules and their states once a
// tick, so lifecycle calls from the CLI (another process) apply too.
type Daemons struct {
	Runner *Runner
	// LogDir holds one output file per worker (LogDir/NAME.log).
	LogDir string
	// Tick is how often the loop looks (default 1 s).
	Tick time.Duration
	// Refresh, when set, discovers modules again before a look.
	Refresh func(context.Context)
	// StopGrace is how long a worker may take to exit after SIGTERM (default 5 s).
	StopGrace time.Duration

	mu      sync.Mutex
	workers map[string]*worker
	due     map[string]time.Time // schedule key → next fire
	busy    map[string]bool      // schedule key → a run is in flight
	wg      sync.WaitGroup
}

// Worker restarts back off from 1 s, doubling to 5 min; a worker that ran
// for a minute starts over at 1 s. Output files rotate at 1 MiB.
const (
	workerBackoffMin = time.Second
	workerBackoffMax = 5 * time.Minute
	workerHealthy    = time.Minute
	workerLogMax     = 1 << 20
	// WorkerEventsPerMinute caps the events a worker writes through its bus.
	WorkerEventsPerMinute = 600
	scheduleActor         = "core:schedule"
	supervisorActor       = "core:supervisor"
)

type worker struct {
	name    string
	dir     string // the module directory it started from
	version string // and its version: a new one restarts the worker
	cmd     *exec.Cmd
	kill    context.CancelFunc // SIGKILLs the whole group
	bus     *Bus
	started time.Time
	done    chan struct{}
	// fails counts quick exits in a row; next is the earliest restart.
	fails int
	next  time.Time
	gone  bool // exited, waiting for its restart
}

// Run loops until ctx ends, then stops every worker and waits for runs.
func (d *Daemons) Run(ctx context.Context) {
	tick := d.Tick
	if tick <= 0 {
		tick = time.Second
	}
	d.mu.Lock()
	d.workers, d.due, d.busy = map[string]*worker{}, map[string]time.Time{}, map[string]bool{}
	d.mu.Unlock()
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		d.look(ctx)
		select {
		case <-ctx.Done():
			d.stopAll()
			d.wg.Wait()
			return
		case <-t.C:
		}
	}
}

func (d *Daemons) look(ctx context.Context) {
	if d.Refresh != nil {
		d.Refresh(ctx)
	}
	mg := d.Runner.Manager
	states, err := mg.States(ctx)
	if err != nil {
		return
	}
	now := time.Now()
	wantWorker := map[string]*Module{}
	wantDue := map[string]bool{}
	for _, m := range mg.List() {
		if states[m.Name].Status(m.Valid()) != "running" {
			continue
		}
		if _, ok := m.Entrypoints["worker"]; ok && m.Has("worker") {
			wantWorker[m.Name] = m
		}
		if !m.Has("schedule") {
			continue
		}
		for i, s := range m.Manifest.Schedule {
			key := fmt.Sprintf("%s\x00%d\x00%s\x00%d\x00%s", m.Name, i, s.Entrypoint, s.EverySeconds, strings.Join(s.Args, "\x00"))
			wantDue[key] = true
			d.schedule(ctx, m.Name, key, s, now)
		}
	}
	d.mu.Lock()
	for key := range d.due {
		if !wantDue[key] {
			delete(d.due, key)
		}
	}
	var stop []*worker
	for name, w := range d.workers {
		if m := wantWorker[name]; m == nil || m.Dir != w.dir || m.Manifest.Version != w.version {
			stop = append(stop, w)
			delete(d.workers, name)
		}
	}
	d.mu.Unlock()
	for _, w := range stop {
		d.stop(w, "module stopped, disabled, removed or changed")
	}
	for name, m := range wantWorker {
		d.mu.Lock()
		w := d.workers[name]
		start := w == nil || (w.gone && !now.Before(w.next))
		d.mu.Unlock()
		if start {
			d.start(ctx, m, w)
		}
	}
}

// schedule fires one schedule entry when it is due and not still running;
// an entry is first due when it is first seen.
func (d *Daemons) schedule(ctx context.Context, name, key string, s ScheduledRun, now time.Time) {
	d.mu.Lock()
	next, seen := d.due[key]
	if !seen {
		next = now
	}
	if now.Before(next) || d.busy[key] {
		d.due[key] = next
		d.mu.Unlock()
		return
	}
	d.due[key] = now.Add(time.Duration(s.EverySeconds) * time.Second)
	d.busy[key] = true
	d.mu.Unlock()
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		defer func() {
			d.mu.Lock()
			delete(d.busy, key)
			d.mu.Unlock()
		}()
		_, _ = d.Runner.Run(context.WithoutCancel(ctx), name, RunRequest{Entrypoint: s.Entrypoint, Args: s.Args}, scheduleActor)
	}()
}

// start launches (or restarts) the worker of m.
func (d *Daemons) start(ctx context.Context, m *Module, prev *worker) {
	ep := m.Entrypoints["worker"]
	w := &worker{name: m.Name, dir: m.Dir, version: m.Manifest.Version, done: make(chan struct{})}
	if prev != nil {
		d.mu.Lock()
		w.fails = prev.fails
		d.mu.Unlock()
	}
	fail := func(why string) {
		w.fails++
		wait := backoff(w.fails)
		w.gone, w.next = true, time.Now().Add(wait)
		close(w.done)
		d.mu.Lock()
		d.workers[m.Name] = w
		d.mu.Unlock()
		d.event(ctx, "core.module.worker.exit", m.Name, fmt.Sprintf("%s worker did not start: %s", m.Name, why),
			map[string]any{"status": StatusRuntimeMissing, "error": why, "restart_in_s": int(wait.Seconds())})
	}
	argv, err := d.Runner.command(ctx, m, ep)
	if err != nil {
		fail(err.Error())
		return
	}
	data := filepath.Join(d.Runner.DataDir, m.Name)
	if err := os.MkdirAll(data, 0o700); err != nil {
		fail(err.Error())
		return
	}
	out, err := openWorkerLog(filepath.Join(d.LogDir, m.Name+".log"))
	if err != nil {
		fail(err.Error())
		return
	}
	actor := "module:" + m.Name
	bus, err := d.Runner.OpenBus(context.WithoutCancel(ctx), m, actor, WorkerEventsPerMinute, time.Minute)
	if err != nil {
		out.Close()
		fail(err.Error())
		return
	}
	wctx, kill := context.WithCancel(context.WithoutCancel(ctx))
	cmd := exec.CommandContext(wctx, argv[0], argv[1:]...)
	cmd.Dir = m.Dir
	cmd.Env = append(d.Runner.env(m), "KOMBINAT_ACTOR="+actor, "KOMBINAT_DATA="+data, "KOMBINAT_BUS="+bus.Path)
	cmd.Stdout, cmd.Stderr = out, out
	isolate(cmd)
	if err := cmd.Start(); err != nil {
		kill()
		bus.Close()
		out.Close()
		fail(err.Error())
		return
	}
	w.cmd, w.kill, w.bus, w.started = cmd, kill, bus, time.Now()
	d.mu.Lock()
	d.workers[m.Name] = w
	d.mu.Unlock()
	d.event(ctx, "core.module.worker.start", m.Name, fmt.Sprintf("%s worker started (pid %d)", m.Name, cmd.Process.Pid),
		map[string]any{"pid": cmd.Process.Pid, "lang": ep.Lang, "restarts": w.fails})
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		err := cmd.Wait()
		kill()
		bus.Close()
		out.Close()
		up := time.Since(w.started)
		d.mu.Lock()
		stopped := d.workers[m.Name] != w // stop() removed it on purpose
		if !stopped {
			if up >= workerHealthy {
				w.fails = 0
			}
			w.fails++
			w.gone, w.next = true, time.Now().Add(backoff(w.fails))
		}
		wait := backoff(w.fails)
		d.mu.Unlock()
		close(w.done)
		if stopped {
			return
		}
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		}
		d.event(ctx, "core.module.worker.exit", m.Name, fmt.Sprintf("%s worker exited (code %d) after %s; restart in %s", m.Name, code, up.Round(time.Millisecond), wait),
			map[string]any{"exit_code": code, "uptime_ms": up.Milliseconds(), "restart_in_s": int(wait.Seconds())})
	}()
}

// stop ends a worker: SIGTERM to its group, SIGKILL after the grace.
func (d *Daemons) stop(w *worker, why string) {
	if w.cmd == nil || w.gone {
		return
	}
	terminate(w.cmd)
	grace := d.StopGrace
	if grace <= 0 {
		grace = 5 * time.Second
	}
	select {
	case <-w.done:
	case <-time.After(grace):
		w.kill()
		<-w.done
	}
	d.event(context.Background(), "core.module.worker.stop", w.name, fmt.Sprintf("%s worker stopped: %s", w.name, why),
		map[string]any{"uptime_ms": time.Since(w.started).Milliseconds(), "reason": why})
}

func (d *Daemons) stopAll() {
	d.mu.Lock()
	list := make([]*worker, 0, len(d.workers))
	for name, w := range d.workers {
		list = append(list, w)
		delete(d.workers, name)
	}
	d.mu.Unlock()
	for _, w := range list {
		d.stop(w, "core stopping")
	}
}

// Workers describes the supervised workers, for status views.
func (d *Daemons) Workers() map[string]map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := map[string]map[string]any{}
	for name, w := range d.workers {
		st := map[string]any{"restarts": w.fails}
		if w.gone {
			st["state"], st["restart_at"] = "waiting", w.next.UTC()
		} else if w.cmd != nil {
			st["state"], st["pid"], st["started"] = "running", w.cmd.Process.Pid, w.started.UTC()
		}
		out[name] = st
	}
	return out
}

func (d *Daemons) event(ctx context.Context, action, subject, summary string, payload map[string]any) {
	actor := supervisorActor
	_, _ = d.Runner.Manager.Log.Append(context.WithoutCancel(ctx), events.Event{Actor: actor, Action: action, Subject: subject, Summary: summary, Payload: payload})
}

func backoff(fails int) time.Duration {
	b := workerBackoffMin
	for i := 1; i < fails && b < workerBackoffMax; i++ {
		b *= 2
	}
	return min(b, workerBackoffMax)
}

// workerLog appends to a file and rotates it to NAME.log.1 at workerLogMax.
type workerLog struct {
	mu   sync.Mutex
	path string
	f    *os.File
	size int64
}

func openWorkerLog(path string) (*workerLog, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	info, _ := f.Stat()
	return &workerLog{path: path, f: f, size: info.Size()}, nil
}

func (l *workerLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return len(p), nil
	}
	if l.size+int64(len(p)) > workerLogMax {
		l.f.Close()
		_ = os.Rename(l.path, l.path+".1")
		f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			l.f = nil
			return len(p), nil
		}
		l.f, l.size = f, 0
	}
	n, err := l.f.Write(p)
	l.size += int64(n)
	return len(p), err
}

func (l *workerLog) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}
