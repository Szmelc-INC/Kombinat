package fl

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// job is the part of a worker job the fleet reads.
type job struct {
	ID          int64      `json:"id"`
	Agent       string     `json:"agent"`
	Adapter     string     `json:"adapter"`
	State       string     `json:"state"`
	RequestedBy string     `json:"requested_by"`
	Approval    int64      `json:"approval"`
	StartedAt   *time.Time `json:"started_at"`
	Error       string     `json:"error"`
	Limit       bool       `json:"limit"` // a usage limit stopped it
}

func (f *Fleet) worker(args ...string) (string, error) {
	out, err := f.Bus.RunCLI("worker", append([]string{"--json"}, args...))
	var re *RunError
	if errors.As(err, &re) {
		switch re.Code {
		case exitNotFound:
			return out, fail(exitNotFound, "worker: %s", re.Msg)
		case exitConflict:
			return out, fail(exitConflict, "worker: %s", re.Msg)
		case exitUsage:
			return out, fail(exitUsage, "worker: %s", re.Msg)
		case exitConfig:
			return out, fail(exitConfig, "worker: %s", re.Msg)
		}
	}
	return out, err
}

// ---- probes -------------------------------------------------------------------------

// Probe is one check of an agent, run as a worker job.
type Probe struct {
	ID          int64     `json:"id"`
	Agent       string    `json:"agent"`
	Check       string    `json:"check"`
	Job         int64     `json:"job"`
	RequestedBy string    `json:"requested_by"`
	At          time.Time `json:"at"`
	Verdict     string    `json:"verdict"`
	Error       string    `json:"error,omitempty"`
	CheckedAt   time.Time `json:"checked_at,omitzero"`
}

// Verdicts of a probe: pending (the job has not finished), ready (the answer
// holds probe.expect), answered (it answered something else), failed, cancelled;
// for a write or network check yes, no and unknown in place of ready, answered
// and failed.
var Verdicts = []string{"pending", "ready", "answered", "failed", "cancelled", "yes", "no", "unknown"}

type probeFile struct {
	Next   int64   `json:"next"`
	Probes []Probe `json:"probes"`
}

// readProbes reads the kept probes; one kept before 0.5.0 names no check.
func (f *Fleet) readProbes(pf *probeFile) error {
	err := f.readJSON("probes.json", pf)
	for i := range pf.Probes {
		if pf.Probes[i].Check == "" {
			pf.Probes[i].Check = checkAnswer
		}
	}
	return err
}

// StartProbe queues the prompt of a check for an agent of the registry through
// the worker; a gated tier waits for a stamp there like any other job.
func (f *Fleet) StartProbe(name, check string) (Probe, error) {
	a, err := f.Find(name)
	if err != nil {
		return Probe{}, err
	}
	if a.isProbe() {
		return Probe{}, fail(exitUsage, "%s is a probe itself", name)
	}
	runs, prompt, title := a.Name, f.Cfg.Probe.Prompt, "fleet probe: "+a.Name
	if check != checkAnswer {
		runs, title = probeName(check, a.Name), "fleet "+check+" probe: "+a.Name
		prompt = f.Cfg.Probe.WritePrompt
		if check == checkNetwork {
			prompt = f.Cfg.Probe.NetworkPrompt
		}
		if p, err := f.Find(runs); err != nil {
			return Probe{}, err
		} else if !p.isProbe() {
			return Probe{}, fail(exitConflict, "an agent named %s hides this probe of %s", runs, a.Name)
		}
	}
	out, err := f.worker("enqueue", runs, "--prompt", prompt, "--title", title)
	if err != nil {
		return Probe{}, err
	}
	var j job
	if err := json.Unmarshal([]byte(out), &j); err != nil || j.ID == 0 {
		return Probe{}, fmt.Errorf("worker enqueue: unexpected answer %q", lastLine(out))
	}
	var p Probe
	err = f.locked(func() error {
		var pf probeFile
		if err := f.readProbes(&pf); err != nil {
			return err
		}
		pf.Next++
		p = Probe{ID: pf.Next, Agent: a.Name, Check: check, Job: j.ID, RequestedBy: f.Actor, At: time.Now().UTC(), Verdict: "pending"}
		pf.Probes = append(pf.Probes, p)
		if over := len(pf.Probes) - f.Cfg.Probe.Keep; over > 0 {
			pf.Probes = pf.Probes[over:]
		}
		return f.writeJSON("probes.json", pf)
	})
	if err != nil {
		return p, err
	}
	f.emit("probe.requested", p, fmt.Sprintf("%s probe %d of %s queued as job %d (%s)", p.Check, p.ID, p.Agent, p.Job, j.State),
		map[string]any{"probe": p.ID, "agent": p.Agent, "check": p.Check, "job": p.Job, "state": j.State, "requested_by": p.RequestedBy})
	return p, nil
}

