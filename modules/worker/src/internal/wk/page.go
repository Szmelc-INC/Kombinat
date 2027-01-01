package wk

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// What the page of the web interface needs beyond the older commands
// (DECISIONS.md 71): the agents a job may name, the directories it may run
// in, and a finished job queued once more. Nothing here has rules of its own:
// an agent and a directory pass the checks of enqueue, and a retry is one.

// offeredAgent is one agent a job may name, or why it cannot run here.
type offeredAgent struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Tier        string `json:"tier"`
	Access      string `json:"access"`
	// Gated: a job of this agent waits for an approval whatever else it asks for.
	Gated   bool     `json:"gated"`
	Found   bool     `json:"found"`
	Missing string   `json:"missing,omitempty"`
	Models  []string `json:"models"`
	Efforts []string `json:"efforts"`
	// SharesPrompts is the fleet's statement; without one the key is left out
	// and counts as sharing.
	SharesPrompts *bool `json:"shares_prompts,omitempty"`
}

// talk reports whether a job is a turn of a conversation, by who asked for it.
func (w *Worker) talk(j *Job) bool { return slices.Contains(w.Cfg.Page.Talks, j.RequestedBy) }

type offeredDirs struct {
	Roots   []string `json:"roots"`
	Allowed bool     `json:"allowed"` // this caller may choose one (workdir.actors)
	Dirs    []string `json:"dirs"`
	Cut     bool     `json:"cut"`
}

type registryDoc struct {
	Source         string         `json:"source"` // fleet or worker
	Note           string         `json:"note,omitempty"`
	Agents         []offeredAgent `json:"agents"`
	Workdir        offeredDirs    `json:"workdir"`
	PromptMaxBytes int            `json:"prompt_max_bytes"`
}

// Registry lists what enqueue would accept for this caller.
func (w *Worker) Registry() registryDoc {
	doc := registryDoc{Source: "fleet", Workdir: w.offerDirs(), PromptMaxBytes: w.Cfg.Queue.PromptMaxBytes}
	agents, err := w.fleetAgents()
	if err != nil {
		doc.Source, doc.Note = "worker", cleanLine(err.Error(), 300)
		no := false // the human's own config, which the fleet takes as not sharing too
		for _, a := range w.Cfg.Agents {
			full, _ := w.Cfg.Agent(a.Name)
			o := offeredAgent{Name: full.Name, Tier: full.Tier, Access: "read", Gated: w.Cfg.Gated(full.Tier), Found: true, Models: []string{}, Efforts: []string{}, SharesPrompts: &no}
			if _, err := lookPath(full.Command[0]); err != nil {
				o.Found, o.Missing = false, full.Command[0]+": "+err.Error()
			}
			agents = append(agents, o)
		}
	}
	slices.SortFunc(agents, func(a, b offeredAgent) int { return strings.Compare(a.Name, b.Name) })
	doc.Agents = append([]offeredAgent{}, agents...)
	return doc
}

// fleetAgents asks the fleet for all its agents and checks each like a job's.
func (w *Worker) fleetAgents() ([]offeredAgent, error) {
	if w.Cfg.Fleet.Module == "" {
		return nil, fmt.Errorf("fleet.module is off")
	}
	if !w.Bus.Has() {
		return nil, fmt.Errorf("no module bus")
	}
	out, _, err := w.Bus.RunCLI(w.Cfg.Fleet.Module, []string{"--json", "agents", "--all"})
	if err != nil {
		return nil, err
	}
	return w.readFleet(out)
}

