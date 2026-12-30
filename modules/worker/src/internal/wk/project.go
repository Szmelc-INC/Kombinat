package wk

// card is what the projects module says about a directory (`rules`): the
// project it belongs to, whether agents stay out of it, and the project's
// rules as text for the prompt.
type card struct {
	Project    string `json:"project"`
	Excluded   bool   `json:"excluded"`
	ExcludedBy string `json:"excluded_by"`
	Closed     string `json:"closed"` // the folder ExcludedBy, a project, keeps agents out of
	Text       string `json:"text"`
}

// cardOf asks the projects module about a job's directory. With
// projects.module set, a job does not run when that module cannot answer: its
// prohibitions would be passed over in silence.
func (w *Worker) cardOf(dir string) (card, error) {
	var c card
	m := w.Cfg.Projects.Module
	if dir == "" || m == "" {
		return c, nil
	}
	if err := w.Bus.Call(m, map[string]any{"op": "rules", "dir": dir}, &c); err != nil {
		return card{}, fail(exitConfig, "the rules of the project in %s cannot be read (projects.module = %s): %v", dir, m, err)
	}
	if c.Excluded {
		return c, fail(exitConfig, "agents stay out of %s: the project %s closes %s", dir, c.ExcludedBy, c.Closed)
	}
	return c, nil
}
