# Worker — assertions
> Deterministic invariants that gate every state-changing action (`AGENTS.md`, The one law).

- Precondition: `enqueue` is rejected with exit 3 for an agent that is not in `agents`, exit 2 for an empty, non-UTF-8 or too long prompt, exit 4 when the task already has an active job or `queue.max_active` jobs are active, and exit 5 for a gated tier without a module bus.
- Precondition: a job whose tier is in `gate.tiers` starts only after the worker claimed its approval (`approvals claim` with the job's tier and digest, exit 0); any other answer fails the job without starting it.
- Invariant: a job is claimed once. Claims happen under one exclusive lock over every worker process, and the running jobs of all of them together never pass `limits.max_parallel`, `limits.per_agent` or `limits.per_adapter`.
- Invariant: a worker never changes a running job of another worker whose heartbeat is younger than `run.alive_seconds`; a job of a silent worker fails as abandoned; check: `kombinat log --action worker.failed` shows `abandoned: true`.
- Invariant: an adapter runs without a shell, with the prompt on stdin, in an empty directory under `KOMBINAT_DATA/work/`, in its own process group, with only `PATH`, `HOME`, `LANG`, `LC_ALL`, `TZ`, `TMPDIR`, `KOMBINAT_JOB`, `KOMBINAT_WORKDIR` and its `pass_env`; a timeout or a cancel kills the whole group.
- Invariant: an answer is redacted, capped at `run.output_max_bytes` and stored 0600; it is never run, and no event carries it, only its length and SHA-256, and `log_stdout: false` keeps the printed answer out of `core.module.run`; check: `kombinat log --action worker.done` payloads hold `output_sha256`, not the text.
- Invariant: every state change of a job emits one `worker.*` event with subject `job/ID`: `enqueued`, `queued` (stamped), `started`, `done`, `failed`, `cancelled`.
- Fallback: a task the tasks module cannot move, or an event the core refuses, adds a note to the job (`show`) and the worker's log; the job itself goes on.
