package wk

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
)

const (
	exitOK       = 0
	exitInternal = 1
	exitUsage    = 2
	exitNotFound = 3
	exitConflict = 4
	exitConfig   = 5
	// exitUncovered: the approval of a whole run does not cover the job.
	exitUncovered = 6
)

type failure struct {
	code int
	msg  string
	why  string // one word for a page, where a page has a text for it
}

func (f failure) Error() string { return f.msg }

func fail(code int, format string, a ...any) error {
	return failure{code: code, msg: fmt.Sprintf(format, a...)}
}

func exitCode(err error) int {
	var f failure
	if errors.As(err, &f) {
		return f.code
	}
	var me *moduleError
	if errors.As(err, &me) {
		switch me.Code {
		case "not_found":
			return exitNotFound
		case "conflict":
			return exitConflict
		case "invalid":
			return exitUsage
		}
	}
	return exitInternal
}

const help = `worker — claims queued agent jobs and runs them within limits; answers are data, never run

  agents                                       the worker's own agents (used when the fleet cannot answer)
  enqueue AGENT (--prompt TEXT | --stdin | --task ID, or a text and --task ID) [--title TEXT] [--priority N]
          [--model M] [--effort E] [--dir PATH] [--tools SET] [--keep-session] [--continue JOB] [--resume SESSION]
          [--run-stamp APPROVAL --run RUN --step STEP]
                                               queue a job for an agent of the fleet registry; a gated
                                               tier asks approvals first; --model/--effort pick from the
                                               agent's allow-lists; --dir runs a full-access agent there
                                               (humans only, inside workdir.roots, always approved first);
                                               --tools gives the agent a configured set of MCP servers
                                               (humans only, always approved first); --keep-session saves
                                               the conversation so that --continue JOB can go on with it
                                               (same agent, directory and requester, or both of them in
                                               gate.human_actors); --resume SESSION goes on with a
                                               conversation no job started, in its --dir, only while it
                                               is open nowhere else; --run-stamp starts the job under
                                               the approval of a whole run or not at all
  runstamp ask --stdin                         one approval for all the jobs of a run, asked for by a
                                               module of gate.run_actors; the plan is JSON on stdin
  runstamp show APPROVAL | list [--run RUN]    what the approvals of runs cover, and what became of them
  runstamp end (APPROVAL | --run RUN) [--reason TEXT]
                                               take it back; its waiting jobs are cancelled
  list [--state STATE] [--limit N] [--no-talks]
                                               jobs, newest first; --no-talks leaves out the turns of
                                               conversations (requesters of page.talks)
  show ID                                      one job with its prompt
  output ID                                    the stored answer, as text
  tell ID (--text TEXT | --stdin)              write to the agent of a job that waits or runs: it gets the
                                               message with its prompt, or after the step it is at
                                               (messages.live); only for actors of messages.actors
  messages ID                                  what was written to a job: sent, read or unread
  cancel ID [--reason TEXT]                    drop a waiting job, or stop a running one
  retry ID                                     queue a finished job once more, checked and stamped anew
  registry                                     the agents a job may name and the directories it may run in
  status                                       live workers, counts and why queued jobs wait
  run --once                                   run what can start now, wait for it, then exit
  config                                       the merged config as JSON

  --json before the command prints JSON. The supervised loop (grant worker) runs under
  kombinat serve; --stdin reads the prompt through kombinat module run --stdin worker -- ...
  Exit codes: 0 ok, 1 internal, 2 usage, 3 not found, 4 conflict, 5 config, 6 the approval of
  the run does not cover the job.
`

type cli struct {
	w     *Worker
	out   io.Writer
	json  bool
	stdin io.Reader
}

func setup(stderr io.Writer) (*Worker, error) {
	cfg, err := LoadConfig(os.Getenv("KOMBINAT_CONFIG"))
	if err != nil {
		return nil, err
	}
	raw := os.Getenv("KOMBINAT_ACTOR")
	actor := raw
	if actor == "" {
		actor = "local"
	}
	return &Worker{Cfg: cfg, Store: Store{Dir: os.Getenv("KOMBINAT_DATA")}, Bus: NewBus(), Actor: actor, RawActor: raw,
		Name: workerName(),
		Logf: func(f string, a ...any) { fmt.Fprintf(stderr, "worker: "+f+"\n", a...) }}, nil
}

