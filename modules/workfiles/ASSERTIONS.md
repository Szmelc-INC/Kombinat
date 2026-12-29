# Work files — assertions
> Deterministic invariants that gate every state-changing action (`AGENTS.md`, The one law). An action that fails an assertion is rejected, logged as an event, and the core stays up.

- Precondition: `mark DIR` is rejected (exit 4, event `workfiles.refused`) unless DIR is an existing directory, a clean absolute path at least three levels below `/`, reached through no symbolic link, outside every git repository, outside `protect.paths`, not inside a directory named `.git` or `secrets`, not the home directory or above it, and neither inside nor above the Kombinat root.
- Precondition: a sweep deletes below a directory only when it passes the same checks and its marker is a plain file; a directory that fails them is listed as refused and nothing below it is touched.
- Invariant: a sweep deletes only regular files older than the directory's days and empty directories it emptied or that are that old; never a symbolic link or anything behind one, never the marker, never a file matching `*.blend`, `*.blend[0-9]*` or `protect.patterns`, never inside a nested repository, a protected path or a directory named `.git` or `secrets`; check: `kombinat module run workfiles -- sweep --dry-run`.
- Invariant: with `--dry-run` or `sweep.dry_run` a sweep deletes nothing.
- Invariant: every file a sweep removed is one line of `KOMBINAT_DATA/removed.log`; check: `kombinat module run workfiles -- log`.
- Fallback: a file that cannot be removed is logged with its error and counted as failed; the sweep goes on with the rest. A second sweep while one runs exits 4.
