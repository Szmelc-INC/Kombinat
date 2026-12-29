package dp

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Module is one run of the cli with its config, state and caller.
type Module struct {
	Cfg   Config
	Store Store
	Bus   *Bus
	Actor string
	Human bool
	Logf  func(string, ...any)
	// able asks modules.capabilities at most once in a run: a tick over many
	// dispatches must not wait for a slow module again and again.
	able func() (map[string]map[string]Able, error)
}

type event struct {
	Action  string
	Subject string
	Summary string
	Payload map[string]any
}

func (m *Module) emit(evs []event) {
	for _, e := range evs {
		if err := m.Bus.Emit(e); err != nil {
			m.Logf("event %s: %v", e.Action, err)
		}
	}
}

func short(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n] + "…"
}

// ---- the fleet --------------------------------------------------------------------------

// Snapshot reads the fleet: its agents and the allowance meter are required,
// who is busy and the statistics only add to the score. What the agents can do
// is read only when the work names capabilities.
func (m *Module) Snapshot(n Need) (Snapshot, error) {
	var s Snapshot
	if !m.Bus.Has() {
		return s, fail(exitConfig, "no module bus: run through kombinat with the grants (config/core.toml: modules.grants = [\"dispatcher:*\"])")
	}
	var ag struct {
		Agents []FleetAgent `json:"agents"`
	}
	if err := m.Bus.CallJSON(m.Cfg.Modules.Fleet, &ag, "agents", "--all"); err != nil {
		return s, fmt.Errorf("fleet agents: %w", err)
	}
	var me struct {
		Pools []FleetPool `json:"pools"`
	}
	if err := m.Bus.CallJSON(m.Cfg.Modules.Fleet, &me, "meter"); err != nil {
		return s, fmt.Errorf("fleet meter: %w", err)
	}
	s.Agents, s.Pools = ag.Agents, me.Pools
	if err := m.Bus.CallJSON(m.Cfg.Modules.Fleet, &s.Busy, "now"); err != nil {
		s.Notes = append(s.Notes, "no load: fleet now: "+short(err.Error(), 200))
	}
	var st struct {
		Agents []FleetStat `json:"agents"`
	}
	if err := m.Bus.CallJSON(m.Cfg.Modules.Fleet, &st, "stats", "--days", "14"); err != nil {
		s.Notes = append(s.Notes, "no success rates: fleet stats: "+short(err.Error(), 200))
	}
	s.Stats = st.Agents
	if name := m.Cfg.Modules.Quality; name != "" {
		q, err := m.quality(name)
		if err != nil {
			s.Notes = append(s.Notes, "no quality: "+short(err.Error(), 200))
		}
		s.Quality = q
	}
	if len(n.Can) > 0 {
		if m.able == nil {
			m.able = sync.OnceValues(m.capabilities)
		}
		s.Can, s.CanErr = m.able()
	}
	return s, nil
}

// capabilityWait bounds the question to modules.capabilities, which asks the
// fleet and the worker itself; the run has 30 s in all.
const capabilityWait = 10 * time.Second

// capabilities asks an optional module what each agent can do. An answer of
// another shape is an error: work that names a capability then goes to nobody.
func (m *Module) capabilities() (map[string]map[string]Able, error) {
	name := m.Cfg.Modules.Capabilities
	if name == "" {
		return nil, errors.New("modules.capabilities is not set")
	}
	var doc struct {
		Agents []struct {
			Agent        string `json:"agent"`
			Capabilities []struct {
				Capability string `json:"capability"`
				May        bool   `json:"may"`
				Why        string `json:"why"`
			} `json:"capabilities"`
		} `json:"agents"`
	}
	if err := m.Bus.within(capabilityWait).CallJSON(name, &doc, "table"); err != nil {
		return nil, err
	}
	if doc.Agents == nil {
		return nil, fmt.Errorf("%s: its answer holds no agents", name)
	}
	out := map[string]map[string]Able{}
	for _, a := range doc.Agents {
		if out[a.Agent] == nil {
			out[a.Agent] = map[string]Able{}
		}
		for _, v := range a.Capabilities {
			if old, seen := out[a.Agent][v.Capability]; !seen || old.May { // said twice, a no stands
				out[a.Agent][v.Capability] = Able{v.May, v.Why}
			}
		}
	}
	return out, nil
}

