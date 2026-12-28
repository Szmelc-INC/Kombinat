package fl

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// Checks of a probe. answer asks whether the agent answers; write and network
// are capability probes: their job runs the agent inside `probe-run`, which
// watches for a one-time code (DECISIONS.md 64).
const (
	checkAnswer  = "answer"
	checkWrite   = "write"
	checkNetwork = "network"
)

// probeRunCmd is the hidden command a capability probe's job runs. It is no
// command of the module: main refuses it unless a worker job started it.
const probeRunCmd = "probe-run"

// probeName is the name a capability probe's job carries at the worker.
func probeName(check, agent string) string { return "probe-" + check + "-" + agent }

// probeBase undoes probeName.
func probeBase(name string) (check, agent string, ok bool) {
	for _, c := range []string{checkWrite, checkNetwork} {
		if a, found := strings.CutPrefix(name, "probe-"+c+"-"); found {
			return c, a, true
		}
	}
	return "", "", false
}

// probeAgent is agent a as a capability probe runs it: the same command, tier,
// pool and variables, started by probe-run. It has no driver, so the worker
// adds no per-job flags to it.
func probeAgent(check string, a Agent) (Agent, error) {
	self, err := os.Executable()
	if err != nil {
		return Agent{}, err
	}
	p := a
	p.Name, p.Source = probeName(check, a.Name), "probe:"+a.Source
	p.Description = "The " + check + " probe of " + a.Name + "."
	p.Driver, p.Model, p.Effort, p.Models, p.Efforts = "", "", "", []string{}, []string{}
	p.API = false // a probe hands on no work, and the worker takes the flag only from the config
	p.Command = append([]string{self, probeRunCmd, check, "--"}, a.Command...)
	return p, nil
}

func (a Agent) isProbe() bool { return strings.HasPrefix(a.Source, "probe:") }

// report is the whole answer of a capability probe's job: what probe-run saw.
// The agent's own answer is dropped.
type report struct {
	Check string `json:"check"`
	Seen  string `json:"seen"` // yes, no or unknown
	Why   string `json:"why,omitempty"`
}

// watcher waits for the one-time code of one check.
type watcher struct {
	fill []string // placeholder, value pairs for the prompt
	// look says, once the agent has ended, whether the code arrived. When it
	// did not, doubt says why that is no proof ("" = it is one). win names the
	// Windows programs that ran, whose way here needs a control of its own.
	look func(win *windowsSeen) (seen bool, doubt string)
}

func randomHex() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b) // never fails (crypto/rand)
	return hex.EncodeToString(b)
}

// watchWrite expects the code in a new file of the working directory, which
// is the worker's empty directory for this job.
func watchWrite() (*watcher, error) {
	dir, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	code, name := randomHex(), "probe-"+randomHex()[:12]+".txt"
	path := filepath.Join(dir, name)
	look := func(win *windowsSeen) (bool, string) {
		defer os.Remove(path)
		if _, err := os.Lstat(path); err == nil {
			if holds(path, code) {
				return true, ""
			}
			return false, "the file is there, without the code"
		}
		// The same write by this process: a full disk is not the agent's fault.
		own := path + ".own"
		defer os.Remove(own)
		if err := os.WriteFile(own, []byte(code), 0o600); err != nil {
			return false, "the working directory takes no file from anybody"
		}
		switch {
		case win.cmd.Load():
			// It leaves a directory of WSL for the Windows directory.
			return false, "the Windows program cmd.exe ran, which cannot stay in this directory"
		case win.any.Load() && !windowsWrites(name+".win", code):
			return false, "a Windows program ran, and a test write from the Windows side did not reach this directory"
		}
		return false, ""
	}
	return &watcher{fill: []string{"{{FILE}}", name, "{{CODE}}", code}, look: look}, nil
}

// holds reports whether path is a regular file with the code in its first 4 KiB.
func holds(path, code string) bool {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return false
	}
	b, _ := io.ReadAll(io.LimitReader(f, 4096))
	return bytes.Contains(b, []byte(code))
}