// workerName names this process: its PID and a random part. A PID comes back
// after a restart of the computer, and a worker with the name of a dead one
// would take that one's running jobs for its own and never sweep them.
func workerName() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b) // never fails: crypto/rand stops the program instead
	return fmt.Sprintf("w%d-%x", os.Getpid(), b)
}

// Main is the cli entrypoint.
func Main(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	c := &cli{out: stdout, stdin: stdin}
	if len(args) > 0 && args[0] == "--json" {
		c.json, args = true, args[1:]
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprint(stdout, help)
		return exitOK
	}
	w, err := setup(stderr)
	if err == nil {
		c.w = w
		err = c.dispatch(args[0], args[1:])
	}
	if err == nil {
		return exitOK
	}
	fmt.Fprintln(stderr, "worker:", err)
	return exitCode(err)
}

// Daemon is the worker entrypoint: the loop the core supervises.
func Daemon(stdout, stderr io.Writer) int {
	w, err := setup(stderr)
	if err == nil {
		_, err = w.Loop(false, stdout)
	}
	if err != nil {
		fmt.Fprintln(stderr, "worker:", err)
		return exitCode(err)
	}
	fmt.Fprintln(stdout, "worker: stopped")
	return exitOK
}

func (c *cli) print(v any, text func()) error {
	if c.json {
		b, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(c.out, string(b))
		return nil
	}
	text()
	return nil
}

func (c *cli) needData() error {
	if c.w.Store.Dir == "" {
		return fail(exitConfig, "KOMBINAT_DATA must name the module's data directory: run through kombinat")
	}
	return nil
}

func (c *cli) dispatch(cmd string, args []string) error {
	if cmd == "config" {
		return c.print(c.w.Cfg, func() {
			b, _ := json.Marshal(c.w.Cfg)
			fmt.Fprintln(c.out, string(b))
		})
	}
	if cmd == "agents" {
		return c.agents(args)
	}
	if err := c.needData(); err != nil {
		return err
	}
	switch cmd {
	case "enqueue":
		return c.enqueue(args)
	case "list":
		return c.list(args)
	case "show":
		return c.show(args)
	case "output":
		return c.output(args)
	case "cancel":
		return c.cancel(args)
	case "tell":
		return c.tell(args)
	case "messages":
		return c.messages(args)
	case "retry":
		return c.retry(args)
	case "registry":
		return c.registry(args)
	case "runstamp":
		return c.runstamp(args)
	case "status":
		return c.status(args)
	case "run":
		if len(args) != 1 || args[0] != "--once" {
			return fail(exitUsage, "run takes --once; the endless loop is the worker entrypoint under kombinat serve")
		}
		n, err := c.w.Loop(true, io.Discard)
		if err != nil {
			return err
		}
		return c.print(map[string]any{"ran": n}, func() { fmt.Fprintf(c.out, "ran %d job(s)\n", n) })
	}
	return fail(exitUsage, "unknown command %q (see help)", cmd)
}

// flags reads --name VALUE pairs and bare --switches; positional arguments are returned.
func flags(args []string, withValue, switches []string) (map[string]string, []string, error) {
	got, pos := map[string]string{}, []string{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case slices.Contains(withValue, a):
			if i+1 >= len(args) {
				return nil, nil, fail(exitUsage, "%s needs a value", a)
			}
			got[a], i = args[i+1], i+1
		case slices.Contains(switches, a):
			got[a] = "1"
		case strings.HasPrefix(a, "--"):
			return nil, nil, fail(exitUsage, "unknown flag %s", a)
		default:
			pos = append(pos, a)
		}
	}
	return got, pos, nil
}

func parseID(s string) (int64, error) {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 1 {
		return 0, fail(exitUsage, "%q is not a job id", s)
	}
	return n, nil
}

func oneID(cmd string, pos []string) (int64, error) {
	if len(pos) != 1 {
		return 0, fail(exitUsage, "%s needs one job id", cmd)
	}
	return parseID(pos[0])
}