// qualityWait bounds the question to the optional module: one that hangs must
// not use up the 30 s of this run.
const qualityWait = 5 * time.Second

// quality asks an optional module for the quality of the agents, 0 to 1. An
// agent without a value, or with one outside that range, is left out.
func (m *Module) quality(module string) (map[string]float64, error) {
	var doc struct {
		Data struct {
			Agents []struct {
				Agent string   `json:"agent"`
				Value *float64 `json:"value"`
			} `json:"agents"`
		} `json:"data"`
	}
	if err := m.Bus.within(qualityWait).CallJSON(module, &doc, "quality"); err != nil {
		return nil, err
	}
	out := map[string]float64{}
	for _, a := range doc.Data.Agents {
		if a.Value != nil && *a.Value >= 0 && *a.Value <= 1 {
			out[a.Agent] = *a.Value
		}
	}
	return out, nil
}

// ---- the view callers see ------------------------------------------------------------------

// View is a dispatch as a caller sees it: the fields of a worker job (id,
// state, tier, error), so a module that queued at the worker can queue here.
// The id is the dispatch's and stays the same across retries on other agents.
type View struct {
	*Dispatch
	State string `json:"state"`
	Agent string `json:"agent,omitempty"`
	Job   int64  `json:"job,omitempty"`
	Tier  string `json:"tier,omitempty"`
	Error string `json:"error,omitempty"`
}

// ViewOf maps a dispatch to its caller view: waiting reads as queued, sent as its job's state.
func ViewOf(d *Dispatch) View {
	v := View{Dispatch: d, State: d.Status}
	if a := d.last(); a != nil {
		v.Agent, v.Job, v.Tier, v.Error = a.Agent, a.Job, a.Tier, a.Error
	}
	switch d.Status {
	case StWaiting:
		v.State = "queued"
	case StSent:
		v.State = d.last().JobState
	case StFailed, StCancelled:
		v.Error = d.Reason
	}
	return v
}

// ---- queueing ------------------------------------------------------------------------------

// Request is one piece of work to dispatch.
type Request struct {
	Agent    string // m.Cfg.Auto = the dispatcher picks; anything else = the caller chose it
	Title    string
	Prompt   string
	Need     Need
	Params   map[string]string
	Priority string
	Task     string
	Dir      string // a working directory the caller gave; the worker checks it and stamps every job
	Tools    string // a set of the worker's tools.servers; the worker stamps every such job
	Keep     bool   // save the conversation, so a later dispatch can go on with it
	Continue int64  // the dispatch whose conversation goes on
}

// continuable returns the dispatch whose conversation the caller may go on
// with. The worker sees one requester, module:dispatcher, for every caller, so
// whose conversation it is can only be checked here; what the worker checks
// itself (the job ran, the conversation and its directory are there) is left
// to it.
func (m *Module) continuable(doc *storeDoc, id int64, agent string) (*Dispatch, error) {
	d := doc.find(id)
	switch {
	case d == nil:
		return nil, fail(exitNotFound, "--continue: no dispatch %d", id)
	case d.RequestedBy != m.Actor:
		return nil, fail(exitDenied, "--continue: dispatch %d was queued by %s, and only its requester may continue it (you are %s)", id, d.RequestedBy, m.Actor)
	case !d.Keep:
		return nil, fail(exitConflict, "--continue: dispatch %d kept no conversation (it was queued without --keep-session)", id)
	case Open(d.Status):
		return nil, fail(exitConflict, "--continue: dispatch %d is not finished (%s)", id, d.Status)
	}
	a := d.last()
	if a == nil || a.Job == 0 {
		return nil, fail(exitConflict, "--continue: dispatch %d never ran, so there is nothing to continue", id)
	}
	if agent != m.Cfg.Auto && agent != a.Agent {
		return nil, fail(exitConflict, "--continue: dispatch %d ran agent %s, not %s", id, a.Agent, agent)
	}
	for _, x := range doc.Dispatches {
		if x.Continues != id {
			continue
		}
		if Open(x.Status) {
			return nil, fail(exitConflict, "--continue: dispatch %d continues dispatch %d already (%s)", x.ID, id, x.Status)
		}
		if x.Status == StDone {
			return nil, fail(exitConflict, "--continue: dispatch %d went on with this conversation after dispatch %d: continue dispatch %d", x.ID, id, x.ID)
		}
	}
	return d, nil
}

