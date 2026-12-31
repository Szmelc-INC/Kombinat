package wk

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Every limit of a run's approval, measured on the job itself: what fits starts,
// and one difference is enough to refuse.
func TestRunCoversOnlyWhatTheHumanSaw(t *testing.T) {
	ago := func(minutes int) string {
		return time.Now().Add(-time.Duration(minutes) * time.Minute).UTC().Format(time.RFC3339)
	}
	const talk = "0f5e7a52-1111-4222-8333-444455556666"
	base := []string{"/a/claude.sh", "--access", "full", "--model", "opus", "--mcp-config", "{}"}
	for name, c := range map[string]struct {
		stamp func(*RunStamp)
		job   func(*Job)
		cfg   func(*Config)
		want  string // "" = it is covered
	}{
		"as shown": {},
		"a kept conversation": {job: func(j *Job) {
			j.Session, j.Command = talk, append(slices.Clone(base), "--session-id", talk)
		}},
		"a conversation that goes on": {job: func(j *Job) {
			j.Session, j.Command = talk, append(slices.Clone(base), "--resume", talk)
		}},
		"a longer time since":     {stamp: func(s *RunStamp) { s.Stamped = ago(59) }, cfg: func(c *Config) { c.Gate.RunMinutes = 600 }},
		"no such approval":        {job: func(j *Job) { j.CoveredBy = 8 }, want: "not that of a run"},
		"another actor":           {job: func(j *Job) { j.RequestedBy = "cli" }, want: "comes from cli"},
		"another run":             {job: func(j *Job) { j.Run = "5" }, want: "is that of run 4"},
		"not stamped yet":         {stamp: func(s *RunStamp) { s.State = RunPending }, want: "still waits"},
		"ended":                   {stamp: func(s *RunStamp) { s.State, s.Reason = RunEnded, "taken back by web" }, want: "taken back by web"},
		"its time is over":        {stamp: func(s *RunStamp) { s.Stamped = ago(61) }, want: "time of approval 7 is over"},
		"a longer time is no use": {stamp: func(s *RunStamp) { s.Stamped = ago(61) }, cfg: func(c *Config) { c.Gate.RunMinutes = 600 }, want: "is over"},
		"shortened since":         {stamp: func(s *RunStamp) { s.Stamped = ago(20) }, cfg: func(c *Config) { c.Gate.RunMinutes = 10 }, want: "is over"},
		"never stamped":           {stamp: func(s *RunStamp) { s.Stamped = "" }, want: "is over"},
		"turned off":              {cfg: func(c *Config) { c.Gate.RunMinutes = 0 }, want: "are off"},
		"its module taken off":    {cfg: func(c *Config) { c.Gate.RunActors = []string{"module:other"} }, want: "are off"},
		"another step":            {job: func(j *Job) { j.Step = "test" }, want: "no such step"},
		"another agent":           {job: func(j *Job) { j.Agent = "other" }, want: "the agent is not"},
		"another tier":            {job: func(j *Job) { j.Tier = "write" }, want: "the tier"},
		"another directory":       {job: func(j *Job) { j.Dir = "/work/else" }, want: "the directory"},
		"another model":           {job: func(j *Job) { j.Model = "sonnet" }, want: "the model"},
		"another effort":          {job: func(j *Job) { j.Effort = "max" }, want: "the effort"},
		"other tools":             {job: func(j *Job) { j.Tools = "" }, want: "the set of tools"},
		"another command":         {job: func(j *Job) { j.Command = append(slices.Clone(base), "--more") }, want: "the command"},
		"flags of no conversation": {job: func(j *Job) {
			j.Command = append(slices.Clone(base), "--resume", talk)
		}, want: "the command"},
		"another adapter":     {job: func(j *Job) { j.Adapter = "x" }, want: "adapter"},
		"another source":      {job: func(j *Job) { j.Source = "worker" }, want: "comes from"},
		"another time limit":  {job: func(j *Job) { j.TimeoutSeconds = 9 }, want: "the time limit"},
		"another environment": {job: func(j *Job) { j.PassEnv = []string{"MORE"} }, want: "the environment"},
	} {
		t.Run(name, func(t *testing.T) {
			w := testWorker(t, t.TempDir(), "w", `{"gate": {"run_minutes": 60}}`)
			s := &RunStamp{Approval: 7, Run: "4", RequestedBy: "module:workflows", State: RunActive, MaxJobs: 3, Minutes: 60, Stamped: ago(1),
				Steps: []RunStep{{ID: "build", Agent: "coder", Adapter: "claude", Tier: "exec", Source: "fleet:config", Command: base, TimeoutSeconds: 60, Dir: "/work/app", Model: "opus", Effort: "high", Tools: "cad"}}}
			j := &Job{CoveredBy: 7, Run: "4", Step: "build", RequestedBy: "module:workflows", Agent: "coder", Adapter: "claude", Tier: "exec", Source: "fleet:config", Command: base,
				TimeoutSeconds: 60, PassEnv: []string{}, Dir: "/work/app", Model: "opus", Effort: "high", Tools: "cad"}
			if c.stamp != nil {
				c.stamp(s)
			}
			if c.job != nil {
				c.job(j)
			}
			if c.cfg != nil {
				c.cfg(&w.Cfg)
			}
			got, err := w.runCovers(&storeDoc{RunStamps: []*RunStamp{{Approval: 6}, s}}, j)
			switch {
			case c.want == "" && (err != nil || got != s):
				t.Fatalf("not covered: %v", err)
			case c.want != "" && (exitCode(err) != exitUncovered || !strings.Contains(err.Error(), c.want)):
				t.Fatalf("want a refusal with %q, got %v", c.want, err)
			}
		})
	}
}

