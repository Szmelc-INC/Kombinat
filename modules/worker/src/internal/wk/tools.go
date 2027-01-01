package wk

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// What the fleet's adapters can do beyond one prompt, by driver. The adapter
// checks it again: one that does not know the flag fails the job.
var (
	mcpDrivers     = []string{"claude"}
	sessionDrivers = []string{"claude"}
)

// ---- sets of MCP servers -----------------------------------------------------------

// ToolServer is one MCP server of a set: a program the agent starts and
// talks to over stdio, or the address of one that runs already.
type ToolServer struct {
	Set     string   `json:"set"`
	Name    string   `json:"name"`
	Command []string `json:"command"`
	URL     string   `json:"url"`
	Env     []string `json:"env"`
}

const maxSetServers = 16

// checkTools groups tools.servers into sets. The default list holds one
// entry with every key empty, which shows the shape and makes no set.
func (c *Config) checkTools() error {
	for _, a := range c.Tools.Actors {
		if a == "" || strings.ContainsAny(a, " \t\n") {
			return fail(exitConfig, "tools.actors %q is not an actor name", a)
		}
	}
	c.toolSets = map[string][]ToolServer{}
	for i, s := range c.Tools.Servers {
		if s.Set == "" && s.Name == "" && s.URL == "" && len(s.Command) == 0 && len(s.Env) == 0 {
			continue
		}
		if err := s.check(); err != nil {
			return fail(exitConfig, "tools.servers[%d] %v", i, err)
		}
		set := c.toolSets[s.Set]
		if slices.ContainsFunc(set, func(o ToolServer) bool { return o.Name == s.Name }) {
			return fail(exitConfig, "tools.servers[%d] server %q is twice in set %s", i, s.Name, s.Set)
		}
		if len(set) == maxSetServers {
			return fail(exitConfig, "tools.servers[%d] set %s has more than %d servers", i, s.Set, maxSetServers)
		}
		c.toolSets[s.Set] = append(set, s)
	}
	return nil
}

func (s ToolServer) check() error {
	if !nameRe.MatchString(s.Set) || len(s.Set) > 64 {
		return fmt.Errorf("set %q is not a kebab-case name", s.Set)
	}
	if !nameRe.MatchString(s.Name) || len(s.Name) > 64 {
		return fmt.Errorf("name %q is not a kebab-case name", s.Name)
	}
	if (len(s.Command) > 0) == (s.URL != "") {
		return fmt.Errorf("%s needs either a command or a url", s.Name)
	}
	// The agent's program would replace ${NAME}: the stamp must show what runs.
	for _, v := range append(append([]string{s.URL}, s.Command...), s.Env...) {
		if strings.ContainsRune(v, 0) || strings.Contains(v, "${") {
			return fmt.Errorf("%s: %q holds a NUL byte or ${", s.Name, v)
		}
	}
	if s.URL != "" {
		u, err := url.Parse(s.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return fmt.Errorf("%s: url must be http(s)://HOST/PATH without credentials, query or fragment", s.Name)
		}
		if len(s.Env) > 0 {
			return fmt.Errorf("%s: env goes only with a command", s.Name)
		}
		return nil
	}
	// A relative path would be looked up where the agent works and writes.
	if p := s.Command[0]; p == "" || (strings.Contains(p, "/") && !filepath.IsAbs(p)) {
		return fmt.Errorf("%s: the program %q must be a name on PATH or an absolute path", s.Name, p)
	}
	for _, e := range s.Env {
		k, _, ok := strings.Cut(e, "=")
		if !ok || !envNameRe.MatchString(k) || strings.HasPrefix(k, "KOMBINAT_") || secretNameRe.MatchString(k) {
			return fmt.Errorf("%s: env %q is refused (want NAME=VALUE; KOMBINAT_* and secret-shaped names never pass)", s.Name, k)
		}
	}
	return nil
}

