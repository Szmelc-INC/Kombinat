package term

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"kombinat/interfaces-tui/src/base"
)

// The schedule view drives the schedule module's cli, as its page in the web interface does. The mode, the
// pace and the hours are shown, not edited: they are config.

var slotStates = []string{"open", "planned", "held", "sending", "sent", "done", "failed", "cancelled", "all"}

// schedule is what the view holds.
type schedule struct {
	filter string // a state, open or all
	list   []base.Slot
	live   []base.Slot          // the open slots, for the day line
	status *base.ScheduleStatus // nil: nothing loaded yet
	open   *base.Slot           // the slot in the open document
}

type scheduleMsg struct {
	filter     string
	list, live []base.Slot
	status     *base.ScheduleStatus
	err        error
}

func (m *Model) loadSchedule() tea.Cmd {
	filter := m.sched.filter
	return func() tea.Msg {
		got := scheduleMsg{filter: filter, status: &base.ScheduleStatus{}}
		if got.err = m.c.CLI("schedule", "", got.status, "status"); got.err != nil {
			return got
		}
		if got.err = m.c.CLI("schedule", "", &got.live, "list", "--status", "open", "--limit", "300"); got.err != nil {
			return got
		}
		if got.list = got.live; filter != "open" {
			got.list = nil
			got.err = m.c.CLI("schedule", "", &got.list, "list", "--status", filter, "--limit", "100")
		} else {
			got.list = slices.Clone(got.live)
			slices.SortStableFunc(got.list, func(a, b base.Slot) int { return strings.Compare(slotTime(a), slotTime(b)) })
		}
		return got
	}
}

// slotTime is the time that counts for a slot: planned, or sent.
func slotTime(s base.Slot) string {
	if s.Waits() || s.SentAt == "" {
		return s.At
	}
	return s.SentAt
}

func (m *Model) gotSchedule(msg scheduleMsg) {
	if msg.filter != m.sched.filter {
		return // an answer to an older question
	}
	if m.failed("schedule", msg.err) {
		return
	}
	m.sched.list, m.sched.live, m.sched.status = msg.list, msg.live, msg.status
}

// why says in the reader's language what the module's gate checks, in the gate's order.
func (m *Model) why() string {
	st := m.sched.status
	p, s, n := st.Pace, st.Sends, strconv.Itoa
	switch {
	case st.Mode == "off" || st.Mode == "plan":
		return m.t.T("slot.why." + st.Mode)
	case st.CanSend:
		return m.t.T("slot.why.open")
	case !st.InHours:
		return m.t.T("slot.why.hours", "from", st.Hours.From, "to", st.Hours.To)
	case s.InFlight >= p.MaxInFlight:
		return m.t.T("slot.why.flight", "n", n(s.InFlight), "max", n(p.MaxInFlight))
	case s.WaitingStamp >= p.MaxWaitingStamp:
		return m.t.T("slot.why.stamp", "n", n(s.WaitingStamp), "max", n(p.MaxWaitingStamp))
	case s.LastHour >= p.PerHour:
		return m.t.T("slot.why.hour", "n", n(s.LastHour), "max", n(p.PerHour))
	case s.Today >= p.PerDay:
		return m.t.T("slot.why.day", "n", n(s.Today), "max", n(p.PerDay))
	case s.LastSent != "":
		return m.t.T("slot.why.gap", "n", n(p.MinGapMinutes), "at", base.When(s.LastSent))
	}
	return st.Gate
}

func (m *Model) scheduleHead() []string {
	st := m.sched.status
	if st == nil {
		return nil
	}
	line := fmt.Sprintf("%s: %s · %s: %d/%d · %s: %d", m.t.T("slot.mode"), known(m.t, "slot.mode.", st.Mode), m.t.T("slot.today"), st.Sends.Today, st.Pace.PerDay,
		m.t.T("slot.running"), st.Sends.InFlight+st.Sends.WaitingStamp)
	if st.NextDue != "" {
		next, now := base.When(st.NextDue), time.Now() // as short as it can be read: the line is full in Polish
		next = strings.TrimPrefix(strings.TrimPrefix(next, now.Format("2006-01-02 ")), now.Format("2006-"))
		line += " · " + m.t.T("slot.next") + ": " + next
	}
	why := m.st.silver
	if st.CanSend {
		why = m.st.accent
	}
	out := m.wrap(strings.Fields(base.Line(line)), " ", m.st.bold.Render)
	out = append(out, m.wrap(strings.Fields(base.Line(m.why())), " ", why.Render)...)
	var rest []string
	if st.Waiting > 0 {
		rest = append(rest, m.t.T("slot.waiting", "n", strconv.Itoa(st.Waiting)))
	}
	if len(st.ForHuman) > 0 {
		rest = append(rest, m.t.T("slot.forhuman", "ids", "#"+strings.Trim(strings.ReplaceAll(fmt.Sprint(st.ForHuman), " ", " #"), "[]")))
	}
	if len(rest) > 0 {
		out = append(out, m.st.silver.Render(base.Line(strings.Join(rest, " · "))))
	}
	for i, n := range st.Notes {
		if i < 2 {
			out = append(out, m.st.bad.Render(base.Line(n)))
		}
	}
	all := 0
	for _, n := range st.Counts {
		all += n
	}
	out = append(out, m.dayLine(time.Now()))
	out = append(out, m.chips("slot.state.", slotStates, m.sched.filter, func(s string) int {
		switch s {
		case "all":
			return all
		case "open":
			return st.Counts["planned"] + st.Counts["held"] + st.Counts["sending"] + st.Counts["sent"]
		}
		return st.Counts[s]
	})...)
	return append(out, "")
}

