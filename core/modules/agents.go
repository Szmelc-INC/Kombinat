package modules

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Szmelc-INC/Kombinat/core/config"
	"github.com/Szmelc-INC/Kombinat/core/events"
)

// Agent tokens (DECISIONS.md 65) let an agent call the API as itself while a
// job of it runs. A module granted actors.issue asks for one over its bus:
//
//	POST   /actors/agent-NAME/tokens       {"ttl_seconds": N, "depth": D, "ref": "job/7"}
//	DELETE /actors/agent-NAME/tokens/{id}  ends it early
//
// ref names the work the agent does with it, in the issuer's own words; the
// core only hands it on. A token lives only in this process and no longer than the bus it was asked
// for on, so a worker that dies or a core that stops leaves none behind.
const (
	// AgentActorPrefix starts every actor a token is issued for, so none can be
	// cli, web, tui, api, core:* or module:*.
	AgentActorPrefix = "agent-"
	// AgentTokenPrefix makes a token recognisable to whatever redacts text.
	AgentTokenPrefix = "kombinat_agent_"
	// MaxAgentTTL caps the life of one token.
	MaxAgentTTL = 24 * time.Hour
	// maxBusTokens caps the live tokens of one bus.
	maxBusTokens = 256
)

var agentTokenRe = regexp.MustCompile(AgentTokenPrefix + `[0-9a-f]{8}`)

// HoldsAgentToken reports whether text holds an agent token or most of one.
func HoldsAgentToken(text string) bool { return agentTokenRe.MatchString(text) }

// AgentTokens holds the live agent tokens of a serving core, by their SHA-256.
type AgentTokens struct {
	// MaxDepth is agents.max_depth; 0 issues nothing.
	MaxDepth int
	// Calls is agents.calls: the "NAME:ENTRYPOINT" runs a token may ask for.
	Calls []string
	// URL is the API's address, answered with each token.
	URL string
	// Taken are the actors of secrets/token-ACTOR files; none is issued again.
	Taken []string

	mu   sync.Mutex
	last int64
	live map[[sha256.Size]byte]agentToken
}

// Delegation is who a token stands for: the agent, how deep the work was
// handed on, and the work it was issued for.
type Delegation struct {
	Actor string
	Depth int
	Ref   string
}

var refRe = regexp.MustCompile(`^[a-z0-9][a-z0-9/._-]{0,63}$`)

type agentToken struct {
	Delegation
	id      int64
	expires time.Time
	bus     *busHandler
}

// errDepth marks a token refused because the chain is long enough.
var errDepth = errors.New("delegation is too deep")

func (a *AgentTokens) issue(h *busHandler, d Delegation, ttl time.Duration) (string, agentToken, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", agentToken{}, err
	}
	raw := AgentTokenPrefix + hex.EncodeToString(b)
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case a.MaxDepth < 1:
		return "", agentToken{}, fmt.Errorf("%w: agent tokens are off (agents.max_depth is 0)", ErrConflict)
	case d.Depth > a.MaxDepth:
		return "", agentToken{}, fmt.Errorf("%w: depth %d, agents.max_depth is %d", errDepth, d.Depth, a.MaxDepth)
	case slices.Contains(a.Taken, d.Actor):
		return "", agentToken{}, fmt.Errorf("%w: actor %s has a token file of its own", ErrConflict, d.Actor)
	case h.closed:
		return "", agentToken{}, fmt.Errorf("%w: the module bus is closing", ErrConflict)
	}
	now, mine := time.Now(), 0
	for k, t := range a.live {
		if !now.Before(t.expires) {
			delete(a.live, k)
		} else if t.bus == h {
			mine++
		}
	}
	if mine >= maxBusTokens {
		return "", agentToken{}, fmt.Errorf("%w: %d tokens are live already", ErrConflict, mine)
	}
	a.last++
	t := agentToken{Delegation: d, id: a.last, expires: now.Add(ttl), bus: h}
	if a.live == nil {
		a.live = map[[sha256.Size]byte]agentToken{}
	}
	a.live[sha256.Sum256([]byte(raw))] = t
	return raw, t, nil
}

// revoke ends one token of a bus; it reports whether there was one.
func (a *AgentTokens) revoke(h *busHandler, actor string, id int64) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for k, t := range a.live {
		if t.id == id && t.bus == h && t.Actor == actor {
			delete(a.live, k)
			return true
		}
	}
	return false
}

// closeBus ends every token of a bus and lets it issue no more, also to a
// request that is being answered right now.
func (a *AgentTokens) closeBus(h *busHandler) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	h.closed = true
	for k, t := range a.live {
		if t.bus == h {
			delete(a.live, k)
		}
	}
}

