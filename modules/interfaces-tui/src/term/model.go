// Package term is the interface itself: one bubbletea model over the core API.
package term

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-isatty"
	"github.com/muesli/termenv"

	"kombinat/interfaces-tui/src/base"
)

type mode int

const (
	modeList mode = iota
	modeDoc
	modePalette
	modePrompt
	modeForm
	modeArea
)

type docKind int

const (
	docText docKind = iota
	docTask
	docApproval
	docProposal
	docSlot
)

// Model is the whole state; only Update changes it.
type Model struct {
	c      *base.Client
	cfg    base.Config
	locale string
	t      base.Texts
	st     styles
	w, h   int
	still  bool // a snapshot: no pulse

	place  string
	cursor map[string]int
	mode   mode
	input  textinput.Model
	prompt string
	submit func(string) tea.Cmd
	ready  []string // answers tab offers in the prompt
	pick   int      // palette row
	back   mode

	form       *form // nil: none is open
	area       textarea.Model
	areaBack   mode
	areaTitle  string
	areaOld    string
	areaSubmit func(string) tea.Cmd
	drafts     map[int64]string // comments that were not taken

	doc      viewport.Model
	docKind  docKind
	docTitle string
	docID    int64
	digest   string
	state    string

	modules   []base.Module
	events    []base.Event
	lastID    int64
	tasks     []base.Task
	approvals []base.Approval
	config    string
	confView  viewport.Model
	loaded    map[string]bool
	prop      proposals
	sched     schedule
	fault     map[string]string    // why a view could not be loaded
	looked    map[string]time.Time // when a view was loaded last

	filter   string
	failures bool
	toast    string
	toastBad bool
	err      error
}

// Messages.
type (
	tickMsg    struct{}
	modulesMsg struct {
		list []base.Module
		err  error
	}
	eventsMsg struct {
		list  []base.Event
		after int64
		pulse bool // this look schedules the next one
		err   error
	}
	tasksMsg struct {
		list []base.Task
		err  error
	}
	approvalsMsg struct {
		list []base.Approval
		err  error
	}
	configMsg struct {
		text string
		err  error
	}
	docMsg struct {
		kind        docKind
		title, body string
		id          int64
		digest      string
		state       string
		markdown    bool
		proposal    *base.Proposal
		human       func(string) bool
		slot        *base.Slot
		err         error
	}
	// doneMsg ends one action; reload names what to load again.
	doneMsg struct {
		text   string
		err    error
		reload []string
		then   tea.Cmd
		ok     func() tea.Cmd // only after success
		form   *form          // the form that asked; success closes it
	}
	formMsg struct {
		form *form
		err  error
	}
)

// New makes a model.
func New(c *base.Client, cfg base.Config, locale, place string) *Model {
	in := textinput.New()
	in.CharLimit = 8000
	in.Cursor.SetMode(cursor.CursorStatic)
	m := &Model{c: c, cfg: cfg, locale: locale, t: base.LoadTexts(locale), st: newStyles(cfg), place: place, w: 80, h: 24,
		cursor: map[string]int{}, loaded: map[string]bool{}, input: in,
		prop: proposals{filter: "new", limit: proposalPage}, sched: schedule{filter: "open"},
		drafts: map[int64]string{}, fault: map[string]string{}, looked: map[string]time.Time{}}
	m.area = newArea(m)
	m.confView.KeyMap, m.doc.KeyMap = viewport.DefaultKeyMap(), viewport.DefaultKeyMap()
	m.input.PromptStyle, m.input.TextStyle = m.st.accent, m.st.text
	m.input.Cursor.Style = m.st.accent
	return m
}

