package modules

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Szmelc-INC/Kombinat/core/events"
)

// The module bus (DECISIONS.md 35) is a small HTTP JSON API on a Unix socket
// that the core serves to one run (or one worker) while it lives. It works the
// same under `kombinat serve` and under a CLI run, needs no token, and offers
// only what the module's grants allow:
//
//	GET  /events                 events.read   the log, with the API's filters and wait
//	POST /events                 any           one NAME.* event, as the run's actor
//	GET  /modules                modules.call or modules.lifecycle   every module with its status
//	POST /modules/{name}/run     modules.call       run another module as module:NAME
//	POST /modules/{name}/{verb}  modules.lifecycle  enable, disable, start or stop, as module:NAME
//	POST /actors/{actor}/tokens  actors.issue       a token for an agent (agents.go); DELETE .../tokens/{id} ends it
const (
	// MaxCallDepth caps module→module calls in one chain (A→B→C).
	MaxCallDepth = 3
	busMaxBody   = 2 << 20
)

// BusGrants are the grants that give a run a bus.
var BusGrants = []string{"actors.issue", "events.read", "modules.call", "modules.lifecycle"}

type callKey struct{}

// call is the chain a nested run belongs to.
type call struct {
	depth  int
	origin string // the actor that started the chain
	// agent and delegation are set when an agent token started it (agents.go).
	agent      string
	delegation int
}

// nested is the call one module further, asked for by actor.
func (c call) nested(actor string) call {
	c.depth++
	if c.origin == "" {
		c.origin = actor
	}
	return c
}

func callOf(ctx context.Context) call {
	c, _ := ctx.Value(callKey{}).(call)
	return c
}

// Bus is one served socket.
type Bus struct {
	// Path is the socket, passed to the module as KOMBINAT_BUS.
	Path string
	dir  string
	srv  *http.Server
	h    *busHandler
	done chan struct{}
}

// Close stops serving, ends open requests and removes the socket.
func (b *Bus) Close() {
	if b == nil {
		return
	}
	b.h.r.Agents.closeBus(b.h)
	_ = b.srv.Close()
	<-b.done
	_ = os.RemoveAll(b.dir)
}

// needsBus reports whether m gets a bus for its runs.
func needsBus(m *Module) bool {
	for _, g := range BusGrants {
		if m.Has(g) {
			return true
		}
	}
	return false
}

// OpenBus serves a bus for module m acting as actor. Events written through
// it count against max (0 means MaxModuleEvents), per window when window > 0
// (workers live long), else for the bus's whole life.
func (r *Runner) OpenBus(ctx context.Context, m *Module, actor string, max int, window time.Duration) (*Bus, error) {
	dir, err := os.MkdirTemp("", "kombinat-bus-")
	if err != nil {
		return nil, fmt.Errorf("module bus: %w", err)
	}
	path := filepath.Join(dir, "bus.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		os.RemoveAll(dir)
		return nil, fmt.Errorf("module bus: %w", err)
	}
	if max <= 0 {
		max = MaxModuleEvents
	}
	h := &busHandler{r: r, m: m, actor: actor, call: callOf(ctx), max: max, window: window, since: time.Now()}
	b := &Bus{Path: path, dir: dir, h: h, done: make(chan struct{}),
		srv: &http.Server{Handler: h.routes(), ReadHeaderTimeout: 10 * time.Second}}
	go func() {
		defer close(b.done)
		_ = b.srv.Serve(ln)
	}()
	return b, nil
}

type busHandler struct {
	r     *Runner
	m     *Module
	actor string
	call  call

	mu     sync.Mutex
	sent   int
	max    int
	window time.Duration
	since  time.Time

	closed bool // guarded by AgentTokens.mu
}

func (h *busHandler) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /events", h.grant("events.read", h.readEvents))
	mux.HandleFunc("POST /events", h.writeEvent)
	mux.HandleFunc("GET /modules", h.grantAny([]string{"modules.call", "modules.lifecycle"}, h.listModules))
	mux.HandleFunc("POST /modules/{name}/run", h.grant("modules.call", h.runModule))
	mux.HandleFunc("POST /modules/{name}/{verb}", h.grant("modules.lifecycle", h.lifecycle))
	mux.HandleFunc("POST /actors/{actor}/tokens", h.grant("actors.issue", h.issueToken))
	mux.HandleFunc("DELETE /actors/{actor}/tokens/{id}", h.grant("actors.issue", h.revokeToken))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		busError(w, http.StatusNotFound, "no such bus route: "+r.Method+" "+r.URL.Path)
	})
	return mux
}

func (h *busHandler) grant(g string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !h.m.Has(g) {
			busError(w, http.StatusForbidden, fmt.Sprintf("%s does not hold the %s grant", h.m.Name, g))
			return
		}
		next(w, r)
	}
}

func (h *busHandler) grantAny(gs []string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		for _, g := range gs {
			if h.m.Has(g) {
				next(w, r)
				return
			}
		}
		busError(w, http.StatusForbidden, fmt.Sprintf("%s holds none of the grants %s", h.m.Name, strings.Join(gs, ", ")))
	}
}

