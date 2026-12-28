package term

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"kombinat/interfaces-tui/src/base"
)

// The proposals view drives the proposals module's cli, as its page in the web interface does: the module
// decides what is allowed, this file only shows and asks.

var proposalStates = []string{"new", "approved", "rejected", "taken", "done", "all"}

const proposalPage = 100

// proposals is what the view holds.
type proposals struct {
	filter string // a state or all
	limit  int
	list   []base.Proposal
	status *base.ProposalsStatus // nil: nothing loaded yet
	open   *base.Proposal        // the proposal in the open document
	human  func(string) bool     // whether an actor stands for the human there
}

type proposalsMsg struct {
	asked  []string
	list   []base.Proposal
	status *base.ProposalsStatus
	err    error
}

func (m *Model) proposalArgs() []string {
	args := []string{"list", "--status", m.prop.filter, "--limit", strconv.Itoa(m.prop.limit)}
	if m.place == "proposals" && m.filter != "" {
		args = append(args, "--grep", m.filter)
	}
	return args
}

func (m *Model) loadProposals() tea.Cmd {
	args := m.proposalArgs()
	return func() tea.Msg {
		got := proposalsMsg{asked: args, status: &base.ProposalsStatus{}}
		// The list reads finished answers of the proposer first, so the counts come after it.
		if got.err = m.c.CLI("proposals", "", &got.list, args...); got.err == nil {
			got.err = m.c.CLI("proposals", "", got.status, "status")
		}
		return got
	}
}

func (m *Model) gotProposals(msg proposalsMsg) {
	if !slices.Equal(msg.asked, m.proposalArgs()) {
		return // an answer to an older question
	}
	if m.failed("proposals", msg.err) {
		return
	}
	m.prop.list, m.prop.status = msg.list, msg.status
}

func (m *Model) proposalsHead() []string {
	st := m.prop.status
	if st == nil {
		return nil
	}
	all := 0
	for _, n := range st.Counts {
		all += n
	}
	out := m.chips("prop.status.", proposalStates, m.prop.filter, func(s string) int {
		if s == "all" {
			return all
		}
		return st.Counts[s]
	})
	info := m.t.T("prop.runs.empty")
	if run := st.Active; run != nil || st.Last != nil {
		if run == nil {
			run = st.Last
		}
		info = runLine(m.t, *run)
	}
	if len(m.prop.list) >= m.prop.limit {
		info = m.t.T("prop.more", "n", strconv.Itoa(m.prop.limit)) + " · " + info
	}
	return append(out, m.st.mute.Render(base.Line(info)), "")
}

func (m *Model) proposalRow(i int) (string, lipgloss.Style) {
	p := m.prop.list[i]
	st := m.st.text
	switch p.Status {
	case "approved", "taken":
		st = m.st.accent
	case "rejected":
		st = m.st.bad
	case "done":
		st = m.st.mute
	}
	impact := "–"
	if p.Impact > 0 {
		impact = fmt.Sprintf("%d/5", p.Impact)
	}
	row := []any{5, fmt.Sprintf("#%d", p.ID)}
	if m.prop.filter == "all" {
		row = append(row, 13, m.t.T("prop.status."+p.Status))
	}
	return cells(append(row, 9, p.Category, 2, dash(p.Effort), 3, impact, 10, p.ProposedBy, 0, p.Title)...), st
}

func (m *Model) keyProposals(key string) tea.Cmd {
	switch key {
	case "f", "F":
		m.prop.filter = turn(proposalStates, m.prop.filter, key == "f", func(s string) bool {
			return s == "new" || s == "all" || m.prop.status == nil || m.prop.status.Counts[s] > 0
		})
		m.prop.limit, m.cursor["proposals"] = proposalPage, 0
		return m.load("proposals")
	case "m":
		if len(m.prop.list) >= m.prop.limit {
			m.prop.limit += proposalPage
			return m.load("proposals")
		}
	case "a":
		return m.proposalForm(nil)
	case "n":
		return m.ideasForm()
	case "r":
		return m.openIdeas(0)
	case "enter":
		if len(m.prop.list) > 0 {
			return m.openProposal(m.prop.list[m.at()].ID)
		}
	}
	return nil
}