// Screen draws: the interface itself, or one frame (snapshot).
func Screen(o base.Options, out io.Writer) error {
	c := base.NewClient(base.RootDir(o))
	cfg, err := c.Ready()
	if err != nil {
		return err
	}
	locale, place := cfg.UI.Locale, cfg.UI.StartPlace
	if o.Lang != "" {
		locale = o.Lang
	}
	if len(o.Args) > 0 {
		place = o.Args[0]
	}
	if o.NoColor || os.Getenv("NO_COLOR") != "" {
		lipgloss.SetColorProfile(termenv.Ascii)
	}
	m := New(c, cfg, locale, place)
	if o.Command == "snapshot" {
		m.still = true
		m.Update(tea.WindowSizeMsg{Width: o.Width, Height: o.Height})
		m.drain(m.Init())
		if m.err != nil {
			return m.err
		}
		if o.JSON {
			return json.NewEncoder(out).Encode(map[string]any{"ok": true, "place": place, "frame": m.View()})
		}
		_, err := fmt.Fprintln(out, m.View())
		return err
	}
	if !isatty.IsTerminal(os.Stdin.Fd()) || !isatty.IsTerminal(os.Stdout.Fd()) {
		return fmt.Errorf("open needs a terminal; use snapshot without one")
	}
	c.Log("start", "terminal interface opened")
	opts := []tea.ProgramOption{tea.WithAltScreen()}
	if cfg.UI.Mouse {
		opts = append(opts, tea.WithMouseCellMotion())
	}
	_, err = tea.NewProgram(m, opts...).Run()
	return err
}

// drain runs commands to the end in order; for snapshots and tests.
func (m *Model) drain(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			m.drain(c)
		}
	case nil, tea.QuitMsg:
	default:
		_, next := m.Update(msg)
		m.drain(next)
	}
}

// Init loads everything once and starts the pulse.
func (m *Model) Init() tea.Cmd {
	return tea.Batch(m.loadModules, m.loadEvents(true))
}

func (m *Model) tick() tea.Cmd {
	if m.still {
		return nil
	}
	return tea.Tick(time.Duration(m.cfg.UI.PulseSeconds)*time.Second, func(time.Time) tea.Msg { return tickMsg{} })
}

func (m *Model) loadModules() tea.Msg {
	list, err := m.c.Modules()
	return modulesMsg{list, err}
}

// loadEvents looks for new entries; only the pulse schedules the next look, so a manual refresh adds no second pulse.
func (m *Model) loadEvents(pulse bool) tea.Cmd {
	after, limit := m.lastID, m.cfg.UI.LogLimit
	if after > 0 {
		limit = 1000
	}
	return func() tea.Msg {
		list, err := m.c.Events(after, limit)
		return eventsMsg{list, after, pulse, err}
	}
}

func (m *Model) loadTasks() tea.Msg {
	var got struct {
		Tasks []base.Task `json:"tasks"`
	}
	err := m.c.API("tasks", map[string]any{"op": "list"}, &got)
	return tasksMsg{got.Tasks, err}
}

func (m *Model) loadApprovals() tea.Msg {
	var got struct {
		Requests []base.Approval `json:"requests"`
	}
	err := m.c.API("approvals", map[string]any{"op": "list"}, &got)
	return approvalsMsg{got.Requests, err}
}

func (m *Model) loadConfig() tea.Msg {
	raw, err := m.c.Configs()
	if err != nil {
		return configMsg{err: err}
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return configMsg{err: err}
	}
	b, err := json.MarshalIndent(v, "", "  ")
	return configMsg{base.Clean(string(b)), err}
}

// load maps names to commands; a module that does not run is never called.
func (m *Model) load(names ...string) tea.Cmd {
	var cmds []tea.Cmd
	for _, n := range names {
		switch {
		case n == "modules":
			cmds = append(cmds, m.loadModules)
		case n == "config":
			cmds = append(cmds, m.loadConfig)
		case n == "tasks" && base.Running(m.modules, "tasks"):
			cmds = append(cmds, m.loadTasks)
		case n == "approvals" && base.Running(m.modules, "approvals"):
			cmds = append(cmds, m.loadApprovals)
		case (n == "proposals" || n == "schedule") && base.Running(m.modules, n):
			m.looked[n] = time.Now()
			if n == "proposals" {
				cmds = append(cmds, m.loadProposals())
			} else {
				cmds = append(cmds, m.loadSchedule())
			}
		}
	}
	return tea.Batch(cmds...)
}

