package base

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Fields is what a proposal says.
type Fields struct {
	Title     string   `json:"title"`
	Summary   string   `json:"summary"`
	Why       string   `json:"why"`
	FirstStep string   `json:"first_step"`
	Category  string   `json:"category"`
	Horizon   string   `json:"horizon"`
	Effort    string   `json:"effort"`
	Impact    int      `json:"impact"`
	Hint      string   `json:"agent_hint"`
	Tags      []string `json:"tags"`
	Sources   []string `json:"sources"`
	Project   string   `json:"project"`
}

// Proposal is one row of the proposals module; History only in its document.
type Proposal struct {
	ID int64 `json:"id"`
	Fields
	Status     string  `json:"status"`
	ProposedBy string  `json:"proposed_by"`
	Run        int64   `json:"run"`
	Created    string  `json:"created_at"`
	DecidedBy  string  `json:"decided_by"`
	DecidedAt  string  `json:"decided_at"`
	Reason     string  `json:"reason"`
	Original   *Fields `json:"original"`
	Comments   []struct {
		Actor string `json:"actor"`
		At    string `json:"at"`
		Text  string `json:"text"`
	} `json:"comments"`
	History []struct {
		At     string `json:"at"`
		Actor  string `json:"actor"`
		Action string `json:"action"`
		Data   struct {
			Reason  string `json:"reason"`
			Dropped string `json:"project_dropped"`
			Changes map[string]struct {
				Before any `json:"before"`
				After  any `json:"after"`
			} `json:"changes"`
		} `json:"data"`
	} `json:"history"`
}

// Ideas is one run of the proposer.
type Ideas struct {
	ID          int64    `json:"id"`
	Status      string   `json:"status"`
	RequestedBy string   `json:"requested_by"`
	Agent       string   `json:"agent"`
	Count       int      `json:"count"`
	Focus       string   `json:"focus"`
	Lenses      []string `json:"lenses"`
	Job         int64    `json:"job"`
	JobState    string   `json:"job_state"`
	Manifest    []Source `json:"manifest"`
	Created     string   `json:"created_at"`
	Finished    string   `json:"finished_at"`
	Error       string   `json:"error"`
	Kept        []int64  `json:"kept"`
	Skipped     []struct {
		Title  string `json:"title"`
		Reason string `json:"reason"`
	} `json:"skipped"`
}

// Source is one line of what a run's agent was given.
type Source struct {
	Name  string `json:"name"`
	Bytes int    `json:"bytes"`
	Items int    `json:"items"`
	Note  string `json:"note"`
}

// ProposalsStatus is the proposals module's status.
type ProposalsStatus struct {
	Counts map[string]int `json:"counts"`
	Agent  string         `json:"agent"`
	Active *Ideas         `json:"active_run"`
	Last   *Ideas         `json:"last_run"`
}

// ProposalsConfig is the part of the proposals module's config its forms need.
type ProposalsConfig struct {
	Categories []struct {
		Name string `json:"name"`
	} `json:"categories"`
	Proposer struct {
		Count int `json:"count"`
	} `json:"proposer"`
	Gates struct {
		HumanActors []string `json:"human_actors"`
	} `json:"gates"`
}

// Human reports whether an actor stands for the human there.
func (c ProposalsConfig) Human(actor string) bool {
	if actor == "local" {
		return true
	}
	for _, a := range c.Gates.HumanActors {
		if a == actor {
			return true
		}
	}
	return false
}

// Slot is one approved proposal on the schedule.
type Slot struct {
	ID        int64  `json:"id"`
	Proposal  int64  `json:"proposal"`
	Title     string `json:"title"`
	Category  string `json:"category"`
	Effort    string `json:"effort"`
	Impact    int    `json:"impact"`
	Hint      string `json:"agent_hint"`
	Dir       string `json:"dir"`
	Status    string `json:"status"`
	At        string `json:"scheduled_at"`
	Pinned    bool   `json:"pinned"`
	Agent     string `json:"agent"`
	Note      string `json:"note"`
	Reason    string `json:"reason"`
	Job       int64  `json:"job"`
	JobState  string `json:"job_state"`
	SentAgent string `json:"sent_agent"`
	SentAt    string `json:"sent_at"`
	SentBy    string `json:"sent_by"`
	Finished  string `json:"finished_at"`
	History   []struct {
		At     string `json:"at"`
		Actor  string `json:"actor"`
		Action string `json:"action"`
		Note   string `json:"note"`
	} `json:"history"`
}

