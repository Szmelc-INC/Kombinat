# Decisions
Every deviation from `AGENTS.md`, `docs/CONVENTIONS.md` or a `PROMPTS/` brief — and every choice a brief left open — lands here in the same change that needs it. Format: context → decision → consequence.

## 1. The checked-in prompt suite governs
- Context: an earlier, longer prompt pack drafted alongside the private v1 describes a different repo layout (its own bootstrap step, JSON-only config, a different module file set). Agents may receive it pasted next to `PROMPTS/`.
- Decision: `AGENTS.md` and `PROMPTS/` in this repo govern; `tools/lint.sh` enforces their module format. The earlier pack is private reference only: its module queue, dependency order and done checks feed `PROMPTS/AUDIT.md`, and its core details fill gaps `PROMPTS/CORE.md` leaves open, each such fill recorded here.
- Consequence: no file from the earlier pack is copied into this public repo; where the two disagree, this repo wins without a further entry.

## 2. Bootstrap files the lint already required
- Context: `tools/lint.sh` requires `.github/workflows/check.yml`, `.github/PULL_REQUEST_TEMPLATE.md` and a `.gitignore` that ignores `secrets/` and `PORTING.local.md`; the first commits did not track them, so `main` failed its own lint and CI never ran.
- Decision: add them, plus `.gitattributes` (`* text=auto eol=lf`) and `.editorconfig`, so Windows checkouts get LF files that bash in WSL can run.
- Consequence: CI runs `shellcheck tools/*.sh` and `bash tools/lint.sh` on every push and pull request; the core phases extend the same `check` job.

## 3. Review gate and merge mode
- Context: `AGENTS.md` asks for a second agent or a human to run `PROMPTS/REVIEW.md`; `PROMPTS/MASTER.md` says the acting agent never merges its own PR unasked. The owner asked agents to review and merge their own PRs once CI is green, without spawning extra agents, using merge commits by default.
- Decision: the acting agent runs `PROMPTS/REVIEW.md` read-only on its own PR, posts the findings and the verdict as a PR comment, and merges with a merge commit (`gh pr merge --merge`) when CI is green and no P0/P1 is open. A rebase merge needs the owner's acknowledgement first, a squash merge the owner's explicit confirmation; no admin bypass ever.
- Consequence: every merged PR carries its review comment; a human or a second agent can still review any PR and their P0/P1 findings block the merge.

## 4. Core Go layout
- Context: `PROMPTS/CORE.md` fixes the `core/` package layout but not where `go.mod` lives or how packages arrive.
- Decision: one Go module at the repo root (`github.com/Szmelc-INC/Kombinat`); the binary is `core/cmd/kombinat`, each core package (`cli`, `config`, `events`, `store`, `modules`, `api`) lands with the phase that needs it, never earlier. `CGO_ENABLED=0`, so the binary stays static.
- Consequence: `go build ./...` and `go test ./...` cover the whole tree from the root; no empty packages wait ahead of their phase.

## 5. CLI conventions in the core CLI
- Context: the owner's CLI rules ask for colored per-command help, aligned tables, `--no-color` and `NO_COLOR`, `--json`, exit codes 0/1/2 and `completion` for bash, zsh and fish with installed files.
- Decision: the core CLI is one command registry; help and completion scripts are generated from it. The generated scripts are committed under `completions/` (`make completions`), and a Go test fails when they drift from the registry.
- Consequence: every new subcommand updates `completions/` in the same change, or `make check` fails.

## 6. TUI and packaging come after the core
- Context: the owner's project rules ask any CLI project for a Go TUI (bubbletea, lipgloss, bubbles, glamour), an Arch `PKGBUILD` and a `flake.nix`; `PROMPTS/CORE.md` keeps the core to router, loader, config, events, store and CLI, stdlib first.
- Decision: the TUI is a module (an interfaces module that reads and changes state only through the API), built after the core handoff; the `PKGBUILD` and `flake.nix` land in one packaging change right after phase 7, with their CI build steps.
- Consequence: the core takes no Charm dependency; until the packaging change merges, `make build` is the only install path.