// Earlier is continuable for a caller that has not queued yet and wants to
// take over what the earlier dispatch had.
func (m *Module) Earlier(id int64, agent string) (Dispatch, error) {
	var out Dispatch
	err := m.Store.View(func(doc *storeDoc) error {
		d, err := m.continuable(doc, id, agent)
		if err == nil {
			out = *d
		}
		return err
	})
	return out, err
}

// Enqueue records the work and hands it to an agent at once when one can
// take it; otherwise it waits and is tried again by show and tick.
func (m *Module) Enqueue(r Request, now time.Time) (View, error) {
	if r.Need.Hold != "" {
		return View{}, fail(exitConflict, "not queued: %s", r.Need.Hold)
	}
	if !m.Bus.Has() {
		return View{}, fail(exitConfig, "no module bus: run through kombinat with the grants (config/core.toml: modules.grants = [\"dispatcher:*\"])")
	}
	var out View
	var evs []event
	err := m.Store.Update(func(doc *storeDoc) (bool, error) {
		d := &Dispatch{ID: doc.NextID, Title: r.Title, Status: StWaiting, Need: r.Need, Params: r.Params, Priority: r.Priority, Task: r.Task, Dir: r.Dir,
			PromptBytes: len(r.Prompt), Attempts: []Attempt{}, NextTry: stamp(now), RequestedBy: m.Actor, Created: stamp(now)}
		if r.Agent != m.Cfg.Auto {
			d.Forced = r.Agent
		}
		d.Tools, d.Keep = r.Tools, r.Keep || r.Continue != 0
		if r.Continue != 0 { // again under the lock: two callers may continue one dispatch at once
			prev, err := m.continuable(doc, r.Continue, r.Agent)
			if err != nil {
				return false, err
			}
			a := prev.last()
			d.Continues, d.Forced = prev.ID, a.Agent
			d.From = &Turn{Job: a.Job, Agent: a.Agent, Entry: a.Entry, Params: a.Params}
		}
		if err := m.Store.SaveOrder(d.ID, r.Prompt); err != nil {
			return false, err
		}
		doc.NextID++
		note := fmt.Sprintf("role %s, complexity %d, needs %s", d.Need.Role, d.Need.Complexity, d.Need.Needs)
		switch {
		case d.Continues != 0:
			note += fmt.Sprintf(", agent %s goes on with the conversation of dispatch %d (job %d)", d.Forced, d.Continues, d.From.Job)
		case d.Forced != "":
			note += ", agent " + d.Forced + " chosen by the caller"
		}
		if d.Dir != "" {
			note += ", in " + d.Dir
		}
		if d.Tools != "" {
			note += ", with tools " + d.Tools
		}
		if d.Keep && d.Continues == 0 {
			note += ", keeps its conversation"
		}
		if len(d.Need.Can) > 0 {
			note += ", can " + strings.Join(d.Need.Can, ", ")
		}
		d.step(now, m.Actor, "queue", note)
		doc.Dispatches = append(doc.Dispatches, d)
		evs = append(evs, dispEvent("dispatcher.queued", d, fmt.Sprintf("Queued dispatch %d %q (%s)", d.ID, short(d.Title, 80), note), nil))
		evs = append(evs, m.advance(d, now)...)
		if a := d.last(); d.Continues != 0 && d.Status == StFailed && a != nil && a.JobState == "refused" {
			// There is no other agent to try, so this is the caller's answer and nothing is kept.
			evs = nil
			return false, fail(exitConflict, "not queued: %s", d.Reason)
		}
		doc.trim(m.Cfg.Keep.Dispatches)
		out = ViewOf(d)
		return true, nil
	})
	m.emit(evs)
	return out, err
}