// Update handles one message.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		m.resize()
		return m, nil
	case tickMsg:
		return m, tea.Batch(m.loadEvents(true), m.loadStale())
	case eventsMsg:
		return m, m.gotEvents(msg)
	case modulesMsg:
		if m.err = msg.err; msg.err != nil {
			return m, nil
		}
		m.modules = msg.list
		// The first look at the modules decides what else can be loaded.
		var first []string
		for _, n := range []string{"tasks", "approvals", "config"} {
			if !m.loaded[n] && (n == "config" || base.Running(m.modules, n)) {
				m.loaded[n] = true
				first = append(first, n)
			}
		}
		for _, n := range []string{"tasks", "approvals"} {
			if !base.Running(m.modules, n) {
				m.loaded[n] = false
			}
		}
		if !m.loaded["tasks"] {
			m.tasks = nil
		}
		if !m.loaded["approvals"] {
			m.approvals = nil
		}
		for _, n := range []string{"proposals", "schedule"} {
			if !base.Running(m.modules, n) {
				delete(m.looked, n)
			} else if _, seen := m.looked[n]; !seen && m.place == n {
				first = append(first, n)
			}
		}
		if _, ok := m.looked["proposals"]; !ok {
			m.prop.list, m.prop.status = nil, nil
		}
		if _, ok := m.looked["schedule"]; !ok {
			m.sched.list, m.sched.live, m.sched.status = nil, nil, nil
		}
		return m, m.load(first...)
	case proposalsMsg:
		m.gotProposals(msg)
		return m, nil
	case scheduleMsg:
		m.gotSchedule(msg)
		return m, nil
	case formMsg:
		if msg.err != nil {
			m.say(msg.err.Error(), true)
		} else if m.mode == modeList || m.mode == modeDoc {
			m.openForm(msg.form)
		}
		return m, nil
	case tasksMsg:
		if msg.err != nil {
			m.say(msg.err.Error(), true)
			return m, nil
		}
		m.tasks = msg.list
		return m, nil
	case approvalsMsg:
		if msg.err != nil {
			m.say(msg.err.Error(), true)
			return m, nil
		}
		m.approvals = msg.list
		return m, nil
	case configMsg:
		if msg.err != nil {
			m.say(msg.err.Error(), true)
			return m, nil
		}
		m.config = msg.text
		m.confView.SetContent(m.config)
		return m, nil
	case docMsg:
		if msg.err != nil {
			m.say(base.Line(msg.err.Error()), true)
			return m, nil
		}
		m.showDoc(msg)
		return m, nil
	case doneMsg:
		if msg.err != nil {
			m.say(base.Line(msg.err.Error()), true)
		} else if msg.text != "" {
			m.say(msg.text, false)
		}
		cmds := []tea.Cmd{m.load(msg.reload...), msg.then}
		if msg.form != nil {
			msg.form.busy = false
		}
		if msg.err == nil && msg.ok != nil && msg.form == nil {
			cmds = append(cmds, msg.ok())
		} else if msg.err == nil && msg.form != nil && msg.form == m.form {
			m.closeForm()
			cmds = append(cmds, msg.ok())
		}
		return m, tea.Batch(cmds...)
	case tea.MouseMsg:
		return m, m.mouse(msg)
	case tea.KeyMsg:
		return m, m.key(msg)
	}
	return m, nil
}

// gotEvents appends new entries and reloads what they touched. A run of a module is not a change, or
// every list this interface loads would load it again.
func (m *Model) gotEvents(msg eventsMsg) tea.Cmd {
	var cmds []tea.Cmd
	if msg.pulse {
		cmds = append(cmds, m.tick())
	}
	if msg.err != nil {
		m.err = msg.err
		return tea.Batch(cmds...)
	}
	if m.err != nil {
		m.err = nil
		cmds = append(cmds, m.load("modules", "tasks", "approvals", m.place))
	}
	if msg.after != m.lastID {
		return tea.Batch(cmds...) // a slow answer to an older question
	}
	touched := map[string]bool{}
	for _, e := range msg.list {
		m.events = append(m.events, e)
		m.lastID = max(m.lastID, e.ID)
		name, _, _ := strings.Cut(e.Action, ".")
		if strings.HasPrefix(e.Action, "core.module.") && e.Action != "core.module.run" {
			name = "modules"
		}
		if msg.after > 0 && (name == "tasks" || name == "approvals" || name == "modules") {
			touched[name] = true
		}
		// The other two views are loaded only while they are looked at; the schedule waits on the proposals.
		if msg.after > 0 && (name == "schedule" || name == "proposals") && (m.place == name || m.place == "schedule") {
			touched[m.place] = true
		}
	}
	if n := len(m.events) - m.cfg.UI.LogLimit; n > 0 {
		m.events = append([]base.Event(nil), m.events[n:]...)
	}
	for n := range touched {
		cmds = append(cmds, m.load(n))
	}
	return tea.Batch(cmds...)
}

