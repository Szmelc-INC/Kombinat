package pr

import (
	"fmt"
	"slices"
	"strings"
)

// Work is the last work an approval led to, as the schedule reported it
// (DECISIONS.md 72). State is taken, done or back.
type Work struct {
	State    string `json:"state"`
	Actor    string `json:"actor"`
	Slot     int64  `json:"slot"`
	Job      int64  `json:"job,omitempty"`
	Approval string `json:"approval"`
	At       string `json:"at"`
	// CheckedBy says who judged the result; empty on done: nobody did, only
	// the job ended without an error.
	CheckedBy string `json:"checked_by,omitempty"`
	Note      string `json:"note,omitempty"`
}

// WorkBack: the work failed, was cancelled or did not pass its check, and the
// proposal waits for the human again.
const WorkBack = "back"

var workStates = []string{StatusTaken, StatusDone, WorkBack}

// Mark moves an approved proposal with its work: taken when it was sent, done
// when it ended well, back to new when it did not. Only gates.outcome_actors
// may, the human's interfaces included: their word is approve, reject and
// reopen. It changes only the approval the work belongs to, and repeating a
// report changes nothing.
func (m *Module) Mark(id int64, w Work) (*Proposal, error) {
	if !slices.Contains(m.Cfg.Gates.OutcomeActors, m.Actor) {
		return nil, fail(exitDenied, "mark is for the module that sends the work (gates.outcome_actors), not %q", m.Actor)
	}
	if !slices.Contains(workStates, w.State) {
		return nil, fail(exitUsage, "mark takes one of %s", strings.Join(workStates, ", "))
	}
	if w.Slot < 1 || w.Approval == "" {
		return nil, fail(exitUsage, "mark needs --slot and --approval")
	}
	var err error
	if w.CheckedBy, err = text("checked-by", w.CheckedBy, 64, false); err != nil {
		return nil, fail(exitUsage, "%v", err)
	}
	if w.Note, err = text("note", w.Note, maxReason, true); err != nil {
		return nil, fail(exitUsage, "%v", err)
	}
	var p *Proposal
	changed := false
	err = m.Store.Update(func(d *storeDoc) (bool, error) {
		if p = d.find(id); p == nil {
			return false, fail(exitNotFound, "no proposal %d", id)
		}
		old := p.Work
		mine := old != nil && old.Slot == w.Slot && old.Approval == w.Approval
		if mine && (old.State == w.State || w.State == StatusTaken) {
			return false, nil
		}
		if p.DecidedAt != w.Approval || (p.Status != StatusApproved && (p.Status != StatusTaken || !mine)) {
			return false, fail(exitConflict, "proposal %d is %s and no longer waits for slot %d", id, p.Status, w.Slot)
		}
		t := now()
		w.Actor, w.At = m.Actor, t
		p.Work, p.Updated = &w, t
		data := map[string]any{"title": p.Title, "category": p.Category, "slot": w.Slot, "job": w.Job}
		if w.CheckedBy != "" {
			data["checked_by"] = w.CheckedBy
		}
		if w.Note != "" {
			data["reason"] = w.Note
		}
		if w.State == WorkBack {
			p.Status, p.DecidedBy, p.DecidedAt, p.Reason = StatusNew, "", "", ""
		} else {
			p.Status = w.State
		}
		if w.State != StatusTaken {
			p.Comments = append(p.Comments, Comment{Actor: m.Actor, At: t, Text: w.text()})
		}
		d.record(m.Actor, w.State, id, 0, data)
		d.trim(m.Cfg.Keep.Runs, m.Cfg.Keep.History)
		changed = true
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	if changed {
		past := map[string]string{StatusTaken: "taken", StatusDone: "done", WorkBack: "returned"}[w.State]
		m.emit(event{past, subj(id), fmt.Sprintf("proposal %d %s: %s", id, past, short(p.Title, 80)),
			map[string]any{"proposal": id, "title": p.Title, "category": p.Category, "proposed_by": p.ProposedBy, "status": p.Status,
				"slot": w.Slot, "job": w.Job, "checked_by": w.CheckedBy, "reason": w.Note}})
	}
	return p, nil
}

// text says in words what the record means, for the comment every interface
// shows.
func (w Work) text() string {
	where := fmt.Sprintf("slot %d, job %d", w.Slot, w.Job)
	switch {
	case w.State == WorkBack:
		return fmt.Sprintf("Not finished (%s): %s\nThe proposal waits for you again: approve it to have it planned anew.", where, dash(w.Note))
	case w.CheckedBy != "":
		return fmt.Sprintf("Done (%s): the result passed a check by %s.", where, w.CheckedBy)
	}
	return fmt.Sprintf("The job ended without an error (%s), but nobody checked the result. Reopen the proposal if the work is not finished.", where)
}

// label is the proposal's status in words; an unchecked end never reads as
// plainly done.
func (p *Proposal) label() string {
	if p.Status == StatusDone && (p.Work == nil || p.Work.CheckedBy == "") {
		return "done, not checked"
	}
	return p.Status
}

// outcome is one line about how approved work turned out, for the proposer.
func outcome(e *Entry) string {
	str := func(k string) string { s, _ := e.Data[k].(string); return s }
	how := ""
	switch {
	case e.Action == StatusDone && str("checked_by") != "":
		how = "finished, passed a check by " + str("checked_by")
	case e.Action == StatusDone:
		how = "the job ended without an error, nobody checked the result"
	case e.Action == WorkBack:
		how = "not finished: " + short(strings.Join(strings.Fields(str("reason")), " "), 200)
	case e.Action == "reopen" && (str("from") == StatusDone || str("from") == StatusTaken):
		how = "reopened by the human after it was " + str("from")
	default:
		return ""
	}
	return fmt.Sprintf("[%s] %q — %s", str("category"), str("title"), how)
}
