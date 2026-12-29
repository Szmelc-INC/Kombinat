---
name: workfiles
description: Keep an agent's throwaway files (screenshots, previews, renders to look at, debug dumps such as pickles, logs) in a marked work directory that Kombinat empties after 7 days. Use when an agent is about to save a file only it needs, when asked to "clean up screenshots", "work files", "pliki robocze", "zrzuty", or to see what will be deleted.
license: MIT
---

# Work files — agent capability
> One capability: mark a directory as work files, so its old files are deleted on schedule.

1. Make a directory for your own throwaway files next to your work (for example `_work`) and mark it: `kombinat module run workfiles -- mark DIR` or create an empty file `.kombinat-workfiles` in it. Save screenshots, previews and debug dumps only there.
2. `kombinat module run workfiles -- --json list` shows every marked directory and what is due; `sweep --dry-run` lists the files the next sweep deletes; `log --last 50` shows what was deleted.
3. Never mark a directory with a human's files in it, a repository, or a parent of other directories you did not make. A marker inside a git repository, a protected path, a link or above the home directory is refused, and `*.blend` files are never deleted (`ASSERTIONS.md`).
