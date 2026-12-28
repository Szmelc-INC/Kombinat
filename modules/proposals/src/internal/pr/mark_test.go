package pr

import (
	"strings"
	"testing"
)

func TestMark(t *testing.T) {
	m := testModule(t, "local")
	sched := as(m, "module:schedule")
	p, err := m.Add(Fields{Title: "Write the guide", Category: "build"})
	if err != nil {
		t.Fatal(err)
	}
	get := func() (out Proposal) {
		_ = m.Store.View(func(d *storeDoc) error { out = *d.find(p.ID); return nil })
		return out
	}
	// approve gives the proposal an approval of its own, whatever the second.
	approve := func(at string) {
		t.Helper()
		if _, err := m.Approve(p.ID); err != nil {
			t.Fatal(err)
		}
		_ = m.Store.Update(func(d *storeDoc) (bool, error) { d.find(p.ID).DecidedAt = at; return true, nil })
	}
	mark := func(want int, status, state string, slot int64, approval string) {
		t.Helper()
		if _, err := sched.Mark(p.ID, Work{State: state, Slot: slot, Job: slot + 10, Approval: approval, Note: "exit 1"}); code(err) != want {
			t.Fatalf("%s of slot %d: %v, want exit %d", state, slot, err, want)
		}
		if got := get(); got.Status != status {
			t.Fatalf("%s of slot %d leaves it %s, want %s", state, slot, got.Status, status)
		}
	}
	mark(exitConflict, "new", "taken", 1, "A") // never approved
	approve("A")
	for _, actor := range []string{"local", "cli", "web", "api", "claude", "module:other", "core:schedule"} {
		if _, err := as(m, actor).Mark(p.ID, Work{State: "done", Slot: 1, Approval: "A"}); code(err) != exitDenied {
			t.Errorf("mark by %s: %v", actor, err)
		}
	}
	mark(exitUsage, "approved", "approved", 1, "A")
	mark(exitConflict, "approved", "taken", 1, "B")
	mark(0, "taken", "taken", 1, "A")
	mark(0, "taken", "taken", 1, "A")
	mark(exitConflict, "taken", "done", 2, "A") // another slot
	if _, err := m.Reject(p.ID, "no more"); code(err) != exitConflict {
		t.Errorf("reject of a taken one: %v", err)
	}
	mark(0, "new", "back", 1, "A")
	mark(0, "new", "back", 1, "A")
	mark(0, "new", "taken", 1, "A") // late and repeated: changes nothing
	mark(exitConflict, "new", "done", 1, "A")
	if got := get(); got.DecidedAt != "" || got.Work.State != WorkBack || len(got.Comments) != 1 || !strings.Contains(got.Comments[0].Text, "Not finished (slot 1, job 11): exit 1") {
		t.Fatalf("back: %+v", got)
	}
	// A later approval belongs to a later slot.
	approve("C")
	mark(0, "approved", "back", 1, "A")
	mark(0, "done", "done", 2, "C") // taken was never told
	if got := get(); got.label() != "done, not checked" || !strings.Contains(got.Comments[1].Text, "nobody checked") {
		t.Fatalf("done: %s %+v", got.label(), got.Comments)
	}
	mark(0, "done", "taken", 2, "C")
	// The human takes it back; what the old slot says then counts no more.
	if _, err := m.Reopen(p.ID); err != nil {
		t.Fatal(err)
	}
	approve("D")
	mark(0, "taken", "taken", 3, "D")
	if _, err := m.Reopen(p.ID); err != nil {
		t.Fatal(err)
	}
	mark(exitConflict, "new", "done", 3, "D")
	approve("E")
	if _, err := sched.Mark(p.ID, Work{State: "done", Slot: 4, Approval: "E", CheckedBy: "judge"}); err != nil {
		t.Fatal(err)
	}
	if got := get(); got.label() != "done" {
		t.Fatalf("checked: %s", got.label())
	}
	_ = m.Store.View(func(d *storeDoc) error {
		fb := m.feedback(d).body
		for _, want := range []string{"finished, passed a check by judge", "nobody checked the result", "not finished: exit 1", "reopened by the human after it was done"} {
			if !strings.Contains(fb, want) {
				t.Errorf("feedback lacks %q:\n%s", want, fb)
			}
		}
		for range 30 {
			d.record("module:schedule", WorkBack, p.ID, 0, map[string]any{"title": "x", "category": "build", "reason": "again"})
		}
		if n := strings.Count(m.feedback(d).body, "not finished: again"); n != maxOutcomes {
			t.Errorf("%d outcomes in the pack, want %d", n, maxOutcomes)
		}
		return nil
	})
	if _, err := LoadConfig(`{"gates": {"outcome_actors": ["api"]}}`); code(err) != exitConfig {
		t.Errorf("only modules report work: %v", err)
	}
}
