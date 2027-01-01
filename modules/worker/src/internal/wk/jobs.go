package wk

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Worker is one module process: the CLI or the supervised loop.
type Worker struct {
	Cfg   Config
	Store Store
	Bus   *Bus
	Actor string
	// RawActor is KOMBINAT_ACTOR as given; "" is a run by hand (the human).
	RawActor string
	Name     string
	Logf     func(format string, a ...any)
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }

func (w *Worker) emit(action string, j *Job, summary string, extra map[string]any) {
	p := map[string]any{"job": j.ID, "agent": j.Agent, "adapter": j.Adapter, "tier": j.Tier, "state": j.State, "requested_by": j.RequestedBy}
	if j.Task != 0 {
		p["task"] = j.Task
	}
	if j.Approval != 0 {
		p["approval"] = j.Approval
	}
	if j.CoveredBy != 0 {
		p["covered_by"] = j.CoveredBy
	}
	if j.Run != "" {
		p["run"], p["step"] = j.Run, j.Step
	}
	for k, v := range extra {
		p[k] = v
	}
	if err := w.Bus.Emit(action, fmt.Sprintf("job/%d", j.ID), summary, p); err != nil {
		w.Logf("event worker.%s for job %d: %v", action, j.ID, err)
	}
}

// syncTask moves a job's task; a failure only adds a note to the job.
func (w *Worker) syncTask(j *Job, status string) {
	if j.Task == 0 || !w.Cfg.Tasks.Sync {
		return
	}
	owner := ""
	if status == StateQueued {
		owner = j.Agent
	}
	if err := w.Bus.taskStatus(j.Task, status, owner); err != nil {
		w.note(j.ID, fmt.Sprintf("task %d not moved to %s: %v", j.Task, status, err))
	}
}

// note writes something the human should know about a job into it and the log.
func (w *Worker) note(id int64, text string) {
	w.Logf("job %d: %s", id, text)
	_ = w.Store.Update(func(d *storeDoc) (bool, error) {
		if x := d.find(id); x != nil && len(x.Notes) < 20 {
			x.Notes = append(x.Notes, text)
			return true, nil
		}
		return false, nil
	})
}

// ---- enqueue -------------------------------------------------------------------

// EnqueueRequest is what the CLI collected.
type EnqueueRequest struct {
	Agent  string
	Prompt string
	Task   int64
	// TaskText takes the prompt from the task; without it Task only follows
	// the job, and Prompt is what the agent gets.
	TaskText bool
	Title    string
	Priority int
	Model    string
	Effort   string
	Dir      string
	Tools    string // a set of tools.servers
	// KeepSession saves the conversation; Continue goes on with a saved one.
	KeepSession bool
	Continue    int64
	// Resume goes on with a conversation of the agent's program that no job
	// of the worker started, in the directory it belongs to (Dir).
	Resume string
	// Added are messages of the human that go along from an earlier job (retry).
	Added []string
	// RunStamp is the approval of a whole run under which the job wants to
	// start, as the step Step of the run Run (runstamp.go).
	RunStamp  int64
	Run, Step string
}

// gated reports whether a job waits for an approval: its tier is gated, it
// runs in a directory of its own, or it gets MCP servers.
func (w *Worker) gated(j *Job) bool { return w.Cfg.Gated(j.Tier) || j.Dir != "" || j.Tools != "" }

// covers returns the approval under which the human's next message in the
// conversation of prev runs without a stamp of its own, or 0. Only messages of
// an actor of workdir.actors count, so those of a module do when the human put
// it there, and a job with tools always asks. A stamp stays with the actor it
// was given for: the first message from another place of the human
// (gate.human_actors) asks anew.
func (w *Worker) covers(prev, j *Job) int64 {
	until, err := time.Parse(time.RFC3339, prev.StampUntil)
	left := time.Until(until)
	switch {
	case err != nil || left <= 0 || left > time.Duration(w.Cfg.Gate.ConversationMinutes)*time.Minute:
		return 0 // over, or the human shortened the time since
	case !w.Human() || prev.RequestedBy != w.Actor || prev.Session == "" || prev.Session != j.Session:
		return 0
	case prev.Tier != j.Tier || prev.Agent != j.Agent || prev.Dir != j.Dir || prev.Tools != "" || j.Tools != "":
		return 0
	case prev.CoveredBy != 0:
		return prev.CoveredBy
	}
	return prev.Approval
}

