package wk

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestOfferedDirsStayInsideTheRoots(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, out, home := filepath.Join(base, "projects"), filepath.Join(base, "outside"), filepath.Join(base, "projects", "kombinat")
	for _, d := range []string{filepath.Join(root, "app"), filepath.Join(root, ".hidden"), out, home} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, to := range map[string]string{"away": out, "again": filepath.Join(root, "app")} {
		if err := os.Symlink(to, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KOMBINAT_ROOT", home)
	w := &Worker{Cfg: Defaults(), RawActor: "web"}
	if o := w.offerDirs(); !o.Allowed || len(o.Roots) != 0 || len(o.Dirs) != 0 {
		t.Fatalf("no roots: %+v", o)
	}
	w.Cfg.Workdir.Roots = []string{root, filepath.Join(base, "gone")}
	// The root holds the Kombinat root, so only the directory beside it is left.
	if o := w.offerDirs(); !slices.Equal(o.Dirs, []string{filepath.Join(root, "app")}) {
		t.Fatalf("offered: %+v", o)
	}
	w.RawActor = "api"
	if o := w.offerDirs(); o.Allowed || len(o.Dirs) != 0 {
		t.Fatalf("an actor that may choose none: %+v", o)
	}
}

func TestFleetListIsCheckedLikeAJob(t *testing.T) {
	w := &Worker{Cfg: Defaults()}
	got, err := w.readFleet(`{"agents": [
	 {"name": "ok", "command": ["cat"], "tier": "exec", "access": "full", "found": true, "shares_prompts": false, "description": "a\nb"},
	 {"name": "gone", "command": ["x"], "tier": "read", "access": "read", "found": false, "missing": "x is not on PATH"},
	 {"name": "odd", "command": ["cat"], "tier": "read", "access": "full", "found": true},
	 {"name": "../x", "command": ["cat"], "tier": "read", "access": "read", "found": true}], "warnings": []}`)
	if err != nil || len(got) != 3 {
		t.Fatalf("%v %+v", err, got)
	}
	if a := got[0]; !a.Found || !a.Gated || a.Description != "a b" || a.SharesPrompts == nil || *a.SharesPrompts {
		t.Fatalf("ok: %+v", a)
	}
	if a := got[1]; a.Found || a.Missing != "x is not on PATH" || a.SharesPrompts != nil {
		t.Fatalf("gone: %+v", a)
	}
	if a := got[2]; a.Found || a.Missing == "" {
		t.Fatalf("an agent enqueue refuses must not be offered: %+v", a)
	}
	for _, bad := range []string{`[]`, `{}`, `no`} {
		if _, err := w.readFleet(bad); err == nil {
			t.Fatalf("%s must not pass as a list", bad)
		}
	}
}