## 7. TOML parser dependency
- Context: module defaults are `config.default.toml`; Go's standard library has no TOML parser.
- Decision: depend on `github.com/BurntSushi/toml` (MIT, no transitive dependencies), used only inside `core/config` behind one parse function.
- Consequence: exit plan — swap the parse function for another parser or a hand-written TOML subset without touching callers; `go.sum` pins the version.

## 8. Config layers, root and validation
- Context: `PROMPTS/CORE.md` asks for core config plus per-module defaults, merged and type-validated, without fixing file locations.
- Decision: the Kombinat root is `KOMBINAT_ROOT`, else the working directory. Layers, later wins: built-in `core/config/core.default.toml` or `modules/NAME/config.default.toml`, then `config/NAME.toml` (tracked, team), then `config/NAME.local.toml` (gitignored, personal). The defaults are the schema: an override key must exist there with the same TOML type; tables merge, arrays and scalars replace. A core problem stops the command (exit 1, file and key named); a module problem leaves only that module out.
- Consequence: no environment or flag layer per key yet; one arrives only when two real users need it. `kombinat config show` prints exactly what the core and modules see.

## 9. SQLite driver dependency
- Context: `PROMPTS/CORE.md` fixes SQLite in WAL mode; Go's standard library has `database/sql` but no SQLite driver, and the core builds with `CGO_ENABLED=0`.
- Decision: `modernc.org/sqlite`, a pure-Go driver (the Go conventions name it), used only inside `core/store`. Migrations only move forward (`PRAGMA user_version`); a database newer than the core is refused, not touched. Triggers make `events` append-only at the database level.
- Consequence: the binary stays static and cross-compiles for linux, darwin, windows and freebsd; exit plan — any `database/sql` SQLite driver drops in behind `store.Open`.

## 10. API envelope, browser guard and port fallback
- Context: `PROMPTS/CORE.md` asks for an HTTP JSON API on `127.0.0.1` and says a busy port is recorded in config; it leaves the response shape and browser threats open, and auth arrives only in phase 5.
- Decision: every response is `{"ok":true,"data":...}` or `{"ok":false,"error":"..."}`. Before any route runs, the API refuses a foreign `Host` header (DNS rebinding), a foreign `Origin` header, and any state-changing request without `Content-Type: application/json` (no simple cross-site form posts); request bodies are strict JSON capped at 1 MiB. A busy port falls back to a free one, logged as `core.api.port_fallback` and recorded with the PID in the machine-written `var/run/api.json`, not in a human-edited TOML file, so comments in personal config are never rewritten.
- Consequence: clients find the live port in `var/run/api.json`; `api.port = 0` always picks a free port, which tests use. The default port is 2138: 2137 is commonly taken on the team's machines.

## 11. One code path for CLI and API
- Context: the CLI and the API must not grow two implementations of one action.
- Decision: both call the same core packages (`config`, `store`, `events`, later the loader) on the same SQLite file; the CLI opens the store directly and works without a running server, WAL keeps CLI and server consistent. CLI actions log the actor `cli`, API actions `api` until phase 5 names token actors.
- Consequence: `kombinat log` and `GET /api/events` always agree; a CLI-only command is a bug unless it is local plumbing (`serve`, `completion`, `help`, `version`).

## 12. Module lifecycle semantics
- Context: `PROMPTS/CORE.md` names the lifecycle `enable|disable|start|stop` without defining the four states; the template's `config.default.toml` carries `enabled = false` and says runtime values come from the core store.
- Decision: `enable` turns a module on and starts it; `disable` stops it and turns it off; `stop` and `start` toggle only whether it runs, and `kombinat serve` starts every enabled module again at boot. The state lives in the `module_state` table, written in one transaction with its event; until the first lifecycle call, the module's `enabled` config key decides (`module ls` shows the source). Enabling needs every dependency enabled; disabling refuses while an enabled module depends on it. A call that changes nothing writes nothing.
- Consequence: a module's routes are live only while it is valid, enabled and running; otherwise they answer 404 like an absent route.

