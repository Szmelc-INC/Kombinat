# <Display name>
> <One sentence a human understands: what this module does.> Version <x.y.z>; entrypoints: <api/cli/ui/worker>.

## How it works
<The flow, legible top to bottom: inputs → processing → outputs. The API routes it adds, the events it emits, the jobs it runs. No magic (`AGENTS.md`, The one law).>

## Configuration
Every key from `config.default.toml`, one line each: `<key>` (<type>, default `<value>`) — <what it changes>.

## Setup
<Grants it asks for in `module.json` (`grants`: actors.issue, env, events.read, modules.call, schedule, worker) and why; the operator grants them in `config/core.toml` (`modules.grants`, `DECISIONS.md` 34). Prerequisites; enable with `kombinat module enable <name>`; the first verification command that proves the module runs.>

## Agent setup
<Paste-ready brief for any agent operating this module: which API calls or CLI commands it may use, which capabilities it gets, which `ASSERTIONS.md` invariants gate them, and what it must never do.>