func (w *Worker) readFleet(out string) ([]offeredAgent, error) {
	var doc struct {
		Agents []json.RawMessage `json:"agents"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil || doc.Agents == nil {
		return nil, fmt.Errorf("the %s module's answer is not a list of agents", w.Cfg.Fleet.Module)
	}
	var list []offeredAgent
	for _, raw := range doc.Agents {
		var fa struct {
			fleetAgent
			Description   string `json:"description"`
			SharesPrompts *bool  `json:"shares_prompts"`
		}
		if json.Unmarshal(raw, &fa) != nil || !nameRe.MatchString(fa.Name) {
			continue
		}
		o := offeredAgent{Name: fa.Name, Description: cleanLine(fa.Description, 300), Tier: fa.Tier, Access: fa.Access, Gated: w.Cfg.Gated(fa.Tier),
			Models: append([]string{}, fa.Models...), Efforts: append([]string{}, fa.Efforts...), SharesPrompts: fa.SharesPrompts}
		if _, err := w.fromFleet(fa.Name, string(raw)); err == nil {
			o.Found = true
		} else if o.Missing = err.Error(); !fa.Found && fa.Missing != "" {
			o.Missing = cleanLine(fa.Missing, 300)
		}
		list = append(list, o)
	}
	return list, nil
}

const maxOfferedDirs = 200

// offerDirs names each of workdir.roots and the directories right inside it
// that CheckDir would accept, resolved. Hidden ones are left out.
func (w *Worker) offerDirs() offeredDirs {
	o := offeredDirs{Roots: append([]string{}, w.Cfg.Workdir.Roots...), Allowed: w.Human(), Dirs: []string{}}
	if !o.Allowed {
		return o
	}
	add := func(p string) {
		real, err := w.CheckDir(p)
		switch {
		case err != nil || slices.Contains(o.Dirs, real):
		case len(o.Dirs) >= maxOfferedDirs:
			o.Cut = true
		default:
			o.Dirs = append(o.Dirs, real)
		}
	}
	for _, r := range o.Roots {
		add(r)
		ents, _ := os.ReadDir(r)
		for _, e := range ents {
			if o.Cut {
				break
			}
			if !strings.HasPrefix(e.Name(), ".") && (e.IsDir() || e.Type()&os.ModeSymlink != 0) {
				add(filepath.Join(r, e.Name()))
			}
		}
	}
	return o
}

// Retry queues a finished job once more: a new job with the same request,
// checked and stamped like any other. A job whose
// prompt came from its task reads the task again.
func (w *Worker) Retry(id int64) (*Job, error) {
	d, err := w.Store.Read()
	if err != nil {
		return nil, err
	}
	j := d.find(id)
	if j == nil {
		return nil, fail(exitNotFound, "no job %d", id)
	}
	if j.Active() {
		return nil, fail(exitConflict, "job %d is not finished (%s)", id, j.State)
	}
	r := EnqueueRequest{Agent: j.Agent, Task: j.Task, TaskText: j.Task != 0 && !j.OwnPrompt, Title: j.Title, Priority: j.Priority, Model: j.Model, Effort: j.Effort, Dir: j.Dir, Tools: j.Tools}
	switch {
	case j.Continues == 0 && j.Resumes != "" && j.Started == "":
		r.Resume = j.Resumes
	case j.Continues == 0 && j.Resumes != "":
		r.Continue = j.ID
	case j.Continues == 0:
		r.KeepSession = j.Session != ""
	case j.Started != "": // the conversation went on with this job: only its latest turn can be continued
		r.Continue = j.ID
	default:
		r.Continue = j.Continues
	}
	if !r.TaskText {
		b, err := os.ReadFile(w.Store.promptFile(id))
		if err != nil {
			return nil, fail(exitConflict, "the prompt of job %d is gone: %v", id, err)
		}
		// Enqueue adds the rules again, as they are now.
		if j.AskedBytes > 0 && j.AskedBytes < len(b) {
			b = b[:j.AskedBytes]
		}
		r.Prompt = string(b)
	}
	for _, m := range w.Store.messages(j) {
		if r.Continue == 0 || m.State != msgRead { // what it was told stands in the conversation that goes on
			r.Added = append(r.Added, m.Text)
		}
	}
	return w.Enqueue(r)
}

func (c *cli) registry(args []string) error {
	if len(args) > 0 {
		return fail(exitUsage, "registry takes no arguments")
	}
	doc := c.w.Registry()
	return c.print(doc, func() {
		if doc.Note != "" {
			fmt.Fprintf(c.out, "the worker's own list: %s\n", doc.Note)
		}
		for _, a := range doc.Agents {
			line := a.Name + "  " + a.Tier
			if a.Gated {
				line += " (approval)"
			}
			if a.Access == "full" {
				line += ", full access"
			}
			if !a.Found {
				line += ", cannot run here: " + a.Missing
			}
			fmt.Fprintln(c.out, line)
		}
		switch {
		case len(doc.Workdir.Roots) == 0:
			fmt.Fprintln(c.out, "directories: none (workdir.roots is empty)")
		case !doc.Workdir.Allowed:
			fmt.Fprintf(c.out, "directories: not for %s (workdir.actors)\n", c.w.Actor)
		default:
			fmt.Fprintf(c.out, "directories: %s\n", strings.Join(doc.Workdir.Dirs, ", "))
		}
	})
}

func (c *cli) retry(args []string) error {
	id, err := oneID("retry", args)
	if err != nil {
		return err
	}
	j, err := c.w.Retry(id)
	if err != nil {
		return err
	}
	return c.queued(j)
}