// lifecycle enables, disables, starts or stops another module, acting as
// module:NAME; the lifecycle event names the actor that started the chain.
func (h *busHandler) lifecycle(w http.ResponseWriter, r *http.Request) {
	calls := map[string]func(*Manager, context.Context, string, string) (Result, error){
		"enable": (*Manager).Enable, "disable": (*Manager).Disable, "start": (*Manager).Start, "stop": (*Manager).Stop,
	}
	do, ok := calls[r.PathValue("verb")]
	if !ok {
		busError(w, http.StatusNotFound, "no such bus route: want run, enable, disable, start or stop")
		return
	}
	if r.PathValue("name") == h.m.Name {
		busError(w, http.StatusForbidden, "a module cannot change its own lifecycle through the bus")
		return
	}
	if h.call.agent != "" {
		busError(w, http.StatusForbidden, "a run that an agent asked for changes no module's lifecycle")
		return
	}
	ctx := context.WithValue(r.Context(), callKey{}, h.call.nested(h.actor))
	res, err := do(h.r.Manager, ctx, r.PathValue("name"), "module:"+h.m.Name)
	switch {
	case errors.Is(err, ErrNotFound):
		busError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrInvalid):
		busError(w, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, ErrConflict):
		busError(w, http.StatusConflict, err.Error())
	case err != nil:
		busError(w, http.StatusInternalServerError, err.Error())
	default:
		busJSON(w, http.StatusOK, res)
	}
}

func (h *busHandler) readEvents(w http.ResponseWriter, r *http.Request) {
	q, wait, err := events.ParseQuery(r.URL.Query())
	if err != nil {
		busError(w, http.StatusBadRequest, err.Error())
		return
	}
	list, err := h.r.Manager.Log.Wait(r.Context(), q, wait)
	if err != nil {
		busError(w, http.StatusInternalServerError, err.Error())
		return
	}
	busJSON(w, http.StatusOK, list)
}

func (h *busHandler) writeEvent(w http.ResponseWriter, r *http.Request) {
	var me moduleEvent
	if err := busDecode(r, &me); err != nil {
		busError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !strings.HasPrefix(me.Action, h.m.Name+".") {
		busError(w, http.StatusForbidden, fmt.Sprintf("action %q is outside the %s.* namespace", me.Action, h.m.Name))
		return
	}
	h.mu.Lock()
	if h.window > 0 && time.Since(h.since) >= h.window {
		h.sent, h.since = 0, time.Now()
	}
	full := h.sent >= h.max
	if !full {
		h.sent++
	}
	h.mu.Unlock()
	if full {
		busError(w, http.StatusTooManyRequests, fmt.Sprintf("more than %d events", h.max))
		return
	}
	if me.Subject == "" {
		me.Subject = h.m.Name
	}
	e, err := h.r.Manager.Log.Append(r.Context(), events.Event{Actor: h.actor, Action: me.Action, Subject: me.Subject, Summary: me.Summary, Payload: me.Payload})
	switch {
	case errors.Is(err, events.ErrInvalid):
		busError(w, http.StatusBadRequest, err.Error())
	case err != nil:
		busError(w, http.StatusInternalServerError, err.Error())
	default:
		busJSON(w, http.StatusCreated, e)
	}
}

func (h *busHandler) listModules(w http.ResponseWriter, r *http.Request) {
	states, err := h.r.Manager.States(r.Context())
	if err != nil {
		busError(w, http.StatusInternalServerError, err.Error())
		return
	}
	type entry struct {
		Name        string   `json:"name"`
		Version     string   `json:"version"`
		Status      string   `json:"status"`
		Entrypoints []string `json:"entrypoints"`
	}
	out := []entry{}
	for _, m := range h.r.Manager.List() {
		e := entry{Name: m.Name, Status: states[m.Name].Status(m.Valid())}
		if m.Manifest != nil {
			e.Version = m.Manifest.Version
		}
		for _, k := range OneShot {
			if _, ok := m.Entrypoints[k]; ok {
				e.Entrypoints = append(e.Entrypoints, k)
			}
		}
		out = append(out, e)
	}
	busJSON(w, http.StatusOK, out)
}

func (h *busHandler) runModule(w http.ResponseWriter, r *http.Request) {
	if h.call.depth+1 > MaxCallDepth {
		busError(w, http.StatusLoopDetected, fmt.Sprintf("module calls nest deeper than %d", MaxCallDepth))
		return
	}
	var req RunRequest
	if err := busDecode(r, &req); err != nil && !errors.Is(err, io.EOF) {
		busError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx := context.WithValue(r.Context(), callKey{}, h.call.nested(h.actor))
	res, err := h.r.Run(ctx, r.PathValue("name"), req, "module:"+h.m.Name)
	switch {
	case errors.Is(err, ErrNotFound):
		busError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrBadRequest):
		busError(w, http.StatusBadRequest, err.Error())
	case err != nil && res.Module == "":
		busError(w, http.StatusInternalServerError, err.Error())
	default:
		busJSON(w, http.StatusOK, res)
	}
}

func busDecode(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, busMaxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		if errors.Is(err, io.EOF) {
			return err
		}
		return fmt.Errorf("bad JSON body: %w", err)
	}
	if dec.More() {
		return errors.New("bad JSON body: trailing data")
	}
	return nil
}

func busJSON(w http.ResponseWriter, status int, data any) {
	busWrite(w, status, map[string]any{"ok": true, "data": data})
}

func busError(w http.ResponseWriter, status int, msg string) {
	busWrite(w, status, map[string]any{"ok": false, "error": msg})
}

func busWrite(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
