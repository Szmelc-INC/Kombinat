# Web interface — assertions
> Deterministic invariants that gate every state-changing action (`AGENTS.md`, The one law). An action that fails an assertion is rejected, logged as an event, and the core stays up.

- Precondition: every `/api/`, `/boot`, `/doc/` and `/logout` request is rejected with 401 unless it carries a live session in the `Authorization` header, and with 503 unless the module runs.
- Precondition: a request with a foreign `Host` or `Origin` is rejected with 403, and a state change without JSON with 415; check: `curl -s -o /dev/null -w '%{http_code}' -H 'Host: evil.example' http://127.0.0.1:2140/` prints `403`.
- Precondition: a login code works once and only within `server.login_seconds`.
- Invariant: the server binds 127.0.0.1 only; check: `ss -ltn` shows no other address for `server.port`.
- Invariant: the core token is never in an answer to the browser, and no session or code is stored in plain text; check: `tests/interfaces-web.sh`.
- Invariant: only the listed core routes are forwarded, and only `ui/page.js`, `ui/page.css` and language packs of running modules are served; `MODULE.md` of installed modules goes to sessions as text.
- Invariant: a page reaches another module only through `ctx.call`, which runs that module's `cli` over the same proxied route as the run form, so the panel's actor and that module's gates apply and nothing new is forwarded.
- Invariant: Home changes nothing; it only runs the `list` and `talks` reads of other modules, and an idle panel adds no run to the log; check: with Home open and no other work, `kombinat log --tail 1` stays the same. The theme `studio` is the exception: it reads `sessions list` every 45 s while the tab is in sight, and its page of one work can cancel a job, after a question, and write to the agent of a step (next line), whose conversation it reads every 2 s while that pane is open and the agent works.
- Invariant: the pane of a step's agent writes only through `tell` of the worker and `tell`, `reject`, `retry`, `note` and `reopen` of workflows, as the panel's actor, so the gates of those modules decide; `reject`, `retry` and `reopen` are never sent by a key; it keeps no reader of conversations of its own; check: `tests/agent.sh`.
- Invariant: only a page that declares `resume` is loaded before it is opened, and its failure or silence leaves the panel working; check: `go test ./src/ui -run TestBootResumes`.
- Invariant: module output and event text reach the page only as text, never as HTML.
- Fallback: on assertion failure — the request is answered with an error and nothing reaches the core; with the core gone the page says so and keeps its last data.
