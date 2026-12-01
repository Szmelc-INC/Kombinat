package cli

import (
	"context"
	"maps"
	"strings"
	"sync"

	"github.com/Szmelc-INC/Kombinat/core/config"
	"github.com/Szmelc-INC/Kombinat/core/modules"
)

// live keeps a running server's modules and module config equal to the disk.
// The core config is read once: its changes need a restart.
type live struct {
	env  *Env
	core *Core

	mu     sync.Mutex
	reg    *config.Registry
	prints map[string]string
	failed string
}

func newLive(env *Env, core *Core) *live {
	return &live{env: env, core: core, reg: core.Config, prints: core.prints}
}

// Config is the config as of the last refresh.
func (l *live) Config() *config.Registry {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.reg
}

// Refresh discovers modules again when a module or config file changed. It
// never starts or stops a module: a new one is in the state the store or its
// own `enabled` default says.
func (l *live) Refresh(ctx context.Context) {
	l.mu.Lock()
	defer l.mu.Unlock()
	// Prints come first: a file changed during the load differs next time.
	prints := modules.Prints(l.reg)
	if maps.Equal(prints, l.prints) {
		return
	}
	reg, err := l.reg.Reload()
	var mods []*modules.Module
	if err == nil {
		mods, err = modules.Discover(reg)
	}
	if err != nil {
		if l.failed != err.Error() {
			l.failed = err.Error()
			l.env.Warnf("modules not discovered again: %v", err)
		}
		return
	}
	l.failed = ""
	change := modules.Compare(l.core.Modules.List(), mods, l.prints, prints)
	l.reg, l.prints = reg, prints
	l.core.Modules.Replace(mods)
	if change.Empty() {
		return
	}
	ctx = context.WithoutCancel(ctx)
	var parts []string
	for _, p := range []struct {
		word  string
		names []string
	}{{"added", change.Added}, {"removed", change.Removed}, {"changed", change.Changed}} {
		if len(p.names) > 0 {
			parts = append(parts, p.word+" "+strings.Join(p.names, ", "))
		}
	}
	l.env.event(ctx, l.core, "core.module.rescan", "modules: "+strings.Join(parts, "; "),
		map[string]any{"added": change.Added, "removed": change.Removed, "changed": change.Changed})
	l.env.logInvalid(ctx, l.core, change.Invalid)
}