func dispEvent(action string, d *Dispatch, summary string, extra map[string]any) event {
	p := map[string]any{"dispatch": d.ID, "title": d.Title, "status": d.Status, "need": d.Need, "attempts": len(d.Attempts), "requested_by": d.RequestedBy}
	if d.Forced != "" {
		p["forced"] = d.Forced
	}
	if d.Dir != "" {
		p["dir"] = d.Dir
	}
	if d.Tools != "" {
		p["tools"] = d.Tools
	}
	if d.Keep {
		p["keep_session"] = true
	}
	if d.Continues != 0 {
		p["continues"] = d.Continues
	}
	for k, v := range extra {
		p[k] = v
	}
	return event{Action: action, Subject: "dispatch/" + strconv.FormatInt(d.ID, 10), Summary: summary, Payload: p}
}

// finish closes a dispatch for good and drops its work order.
func (m *Module) finish(d *Dispatch, now time.Time, status, reason string) {
	d.Status, d.Reason, d.Finished, d.NextTry = status, reason, stamp(now), ""
	m.Store.DropOrder(d.ID)
}

func (m *Module) canRetry(d *Dispatch) bool {
	return d.Forced == "" && d.tries() < m.Cfg.Retry.MaxAttempts
}

// advance moves one open dispatch on: reads its job at the worker, retries a
// failed one on another agent or a stronger model, and sends a waiting one when an agent can take
// it. Called under the store's lock; returns the events to emit.
func (m *Module) advance(d *Dispatch, now time.Time) []event {
	var evs []event
	for range m.Cfg.Retry.MaxAttempts + 2 {
		switch d.Status {
		case StSent:
			a := d.last()
			var j struct {
				ID    int64  `json:"id"`
				State string `json:"state"`
				Tier  string `json:"tier"`
				Error string `json:"error"`
				Limit bool   `json:"limit"`
				Until string `json:"limit_until"`
				Model string `json:"limit_model"`
			}
			if err := m.Bus.CallJSON(m.Cfg.Modules.Worker, &j, "show", strconv.FormatInt(a.Job, 10)); err != nil {
				var re *RunError
				if errors.As(err, &re) && re.Code == exitNotFound {
					// The worker no longer knows the job: nothing will ever finish it.
					why := fmt.Sprintf("job %d is gone at the worker", a.Job)
					a.JobState = "gone"
					m.finish(d, now, StFailed, why)
					d.step(now, m.Actor, "fail", why)
					return append(evs, dispEvent("dispatcher.failed", d, fmt.Sprintf("Dispatch %d failed: %s", d.ID, why),
						map[string]any{"agent": a.Agent, "job": a.Job, "reason": why}))
				}
				m.Logf("dispatch %d, job %d: %v", d.ID, a.Job, err)
				return evs
			}
			if j.State != a.JobState {
				a.JobState, a.Tier, d.Updated = j.State, j.Tier, stamp(now)
			}
			switch j.State {
			case "done":
				m.finish(d, now, StDone, "")
				d.step(now, m.Actor, "done", fmt.Sprintf("job %d at %s", a.Job, a.Agent))
				return append(evs, dispEvent("dispatcher.done", d, fmt.Sprintf("Dispatch %d done by %s (job %d)", d.ID, a.Agent, a.Job),
					map[string]any{"agent": a.Agent, "job": a.Job}))
			case "cancelled":
				a.Error = short(j.Error, 300)
				m.finish(d, now, StCancelled, "job "+strconv.FormatInt(a.Job, 10)+" was cancelled at the worker")
				d.step(now, m.Actor, "cancel", d.Reason)
				return append(evs, dispEvent("dispatcher.cancelled", d, fmt.Sprintf("Dispatch %d cancelled: %s", d.ID, d.Reason),
					map[string]any{"agent": a.Agent, "job": a.Job, "reason": d.Reason}))
			case "failed":
				a.Error = short(j.Error, 300)
				if j.Limit {
					if why := m.limited(d, a, j.Until, j.Model, now); why != "" {
						return append(evs, dispEvent("dispatcher.failed", d, fmt.Sprintf("Dispatch %d failed: %s", d.ID, short(why, 200)),
							map[string]any{"agent": a.Agent, "job": a.Job, "reason": why}))
					}
					continue
				}
				if !m.canRetry(d) {
					why := fmt.Sprintf("job %d at %s failed", a.Job, a.Agent)
					if a.Error != "" {
						why += ": " + a.Error
					}
					if d.Continues != 0 {
						why += " (the conversation belongs to this agent: no retry elsewhere)"
					} else if d.Forced != "" {
						why += " (the caller chose the agent: no retry elsewhere)"
					}
					m.finish(d, now, StFailed, why)
					d.step(now, m.Actor, "fail", why)
					return append(evs, dispEvent("dispatcher.failed", d, fmt.Sprintf("Dispatch %d failed: %s", d.ID, short(why, 200)),
						map[string]any{"agent": a.Agent, "job": a.Job, "reason": why}))
				}
				d.Status, d.NextTry = StWaiting, stamp(now)
				d.step(now, m.Actor, "retry", fmt.Sprintf("job %d at %s failed: %s", a.Job, a.Agent, a.Error))
				continue
			default:
				return evs
			}
		case StWaiting:
			if t, ok := parseStamp(d.NextTry); ok && now.Before(t) {
				return evs
			}
			ev, again := m.send(d, now)
			evs = append(evs, ev...)
			if !again {
				return evs
			}
		default:
			return evs
		}
	}
	return evs
}