// dayLine draws today in half hours: dots inside the hours, shade outside, a bar at the current half hour,
// a square or a number where open slots stand.
func (m *Model) dayLine(now time.Time) string {
	st := m.sched.status
	server := time.FixedZone("", st.Offset*60)
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	count := make([]int, 48)
	for _, s := range m.sched.live {
		if at, err := time.Parse(time.RFC3339, slotTime(s)); err == nil {
			if at = at.In(now.Location()); at.Year() == now.Year() && at.YearDay() == now.YearDay() {
				count[at.Hour()*2+at.Minute()/30]++
			}
		}
	}
	var b strings.Builder
	for i, n := range count {
		at := time.Date(start.Year(), start.Month(), start.Day(), i/2, i%2*30, 0, 0, start.Location())
		hm, from, to := at.In(server).Format("15:04"), st.Hours.From, st.Hours.To
		in := from == to || from < to && hm >= from && hm < to || from > to && (hm >= from || hm < to)
		switch {
		case n > 9:
			b.WriteString(m.st.accent.Render("+"))
		case n > 1:
			b.WriteString(m.st.accent.Render(strconv.Itoa(n)))
		case n == 1:
			b.WriteString(m.st.accent.Render("■"))
		case i == now.Hour()*2+now.Minute()/30:
			b.WriteString(m.st.bold.Render("│"))
		case in:
			b.WriteString(m.st.mute.Render("·"))
		default:
			b.WriteString(m.st.mute.Render("░"))
		}
	}
	return m.st.mute.Render(m.t.T("slot.day")+" 00 ") + b.String() + m.st.mute.Render(" 24")
}

func (m *Model) shownSlots() []base.Slot {
	var out []base.Slot
	for _, s := range m.sched.list {
		if m.matches(s.Title, s.Category, s.Agent) {
			out = append(out, s)
		}
	}
	return out
}

func (m *Model) slotRow(i int) (string, lipgloss.Style) {
	list := m.shownSlots()
	s := list[i]
	st := m.st.text
	switch s.Status {
	case "sending", "sent":
		st = m.st.accent
	case "held":
		st = m.st.bold
	case "failed":
		st = m.st.bad
	case "done", "cancelled":
		st = m.st.mute
	}
	// The day stands only where it changes, so the slots of one day read as a block.
	day, hour, _ := strings.Cut(dash(base.When(slotTime(s))), " ")
	if i > m.top() {
		if before, _, _ := strings.Cut(base.When(slotTime(list[i-1])), " "); before == day {
			day = ""
		}
	}
	pin := ""
	if s.Pinned {
		pin = m.t.T("slot.pinned")
	}
	return cells(10, day, 5, hour, 5, fmt.Sprintf("#%d", s.ID), 12, m.t.T("slot.state."+s.Status), 9, pin, 0, s.Title), st
}

func (m *Model) keySchedule(key string) tea.Cmd {
	switch key {
	case "f", "F":
		m.sched.filter = turn(slotStates, m.sched.filter, key == "f", func(s string) bool {
			return s == "open" || s == "all" || m.sched.status == nil || m.sched.status.Counts[s] > 0
		})
		m.cursor["schedule"] = 0
		return m.load("schedule")
	case "P":
		return m.planSlots()
	case "R":
		m.replanSlots()
	case "i":
		if m.sched.status != nil {
			m.showDoc(m.paceDoc())
		}
	case "enter":
		if list := m.shownSlots(); len(list) > 0 {
			return m.openSlot(list[m.at()].ID)
		}
	}
	return nil
}

func (m *Model) planSlots() tea.Cmd {
	t := m.t
	return func() tea.Msg {
		var got struct{ Planned, Held, Cancelled []any }
		err := m.c.CLI("schedule", "", &got, "plan")
		return doneMsg{text: t.T("slot.did.plan", "planned", strconv.Itoa(len(got.Planned)), "held", strconv.Itoa(len(got.Held)), "cancelled", strconv.Itoa(len(got.Cancelled))),
			err: err, reload: []string{"schedule"}}
	}
}

