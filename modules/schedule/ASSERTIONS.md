# Schedule — assertions
> Deterministic invariants that gate every state-changing action (`AGENTS.md`, The one law).

- Precondition: `plan`, `replan`, `send`, `edit`, `hold`, `resume`, `cancel` and `--now` are refused with exit 7, before anything is read or written, unless `KOMBINAT_ACTOR` is empty (a run by hand) or in `gates.human_actors`; `tick` also runs for `gates.tick_actors`. A bus call acts as `module:NAME` and is never the human.
- Precondition: an automatic send happens only in mode `auto`, for a planned slot whose time has come, inside the hours, with fewer than `pace.max_in_flight` sent jobs queued or running, fewer than `pace.max_waiting_stamp` waiting for a stamp, fewer than `pace.per_hour` sends in the last hour and the last send at least `pace.min_gap_minutes` ago; at most one per tick. In mode `plan` only the human's `send` sends; in mode `off` nothing is planned or sent.
- Precondition: a send reads the proposal again and goes out only while it is still approved with the approval the slot was planned for; otherwise the slot is held with the reason.
- Invariant: one slot per approval, ever: a cancelled slot is not planned again until the proposal is approved anew. A pinned slot never moves on `replan` or `resume`.
- Invariant: a new slot lies inside the hours, at least the gap (the larger of `pace.min_gap_minutes` and 60 / `pace.per_hour` minutes) from every planned slot and every send of the last day, on a local day with fewer than `pace.per_day` slots.
- Invariant: a slot is claimed (`sending`, with a claim token) under an exclusive `flock` before the worker is called, and only the holder of that claim records the outcome, so no two processes send one slot; a claim older than 10 minutes is held for the human.
- Invariant: the work order frames every proposal field and the human's note as data between markers that do not occur inside them; no event and no core run record carries it (`log_stdout` is false).
- Invariant: the state (`schedule.json`) changes only under an exclusive `flock` and is replaced by a rename, mode 0600; every change appends a history step to the slot and emits one `schedule.*` event.
- Fallback: a proposals or worker call that fails stops a planning pass with the error, holds a slot whose send failed with the reason, and leaves a sent slot as it was for the next sync.