// limited puts a dispatch whose job hit a usage limit back to waiting. The
// attempt is not a failure: it uses up no try and rules out no agent, also when
// the caller named that agent. A limit that never says when it resets, such as
// an empty credit balance, ends the dispatch after retry.max_postpones of them,
// with the reason returned.
func (m *Module) limited(d *Dispatch, a *Attempt, until, model string, now time.Time) string {
	a.JobState, a.LimitModel, a.LimitUntil = jobLimited, model, until
	if _, ok := parseStamp(until); !ok {
		a.LimitGuess = true
		a.LimitUntil = stamp(now.Add(time.Duration(m.Cfg.Retry.PostponeMinutes) * time.Minute))
	}
	guesses := 0
	for _, x := range d.Attempts {
		if x.LimitGuess {
			guesses++
		}
	}
	if guesses > m.Cfg.Retry.MaxPostpones {
		why := fmt.Sprintf("blocked: a usage limit stopped it %d times without a reset time: %s", guesses, a.Error)
		m.finish(d, now, StFailed, why)
		d.step(now, m.Actor, "fail", why)
		return why
	}
	d.Status, d.NextTry = StWaiting, stamp(now)
	d.step(now, m.Actor, "limit", fmt.Sprintf("job %d at %s hit a usage limit (until %s), no try used: %s", a.Job, a.Agent, a.LimitUntil, a.Error))
	return ""
}

