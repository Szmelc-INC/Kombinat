package wk

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// What the human writes to one job after it was queued (DECISIONS.md 89). Each message is a file
// in the job's own box, jobs/ID.box: N.msg until the agent got it, then N.got. A job that waits
// gets its messages with its prompt. One that runs gets them between two of its steps, when its
// adapter took the box (KOMBINAT_INBOX) and said so with a file named open in it. The store lock
// orders writing against starting and ending; a message changes nothing else about the job.

const (
	msgSent   = "sent"   // in the box, the agent can still get it
	msgRead   = "read"   // handed to the agent
	msgUnread = "unread" // the work ended first
)

// Message is one message of the human to a job.
type Message struct {
	ID    int    `json:"id"`
	At    string `json:"at"`
	State string `json:"state"`
	Text  string `json:"text"`
}

// Takes says whether the caller may write to a job now, and when the agent would read it.
type Takes struct {
	OK   bool   `json:"ok"`
	When string `json:"when,omitempty"` // now: during the work; start: with its prompt
	// Why not: actor, off, full, ended, stopping, starting, settings (messages.live) or agent (its adapter takes none).
	Why      string `json:"why,omitempty"`
	MaxBytes int    `json:"max_bytes,omitempty"`
}

const addedHeading = "--- the human adds, written after you were given this work ---"

func (s Store) box(id int64) string { return s.path("jobs", strconv.FormatInt(id, 10)+".box") }

// messages reads the box of a job, oldest first.
func (s Store) messages(j *Job) []Message {
	out := []Message{}
	ents, _ := os.ReadDir(s.box(j.ID))
	for _, e := range ents {
		base, ext, _ := strings.Cut(e.Name(), ".")
		n, err := strconv.Atoi(base)
		if err != nil || (ext != "msg" && ext != "got") {
			continue
		}
		p := filepath.Join(s.box(j.ID), e.Name())
		b, err := os.ReadFile(p)
		if errors.Is(err, os.ErrNotExist) { // the agent took it just now
			ext = "got"
			p = filepath.Join(s.box(j.ID), base+".got")
			b, err = os.ReadFile(p)
		}
		if err != nil {
			continue
		}
		m := Message{ID: n, State: msgSent, Text: string(b)}
		if info, err := os.Stat(p); err == nil {
			m.At = info.ModTime().UTC().Format(time.RFC3339)
		}
		switch {
		case ext == "got":
			m.State = msgRead
		case !j.Active():
			m.State = msgUnread
		}
		out = append(out, m)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].ID < out[b].ID })
	return out
}

// put adds a message to the box of a job. Call it under the store lock.
func (s Store) put(j *Job, text string) (int, error) {
	dir := s.box(j.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, err
	}
	n := 1
	if have := s.messages(j); len(have) > 0 {
		n = have[len(have)-1].ID + 1
	}
	p := filepath.Join(dir, fmt.Sprintf("%04d", n))
	if err := os.WriteFile(p+".tmp", []byte(text), 0o600); err != nil {
		return 0, err
	}
	return n, os.Rename(p+".tmp", p+".msg") // whole or not at all: the agent may look at any moment
}

// handed marks messages that went out with the prompt.
func (s Store) handed(id int64, ms []Message) {
	for _, m := range ms {
		p := filepath.Join(s.box(id), fmt.Sprintf("%04d", m.ID))
		_ = os.Rename(p+".msg", p+".got") // one of an earlier start has its name already
	}
}

// openBox gives a job that starts its box, when messages.live is on; "" = none. Whether the
// agent reads it, its adapter says.
func (w *Worker) openBox(id int64) (string, error) {
	dir, err := filepath.Abs(w.Store.box(id))
	if err != nil {
		return "", err
	}
	_ = os.Remove(filepath.Join(dir, "open")) // of a start that a limit broke off
	if !w.Cfg.Messages.Live || w.Cfg.Messages.MaxPerJob == 0 {
		return "", nil
	}
	return dir, os.MkdirAll(dir, 0o700)
}

func (s Store) closeBox(id int64) { _ = os.Remove(filepath.Join(s.box(id), "open")) }

// added is what the prompt of a job that starts says after the prompt itself.
func added(ms []Message) string {
	if len(ms) == 0 {
		return ""
	}
	texts := []string{addedHeading}
	for _, m := range ms {
		texts = append(texts, m.Text)
	}
	return "\n\n" + strings.Join(texts, "\n\n")
}

