package term

import (
	"slices"
	"strings"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"kombinat/interfaces-tui/src/base"
)

type fieldKind int

const (
	fieldLine   fieldKind = iota // one line in the input at the bottom
	fieldText                    // many lines in the editor
	fieldChoice                  // one of options
)

// field is one row of a form. Its values went through base.Clean, so they can be drawn and compared.
type field struct {
	key, label string
	help       string // shown under the fields while this one is picked
	kind       fieldKind
	value, old string
	limit      int
	options    []string
	word       func(string) string // an option in the reader's language
}

// form is a list of fields; nothing is sent before ctrl+s, and a refused form stays open.
type form struct {
	title, note string
	fields      []*field
	at          int
	back        mode
	busy        bool
	submit      func(*form) tea.Cmd
	preview     func(*form) tea.Cmd // key v; nil: none
}

func (f *form) get(key string) *field {
	for _, x := range f.fields {
		if x.key == key {
			return x
		}
	}
	return &field{}
}

func (f *form) dirty() bool {
	return slices.ContainsFunc(f.fields, func(x *field) bool { return x.value != x.old })
}

func (m *Model) openForm(f *form) {
	if m.unsaved() {
		return
	}
	for _, x := range f.fields {
		x.value = base.Clean(x.value)
		x.old = x.value
	}
	if f.back = m.mode; m.form != nil {
		f.back = m.form.back
	}
	if f.back != modeDoc {
		f.back = modeList
	}
	m.form, m.mode = f, modeForm
}

// unsaved keeps a form with changes on the screen instead of losing them to another view.
func (m *Model) unsaved() bool {
	if m.form == nil || !m.form.dirty() {
		return false
	}
	m.mode = modeForm
	m.say(m.t.T("error.unsaved"), true)
	return true
}

func (m *Model) closeForm() {
	if m.form != nil {
		m.mode, m.form = m.form.back, nil
	}
}

func (m *Model) keyForm(key string) tea.Cmd {
	f := m.form
	x := f.fields[f.at]
	switch key {
	case "esc", "q":
		if !f.dirty() {
			m.closeForm()
			return nil
		}
		m.confirm(m.t.T("prompt.discard"), func() tea.Cmd { m.closeForm(); return nil })
	case "j", "down", "tab":
		f.at = min(f.at+1, len(f.fields)-1)
	case "k", "up", "shift+tab":
		f.at = max(f.at-1, 0)
	case "g", "home":
		f.at = 0
	case "G", "end":
		f.at = len(f.fields) - 1
	case "left", "h", "<":
		x.turn(-1)
	case "right", "l", " ", ">":
		x.turn(1)
	case "enter":
		switch x.kind {
		case fieldChoice:
			x.turn(1)
		case fieldText:
			m.edit(x.label, x.value, x.limit, func(s string) tea.Cmd { x.value = s; return nil })
		default:
			m.ask(x.label+":", x.value, func(s string) tea.Cmd { x.value = s; return nil })
		}
	case "v":
		if f.preview != nil {
			return f.preview(f)
		}
	case "ctrl+s":
		if f.busy {
			return nil
		}
		cmd := f.submit(f)
		f.busy = cmd != nil
		return cmd
	}
	return nil
}

func (x *field) turn(by int) {
	if n := len(x.options); x.kind == fieldChoice && n > 0 {
		x.value = x.options[(max(0, slices.Index(x.options, x.value))+by+n)%n]
	}
}

func (m *Model) drawForm() []string {
	f := m.form
	wide := 0
	for _, x := range f.fields {
		wide = max(wide, ansi.StringWidth(x.label))
	}
	head := []string{m.st.bold.Render(base.Line(f.title))}
	if f.note != "" {
		head = append(head, m.wrap(strings.Fields(base.Line(f.note)), " ", m.st.mute.Render)...)
	}
	head = append(head, "")
	var rows []string
	for i, x := range f.fields {
		v := base.Line(x.value)
		if x.kind == fieldChoice {
			if x.word != nil && x.value != "" {
				v = x.word(x.value)
			}
			if v == "" {
				v = "–"
			}
			v = "< " + v + " >"
		}
		mark := " "
		if x.value != x.old {
			mark = "*"
		}
		s := ansi.Truncate(mark+x.label+strings.Repeat(" ", wide-ansi.StringWidth(x.label)+2)+v, max(1, m.w), "…")
		if i == f.at {
			s = m.st.row.Render(s + strings.Repeat(" ", max(0, m.w-ansi.StringWidth(s))))
		}
		rows = append(rows, s)
	}
	// On a small screen the rows follow the cursor and the head gives way.
	room := m.bodyHeight() - len(head)
	if room < 3 {
		head, room = nil, m.bodyHeight()
	}
	from := max(0, min(f.at-room/2, len(rows)-room))
	out := append(head, rows[from:min(len(rows), from+room)]...)
	if help := f.fields[f.at].help; help != "" && m.bodyHeight()-len(out) >= 2 {
		out = append(out, "", ansi.Truncate(m.st.mute.Render(help), max(1, m.w), "…"))
	}
	return out
}

// ---- the editor: text of many lines

func newArea(m *Model) textarea.Model {
	a := textarea.New()
	a.ShowLineNumbers, a.Prompt, a.EndOfBufferCharacter, a.MaxHeight = false, "", ' ', 0
	a.FocusedStyle = textarea.Style{Text: m.st.text}
	a.BlurredStyle = a.FocusedStyle
	a.Cursor.SetMode(cursor.CursorStatic)
	a.Cursor.Style = m.st.accent
	return a
}

func (m *Model) edit(label, text string, limit int, submit func(string) tea.Cmd) {
	m.areaBack, m.mode, m.areaTitle, m.areaSubmit = m.mode, modeArea, label, submit
	m.area.CharLimit = limit
	m.resize()
	m.area.SetValue(base.Clean(text))
	m.areaOld = m.area.Value()
	m.area.Focus()
}

func (m *Model) keyArea(k tea.KeyMsg, key string) tea.Cmd {
	switch key {
	case "esc":
		if m.area.Value() == m.areaOld {
			m.mode = m.areaBack
			return nil
		}
		m.confirm(m.t.T("prompt.discard"), func() tea.Cmd { m.mode = m.areaBack; return nil })
		return nil
	case "ctrl+s":
		m.mode = m.areaBack
		return m.areaSubmit(strings.TrimSpace(m.area.Value()))
	}
	var cmd tea.Cmd
	m.area, cmd = m.area.Update(k)
	return cmd
}

// confirm asks one question; Enter is yes, Esc is no.
func (m *Model) confirm(question string, yes func() tea.Cmd) {
	m.ask(question, "", func(string) tea.Cmd { return yes() })
}

// wrap joins parts into lines no wider than the screen.
func (m *Model) wrap(parts []string, sep string, draw func(...string) string) []string {
	var out []string
	line := ""
	for _, p := range parts {
		if line != "" && ansi.StringWidth(line+sep+p) > m.w {
			out = append(out, draw(line))
			line = ""
		}
		if line != "" {
			line += sep
		}
		line += p
	}
	if line != "" {
		out = append(out, draw(line))
	}
	return out
}