// send picks an agent and queues the work there. again: the worker refused
// that agent and another may be tried at once.
func (m *Module) send(d *Dispatch, now time.Time) ([]event, bool) {
	prompt, err := m.Store.Order(d.ID)
	if err != nil {
		why := "the work order is gone: " + short(err.Error(), 200)
		m.finish(d, now, StFailed, why)
		d.step(now, m.Actor, "fail", why)
		return []event{dispEvent("dispatcher.failed", d, fmt.Sprintf("Dispatch %d failed: %s", d.ID, why), map[string]any{"reason": why})}, false
	}
	var exclude []string
	tried := map[string]int{}
	var limits []Limit
	for _, a := range d.Attempts {
		switch {
		case a.JobState == jobLimited:
			if t, ok := parseStamp(a.LimitUntil); ok && now.Before(t) {
				limits = append(limits, Limit{Pool: a.Pool, Model: a.LimitModel, Until: t})
			}
		case a.JobState == "refused" || a.EntryTier == 0 || d.Params["model"] != "":
			// Nothing about this agent would change: the worker refused it, or the caller fixed the model.
			exclude = append(exclude, a.Agent)
		default:
			tried[a.Agent] = max(tried[a.Agent], a.EntryTier)
		}
	}
	failed := d.tries()
	o := PickOpts{Forced: d.Forced, Exclude: exclude, Tried: tried, Limits: limits, Attempt: failed, Params: d.Params, Tools: d.Tools != "", Keep: d.Keep}
	if d.From != nil {
		o.Entry = d.From.Entry
	}
	snap, err := m.Snapshot(d.Need)
	var p Pick
	if err == nil {
		p, err = m.Cfg.Choose(snap, d.Need, o)
	}
	if err != nil {
		var until time.Time
		if nb := (*NobodyError)(nil); errors.As(err, &nb) {
			until = nb.Until
		}
		return m.postpone(d, now, err.Error(), until), false
	}
	// params are what differs from the agent's own; give is what the worker is
	// told. A continued job takes over the earlier job's values by itself, so
	// there only a change is given.
	params, give := map[string]string{}, map[string]string{}
	for _, a := range snap.Agents {
		if a.Name != p.Agent {
			continue
		}
		for k, own := range map[string]string{"model": a.Model, "effort": a.Effort} {
			v, was := p.Params[k], own
			if d.From != nil && d.From.Params[k] != "" {
				was = d.From.Params[k]
			}
			if v == "" {
				v = was
			}
			if v != own {
				params[k] = v
			}
			if v != was {
				give[k] = v
			}
		}
	}
	args := []string{"--json", "enqueue", p.Agent, "--stdin", "--title", d.Title}
	for _, k := range []string{"model", "effort"} {
		if v := give[k]; v != "" {
			args = append(args, "--"+k, v)
		}
	}
	if d.Priority != "" {
		args = append(args, "--priority", d.Priority)
	}
	if d.Task != "" {
		args = append(args, "--task", d.Task)
	}
	if d.Dir != "" {
		args = append(args, "--dir", d.Dir)
	}
	if d.Tools != "" {
		args = append(args, "--tools", d.Tools)
	}
	switch {
	case d.From != nil:
		from := d.From.Job
		if a := d.last(); a != nil && a.JobState == jobLimited && a.Job != 0 {
			from = a.Job // it took the conversation over before the limit stopped it
		}
		args = append(args, "--continue", strconv.FormatInt(from, 10))
	case d.Keep:
		args = append(args, "--keep-session")
	}
	at := Attempt{Agent: p.Agent, Entry: p.Entry, Pool: p.Pool, Params: params, Score: p.Score, Parts: p.Parts, Reason: p.Reason, At: stamp(now), EntryTier: p.Tier}
	out, err := m.Bus.RunCLI(m.Cfg.Modules.Worker, args, prompt)
	var job struct {
		ID    int64  `json:"id"`
		State string `json:"state"`
		Tier  string `json:"tier"`
	}
	if err == nil {
		if jerr := json.Unmarshal([]byte(out), &job); jerr != nil || job.ID == 0 {
			err = errors.New("the worker's answer to enqueue holds no job")
		}
	}
	var re *RunError
	if err != nil && !errors.As(err, &re) {
		// The bus itself failed: nothing was queued, try again later.
		return m.postpone(d, now, "worker: "+err.Error(), time.Time{}), false
	}
	if err != nil {
		at.JobState, at.Error = "refused", short(re.Msg, 300)
		d.Attempts = append(d.Attempts, at)
		d.step(now, m.Actor, "refused", fmt.Sprintf("the worker refused %s: %s", p.Agent, at.Error))
		if !askRefusal(d, re) && m.canRetry(d) {
			return nil, true
		}
		why := fmt.Sprintf("the worker refused %s: %s", p.Agent, at.Error)
		m.finish(d, now, StFailed, why)
		d.step(now, m.Actor, "fail", why)
		return []event{dispEvent("dispatcher.failed", d, fmt.Sprintf("Dispatch %d failed: %s", d.ID, short(why, 200)),
			map[string]any{"agent": p.Agent, "reason": why})}, false
	}
	at.Job, at.JobState, at.Tier = job.ID, job.State, job.Tier
	d.Attempts = append(d.Attempts, at)
	d.Status, d.Reason, d.NextTry, d.Postpones = StSent, "", "", 0
	d.step(now, m.Actor, "send", fmt.Sprintf("job %d at %s: %s", job.ID, p.Agent, p.Reason))
	return []event{dispEvent("dispatcher.sent", d, fmt.Sprintf("Sent dispatch %d %q to %s as job %d (attempt %d, score %g)", d.ID, short(d.Title, 80), p.Agent, job.ID, d.tries(), p.Score),
		map[string]any{"agent": p.Agent, "entry": p.Entry, "pool": p.Pool, "params": params, "score": p.Score, "parts": p.Parts,
			"required_tier": p.Required, "reason": p.Reason, "job": job.ID, "job_state": job.State, "attempt": d.tries()})}, false
}