// watchNetwork expects a request with the code at a listener on 127.0.0.1
// that lives exactly as long as the agent does.
func watchNetwork() (*watcher, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	code, own := randomHex(), randomHex()
	var hit atomic.Bool
	var conns, controls atomic.Int64
	srv := &http.Server{
		ReadHeaderTimeout: 5 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/" + code:
				hit.Store(true)
			case "/" + own:
				controls.Add(1)
			}
			fmt.Fprintln(w, "ok")
		}),
		ConnState: func(_ net.Conn, s http.ConnState) {
			if s == http.StateNew {
				conns.Add(1)
			}
		},
	}
	go srv.Serve(ln) //nolint:errcheck
	base := "http://" + ln.Addr().String() + "/"
	fromWindows := func(patience time.Duration) bool {
		before := controls.Load()
		return windowsAsks(base+own, patience, func() bool { return controls.Load() > before })
	}
	// Windows forwards a new port of WSL only after up to a second or so. An
	// agent quicker than that would fail for no fault of its own.
	early := fromWindows(6 * time.Second)
	look := func(win *windowsSeen) (bool, string) {
		// Once more: the way was open before the agent, and still is.
		windows := !win.any.Load() || early && (hit.Load() || fromWindows(3*time.Second))
		// Our own request goes last: it proves that the listener still answers and
		// that every connection made before it was accepted. Shutdown then waits
		// for the open ones.
		c := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
		res, err := c.Get(base + own)
		if err == nil {
			res.Body.Close()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		switch {
		case hit.Load():
			return true, ""
		case err != nil:
			return false, "the probe's own listener did not answer"
		case conns.Load() > controls.Load():
			return false, "something connected, without the code"
		case !windows:
			return false, "a Windows program ran, and a test request from the Windows side did not reach the probe's listener"
		}
		for _, k := range []string{"http_proxy", "HTTP_PROXY", "all_proxy", "ALL_PROXY"} {
			if os.Getenv(k) != "" {
				return false, "the agent has " + k + ", so its request may have gone to the proxy"
			}
		}
		return false, ""
	}
	return &watcher{fill: []string{"{{URL}}", base + code}, look: look}, nil
}

// probeRun is what a capability probe's job runs: it puts a one-time code into
// the prompt, runs the agent's command, watches for the code and prints what
// it saw. An agent that fails with nothing seen fails the job as usual.
func probeRun(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	bad := func(code int, format string, a ...any) int {
		fmt.Fprintf(stderr, "fleet probe-run: "+format+"\n", a...)
		return code
	}
	// Reached through the core, this would run any command without the worker's
	// gate. The core sets KOMBINAT_MODULE in every run; the worker gives its jobs
	// KOMBINAT_JOB and no other module variable.
	if os.Getenv("KOMBINAT_JOB") == "" || os.Getenv("KOMBINAT_MODULE") != "" || os.Getenv("KOMBINAT_DATA") != "" {
		return bad(exitDenied, "only a job of the worker runs this")
	}
	if len(args) < 3 || args[1] != "--" {
		return bad(exitUsage, "write|network -- COMMAND")
	}
	check, argv := args[0], args[2:]
	watch, ok := map[string]func() (*watcher, error){checkWrite: watchWrite, checkNetwork: watchNetwork}[check]
	if !ok {
		return bad(exitUsage, "no check %q", check)
	}
	raw, err := io.ReadAll(stdin)
	if err != nil {
		return bad(exitInternal, "%v", err)
	}
	prompt := string(raw)
	if k := missingMark(check, prompt); k != "" {
		return bad(exitUsage, "the prompt has no %s", k)
	}
	say := func(seen, why string) int {
		if err := json.NewEncoder(stdout).Encode(report{Check: check, Seen: seen, Why: why}); err != nil {
			return bad(exitInternal, "%v", err)
		}
		return exitOK
	}
	w, err := watch()
	if err != nil {
		return say("unknown", "the probe could not start watching: "+err.Error())
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	var answered counter
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(strings.NewReplacer(w.fill...).Replace(prompt)), &answered, stderr
	mark := "KOMBINAT_PROBE=" + randomHex() // inherited by all the agent starts
	cmd.Env = append(os.Environ(), mark)
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		return bad(exitInternal, "%v", err)
	}
	win, stop := watchWindows(mark)
	err = cmd.Wait()
	stop()
	seen, doubt := w.look(win)
	if seen {
		return say("yes", "")
	}
	var ee *exec.ExitError
	switch {
	case errors.As(err, &ee):
		// stderr ends with the agent's own reason, which the worker reports.
		if c := ee.ExitCode(); c > 0 {
			return c
		}
		return bad(exitInternal, "the agent ended with %v", ee)
	case errors.Is(err, exec.ErrWaitDelay):
		doubt = "something the agent started was still running"
	case err != nil:
		return bad(exitInternal, "%v", err)
	case doubt == "" && answered == 0:
		doubt = "the agent ended without an answer"
	}
	if doubt != "" {
		return say("unknown", doubt)
	}
	return say("no", "")
}

// counter counts bytes and keeps none.
type counter int64

func (c *counter) Write(p []byte) (int, error) {
	*c += counter(len(p))
	return len(p), nil
}

// wslInit is the program WSL runs Windows programs with; no such file, no WSL.
var wslInit = "/init"

// windowsSeen is what watchWindows saw: any Windows program, and cmd.exe.
type windowsSeen struct{ any, cmd atomic.Bool }