func (w *Worker) takes(j *Job) Takes {
	m := w.Cfg.Messages
	switch {
	case !w.listed(m.Actors):
		return Takes{Why: "actor"}
	case m.MaxPerJob == 0:
		return Takes{Why: "off"}
	case !j.Active():
		return Takes{Why: "ended"}
	case j.CancelBy != "":
		return Takes{Why: "stopping"}
	}
	t := Takes{OK: true, When: "start", MaxBytes: m.MaxBytes}
	if j.State == StateRunning {
		t.When = "now"
		if _, err := os.Stat(filepath.Join(w.Store.box(j.ID), "open")); err != nil {
			began, _ := time.Parse(time.RFC3339, j.Started)
			switch {
			case !m.Live:
				return Takes{Why: "settings"}
			case time.Since(began) < 10*time.Second:
				return Takes{Why: "starting"}
			}
			return Takes{Why: "agent"}
		}
	}
	if len(w.Store.messages(j)) >= m.MaxPerJob {
		return Takes{Why: "full"}
	}
	return t
}

var noTake = map[string]string{
	"off":      "messages to jobs are off (messages.max_per_job)",
	"ended":    "it has ended; its conversation may go on with --continue",
	"stopping": "it is being stopped",
	"starting": "its agent is just starting: try again in a moment",
	"settings": "messages to a running agent are off (messages.live)",
	"agent":    "its agent takes no messages while it works",
	"full":     "it has as many messages as messages.max_per_job allows",
}

// Tell puts a message of the human into the box of one job.
func (w *Worker) Tell(id int64, text string) (Message, Takes, error) {
	var m Message
	var t Takes
	if !w.listed(w.Cfg.Messages.Actors) {
		return m, t, fail(exitConfig, "actor %s may not write to a job (messages.actors)", w.Actor)
	}
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	switch {
	case text == "":
		return m, t, fail(exitUsage, "the message is empty")
	case !utf8.ValidString(text) || strings.ContainsRune(text, 0):
		return m, t, fail(exitUsage, "the message must be UTF-8 text without NUL bytes")
	case len(text) > w.Cfg.Messages.MaxBytes:
		return m, t, fail(exitUsage, "the message is longer than %d bytes (messages.max_bytes)", w.Cfg.Messages.MaxBytes)
	}
	var j Job
	err := w.Store.Update(func(d *storeDoc) (bool, error) {
		x := d.find(id)
		if x == nil {
			return false, fail(exitNotFound, "no job %d", id)
		}
		if t = w.takes(x); !t.OK {
			return false, fail(exitConflict, "job %d takes no message: %s", id, noTake[t.Why])
		}
		n, err := w.Store.put(x, text)
		m, j = Message{ID: n, At: now(), State: msgSent, Text: text}, *x
		return false, err
	})
	if err != nil {
		return m, t, err
	}
	w.emit("told", &j, fmt.Sprintf("job %d: the human wrote to agent %s", j.ID, j.Agent), map[string]any{"message": m.ID, "bytes": len(text), "when": t.When})
	return m, t, nil
}

// ---- cli --------------------------------------------------------------------------

func (c *cli) tell(args []string) error {
	f, pos, err := flags(args, []string{"--text"}, []string{"--stdin"})
	if err != nil {
		return err
	}
	id, err := oneID("tell", pos)
	if err != nil {
		return err
	}
	text, given := f["--text"]
	if _, in := f["--stdin"]; in == given {
		return fail(exitUsage, "tell needs --text or --stdin, one of them")
	} else if in {
		b, err := io.ReadAll(io.LimitReader(c.stdin, int64(c.w.Cfg.Messages.MaxBytes)+1024))
		if err != nil {
			return err
		}
		text = string(b)
	}
	m, t, err := c.w.Tell(id, text)
	if err != nil {
		return err
	}
	return c.print(map[string]any{"job": id, "message": m, "when": t.When}, func() {
		when := "the agent reads it after the step it is at"
		if t.When == "start" {
			when = "the agent gets it with its prompt"
		}
		fmt.Fprintf(c.out, "message %d to job %d: %s\n", m.ID, id, when)
	})
}

func (c *cli) messages(args []string) error {
	id, err := oneID("messages", args)
	if err != nil {
		return err
	}
	j, err := c.job(id)
	if err != nil {
		return err
	}
	ms := c.w.Store.messages(j)
	return c.print(struct {
		Job       int64     `json:"job"`
		Agent     string    `json:"agent"`
		Model     string    `json:"model,omitempty"`
		State     string    `json:"state"`
		Session   string    `json:"session,omitempty"`
		Started   string    `json:"started_at,omitempty"`
		Finished  string    `json:"finished_at,omitempty"`
		Limit     bool      `json:"limit,omitempty"`
		NotBefore string    `json:"not_before,omitempty"`
		Messages  []Message `json:"messages"`
		Takes     Takes     `json:"takes"`
	}{id, j.Agent, j.Model, j.State, j.Session, j.Started, j.Finished, j.Limit, j.NotBefore, ms, c.w.takes(j)}, func() {
		if len(ms) == 0 {
			fmt.Fprintf(c.out, "no messages to job %d\n", id)
		}
		for _, m := range ms {
			fmt.Fprintf(c.out, "%d  %s  %s\n%s\n\n", m.ID, m.At, m.State, m.Text)
		}
	})
}
