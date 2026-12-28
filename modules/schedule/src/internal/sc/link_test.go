package sc

import "testing"

func TestJudge(t *testing.T) {
	seen := map[int64]evaluation{
		1: {Verdict: "pass", By: "judge"}, 2: {Verdict: "partial", By: "sensors"}, 3: {Verdict: "failed", By: "human"},
	}
	for name, c := range map[string]struct {
		s     Slot
		evals bool
		want  report
	}{
		"sent, not told":        {Slot{Status: StSent, Link: LinkDue}, false, report{state: "taken"}},
		"sent, told":            {Slot{Status: StSent, Link: LinkTaken}, true, report{}},
		"failed":                {Slot{Status: StFailed, Link: LinkTaken, Reason: "job failed"}, true, report{state: "back", note: "job failed"}},
		"ended, nobody judges":  {Slot{Status: StDone, Link: LinkTaken}, false, report{state: "done"}},
		"ended, no verdict":     {Slot{Status: StDone, Link: LinkTaken, WorkJob: 9}, true, report{waits: waitsVerdict}},
		"ended before it began": {Slot{Status: StDone, Link: LinkDue, WorkJob: 9}, true, report{state: "taken", waits: waitsVerdict}},
		"pass":                  {Slot{Status: StDone, Link: LinkTaken, WorkJob: 1}, true, report{state: "done", checkedBy: "judge"}},
		"partial":               {Slot{Status: StDone, Link: LinkTaken, WorkJob: 2}, true, report{state: "back", note: "the job ended, but the verdict is partial (by sensors)"}},
		"failed verdict":        {Slot{Status: StDone, Link: LinkDue, WorkJob: 3}, true, report{state: "back", note: "the job ended, but the verdict is failed (by human)"}},
	} {
		if got := judge(&c.s, c.evals, seen); got != c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
	if got := plain(" a\x1b[2J\nb\xff "); got != "a [2J b?" {
		t.Errorf("plain: %q", got)
	}
}
