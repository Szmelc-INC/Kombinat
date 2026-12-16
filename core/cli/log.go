package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/Szmelc-INC/Kombinat/core/events"
)

func logCommand() *Command {
	return &Command{
		Name:    "log",
		Summary: "Show the event log, oldest first; filter it or follow it live",
		Flags: []Flag{
			{Name: "--tail", Arg: "N", Summary: "Show the last N events (default 20, max 1000)"},
			{Name: "--after", Arg: "ID", Summary: "Show events with an id above ID instead"},
			{Name: "--before", Arg: "ID", Summary: "Show the last N events with an id below ID (paging back)"},
			{Name: "--actor", Arg: "ACTOR", Summary: "Only events of this actor"},
			{Name: "--action", Arg: "ACTION", Summary: "Only this action or its dotted children (tasks, core.module)"},
			{Name: "--subject", Arg: "SUBJECT", Summary: "Only events about this subject"},
			{Name: "--grep", Arg: "TEXT", Summary: "Only events whose summary, subject or payload hold TEXT (any case)"},
			{Name: "--follow", Summary: "Keep printing new matching events until interrupted (JSON lines with --json)"},
		},
		Run: func(env *Env, args []string) int {
			path := []string{"log"}
			fs := flag.NewFlagSet("log", flag.ContinueOnError)
			tail := fs.Int("tail", 20, "")
			after := fs.Int64("after", 0, "")
			before := fs.Int64("before", 0, "")
			actor := fs.String("actor", "", "")
			action := fs.String("action", "", "")
			subject := fs.String("subject", "", "")
			grep := fs.String("grep", "", "")
			follow := fs.Bool("follow", false, "")
			rest, code, ok := env.parseFlags(path, fs, args)
			if !ok {
				return code
			}
			if len(rest) > 0 {
				return env.UsageError(path, "log takes no arguments")
			}
			if *tail < 1 || *after < 0 || *before < 0 {
				return env.UsageError(path, "--tail must be at least 1, --after and --before not negative")
			}
			if *follow && *before > 0 {
				return env.UsageError(path, "--follow cannot page back with --before")
			}
			for _, f := range []string{*actor, *action, *subject, *grep} {
				if len(f) > events.MaxFilter {
					return env.UsageError(path, "a filter is longer than %d bytes", events.MaxFilter)
				}
			}
			core := env.OpenCore()
			if core == nil {
				return ExitError
			}
			defer core.Close()
			q := events.Query{After: *after, Before: *before, Limit: *tail, Actor: *actor, Action: *action, Subject: *subject, Text: *grep}
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			list, err := core.Log.List(ctx, q)
			if err != nil {
				env.Errorf("%v", err)
				return ExitError
			}
			if !*follow {
				if env.JSON {
					return env.PrintJSON(list)
				}
				env.printEvents(list)
				return ExitOK
			}
			last, err := lastID(ctx, core, list)
			if err != nil {
				env.Errorf("%v", err)
				return ExitError
			}
			for {
				env.streamEvents(list)
				if len(list) > 0 {
					last = list[len(list)-1].ID
				}
				q.After, q.Before, q.Limit = last, 0, events.MaxLimit
				list, err = core.Log.Wait(ctx, q, events.MaxWait)
				if ctx.Err() != nil {
					return ExitOK
				}
				if err != nil {
					env.Errorf("%v", err)
					return ExitError
				}
			}
		},
	}
}

// lastID is where a follow starts: the newest printed event, else the newest
// event in the log, so a follow with filters never replays the past.
func lastID(ctx context.Context, core *Core, printed []events.Event) (int64, error) {
	if len(printed) > 0 {
		return printed[len(printed)-1].ID, nil
	}
	newest, err := core.Log.List(ctx, events.Query{Limit: 1})
	if err != nil || len(newest) == 0 {
		return 0, err
	}
	return newest[0].ID, nil
}

// streamEvents prints events as they come: JSON lines, or the table rows.
func (env *Env) streamEvents(list []events.Event) {
	if !env.JSON {
		env.printEvents(list)
		return
	}
	for _, e := range list {
		b, _ := json.Marshal(e)
		fmt.Fprintln(env.Stdout, string(b))
	}
}

func (env *Env) printEvents(list []events.Event) {
	rows := make([][]string, 0, len(list))
	for _, e := range list {
		summary := e.Summary
		if e.Subject != "" {
			summary = "[" + e.Subject + "] " + summary
		}
		rows = append(rows, []string{
			"#" + strconv.FormatInt(e.ID, 10),
			e.TS.Local().Format("2006-01-02 15:04:05"),
			e.Actor,
			e.Action,
			summary,
		})
	}
	env.grid(rows, []string{dim, dim, "", cyan, ""})
}

// grid prints aligned columns; the last column is never padded.
func (env *Env) grid(rows [][]string, styles []string) {
	if len(rows) == 0 {
		return
	}
	widths := make([]int, len(rows[0]))
	for _, r := range rows {
		for i, c := range r {
			if n := len([]rune(c)); n > widths[i] {
				widths[i] = n
			}
		}
	}
	for _, r := range rows {
		var b strings.Builder
		for i, c := range r {
			cell := c
			if styles[i] != "" {
				cell = env.paint(styles[i], c)
			}
			b.WriteString(cell)
			if i < len(r)-1 {
				b.WriteString(strings.Repeat(" ", widths[i]-len([]rune(c))+2))
			}
		}
		fmt.Fprintln(env.Stdout, b.String())
	}
}