// limitCheck is the longest a dispatch waits for a limit's reset without another look.
const limitCheck = 6 * time.Hour

// postpone: nobody can take it now; try again later, or fail after
// retry.max_postpones. When an agent waits only for a usage limit, until is its
// reset: the dispatch waits for that, and the wait does not count.
func (m *Module) postpone(d *Dispatch, now time.Time, why string, until time.Time) []event {
	why = short(why, 600)
	if until.After(now) {
		next := until.Add(time.Minute) // the reset is given to the minute
		if next.After(now.Add(limitCheck)) {
			next = now.Add(limitCheck)
		}
		d.Reason, d.NextTry = why, stamp(next)
		d.step(now, m.Actor, "postpone", "until the limit resets at "+stamp(until)+": "+why)
		return []event{dispEvent("dispatcher.postponed", d, fmt.Sprintf("Dispatch %d waits for a usage limit to reset at %s", d.ID, stamp(until)),
			map[string]any{"reason": why, "next_try": d.NextTry, "postpones": d.Postpones, "limit_until": stamp(until)})}
	}
	d.Postpones++
	if d.Postpones > m.Cfg.Retry.MaxPostpones {
		reason := fmt.Sprintf("blocked after %d tries: %s", d.Postpones, why)
		m.finish(d, now, StFailed, reason)
		d.step(now, m.Actor, "fail", reason)
		return []event{dispEvent("dispatcher.failed", d, fmt.Sprintf("Dispatch %d failed: %s", d.ID, short(reason, 200)), map[string]any{"reason": reason})}
	}
	next := now.Add(time.Duration(m.Cfg.Retry.PostponeMinutes) * time.Minute)
	d.Reason, d.NextTry = why, stamp(next)
	d.step(now, m.Actor, "postpone", why)
	return []event{dispEvent("dispatcher.postponed", d, fmt.Sprintf("Dispatch %d waits until %s: %s", d.ID, d.NextTry, short(why, 200)),
		map[string]any{"reason": why, "next_try": d.NextTry, "postpones": d.Postpones})}
}

// ---- following and the human's hands -------------------------------------------------------

// Show advances one dispatch and returns it.
func (m *Module) Show(id int64, now time.Time) (View, error) {
	var out View
	var evs []event
	err := m.Store.Update(func(doc *storeDoc) (bool, error) {
		d := doc.find(id)
		if d == nil {
			return false, fail(exitNotFound, "no dispatch %d", id)
		}
		before, _ := json.Marshal(d)
		if Open(d.Status) && m.Bus.Has() {
			evs = m.advance(d, now)
		}
		after, _ := json.Marshal(d)
		out = ViewOf(d)
		return string(before) != string(after), nil
	})
	m.emit(evs)
	return out, err
}

