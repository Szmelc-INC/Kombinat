package wk

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// One approval for a whole run of another module (DECISIONS.md 87). The module
// names the steps of its run; the worker resolves each of them as enqueue would,
// shows all of them to the human at once and keeps what it showed. A job then
// starts under that approval only as one of those steps, to the letter, within
// the number of jobs and the time the human saw. The module's word decides
// nothing but which step a job is; whether the job fits it is measured here.

// States of the approval of a run.
const (
	RunPending = "pending" // waits for the human
	RunActive  = "active"  // covers jobs
	RunEnded   = "ended"
)

// Why it ended.
const (
	endRefused  = "refused"  // the human said no
	endTaken    = "taken"    // taken back, or its run is over
	endTime     = "time"     // its time is over
	endReplaced = "replaced" // the run asked for another one
	endOff      = "off"      // the config no longer allows it
	endLost     = "lost"     // its approval is gone
)

const (
	maxRunSteps  = 128
	maxRunJobs   = 1000
	maxRunPlan   = 256 << 10 // bytes
	keepRunEnded = 50        // ended ones, kept without their commands
)

// RunStep is one step of a run exactly as the human saw it.
type RunStep struct {
	ID             string   `json:"id"`
	Title          string   `json:"title"`
	Agent          string   `json:"agent"`
	Adapter        string   `json:"adapter"`
	Tier           string   `json:"tier"`
	Source         string   `json:"source"`
	Command        []string `json:"command,omitempty"` // without the flags of a conversation
	TimeoutSeconds int      `json:"timeout_seconds"`
	PassEnv        []string `json:"pass_env,omitempty"`
	Dir            string   `json:"dir,omitempty"`
	Model          string   `json:"model,omitempty"`
	Effort         string   `json:"effort,omitempty"`
	Tools          string   `json:"tools,omitempty"`
}

// RunStamp is one approval over the jobs of one run. The number of the approval
// is its name.
type RunStamp struct {
	Approval    int64     `json:"approval"`
	Digest      string    `json:"digest"`
	Tier        string    `json:"tier"`
	Run         string    `json:"run"` // as its module calls it
	Title       string    `json:"title"`
	RequestedBy string    `json:"requested_by"`
	State       string    `json:"state"`
	MaxJobs     int       `json:"max_jobs"`
	Jobs        int       `json:"jobs"`    // queued under it so far
	Minutes     int       `json:"minutes"` // how long it holds once stamped
	Created     string    `json:"created_at"`
	Stamped     string    `json:"stamped_at,omitempty"`
	StampedBy   string    `json:"stamped_by,omitempty"` // the actor, as approvals recorded it
	Until       string    `json:"until,omitempty"`
	Ended       string    `json:"ended_at,omitempty"`
	End         string    `json:"end,omitempty"`
	Reason      string    `json:"reason,omitempty"`
	Steps       []RunStep `json:"steps"`
}

func (s *RunStamp) live() bool { return s.State == RunPending || s.State == RunActive }

func (d *storeDoc) runStamp(approval int64) *RunStamp {
	for _, s := range d.RunStamps {
		if s.Approval == approval {
			return s
		}
	}
	return nil
}

// ---- does a job fit --------------------------------------------------------------------

// uncovered is the refusal of a job that names the approval of a run.
func uncovered(j *Job, format string, a ...any) error {
	return fail(exitUncovered, "the approval of run %s does not cover this job of step %s: %s", j.Run, j.Step, fmt.Sprintf(format, a...))
}

// runOff reports whether the config no longer allows such an approval.
func (w *Worker) runOff(s *RunStamp) bool {
	return w.Cfg.Gate.RunMinutes == 0 || !slices.Contains(w.Cfg.Gate.RunActors, s.RequestedBy)
}

// runOver reports whether its time is over: the one the human saw, or a shorter
// one when gate.run_minutes was lowered since.
func (w *Worker) runOver(s *RunStamp, now time.Time) bool {
	from, err := time.Parse(time.RFC3339, s.Stamped)
	return err != nil || !now.Before(from.Add(time.Duration(min(s.Minutes, w.Cfg.Gate.RunMinutes))*time.Minute))
}

