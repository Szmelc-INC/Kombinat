package wk

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestResetTime(t *testing.T) {
	waw, err := time.LoadLocation("Europe/Warsaw")
	if err != nil {
		t.Skip("no time zones here")
	}
	now := time.Date(2026, 12, 29, 1, 30, 0, 0, waw) // a Tuesday
	for text, want := range map[string]string{
		"You've hit your session limit · resets 3:45pm (Europe/Warsaw)":              "2026-12-29 15:45",
		"You've hit your 5-hour limit · resets 2am (Europe/Warsaw)":                  "2026-12-29 02:00",
		"You've hit your 5-hour limit · resets 1:20am (Europe/Warsaw)":               "2026-12-29 01:20", // just now
		"You've hit your 5-hour limit · resets 12:30am (Europe/Warsaw)":              "2026-12-30 00:30",
		"You've hit your weekly limit · resets Jan 1, 2027, 12:25pm (Europe/Warsaw)": "2027-01-01 12:25",
		"You've hit your weekly limit · resets Dec 31 at 9am (Europe/Warsaw)":        "2026-12-31 09:00",
		"You've hit your weekly limit · resets Jan 3, 9am (Europe/Warsaw)":           "2027-01-03 09:00",
		"You've hit your weekly limit · resets Mon 12:00am (Europe/Warsaw)":          "2027-01-04 00:00",
		"spend limit reached (daily; resets 2026-12-30 00:00 UTC)":                   "",
		"You've hit your weekly limit · resets Jan 1, 2020, 12:25pm (Europe/Warsaw)": "",
		"You've hit your weekly limit · resets soon (Europe/Warsaw)":                 "",
		"You've hit your weekly limit · resets 3pm (Nowhere/Here)":                   "",
		"You've hit your weekly limit":                                               "",
		"Weekly limits reset":                                                        "",
	} {
		got := ""
		if at := resetTime(text, now); !at.IsZero() {
			got = at.In(waw).Format("2006-01-02 15:04")
		}
		if got != want {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
}

// What Claude Code 2.1 prints on stdout with exit 1, and what only sounds like it.
func TestReadLimit(t *testing.T) {
	c, err := LoadConfig("")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, s := range []string{
		"You've hit your session limit · resets 3:45pm", "You've hit your 5-hour limit · resets 2:05am (Europe/Warsaw)",
		"You've hit your weekly limit · resets Mon 12:00am", "You’ve hit your limit · resets 3pm", "You've hit your usage limit",
		"You're out of extra usage · resets 3pm", "You're out of usage credits. Run /usage-credits to keep using", "Credit balance is too low",
		"You've hit your monthly spend limit", "You've hit your org's monthly spend limit", "spend limit reached · resets Dec 1",
		"Claude AI usage limit reached|1767000000", "API Error: Request rejected (429) · This request would exceed your account's rate limit.",
		"API Error: Server is temporarily limiting requests (not your usage limit)", "You've reached your Fable limit for this week. Switch models?",
		"Your organization is out of usage credits.", "Error: Quota exceeded for quota metric",
	} {
		if c.readLimit(s, "", now) == nil {
			t.Errorf("stdout %q is a limit", s)
		}
		if c.readLimit("", "working\n"+s, now) == nil {
			t.Errorf("stderr %q is a limit", s)
		}
	}
	for _, s := range []string{
		"Invalid API key · Please run /login", "API Error: 529 Overloaded.", "The speed limit is 50 km/h.", "Set the time limit to 5 minutes",
		"You've hit your stride, no limit in sight", "error on line 4290", "boom",
	} {
		if h := c.readLimit(s, s, now); h != nil {
			t.Errorf("%q is no limit: %+v", s, h)
		}
	}
	// a long text that ends with such a line is an answer
	if h := c.readLimit(strings.Repeat("word ", 200)+"\nYou've hit your session limit", "", now); h != nil {
		t.Errorf("a long answer: %+v", h)
	}
	if h := c.readLimit("You've hit your Opus limit · resets 3pm", "", now); h == nil || h.model != "opus" {
		t.Errorf("a model's limit: %+v", h)
	}
}

// limitWorker has one agent, a script that prints out and exits with code.
func limitWorker(t *testing.T, out string, code string) *Worker {
	t.Helper()
	dir := t.TempDir()
	prog := filepath.Join(dir, "agent.sh")
	if err := os.WriteFile(prog, []byte("#!/bin/sh\ncat >/dev/null\ncat <<'EOF'\n"+out+"\nEOF\nexit "+code+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	w := testWorker(t, filepath.Join(dir, "data"), "w1", `{"agents": [{"name": "cl", "command": ["`+prog+`"], "tier": "read"}]}`)
	return w
}

func runOne(t *testing.T, w *Worker, actor string) *Job {
	t.Helper()
	w.Actor = actor
	j, err := w.Enqueue(EnqueueRequest{Agent: "cl", Prompt: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Loop(true, io.Discard); err != nil {
		t.Fatal(err)
	}
	d, err := w.Store.Read()
	if err != nil {
		t.Fatal(err)
	}
	return d.find(j.ID)
}

func TestLimitedJob(t *testing.T) {
	reset := time.Now().Add(3 * time.Hour).UTC()
	line := "You've hit your session limit · resets " + strings.ToLower(reset.Format("3:04PM")) + " (UTC)"
	// the dispatcher sends its work again itself: the job fails and says why and until when
	j := runOne(t, limitWorker(t, line, "1"), "module:dispatcher")
	if j.State != StateFailed || !j.Limit || j.LimitUntil != reset.Truncate(time.Minute).Format(time.RFC3339) || !strings.Contains(j.Error, "hit your session limit") {
		t.Errorf("a dispatch's job: %+v", j)
	}
	// a module that waits for an answer gets the failure at once
	if j := runOne(t, limitWorker(t, line, "1"), "module:assistant"); j.State != StateFailed || !j.Limit {
		t.Errorf("a conversation's job: %+v", j)
	}
	// the human's own job waits for the reset and runs again
	w := limitWorker(t, line, "1")
	j = runOne(t, w, "web")
	if j.State != StateQueued || !j.heldBack(time.Now()) || j.LimitTries != 1 || j.Worker != "" || j.Started != "" {
		t.Fatalf("the human's job: %+v", j)
	}
	if code, why := w.waitReason(j, counts{}); code != "usage" || !strings.Contains(why, j.NotBefore) {
		t.Errorf("why it waits: %s %s", code, why)
	}
	if n, _ := w.Loop(true, io.Discard); n != 0 {
		t.Errorf("it ran before the reset")
	}
	_ = w.Store.Update(func(d *storeDoc) (bool, error) {
		d.Jobs[0].NotBefore = "2020-01-01T00:00:00Z"
		return true, os.WriteFile(d.Jobs[0].Command[0], []byte("#!/bin/sh\ncat\n"), 0o700)
	})
	if n, _ := w.Loop(true, io.Discard); n != 1 {
		t.Fatalf("it did not run after the reset")
	}
	d, _ := w.Store.Read()
	if j = d.find(j.ID); j.State != StateDone || j.Limit || j.LimitUntil != "" || j.NotBefore != "" || j.Error != "" {
		t.Errorf("after the reset: %+v", j)
	}
	// an unknown reset does not wait for ever
	w = limitWorker(t, "Credit balance is too low", "1")
	w.Actor = "web"
	if _, err := w.Enqueue(EnqueueRequest{Agent: "cl", Prompt: "x"}); err != nil {
		t.Fatal(err)
	}
	for range limitTriesMax + 5 {
		_, _ = w.Loop(true, io.Discard)
		_ = w.Store.Update(func(d *storeDoc) (bool, error) { d.Jobs[0].NotBefore = ""; return true, nil })
	}
	if d, _ := w.Store.Read(); d.Jobs[0].State != StateFailed || d.Jobs[0].LimitTries != limitTriesMax {
		t.Errorf("still waiting: %+v", d.Jobs[0])
	}
}

// An answer that speaks of limits is an answer.
func TestLimitInAnAnswer(t *testing.T) {
	j := runOne(t, limitWorker(t, "You've hit your session limit · resets 3pm", "0"), "web")
	if j.State != StateDone || j.Limit {
		t.Errorf("an answer: %+v", j)
	}
	if j := runOne(t, limitWorker(t, "I could not finish.", "3"), "web"); j.State != StateFailed || j.Limit || strings.Contains(j.Error, "could not") {
		t.Errorf("an ordinary failure: %+v", j)
	}
}