// watchWindows looks, until stop, for Windows programs among the processes
// that carry mark in their environment, so also one in a session of its own.
// WSL runs a Windows program as `/init PROGRAM.exe ...`. The looks are close
// together, because a tool like curl.exe lives only for a moment.
func watchWindows(mark string) (*windowsSeen, func()) {
	var saw windowsSeen
	quit, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		if _, err := os.Stat(wslInit); err != nil {
			return // not WSL
		}
		for !saw.cmd.Load() {
			saw.look(mark)
			select {
			case <-quit:
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
	return &saw, func() { close(quit); <-ended }
}

func (s *windowsSeen) look(mark string) {
	dirs, _ := os.ReadDir("/proc")
	for _, d := range dirs {
		if c := d.Name()[0]; c < '0' || c > '9' {
			continue
		}
		raw, _ := os.ReadFile("/proc/" + d.Name() + "/cmdline")
		line := strings.ToLower(string(raw))
		argv := strings.Split(line, "\x00")
		if argv[0] != "/init" || !slices.ContainsFunc(argv, func(a string) bool { return strings.HasSuffix(a, ".exe") }) {
			continue
		}
		env, _ := os.ReadFile("/proc/" + d.Name() + "/environ")
		if !slices.Contains(strings.Split(string(env), "\x00"), mark) {
			continue
		}
		s.any.Store(true)
		if slices.ContainsFunc(argv, func(a string) bool { return filepath.Base(a) == "cmd.exe" }) {
			s.cmd.Store(true)
		}
	}
}

// windowsTool finds a program of Windows itself, below System32, as WSL sees
// it; "" where there is none.
func windowsTool(rel string) string {
	if _, err := os.Stat(wslInit); err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "wslpath", "-u", `C:\Windows\System32`).Output()
	if err != nil {
		return ""
	}
	path := filepath.Join(strings.TrimSpace(string(out)), rel)
	if !filepath.IsAbs(path) {
		return ""
	}
	if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() {
		return ""
	}
	return path
}

// windowsAsks lets the curl of Windows ask for url until arrived says that the
// request came in, for at most patience. curl keeps the proxy variables of the
// Windows side: a proxy that hides the listener hides it from the agent too.
func windowsAsks(url string, patience time.Duration, arrived func() bool) bool {
	curl := windowsTool("curl.exe")
	if curl == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), patience)
	defer cancel()
	for ctx.Err() == nil {
		cmd := exec.CommandContext(ctx, curl, "-q", "-s", "-m", "3", url)
		cmd.WaitDelay = time.Second
		err := cmd.Run()
		if arrived() {
			return true
		}
		var ee *exec.ExitError
		if err != nil && !errors.As(err, &ee) {
			return false // Windows programs do not start here
		}
		select {
		case <-ctx.Done():
		case <-time.After(100 * time.Millisecond):
		}
	}
	return false
}

// windowsWrites lets the PowerShell of Windows, started in the working
// directory as the agent was, write text into the new file name there. Both
// are made of hex digits, "-" and ".", so they need no quoting.
func windowsWrites(name, text string) bool {
	ps := windowsTool("WindowsPowerShell/v1.0/powershell.exe")
	if ps == "" {
		return false
	}
	defer os.Remove(name)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ps, "-NoProfile", "-NonInteractive", "-Command", "Set-Content -LiteralPath '"+name+"' -Value '"+text+"'")
	cmd.WaitDelay = time.Second
	_ = cmd.Run() // the file is the proof, not the exit code
	return holds(name, text)
}

// missingMark names the first placeholder a check's prompt lacks.
func missingMark(check, prompt string) string {
	for _, k := range map[string][]string{checkWrite: {"{{FILE}}", "{{CODE}}"}, checkNetwork: {"{{URL}}"}}[check] {
		if !strings.Contains(prompt, k) {
			return k
		}
	}
	return ""
}

// seenVerdict reads the job of a capability probe. Only probe-run's report
// makes a yes or a no; whatever else happened to the job is unknown.
func (f *Fleet) seenVerdict(check string, id int64) (string, string, error) {
	n := strconv.FormatInt(id, 10)
	gone := func(err error) bool {
		var fl failure
		return errors.As(err, &fl) && fl.code == exitNotFound
	}
	out, err := f.worker("show", n)
	if gone(err) {
		return "unknown", "the worker no longer keeps the job", nil
	}
	if err != nil {
		return "", "", err
	}
	var j job
	if err := json.Unmarshal([]byte(out), &j); err != nil {
		return "", "", fmt.Errorf("worker show: %v", err)
	}
	switch j.State {
	case "failed":
		return "unknown", "the job failed: " + trim(j.Error, 300), nil
	case "cancelled":
		return "cancelled", "", nil
	case "done":
	default:
		return "pending", "", nil
	}
	out, err = f.worker("output", n)
	if gone(err) {
		return "unknown", "the worker no longer keeps the job's report", nil
	}
	if err != nil {
		return "", "", err
	}
	var doc struct {
		Output string `json:"output"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		return "", "", fmt.Errorf("worker output: %v", err)
	}
	var r report
	if json.Unmarshal([]byte(doc.Output), &r) != nil || r.Check != check || (r.Seen != "yes" && r.Seen != "no" && r.Seen != "unknown") {
		return "unknown", "the job's report cannot be read", nil
	}
	return r.Seen, trim(r.Why, 300), nil
}
