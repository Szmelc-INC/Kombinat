package term

import (
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"kombinat/interfaces-tui/src/base"
)

// flowCLI answers like the cli of the proposals and schedule modules: the bodies, and the refusals the tests need.
func (f *fake) flowCLI(module string, args []string) map[string]any {
	if f.broken != "" {
		return map[string]any{"status": "error", "exit_code": 5, "stderr": module + ": first line\n" + module + ": " + f.broken}
	}
	if len(args) < 2 || args[0] != "--json" {
		return map[string]any{"status": "error", "exit_code": 2, "stderr": module + ": no --json"}
	}
	prop := map[string]any{"id": 4, "title": "Idea " + hostile, "summary": "one\nState: approved " + hostile, "category": "build", "effort": "S", "impact": 3,
		"tags": []string{"a", "b"}, "sources": []string{"x"}, "status": f.state, "proposed_by": "claude", "created_at": "2026-12-01T10:00:00Z", "run": 2,
		"original": map[string]any{"title": "Before " + hostile, "category": "build"}, "comments": []any{map[string]any{"actor": "bot" + hostile, "at": "2026-12-01T10:00:00Z", "text": hostile}},
		"history": []any{map[string]any{"at": "2026-12-01T10:00:00Z", "actor": "cli", "action": "edit", "data": map[string]any{"changes": map[string]any{"title": map[string]any{"before": hostile, "after": []any{"x", hostile}}}}},
			map[string]any{"at": "2026-12-01T10:00:00Z", "actor": hostile, "action": hostile, "data": map[string]any{"reason": hostile}}}}
	run := map[string]any{"id": 2, "status": "done", "agent": "claude", "count": 6, "kept": []int{4, 5}, "error": "", "lenses": []string{hostile},
		"skipped": []any{map[string]any{"title": hostile, "reason": "again"}}, "manifest": []any{map[string]any{"name": hostile, "bytes": 12, "items": 1, "note": hostile}}}
	soon := time.Now().Add(26 * time.Hour).UTC().Format(time.RFC3339)
	slot := map[string]any{"id": 9, "proposal": 4, "title": "Slot " + hostile, "status": f.state, "scheduled_at": soon, "pinned": true, "note": hostile, "reason": hostile,
		"history": []any{map[string]any{"at": soon, "actor": "core", "action": "plan", "note": hostile}}}
	var data any = prop
	switch module + " " + args[1] {
	case "proposals list":
		data = []any{prop}
	case "proposals status":
		data = map[string]any{"counts": map[string]int{"new": 1, "approved": 2, "rejected": 0, "taken": 0, "done": 0}, "agent": "claude", "last_run": run}
	case "proposals config":
		data = map[string]any{"categories": []any{map[string]any{"name": "build"}, map[string]any{"name": "art"}}, "proposer": map[string]any{"count": 6},
			"gates": map[string]any{"human_actors": []string{"cli", "tui"}}}
	case "proposals runs":
		data = []any{run}
	case "proposals run", "proposals propose":
		data = run
	case "proposals pack":
		data = map[string]any{"prompt": "PACK " + hostile, "bytes": 9, "limit": 99, "manifest": []any{}}
	case "schedule status":
		data = map[string]any{"mode": "auto", "can_send": false, "in_hours": true, "gate": hostile, "agent": "claude", "hours": map[string]string{"from": "09:00", "to": "17:00"},
			"pace": map[string]int{"per_hour": 1, "per_day": 5, "max_in_flight": 2, "max_waiting_stamp": 2}, "sends": map[string]int{"last_hour": 1},
			"counts": map[string]int{"planned": 1, "done": 3}, "next_due": soon, "next_free": soon, "waiting": 2, "for_human": []int{7}, "notes": []string{hostile}}
	case "schedule list":
		data = []any{slot}
	case "schedule plan":
		data = map[string]any{"planned": []int{1, 2}}
	case "schedule replan":
		data = map[string]any{"moved": map[string]string{"9": soon}}
	default:
		if module == "schedule" {
			data = slot
		}
	}
	out, _ := json.Marshal(data)
	return map[string]any{"status": "ok", "stdout": string(out)}
}

func write(m *Model, s string) {
	for _, r := range s {
		press(m, string(r))
	}
}

func (f *fake) not(t *testing.T, bad string) {
	t.Helper()
	if slices.ContainsFunc(f.calls, func(c string) bool { return strings.Contains(c, bad) }) {
		t.Fatalf("a call with %q in %q", bad, f.calls)
	}
}

