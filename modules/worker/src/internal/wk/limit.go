package wk

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// A usage limit of an agent's service is no fault of the job or the agent: the
// same job works again once the limit resets. An adapter says so with a
// non-zero exit and one line, on stderr or, as Claude Code does in print mode,
// on stdout in place of the answer.

// limitTextMax is the longest stdout that can be such a line. A longer one is
// an answer, whatever it speaks of.
const limitTextMax = 600

// limitTriesMax ends a job that waited for a limit this often.
const limitTriesMax = 20

// limitHit is a usage limit that ended a run.
type limitHit struct {
	line  string    // what the program said
	until time.Time // when the limit resets; zero = not said
	model string    // the model it is for, lower case; "" = everything of the service
}

// readLimit looks for a usage limit in what a failed run left behind. Only a
// run that ended by itself with a non-zero exit comes here: an answer that
// speaks of limits is never one.
func (c *Config) readLimit(stdout, stderr string, now time.Time) *limitHit {
	lines := []string{lastLine(stderr)}
	if len(stdout) <= limitTextMax {
		lines = append(lines, lastLine(stdout))
	}
	for _, l := range lines {
		if l == "" || !c.limitRe.MatchString(l) {
			continue
		}
		h := &limitHit{line: c.Scrub(l), until: resetTime(l, now)}
		if m := limitModelRe.FindStringSubmatch(l); m != nil {
			h.model = strings.ToLower(m[1])
		}
		return h
	}
	return nil
}

var (
	// limitModelRe finds a limit of one model: "You've hit your Opus limit".
	limitModelRe = regexp.MustCompile(`(?i)\b(?:hit|reached) your (opus|sonnet|haiku|fable) limit`)
	// resetRe finds the reset time in the local time of the program, with the
	// name of its time zone when it says one: "resets Jan 5, 3:45pm (Europe/Warsaw)".
	resetRe  = regexp.MustCompile(`(?i)\bresets? (?:at |on )?([^(·|;]{3,40}?)\s*(?:\(([A-Za-z0-9_+/-]{1,64})\)|[·|;.]|$)`)
	weekdays = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}
)

// The furthest reset that is believed: a spend limit counts by the month.
const resetMax = 32 * 24 * time.Hour

// resetTime reads when a limit resets. A text it does not know gives the zero
// time, never a guess.
func resetTime(line string, now time.Time) time.Time {
	m := resetRe.FindStringSubmatch(line)
	if m == nil {
		return time.Time{}
	}
	loc := time.Local
	if m[2] != "" {
		l, err := time.LoadLocation(m[2])
		if err != nil {
			return time.Time{}
		}
		loc = l
	}
	now = now.In(loc)
	s := strings.ToUpper(strings.ReplaceAll(strings.Join(strings.Fields(m[1]), " "), " at ", " "))
	parse := func(layouts ...string) (time.Time, bool) {
		for _, l := range layouts {
			if t, err := time.ParseInLocation(l, s, loc); err == nil {
				return t, true
			}
		}
		return time.Time{}, false
	}
	clock := func(t time.Time, days int) time.Time {
		return time.Date(now.Year(), now.Month(), now.Day()+days, t.Hour(), t.Minute(), 0, 0, loc)
	}
	// A clock time that has just passed is now, not tomorrow.
	just := now.Add(-15 * time.Minute)
	var at time.Time
	day := -1
	if name, rest, ok := strings.Cut(s, " "); ok && len(name) >= 3 {
		if day = slices.Index(weekdays, strings.ToLower(name[:3])); day >= 0 {
			s = rest
		}
	}
	if t, ok := parse("3:04PM", "3PM", "3:04 PM", "3 PM", "15:04"); ok {
		if day < 0 {
			if at = clock(t, 0); at.Before(just) {
				at = clock(t, 1)
			}
		} else {
			ahead := (day - int(now.Weekday()) + 7) % 7
			if at = clock(t, ahead); at.Before(just) {
				at = clock(t, ahead+7)
			}
		}
	} else if t, ok := parse("Jan 2, 2006, 3:04PM", "Jan 2, 2006, 3PM", "Jan 2, 2006 3:04PM", "Jan 2, 2006 3PM", "Jan 2, 2006", "2006-01-02 15:04"); ok {
		at = t
	} else if t, ok := parse("Jan 2, 3:04PM", "Jan 2, 3PM", "Jan 2 3:04PM", "Jan 2 3PM", "Jan 2"); ok {
		if at = t.AddDate(now.Year(), 0, 0); at.Before(just) {
			at = t.AddDate(now.Year()+1, 0, 0)
		}
	}
	if at.IsZero() || at.Before(just) || at.After(now.Add(resetMax)) {
		return time.Time{}
	}
	return at.UTC()
}

// waitsForLimit reports whether the worker itself queues a job again when a
// limit stopped it: work of a task, or a job the human queued by hand. A
// dispatch is the dispatcher's to send again, and a module that asked for an
// answer at once gets the failure. A stamp is worth one run, that of a whole run
// counts each of its jobs, and a saved conversation holds the unanswered turn, so
// jobs with one of these are not repeated.
func (w *Worker) waitsForLimit(j *Job) bool {
	return j.RequestedBy != "module:dispatcher" && j.Approval == 0 && j.CoveredBy == 0 && j.Session == "" && j.Dir == "" &&
		(j.Task != 0 || slices.Contains(w.Cfg.Run.LimitWaitActors, j.RequestedBy)) && j.LimitTries < limitTriesMax
}

// limited records a run that a limit ended: the job goes back into the queue
// until the reset, or fails with the limit on it.
func (w *Worker) limited(x *Job, h *limitHit, now time.Time) {
	x.Limit, x.LimitModel, x.LimitUntil = true, h.model, ""
	until := h.until
	if !until.IsZero() {
		x.LimitUntil = until.Format(time.RFC3339)
	}
	if !w.waitsForLimit(x) {
		return
	}
	if until.IsZero() {
		until = now.Add(time.Duration(w.Cfg.Run.LimitWaitMinutes) * time.Minute)
	}
	// A minute more: the reset is given to the minute.
	x.LimitTries++
	x.State, x.NotBefore = StateQueued, until.Add(time.Minute).UTC().Format(time.RFC3339)
	x.Worker, x.Started, x.Finished, x.ExitCode, x.WallMS = "", "", "", nil, 0
}

// heldBack reports whether a queued job still waits for a limit to reset.
func (j *Job) heldBack(now time.Time) bool {
	t, err := time.Parse(time.RFC3339, j.NotBefore)
	return err == nil && now.Before(t)
}

func (j *Job) heldReason() string {
	return fmt.Sprintf("a usage limit stopped it; it starts again after %s", j.NotBefore)
}
