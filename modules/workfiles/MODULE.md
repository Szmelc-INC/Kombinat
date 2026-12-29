# Work files
> Deletes, after a number of days, the screenshots, previews and debug dumps agents saved in directories they marked as work files. Version 0.1.0; entrypoints: cli (and a schedule).

## How it works
- An agent that saves something only it needs (a screenshot, a render to look at, a pickle of a debug step, a log) saves it in a work directory: any directory with the marker file `.kombinat-workfiles` (`scan.marker`) in it. It makes the marker itself, or with `mark DIR`, which also remembers the directory.
- `sweep` finds the marked directories: the remembered ones and markers found under `scan.roots` (at most `scan.max_depth` deep). Below each one it deletes regular files whose modification time is older than the marker's `days=N`, else `sweep.days` (7), and then empty directories that this sweep emptied or that are that old. The marker stays.
- Nothing is deleted for its extension or age alone, and nothing outside a marked directory. A marked directory is refused whole when it is not a clean absolute path, sits fewer than three levels below `/`, is or is reached through a symbolic link, lies inside a git repository, inside `protect.paths`, inside a directory named `.git` or `secrets`, holds the home directory, or is inside or above the Kombinat root. Inside one, symbolic links are neither followed nor deleted, a nested repository, a protected path and directories named `.git` or `secrets` are left whole, and files matching `*.blend`, `*.blend[0-9]*` or `protect.patterns` are kept.
- Every file removed (or, in a dry run, due) is one JSON line in `KOMBINAT_DATA/removed.log`, followed by a summary line per sweep; `log` prints the end of it. A sweep that removed something, or a dry run with something due, emits `workfiles.swept` with the counts, never the paths.
- With the `schedule` grant the core runs `sweep` when it starts serving and then every 6 hours. `sweep.dry_run = true` turns every sweep into a list.
- Events: `workfiles.marked`, `workfiles.unmarked`, `workfiles.refused` (a `mark` that was refused), `workfiles.swept`.

## Configuration
- `enabled` (bool, default `false`) — the core runs the module and its schedule only while enabled.
- `sweep.days` (int 1-3650, default `7`) — the age after which a file below a marker is deleted; a marker's line `days=N` wins.
- `sweep.dry_run` (bool, default `false`) — every sweep only lists what is due.
- `scan.roots` (array of absolute paths, default `[]`) — where markers are searched for, besides the remembered directories.
- `scan.max_depth` (int 1-20, default `6`) — how deep below a root.
- `scan.marker` (string, default `.kombinat-workfiles`) — the marker's file name.
- `protect.paths` (array of absolute paths, default `[]`) — never marked, entered or swept; case is ignored.
- `protect.patterns` (array of file name patterns, default `[]`) — kept on top of `*.blend` and `*.blend[0-9]*`.
- `log.keep_lines` (int 100-1000000, default `20000`) — lines kept in the removal log.

## Setup
- Grant `workfiles:schedule` in `config/core.toml` `modules.grants` (shipped) or in `config/core.local.toml`, which must repeat the whole list; restart the server.
- Put the directories agents work in into `scan.roots` and the human's own places into `protect.paths` in `config/workfiles.local.toml`.
- `kombinat module enable workfiles`, then `kombinat module run workfiles -- sweep --dry-run` shows what the first real sweep would delete.
- Tell the agents. The worker's `prompt.rules` adds a text to the prompt of every job of a write or exec agent; for example: "Save screenshots, previews, debug dumps and other files only you need in a directory named _work next to your work, with an empty file .kombinat-workfiles in it. Files there are deleted after 7 days; never put anything a human needs there."

## Agent setup
An agent may create the marker file in a directory it made for its own work files, or run `kombinat module run workfiles -- mark DIR [--days N]`, and look with `list`, `sweep --dry-run` and `log`. It never marks a directory that holds anything a human made or needs, never marks a parent of other people's files, and never moves files into a marked directory to get rid of them. `ASSERTIONS.md` lists what a sweep refuses.