func small(m *Model) { m.Update(tea.WindowSizeMsg{Width: 80, Height: 24}) }

func TestProposals(t *testing.T) {
	m, f := start(t)
	small(m)
	f.not(t, "proposals") // nothing is asked before the view is looked at
	press(m, "7")
	has(t, frame(t, m), "[New 1]", "Approved 2", "Idea evil", "Run 2", "kept 2, skipped 1", "8 Schedule")
	press(m, "a", "esc") // a on the list adds, it never approves
	f.not(t, "approve,")
	press(m, "f")
	f.wrote(t, "list,--status,approved")
	press(m, "f", "f") // states nothing is in are passed over
	f.not(t, "status,rejected")
	f.wrote(t, "list,--status,all")
	press(m, "/")
	write(m, "pump")
	press(m, "enter")
	f.wrote(t, "--grep,pump")
	press(m, "esc")

	press(m, "enter")
	s := frame(t, m)
	has(t, s, "State: New", "  State: approved evil", "Summary", "a approve", "r reject")
	if strings.Contains(s, "\nState: approved") {
		t.Fatal("foreign text passes for a line of the program")
	}
	m.doc.GotoBottom()
	has(t, frame(t, m), "edited", "→")
	press(m, "a")
	f.not(t, "approve,")
	press(m, "enter")
	f.wrote(t, "--json,approve,4")
	press(m, "r")
	has(t, frame(t, m), "reason needed")
	press(m, "tab", "tab", "enter")
	f.wrote(t, "--json,reject,4,--reason,Too big for what it gives.")

	press(m, "c")
	write(m, "one")
	press(m, "enter")
	write(m, "-two")
	f.broken = "down"
	press(m, "ctrl+s")
	f.wrote(t, "one\n-two--json,comment,4,-")
	has(t, frame(t, m), "proposals: down")
	f.broken = ""
	press(m, "c") // a refused comment is not lost
	has(t, frame(t, m), "-two")
	press(m, "ctrl+s")
	if len(m.drafts) != 0 {
		t.Fatal("a taken comment stays a draft")
	}

	f.state = "rejected"
	press(m, "ctrl+r")
	has(t, frame(t, m), "o reopen", "x delete")
	press(m, "a", "x", "esc")
	f.not(t, "purge,")
	press(m, "x", "enter")
	f.wrote(t, "purge,4")
	if m.mode != modeList {
		t.Fatal("a deleted proposal is still open")
	}
}