// ---- one proposal

func (m *Model) openProposal(id int64) tea.Cmd {
	t := m.t
	return func() tea.Msg {
		var p base.Proposal
		if err := m.c.CLI("proposals", "", &p, "show", strconv.FormatInt(id, 10)); err != nil {
			return docMsg{err: err}
		}
		var cfg base.ProposalsConfig
		if err := m.c.CLI("proposals", "", &cfg, "config"); err != nil {
			return docMsg{err: err}
		}
		return docMsg{kind: docProposal, id: id, state: p.Status, proposal: &p, human: cfg.Human,
			title: fmt.Sprintf("#%d %s", id, p.Title), body: proposalText(t, p)}
	}
}

var proposalFields = []string{"title", "summary", "why", "first_step", "category", "horizon", "effort", "impact", "agent_hint", "tags", "sources", "project"}

func fieldValue(f base.Fields, key string) string {
	switch key {
	case "title":
		return f.Title
	case "summary":
		return f.Summary
	case "why":
		return f.Why
	case "first_step":
		return f.FirstStep
	case "category":
		return f.Category
	case "horizon":
		return f.Horizon
	case "effort":
		return f.Effort
	case "impact":
		if f.Impact > 0 {
			return strconv.Itoa(f.Impact)
		}
		return ""
	case "agent_hint":
		return f.Hint
	case "tags":
		return strings.Join(f.Tags, ", ")
	case "sources":
		return strings.Join(f.Sources, "\n")
	}
	return f.Project
}

// inset puts every line of foreign text behind an indent, so it cannot pass for a line of this program.
func inset(s string) string { return "  " + strings.ReplaceAll(base.Clean(s), "\n", "\n  ") }

func dash(s string) string {
	if s == "" {
		return "–"
	}
	return s
}

func proposalText(t base.Texts, p base.Proposal) string {
	var b strings.Builder
	fact := func(label, v string) {
		if v != "" {
			fmt.Fprintf(&b, "%s: %s\n", label, base.Line(v))
		}
	}
	change := func(key, before, after string) {
		fmt.Fprintf(&b, "  %s: %s → %s\n", t.T("prop.field."+key), dash(base.Line(before)), dash(base.Line(after)))
	}
	fact(t.T("field.state"), t.T("prop.status."+p.Status))
	if p.DecidedBy != "" {
		fact(t.T("prop.decided"), p.DecidedBy+", "+base.When(p.DecidedAt))
	}
	fact(t.T("prop.reason"), p.Reason)
	for _, k := range []string{"summary", "why", "first_step"} {
		if v := fieldValue(p.Fields, k); v != "" {
			fmt.Fprintf(&b, "\n%s\n%s\n", t.T("prop.field."+k), inset(v))
		}
	}
	b.WriteString("\n")
	for _, k := range proposalFields[4:] {
		v := fieldValue(p.Fields, k)
		if v != "" && (k == "horizon" || k == "agent_hint") {
			v = t.T("prop." + k + "." + v)
		} else if v != "" && k == "impact" {
			v += "/5"
		} else if k == "sources" {
			v = strings.Join(p.Sources, "; ")
		}
		fact(t.T("prop.field."+k), v)
	}
	by := p.ProposedBy
	if p.Run > 0 {
		by += " (" + t.T("prop.run.n", "id", strconv.FormatInt(p.Run, 10)) + ")"
	}
	fact(t.T("prop.by"), by)
	fact(t.T("prop.created"), base.When(p.Created))
	if p.Original != nil {
		fmt.Fprintf(&b, "\n%s\n", t.T("prop.original"))
		same := true
		for _, k := range proposalFields {
			if o, v := fieldValue(*p.Original, k), fieldValue(p.Fields, k); o != v {
				change(k, o, v)
				same = false
			}
		}
		if same {
			b.WriteString("  " + t.T("prop.original.same") + "\n")
		}
	}
	fmt.Fprintf(&b, "\n%s: %d\n", t.T("field.comments"), len(p.Comments))
	for _, c := range p.Comments {
		fmt.Fprintf(&b, "  %s · %s\n%s\n", base.Line(c.Actor), base.When(c.At), "  "+strings.ReplaceAll(inset(c.Text), "\n", "\n  "))
	}
	fmt.Fprintf(&b, "\n%s\n", t.T("field.history"))
	for i := len(p.History) - 1; i >= 0; i-- {
		h := p.History[i]
		fmt.Fprintf(&b, "  %s · %s · %s", base.When(h.At), base.Line(h.Actor), known(t, "prop.action.", h.Action))
		if h.Data.Reason != "" {
			b.WriteString(" – " + base.Line(h.Data.Reason))
		}
		if h.Data.Dropped != "" {
			b.WriteString(" – " + t.T("prop.field.project") + ": " + base.Line(h.Data.Dropped))
		}
		b.WriteString("\n")
		for _, k := range proposalFields {
			if c, ok := h.Data.Changes[k]; ok {
				b.WriteString("  ")
				change(k, anyText(c.Before), anyText(c.After))
			}
		}
	}
	return b.String()
}

