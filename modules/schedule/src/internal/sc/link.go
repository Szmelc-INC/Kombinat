package sc

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// How far the proposal of a sent slot was told about its work
// (DECISIONS.md 72). Slots finished before this existed have none and are
// left alone.
const (
	LinkDue    = "due"    // sent, the proposal does not know yet
	LinkTaken  = "taken"  // the proposal is taken
	LinkClosed = "closed" // the proposal knows the outcome
	LinkLost   = "lost"   // the human changed the proposal meanwhile; it is left as it is
)

// waitsVerdict: the job ended without an error and modules.evaluations has
// not settled it yet, so the proposal stays taken.
const waitsVerdict = "verdict"

// evaluation is what the evaluations module says of one job.
type evaluation struct {
	Job     int64  `json:"job"`
	State   string `json:"state"`
	Verdict string `json:"verdict"`
	By      string `json:"by"`
}

// verdicts asks modules.evaluations once for its newest evaluations.
func (m *Module) verdicts() (map[int64]evaluation, error) {
	var doc struct {
		Data struct {
			Evaluations []evaluation `json:"evaluations"`
		} `json:"data"`
	}
	if err := m.Bus.CallJSON(m.Cfg.Modules.Evaluations, &doc, "list", "--limit", "500"); err != nil {
		return nil, err
	}
	out := map[int64]evaluation{}
	for _, e := range doc.Data.Evaluations {
		if e.State == "settled" {
			out[e.Job] = e
		}
	}
	return out, nil
}

// fixes is what a verdict asks for; without an answer the verdict stands alone.
func (m *Module) fixes(job int64) string {
	var doc struct {
		Data struct {
			Evaluation struct {
				Fixes []string `json:"fixes"`
			} `json:"evaluation"`
		} `json:"data"`
	}
	if err := m.Bus.CallJSON(m.Cfg.Modules.Evaluations, &doc, "show", strconv.FormatInt(job, 10)); err != nil {
		return ""
	}
	return strings.Join(doc.Data.Evaluation.Fixes, "; ")
}

// report is what the proposal is to be told of a slot: state "" for nothing.
type report struct{ state, checkedBy, note, waits string }

// judge decides what a slot's proposal is told. A job that ended is no proof
// of finished work: with modules.evaluations only its verdict pass is done.
func judge(s *Slot, evaluations bool, verdict map[int64]evaluation) report {
	due := report{}
	if s.Link == LinkDue {
		due.state = "taken"
	}
	switch s.Status {
	case StFailed:
		return report{state: "back", note: s.Reason}
	case StDone:
		if !evaluations {
			return report{state: "done"}
		}
		e, ok := verdict[s.WorkJob]
		switch {
		case ok && e.Verdict == "pass":
			return report{state: "done", checkedBy: e.By}
		case ok:
			return report{state: "back", note: fmt.Sprintf("the job ended, but the verdict is %s (by %s)", e.Verdict, e.By)}
		}
		due.waits = waitsVerdict
	}
	return due
}

// plain makes others' text fit the proposals module's checks: valid UTF-8
// without control characters.
func plain(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, "?")))
}

// Tell brings the proposals in step with their sent slots: only (0 = all)
// names one slot. What cannot be told now is told by a later sync, so a
// restart or a missing module loses nothing.
func (m *Module) Tell(now time.Time, only int64) []string {
	if !m.Bus.Has() {
		return nil
	}
	var open []*Slot
	ended := false
	if err := m.Store.View(func(d *storeDoc) error {
		for _, s := range d.Slots {
			if (s.Link != LinkDue && s.Link != LinkTaken) || (only != 0 && s.ID != only) {
				continue
			}
			c := *s
			open = append(open, &c)
			ended = ended || s.Status == StDone
		}
		return nil
	}); err != nil {
		return []string{err.Error()}
	}
	var errs []string
	var verdict map[int64]evaluation
	evaluations := m.Cfg.Modules.Evaluations != ""
	if evaluations && ended {
		var err error
		if verdict, err = m.verdicts(); err != nil {
			errs = append(errs, fmt.Sprintf("evaluations: %v", err))
		}
	}
	for _, s := range open {
		r := judge(s, evaluations, verdict)
		link, note := s.Link, ""
		if r.state != "" {
			if r.state == "back" && s.Status == StDone {
				if f := m.fixes(s.WorkJob); f != "" {
					r.note += ": " + f
				}
			}
			r.note, r.checkedBy = plain(r.note), short(plain(r.checkedBy), 60)
			args := []string{"--json", "mark", strconv.FormatInt(s.Proposal, 10), r.state,
				"--slot", strconv.FormatInt(s.ID, 10), "--approval", s.Approved, "--job", strconv.FormatInt(s.Job, 10)}
			if r.checkedBy != "" {
				args = append(args, "--checked-by", r.checkedBy)
			}
			if r.note != "" {
				args = append(args, "--note", short(r.note, 450))
			}
			_, err := m.Bus.RunCLI(m.Cfg.Modules.Proposals, args, "")
			var re *RunError
			switch {
			case err == nil:
				link = map[string]string{"taken": LinkTaken, "done": LinkClosed, "back": LinkClosed}[r.state]
				note = map[string]string{"taken": "taken", "done": "done, not checked", "back": "waits for the human again: " + short(r.note, 300)}[r.state]
				if r.checkedBy != "" {
					note = "done, checked by " + r.checkedBy
				}
			case errors.As(err, &re) && slices.Contains([]int{exitNotFound, exitConflict}, re.Code):
				link, note = LinkLost, "changed meanwhile, left as it is: "+short(re.Msg, 300)
			case errors.As(err, &re):
				errs = append(errs, fmt.Sprintf("slot %d, proposal %d not told: %v", s.ID, s.Proposal, err))
				continue
			default:
				// No answer at all: the next call would fail the same way.
				return append(errs, fmt.Sprintf("slot %d, proposal %d not told: %v", s.ID, s.Proposal, err))
			}
		}
		if link == s.Link && r.waits == s.Waits {
			continue
		}
		if err := m.Store.Update(func(d *storeDoc) (bool, error) {
			x := d.find(s.ID)
			if x == nil || x.Link != s.Link || x.Status != s.Status {
				return false, nil // another process was faster
			}
			x.Link, x.Waits = link, r.waits
			if note != "" {
				x.step(now, m.Actor, "proposal", note)
			}
			return true, nil
		}); err != nil {
			errs = append(errs, err.Error())
		}
	}
	return errs
}