func TestProposalForm(t *testing.T) {
	m, f := start(t)
	small(m)
	press(m, "7", "enter", "e")
	has(t, frame(t, m), "Edit #4", "< build >", "Kind of work")
	press(m, "ctrl+s")
	f.not(t, "edit,") // nothing changed, nothing sent
	press(m, "e", "enter")
	write(m, "!")
	press(m, "enter", "down", "down", "enter")
	write(m, "because")
	press(m, "enter")
	write(m, "so")
	press(m, "ctrl+s", "down", "down", "right", "G", "up", "up", "enter")
	m.input.SetValue("")
	press(m, "enter", "8")
	if m.mode != modeForm {
		t.Fatal("a digit left the form")
	}
	m.Update(tea.MouseMsg{X: 1, Y: 0, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	has(t, frame(t, m), "Save the form", "because so")
	f.broken = "no such category"
	press(m, "ctrl+s")
	has(t, frame(t, m), "no such category", "because so") // refused: the form stays
	f.broken = ""
	press(m, "ctrl+s")
	f.wrote(t, "--why,because\nso,--category,art,--tags,")
	f.not(t, "--summary")
	if m.form != nil || m.docKind != docProposal {
		t.Fatal("the saved proposal is not on the screen")
	}
	press(m, "esc", "a", "enter")
	write(m, "-new")
	press(m, "enter", "esc", "esc")
	has(t, frame(t, m), "-new")
	press(m, "ctrl+s")
	f.wrote(t, "--json,add,--title,-new")
}

func TestIdeas(t *testing.T) {
	m, f := start(t)
	small(m)
	press(m, "7", "n")
	has(t, frame(t, m), "provider", "v preview", "claude")
	press(m, "v")
	has(t, frame(t, m), "PACK evil")
	press(m, "esc", "down", "enter")
	write(m, "pumps")
	press(m, "enter", "ctrl+s")
	f.wrote(t, "--json,propose,--count,6,--focus,pumps,--agent,claude")
	has(t, frame(t, m), "Run 2", "Kept: #4 #5", "again")
	press(m, "esc", "r")
	has(t, frame(t, m), "Latest runs")
}

func TestSchedule(t *testing.T) {
	m, f := start(t)
	small(m)
	f.state = "planned"
	press(m, "8")
	has(t, frame(t, m), "Automatic", "went out in the last hour", "not planned yet: 2", "#7", "[Open 1]", "Done 3", "Today 00", "Slot evil", "pinned")
	press(m, "/", "z", "z", "enter", "enter")
	has(t, frame(t, m), "filter: zz", "No slots.")
	press(m, "/")
	m.input.SetValue("slot")
	press(m, "enter")
	has(t, frame(t, m), "Slot evil")
	press(m, "esc", "i")
	has(t, frame(t, m), "Pace", "09:00–17:00", "config/schedule.toml")
	press(m, "esc", "P")
	f.wrote(t, "schedule/run --json,plan")
	has(t, frame(t, m), "Planned 2")
	press(m, "R", "esc")
	f.not(t, "replan")
	press(m, "R", "enter")
	f.wrote(t, "--json,replan")

	press(m, "enter")
	has(t, frame(t, m), "p pin", "u unpin", "h hold", "s send now", "x cancel")
	press(m, "p")
	m.input.SetValue("2020-01-01 10:00")
	press(m, "enter")
	has(t, frame(t, m), "passed")
	press(m, "p")
	m.input.SetValue("soon")
	press(m, "enter")
	has(t, frame(t, m), "Not a time")
	f.not(t, "--at")
	press(m, "p", "enter") // the time it has is offered
	f.wrote(t, "edit,9,--at,2")
	press(m, "u")
	f.wrote(t, "edit,9,--unpin")
	press(m, "h")
	write(m, "wait")
	press(m, "enter")
	f.wrote(t, "hold,9,--reason,wait")
	press(m, "s")
	has(t, frame(t, m), "to claude now?")
	f.not(t, "send,9")
	press(m, "enter")
	f.wrote(t, "send,9")
	press(m, "x", "enter")
	f.wrote(t, "cancel,9")
	f.state = "held"
	press(m, "ctrl+r", "r")
	f.wrote(t, "resume,9")
	press(m, "e", "enter")
	write(m, "codex")
	press(m, "enter", "ctrl+s")
	f.wrote(t, "edit,9,--agent,codex")
	f.state = "done"
	press(m, "ctrl+r", "s", "x", "p")
	if m.mode != modeDoc || len(m.acts()) != 0 {
		t.Fatal("a finished slot can be changed")
	}
}

// A module that is missing, stopped or broken shows as such and leaves the rest alone.
func TestFlowWithoutModules(t *testing.T) {
	m, f := start(t)
	f.off = true
	press(m, "ctrl+r", "7", "enter", "a", "n", "f", "m")
	has(t, frame(t, m), "The proposals module is not running.")
	press(m, "8", "P", "R", "i", "enter")
	has(t, frame(t, m), "The schedule module is not running.")
	f.not(t, "/proposals/")
	f.not(t, "/schedule/")
	f.off, f.broken = false, "config: "+hostile
	press(m, "ctrl+r")
	has(t, frame(t, m), "schedule: config: evil")
	if strings.Contains(frame(t, m), "first line") {
		t.Fatal("more than the reason is shown")
	}
	f.broken = ""
	press(m, "ctrl+r")
	has(t, frame(t, m), "Slot evil")
	f.broken = "gone" // the last data stays
	press(m, "ctrl+r")
	has(t, frame(t, m), "Slot evil", "gone")
	f.broken, f.off = "", true
	press(m, "ctrl+r")
	has(t, frame(t, m), "not running")
	press(m, "3")
	has(t, frame(t, m), "Ship evil")
}

func TestFlowEvents(t *testing.T) {
	m, f := start(t)
	event := func(action string) int {
		before := len(f.calls)
		f.events = append(f.events, map[string]any{"id": int(m.lastID) + 1, "ts": "2026-12-01T10:00:02Z", "action": action})
		m.drain(m.loadEvents(true))
		return len(f.calls) - before
	}
	if n := event("proposals.added"); n != 0 {
		t.Fatalf("a view nobody looks at made %d calls", n)
	}
	press(m, "7")
	if n := event("proposals.run.done"); n != 2 {
		t.Fatalf("%d calls for one change", n)
	}
	if n := event("core.module.run"); n != 0 {
		t.Fatalf("a run made %d calls", n)
	}
	press(m, "8")
	if n := event("proposals.approved"); n != 2 {
		t.Fatalf("%d calls for an approved proposal", n)
	}
	if m.loadStale() != nil {
		t.Fatal("a fresh view is stale")
	}
	m.looked["schedule"] = time.Now().Add(-time.Hour)
	if m.loadStale() == nil {
		t.Fatal("an old view is fresh")
	}
	press(m, "7", "f")
	list := m.prop.list
	m.Update(proposalsMsg{asked: []string{"list", "--status", "new"}, status: &base.ProposalsStatus{}})
	if len(m.prop.list) != len(list) {
		t.Fatal("an answer to an older question was taken")
	}
}

// No text of an agent moves the cursor, sets a title or reorders letters, on any screen that shows one.
func TestFlowHostile(t *testing.T) {
	m, f := start(t)
	f.state = "planned"
	for _, size := range [][2]int{{80, 24}, {20, 8}, {5, 5}, {200, 60}} {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		for _, l := range []string{"en", "pl"} {
			m.t = base.LoadTexts(l)
			for _, keys := range [][]string{{"7"}, {"enter"}, {"c"}, {"esc", "e"}, {"down", "enter"}, {"esc", "esc", "esc", "r"}, {"esc", "n"}, {"v"}, {"esc", "esc", "/"}, {"esc", ":"}, {"esc", "8"},
				{"i"}, {"esc", "enter"}, {"p"}, {"esc", "s"}, {"esc", "e"}, {"down", "enter"}, {"esc", "esc", "esc"}} {
				press(m, keys...)
				for m.mode == modeDoc && m.doc.ScrollPercent() < 1 {
					frame(t, m)
					m.doc.SetYOffset(m.doc.YOffset + m.doc.Height)
				}
				frame(t, m)
			}
			if m.mode != modeList || m.place != "schedule" {
				t.Fatalf("the walk ended in %s, mode %d", m.place, m.mode)
			}
		}
	}
}

func TestDayLine(t *testing.T) {
	m, _ := start(t)
	now := time.Date(2026, 12, 28, 12, 10, 0, 0, time.Local)
	st := &base.ScheduleStatus{}
	_, east := now.Zone()
	st.Offset, st.Hours.From, st.Hours.To = east/60, "22:00", "02:00"
	m.sched.status = st
	at := func(h int) base.Slot {
		return base.Slot{Status: "planned", At: time.Date(2026, 12, 28, h, 40, 0, 0, time.Local).Format(time.RFC3339)}
	}
	m.sched.live = []base.Slot{at(3), at(5), at(5), {Status: "held", At: "never"}}
	want := "Today 00 ····" + strings.Repeat("░", 3) + "■" + strings.Repeat("░", 3) + "2" + strings.Repeat("░", 12) + "│" + strings.Repeat("░", 19) + "···· 24"
	if got := ansi.Strip(m.dayLine(now)); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

// Every text the code asks for exists in both languages, and both hold the same keys.
func TestTexts(t *testing.T) {
	packs := map[string]map[string]string{}
	for _, l := range []string{"en", "pl"} {
		var p map[string]string
		b, err := os.ReadFile("../../locales/" + l + ".json")
		if err != nil || json.Unmarshal(b, &p) != nil {
			t.Fatal(l)
		}
		packs[l] = p
	}
	re := regexp.MustCompile(`"((?:act|key|field|hint|prop|slot|prompt|error|did|empty|needs|loading|place|manual)(?:\.[a-z_]+)+|loading|needs)"`)
	files, _ := os.ReadDir(".")
	for _, e := range files {
		if strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		b, _ := os.ReadFile(e.Name())
		for _, g := range re.FindAllStringSubmatch(string(b), -1) {
			for l, p := range packs {
				if p["module.interfaces-tui."+g[1]] == "" {
					t.Errorf("%s: no text for %s (%s)", l, g[1], e.Name())
				}
			}
		}
	}
	for k := range packs["en"] {
		if packs["pl"][k] == "" {
			t.Errorf("pl: no %s", k)
		}
	}
	if len(packs["en"]) != len(packs["pl"]) {
		t.Errorf("en has %d texts, pl %d", len(packs["en"]), len(packs["pl"]))
	}
}