// known is a closed word in the reader's language, and any other as it came.
func known(t base.Texts, prefix, word string) string {
	if s := t.T(prefix + word); s != prefix+word {
		return s
	}
	return base.Line(word)
}

func anyText(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case []any:
		var out []string
		for _, x := range v {
			out = append(out, anyText(x))
		}
		return strings.Join(out, ", ")
	}
	return fmt.Sprint(v)
}

// act is one key an open document takes in its state.
type act struct {
	key, text string
	do        func() tea.Cmd
}

func (m *Model) proposalActs() []act {
	p := m.prop.open
	id := strconv.FormatInt(p.ID, 10)
	do := func(cmd string) func() tea.Cmd {
		return func() tea.Cmd { return m.decide(p.ID, "prop.did."+cmd, nil, cmd, id) }
	}
	open := p.Status == "new" || p.Status == "approved"
	var out []act
	if p.Status == "new" {
		out = append(out, act{"a", "act.approve", func() tea.Cmd {
			m.confirm(m.t.T("prop.ask.approve", "id", id), do("approve"))
			return nil
		}})
	}
	if open {
		out = append(out, act{"r", "act.reject", func() tea.Cmd {
			label := "prop.ask.reject"
			if m.prop.human(p.ProposedBy) {
				label = "prop.ask.reject.free"
			}
			m.ask(m.t.T(label, "id", id), "", func(s string) tea.Cmd {
				return m.decide(p.ID, "prop.did.reject", nil, "reject", id, "--reason", s)
			})
			for _, c := range []string{"later", "big", "exists", "useless", "vague", "risky"} {
				m.ready = append(m.ready, m.t.T("prop.chip."+c))
			}
			return nil
		}})
	}
	if p.Status == "approved" || p.Status == "rejected" {
		out = append(out, act{"o", "act.reopen", do("reopen")})
	}
	if open || p.Status == "rejected" {
		out = append(out, act{"e", "act.edit", func() tea.Cmd { return m.proposalForm(p) }})
	}
	if p.Status == "rejected" {
		out = append(out, act{"x", "act.purge", func() tea.Cmd {
			m.confirm(m.t.T("prop.ask.purge", "id", id), func() tea.Cmd {
				return m.decide(p.ID, "prop.did.purge", func() tea.Cmd { m.mode = modeList; return nil }, "purge", id)
			})
			return nil
		}})
	}
	return append(out, act{"c", "act.comment", func() tea.Cmd {
		m.edit(m.t.T("prompt.comment", "id", id), m.drafts[p.ID], 2000, func(s string) tea.Cmd {
			if m.drafts[p.ID] = s; s == "" {
				return nil
			}
			said, then := m.t.T("did.comment", "id", id), m.again(docProposal, p.ID)
			return func() tea.Msg {
				return doneMsg{text: said, err: m.c.CLI("proposals", s, nil, "comment", id, "-"), reload: []string{"proposals"}, then: then,
					ok: func() tea.Cmd { delete(m.drafts, p.ID); return nil }}
			}
		})
		return nil
	}})
}