// pickTools returns the servers of the set a job names. The set is the
// human's config; the job only names it.
func (w *Worker) pickTools(a Agent, set string) ([]ToolServer, error) {
	if set == "" {
		return nil, nil
	}
	if !w.listed(w.Cfg.Tools.Actors) {
		return nil, fail(exitConfig, "--tools: actor %s may not choose tools (tools.actors)", w.Actor)
	}
	servers, ok := w.Cfg.toolSets[set]
	if !ok {
		names := []string{}
		for n := range w.Cfg.toolSets {
			names = append(names, n)
		}
		sort.Strings(names)
		if len(names) == 0 {
			names = []string{"none"}
		}
		return nil, fail(exitUsage, "--tools: no set %q in tools.servers (configured: %s)", set, strings.Join(names, ", "))
	}
	if !slices.Contains(mcpDrivers, a.Driver) {
		return nil, fail(exitUsage, "agent %s cannot take MCP servers (drivers that can: %s)", a.Name, strings.Join(mcpDrivers, ", "))
	}
	if a.Access == "look" {
		return nil, fail(exitUsage, "agent %s only looks (access look): it cannot take MCP servers", a.Name)
	}
	for _, s := range servers {
		if len(s.Command) > 0 {
			if _, err := lookPath(s.Command[0]); err != nil {
				return nil, fail(exitConfig, "--tools: server %s of set %s: %s: %v", s.Name, set, s.Command[0], err)
			}
		}
	}
	return servers, nil
}

// mcpConfig is the set as the JSON of an MCP config file. It goes into the
// job's argv, so the snapshot and the stamp hold all of it.
func mcpConfig(servers []ToolServer) string {
	type server struct {
		Type    string            `json:"type"`
		Command string            `json:"command,omitempty"`
		Args    []string          `json:"args,omitempty"`
		Env     map[string]string `json:"env,omitempty"`
		URL     string            `json:"url,omitempty"`
	}
	all := map[string]server{}
	for _, s := range servers {
		if s.URL != "" {
			all[s.Name] = server{Type: "http", URL: s.URL}
			continue
		}
		v := server{Type: "stdio", Command: s.Command[0], Args: s.Command[1:], Env: map[string]string{}}
		for _, e := range s.Env {
			k, val, _ := strings.Cut(e, "=")
			v.Env[k] = val
		}
		all[s.Name] = v
	}
	b, _ := json.Marshal(map[string]any{"mcpServers": all})
	return string(b)
}