// stamped notes on a job whose approval was just claimed how long it covers
// the rest of the conversation.
func (w *Worker) stamped(id int64) {
	if w.Cfg.Gate.ConversationMinutes == 0 {
		return
	}
	until := time.Now().Add(time.Duration(w.Cfg.Gate.ConversationMinutes) * time.Minute).UTC().Format(time.RFC3339)
	if err := w.Store.Update(func(d *storeDoc) (bool, error) {
		x := d.find(id)
		if x == nil || x.Session == "" || x.Tools != "" {
			return false, nil
		}
		x.StampUntil = until
		return true, nil
	}); err != nil {
		w.Logf("job %d: %v", id, err) // the next message then asks again
	}
}

func cleanPrompt(p string, max int) (string, error) {
	p = strings.TrimSpace(p)
	switch {
	case p == "":
		return "", fail(exitUsage, "the prompt is empty")
	case !utf8.ValidString(p) || strings.ContainsRune(p, 0):
		return "", fail(exitUsage, "the prompt must be UTF-8 text without NUL bytes")
	case len(p) > max:
		return "", fail(exitUsage, "the prompt is %d bytes; queue.prompt_max_bytes is %d", len(p), max)
	}
	return p, nil
}

func cleanLine(s string, max int) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
			return ' '
		}
		return r
	}, s)), " ")
	for len(s) > max {
		_, size := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-size]
	}
	return s
}

// rulesHeading opens the text of prompt.rules at the end of a prompt.
const rulesHeading = "--- rules of this computer ---"

// projectHeading opens the rules of the project the job works in.
const projectHeading = "--- rules of this project ---"

// TaskPrompt turns a task into the prompt an agent gets: body.prompt
// verbatim, else the title and body.summary in a fixed frame. Both are data
// written by humans or agents.
func TaskPrompt(t task) string {
	if p, ok := t.Body["prompt"].(string); ok && strings.TrimSpace(p) != "" {
		return p
	}
	var b strings.Builder
	b.WriteString("You are an agent in the Kombinat system. Do the task below and answer concisely, in the language of the task.\n\n# Task\n")
	b.WriteString(t.Title)
	b.WriteString("\n")
	if s, ok := t.Body["summary"].(string); ok && strings.TrimSpace(s) != "" {
		b.WriteString("\n# Description\n")
		b.WriteString(s)
		b.WriteString("\n")
	}
	return b.String()
}

// prepared is what a job runs, before its prompt and its conversation.
type prepared struct {
	agent   Agent // its tier already that of its tools
	servers []ToolServer
	dir     string
	command []string
}

// prepare turns what a request names, an agent with a model, an effort, a
// directory and tools, into what runs, and refuses what this caller may not ask
// for. A job and the approval of a whole run go through it alike.
func (w *Worker) prepare(a Agent, model, effort, dir, tools string) (prepared, error) {
	p := prepared{agent: a}
	err := checkParams(a, model, effort)
	if err != nil {
		return p, err
	}
	if p.servers, err = w.pickTools(a, tools); err != nil {
		return p, err
	}
	if tools != "" {
		// A server is a program that may do anything, whatever the agent's own
		// tier: the job asks as exec, which no policy stamps by itself unless
		// the human turned stamps off for exec.
		p.agent.Tier = "exec"
	}
	if dir != "" {
		switch {
		case a.Access != "full":
			return p, fail(exitUsage, "--dir: agent %s is not a full-access fleet agent; it runs in an empty directory", a.Name)
		case !w.Human():
			return p, fail(exitConfig, "--dir: actor %s may not choose a directory (workdir.actors)", w.Actor)
		}
		if p.dir, err = w.CheckDir(dir); err != nil {
			return p, err
		}
	}
	p.command = withParams(a.Command, model, effort)
	if len(p.servers) > 0 {
		p.command = append(p.command, "--mcp-config", mcpConfig(p.servers))
	}
	return p, nil
}