## 13. Entrypoint files and manifest validation
- Context: the template's `entrypoints` are booleans (`api`, `cli`, `ui`, `worker`) and say nothing about files or languages.
- Decision: a declared entrypoint is exactly one of `src/KIND.sh` (POSIX shell), `src/KIND.php` (PHP) or `src/KIND/main.go` (Go); a file for an undeclared kind is an error. The loader also requires strict manifest JSON with every key and no unknown one, a name equal to the directory, SemVer, `provides.api` and `provides.events` under the module's namespace, `provides.config` keys present in the defaults, the required files, a `SKILL.md` name equal to the module, and locales whose keys all start with `module.NAME.` and match across languages.
- Consequence: `kombinat module check` (and a Go test over the repo's `modules/`) is the module lint; an invalid module is listed with its reasons, logged once per server start as `core.module.invalid`, and never enabled.

## 14. Discovery at server start
- Context: the server could rescan `modules/` on every request or once.
- Decision: `kombinat serve` discovers modules once at start; lifecycle state is read from the store on every request, so CLI `enable`, `disable`, `start` and `stop` take effect on a running server at once.
- Consequence: a newly added or edited module directory needs a server restart; reloading without a restart becomes the modules manager's job.

## 15. API tokens from secrets/
- Context: `PROMPTS/CORE.md` asks for an auth token from `secrets/` for non-browser clients, with 401 when it is missing.
- Decision: `kombinat serve` creates `secrets/api_token` (32 random bytes, hex, mode 0600) when it is missing and prints only its path. Every API route needs `Authorization: Bearer TOKEN`; `secrets/api_token` acts as actor `api`, and each `secrets/token-ACTOR` file acts as `ACTOR`, so events name who did what. Tokens are at least 32 characters, unique, compared in constant time, and read once at server start; the event log records actor names, never tokens.
- Consequence: rotating a token means editing the file and restarting the server. Browser sessions with CSRF tokens are not in the core yet: the first web interface module asks for them through a `core-change` issue, and until then the browser guard (decision 10) plus the bearer token keep browsers out.

## 16. The API surface
- Context: phase 5 names `/api/modules`, `/api/modules/NAME`, `/api/events` and `/api/config` without methods or status codes.
- Decision: `GET /api/config` (merged config, secret-shaped keys redacted), `GET` and `POST /api/events` (a client may not write the reserved `core.*` namespace: 403, so every `core.*` event comes from the core itself), `GET /api/modules` (every module, invalid ones included, with state), `GET /api/modules/NAME` (a running module; 404 otherwise) and `POST /api/modules/NAME/ACTION` for `enable`, `disable`, `start` and `stop` (404 unknown module or action, 409 conflict, 422 invalid module). `api.Routes` lists them, and the tests walk that list.
- Consequence: the CLI lifecycle commands and the API call the same `modules.Manager` methods; a new route lands in `api.Routes` and its tests in the same change.

## 17. The module runtime contract
- Context: phase 6 asks the core to run a module entrypoint in Go, PHP or shell and log stdout, exit code and duration, without fixing how a module receives input or config.
- Decision: `POST /api/modules/NAME/run` and `kombinat module run NAME` run one `cli` or `api` entrypoint of a running module. No shell sits in between: argv is the interpreter (`sh`, `php -f`) or the built Go binary plus the request's args. The child runs in the module directory with a minimal environment: `PATH`, `HOME`, `LANG`, `LC_ALL`, `TMPDIR`, `TZ`, plus `KOMBINAT_MODULE`, `KOMBINAT_CONFIG` (the merged module config as JSON) and one `KOMBINAT_CFG_KEY` variable per config key (`module.name` becomes `KOMBINAT_CFG_MODULE_NAME`). The core's other variables, tokens included, never reach it. Stdin carries the request's `stdin`, at most 1 MiB. Output is capped (stdout 1 MiB, stderr the last 64 KiB). `runtime.timeout_seconds` (default 30) kills the whole process group. A missing interpreter reports `runtime-missing`, and the core is unaffected. Go entrypoints build with `CGO_ENABLED=0` from the module's own `go.mod` into `var/cache/modules`. Every run, whatever its outcome, logs one `core.module.run` event with the status, exit code, duration and the first 4 KiB of stdout and 2 KiB of stderr.
- Consequence: modules stay standalone (the same file runs by hand), and shell modules read config without a JSON parser. Run output enters the append-only log, where only secret-shaped payload keys are redacted, so a module must never print a secret. Long-running `worker` entrypoints are not supervised by the core yet: the first module that needs a daemon asks for it with a `core-change` issue.

## 18. No approval gate in the core yet
- Context: the earlier prompt pack (decision 1) wanted command-running routes to fail closed until an approvals module exists; `PROMPTS/CORE.md` asks for no such gate.
- Decision: running an entrypoint of a module the operator enabled needs only a valid token. Approvals, policies and capabilities stay modules from the porting queue; the first of them proposes the smallest core hook (a pre-run check) in a `core-change` issue.
- Consequence: until that hook lands, every token holder may run every running module; tokens therefore stay local (`secrets/`, mode 0600) and the API stays on `127.0.0.1`.

## 19. Module data and module events
- Context: a one-shot run (decision 17) had no place for module data, so state would land in the tracked module directory, and no way to log its own actions, though `PROMPTS/PORT.md` asks for an event for every action.
- Decision: every run gets `KOMBINAT_DATA`, the module's private directory `var/modules/NAME` (mode 0700, kept across runs), and `KOMBINAT_EVENTS`, a fresh file for this run. After the run the core appends each line as one event if it is a strict JSON object with `action`, `subject`, `summary` and `payload`, its action is inside the `NAME.*` namespace, and it passes the event log's own checks: redaction, at most 100 events per run. The run's actor is the actor of these events. A rejected line is listed with its reason in the run result and in the `core.module.run` payload, which also counts the accepted events; module events precede that run event in the log.
- Consequence: a module keeps its state in files or its own SQLite database under `KOMBINAT_DATA`, never in its source tree. It still cannot read the event log or call the API; that need goes to a `core-change` issue. Run standalone, a module treats an unset `KOMBINAT_EVENTS` as "do not log".

## 20. Module tests in make check
- Context: `PROMPTS/PORT.md` requires module tests to pass, but `make check` ran none, so each porter would have edited the `Makefile` or CI.
- Decision: a module's tests are `modules/NAME/tests/*.sh`, run by `make modules-test` (part of `make check`) with `KOMBINAT_BIN` pointing at the built core; a test makes its own throwaway root. A module with its own `go.mod` also gets `go vet` and `go test` in its directory. Shell sources and tests of every module are shellchecked; CI provides PHP with SQLite.
- Consequence: porting a module never touches the `Makefile` or CI; `modules/hello/tests/hello.sh` is the example.

## 21. Tasks module choices
- Context: porting the tasks row (queue R07) left open how states move, how comments thread, what delete does, and which calls log events.
- Decision: one `tasks` type for tasks, ideas and plans with seven states, and any state may follow any other, as in the source feature. Comments live in their own table, threaded inside one task through `reply_to`, nesting capped by `comments.max_depth` (32). Delete is refused while child tasks or replies exist, and its event carries the removed task and its comments. Reads (`list`, `show`) emit no `tasks.*` event; `core.module.run` already logs them. State is one SQLite file in `KOMBINAT_DATA`; the code mirrors `config.default.toml` for standalone runs, and the module test checks that both agree. `owner` and comment `author` are labels the caller sets; the core does not pass the caller's identity to modules yet.
- Consequence: a future worker or approvals module guards the transitions it cares about itself; the log alone can rebuild a deleted task; verified ownership needs the core to pass the actor (a `core-change` proposal).

## 22. Notifications module choices
- Context: porting the notifications row (queue R12) left open its interface, the levels, the order of logging and sound, the sound sources, and how a run reaches the desktop under the core's minimal environment (decision 17).
- Decision: one POSIX shell `cli` entrypoint, with `--json` output instead of an `api` entrypoint, because parsing JSON in `sh` would need `jq`; through the core CLI the flag goes after `--`. Five levels: the four of the source feature plus `info`, which only logs. The `notifications.sent` event is written before any audio starts, so a slow player or a timeout never loses the entry. Sound and speech share one audible slot per 120 seconds; mute, rate-limit state and fetched sounds live in `KOMBINAT_DATA`. Default sound sources are `file://` paths of the freedesktop sound theme, so no third-party audio ships and the fetch works offline. Notifier, player and speech commands are operator config split on blanks; message text always travels as separate arguments or on stdin, never through a shell. With `module.find_session` (default on) the module finds the user's own runtime directory and session bus, which the core does not pass.
- Consequence: `find_session` is a workaround until the core passes an allow-list of desktop variables (`DISPLAY`, `WAYLAND_DISPLAY`, `DBUS_SESSION_BUS_ADDRESS`, `XDG_RUNTIME_DIR`), a `core-change` proposal; other modules cannot notify the human yet (no module-to-module path), another proposal. Long speech is capped by `module.speech.max_bytes` to stay inside the run timeout.

## 23. Memory 5 module choices
- Context: porting the memory row (queue R13) left open the language, where the index lives, what may be indexed, how optional vectors work, and how results reach an agent without becoming instructions.
- Decision: PHP 8 with SQLite FTS5 (pdo_sqlite), as in the source feature; one database in `KOMBINAT_DATA` where memories and journal entries are source tables and every index table is derived, so `index --rebuild` never loses user data. Files come from `index.files`, absolute or relative to `index.base`, never to the working directory. Hard exclusions: any path through `secrets` (symlinks too), hidden paths, secret-shaped file names, key and database files. Redaction runs before anything is stored, indexed or embedded, and again over old entries when a pattern is added. Vectors are optional: an embedding command run without a shell or a loopback-only URL without redirects, fused with full-text ranking (RRF, k = 60); without them full text still answers. Results are framed as quoted data under a module-made header naming the source. Index runs are incremental, locked and stop within a 20-second budget. Reads emit no event; state changes and queries emit `memory5.*` events with counts and ids only. The search heuristics of the source feature (letter folding, prefix matching of long words, a 0.45 cosine floor for vector-only hits, 1200-byte chunks split at headings) are config keys. The module parses its own `config.default.toml` with a small TOML subset for standalone runs, and its test checks it agrees with the core.
- Consequence: indexing runs only when someone calls `index` until the core can schedule runs; the event log cannot be indexed until modules can read it. `core.module.run` copies up to 4 KiB of stdout into the append-only log, so redacted search results land there; a per-module opt-out is a `core-change` proposal.

## 24. Locales module choices
- Context: porting the locales row (queue R02) left open where packs live, how a module may read other modules' packs, what the check adds to the core's own pack validation, and how machine drafts stay out of the tree. The source feature keyed texts by their English wording; the v2 manifest contract keys them `module.NAME.KEY`.
- Decision: PHP without extensions, one engine behind a `cli` and an `api` entrypoint. Packs stay in each module's `locales/` directory and are read as data files through the operator's `packs.dir` (default: the directory next to this module); no module code is imported or run. Lookup falls back from a region to its language, then to `lookup.fallback`, then to the key itself; variables are filled in one pass. `check` repeats the key rules and adds placeholders, empty texts and packs a manifest does not list. `draft` runs a configured translator without a shell, off by default because common translators are online services, and writes only under `KOMBINAT_DATA`; a text whose placeholders changed is dropped.
- Consequence: a human copies a reviewed draft into the module in an ordinary PR. Modules cannot call the lookup yet (issue 19), so interfaces use the API; until then a module reads its own pack. The machine-draft command is the operator's choice, and the timeout kills the translator process but not processes it started itself; the core's run timeout covers those.

## 25. Web interface choices
- Context: porting the web interface row (queue R05) needs static files, a browser session and pages from modules, none of which the core serves; decision 15 expected a `core-change` issue for browser sessions, and the core runs no `ui` entrypoint (decision 17).
- Decision: no core change. `interfaces-web` is its own Go process (standard library only) on its own loopback port and an ordinary client of the core API, run as a user service until the core supervises daemons. A one-time link from the CLI, so only the user who can run the CLI, starts a session. The session is a header value kept in `localStorage`, not a cookie: cookies on 127.0.0.1 reach every local port, and without an ambient credential there is no request to forge, so no CSRF token exists. The proxy forwards a closed list of routes and adds the core token itself. A module brings a page as `ui/page.js`, an ES module served only while that module runs; it is operator-trusted code with the panel's rights, limited to its own module by convention. The look is the shared `szmelc.css` core with the `panel` flavor. Places without a module behind them (inbox, agents, machine) are not drawn empty.
- Consequence: the interface works with the core as it is, and a later core session would replace only its login. Each page action is one module run, hence one log entry. The inbox, agents and machine places come as pages of their own rows (R08, R10, R31), which stay in the queue; page files and packs are read as data, like decision 24.

## 26. Approvals module choices
- Context: porting the approvals row (queue R08) left open what a stamp binds to, how long it lasts, how work waits for it without a pre-run hook, and who may stamp while the core passes no actor to modules (issue 17) and modules cannot call each other (issue 19).
- Decision: a request is frozen and carries a SHA-256 digest of tier, subject, title and detail; a claim must repeat it, so the stamped text is the claimed text, and must name the tier the work really needs, so work asked for as `read` never runs as `exec`. One approval is claimed once, within `stamp.valid_minutes`. `gate.tiers` names the tiers that wait (default: write and exec); the others get a stamp by `policy`. Requests and stamps are append-only by database trigger. Invisible and bidirectional characters are refused in what a human stamps. `requester` and `by` are unverified labels, and a named requester cannot approve its own request; the verified actor is the core event's actor. The job queue and the linked task states of the source feature belong to the worker row (R09). A rejection needs a reason, as the row asks.
- Consequence: the gate is a protocol that callers keep, not a lock: every token holder can stamp until issue 17 lands, and no core call waits for a stamp until a pre-run hook exists (decision 18). The worker claims before it starts and needs issue 19 for that. Notifying the human about a waiting request waits for the same issue.

## 27. Terminal interface choices
- Context: porting the terminal interface row (queue R06) needs a full-screen program, which a module run cannot be (no terminal, a time limit, decision 17); the owner's rules ask for bubbletea, lipgloss, bubbles and glamour, which the core must not take (decision 6).
- Decision: like decision 25, the interface is its own process and an ordinary API client, with its own optional token (`secrets/token-tui`, actor `tui`). The Charm libraries live in the module's `go.mod`; everything that needs no screen sits in a standard-library package, so the cli entrypoint builds without downloading them. One command list generates help and completions. Inbox and Work are views over the approvals and tasks modules through the run route; they name those modules but import nothing and say so when they do not run. Stamps need the open request and carry its digest. Outside text loses all control and bidirectional characters. A `snapshot` command prints a frame without a terminal, for tests and agents. Shell shortcuts and the greeting are printed, never installed.
- Consequence: the binary is built and linked by hand until the packaging change (decision 6) or a services module. The agents and machine places come with their rows (R10, R31). Live streaming (R11) stays a pulse until issue 18.

## 28. Workshop module choices
- Context: the human asked for a plugins repository and a module named `workshop` that manages plugins from it, lets people write their own and contribute them as pull requests that nothing here merges. Queue row R20 (KUR market) covered the market and waited for R03; R29 held the name; a module keeps its data in `KOMBINAT_DATA` (decision 19), while an installed plugin has to sit in the modules directory.
- Decision: one module, `workshop`, takes R20 plus creating and editing plugins from R03; R29 becomes `skill-workshop`. Plugins live in `Szmelc-INC/Kombinat-Plugins`, one directory per plugin and no index file, so a new plugin only adds files. The modules shipped here stay here and are canonical here; the plugins repository carries copies, and a change to one goes there as its own contribution. The workshop writes to the modules directory, the one deliberate departure from decision 19: only whole directories, by one rename, only ones it recorded itself in `installed.json`; the old copy goes to the trash; a `.gitignore` inside keeps it out of the checkout. Git works on a bare clone without hooks, filters or checkouts; the built core validates plugins on a throwaway root, so the format has one definition; no plugin code runs. Plugins are installed off and enabled by a human. `contribute` pushes a branch and opens a pull request; merging is a rule of the plugins repository (its own workflow: only whole new plugins by the two maintainers, by account id, with a green check; everything else waits for a human), never code in this module.
- Consequence: an installed plugin needs a server restart to appear (decision 14), and the core remembers enabled states by name after a removal; a rescan without a restart is a `core-change` proposal. Copies of the shipped modules can lag in the plugins repository; the workshop shows them as `bundled` and never touches them.