// runCovers returns the approval of a run under which job j may start, or why
// it may not: the human gave it, the same actor asked for it, for the same run,
// it still holds, and the job is one of its steps to the letter.
func (w *Worker) runCovers(d *storeDoc, j *Job) (*RunStamp, error) {
	s := d.runStamp(j.CoveredBy)
	switch {
	case s == nil:
		return nil, uncovered(j, "approval %d is not that of a run", j.CoveredBy)
	case s.RequestedBy != j.RequestedBy:
		return nil, uncovered(j, "approval %d belongs to %s, and this job comes from %s", s.Approval, s.RequestedBy, j.RequestedBy)
	case s.Run != j.Run:
		return nil, uncovered(j, "approval %d is that of run %s", s.Approval, s.Run)
	case s.State == RunPending:
		return nil, uncovered(j, "approval %d still waits for the human", s.Approval)
	case s.State != RunActive:
		return nil, uncovered(j, "approval %d ended: %s", s.Approval, s.Reason)
	case w.runOff(s):
		return nil, uncovered(j, "approvals of whole runs are off for %s (gate.run_minutes, gate.run_actors)", s.RequestedBy)
	case w.runOver(s, time.Now()):
		return nil, uncovered(j, "the time of approval %d is over", s.Approval)
	}
	i := slices.IndexFunc(s.Steps, func(x RunStep) bool { return x.ID == j.Step })
	if i < 0 {
		return nil, uncovered(j, "approval %d shows no such step", s.Approval)
	}
	if what := s.Steps[i].unlike(j); what != "" {
		return nil, uncovered(j, "%s is not what approval %d shows", what, s.Approval)
	}
	return s, nil
}

// unlike names the first thing in which a job differs from the step the human saw.
func (s *RunStep) unlike(j *Job) string {
	for _, x := range []struct {
		what string
		same bool
	}{
		{"the agent", s.Agent == j.Agent},
		{"the tier", s.Tier == j.Tier},
		{"the directory", s.Dir == j.Dir},
		{"the model", s.Model == j.Model},
		{"the effort", s.Effort == j.Effort},
		{"the set of tools", s.Tools == j.Tools},
		{"the command", slices.Equal(s.Command, j.baseCommand())},
		{"the agent's adapter", s.Adapter == j.Adapter},
		{"where the agent comes from", s.Source == j.Source},
		{"the time limit", s.TimeoutSeconds == j.TimeoutSeconds},
		{"the environment", slices.Equal(s.PassEnv, j.PassEnv)},
	} {
		if !x.same {
			return x.what
		}
	}
	return ""
}

// baseCommand is the job's argv without the flags of its conversation, which
// Enqueue puts last.
func (j *Job) baseCommand() []string {
	n := len(j.Command)
	if j.Session != "" && n > 2 && j.Command[n-1] == j.Session && (j.Command[n-2] == "--resume" || j.Command[n-2] == "--session-id") {
		return j.Command[:n-2]
	}
	return j.Command
}

// ---- asking ----------------------------------------------------------------------------------

// RunPlan is what a module says about its run.
type RunPlan struct {
	Run     string     `json:"run"`
	Title   string     `json:"title"`
	MaxJobs int        `json:"max_jobs"`
	Locale  string     `json:"locale"` // of what the human reads
	Steps   []PlanStep `json:"steps"`
}

// PlanStep names what the jobs of a step ask for, as enqueue would get it. No
// agent means that somebody picks one when the step's turn comes.
type PlanStep struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Agent  string `json:"agent"`
	Model  string `json:"model"`
	Effort string `json:"effort"`
	Dir    string `json:"dir"`
	Tools  string `json:"tools"`
}

// RunCover says what the jobs of one step of a plan need.
type RunCover struct {
	ID    string `json:"id"`
	Cover string `json:"cover"` // coverRun, coverNone, coverOwn or coverError
	Why   string `json:"why,omitempty"`
}

const (
	coverRun   = "run"   // the approval of the run
	coverNone  = "none"  // no stamp at all
	coverOwn   = "own"   // a stamp for each job: nobody knows the agent yet
	coverError = "error" // it cannot run as things are; Why says it
)

var (
	planStepRe = regexp.MustCompile(`^@?[a-z0-9][a-z0-9_-]{0,63}$`)
	packRe     = regexp.MustCompile(`^[a-z]{2}(-[A-Z]{2})?$`)
	// hiddenRe matches what approvals refuses because no human can see it.
	hiddenRe = regexp.MustCompile(`[\x{80}-\x{9f}\x{ad}\x{61c}\x{180e}\x{200b}-\x{200f}\x{2028}-\x{202e}\x{2060}-\x{206f}\x{feff}\x{e0000}-\x{e007f}]`)
)