// failed notes why a view could not be loaded and reports whether it was so.
func (m *Model) failed(place string, err error) bool {
	if delete(m.fault, place); err == nil {
		return false
	}
	m.fault[place] = base.Line(err.Error())
	m.say(err.Error(), true)
	return true
}

// loadStale loads the open view again when no event would tell: nobody reports a finished answer of the
// proposer before somebody asks for it, and the schedule's gate follows the clock.
func (m *Model) loadStale() tea.Cmd {
	at, ok := m.looked[m.place]
	if !ok {
		return nil
	}
	every := 5 * time.Minute
	if st := m.prop.status; m.place == "proposals" {
		if st == nil || st.Active == nil {
			return nil
		}
		every = 15 * time.Second
	}
	if time.Since(at) < every {
		return nil
	}
	return m.load(m.place)
}

func (m *Model) say(s string, bad bool) { m.toast, m.toastBad = base.Line(s), bad }

func (m *Model) bodyHeight() int { return max(1, m.h-4) }

func (m *Model) resize() {
	m.doc.Width, m.doc.Height = max(1, m.w-2), max(1, m.bodyHeight()-2)
	m.confView.Width, m.confView.Height = max(1, m.w-2), m.bodyHeight()
	m.input.Width = max(1, m.w-6)
	m.area.SetWidth(max(1, m.w-1))
	m.area.SetHeight(max(1, m.bodyHeight()-2))
}

func (m *Model) showDoc(d docMsg) {
	same := d.kind != docText && d.kind == m.docKind && d.id == m.docID && (m.mode == modeDoc || m.mode == modeArea)
	if m.mode == modeArea {
		m.areaBack = modeDoc // the text being typed stays
	} else {
		m.mode = modeDoc
	}
	m.docKind, m.docTitle, m.docID, m.digest, m.state = d.kind, base.Line(d.title), d.id, d.digest, d.state
	m.prop.open, m.prop.human, m.sched.open = d.proposal, d.human, d.slot
	m.resize()
	body := base.Clean(d.body)
	if d.markdown {
		body = m.markdown(body)
	} else {
		body = lipgloss.NewStyle().Width(m.doc.Width).Render(body)
	}
	m.doc.SetContent(body)
	if !same { // after an action the reader stays where they were
		m.doc.GotoTop()
	}
}

// rows is how many rows the current place lists.
func (m *Model) rows() int {
	switch m.place {
	case "inbox":
		return len(m.approvals)
	case "work":
		return len(m.shownTasks())
	case "modules":
		return len(m.modules)
	case "log":
		return len(m.shownEvents())
	case "proposals":
		return len(m.prop.list)
	case "schedule":
		return len(m.shownSlots())
	}
	return 0
}

func (m *Model) at() int { return max(0, min(m.cursor[m.place], m.rows()-1)) }

func (m *Model) move(by int) {
	m.cursor[m.place] = max(0, min(m.at()+by, m.rows()-1))
}

func (m *Model) matches(parts ...string) bool {
	return m.filter == "" || strings.Contains(strings.ToLower(strings.Join(parts, " ")), strings.ToLower(m.filter))
}

func (m *Model) shownTasks() []base.Task {
	var out []base.Task
	for _, t := range m.tasks {
		if m.matches(t.Title, t.Status, t.Owner) {
			out = append(out, t)
		}
	}
	return out
}

// shownEvents is newest first.
func (m *Model) shownEvents() []base.Event {
	var out []base.Event
	for i := len(m.events) - 1; i >= 0; i-- {
		e := m.events[i]
		if (!m.failures || e.Failed()) && m.matches(e.Actor, e.Action, e.Subject, e.Summary) {
			out = append(out, e)
		}
	}
	return out
}

func (m *Model) pending() (n int) {
	for _, a := range m.approvals {
		if a.State == "pending" {
			n++
		}
	}
	return
}
