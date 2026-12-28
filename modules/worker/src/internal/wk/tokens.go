package wk

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Agent tokens (DECISIONS.md 65). While a job of an agent with api = true
// runs, the agent holds a token of the core for the actor agent-NAME, one
// level deeper than the job. The token goes into the adapter's environment
// and nowhere else: no file, argv, job, event, log line or error holds it.

// Caller is the agent behind this run, as the core says: the run's origin, how
// deep the work was handed on and the job the agent runs in. Empty for a human, a schedule or a module.
type Caller struct {
	Origin string
	Depth  int
	Job    int64
}

// agentCommands are what the worker answers to an agent, for its own jobs.
var agentCommands = []string{"enqueue", "list", "show", "output", "cancel"}

func callerFromEnv() (Caller, error) {
	c := Caller{Origin: os.Getenv("KOMBINAT_ORIGIN")}
	raw := os.Getenv("KOMBINAT_DEPTH")
	if c.Origin == "" && raw == "" {
		return c, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || c.Origin == "" {
		return c, fail(exitConfig, "KOMBINAT_ORIGIN and KOMBINAT_DEPTH must name an agent and a depth of at least 1")
	}
	c.Depth = n
	// Only this worker's own tokens name a job: work that another module's
	// token asks for belongs to no job and could not be counted.
	id, _ := strings.CutPrefix(os.Getenv("KOMBINAT_ORIGIN_REF"), "job/")
	if c.Job, err = strconv.ParseInt(id, 10, 64); err != nil || c.Job < 1 {
		return c, fail(exitConfig, "KOMBINAT_ORIGIN_REF must name the job of %s, as job/ID", c.Origin)
	}
	return c, nil
}

// mine reports whether the caller may see and touch a job: an agent only
// those it asked for, anyone else all of them.
func (w *Worker) mine(j *Job) bool { return w.Caller.Origin == "" || j.Origin == w.Caller.Origin }

// askedBy returns the running job in which the caller's agent asks for work, or
// why it may ask for no more. It is read under the store's lock.
func (w *Worker) askedBy(d *storeDoc) (*Job, error) {
	p := d.find(w.Caller.Job)
	switch {
	case p == nil || p.State != StateRunning || "agent-"+p.Agent != w.Caller.Origin:
		return nil, fail(exitConflict, "job %d of %s does not run any more, so it queues nothing", w.Caller.Job, w.Caller.Origin)
	case p.Asked >= w.Cfg.Queue.MaxPerJob:
		return nil, fail(exitConflict, "job %d has asked for %d jobs; queue.max_per_job is %d", p.ID, p.Asked, w.Cfg.Queue.MaxPerJob)
	}
	return p, nil
}

// checkCaller refuses what an agent may not ask for. --dir and --tools fall to
// listed, which knows no agent.
func (w *Worker) checkCaller(r EnqueueRequest) error {
	switch {
	case w.Caller.Origin == "":
		return nil
	case r.Task != 0:
		return fail(exitConfig, "--task: an agent (%s) gives its prompt itself", w.Caller.Origin)
	case r.Priority > 0:
		return fail(exitConfig, "--priority: an agent (%s) may not go before others", w.Caller.Origin)
	}
	return nil
}

var (
	agentTokenRe = regexp.MustCompile(`kombinat_agent_[0-9a-f]{8,}`)
	wholeTokenRe = regexp.MustCompile(`^kombinat_agent_[0-9a-f]{64}$`)
)

// apiToken is a live token of one job. Its value never leaves env and trimTail.
type apiToken struct {
	value, url string
	end        func()
	once       sync.Once
}

// revoke ends the token; a second call waits for the first.
func (t *apiToken) revoke() {
	if t != nil {
		t.once.Do(t.end)
	}
}

// env is what the adapter gets. WSLENV names both for Windows programs, which
// see no other variable of a WSL process.
func (t *apiToken) env(env []string) []string {
	if t == nil {
		return env
	}
	share := "KOMBINAT_API_URL/w:KOMBINAT_API_TOKEN/w"
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "WSLENV="); ok && v != "" {
			share = v + ":" + share
		}
	}
	return append(env, "KOMBINAT_API_URL="+t.url, "KOMBINAT_API_TOKEN="+t.value, "WSLENV="+share)
}

// trimTail drops the end of a token from the start of a text whose beginning
// was cut off: without its prefix, Scrub would not know it.
func (t *apiToken) trimTail(s string) string {
	if t == nil {
		return s
	}
	for i := 1; i < len(t.value)-3; i++ {
		if strings.HasPrefix(s, t.value[i:]) {
			return redacted + s[len(t.value)-i:]
		}
	}
	return s
}

// askToken gets the token of a job that is about to start. Without one the
// job runs all the same; why then says what the human should know.
func (w *Worker) askToken(j *Job) (tok *apiToken, why string) {
	if !j.API {
		return nil, ""
	}
	const without = "api: the agent runs without a token: "
	if !w.Bus.Has() {
		return nil, without + "no module bus"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	path := "/actors/agent-" + j.Agent + "/tokens"
	var got struct {
		ID    int64  `json:"id"`
		Token string `json:"token"`
		URL   string `json:"url"`
	}
	// A little longer than the job may run, for its last seconds after SIGTERM.
	ttl := min(j.TimeoutSeconds+10, 86400)
	if _, err := w.Bus.do(ctx, http.MethodPost, path, map[string]any{"ttl_seconds": ttl, "depth": j.Depth + 1, "ref": fmt.Sprintf("job/%d", j.ID)}, &got); err != nil {
		return nil, without + w.Cfg.Scrub(err.Error())
	}
	tok = &apiToken{value: got.Token, url: got.URL, end: func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if _, err := w.Bus.do(ctx, http.MethodDelete, fmt.Sprintf("%s/%d", path, got.ID), nil, nil); err != nil {
			w.Logf("job %d: revoking its token %d: %v", j.ID, got.ID, err)
		}
	}}
	u, err := url.Parse(got.URL)
	if !wholeTokenRe.MatchString(got.Token) || err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" {
		tok.revoke()
		return nil, without + "the core's answer is not a token and a local address"
	}
	return tok, ""
}
