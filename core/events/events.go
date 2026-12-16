// Package events is the append-only event log: every state-changing action
// in the core and in modules lands here as one Event. Payloads are redacted
// before they are stored, so secrets never reach the log.
package events

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Event is one entry of the log.
type Event struct {
	ID      int64          `json:"id"`
	TS      time.Time      `json:"ts"`
	Actor   string         `json:"actor"`
	Action  string         `json:"action"`
	Subject string         `json:"subject,omitempty"`
	Summary string         `json:"summary"`
	Payload map[string]any `json:"payload,omitempty"`
}

// Query selects events. After > 0 returns events with a larger id, oldest
// first, at most Limit; otherwise the last Limit events (below Before when
// set), oldest first. Filters narrow both forms; empty filters match all.
type Query struct {
	After  int64
	Before int64
	Limit  int
	// Actor matches the actor exactly.
	Actor string
	// Action matches the action exactly or as a dotted prefix ("tasks"
	// matches "tasks.created", "core.module" matches "core.module.run").
	Action string
	// Subject matches the subject exactly.
	Subject string
	// Text matches a case-insensitive substring of summary, subject or payload.
	Text string
}

// MaxLimit caps one query.
const MaxLimit = 1000

// MaxWait caps how long one query may wait for new events.
const MaxWait = 30 * time.Second

// MaxFilter caps the length of one filter value.
const MaxFilter = 256

// ParseQuery reads a query from URL values: after, before, limit (default
// 50), actor, action, subject, q (text) and wait (seconds, at most MaxWait).
// The API and the module bus share it.
func ParseQuery(v url.Values) (Query, time.Duration, error) {
	var q Query
	num := func(name string, def int64) (int64, error) {
		s := v.Get(name)
		if s == "" {
			return def, nil
		}
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("%s must be a non-negative integer", name)
		}
		return n, nil
	}
	var err error
	if q.After, err = num("after", 0); err != nil {
		return q, 0, err
	}
	if q.Before, err = num("before", 0); err != nil {
		return q, 0, err
	}
	limit, err := num("limit", 50)
	if err != nil {
		return q, 0, err
	}
	q.Limit = int(min(limit, MaxLimit))
	wait, err := num("wait", 0)
	if err != nil {
		return q, 0, err
	}
	if time.Duration(wait)*time.Second > MaxWait {
		return q, 0, fmt.Errorf("wait must be at most %d seconds", int(MaxWait/time.Second))
	}
	q.Actor, q.Action, q.Subject, q.Text = v.Get("actor"), v.Get("action"), v.Get("subject"), v.Get("q")
	for _, f := range []string{q.Actor, q.Action, q.Subject, q.Text} {
		if len(f) > MaxFilter {
			return q, 0, fmt.Errorf("a filter is longer than %d bytes", MaxFilter)
		}
	}
	return q, time.Duration(wait) * time.Second, nil
}

// Backend stores events; package store implements it on SQLite.
type Backend interface {
	InsertEvent(ctx context.Context, e Event) (int64, error)
	ListEvents(ctx context.Context, q Query) ([]Event, error)
}

// Log is the event log over a Backend.
type Log struct {
	backend Backend
	now     func() time.Time

	mu   sync.Mutex
	wake chan struct{}
}

// New returns a Log over b.
func New(b Backend) *Log { return &Log{backend: b, now: time.Now, wake: make(chan struct{})} }

// pollEvery is how often Wait looks at the backend for events that other
// processes appended (a CLI run writes the store without the server).
const pollEvery = 250 * time.Millisecond

// Woke tells waiters that this process appended events; callers that store
// prepared events themselves call it after their commit.
func (l *Log) Woke() {
	l.mu.Lock()
	close(l.wake)
	l.wake = make(chan struct{})
	l.mu.Unlock()
}

func (l *Log) waker() <-chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.wake
}

// Wait is List that, while nothing matches, waits up to d for new events.
// It answers an empty list when d passes or ctx ends first.
func (l *Log) Wait(ctx context.Context, q Query, d time.Duration) ([]Event, error) {
	deadline := time.NewTimer(min(d, MaxWait))
	defer deadline.Stop()
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	for {
		wake := l.waker()
		list, err := l.List(ctx, q)
		if err != nil || len(list) > 0 || d <= 0 {
			return list, err
		}
		select {
		case <-ctx.Done():
			return list, nil
		case <-deadline.C:
			return list, nil
		case <-wake:
		case <-tick.C:
		}
	}
}

// actionRe: a namespace ("core" or a module name) and at least one dotted part.
var actionRe = regexp.MustCompile(`^[a-z][a-z0-9-]*(\.[a-z0-9_-]+)+$`)

// ValidAction reports whether action is namespaced, e.g. "core.module.enable".
func ValidAction(action string) bool { return actionRe.MatchString(action) }

// ErrInvalid marks an event rejected before it reached the backend.
var ErrInvalid = errors.New("invalid event")

// Prepare validates and redacts e and stamps its time, without storing it;
// callers that write state and event in one transaction use it.
func (l *Log) Prepare(e Event) (Event, error) {
	e.Actor = strings.TrimSpace(e.Actor)
	if e.Actor == "" {
		return Event{}, fmt.Errorf("%w: actor is required", ErrInvalid)
	}
	if !ValidAction(e.Action) {
		return Event{}, fmt.Errorf("%w: action %q must look like namespace.verb", ErrInvalid, e.Action)
	}
	if len(e.Summary) > 1000 {
		return Event{}, fmt.Errorf("%w: summary longer than 1000 bytes", ErrInvalid)
	}
	e.TS = l.now().UTC()
	e.Payload = Redact(e.Payload)
	return e, nil
}

// Append validates, redacts and stores e, and returns it with its id and time.
func (l *Log) Append(ctx context.Context, e Event) (Event, error) {
	e, err := l.Prepare(e)
	if err != nil {
		return Event{}, err
	}
	id, err := l.backend.InsertEvent(ctx, e)
	if err != nil {
		return Event{}, fmt.Errorf("append event: %w", err)
	}
	e.ID = id
	l.Woke()
	return e, nil
}

// List returns events per q, with Limit clamped to 1..MaxLimit (default 50).
func (l *Log) List(ctx context.Context, q Query) ([]Event, error) {
	if q.Limit <= 0 {
		q.Limit = 50
	}
	if q.Limit > MaxLimit {
		q.Limit = MaxLimit
	}
	return l.backend.ListEvents(ctx, q)
}

// Redacted replaces every secret-shaped value.
const Redacted = "[redacted]"

var secretKeyRe = regexp.MustCompile(`(?i)(token|secret|password|passwd|api[_-]?key|authorization|cookie|private[_-]?key|credential)`)

// Redact returns a copy of payload with the values of secret-shaped keys
// replaced, recursively through nested objects and arrays.
func Redact(payload map[string]any) map[string]any {
	if payload == nil {
		return nil
	}
	out := make(map[string]any, len(payload))
	for k, v := range payload {
		if secretKeyRe.MatchString(k) {
			out[k] = Redacted
			continue
		}
		out[k] = redactValue(v)
	}
	return out
}

func redactValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return Redact(x)
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = redactValue(e)
		}
		return out
	}
	return v
}