// Ended approvals cost no room for ever, live ones are never dropped, and an end
// takes only the jobs that wait under that very approval.
func TestEndRun(t *testing.T) {
	d := &storeDoc{}
	for i := int64(1); i <= keepRunEnded+3; i++ {
		s := &RunStamp{Approval: i, Run: "4", State: RunEnded}
		if i == 2 {
			s.State = RunActive
		}
		d.RunStamps = append(d.RunStamps, s)
	}
	d.pruneRuns()
	if len(d.RunStamps) != keepRunEnded+1 || d.RunStamps[0].Approval != 2 || d.runStamp(1) != nil || d.runStamp(3) != nil {
		t.Fatalf("kept %d, first %d", len(d.RunStamps), d.RunStamps[0].Approval)
	}
	s := d.runStamp(2)
	s.Steps = []RunStep{{ID: "a", Command: []string{"x"}, PassEnv: []string{"Y"}}}
	d.Jobs = []*Job{
		{ID: 1, Run: "4", CoveredBy: 2, State: StateQueued}, {ID: 2, Run: "4", CoveredBy: 2, State: StateRunning},
		{ID: 3, CoveredBy: 2, State: StateQueued}, {ID: 4, Run: "4", CoveredBy: 5, State: StateQueued}, {ID: 5, State: StateQueued},
	}
	e := d.endRun(s, endTaken, "enough")
	if len(e.jobs) != 1 || e.waiting || s.State != RunEnded || s.Steps[0].Command != nil {
		t.Fatalf("%+v", e)
	}
	for i, want := range []string{StateCancelled, StateRunning, StateQueued, StateQueued, StateQueued} {
		if j := d.Jobs[i]; j.State != want || j.StampEnded != (i == 0) {
			t.Errorf("job %d is %s, want %s", j.ID, j.State, want)
		}
	}
}

func TestReadPlan(t *testing.T) {
	p, err := readPlan(strings.NewReader(`{"run": "4", "title": " Two\nlines\u200b ", "max_jobs": 2, "steps": [{"id": "@coordinator", "title": "", "agent": "a"}, {"id": "b"}]}`))
	if err != nil || p.Title != "Two lines" || p.Steps[0].Title != "@coordinator" || p.Steps[1].Agent != "" {
		t.Fatalf("%+v, %v", p, err)
	}
	// The title stands in quotes where the human reads it, and must not close them.
	if p, err := readPlan(strings.NewReader(`{"run": "4", "title": "Garden” (read only), „x \"y\"", "max_jobs": 2, "steps": [{"id": "a"}]}`)); err != nil || p.Title != "Garden' (read only), 'x 'y'" {
		t.Fatalf("%q, %v", p.Title, err)
	}
	for _, s := range []string{
		``, `[]`, `{"run": "4", "max_jobs": 2, "steps": []}`,
		`{"run": "", "max_jobs": 2, "steps": [{"id": "a"}]}`,
		`{"run": "4\n5", "max_jobs": 2, "steps": [{"id": "a"}]}`,
		`{"run": "4", "max_jobs": 0, "steps": [{"id": "a"}]}`,
		`{"run": "4", "max_jobs": 1001, "steps": [{"id": "a"}]}`,
		`{"run": "4", "max_jobs": 2, "steps": [{"id": "a"}, {"id": "a"}]}`,
		`{"run": "4", "max_jobs": 2, "steps": [{"id": "A step"}]}`,
		`{"run": "4", "max_jobs": 2, "locale": "../pl", "steps": [{"id": "a"}]}`,
		`{"run": "4", "max_jobs": 2, "note": "unknown", "steps": [{"id": "a"}]}`,
		`{"run": "4", "max_jobs": 2, "steps": [{"id": "a", "tier": "read"}]}`,
	} {
		if _, err := readPlan(strings.NewReader(s)); exitCode(err) != exitUsage {
			t.Errorf("%s: want a usage error, got %v", s, err)
		}
	}
}