// quoteMarks would let a title end its own quotation in the sentence that names it.
var quoteMarks = strings.NewReplacer(`"`, "'", "„", "'", "“", "'", "”", "'", "«", "'", "»", "'")

// seen makes one line of a text the way approvals takes it.
func seen(s string, max int) string { return cleanLine(hiddenRe.ReplaceAllString(s, ""), max) }

func readPlan(in io.Reader) (RunPlan, error) {
	var p RunPlan
	bad := func(format string, a ...any) (RunPlan, error) {
		return p, fail(exitUsage, "the plan of the run: %s", fmt.Sprintf(format, a...))
	}
	raw, err := io.ReadAll(io.LimitReader(in, maxRunPlan+1))
	if err != nil {
		return p, err
	}
	if len(raw) > maxRunPlan {
		return bad("longer than %d bytes", maxRunPlan)
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields() // what is not understood would not be shown either
	if err := dec.Decode(&p); err != nil {
		return bad("%v", err)
	}
	switch {
	case !labelRe.MatchString(p.Run):
		return bad("run %q must be letters, digits, dots and hyphens", p.Run)
	case p.MaxJobs < 1 || p.MaxJobs > maxRunJobs:
		return bad("max_jobs must be 1-%d", maxRunJobs)
	case len(p.Steps) == 0 || len(p.Steps) > maxRunSteps:
		return bad("it needs 1-%d steps", maxRunSteps)
	case p.Locale != "" && !packRe.MatchString(p.Locale):
		return bad("locale %q is no language", p.Locale)
	}
	if p.Title = seen(quoteMarks.Replace(p.Title), 90); p.Title == "" {
		p.Title = p.Run
	}
	known := map[string]bool{}
	for i := range p.Steps {
		s := &p.Steps[i]
		if !planStepRe.MatchString(s.ID) || known[s.ID] {
			return bad("step id %q is there twice or is not lower-case letters, digits, _ and -", s.ID)
		}
		known[s.ID] = true
		if s.Title = seen(s.Title, 80); s.Title == "" {
			s.Title = s.ID
		}
	}
	return p, nil
}

// resolveRun turns the steps of a plan into what their jobs run, as Enqueue
// would now. Only the steps whose jobs wait for a stamp come back in steps.
func (w *Worker) resolveRun(p RunPlan) (steps []RunStep, cover []RunCover, sets map[string][]ToolServer) {
	type answer struct {
		agent Agent
		err   error
	}
	agents, dirs, sets := map[string]answer{}, map[string]error{}, map[string][]ToolServer{}
	for _, s := range p.Steps {
		if s.Agent == "" {
			cover = append(cover, RunCover{ID: s.ID, Cover: coverOwn})
			continue
		}
		a, asked := agents[s.Agent]
		if !asked {
			a.agent, _, a.err = w.LookupAgent(s.Agent)
			agents[s.Agent] = a
		}
		var got prepared
		err := a.err
		if err == nil {
			got, err = w.prepare(a.agent, s.Model, s.Effort, s.Dir, s.Tools)
		}
		if err == nil {
			if _, asked := dirs[got.dir]; !asked {
				_, dirs[got.dir] = w.cardOf(got.dir)
			}
			err = dirs[got.dir]
		}
		if err != nil {
			cover = append(cover, RunCover{s.ID, coverError, seen(err.Error(), 300)})
			continue
		}
		x := RunStep{ID: s.ID, Title: s.Title, Agent: got.agent.Name, Adapter: got.agent.Adapter, Tier: got.agent.Tier, Source: got.agent.Source, Command: got.command,
			TimeoutSeconds: got.agent.TimeoutSeconds, Dir: got.dir, Model: s.Model, Effort: s.Effort, Tools: s.Tools}
		if len(got.agent.PassEnv) > 0 {
			x.PassEnv = got.agent.PassEnv
		}
		if !w.gated(&Job{Tier: x.Tier, Dir: x.Dir, Tools: x.Tools}) {
			cover = append(cover, RunCover{ID: s.ID, Cover: coverNone})
			continue
		}
		if x.Tools != "" {
			sets[x.Tools] = got.servers
		}
		cover, steps = append(cover, RunCover{ID: s.ID, Cover: coverRun}), append(steps, x)
	}
	return steps, cover, sets
}

// standing returns the live approval of the caller's run that shows these very
// steps and has time and jobs left.
func (w *Worker) standing(d *storeDoc, run string, steps []RunStep) *RunStamp {
	for _, s := range d.RunStamps {
		if s.live() && s.RequestedBy == w.Actor && s.Run == run && reflect.DeepEqual(s.Steps, steps) &&
			(s.State == RunPending || (s.Jobs < s.MaxJobs && !w.runOver(s, time.Now()))) {
			return s
		}
	}
	return nil
}

// AskRun gets a run its approval: the one it has while nothing changed, else it
// asks the human and ends the old one, so a run never has two. The stamp is nil
// when no step of the run waits for one.
func (w *Worker) AskRun(p RunPlan) (*RunStamp, []RunCover, error) {
	g := w.Cfg.Gate
	switch {
	case g.RunMinutes == 0:
		return nil, nil, fail(exitConfig, "approvals of whole runs are off (gate.run_minutes)")
	case !slices.Contains(g.RunActors, w.Actor):
		return nil, nil, fail(exitConfig, "actor %s may not ask for the approval of a whole run (gate.run_actors)", w.Actor)
	case !w.Bus.Has():
		return nil, nil, fail(exitConfig, "the approval of a whole run needs the approvals module: run through kombinat with the modules.call grant")
	}
	steps, cover, sets := w.resolveRun(p)
	if len(steps) == 0 {
		return nil, cover, nil
	}
	d, err := w.Store.Read()
	if err != nil {
		return nil, nil, err
	}
	if s := w.standing(d, p.Run, steps); s != nil {
		return s, cover, nil
	}
	title, detail, err := w.runText(p, steps, cover, sets)
	if err != nil {
		return nil, nil, err
	}
	tier := 0
	for _, s := range steps {
		tier = max(tier, slices.Index(Tiers, s.Tier))
	}
	ap, err := w.Bus.approvalRequest(Tiers[tier], title, detail, w.Actor+"/run/"+p.Run, g.Requester)
	if err != nil {
		return nil, nil, fmt.Errorf("asking approvals: %w", err)
	}
	back := func(why string) {
		if err := w.Bus.approvalWithdraw(ap.ID, g.Requester, why); err != nil {
			w.Logf("withdrawing approval %d: %v", ap.ID, err)
		}
	}
	if ap.State != "pending" {
		back("a whole run needs the human")
		return nil, nil, fail(exitConfig, "approvals lets tier %s pass without the human (its gate.tiers), and only the human may approve a whole run", Tiers[tier])
	}
	s := &RunStamp{Approval: ap.ID, Digest: ap.Digest, Tier: Tiers[tier], Run: p.Run, Title: p.Title, RequestedBy: w.Actor, State: RunPending,
		MaxJobs: p.MaxJobs, Minutes: g.RunMinutes, Created: now(), Steps: steps}
	var twin *RunStamp
	var old []endedRun
	err = w.Store.Update(func(d *storeDoc) (bool, error) {
		if twin = w.standing(d, p.Run, steps); twin != nil {
			return false, nil // two calls at once: the first one asked already
		}
		for _, x := range d.RunStamps {
			if x.live() && x.RequestedBy == w.Actor && x.Run == p.Run {
				old = append(old, d.endRun(x, endReplaced, fmt.Sprintf("the run asked for approval %d instead", ap.ID)))
			}
		}
		d.RunStamps = append(d.RunStamps, s)
		d.pruneRuns()
		return true, nil
	})
	if err != nil || twin != nil {
		back("the run has an approval already")
		return twin, cover, err
	}
	w.ended(old)
	w.emitRun("asked", s, fmt.Sprintf("run %s asks for one approval, %d: %s", s.Run, s.Approval, s.Title))
	return s, cover, nil
}

// ---- the text the human reads --------------------------------------------------------------------

// packs is where the language packs lie: a module runs in its own directory.
var packs = "locales"

func texts(locale string) (func(key string, vars ...string) string, error) {
	all := map[string]string{}
	for _, l := range []string{"en", locale} {
		raw, err := os.ReadFile(filepath.Join(packs, l+".json"))
		if err == nil {
			err = json.Unmarshal(raw, &all)
		}
		if err != nil && l == "en" {
			return nil, fmt.Errorf("the texts of an approval: %w", err)
		}
	}
	return func(key string, vars ...string) string {
		return strings.NewReplacer(vars...).Replace(all["module.worker."+key])
	}, nil
}

// span says a time in its largest whole unit.
func span(t func(string, ...string) string, seconds int) string {
	for _, u := range []struct {
		key       string
		size, min int
	}{{"run.days", 86400, 2}, {"run.hours", 3600, 1}, {"run.minutes", 60, 1}} {
		if seconds%u.size == 0 && seconds/u.size >= u.min {
			return t(u.key, "{n}", strconv.Itoa(seconds/u.size))
		}
	}
	return t("run.seconds", "{n}", strconv.Itoa(seconds))
}

// runText writes the request: first what it allows, in the human's language,
// with every step, then the exact commands.
func (w *Worker) runText(p RunPlan, steps []RunStep, cover []RunCover, sets map[string][]ToolServer) (title, detail string, err error) {
	t, err := texts(p.Locale)
	if err != nil {
		return "", "", err
	}
	place, jobs := map[string]string{}, strconv.Itoa(p.MaxJobs)
	for i, s := range p.Steps {
		place[s.ID] = strconv.Itoa(i+1) + ". " + s.Title + " [" + s.ID + "]"
	}
	// Steps that run alike are shown together.
	type kind struct {
		what  RunStep
		steps []string
	}
	var kinds []*kind
	for _, s := range steps {
		id := s.ID
		s.ID, s.Title = "", ""
		i := slices.IndexFunc(kinds, func(k *kind) bool { return reflect.DeepEqual(k.what, s) })
		if i < 0 {
			i, kinds = len(kinds), append(kinds, &kind{what: s})
		}
		kinds[i].steps = append(kinds[i].steps, id)
	}
	var b strings.Builder
	say := func(indent, key string, vars ...string) { b.WriteString(indent + t(key, vars...) + "\n") }
	say("", "run.intro", "{title}", p.Title, "{run}", p.Run, "{by}", w.Actor)
	b.WriteString("\n")
	say("", "run.gives")
	say("", "run.holds", "{time}", span(t, w.Cfg.Gate.RunMinutes*60), "{jobs}", jobs)
	say("", "run.only")
	say("", "run.ends")
	b.WriteString("\n")
	say("", "run.steps")
	for _, k := range kinds {
		s := k.what
		b.WriteString("\n")
		say("", "run.agent", "{agent}", s.Agent, "{model}", chosen(t, s.Model, s.Command, "--model"), "{effort}", chosen(t, s.Effort, s.Command, "--effort"), "{may}", t("ui.tier."+s.Tier))
		if s.Dir != "" {
			say("- ", "run.dir", "{dir}", shownPath(s.Dir))
		} else {
			say("- ", "run.dir.none")
		}
		if s.Tools != "" {
			names := []string{}
			for _, x := range sets[s.Tools] {
				names = append(names, x.Name)
			}
			say("- ", "run.tools", "{set}", s.Tools, "{names}", strings.Join(names, ", "))
		} else {
			say("- ", "run.tools.none")
		}
		say("- ", "run.lasts", "{time}", span(t, s.TimeoutSeconds))
		for _, id := range k.steps {
			b.WriteString("  " + place[id] + "\n")
		}
	}
	for _, x := range []struct{ cover, key string }{{coverNone, "run.free"}, {coverOwn, "run.own"}, {coverError, "run.error"}} {
		first := true
		for _, c := range cover {
			if c.Cover != x.cover {
				continue
			}
			if first {
				b.WriteString("\n")
				say("", x.key)
				first = false
			}
			b.WriteString("  " + place[c.ID])
			if c.Why != "" {
				b.WriteString(": " + c.Why)
			}
			b.WriteString("\n")
		}
	}
	b.WriteString("\n")
	say("", "run.prompts")
	b.WriteString("\n")
	say("", "run.exact")
	for _, k := range kinds {
		s := k.what
		cmd, _ := json.Marshal(s.Command)
		fmt.Fprintf(&b, "\n%s: agent %s (adapter %s, tier %s, from %s)\n%s\n", strings.Join(k.steps, ", "), s.Agent, s.Adapter, s.Tier, s.Source, cmd)
		if len(s.PassEnv) > 0 {
			fmt.Fprintf(&b, "environment: %s\n", strings.Join(s.PassEnv, ", "))
		}
		if s.Tools != "" {
			fmt.Fprintf(&b, "tools %s:\n%s", s.Tools, toolLines(sets[s.Tools]))
		}
	}
	return cleanLine(t("run.title", "{title}", p.Title, "{steps}", strconv.Itoa(len(steps)), "{jobs}", jobs), 200), b.String(), nil
}

// chosen says a model or an effort: the one the step names, or the agent's own,
// which its command shows when it has one.
func chosen(t func(string, ...string) string, own string, command []string, flag string) string {
	if own != "" {
		return own
	}
	if i := slices.Index(command, flag); i >= 0 && i+1 < len(command) {
		return t("run.default.is", "{value}", command[i+1])
	}
	return t("run.default")
}

// shownPath quotes a path that would not read as one line.
func shownPath(p string) string {
	if seen(p, len(p)) == p {
		return p
	}
	b, _ := json.Marshal(p)
	return string(b)
}

// ---- the human's answer, and the end ----------------------------------------------------------------

// endedRun is an approval that a store update ended, with what is left to do
// outside of the lock.
type endedRun struct {
	stamp   RunStamp
	waiting bool // approvals still has the request open
	jobs    []Job
}

// endRun ends the approval of a run and cancels the jobs that still wait under
// it. A job that runs goes on: it started while the approval held.
func (d *storeDoc) endRun(s *RunStamp, end, reason string) endedRun {
	e := endedRun{waiting: s.State == RunPending}
	s.State, s.Ended, s.End, s.Reason = RunEnded, now(), end, reason
	for i := range s.Steps { // approvals keeps the whole text
		s.Steps[i].Command, s.Steps[i].PassEnv = nil, nil
	}
	e.stamp = *s
	for _, x := range d.Jobs {
		if x.Run != "" && x.CoveredBy == s.Approval && x.State == StateQueued {
			x.State, x.Finished, x.StampEnded = StateCancelled, now(), true
			x.Error = fmt.Sprintf("the approval of run %s ended before this job started: %s", s.Run, reason)
			e.jobs = append(e.jobs, *x)
		}
	}
	return e
}

// pruneRuns drops the oldest ended ones past keepRunEnded.
func (d *storeDoc) pruneRuns() {
	over := -keepRunEnded
	for _, x := range d.RunStamps {
		if !x.live() {
			over++
		}
	}
	d.RunStamps = slices.DeleteFunc(d.RunStamps, func(x *RunStamp) bool {
		if x.live() || over <= 0 {
			return false
		}
		over--
		return true
	})
}

func (w *Worker) ended(list []endedRun) {
	for i := range list {
		e := &list[i]
		if e.waiting && slices.Contains([]string{endTaken, endReplaced, endOff}, e.stamp.End) {
			if err := w.Bus.approvalWithdraw(e.stamp.Approval, w.Cfg.Gate.Requester, e.stamp.Reason); err != nil {
				w.Logf("withdrawing approval %d: %v", e.stamp.Approval, err)
			}
		}
		w.emitRun("ended", &e.stamp, fmt.Sprintf("approval %d of run %s ended: %s", e.stamp.Approval, e.stamp.Run, e.stamp.Reason))
		for k := range e.jobs {
			j := &e.jobs[k]
			w.emit("cancelled", j, fmt.Sprintf("job %d for agent %s cancelled before it ran", j.ID, j.Agent), map[string]any{"error": j.Error})
			w.syncTask(j, "planned")
		}
	}
}

func (w *Worker) emitRun(action string, s *RunStamp, summary string) {
	p := map[string]any{"approval": s.Approval, "run": s.Run, "requested_by": s.RequestedBy, "state": s.State, "tier": s.Tier, "jobs": s.Jobs, "max_jobs": s.MaxJobs, "minutes": s.Minutes}
	for k, v := range map[string]string{"until": s.Until, "stamped_by": s.StampedBy, "end": s.End, "reason": s.Reason} {
		if v != "" {
			p[k] = v
		}
	}
	steps := []string{}
	for _, x := range s.Steps {
		steps = append(steps, x.ID)
	}
	p["steps"] = steps
	if err := w.Bus.Emit("run."+action, fmt.Sprintf("approval/%d", s.Approval), summary, p); err != nil {
		w.Logf("event worker.run.%s for approval %d: %v", action, s.Approval, err)
	}
}

// EndRuns takes approvals of runs back: the one with this number, or every one
// that the caller asked for its run. Anybody may, for it only takes a permission
// away.
func (w *Worker) EndRuns(approval int64, run, reason string) ([]RunStamp, error) {
	why := "taken back by " + w.Actor
	if reason = seen(reason, 300); reason != "" {
		why += ": " + reason
	}
	var list []endedRun
	err := w.Store.Update(func(d *storeDoc) (bool, error) {
		if approval != 0 {
			s := d.runStamp(approval)
			if s == nil {
				return false, fail(exitNotFound, "approval %d is not that of a run", approval)
			}
			if !s.live() {
				return false, fail(exitConflict, "approval %d ended already: %s", approval, s.Reason)
			}
			list = append(list, d.endRun(s, endTaken, why))
			return true, nil
		}
		for _, s := range d.RunStamps {
			if s.live() && s.RequestedBy == w.Actor && s.Run == run {
				list = append(list, d.endRun(s, endTaken, why))
			}
		}
		return len(list) > 0, nil
	})
	if err != nil {
		return nil, err
	}
	w.ended(list)
	out := []RunStamp{}
	for _, e := range list {
		out = append(out, e.stamp)
	}
	return out, nil
}

// RefreshRuns brings the approvals of runs up to date: one that the human gave
// starts to cover jobs, and one that was refused or whose time is over ends.
func (w *Worker) RefreshRuns() error {
	d, err := w.Store.Read()
	if err != nil {
		return err
	}
	var waiting []RunStamp
	for _, s := range d.RunStamps {
		switch {
		case !s.live():
		case w.runOff(s):
			err = errors.Join(err, w.endOne(s.Approval, endOff, "approvals of whole runs were turned off"))
		case s.State == RunPending:
			waiting = append(waiting, *s)
		case w.runOver(s, time.Now()):
			err = errors.Join(err, w.endOne(s.Approval, endTime, "its time is over"))
		}
	}
	for i := range waiting {
		err = errors.Join(err, w.settleRun(&waiting[i]))
	}
	return err
}

func (w *Worker) endOne(approval int64, end, reason string) error {
	var list []endedRun
	err := w.Store.Update(func(d *storeDoc) (bool, error) {
		s := d.runStamp(approval)
		if s == nil || !s.live() {
			return false, nil
		}
		list = append(list, d.endRun(s, end, reason))
		return true, nil
	})
	if err == nil {
		w.ended(list)
	}
	return err
}

// settleRun looks at what the human said about one request.
func (w *Worker) settleRun(s *RunStamp) error {
	req, stamps, err := w.Bus.approvalShow(s.Approval)
	var me *moduleError
	if errors.As(err, &me) && me.Code == "not_found" {
		return w.endOne(s.Approval, endLost, fmt.Sprintf("approval %d is gone", s.Approval))
	}
	if err != nil {
		return err
	}
	last := func(verdict string) (x approvalStamp) {
		for _, y := range stamps {
			if y.Verdict == verdict {
				x = y
			}
		}
		return x
	}
	switch req.State {
	case "approved":
		yes := last("approve")
		if yes.By == "policy" || yes.Actor == "" || yes.Actor == s.RequestedBy {
			_ = w.Bus.approvalWithdraw(s.Approval, w.Cfg.Gate.Requester, "a whole run needs the human")
			return w.endOne(s.Approval, endRefused, "it was not the human who approved it")
		}
		if err := w.Bus.approvalClaim(s.Approval, s.Tier, s.Digest, w.Cfg.Gate.Requester); err != nil {
			return err // looked at again in the next turn
		}
		return w.startRun(s.Approval, yes)
	case "claimed":
		// A worker claims it right before it writes that down, so one that stays
		// like this was lost on the way.
		if at, err := time.Parse(time.RFC3339, last("claim").At); err == nil && time.Since(at) < time.Minute {
			return nil
		}
		return w.endOne(s.Approval, endLost, "it was used up without covering anything")
	case "rejected":
		why := "refused"
		if said := seen(last("reject").Reason, 300); said != "" {
			why += ": " + said
		}
		return w.endOne(s.Approval, endRefused, why)
	case "withdrawn":
		return w.endOne(s.Approval, endRefused, "its request was withdrawn")
	case "expired":
		return w.endOne(s.Approval, endTime, "it was approved, but no worker took it up in time")
	}
	return nil
}

// startRun lets a claimed approval cover jobs, counted from the human's stamp.
func (w *Worker) startRun(approval int64, yes approvalStamp) error {
	var s *RunStamp
	err := w.Store.Update(func(d *storeDoc) (bool, error) {
		x := d.runStamp(approval)
		if x == nil || x.State != RunPending {
			return false, nil // taken back in the same moment
		}
		at, err := time.Parse(time.RFC3339, yes.At)
		if err != nil {
			at = time.Now().UTC()
		}
		x.State, x.StampedBy, x.Stamped = RunActive, yes.Actor, at.Format(time.RFC3339)
		x.Until = at.Add(time.Duration(x.Minutes) * time.Minute).Format(time.RFC3339)
		s = x
		return true, nil
	})
	if err == nil && s != nil {
		w.emitRun("stamped", s, fmt.Sprintf("approval %d covers run %s until %s, at most %d jobs: %s", s.Approval, s.Run, s.Until, s.MaxJobs, s.Title))
	}
	return err
}

// ---- the command -----------------------------------------------------------------------------------

func (c *cli) runstamp(args []string) error {
	usage := fail(exitUsage, "runstamp takes ask --stdin, show APPROVAL, list [--run RUN] or end (APPROVAL | --run RUN) [--reason TEXT]")
	if len(args) == 0 {
		return usage
	}
	f, pos, err := flags(args[1:], []string{"--run", "--reason"}, []string{"--stdin"})
	if err != nil {
		return err
	}
	_, byRun := f["--run"]
	switch {
	case args[0] == "ask" && len(pos) == 0 && len(f) == 1 && f["--stdin"] != "":
		p, err := readPlan(c.stdin)
		if err != nil {
			return err
		}
		s, cover, err := c.w.AskRun(p)
		if err != nil {
			return err
		}
		return c.print(map[string]any{"stamp": s, "steps": cover}, func() {
			if s == nil {
				fmt.Fprintf(c.out, "run %s needs no approval of its own\n", p.Run)
			} else {
				c.runLine(s)
			}
			for _, x := range cover {
				fmt.Fprintln(c.out, strings.TrimSpace(fmt.Sprintf("  step %s: %s %s", x.ID, x.Cover, x.Why)))
			}
		})
	case args[0] == "show" && len(pos) == 1 && len(f) == 0:
		id, err := parseID(pos[0])
		if err != nil {
			return err
		}
		d, err := c.w.Store.Read()
		if err != nil {
			return err
		}
		s := d.runStamp(id)
		if s == nil {
			return fail(exitNotFound, "approval %d is not that of a run", id)
		}
		return c.print(s, func() {
			c.runLine(s)
			for _, x := range s.Steps {
				fmt.Fprintln(c.out, strings.TrimSpace(fmt.Sprintf("  step %s: agent %s (%s) %s %s %s %s", x.ID, x.Agent, x.Tier, x.Model, x.Effort, x.Tools, x.Dir)))
			}
		})
	case args[0] == "list" && len(pos) == 0 && f["--reason"] == "" && f["--stdin"] == "":
		d, err := c.w.Store.Read()
		if err != nil {
			return err
		}
		list := []*RunStamp{}
		for _, s := range slices.Backward(d.RunStamps) {
			if !byRun || s.Run == f["--run"] {
				list = append(list, s)
			}
		}
		return c.print(list, func() {
			if len(list) == 0 {
				fmt.Fprintln(c.out, "no approvals of whole runs")
			}
			for _, s := range list {
				c.runLine(s)
			}
		})
	case args[0] == "end" && f["--stdin"] == "" && byRun != (len(pos) == 1) && len(pos) < 2:
		id := int64(0)
		if !byRun {
			if id, err = parseID(pos[0]); err != nil {
				return err
			}
		} else if !labelRe.MatchString(f["--run"]) {
			return usage
		}
		list, err := c.w.EndRuns(id, f["--run"], f["--reason"])
		if err != nil {
			return err
		}
		return c.print(map[string]any{"ended": list}, func() {
			if len(list) == 0 {
				fmt.Fprintln(c.out, "nothing to end")
			}
			for i := range list {
				c.runLine(&list[i])
			}
		})
	}
	return usage
}

func (c *cli) runLine(s *RunStamp) {
	line := fmt.Sprintf("approval %d: run %s of %s, %s, %d of %d jobs", s.Approval, s.Run, s.RequestedBy, s.State, s.Jobs, s.MaxJobs)
	switch s.State {
	case RunActive:
		line += ", until " + s.Until
	case RunEnded:
		line += ": " + s.Reason
	}
	fmt.Fprintf(c.out, "%s: %s\n", line, s.Title)
}