func (c *cli) agents(args []string) error {
	if len(args) > 0 {
		return fail(exitUsage, "agents takes no arguments")
	}
	type row struct {
		Name    string   `json:"name"`
		Adapter string   `json:"adapter"`
		Tier    string   `json:"tier"`
		Gated   bool     `json:"gated"`
		Timeout int      `json:"timeout_seconds"`
		Command []string `json:"command"`
		Found   bool     `json:"found"`
	}
	rows := []row{}
	names := []string{}
	for _, a := range c.w.Cfg.Agents {
		names = append(names, a.Name)
	}
	sort.Strings(names)
	for _, n := range names {
		a, _ := c.w.Cfg.Agent(n)
		_, err := lookPath(a.Command[0])
		rows = append(rows, row{n, a.Adapter, a.Tier, c.w.Cfg.Gated(a.Tier), a.TimeoutSeconds, a.Command, err == nil})
	}
	return c.print(rows, func() {
		if len(rows) == 0 {
			fmt.Fprintln(c.out, "no agents configured (add [[agents]] to config/worker.local.toml)")
			return
		}
		tw := tabwriter.NewWriter(c.out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tADAPTER\tTIER\tTIMEOUT\tPROGRAM")
		for _, r := range rows {
			tier, prog := r.Tier, r.Command[0]
			if r.Gated {
				tier += " (approval)"
			}
			if !r.Found {
				prog += " (not found)"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%ds\t%s\n", r.Name, r.Adapter, tier, r.Timeout, prog)
		}
		tw.Flush()
	})
}

func (c *cli) enqueue(args []string) error {
	f, pos, err := flags(args, []string{"--prompt", "--task", "--title", "--priority", "--model", "--effort", "--dir", "--tools", "--continue", "--resume", "--run-stamp", "--run", "--step"}, []string{"--stdin", "--keep-session"})
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fail(exitUsage, "enqueue needs one agent name")
	}
	r := EnqueueRequest{Agent: pos[0], Prompt: f["--prompt"], Title: f["--title"], Model: f["--model"], Effort: f["--effort"], Dir: f["--dir"], Tools: f["--tools"], KeepSession: f["--keep-session"] != "", Resume: f["--resume"]}
	for _, k := range []string{"--model", "--effort", "--dir", "--tools", "--resume", "--run", "--step"} {
		if v, ok := f[k]; ok && v == "" {
			return fail(exitUsage, "%s needs a value", k)
		}
	}
	if s, ok := f["--run-stamp"]; ok != (f["--run"] != "") || ok != (f["--step"] != "") {
		return fail(exitUsage, "--run-stamp, --run and --step go together")
	} else if ok {
		if r.RunStamp, err = parseID(s); err != nil {
			return err
		}
		r.Run, r.Step = f["--run"], f["--step"]
	}
	sources := 0
	for _, k := range []string{"--prompt", "--stdin"} {
		if _, ok := f[k]; ok {
			sources++
		}
	}
	_, r.TaskText = f["--task"]
	r.TaskText = r.TaskText && sources == 0
	if sources > 1 || (sources == 0 && !r.TaskText) {
		return fail(exitUsage, "enqueue needs --prompt or --stdin, one of them, or --task alone")
	}
	if _, ok := f["--stdin"]; ok {
		b, err := io.ReadAll(io.LimitReader(c.stdin, int64(c.w.Cfg.Queue.PromptMaxBytes)+1))
		if err != nil {
			return err
		}
		r.Prompt = string(b)
	}
	if s, ok := f["--task"]; ok {
		if r.Task, err = parseID(s); err != nil {
			return err
		}
	}
	if s, ok := f["--continue"]; ok {
		if r.Continue, err = parseID(s); err != nil {
			return err
		}
	}
	if s, ok := f["--priority"]; ok {
		if r.Priority, err = strconv.Atoi(s); err != nil {
			return fail(exitUsage, "--priority must be an integer")
		}
	}
	j, err := c.w.Enqueue(r)
	if err != nil {
		return err
	}
	return c.queued(j)
}

func (c *cli) queued(j *Job) error {
	return c.print(j, func() {
		fmt.Fprintf(c.out, "job %d (%s, %s): %s\n", j.ID, j.Agent, j.State, j.Title)
		if j.State == StatePending {
			fmt.Fprintf(c.out, "waiting for approval %d: kombinat module run approvals -- approve %d\n", j.Approval, j.Approval)
		}
	})
}

func (c *cli) list(args []string) error {
	f, pos, err := flags(args, []string{"--state", "--limit"}, []string{"--no-talks"})
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return fail(exitUsage, "list takes only --state, --limit and --no-talks")
	}
	state, limit := f["--state"], 50
	if state != "" && !slices.Contains(States, state) {
		return fail(exitUsage, "--state must be one of %s", strings.Join(States, ", "))
	}
	if s, ok := f["--limit"]; ok {
		if limit, err = strconv.Atoi(s); err != nil || limit < 1 || limit > 10000 {
			return fail(exitUsage, "--limit must be 1-10000")
		}
	}
	d, err := c.w.Store.Read()
	if err != nil {
		return err
	}
	jobs := []*Job{}
	for i := len(d.Jobs) - 1; i >= 0 && len(jobs) < limit; i-- {
		if _, only := f["--no-talks"]; only && c.w.talk(d.Jobs[i]) {
			continue
		}
		if state == "" || d.Jobs[i].State == state {
			jobs = append(jobs, d.Jobs[i])
		}
	}
	return c.print(c.w.views(d, jobs), func() {
		if len(jobs) == 0 {
			fmt.Fprintln(c.out, "no jobs")
			return
		}
		tw := tabwriter.NewWriter(c.out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tSTATE\tAGENT\tTASK\tTITLE")
		for _, j := range jobs {
			task := "-"
			if j.Task != 0 {
				task = strconv.FormatInt(j.Task, 10)
			}
			fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\n", j.ID, j.State, j.Agent, task, cleanLine(j.Title, 60))
		}
		tw.Flush()
	})
}

func (c *cli) job(id int64) (*Job, error) {
	d, err := c.w.Store.Read()
	if err != nil {
		return nil, err
	}
	j := d.find(id)
	if j == nil {
		return nil, fail(exitNotFound, "no job %d", id)
	}
	return j, nil
}

func (c *cli) show(args []string) error {
	id, err := oneID("show", args)
	if err != nil {
		return err
	}
	d, err := c.w.Store.Read()
	if err != nil {
		return err
	}
	j := d.find(id)
	if j == nil {
		return fail(exitNotFound, "no job %d", id)
	}
	prompt, _ := os.ReadFile(c.w.Store.promptFile(id))
	doc := struct {
		jobView
		Prompt   string    `json:"prompt"`
		Messages []Message `json:"messages"`
	}{c.w.views(d, []*Job{j})[0], string(prompt), c.w.Store.messages(j)}
	return c.print(doc, func() {
		fmt.Fprintf(c.out, "job %d — %s\n", j.ID, j.Title)
		line := func(k, v string) {
			if v != "" {
				fmt.Fprintf(c.out, "  %-13s %s\n", k, v)
			}
		}
		line("state", j.State)
		line("agent", fmt.Sprintf("%s (adapter %s, tier %s)", j.Agent, j.Adapter, j.Tier))
		if len(j.Command) > 0 {
			cmd, _ := json.Marshal(j.Command)
			line("command", string(cmd))
			line("source", j.Source)
		}
		if j.Dir != "" {
			line("directory", j.Dir)
		}
		line("tools", j.Tools)
		if j.Continues != 0 {
			line("continues", fmt.Sprintf("job %d", j.Continues))
		}
		line("project", j.Project)
		line("session", j.Session)
		line("resumes", j.Resumes)
		if j.Task != 0 {
			line("task", strconv.FormatInt(j.Task, 10))
		}
		if j.Approval != 0 {
			line("approval", strconv.FormatInt(j.Approval, 10))
		}
		if j.Run != "" {
			line("covered by", fmt.Sprintf("approval %d of the whole run %s, as its step %s", j.CoveredBy, j.Run, j.Step))
		} else if j.CoveredBy != 0 {
			line("covered by", fmt.Sprintf("approval %d of this conversation", j.CoveredBy))
		}
		line("stamp until", j.StampUntil)
		line("requested by", j.RequestedBy)
		line("priority", strconv.Itoa(j.Priority))
		line("worker", j.Worker)
		line("created", j.Created)
		line("started", j.Started)
		line("finished", j.Finished)
		if j.ExitCode != nil {
			line("exit code", strconv.Itoa(*j.ExitCode))
		}
		if j.WallMS > 0 {
			line("took", (time.Duration(j.WallMS) * time.Millisecond).String())
		}
		if j.OutputSHA != "" {
			line("answer", fmt.Sprintf("%d bytes, sha256 %s (worker output %d)", j.OutputBytes, j.OutputSHA[:12], j.ID))
		}
		line("error", j.Error)
		line("limit until", j.LimitUntil)
		line("starts after", j.NotBefore)
		if j.CancelBy != "" {
			line("cancelling", "asked by "+j.CancelBy)
		}
		for _, n := range j.Notes {
			line("note", n)
		}
		if j.StderrTail != "" {
			fmt.Fprintf(c.out, "\n--- stderr (tail) ---\n%s\n", j.StderrTail)
		}
		fmt.Fprintf(c.out, "\n--- prompt ---\n%s\n", prompt)
		for _, m := range doc.Messages {
			fmt.Fprintf(c.out, "\n--- message %d, %s ---\n%s\n", m.ID, m.State, m.Text)
		}
	})
}

func (c *cli) output(args []string) error {
	id, err := oneID("output", args)
	if err != nil {
		return err
	}
	j, err := c.job(id)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(c.w.Store.outFile(id))
	if errors.Is(err, os.ErrNotExist) {
		return fail(exitNotFound, "job %d has no answer (%s)", id, j.State)
	}
	if err != nil {
		return err
	}
	return c.print(map[string]any{"job": id, "output": string(b), "truncated": j.Truncated}, func() {
		fmt.Fprintln(c.out, string(b))
	})
}

func (c *cli) cancel(args []string) error {
	f, pos, err := flags(args, []string{"--reason"}, nil)
	if err != nil {
		return err
	}
	id, err := oneID("cancel", pos)
	if err != nil {
		return err
	}
	j, now, err := c.w.Cancel(id, f["--reason"])
	if err != nil {
		return err
	}
	return c.print(j, func() {
		if now {
			fmt.Fprintf(c.out, "job %d cancelled\n", id)
		} else {
			fmt.Fprintf(c.out, "job %d: its worker %s stops it within a moment\n", id, j.Worker)
		}
	})
}

func (c *cli) status(args []string) error {
	if len(args) > 0 {
		return fail(exitUsage, "status takes no arguments")
	}
	d, err := c.w.Store.Read()
	if err != nil {
		return err
	}
	alive := c.w.Store.alive(time.Duration(c.w.Cfg.Run.AliveSeconds) * time.Second)
	workers := []string{}
	for n := range alive {
		workers = append(workers, n)
	}
	sort.Strings(workers)
	byState, talks := map[string]int{}, map[string]int{}
	for _, s := range States {
		byState[s], talks[s] = 0, 0
	}
	for _, j := range d.Jobs {
		byState[j.State]++
		if c.w.talk(j) {
			talks[j.State]++
		}
	}
	type wait struct {
		ID     int64  `json:"id"`
		Agent  string `json:"agent"`
		Code   string `json:"code"`
		Reason string `json:"reason"`
	}
	type run struct {
		ID    int64  `json:"id"`
		Agent string `json:"agent"`
	}
	waits, runs := []wait{}, []run{}
	cnt := countRunning(d)
	for _, j := range queuedOrder(d) {
		code, reason := c.w.waitReason(j, cnt)
		if code == "" {
			code, reason = "nobody", "can start: no live worker claimed it yet"
			if len(workers) > 0 {
				code, reason = "next", "can start: the next turn of a worker claims it"
			}
			cnt.total++
			cnt.agent[j.Agent]++
			cnt.adapter[j.Adapter]++
		}
		waits = append(waits, wait{j.ID, j.Agent, code, reason})
	}
	for _, j := range d.Jobs {
		if j.State == StatePending {
			waits = append(waits, wait{j.ID, j.Agent, "approval", fmt.Sprintf("waits for approval %d", j.Approval)})
		}
		if j.State == StateRunning {
			runs = append(runs, run{j.ID, j.Agent})
		}
	}
	doc := map[string]any{"workers": workers, "jobs": byState, "talks": talks, "running": runs, "waiting": waits, "work_dirs": c.w.workDirs()}
	return c.print(doc, func() {
		if len(workers) == 0 {
			fmt.Fprintln(c.out, "workers: none alive (the worker entrypoint runs under kombinat serve with the worker grant)")
		} else {
			fmt.Fprintf(c.out, "workers: %s\n", strings.Join(workers, ", "))
		}
		parts := []string{}
		for _, s := range States {
			parts = append(parts, fmt.Sprintf("%s %d", s, byState[s]))
		}
		fmt.Fprintf(c.out, "jobs: %s\n", strings.Join(parts, ", "))
		for _, w := range waits {
			fmt.Fprintf(c.out, "  job %d (%s): %s\n", w.ID, w.Agent, w.Reason)
		}
	})
}

func lookPath(prog string) (string, error) {
	if strings.Contains(prog, "/") {
		info, err := os.Stat(prog)
		if err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
			return "", errors.New("not an executable")
		}
		return prog, nil
	}
	for _, dir := range strings.Split(os.Getenv("PATH"), ":") {
		if dir == "" {
			continue
		}
		p := dir + "/" + prog
		if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", errors.New("not found on PATH")
}