// TickResult is what one pass over the open dispatches did.
type TickResult struct {
	Checked int      `json:"checked"`
	Changed []int64  `json:"changed"`
	Events  []string `json:"events"`
}

// Tick advances every open dispatch that is due.
func (m *Module) Tick(now time.Time) (TickResult, error) {
	res := TickResult{Changed: []int64{}, Events: []string{}}
	if !m.Bus.Has() {
		return res, fail(exitConfig, "no module bus: tick needs the grant modules.call (config/core.toml: modules.grants = [\"dispatcher:*\"])")
	}
	var evs []event
	err := m.Store.Update(func(doc *storeDoc) (bool, error) {
		changed := false
		for _, d := range doc.Dispatches {
			if !Open(d.Status) {
				continue
			}
			res.Checked++
			before, _ := json.Marshal(d)
			ev := m.advance(d, now)
			after, _ := json.Marshal(d)
			if string(before) != string(after) {
				changed = true
				res.Changed = append(res.Changed, d.ID)
			}
			evs = append(evs, ev...)
		}
		return changed, nil
	})
	for _, e := range evs {
		res.Events = append(res.Events, e.Summary)
	}
	m.emit(evs)
	return res, err
}

// Cancel takes an open dispatch off for good; a job in flight is cancelled at the worker first.
func (m *Module) Cancel(id int64, reason string, now time.Time) (View, error) {
	var out View
	var evs []event
	err := m.Store.Update(func(doc *storeDoc) (bool, error) {
		d := doc.find(id)
		if d == nil {
			return false, fail(exitNotFound, "no dispatch %d", id)
		}
		if !m.Human && m.Actor != d.RequestedBy {
			return false, fail(exitDenied, "cancel is the human's or the caller's that queued it (%s): %s may not", d.RequestedBy, m.Actor)
		}
		if !Open(d.Status) {
			return false, fail(exitConflict, "dispatch %d is %s already", id, d.Status)
		}
		if d.Status == StSent {
			a := d.last()
			args := []string{"--json", "cancel", strconv.FormatInt(a.Job, 10)}
			if reason != "" {
				args = append(args, "--reason", reason)
			}
			if _, err := m.Bus.RunCLI(m.Cfg.Modules.Worker, args, ""); err != nil {
				return false, fail(exitConflict, "job %d at the worker: %v", a.Job, err)
			}
			a.JobState = "cancelled"
		}
		why := "cancelled by " + m.Actor
		if reason != "" {
			why += ": " + reason
		}
		m.finish(d, now, StCancelled, why)
		d.step(now, m.Actor, "cancel", reason)
		evs = append(evs, dispEvent("dispatcher.cancelled", d, fmt.Sprintf("Dispatch %d cancelled: %s", d.ID, why), map[string]any{"reason": why}))
		out = ViewOf(d)
		return true, nil
	})
	m.emit(evs)
	return out, err
}

// askRefusal reports whether the worker refused what the dispatch asks for, not
// the agent: its directory (workdir.actors, workdir.roots, the guarded Kombinat
// root, the path itself), its tools (tools.actors, no such set, a server whose
// program is missing) or a flag that an older worker does not know. Another
// agent would meet it the same way, so it ends the dispatch instead of trying
// every agent.
func askRefusal(d *Dispatch, re *RunError) bool {
	if re.Code != exitUsage && re.Code != exitConfig {
		return false
	}
	_, msg, ok := strings.Cut(re.Msg, ": ") // the worker prints "worker: ERROR"
	if !ok {
		msg = re.Msg
	}
	starts := func(asked bool, prefixes ...string) bool {
		return asked && slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(msg, p) })
	}
	return starts(d.Dir != "", "--dir", "workdir.") || starts(d.Tools != "", "--tools", "tools.") || starts(true, "unknown flag --")
}