// decide runs one command on a proposal, then loads the list and the open document again.
func (m *Model) decide(id int64, said string, ok func() tea.Cmd, args ...string) tea.Cmd {
	text, then := m.t.T(said, "id", strconv.FormatInt(id, 10)), m.again(docProposal, id)
	if ok != nil {
		then = nil
	}
	return func() tea.Msg {
		return doneMsg{text: text, err: m.c.CLI("proposals", "", nil, args...), reload: []string{"proposals"}, then: then, ok: ok}
	}
}

// ---- add and edit

func (m *Model) proposalForm(p *base.Proposal) tea.Cmd {
	t := m.t
	return func() tea.Msg {
		var cfg base.ProposalsConfig
		if err := m.c.CLI("proposals", "", &cfg, "config"); err != nil {
			return formMsg{err: err}
		}
		f := &form{title: t.T("prop.add")}
		var now base.Fields
		if p != nil {
			now, f.title = p.Fields, fmt.Sprintf("%s #%d", t.T("prop.edit"), p.ID)
			if p.Original == nil && !cfg.Human(p.ProposedBy) {
				f.note = t.T("prop.edit.keeps")
			}
		}
		options := map[string][]string{"horizon": {"", "continue", "new"}, "effort": {"", "S", "M", "L", "XL"}, "impact": {"", "1", "2", "3", "4", "5"},
			"agent_hint": {"", "code", "research", "write", "ops", "art", "human"}}
		if now.Impact > 0 {
			options["impact"] = options["impact"][1:] // the module cannot take a set impact back
		}
		for _, c := range cfg.Categories {
			options["category"] = append(options["category"], c.Name)
		}
		if !slices.Contains(options["category"], now.Category) {
			options["category"] = append([]string{now.Category}, options["category"]...)
		}
		for _, k := range proposalFields {
			x := &field{key: k, label: t.T("prop.field." + k), value: fieldValue(now, k), options: options[k]}
			switch k {
			case "summary", "why", "first_step", "sources":
				x.kind, x.limit = fieldText, map[string]int{"summary": 2000, "why": 1000, "first_step": 500}[k]
			case "horizon", "agent_hint":
				x.kind, x.word = fieldChoice, func(v string) string { return known(t, "prop."+k+".", v) }
			case "category", "effort", "impact":
				x.kind = fieldChoice
			}
			if k == "tags" || k == "sources" || k == "project" {
				x.help = x.label + ": " + t.T("prop."+k+".help")
			}
			f.fields = append(f.fields, x)
		}
		f.submit = func(f *form) tea.Cmd { return m.saveProposal(f, p) }
		return formMsg{form: f}
	}
}

// proposalFlags turns the changed fields into the module's flags; nothing changed gives none.
func proposalFlags(f *form) []string {
	flag := map[string]string{"first_step": "--first-step", "agent_hint": "--hint"}
	var args []string
	for _, x := range f.fields {
		if x.value == x.old {
			continue
		}
		if x.key == "tags" || x.key == "sources" {
			sep := map[string]string{"tags": ",", "sources": "\n"}[x.key]
			none := true
			for _, v := range strings.Split(x.value, sep) {
				if v = strings.TrimSpace(v); v != "" {
					args, none = append(args, "--"+strings.TrimSuffix(x.key, "s"), v), false
				}
			}
			if none {
				args = append(args, "--"+x.key, "")
			}
			continue
		}
		name := flag[x.key]
		if name == "" {
			name = "--" + x.key
		}
		args = append(args, name, strings.TrimSpace(x.value))
	}
	return args
}