// Probes refreshes the verdicts of pending probes from the worker and lists
// the newest limit probes, newest first.
func (f *Fleet) Probes(limit int) ([]Probe, error) {
	var pf probeFile
	if err := f.readProbes(&pf); err != nil {
		return nil, err
	}
	changed := map[int64]Probe{}
	for _, p := range pf.Probes {
		if p.Verdict != "pending" {
			continue
		}
		read := f.verdict
		if p.Check != checkAnswer {
			read = func(id int64) (string, string, error) { return f.seenVerdict(p.Check, id) }
		}
		v, msg, err := read(p.Job)
		if err != nil {
			return nil, err
		}
		if v != "pending" {
			p.Verdict, p.Error, p.CheckedAt = v, msg, time.Now().UTC()
			changed[p.ID] = p
		}
	}
	if len(changed) > 0 {
		err := f.locked(func() error {
			var cur probeFile
			if err := f.readProbes(&cur); err != nil {
				return err
			}
			for i, p := range cur.Probes {
				if c, ok := changed[p.ID]; ok && p.Verdict == "pending" {
					cur.Probes[i] = c
				} else {
					delete(changed, p.ID)
				}
			}
			pf = cur
			return f.writeJSON("probes.json", cur)
		})
		if err != nil {
			return nil, err
		}
		ids := make([]int64, 0, len(changed))
		for id := range changed {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		for _, id := range ids {
			p := changed[id]
			f.emit("probe.checked", p, fmt.Sprintf("%s probe %d of %s: %s", p.Check, p.ID, p.Agent, p.Verdict),
				map[string]any{"probe": p.ID, "agent": p.Agent, "check": p.Check, "job": p.Job, "verdict": p.Verdict, "error": p.Error})
		}
	}
	out := []Probe{}
	for i := len(pf.Probes) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, pf.Probes[i])
	}
	return out, nil
}

