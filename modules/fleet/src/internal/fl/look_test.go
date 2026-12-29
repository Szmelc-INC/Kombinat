package fl

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLookSpec(t *testing.T) {
	yes, no := true, false
	ok := func(s Spec) *Spec {
		s.Name, s.Tier = "look", "read"
		if s.Driver == "" {
			s.Driver = "claude"
		}
		if s.Access == "" {
			s.Access = "look"
		}
		return &s
	}
	for _, c := range []struct {
		s    *Spec
		web  bool
		want string
	}{
		{ok(Spec{}), true, ""},
		{ok(Spec{ReadDirs: []string{"/srv/notes"}}), false, ""},
		{ok(Spec{ReadDirs: []string{"/srv/notes"}, Web: &yes}), true, ""},
		{ok(Spec{Web: &no}), false, "nothing"},
		{ok(Spec{ReadDirs: []string{"notes"}}), false, "absolute"},
		{ok(Spec{ReadDirs: []string{"/srv/../etc"}}), false, "absolute"},
		{ok(Spec{ReadDirs: []string{"/srv/notes/"}}), false, "absolute"},
		{ok(Spec{ReadDirs: []string{"/srv/a\nb"}}), false, "absolute"},
		{ok(Spec{Driver: "codex"}), false, "keep to reading"},
		{ok(Spec{Access: "read", ReadDirs: []string{"/srv/notes"}}), false, "only for access look"},
		{ok(Spec{Access: "read", Web: &yes}), false, "only for access look"},
	} {
		err := c.s.normalize()
		if c.want == "" {
			if err != nil || c.s.looksAtWeb() != c.web {
				t.Errorf("%+v: %v, web %v", c.s, err, c.s.looksAtWeb())
			}
		} else if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.s, err, c.want)
		}
	}
}

func TestReadDirProblem(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mk := func(p string) string {
		p = filepath.Join(base, p)
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	notes, home, root := mk("home/me/notes"), mk("home/me"), mk("kb/root")
	t.Setenv("HOME", home)
	t.Setenv("KOMBINAT_ROOT", root)
	link := filepath.Join(base, "link")
	if err := os.Symlink(home, link); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(base, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if why := readDirProblem(notes); why != "" {
		t.Errorf("a plain folder: %s", why)
	}
	for p, want := range map[string]string{
		home: "home directory", filepath.Dir(home): "home directory", root: "Kombinat root", filepath.Dir(root): "Kombinat root", mk("kb/root/secrets"): "Kombinat root",
		link: "is a link", filepath.Join(link, "notes"): "is a link", file: "not a folder", filepath.Join(base, "none"): "cannot be read",
		"/": "too wide", "/usr": "too wide",
	} {
		if why := readDirProblem(p); !strings.Contains(why, want) {
			t.Errorf("%s: %q, want %q", p, why, want)
		}
	}
	for p, want := range map[string]bool{"/": true, "/mnt": true, "/mnt/c": true, "/mnt/c/Users": true, "/mnt/c/users/me": true, "/home/me": true,
		"/mnt/c/Users/me/notes": false, "/home/me/notes": false, "/mnt/d/notes": false} {
		if tooWide.MatchString(p) != want {
			t.Errorf("tooWide(%s) != %v", p, want)
		}
	}
}

func TestLookCommand(t *testing.T) {
	bin := t.TempDir()
	for _, p := range []string{"claude", "claude.sh"} {
		if err := os.WriteFile(filepath.Join(bin, p), []byte("#!/bin/sh\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &Fleet{Cfg: Defaults(), Dir: bin}
	s := Spec{Name: "look", Driver: "claude", Access: "look", Tier: "read", Model: "opus"}
	if a := f.resolve(s, "config"); !a.Found || !slices.Equal(a.Command[1:], []string{"--access", "look", "--web", "--model", "opus"}) {
		t.Errorf("web: %+v", a)
	}
	s.ReadDirs = []string{dir}
	if a := f.resolve(s, "config"); !a.Found || !slices.Equal(a.Command[1:], []string{"--access", "look", "--folder", dir, "--model", "opus"}) {
		t.Errorf("a folder: %+v", a)
	}
	s.ReadDirs = []string{dir, "/"}
	if a := f.resolve(s, "config"); a.Found || !strings.Contains(a.Missing, "too wide") {
		t.Errorf("one bad folder stops the agent: %+v", a)
	}
}