func (m *Model) saveProposal(f *form, p *base.Proposal) tea.Cmd {
	args := proposalFlags(f)
	if len(args) == 0 {
		m.closeForm()
		return nil
	}
	t := m.t
	return func() tea.Msg {
		var got struct {
			ID int64 `json:"id"`
		}
		said, id := "prop.did.add", int64(0)
		var err error
		if p == nil {
			err = m.c.CLI("proposals", "", &got, append([]string{"add"}, args...)...)
			id = got.ID
		} else {
			said, id = "prop.did.edit", p.ID
			err = m.c.CLI("proposals", "", nil, append([]string{"edit", strconv.FormatInt(id, 10)}, args...)...)
		}
		return doneMsg{text: t.T(said, "id", strconv.FormatInt(id, 10)), err: err, reload: []string{"proposals"}, form: f,
			ok: func() tea.Cmd { return m.openProposal(id) }}
	}
}

// ---- runs of the proposer

func runLine(t base.Texts, r base.Ideas) string {
	note := r.Error
	if r.Status == "done" {
		note = t.T("prop.run.result", "kept", strconv.Itoa(len(r.Kept)), "skipped", strconv.Itoa(len(r.Skipped)))
	} else if note == "" {
		note = t.T("prop.run.asked", "n", strconv.Itoa(r.Count), "agent", r.Agent)
	}
	return fmt.Sprintf("%s · %s · %s · %s", t.T("prop.run.n", "id", strconv.FormatInt(r.ID, 10)), base.When(r.Created), known(t, "prop.run.", r.Status), note)
}

// ideasForm asks what a run needs; while one is under way it shows that run.
func (m *Model) ideasForm() tea.Cmd {
	t := m.t
	return func() tea.Msg {
		var st base.ProposalsStatus
		var cfg base.ProposalsConfig
		if err := m.c.CLI("proposals", "", &st, "status"); err != nil {
			return formMsg{err: err}
		}
		if st.Active != nil {
			return m.ideas(t, st.Active.ID)
		}
		if err := m.c.CLI("proposals", "", &cfg, "config"); err != nil {
			return formMsg{err: err}
		}
		opts := func(f *form) []string {
			args := []string{"--count", strings.TrimSpace(f.get("count").value)}
			if s := strings.TrimSpace(f.get("focus").value); s != "" {
				args = append(args, "--focus", s)
			}
			return args
		}
		return formMsg{form: &form{title: t.T("prop.run.new"), note: t.T("prop.run.help"),
			fields: []*field{{key: "count", label: t.T("prop.run.count"), value: strconv.Itoa(cfg.Proposer.Count)},
				{key: "focus", label: t.T("prop.run.focus")}, {key: "agent", label: t.T("prop.run.agent"), value: st.Agent}},
			submit: func(f *form) tea.Cmd {
				args := append(append([]string{"propose"}, opts(f)...), "--agent", strings.TrimSpace(f.get("agent").value))
				m.say(t.T("running", "name", "proposals"), false)
				return func() tea.Msg {
					var r base.Ideas
					err := m.c.CLI("proposals", "", &r, args...)
					return doneMsg{text: t.T("prop.run.started", "id", strconv.FormatInt(r.ID, 10)), err: err, reload: []string{"proposals"}, form: f,
						ok: func() tea.Cmd { return m.openIdeas(r.ID) }}
				}
			},
			preview: func(f *form) tea.Cmd {
				args := append([]string{"pack"}, opts(f)...)
				return func() tea.Msg {
					var p struct {
						Prompt   string        `json:"prompt"`
						Bytes    int           `json:"bytes"`
						Limit    int           `json:"limit"`
						Manifest []base.Source `json:"manifest"`
						Lenses   []string      `json:"lenses"`
					}
					if err := m.c.CLI("proposals", "", &p, args...); err != nil {
						return docMsg{err: err}
					}
					body := t.T("prop.pack.help") + "\n" + t.T("prop.pack.size", "bytes", strconv.Itoa(p.Bytes), "limit", strconv.Itoa(p.Limit)) + "\n" +
						given(t, p.Manifest, p.Lenses) + "\n" + t.T("prop.pack.text") + "\n" + inset(p.Prompt)
					return docMsg{title: t.T("prop.pack"), body: body}
				}
			}}}
	}
}