// What the human reads names every step and what is left out, in both languages,
// and holds nothing approvals would refuse.
func TestRunText(t *testing.T) {
	packs = filepath.Join("..", "..", "..", "locales")
	defer func() { packs = "locales" }()
	w := testWorker(t, t.TempDir(), "w", `{"gate": {"run_minutes": 10080}}`)
	w.Actor = "module:workflows"
	p := RunPlan{Run: "4", Title: "Garden", MaxJobs: 56, Steps: []PlanStep{{ID: "a", Title: "First"}, {ID: "b", Title: "Second"}, {ID: "c", Title: "Third"}, {ID: "d", Title: "Fourth"}, {ID: "e", Title: "Fifth"}, {ID: "f", Title: "Sixth"}}}
	coder := RunStep{Agent: "coder", Adapter: "claude", Tier: "exec", Source: "fleet:config", Command: []string{"/x/claude.sh", "--model", "opus"}, TimeoutSeconds: 43200, Dir: "/work/a\nb", Effort: "max"}
	a, b, c := coder, coder, coder
	a.ID, b.ID, c.ID = "a", "b", "c"
	c.Tools, c.Dir, c.TimeoutSeconds, c.PassEnv = "cad", "", 90, []string{"LANGUAGE"}
	cover := []RunCover{{ID: "a", Cover: coverRun}, {ID: "b", Cover: coverRun}, {ID: "c", Cover: coverRun}, {ID: "d", Cover: coverNone}, {ID: "e", Cover: coverOwn}, {"f", coverError, "no agent x"}}
	sets := map[string][]ToolServer{"cad": {{Set: "cad", Name: "modeller", Command: []string{"cat"}}}}
	for lang, want := range map[string][]string{
		"en": {`run "Garden" (run 4, asked for by module:workflows)`, "It holds for 7 days", "jobs: 56.", "Agent coder, model opus (the agent's own), effort max (may run programs)",
			`works in "/work/a\nb", with full access`, "lasts at most 12 h", "lasts at most 90 s", "tools: set cad (modeller)", "  1. First [a]\n  2. Second [b]\n", "Where the run stops for your review", "--session-id, --resume", "NEED NO APPROVAL", "4. Fourth [d]", "ASK FOR EACH JOB", "5. Fifth [e]", "6. Sixth [f]: no agent x"},
		"pl": {"przepływ „Garden” (przebieg 4, prosi module:workflows)", "ważna 7 dni", "Zleceń najwyżej: 56.", "model opus (domyślny agenta), wysiłek max (może uruchamiać programy)", "najwyżej 12 godz.", "NIE POTRZEBUJĄ ZGODY"},
		"xx": {"One approval for the whole run"}, // no such pack: English
	} {
		p.Locale = lang
		title, text, err := w.runText(p, []RunStep{a, b, c}, cover, sets)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range append(want, "a, b: agent coder (adapter claude, tier exec, from fleet:config)\n[\"/x/claude.sh\",\"--model\",\"opus\"]\n", "environment: LANGUAGE", "modeller: runs [\"cat\"]") {
			if !strings.Contains(text, x) {
				t.Errorf("%s: %q is missing in\n%s", lang, x, text)
			}
		}
		if hiddenRe.MatchString(text+title) || strings.Contains(text, "{") && strings.Contains(text, "}") || !strings.Contains(title, "Garden") || !strings.Contains(title, "56") {
			t.Errorf("%s: %s\n%s", lang, title, text)
		}
	}
	packs = t.TempDir()
	if _, _, err := w.runText(p, []RunStep{a}, cover, sets); err == nil {
		t.Error("without its texts nothing may be asked")
	}
}