func (m *Model) replanSlots() {
	t := m.t
	m.confirm(t.T("slot.ask.replan"), func() tea.Cmd {
		return func() tea.Msg {
			var got struct {
				Moved map[string]any `json:"moved"`
			}
			err := m.c.CLI("schedule", "", &got, "replan")
			return doneMsg{text: t.T("slot.did.replan", "n", strconv.Itoa(len(got.Moved))), err: err, reload: []string{"schedule"}}
		}
	})
}

func (m *Model) paceDoc() docMsg {
	st, n := m.sched.status, strconv.Itoa
	p, s := st.Pace, st.Sends
	hours := st.Hours.From + "–" + st.Hours.To
	if st.Hours.From == st.Hours.To {
		hours = m.t.T("slot.always")
	}
	of := func(a, b int) string { return m.t.T("slot.of", "n", n(a), "max", n(b)) }
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s\n%s\n\n", m.t.T("slot.mode"), known(m.t, "slot.mode.", st.Mode), m.why())
	for _, x := range [][2]string{{"slot.pace.hour", of(s.LastHour, p.PerHour)}, {"slot.pace.day", of(s.Today, p.PerDay)}, {"slot.pace.flight", of(s.InFlight, p.MaxInFlight)},
		{"slot.pace.stamp", of(s.WaitingStamp, p.MaxWaitingStamp)}, {"slot.pace.gap", m.t.T("slot.minutes", "n", n(p.MinGapMinutes))}, {"slot.pace.hours", hours},
		{"slot.agent", st.Agent}, {"slot.pace.free", base.When(st.NextFree)}} {
		fmt.Fprintf(&b, "%s: %s\n", m.t.T(x[0]), base.Line(x[1]))
	}
	return docMsg{title: m.t.T("slot.pace"), body: b.String() + "\n" + m.t.T("slot.pace.help")}
}

// ---- one slot

func (m *Model) openSlot(id int64) tea.Cmd {
	t := m.t
	return func() tea.Msg {
		var s base.Slot
		if err := m.c.CLI("schedule", "", &s, "show", strconv.FormatInt(id, 10)); err != nil {
			return docMsg{err: err}
		}
		return docMsg{kind: docSlot, id: id, state: s.Status, slot: &s, title: fmt.Sprintf("#%d %s", id, s.Title), body: slotText(t, s)}
	}
}

func slotText(t base.Texts, s base.Slot) string {
	var b strings.Builder
	fact := func(label, v string) {
		if v != "" {
			fmt.Fprintf(&b, "%s: %s\n", t.T(label), base.Line(v))
		}
	}
	fact("field.state", t.T("slot.state."+s.Status))
	if s.At != "" {
		at := base.When(s.At)
		if s.Pinned {
			at += " (" + t.T("slot.pinned") + ")"
		}
		fact("slot.at", at)
	}
	fact("prop.reason", s.Reason)
	fact("slot.proposal", fmt.Sprintf("#%d", s.Proposal))
	fact("prop.field.category", s.Category)
	fact("prop.field.effort", s.Effort)
	if s.Impact > 0 {
		fact("prop.field.impact", fmt.Sprintf("%d/5", s.Impact))
	}
	if s.Hint != "" {
		fact("prop.field.agent_hint", known(t, "prop.agent_hint.", s.Hint))
	}
	fact("slot.dir", s.Dir)
	fact("slot.agent", s.Agent)
	if s.Job > 0 {
		fact("slot.job", fmt.Sprintf("%d, %s (%s)", s.Job, s.SentAgent, dash(s.JobState)))
	}
	if s.SentAt != "" {
		fact("slot.sent", base.When(s.SentAt)+", "+s.SentBy)
	}
	if s.Finished != "" {
		fact("slot.finished", base.When(s.Finished))
	}
	if s.Note != "" {
		fmt.Fprintf(&b, "\n%s\n%s\n", t.T("slot.note"), inset(s.Note))
	}
	fmt.Fprintf(&b, "\n%s\n", t.T("field.history"))
	for i := len(s.History) - 1; i >= 0; i-- {
		h := s.History[i]
		fmt.Fprintf(&b, "  %s · %s · %s", base.When(h.At), base.Line(h.Actor), known(t, "slot.action.", h.Action))
		if h.Note != "" {
			b.WriteString(" – " + base.Line(h.Note))
		}
		b.WriteString("\n")
	}
	return b.String()
}