// given lists what an agent of a run reads.
func given(t base.Texts, list []base.Source, lenses []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n%s\n", t.T("prop.manifest"))
	for _, s := range list {
		fmt.Fprintf(&b, "  %s\n", strings.TrimRight(cells(36, s.Name, 14, t.T("prop.bytes", "n", strconv.Itoa(s.Bytes)), 4, strconv.Itoa(s.Items), 0, s.Note), " "))
	}
	if len(lenses) > 0 {
		fmt.Fprintf(&b, "\n%s\n", t.T("prop.lenses"))
		for _, l := range lenses {
			fmt.Fprintf(&b, "  - %s\n", base.Line(l))
		}
	}
	return b.String()
}

// openIdeas shows one run; 0 means the latest ones and the newest in full.
func (m *Model) openIdeas(id int64) tea.Cmd {
	t := m.t
	return func() tea.Msg { return m.ideas(t, id) }
}

func (m *Model) ideas(t base.Texts, id int64) tea.Msg {
	var b strings.Builder
	if id == 0 {
		var last []base.Ideas
		if err := m.c.CLI("proposals", "", &last, "runs", "--limit", "5"); err != nil {
			return docMsg{err: err}
		}
		if len(last) == 0 {
			return docMsg{title: t.T("prop.runs"), body: t.T("prop.runs.empty")}
		}
		id = last[0].ID
		b.WriteString(t.T("prop.runs") + "\n")
		for _, r := range last {
			b.WriteString("  " + base.Line(runLine(t, r)) + "\n")
		}
		b.WriteString("\n")
	}
	var r base.Ideas
	if err := m.c.CLI("proposals", "", &r, "run", strconv.FormatInt(id, 10)); err != nil {
		return docMsg{err: err}
	}
	fact := func(label, v string) {
		if v != "" {
			fmt.Fprintf(&b, "%s: %s\n", label, base.Line(v))
		}
	}
	fact(t.T("field.state"), known(t, "prop.run.", r.Status))
	if r.Error != "" {
		b.WriteString(inset(r.Error) + "\n")
	}
	fact(t.T("prop.run.agent"), r.Agent)
	fact(t.T("prop.run.count"), strconv.Itoa(r.Count))
	fact(t.T("prop.run.focus"), r.Focus)
	fact(t.T("field.requester"), r.RequestedBy)
	fact(t.T("prop.created"), base.When(r.Created))
	if r.Finished != "" {
		fact(t.T("prop.run.finished"), base.When(r.Finished))
	}
	if r.Job > 0 {
		fact(t.T("prop.run.job"), fmt.Sprintf("%d (%s)", r.Job, dash(r.JobState)))
	}
	if len(r.Kept) > 0 {
		fact(t.T("prop.run.kept"), "#"+strings.Trim(strings.ReplaceAll(fmt.Sprint(r.Kept), " ", " #"), "[]"))
	}
	if len(r.Skipped) > 0 {
		fmt.Fprintf(&b, "\n%s\n", t.T("prop.run.skipped"))
		for _, s := range r.Skipped {
			fmt.Fprintf(&b, "  %s – %s\n", dash(base.Line(s.Title)), base.Line(s.Reason))
		}
	}
	b.WriteString(given(t, r.Manifest, r.Lenses))
	return docMsg{title: t.T("prop.run.n", "id", strconv.FormatInt(id, 10)), body: b.String()}
}