func (w *Worker) Enqueue(r EnqueueRequest) (*Job, error) {
	if r.RunStamp != 0 && (r.Resume != "" || r.Task != 0) {
		return nil, fail(exitUsage, "--run-stamp goes with a prompt of its own, not with --task or --resume")
	}
	a, note, err := w.LookupAgent(r.Agent)
	if err != nil {
		return nil, err
	}
	if note != "" {
		w.Logf("agent %s from the worker's own list: %s", a.Name, note)
	}
	session, resumes := "", ""
	var before *Job // the job this one continues
	if r.Resume != "" {
		switch {
		case r.Continue != 0 || r.KeepSession:
			return nil, fail(exitUsage, "--resume goes alone: not with --continue or --keep-session")
		case !sessionRe.MatchString(r.Resume):
			return nil, fail(exitUsage, "--resume: %q is no conversation id (a lower-case UUID)", r.Resume)
		case !slices.Contains(sessionDrivers, a.Driver):
			return nil, fail(exitUsage, "--resume: agent %s cannot continue a conversation (drivers that can: %s)", a.Name, strings.Join(sessionDrivers, ", "))
		case r.Dir == "":
			return nil, fail(exitUsage, "--resume needs --dir: the directory the conversation belongs to")
		}
		session, resumes = r.Resume, r.Resume
	}
	if r.Continue != 0 {
		prev, err := w.earlier(&r, a)
		if err != nil {
			return nil, err
		}
		session, resumes, before = prev.Session, prev.Resumes, prev
	} else if r.KeepSession || (r.Resume == "" && w.Cfg.Sessions.Keep && a.Access == "full" && slices.Contains(sessionDrivers, a.Driver)) {
		if !slices.Contains(sessionDrivers, a.Driver) {
			return nil, fail(exitUsage, "--keep-session: agent %s cannot continue a conversation (drivers that can: %s)", a.Name, strings.Join(sessionDrivers, ", "))
		}
		session = newSession()
	}
	p, err := w.prepare(a, r.Model, r.Effort, r.Dir, r.Tools)
	if err != nil {
		return nil, err
	}
	a, servers := p.agent, p.servers
	about, err := w.cardOf(p.dir)
	if err != nil {
		return nil, err
	}
	if r.Resume != "" {
		// Checked after --dir, so only a human reaches the agent's files.
		if err := w.savedSession(a, r.Resume); err != nil {
			return nil, fail(exitConflict, "--resume: conversation %s cannot be continued: %v", r.Resume, err)
		}
	}
	if resumes != "" {
		if err := w.closedSession(session); err != nil {
			return nil, err
		}
	}
	if r.Priority < -100 || r.Priority > 100 {
		return nil, fail(exitUsage, "--priority must be -100..100")
	}
	title := cleanLine(r.Title, 200)
	if r.Task != 0 {
		t, err := w.Bus.taskShow(r.Task)
		if err != nil {
			var me *moduleError
			if errors.As(err, &me) && me.Code == "not_found" {
				return nil, fail(exitNotFound, "no task %d", r.Task)
			}
			return nil, err
		}
		if r.TaskText {
			r.Prompt = TaskPrompt(t)
		}
		if title == "" {
			title = cleanLine(t.Title, 200)
		}
	}
	prompt, err := cleanPrompt(r.Prompt, w.Cfg.Queue.PromptMaxBytes)
	if err != nil {
		return nil, err
	}
	asked := len(prompt)
	// The project's rules, which the human confirmed, follow the prompt once per conversation.
	if about.Text != "" && r.Continue == 0 {
		prompt += "\n\n" + projectHeading + "\n" + strings.TrimSpace(about.Text)
		if len(prompt) > w.Cfg.Queue.PromptMaxBytes {
			return nil, fail(exitUsage, "the prompt with the rules of project %s is %d bytes; queue.prompt_max_bytes is %d", about.Project, len(prompt), w.Cfg.Queue.PromptMaxBytes)
		}
	}
	// The computer's rules go to every agent that can change something, once
	// per conversation, after the prompt, so the stamp shows them.
	if rules := strings.TrimSpace(w.Cfg.Prompt.Rules); rules != "" && a.Tier != "read" && r.Continue == 0 {
		prompt += "\n\n" + rulesHeading + "\n" + rules
		if len(prompt) > w.Cfg.Queue.PromptMaxBytes {
			return nil, fail(exitUsage, "the prompt with prompt.rules is %d bytes; queue.prompt_max_bytes is %d", len(prompt), w.Cfg.Queue.PromptMaxBytes)
		}
	}
	if title == "" {
		title = cleanLine(w.Cfg.Scrub(strings.SplitN(prompt, "\n", 2)[0]), 80)
	}
	j := &Job{Agent: a.Name, Adapter: a.Adapter, Tier: a.Tier, Task: r.Task, OwnPrompt: r.Task != 0 && !r.TaskText, Title: title, Priority: r.Priority,
		State: StateQueued, RequestedBy: w.Actor, PromptBytes: len(prompt), AskedBytes: asked, Created: now(),
		Command: p.command, TimeoutSeconds: a.TimeoutSeconds, PassEnv: a.PassEnv,
		Source: a.Source, Dir: p.dir, Project: about.Project, Model: r.Model, Effort: r.Effort, Tools: r.Tools, Session: session, Continues: r.Continue, Resumes: resumes}
	switch { // last in the argv: baseCommand takes them off again
	case r.Continue != 0 || r.Resume != "":
		j.Command = append(j.Command, "--resume", session)
	case session != "":
		j.Command = append(j.Command, "--session-id", session)
	}
	gated := w.gated(j)
	if r.RunStamp != 0 {
		// Under the approval of its run or not at all: the store update below decides.
		gated, j.CoveredBy, j.Run, j.Step = false, r.RunStamp, r.Run, r.Step
		if before != nil && before.Run != "" && before.Run != j.Run {
			return nil, uncovered(j, "job %d, whose conversation it goes on with, belongs to run %s", before.ID, before.Run)
		}
	}
	if gated && before != nil {
		if by := w.covers(before, j); by != 0 {
			gated, j.CoveredBy, j.StampUntil = false, by, before.StampUntil
		}
	}
	if gated && !w.Bus.Has() {
		return nil, fail(exitConfig, "agent %s has tier %s, which waits for an approval: run through kombinat with the modules.call grant", r.Agent, a.Tier)
	}
	if gated {
		j.State = StatePending
	}
	err = w.Store.Update(func(d *storeDoc) (bool, error) {
		active := 0
		for _, x := range d.Jobs {
			if x.Active() {
				active++
				if r.Task != 0 && x.Task == r.Task {
					return false, fail(exitConflict, "task %d already has active job %d", r.Task, x.ID)
				}
			}
		}
		if active >= w.Cfg.Queue.MaxActive {
			return false, fail(exitConflict, "%d jobs are active; queue.max_active is %d", active, w.Cfg.Queue.MaxActive)
		}
		if r.Continue != 0 { // again under the lock: two callers may continue one job at once
			if _, err := w.continuable(d, r.Continue); err != nil {
				return false, err
			}
		}
		if r.Resume != "" {
			for _, x := range d.Jobs {
				if x.Session == r.Resume && (x.Active() || x.Started != "") {
					return false, fail(exitConflict, "--resume: job %d holds conversation %s already: continue job %d", x.ID, r.Resume, latestTurn(d, x).ID)
				}
			}
		}
		if j.Run != "" {
			s, err := w.runCovers(d, j)
			if err != nil {
				return false, err
			}
			if s.Jobs >= s.MaxJobs {
				return false, uncovered(j, "all %d jobs of approval %d are used up", s.MaxJobs, s.Approval)
			}
			s.Jobs++
		}
		j.ID = d.NextID
		d.NextID++
		if err := os.WriteFile(w.Store.promptFile(j.ID), []byte(prompt), 0o600); err != nil {
			return false, err
		}
		_ = os.RemoveAll(w.Store.box(j.ID))
		for _, text := range r.Added {
			if _, err := w.Store.put(j, text); err != nil {
				return false, err
			}
		}
		d.Jobs = append(d.Jobs, j)
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	if gated {
		cmd, _ := json.Marshal(j.Command)
		detail := fmt.Sprintf("worker job %d\nagent: %s (adapter %s, tier %s, from %s)\ncommand: %s\n", j.ID, j.Agent, j.Adapter, j.Tier, j.Source, cmd)
		switch {
		case j.Dir != "":
			detail += fmt.Sprintf("directory: %s (the agent works here with full access)\n", j.Dir)
		case j.Continues != 0:
			detail += fmt.Sprintf("directory: the one job %d ran in, with what it left there\n", j.Continues)
		default:
			detail += "directory: an empty one of its own\n"
		}
		if j.Tools != "" {
			detail += fmt.Sprintf("tools: set %s, MCP servers the agent may use for anything they can do:\n%s", j.Tools, toolLines(servers))
		}
		if j.Continues != 0 {
			detail += fmt.Sprintf("continues: the conversation of job %d (session %s)", j.Continues, j.Session)
			if before.RequestedBy != j.RequestedBy {
				detail += fmt.Sprintf(", which came from %s; this message comes from %s", before.RequestedBy, j.RequestedBy)
			}
			detail += "\n"
		}
		if j.Resumes != "" && j.Continues == 0 {
			detail += fmt.Sprintf("resumes: the conversation %s of the agent's program, which no job of the worker started; it was open nowhere when the job was queued and is looked at again right before the start\n", j.Resumes)
		}
		if n := w.Cfg.Gate.ConversationMinutes; n > 0 && w.Human() && j.Session != "" && j.Tools == "" {
			if slices.Contains(w.Cfg.Gate.HumanActors, j.RequestedBy) {
				detail += fmt.Sprintf("covers: what you write in this conversation in the next %d minutes from the same place (%s) needs no stamp of its own\n", n, j.RequestedBy)
			} else {
				detail += fmt.Sprintf("covers: what %s sends in this conversation in the next %d minutes needs no stamp of its own\n", j.RequestedBy, n)
			}
		}
		if j.Task != 0 {
			detail += fmt.Sprintf("task: %d\n", j.Task)
		}
		if len(r.Added) > 0 {
			detail += fmt.Sprintf("messages: %d that the human wrote to an earlier job go along, after the prompt\n", len(r.Added))
		}
		detail += "\n--- prompt on stdin ---\n" + prompt
		with := ""
		if j.Tools != "" {
			with = " with tools " + j.Tools
		}
		ap, err := w.Bus.approvalRequest(a.Tier, cleanLine("Run agent "+j.Agent+with+": "+title, 200), detail, fmt.Sprintf("job/%d", j.ID), w.Cfg.Gate.Requester)
		if err != nil {
			// Nothing waits on a job without its approval: take it back out.
			_ = w.Store.Update(func(d *storeDoc) (bool, error) {
				kept := d.Jobs[:0]
				for _, x := range d.Jobs {
					if x.ID != j.ID {
						kept = append(kept, x)
					}
				}
				d.Jobs = kept
				os.Remove(w.Store.promptFile(j.ID))
				os.RemoveAll(w.Store.box(j.ID))
				return true, nil
			})
			return nil, fmt.Errorf("asking approvals: %w", err)
		}
		j.Approval, j.Digest = ap.ID, ap.Digest
		if ap.State == "approved" {
			j.State = StateQueued
		}
		if err := w.Store.Update(func(d *storeDoc) (bool, error) {
			x := d.find(j.ID)
			if x == nil {
				return false, fail(exitNotFound, "job %d vanished", j.ID)
			}
			x.Approval, x.Digest = ap.ID, ap.Digest
			if x.State == StatePending && ap.State == "approved" {
				x.State = StateQueued
			}
			*j = *x
			return true, nil
		}); err != nil {
			return nil, err
		}
	}
	w.emit("enqueued", j, fmt.Sprintf("job %d for agent %s queued: %s", j.ID, j.Agent, j.Title), j.snapshotPayload(map[string]any{"prompt_bytes": j.PromptBytes, "priority": j.Priority}))
	w.syncTask(j, StateQueued)
	return j, nil
}

// ---- cancel ----------------------------------------------------------------------

// Cancel ends a waiting job at once and asks the owning worker to stop a
// running one. It reports whether the job is already cancelled.
func (w *Worker) Cancel(id int64, reason string) (*Job, bool, error) {
	reason = cleanLine(reason, 500)
	var j Job
	immediate := false
	err := w.Store.Update(func(d *storeDoc) (bool, error) {
		x := d.find(id)
		if x == nil {
			return false, fail(exitNotFound, "no job %d", id)
		}
		switch x.State {
		case StatePending, StateQueued:
			x.State, x.Finished, immediate = StateCancelled, now(), true
			x.Error = "cancelled by " + w.Actor
			if reason != "" {
				x.Error += ": " + reason
			}
		case StateRunning:
			if x.CancelBy == "" {
				x.CancelBy, x.CancelReason = w.Actor, reason
			}
		default:
			return false, fail(exitConflict, "job %d is %s already", id, x.State)
		}
		j = *x
		return true, nil
	})
	if err != nil {
		return nil, false, err
	}
	if immediate {
		if j.Approval != 0 {
			if err := w.Bus.approvalWithdraw(j.Approval, w.Cfg.Gate.Requester, "worker job cancelled"); err != nil {
				w.Logf("job %d: withdrawing approval %d: %v", j.ID, j.Approval, err)
			}
		}
		w.emit("cancelled", &j, fmt.Sprintf("job %d for agent %s cancelled before it ran", j.ID, j.Agent), map[string]any{"error": j.Error})
		w.syncTask(&j, "planned")
	}
	return &j, immediate, nil
}

// ---- limits and claims ------------------------------------------------------------

type counts struct {
	total               int
	agent, adapter, dir map[string]int
}

func countRunning(d *storeDoc) counts {
	c := counts{agent: map[string]int{}, adapter: map[string]int{}, dir: map[string]int{}}
	for _, j := range d.Jobs {
		if j.State == StateRunning {
			c.total++
			c.agent[j.Agent]++
			c.adapter[j.Adapter]++
			if j.Dir != "" {
				c.dir[j.Dir]++
			}
		}
	}
	return c
}

// waitReason says why a queued job cannot start now, as a code and a
// sentence; an empty code means it can.
func (w *Worker) waitReason(j *Job, c counts) (code, reason string) {
	if j.heldBack(time.Now()) {
		return "usage", j.heldReason()
	}
	l := w.Cfg.Limits
	if c.total >= l.MaxParallel {
		return "slots", fmt.Sprintf("all %d slots are busy (limits.max_parallel)", l.MaxParallel)
	}
	if c.agent[j.Agent] >= l.PerAgent {
		return "agent", fmt.Sprintf("agent %s runs %d job(s) (limits.per_agent)", j.Agent, c.agent[j.Agent])
	}
	if n, ok := w.Cfg.AdapterLimit(j.Adapter); ok && c.adapter[j.Adapter] >= n {
		return "adapter", fmt.Sprintf("adapter %s runs %d job(s) (limits.per_adapter)", j.Adapter, c.adapter[j.Adapter])
	}
	if j.Dir != "" && c.dir[j.Dir] > 0 {
		return "dir", fmt.Sprintf("another job runs in %s", j.Dir)
	}
	return "", ""
}

func queuedOrder(d *storeDoc) []*Job {
	var q []*Job
	for _, j := range d.Jobs {
		if j.State == StateQueued {
			q = append(q, j)
		}
	}
	sort.SliceStable(q, func(a, b int) bool {
		if q[a].Priority != q[b].Priority {
			return q[a].Priority > q[b].Priority
		}
		return q[a].ID < q[b].ID
	})
	return q
}

// claimed is a job this worker took, with what it needs to start it.
type claimed struct {
	job    Job
	agent  Agent
	prompt string
	added  []Message // of the human, already in the prompt
	// refused is set when the job cannot start; it is failed with this text.
	refused string
	// uncovered: what refused it is only that the approval of its run ended.
	uncovered bool
}

// claim takes the next queued job that fits the limits, counted over every
// worker under one lock, so two workers together never pass them.
func (w *Worker) claim() (*claimed, error) {
	var c *claimed
	err := w.Store.Update(func(d *storeDoc) (bool, error) {
		cnt := countRunning(d)
		for _, j := range queuedOrder(d) {
			if code, _ := w.waitReason(j, cnt); code != "" {
				continue
			}
			j.State, j.Worker, j.Started = StateRunning, w.Name, now()
			j.Limit, j.LimitUntil, j.LimitModel, j.NotBefore, j.Error = false, "", "", "", ""
			c = &claimed{job: *j}
			a, ok := j.snapshot(), true
			if len(j.Command) == 0 { // queued before snapshots: the worker's own list
				a, ok = w.Cfg.Agent(j.Agent)
			}
			dirErr := ""
			if j.Dir != "" {
				if got, err := w.CheckDir(j.Dir); err != nil {
					dirErr = err.Error()
				} else if got != j.Dir {
					dirErr = "it now resolves to " + got
				}
			}
			sessErr := ""
			if j.Continues != 0 && j.Dir == "" {
				if st, err := os.Stat(w.Store.sessionDir(j.Session)); err != nil || !st.IsDir() {
					sessErr = fmt.Sprintf("cannot continue job %d: the directory its conversation ran in is gone", j.Continues)
				}
			}
			var runErr error
			if j.Run != "" {
				_, runErr = w.runCovers(d, j)
			}
			switch {
			case !ok:
				c.refused = fmt.Sprintf("agent %s is no longer configured", j.Agent)
			case a.Tier != j.Tier:
				c.refused = fmt.Sprintf("agent %s changed tier from %s to %s since the job was queued", j.Agent, j.Tier, a.Tier)
			case dirErr != "":
				c.refused = fmt.Sprintf("directory %s changed since the job was queued: %s", j.Dir, dirErr)
			case sessErr != "":
				c.refused = sessErr
			case runErr != nil:
				c.refused, c.uncovered = runErr.Error(), true
			case j.Run == "" && w.gated(j) && j.Approval == 0 && (j.CoveredBy == 0 || w.Cfg.Gate.ConversationMinutes == 0):
				c.refused = fmt.Sprintf("tier %s now waits for an approval, and this job has none", j.Tier)
			default:
				c.agent = a
				b, err := os.ReadFile(w.Store.promptFile(j.ID))
				if err != nil {
					c.refused = "the prompt file is gone: " + err.Error()
				}
				c.added = w.Store.messages(j)
				c.prompt = string(b) + added(c.added)
			}
			return true, nil
		}
		return false, nil
	})
	return c, err
}

// result is what one adapter run produced.
type result struct {
	exit      *int
	wall      time.Duration
	output    string
	truncated bool
	stderr    string
	err       string
	cancelled string
	uncovered bool      // it never started: the approval of its run ended
	limit     *limitHit // a usage limit ended the run
}

// finish records a result; a job this worker no longer owns (failed as
// abandoned meanwhile) keeps its state, and the result is dropped.
func (w *Worker) finish(id int64, r result) {
	var j Job
	owned := false
	err := w.Store.Update(func(d *storeDoc) (bool, error) {
		x := d.find(id)
		if x == nil || x.State != StateRunning || x.Worker != w.Name {
			return false, nil
		}
		owned = true
		x.Finished, x.ExitCode, x.WallMS = now(), r.exit, r.wall.Milliseconds()
		x.StderrTail = w.Cfg.Scrub(r.stderr)
		switch {
		case r.cancelled != "":
			x.State, x.Error = StateCancelled, r.cancelled
		case r.err != "":
			x.State, x.Error = StateFailed, r.err
			if r.limit != nil {
				w.limited(x, r.limit, time.Now())
			}
		default:
			x.State = StateDone
		}
		if r.uncovered {
			x.Started, x.StampEnded = "", true
		}
		if r.output != "" && r.limit == nil { // a limit's line is the error, not an answer
			out := w.Cfg.Scrub(r.output)
			if err := os.WriteFile(w.Store.outFile(id), []byte(out), 0o600); err != nil {
				x.State, x.Error = StateFailed, "storing the answer: "+err.Error()
			} else {
				x.OutputBytes, x.OutputSHA, x.Truncated = len(out), sha(out), r.truncated
			}
		}
		x.CancelBy = ""
		w.Store.closeBox(id)
		w.Store.prune(d, w.Cfg.Queue.KeepFinished)
		j = *x
		return true, nil
	})
	if err != nil {
		w.Logf("job %d: recording the result: %v", id, err)
		return
	}
	if !owned {
		w.Logf("job %d: no longer ours (abandoned or gone); result dropped", id)
		return
	}
	extra := map[string]any{"worker": w.Name, "wall_ms": j.WallMS, "output_bytes": j.OutputBytes}
	if j.ExitCode != nil {
		extra["exit_code"] = *j.ExitCode
	}
	if j.OutputSHA != "" {
		extra["output_sha256"] = j.OutputSHA
		extra["output_truncated"] = j.Truncated
	}
	if j.Limit {
		extra["limit"] = true
		for k, v := range map[string]string{"limit_until": j.LimitUntil, "limit_model": j.LimitModel, "not_before": j.NotBefore} {
			if v != "" {
				extra[k] = v
			}
		}
	}
	switch j.State {
	case StateQueued:
		extra["error"] = j.Error
		w.emit("limited", &j, fmt.Sprintf("job %d: a usage limit stopped agent %s, it starts again after %s: %s", j.ID, j.Agent, j.NotBefore, j.Error), extra)
		w.syncTask(&j, StateQueued)
	case StateDone:
		w.emit("done", &j, fmt.Sprintf("job %d: agent %s answered (%d bytes, %d ms)", j.ID, j.Agent, j.OutputBytes, j.WallMS), extra)
		w.syncTask(&j, StateDone)
	case StateCancelled:
		extra["error"] = j.Error
		w.emit("cancelled", &j, fmt.Sprintf("job %d: agent %s stopped: %s", j.ID, j.Agent, j.Error), extra)
		w.syncTask(&j, "planned")
	default:
		extra["error"] = j.Error
		w.emit("failed", &j, fmt.Sprintf("job %d: agent %s failed: %s", j.ID, j.Agent, j.Error), extra)
		if j.Limit && j.RequestedBy == "module:dispatcher" {
			w.syncTask(&j, "planned") // the dispatcher sends it again
		} else {
			w.syncTask(&j, StateFailed)
		}
	}
}

// Sweep fails running jobs whose worker went silent. It never touches a job
// of a worker that is still alive.
func (w *Worker) Sweep() []Job {
	alive := w.Store.alive(time.Duration(w.Cfg.Run.AliveSeconds) * time.Second)
	var failed []Job
	err := w.Store.Update(func(d *storeDoc) (bool, error) {
		for _, x := range d.Jobs {
			if x.State != StateRunning || x.Worker == w.Name {
				continue
			}
			if _, ok := alive[x.Worker]; ok {
				continue
			}
			x.State, x.Finished = StateFailed, now()
			x.Error = fmt.Sprintf("abandoned: worker %s stopped during the job", x.Worker)
			failed = append(failed, *x)
		}
		return len(failed) > 0, nil
	})
	if err != nil {
		w.Logf("sweep: %v", err)
		return nil
	}
	for i := range failed {
		j := &failed[i]
		w.emit("failed", j, fmt.Sprintf("job %d: %s", j.ID, j.Error), map[string]any{"error": j.Error, "worker": j.Worker, "abandoned": true})
		w.syncTask(j, StateFailed)
	}
	return failed
}

// RefreshApprovals moves waiting jobs whose approval was stamped. It reports
// how many jobs moved.
func (w *Worker) RefreshApprovals() (int, error) {
	d, err := w.Store.Read()
	if err != nil {
		return 0, err
	}
	waiting := 0
	for _, j := range d.Jobs {
		if j.State == StatePending && j.Approval != 0 {
			waiting++
		}
	}
	if waiting == 0 {
		return 0, nil
	}
	states, err := w.Bus.approvalStates(w.Cfg.Gate.Requester)
	if err != nil {
		return 0, err
	}
	var moved []Job
	err = w.Store.Update(func(d *storeDoc) (bool, error) {
		for _, x := range d.Jobs {
			if x.State != StatePending || x.Approval == 0 {
				continue
			}
			switch st := states[x.Approval]; st {
			case "approved":
				x.State = StateQueued
			case "rejected", "withdrawn", "expired", "claimed":
				x.State, x.Finished = StateCancelled, now()
				x.Error = fmt.Sprintf("approval %d is %s", x.Approval, st)
			default:
				continue
			}
			moved = append(moved, *x)
		}
		return len(moved) > 0, nil
	})
	if err != nil {
		return 0, err
	}
	for i := range moved {
		j := &moved[i]
		if j.State == StateQueued {
			w.emit("queued", j, fmt.Sprintf("job %d: approval %d stamped, queued", j.ID, j.Approval), nil)
		} else {
			w.emit("cancelled", j, fmt.Sprintf("job %d: %s", j.ID, j.Error), map[string]any{"error": j.Error})
			w.syncTask(j, "planned")
		}
	}
	return len(moved), nil
}