// verdict reads one probe job from the worker. The answer itself is only
// compared with probe.expect, never printed or kept.
func (f *Fleet) verdict(id int64) (string, string, error) {
	out, err := f.worker("show", strconv.FormatInt(id, 10))
	var fl failure
	if errors.As(err, &fl) && fl.code == exitNotFound {
		return "failed", "the worker no longer keeps the job", nil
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
		if j.Limit { // says nothing about the agent
			return "unknown", trim(j.Error, 300), nil
		}
		return "failed", trim(j.Error, 300), nil
	case "cancelled":
		return "cancelled", "", nil
	case "done":
	default:
		return "pending", "", nil
	}
	out, err = f.worker("output", strconv.FormatInt(id, 10))
	if err != nil {
		return "", "", err
	}
	var doc struct {
		Output string `json:"output"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		return "", "", fmt.Errorf("worker output: %v", err)
	}
	if strings.Contains(strings.ToLower(doc.Output), strings.ToLower(f.Cfg.Probe.Expect)) {
		return "ready", "", nil
	}
	return "answered", "the answer does not hold " + strconv.Quote(f.Cfg.Probe.Expect), nil
}

func trim(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// ---- statistics ---------------------------------------------------------------------

// Stat is what the worker's events say about one agent.
type Stat struct {
	Agent      string    `json:"agent"`
	Enqueued   int       `json:"enqueued"`
	Done       int       `json:"done"`
	Failed     int       `json:"failed"`
	Abandoned  int       `json:"abandoned"`
	Limited    int       `json:"limited"` // stopped by a usage limit: no failure of the agent
	Cancelled  int       `json:"cancelled"`
	Success    *float64  `json:"success"`
	AvgWallMS  int64     `json:"avg_wall_ms"`
	LastAt     time.Time `json:"last_at,omitzero"`
	LastState  string    `json:"last_state,omitempty"`
	LastError  string    `json:"last_error,omitempty"`
	LastProbe  string    `json:"last_probe,omitempty"`
	CanWrite   string    `json:"can_write,omitempty"`   // the latest write probe
	CanNetwork string    `json:"can_network,omitempty"` // the latest network probe
	InRegistry bool      `json:"in_registry"`
	wallSum    int64
}

// StatsDoc is the statistics over a window.
type StatsDoc struct {
	Since     time.Time `json:"since"`
	Events    int       `json:"events"`
	Truncated bool      `json:"truncated"`
	Agents    []*Stat   `json:"agents"`
}

func str(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

func num(m map[string]any, k string) int64 {
	n, _ := m[k].(float64)
	return int64(n)
}

// Stats counts the worker.* events of the last days per agent.
func (f *Fleet) Stats(days int) (StatsDoc, error) {
	since := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
	evs, cut, err := f.Bus.EventsSince("worker", since, f.Cfg.Stats.MaxEvents)
	if err != nil {
		return StatsDoc{}, err
	}
	reg, _, err := f.Registry()
	if err != nil {
		return StatsDoc{}, err
	}
	by := map[string]*Stat{}
	get := func(name string) *Stat {
		if by[name] == nil {
			by[name] = &Stat{Agent: name}
		}
		return by[name]
	}
	for _, a := range reg {
		get(a.Name).InRegistry = true
	}
	// Newest first: the first terminal event seen is the latest one.
	for _, e := range evs {
		name := str(e.Payload, "agent")
		if name == "" {
			continue
		}
		// A capability probe's outcome says nothing about the agent's work.
		if _, base, ok := probeBase(name); ok && by[name] == nil && by[base] != nil {
			continue
		}
		s := get(name)
		kind := strings.TrimPrefix(e.Action, "worker.")
		switch kind {
		case "enqueued":
			s.Enqueued++
			continue
		case "done":
			s.Done++
			s.wallSum += num(e.Payload, "wall_ms")
		case "limited":
			s.Limited++
			continue
		case "failed":
			if hit, _ := e.Payload["limit"].(bool); hit {
				s.Limited++
				continue
			}
			s.Failed++
			if b, _ := e.Payload["abandoned"].(bool); b {
				s.Abandoned++
			}
		case "cancelled":
			s.Cancelled++
		default:
			continue
		}
		if s.LastAt.IsZero() {
			s.LastAt, s.LastState = e.TS, kind
			if kind == "failed" {
				s.LastError = trim(str(e.Payload, "error"), 200)
			}
		}
	}
	var pf probeFile
	if f.Data != "" {
		if err := f.readProbes(&pf); err != nil {
			return StatsDoc{}, err
		}
	}
	for _, p := range pf.Probes {
		switch s := get(p.Agent); p.Check {
		case checkWrite:
			s.CanWrite = p.Verdict
		case checkNetwork:
			s.CanNetwork = p.Verdict
		default:
			s.LastProbe = p.Verdict
		}
	}
	doc := StatsDoc{Since: since.UTC(), Events: len(evs), Truncated: cut, Agents: []*Stat{}}
	for _, s := range by {
		if n := s.Done + s.Failed; n > 0 {
			r := float64(s.Done) / float64(n)
			s.Success = &r
		}
		if s.Done > 0 {
			s.AvgWallMS = s.wallSum / int64(s.Done)
		}
		doc.Agents = append(doc.Agents, s)
	}
	sort.Slice(doc.Agents, func(i, j int) bool { return doc.Agents[i].Agent < doc.Agents[j].Agent })
	return doc, nil
}

// ---- allowance meter ----------------------------------------------------------------

// Pool is what one pool (agents sharing a limit) has left.
type Pool struct {
	Pool          string    `json:"pool"`
	Agents        []string  `json:"agents"`
	State         string    `json:"state"`
	Why           string    `json:"why,omitempty"`
	Hour          int       `json:"hour"`
	Day           int       `json:"day"`
	PerHour       int       `json:"per_hour"`
	PerDay        int       `json:"per_day"`
	Headroom      *float64  `json:"headroom"`
	CooldownUntil time.Time `json:"cooldown_until,omitzero"`
	// ModelsOut are models with a limit of their own that a job hit, with the
	// time it resets; the rest of the pool goes on.
	ModelsOut map[string]time.Time `json:"models_out,omitempty"`
	// Usage is there only for a pool of meter.usage.
	Usage []Window `json:"usage,omitempty"`
}

// Meter reads the last 24 hours of worker events: jobs queued per pool
// against meter.caps, and a rest after a job hit a usage limit: until its reset
// when the worker knows it, else for meter.cooldown_minutes; a
// pool of meter.usage also gets its subscription's usage windows. It only
// reports; it blocks nothing.
func (f *Fleet) Meter() ([]Pool, bool, error) {
	now := time.Now()
	evs, cut, err := f.Bus.EventsSince("worker", now.Add(-24*time.Hour), f.Cfg.Stats.MaxEvents)
	if err != nil {
		return nil, false, err
	}
	reg, _, err := f.Registry()
	if err != nil {
		return nil, false, err
	}
	pools := map[string]*Pool{}
	get := func(name string) *Pool {
		if pools[name] == nil {
			k := f.Cfg.CapOf(name)
			pools[name] = &Pool{Pool: name, Agents: []string{}, PerHour: k.PerHour, PerDay: k.PerDay}
		}
		return pools[name]
	}
	for _, a := range reg {
		p := get(a.Pool)
		p.Agents = append(p.Agents, a.Name)
	}
	for name := range f.Cfg.usage {
		get(name) // listed even without an agent, so a misspelt pool shows
	}
	cool := time.Duration(f.Cfg.Meter.CooldownMinutes) * time.Minute
	for _, e := range evs {
		pool := str(e.Payload, "adapter")
		if pool == "" {
			continue
		}
		p := get(pool)
		switch e.Action {
		case "worker.enqueued":
			p.Day++
			if e.TS.After(now.Add(-time.Hour)) {
				p.Hour++
			}
		case "worker.failed", "worker.limited":
			hit, said := e.Payload["limit"].(bool)
			if !said {
				hit = f.Cfg.limitRe.MatchString(str(e.Payload, "error")) // an older worker
			}
			if !hit {
				continue
			}
			until, err := time.Parse(time.RFC3339, str(e.Payload, "limit_until"))
			if err != nil {
				if cool == 0 {
					continue
				}
				until = e.TS.Add(cool)
			}
			model := str(e.Payload, "limit_model")
			switch {
			case !until.After(now):
			case model != "":
				if p.ModelsOut == nil {
					p.ModelsOut = map[string]time.Time{}
				}
				if until.After(p.ModelsOut[model]) {
					p.ModelsOut[model] = until.UTC()
				}
			case until.After(p.CooldownUntil):
				p.CooldownUntil = until.UTC()
			}
		}
	}
	out := []Pool{}
	for _, p := range pools {
		var why []string
		head := 1.0
		capped := false
		for _, c := range []struct {
			used, cap int
			span      string
		}{{p.Hour, p.PerHour, "the last hour"}, {p.Day, p.PerDay, "the last 24 h"}} {
			if c.cap == 0 {
				continue
			}
			capped = true
			left := float64(c.cap-c.used) / float64(c.cap)
			head = min(head, max(0, left))
			if c.used >= c.cap {
				why = append(why, fmt.Sprintf("%d of %d jobs in %s", c.used, c.cap, c.span))
			}
		}
		capHead := head
		var notes []string
		p.Usage = f.usageWindows(p.Pool, now)
		tight := false
		for _, w := range p.Usage {
			head = min(head, w.headroom())
			switch {
			case w.Blocks:
				why = append(why, w.text(now))
			case w.State != "fresh":
				notes = append(notes, w.text(now))
			case 1-w.headroom() >= f.Cfg.Meter.LowRatio:
				tight = true
				notes = append(notes, w.text(now))
			}
		}
		for _, m := range slices.Sorted(maps.Keys(p.ModelsOut)) {
			notes = append(notes, fmt.Sprintf("%s is out until %s", m, p.ModelsOut[m].Format("2006-01-02 15:04 UTC")))
		}
		if len(p.Usage) > 0 && len(p.Agents) == 0 {
			notes = append(notes, "no agent of the registry is in this pool")
		}
		if capped || len(p.Usage) > 0 {
			h := head
			p.Headroom = &h
		}
		switch {
		case !p.CooldownUntil.IsZero():
			p.State = "out"
			why = append(why, "a job hit a usage limit; resting until "+p.CooldownUntil.Format("2006-01-02 15:04 UTC"))
		case len(why) > 0:
			p.State = "out"
		case capped && 1-capHead >= f.Cfg.Meter.LowRatio:
			p.State = "low"
			why = append(why, fmt.Sprintf("%.0f%% of a cap used", (1-capHead)*100))
		case tight:
			p.State = "low"
		default:
			p.State = "ok"
		}
		p.Why = strings.Join(append(why, notes...), "; ")
		sort.Strings(p.Agents)
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Pool < out[j].Pool })
	return out, cut, nil
}

// ---- who works now ------------------------------------------------------------------

// Busy is one agent with work at the worker.
type Busy struct {
	Agent        string     `json:"agent"`
	Running      []int64    `json:"running"`
	Queued       int        `json:"queued"`
	WaitingStamp int        `json:"waiting_stamp"`
	Since        *time.Time `json:"since,omitempty"`
	InRegistry   bool       `json:"in_registry"`
}

// Now lists every agent with a running, queued or stamp-waiting job.
func (f *Fleet) Now() ([]Busy, error) {
	reg, _, err := f.Registry()
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, a := range reg {
		known[a.Name] = true
	}
	by := map[string]*Busy{}
	for _, st := range []string{"running", "queued", "pending_approval"} {
		out, err := f.worker("list", "--state", st, "--limit", "10000")
		if err != nil {
			return nil, err
		}
		var jobs []job
		if err := json.Unmarshal([]byte(out), &jobs); err != nil {
			return nil, fmt.Errorf("worker list: %v", err)
		}
		for _, j := range jobs {
			b := by[j.Agent]
			if b == nil {
				b = &Busy{Agent: j.Agent, Running: []int64{}, InRegistry: known[j.Agent]}
				by[j.Agent] = b
			}
			switch st {
			case "running":
				b.Running = append(b.Running, j.ID)
				if j.StartedAt != nil && (b.Since == nil || j.StartedAt.Before(*b.Since)) {
					b.Since = j.StartedAt
				}
			case "queued":
				b.Queued++
			default:
				b.WaitingStamp++
			}
		}
	}
	out := []Busy{}
	for _, b := range by {
		sort.Slice(b.Running, func(i, j int) bool { return b.Running[i] < b.Running[j] })
		out = append(out, *b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Agent < out[j].Agent })
	return out, nil
}

func (f *Fleet) emit(action string, p Probe, summary string, payload map[string]any) {
	if err := f.Bus.Emit(action, "agent/"+p.Agent, summary, payload); err != nil {
		f.Logf("event %s: %v", action, err)
	}
}