// toolLines shows the servers of a set to the human who stamps the job.
func toolLines(servers []ToolServer) string {
	var b strings.Builder
	for _, s := range servers {
		if s.URL != "" {
			fmt.Fprintf(&b, "  %s: %s\n", s.Name, s.URL)
			continue
		}
		cmd, _ := json.Marshal(s.Command)
		fmt.Fprintf(&b, "  %s: runs %s", s.Name, cmd)
		if len(s.Env) > 0 {
			env, _ := json.Marshal(s.Env)
			fmt.Fprintf(&b, " with %s", env)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// ---- saved conversations ---------------------------------------------------------------

// sessionRe is the id of a saved conversation: a lower-case UUID, chosen here
// before the agent starts, so the stamp shows it and no answer is parsed.
var sessionRe = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

func newSession() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b) // never fails: crypto/rand stops the program instead
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func (s Store) sessionDir(id string) string { return s.path("sessions", id) }

// Why a conversation cannot go on, in one word.
const (
	whyRequester = "requester" // it is a module's, an agent's or somebody else's
	whyUnsaved   = "unsaved"
	whyActive    = "active"
	whyUnstarted = "unstarted"
	whyLater     = "later"    // a later job went on with it
	whySettings  = "settings" // the caller may choose no directory, or no tools
)

func refuse(why, format string, a ...any) error {
	return failure{code: exitConflict, msg: "--continue: " + fmt.Sprintf(format, a...), why: why}
}

// mayContinue reports whether the caller may go on with a job by who asked for
// it: the same actor, or both are places of the one human. A module or an agent
// is in no such list, so it never goes on with the human's job, nor the human
// with its: a stage continued behind its workflow would leave that with a state
// that is not true.
func (w *Worker) mayContinue(j *Job) bool {
	human := w.Cfg.Gate.HumanActors
	return j.RequestedBy == w.Actor || slices.Contains(human, j.RequestedBy) && slices.Contains(human, w.Actor)
}

// goesOn tells why the caller may not continue j, or nil: j is the caller's, it
// ran, it is over, it saved its conversation and no later job used that since.
// jobs holds at least the jobs of that conversation.
func (w *Worker) goesOn(j *Job, jobs []*Job) error {
	switch {
	case !w.mayContinue(j):
		return refuse(whyRequester, "job %d was queued by %s, and only its requester may continue it (you are %s)", j.ID, j.RequestedBy, w.Actor)
	case j.Session == "":
		return refuse(whyUnsaved, "job %d kept no conversation (it was queued without --keep-session)", j.ID)
	case j.Active():
		return refuse(whyActive, "job %d is not finished (%s)", j.ID, j.State)
	case j.Started == "":
		return refuse(whyUnstarted, "job %d never ran, so there is nothing to continue", j.ID)
	}
	for _, x := range jobs {
		if x.Session != j.Session || x.ID <= j.ID {
			continue
		}
		if x.Active() {
			return refuse(whyActive, "job %d continues job %d already (%s)", x.ID, j.ID, x.State)
		}
		if x.Started != "" {
			return refuse(whyLater, "job %d went on with this conversation after job %d: continue job %d", x.ID, j.ID, x.ID)
		}
	}
	return nil
}

// continuable returns the job whose conversation the caller may go on with.
func (w *Worker) continuable(d *storeDoc, id int64) (*Job, error) {
	j := d.find(id)
	if j == nil {
		return nil, fail(exitNotFound, "--continue: no job %d", id)
	}
	return j, w.goesOn(j, d.Jobs)
}

// Reply says whether the caller may write on in the conversation of a job, as
// far as the queue alone can tell, so that a page offers it only then: the
// directory and the saved conversation are looked at when the message comes.
type Reply struct {
	OK  bool   `json:"ok"`
	Why string `json:"why,omitempty"` // whyRequester and so on
	// Gated: the next message waits for an approval. Until: it does not, for the
	// approval of an earlier one of the same caller covers it until then.
	Gated bool   `json:"gated,omitempty"`
	Until string `json:"until,omitempty"`
}

// jobView is a job as list and show print it: with a reply when it kept its
// conversation, and with takes while it can still get a message.
type jobView struct {
	*Job
	Reply *Reply `json:"reply,omitempty"`
	Takes *Takes `json:"takes,omitempty"`
	Told  int    `json:"told,omitempty"` // messages it got
}

func (w *Worker) views(d *storeDoc, jobs []*Job) []jobView {
	turns := map[string][]*Job{}
	for _, x := range d.Jobs {
		if x.Session != "" {
			turns[x.Session] = append(turns[x.Session], x)
		}
	}
	out := make([]jobView, 0, len(jobs))
	for _, j := range jobs {
		v := jobView{Job: j}
		if j.Session != "" {
			v.Reply = w.reply(j, turns[j.Session])
		}
		v.Told = len(w.Store.messages(j))
		if j.Active() {
			t := w.takes(j)
			v.Takes = &t
		}
		out = append(out, v)
	}
	return out
}

func (w *Worker) reply(j *Job, turns []*Job) *Reply {
	var f failure
	if errors.As(w.goesOn(j, turns), &f) {
		return &Reply{Why: f.why}
	}
	// The directory and the tools go along, and prepare asks who may choose them.
	if j.Dir != "" && !w.Human() || j.Tools != "" && !w.listed(w.Cfg.Tools.Actors) {
		return &Reply{Why: whySettings}
	}
	r := &Reply{OK: true, Gated: w.gated(j)}
	if r.Gated && w.covers(j, j) != 0 { // the next message as this one was
		r.Gated, r.Until = false, j.StampUntil
	}
	return r
}

// latestTurn is the newest job of the conversation x belongs to.
func latestTurn(d *storeDoc, x *Job) *Job {
	last := x
	for _, y := range d.Jobs {
		if y.Session == x.Session && y.ID > last.ID {
			last = y
		}
	}
	return last
}

// liveSession is one entry of the sessions module's list, as far as it matters here.
type liveSession struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Live bool   `json:"live"`
}

// openIn reports whether conversation id runs in some program right now.
func openIn(list []liveSession, id string) (liveSession, bool) {
	for _, s := range list {
		if s.ID == id && s.Live {
			return s, true
		}
	}
	return liveSession{}, false
}

// closedSession asks the module in sessions.module whether a conversation
// that no job started is open somewhere, a terminal for example: two
// programs must never write one conversation. No answer is a refusal.
func (w *Worker) closedSession(id string) error {
	m := w.Cfg.Sessions.Module
	if m == "" {
		return nil
	}
	var out struct {
		Sessions []liveSession `json:"sessions"`
	}
	if err := w.Bus.Call(m, map[string]any{"op": "list"}, &out); err != nil {
		return fail(exitConfig, "--resume: cannot tell whether conversation %s is open somewhere: module %s does not answer (%v)", id, m, err)
	}
	if s, open := openIn(out.Sessions, id); open {
		return fail(exitConflict, "--resume: conversation %s is open right now (%s session): close it there first, two programs must not write one conversation", id, s.Kind)
	}
	return nil
}

// earlier checks that a request may go on with the conversation of
// r.Continue and fills in what the request left out: the directory, the
// tools, the model and the effort of that job. Each is then checked like a
// value the caller gave.
func (w *Worker) earlier(r *EnqueueRequest, a Agent) (*Job, error) {
	d, err := w.Store.Read()
	if err != nil {
		return nil, err
	}
	j, err := w.continuable(d, r.Continue)
	if err != nil {
		return nil, err
	}
	switch {
	case j.Agent != a.Name:
		return nil, fail(exitConflict, "--continue: job %d ran agent %s, not %s", j.ID, j.Agent, a.Name)
	case !slices.Contains(sessionDrivers, a.Driver):
		return nil, fail(exitUsage, "--continue: agent %s cannot continue a conversation (drivers that can: %s)", a.Name, strings.Join(sessionDrivers, ", "))
	}
	given := r.Dir
	if given == "" {
		given = j.Dir
	}
	if j.Dir == "" {
		if given != "" {
			return nil, fail(exitConflict, "--continue: job %d ran in an empty directory of its own, not in %s", j.ID, given)
		}
		if st, err := os.Stat(w.Store.sessionDir(j.Session)); err != nil || !st.IsDir() {
			return nil, fail(exitConflict, "--continue: the directory job %d ran in is gone", j.ID)
		}
	} else {
		if now, err := filepath.EvalSymlinks(j.Dir); err != nil {
			return nil, fail(exitConflict, "--continue: the directory of job %d changed: %v", j.ID, err)
		} else if now != j.Dir {
			return nil, fail(exitConflict, "--continue: the directory of job %d changed: %s now resolves to %s", j.ID, j.Dir, now)
		}
		if now, err := filepath.EvalSymlinks(given); err != nil || now != j.Dir {
			return nil, fail(exitConflict, "--continue: job %d ran in %s, not in %s", j.ID, j.Dir, given)
		}
	}
	r.Dir = given
	for _, v := range []struct {
		to   *string
		from string
	}{{&r.Tools, j.Tools}, {&r.Model, j.Model}, {&r.Effort, j.Effort}} {
		if *v.to == "" {
			*v.to = v.from
		}
	}
	if err := w.savedSession(a, j.Session); err != nil {
		return nil, fail(exitConflict, "--continue: job %d cannot be continued: %v", j.ID, err)
	}
	return j, nil
}

// savedSession asks the adapter whether the conversation is still there. Only
// the adapter looks: with --check it starts no agent.
func (w *Worker) savedSession(a Agent, id string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, a.Command[0], "--resume", id, "--check")
	cmd.Env = adapterEnv(a, "", os.TempDir(), 0)
	errTail := &tail{max: 2000}
	cmd.Stderr = errTail
	err := cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if l := lastLine(termText(string(errTail.buf))); l != "" {
			if gone := envMissing(a); gone != "" {
				l += " (" + gone + ")"
			}
			return errors.New(l)
		}
	}
	return err
}