// Waits reports whether the human can still change the slot.
func (s Slot) Waits() bool { return s.Status == "planned" || s.Status == "held" }

// ScheduleStatus is the schedule module's status.
type ScheduleStatus struct {
	Offset  int    `json:"utc_offset_minutes"`
	Mode    string `json:"mode"`
	Gate    string `json:"gate"`
	CanSend bool   `json:"can_send"`
	InHours bool   `json:"in_hours"`
	Pace    struct {
		PerHour         int `json:"per_hour"`
		MinGapMinutes   int `json:"min_gap_minutes"`
		PerDay          int `json:"per_day"`
		MaxInFlight     int `json:"max_in_flight"`
		MaxWaitingStamp int `json:"max_waiting_stamp"`
	} `json:"pace"`
	Hours struct {
		From string `json:"from"`
		To   string `json:"to"`
	} `json:"hours"`
	Agent  string         `json:"agent"`
	Counts map[string]int `json:"counts"`
	Sends  struct {
		InFlight     int    `json:"in_flight"`
		WaitingStamp int    `json:"waiting_stamp"`
		LastHour     int    `json:"last_hour"`
		Today        int    `json:"today"`
		LastSent     string `json:"last_sent"`
	} `json:"sends"`
	NextDue  string   `json:"next_due"`
	NextFree string   `json:"next_free"`
	Waiting  int      `json:"waiting"`
	ForHuman []int64  `json:"for_human"`
	Notes    []string `json:"notes"`
}

// CLI runs one command of a module's cli with --json and decodes what it prints. The module's own rules
// decide; its refusal comes back as the error.
func (c *Client) CLI(name, stdin string, out any, args ...string) error {
	r, err := c.RunModule(name, "cli", stdin, append([]string{"--json"}, args...))
	if err != nil {
		return err
	}
	if r.Status != "ok" || r.ExitCode != 0 {
		lines := strings.Split(strings.TrimSpace(r.Stderr), "\n")
		msg := Line(strings.TrimPrefix(lines[len(lines)-1], name+": "))
		if msg == "" {
			msg = Line(fmt.Sprintf("%s, exit %d %s", r.Status, r.ExitCode, r.Error))
		}
		return errors.New(name + ": " + msg)
	}
	if r.Truncated {
		return fmt.Errorf("%s: the answer is longer than the core passes on; narrow the filter", name)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal([]byte(r.Stdout), out); err != nil {
		return fmt.Errorf("%s: answered without readable JSON", name)
	}
	return nil
}

// When is a module's timestamp in local time; what is no time stays as it is.
func When(s string) string {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return s
	}
	return t.Local().Format("2006-01-02 15:04")
}

// ReadTime reads what a human types as a time to come: 14:30 (the next one), 12-29 14:30 (this year or the
// next), 2026-12-29 14:30, or RFC 3339.
func ReadTime(s string, now time.Time) (time.Time, bool) {
	s = strings.Join(strings.Fields(s), " ")
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, true
	}
	for _, f := range []string{"2006-01-02 15:04", "2006-01-02T15:04"} {
		if t, err := time.ParseInLocation(f, s, now.Location()); err == nil {
			return t, true
		}
	}
	if t, err := time.Parse("15:04", s); err == nil {
		at := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, now.Location())
		if !at.After(now) {
			at = time.Date(now.Year(), now.Month(), now.Day()+1, t.Hour(), t.Minute(), 0, 0, now.Location())
		}
		return at, true
	}
	// With the year in front, so 02-29 is read only in a year that has one.
	for _, y := range []int{now.Year(), now.Year() + 1} {
		if t, err := time.ParseInLocation("2006-01-02 15:04", fmt.Sprintf("%04d-%s", y, s), now.Location()); err == nil && t.After(now) {
			return t, true
		}
	}
	return time.Time{}, false
}