func (m *Model) slotActs() []act {
	s := m.sched.open
	if !s.Waits() {
		return nil
	}
	id := strconv.FormatInt(s.ID, 10)
	run := func(said string, args ...string) tea.Cmd {
		t, then := m.t, m.again(docSlot, s.ID)
		return func() tea.Msg {
			var got base.Slot
			err := m.c.CLI("schedule", "", &got, args...)
			return doneMsg{text: t.T(said, "id", id, "at", base.When(got.At), "job", strconv.FormatInt(got.Job, 10)), err: err, reload: []string{"schedule"}, then: then}
		}
	}
	because := func(ask, said, cmd string) func() tea.Cmd {
		return func() tea.Cmd {
			m.ask(m.t.T(ask, "id", id), "", func(text string) tea.Cmd {
				if text == "" {
					return run(said, cmd, id)
				}
				return run(said, cmd, id, "--reason", text)
			})
			return nil
		}
	}
	out := []act{{"p", "act.pin", func() tea.Cmd {
		now := time.Now()
		at := now.Add(5 * time.Minute)
		if t, err := time.Parse(time.RFC3339, s.At); err == nil && t.After(now) {
			at = t
		}
		m.ask(m.t.T("slot.ask.pin", "id", id), at.Local().Format("2006-01-02 15:04"), func(text string) tea.Cmd {
			t, ok := base.ReadTime(text, time.Now())
			if !ok {
				m.say(m.t.T("slot.time"), true)
				return nil
			}
			// A time that has passed would send the slot at once in auto mode.
			if t.Before(time.Now().Add(-time.Minute)) {
				m.say(m.t.T("slot.past"), true)
				return nil
			}
			return run("slot.did.pin", "edit", id, "--at", t.Format(time.RFC3339))
		})
		return nil
	}}}
	if s.Pinned {
		out = append(out, act{"u", "act.unpin", func() tea.Cmd { return run("slot.did.unpin", "edit", id, "--unpin") }})
	}
	if s.Status == "planned" {
		out = append(out, act{"h", "act.hold", because("slot.ask.hold", "slot.did.hold", "hold")})
	} else {
		out = append(out, act{"r", "act.resume", func() tea.Cmd { return run("slot.did.resume", "resume", id) }})
	}
	return append(out, act{"s", "act.send", func() tea.Cmd {
		agent := s.Agent
		if agent == "" && m.sched.status != nil {
			agent = m.sched.status.Agent
		}
		m.confirm(m.t.T("slot.ask.send", "id", id, "agent", base.Line(dash(agent))), func() tea.Cmd { return run("slot.did.send", "send", id) })
		return nil
	}}, act{"x", "act.cancel", because("slot.ask.cancel", "slot.did.cancel", "cancel")}, act{"e", "act.edit", func() tea.Cmd { m.slotForm(s); return nil }})
}

func (m *Model) slotForm(s *base.Slot) {
	t := m.t
	m.openForm(&form{title: fmt.Sprintf("%s #%d", t.T("slot.edit"), s.ID), fields: []*field{
		{key: "agent", label: t.T("slot.agent.own"), value: s.Agent}, {key: "note", label: t.T("slot.note.help"), kind: fieldText, value: s.Note, limit: 1000}},
		submit: func(f *form) tea.Cmd {
			id := strconv.FormatInt(s.ID, 10)
			args := []string{"edit", id}
			if x := f.get("agent"); x.value != x.old {
				args = append(args, "--agent", strings.TrimSpace(x.value))
				if args[3] == "" {
					args[3] = "auto"
				}
			}
			if x := f.get("note"); x.value != x.old {
				args = append(args, "--note", x.value)
			}
			if len(args) == 2 {
				m.closeForm()
				return nil
			}
			return func() tea.Msg {
				return doneMsg{text: t.T("slot.did.edit", "id", id), err: m.c.CLI("schedule", "", nil, args...), reload: []string{"schedule"}, form: f,
					ok: func() tea.Cmd { return m.openSlot(s.ID) }}
			}
		}})
}

// ---- shared by both views

// chips lists the states with their counts; a state nothing is in shows only when it is chosen.
func (m *Model) chips(prefix string, states []string, chosen string, count func(string) int) []string {
	var parts []string
	for i, s := range states {
		n := count(s)
		text := fmt.Sprintf(" %s %d ", m.t.T(prefix+s), n)
		if s == chosen {
			text = "[" + text[1:len(text)-1] + "]" // seen without colors too
		}
		switch {
		case s == chosen:
			parts = append(parts, m.st.tab.Render(text))
		case n > 0 || i == 0 || i == len(states)-1:
			parts = append(parts, m.st.silver.Render(text))
		}
	}
	return m.wrap(parts, "", func(s ...string) string { return s[0] })
}

// turn is the next or previous state that has something to show.
func turn(states []string, now string, next bool, shown func(string) bool) string {
	i := max(0, slices.Index(states, now))
	for range states {
		if next {
			i++
		} else {
			i--
		}
		i = (i + len(states)) % len(states)
		if shown(states[i]) {
			break
		}
	}
	return states[i]
}
