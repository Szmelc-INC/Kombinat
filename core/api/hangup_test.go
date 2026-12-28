package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Szmelc-INC/Kombinat/core/config"
	"github.com/Szmelc-INC/Kombinat/core/events"
	"github.com/Szmelc-INC/Kombinat/core/modules"
	"github.com/Szmelc-INC/Kombinat/core/store"
)

// A client that hangs up neither cuts a run in half nor keeps a write from
// the log; a read that waits for events ends with it.
func TestClientHangsUp(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cli.sh"), []byte(`touch "$KOMBINAT_DATA/began"; sleep 1; echo whole`), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "k.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	log := events.New(st)
	slow := &modules.Module{Name: "slow", Dir: dir, Manifest: &modules.Manifest{Name: "slow", Version: "0.1.0"}, Config: map[string]any{"enabled": true},
		Entrypoints: map[string]modules.Entrypoint{"cli": {Kind: "cli", Lang: "shell", Path: "cli.sh"}}}
	mgr := &modules.Manager{Modules: []*modules.Module{slow}, Store: st, Log: log}
	run := &modules.Runner{Manager: mgr, DataDir: t.TempDir(), Timeout: 10 * time.Second, Path: os.Getenv("PATH")}
	srv := &Server{Config: func() *config.Registry { return &config.Registry{} }, Log: log, Modules: mgr, Runner: run, Tokens: Tokens{token: "api"}}
	h := srv.Handler(port)
	ask := func(ctx context.Context, method, path, body string) {
		r := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(ctx)
		r.Host = "127.0.0.1:2137"
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		h.ServeHTTP(httptest.NewRecorder(), r)
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for i := 0; i < 100; i++ {
			if _, err := os.Stat(filepath.Join(run.DataDir, "slow", "began")); err == nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		cancel()
	}()
	ask(ctx, "POST", "/api/modules/slow/run", "{}")
	list, _ := log.List(context.Background(), events.Query{Action: "core.module.run", Limit: 5})
	if len(list) != 1 || list[0].Payload["status"] != modules.StatusOK || list[0].Payload["stdout_bytes"] == float64(0) {
		t.Fatalf("run event: %+v", list)
	}

	ask(ctx, http.MethodPost, "/api/events", `{"action":"note.x","summary":"hi"}`)
	ask(ctx, http.MethodPost, "/api/modules/slow/stop", "{}")
	for _, action := range []string{"note.x", "core.module.stop"} {
		if list, _ := log.List(context.Background(), events.Query{Action: action, Limit: 5}); len(list) != 1 {
			t.Errorf("%s: %d events, want 1", action, len(list))
		}
	}

	start := time.Now()
	ask(ctx, http.MethodGet, "/api/events?after=9999&wait=20", "")
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("a wait went on for %s after its client", took)
	}
}