// Match returns who a live token stands for. It looks up a hash, so
// its timing says nothing about a token.
func (a *AgentTokens) Match(raw string) (d Delegation, ok bool) {
	if a == nil || !strings.HasPrefix(raw, AgentTokenPrefix) {
		return d, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	t, ok := a.live[sha256.Sum256([]byte(raw))]
	if !ok || !time.Now().Before(t.expires) {
		return d, false
	}
	return t.Delegation, true
}

// MayCall reports whether a token may run an entrypoint of a module.
func (a *AgentTokens) MayCall(module, entrypoint string) bool {
	return a != nil && slices.Contains(a.Calls, module+":"+entrypoint)
}

// WithAgent marks ctx as a request of an agent token. Every run under it, also
// one that a called module makes, learns the agent, the depth and the ref.
func WithAgent(ctx context.Context, d Delegation) context.Context {
	return context.WithValue(ctx, callKey{}, call{agent: d})
}

// FromAgent reports whether ctx belongs to a request of an agent token.
func FromAgent(ctx context.Context) bool { return callOf(ctx).agent.Actor != "" }

func (h *busHandler) issueToken(w http.ResponseWriter, r *http.Request) {
	actor := r.PathValue("actor")
	var req struct {
		TTLSeconds int64  `json:"ttl_seconds"`
		Depth      int    `json:"depth"`
		Ref        string `json:"ref"`
	}
	if err := busDecode(r, &req); err != nil && !errors.Is(err, io.EOF) {
		busError(w, http.StatusBadRequest, err.Error())
		return
	}
	switch {
	case h.call.agent.Actor != "":
		busError(w, http.StatusForbidden, "a run that an agent asked for issues no tokens")
		return
	case !strings.HasPrefix(actor, AgentActorPrefix) || !config.ValidName(actor):
		busError(w, http.StatusBadRequest, "the actor must be agent-NAME with a kebab-case name")
		return
	case req.TTLSeconds < 1 || req.TTLSeconds > int64(MaxAgentTTL/time.Second):
		busError(w, http.StatusBadRequest, fmt.Sprintf("ttl_seconds must be 1-%d", int64(MaxAgentTTL/time.Second)))
		return
	case req.Depth < 1:
		busError(w, http.StatusBadRequest, "depth must be at least 1")
		return
	case req.Ref != "" && !refRe.MatchString(req.Ref):
		busError(w, http.StatusBadRequest, "ref must be a short reference such as job/7")
		return
	case h.r.Agents == nil:
		busError(w, http.StatusConflict, "agent tokens exist only under kombinat serve")
		return
	}
	raw, t, err := h.r.Agents.issue(h, Delegation{actor, req.Depth, req.Ref}, time.Duration(req.TTLSeconds)*time.Second)
	switch {
	case errors.Is(err, errDepth):
		busError(w, http.StatusLoopDetected, err.Error())
		return
	case errors.Is(err, ErrConflict):
		busError(w, http.StatusConflict, err.Error())
		return
	case err != nil:
		busError(w, http.StatusInternalServerError, err.Error())
		return
	}
	expires := t.expires.UTC().Format(time.RFC3339)
	// A token that is not in the log is not handed out.
	if err := h.tokenEvent(r.Context(), "issue", t, map[string]any{"expires_at": expires}); err != nil {
		h.r.Agents.revoke(h, actor, t.id)
		busError(w, http.StatusInternalServerError, err.Error())
		return
	}
	busJSON(w, http.StatusCreated, map[string]any{"id": t.id, "token": raw, "actor": t.Actor, "depth": t.Depth, "expires_at": expires, "url": h.r.Agents.URL})
}

func (h *busHandler) revokeToken(w http.ResponseWriter, r *http.Request) {
	actor := r.PathValue("actor")
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || h.r.Agents == nil || !h.r.Agents.revoke(h, actor, id) {
		busError(w, http.StatusNotFound, "no such live token of this module")
		return
	}
	// The token is gone whatever the log says, so a failed write is only told.
	if err := h.tokenEvent(r.Context(), "revoke", agentToken{Delegation: Delegation{Actor: actor}, id: id}, nil); err != nil {
		busError(w, http.StatusInternalServerError, "revoked, but not logged: "+err.Error())
		return
	}
	busJSON(w, http.StatusOK, map[string]any{"id": id})
}

// tokenEvent logs who issued or revoked a token for whom, never the token.
func (h *busHandler) tokenEvent(ctx context.Context, verb string, t agentToken, payload map[string]any) error {
	if payload == nil {
		payload = map[string]any{}
	}
	payload["id"] = t.id
	if t.Depth > 0 {
		payload["depth"] = t.Depth
	}
	if t.Ref != "" {
		payload["ref"] = t.Ref
	}
	_, err := h.r.Manager.Log.Append(context.WithoutCancel(ctx), events.Event{Actor: "module:" + h.m.Name, Action: "core.agent.token." + verb,
		Subject: t.Actor, Summary: fmt.Sprintf("%s: token %d of %s", verb, t.id, t.Actor), Payload: payload})
	return err
}
