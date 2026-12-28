package modules

import (
	"context"
	"sync"
)

// inFlight is the work that goes on when its caller is gone (DECISIONS.md 73).
type inFlight struct {
	mu     sync.Mutex
	next   int
	live   map[int]context.CancelFunc
	idle   chan struct{} // closed when live gets empty; nil while nobody waits
	halted bool
}

// Detach returns a context for work a request asked for that must not stop
// halfway because the client hung up: it keeps the values of ctx and ends only
// with Halt or done, which the caller calls when the work is over. A run still
// ends at its own timeout. After Halt the context has ended already.
func (r *Runner) Detach(ctx context.Context) (out context.Context, done func()) {
	out, cancel := context.WithCancel(context.WithoutCancel(ctx))
	if r == nil {
		return out, cancel
	}
	f := &r.work
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.halted {
		cancel()
		return out, cancel
	}
	if f.live == nil {
		f.live = map[int]context.CancelFunc{}
	}
	id := f.next
	f.next++
	f.live[id] = cancel
	return out, func() {
		cancel()
		f.mu.Lock()
		defer f.mu.Unlock()
		delete(f.live, id)
		if len(f.live) == 0 && f.idle != nil {
			close(f.idle)
			f.idle = nil
		}
	}
}

// Wait returns when no detached work is left.
func (r *Runner) Wait() {
	f := &r.work
	f.mu.Lock()
	if len(f.live) == 0 {
		f.mu.Unlock()
		return
	}
	if f.idle == nil {
		f.idle = make(chan struct{})
	}
	idle := f.idle
	f.mu.Unlock()
	<-idle
}

// Halt stops all detached work, lets it log its end and takes no more.
func (r *Runner) Halt() {
	f := &r.work
	f.mu.Lock()
	f.halted = true
	for _, cancel := range f.live {
		cancel()
	}
	f.mu.Unlock()
	r.Wait()
}
