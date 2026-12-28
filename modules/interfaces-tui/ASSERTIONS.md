# Terminal interface — assertions
> Deterministic invariants that gate every state-changing action (`AGENTS.md`, The one law). An action that fails an assertion is rejected, and the core stays up.

- Precondition: the program exits 1 without drawing while the core or this module does not run; check: `kombinat-tui status`.
- Precondition: a stamp is sent only from an open request, after a prompt, with the digest of the shown text; check: `go test ./src/term -run Stamp`.
- Precondition: a proposal is decided on and a slot is changed only from its open document; approve, delete, send, cancel and a new layout ask first; check: `go test ./src/term -run 'Proposals|Schedule'`.
- Precondition: a pin in the past is not sent; every other rule is the module's, and its refusal is shown.
- Precondition: a palette line that is not a full command, or names an unknown place or language, sends nothing.
- Invariant: state is read and changed only through the core API; the only files read are `var/run/api.json`, the token in `secrets/` and `MODULE.md` of a module; no file is written.
- Invariant: no control, escape, invisible or bidirectional character from outside reaches the terminal; check: `go test ./src/term ./src/base`.
- Invariant: a module that is missing, stopped or refuses shows as such in its view, is not called while it does not run, and leaves the other views alone; check: `go test ./src/term -run Flow`.
- Invariant: the proposals and schedule modules are not called while their views are not on the screen, except by an action or a palette command.
- Invariant: every frame has exactly the terminal's lines and no line is wider than it; check: `go test ./src/term -run Places`.
- Invariant: a `core.module.run` event reloads nothing, so the interface never feeds itself; check: `go test ./src/term -run Events`.
- Invariant: the token never reaches the screen, the log or a command line.
- Fallback: a refused form or comment keeps what the human typed.
- Fallback: on failure the last line names the error and the last data stays on the screen; when the core answers again, everything is reloaded.
