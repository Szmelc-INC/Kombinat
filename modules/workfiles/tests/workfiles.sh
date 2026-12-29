#!/usr/bin/env bash
# Work files tests: marking, refusals, dry run, sweeping and the log, standalone and through the core.
# Run by `make modules-test` with KOMBINAT_BIN set to the built core.
set -euo pipefail
here=$(cd "$(dirname "$0")/.." && pwd)
bin=${KOMBINAT_BIN:?KOMBINAT_BIN must point at the built kombinat binary}
base=$(mktemp -d)
trap 'rm -rf "$base"' EXIT
export NO_COLOR=1 HOME=$base/home
mkdir -p "$HOME"
fail() { printf '✗ workfiles: %s\n' "$*" >&2; exit 1; }
expect() {
  local want=$1 rc=0
  shift
  out=$("$@" 2>"$base/.stderr") || rc=$?
  err=$(cat "$base/.stderr")
  [[ $rc == "$want" ]] || fail "$* exited $rc, want $want; stdout: $out; stderr: $err"
}
old() { touch -d '10 days ago' "$@"; }

(cd "$here" && CGO_ENABLED=0 go build -o "$base/wf" ./src/cli)
data=$base/data/wf
w=$base/work/area
mkdir -p "$data" "$w"
wf() { KOMBINAT_DATA=$data "$base/wf" "$@"; }

# ---- usage and config ------------------------------------------------------------------
expect 0 "$base/wf" help
expect 5 "$base/wf" list
expect 5 env KOMBINAT_CONFIG='{"sweep": {"days": 0}}' KOMBINAT_DATA="$data" "$base/wf" list
expect 5 env KOMBINAT_CONFIG='{"scan": {"marker": "plain"}}' KOMBINAT_DATA="$data" "$base/wf" list
expect 5 env KOMBINAT_CONFIG='{"protect": {"paths": ["relative/path"]}}' KOMBINAT_DATA="$data" "$base/wf" list
expect 5 env KOMBINAT_CONFIG='{"protect": {"patterns": ["a/b"]}}' KOMBINAT_DATA="$data" "$base/wf" list
expect 2 wf sweep --now
expect 2 wf mark
expect 2 wf mark "$w" --days 0
expect 0 wf list
[[ $out == "no directory holds work files" ]] || fail "empty list: $out"

# ---- refusals ----------------------------------------------------------------------------
mkdir -p "$base/repo/sub" "$base/work/secrets/x" "$base/real"
touch "$base/repo/.git"
expect 4 wf mark "$base/repo/sub"
[[ $err == *"inside the git repository $base/repo"* ]] || fail "repo: $err"
expect 4 wf mark "$base/work/secrets/x"
[[ $err == *"named secrets"* ]] || fail "secrets: $err"
expect 4 wf mark /tmp
[[ $err == *"too close"* ]] || fail "shallow: $err"
ln -s "$base/real" "$base/work/link"
expect 4 wf mark "$base/work/link"
[[ $err == *"symbolic link"* ]] || fail "link: $err"
expect 4 wf mark "$base/work/link/."
expect 4 env HOME="$base/work/area/h" KOMBINAT_DATA="$data" "$base/wf" mark "$base/work/area"
[[ $err == *"home directory"* ]] || fail "home: $err"
expect 4 env KOMBINAT_CONFIG="{\"protect\": {\"paths\": [\"${base^^}/WORK\"]}}" KOMBINAT_DATA="$data" "$base/wf" mark "$w"
[[ $err == *"protected path"* ]] || fail "protected, case ignored: $err"
expect 4 wf mark "$base/nope"
[[ ! -e $w/.kombinat-workfiles ]] || fail "a refused mark left a marker"

# ---- a marked directory ------------------------------------------------------------------
expect 0 wf mark "$w"
[[ -f $w/.kombinat-workfiles ]] || fail "no marker"
expect 0 wf --json list
[[ $(jq -c '[.dirs[] | [.dir == $w, .registered, .days, .files]]' --arg w "$w" <<<"$out") == '[[true,true,7,0]]' ]] || fail "list: $out"
printf 'x%.0s' {1..100} >"$w/shot.png"
echo new >"$w/fresh.png"
mkdir -p "$w/dbg/d1" "$w/keep" "$w/nested/.git" "$w/secrets" "$w/empty-new"
head -c 5000 /dev/zero >"$w/dbg/d1/kroki.pkl"
echo s >"$w/scene.blend"; echo s >"$w/scene.blend1"; echo s >"$w/model.BLEND"
echo k >"$w/keep/notes.txt"
echo r >"$w/nested/old.png"; echo t >"$w/secrets/token"
echo target >"$base/real/outside.png"
ln -s "$base/real/outside.png" "$w/to-outside.png"
ln -s "$base/real" "$w/dir-link"
old "$w/shot.png" "$w/dbg/d1/kroki.pkl" "$w/dbg/d1" "$w/dbg" "$w/scene.blend" "$w/scene.blend1" "$w/model.BLEND" "$w/nested/old.png" "$w/secrets/token" "$base/real/outside.png" "$w/keep/notes.txt"
touch -h -d '10 days ago' "$w/to-outside.png" "$w/dir-link"
cfg='{"protect": {"paths": ["'$w'/keep"], "patterns": ["*.txt"]}}'
wfc() { KOMBINAT_CONFIG=$cfg KOMBINAT_DATA=$data "$base/wf" "$@"; }

expect 0 wfc sweep --dry-run
[[ $out == *"would remove 2 files"* ]] || fail "dry run count: $out"
[[ $out == *"$w/dbg/d1/kroki.pkl"* && $out == *"$w/shot.png"* ]] || fail "dry run lists: $out"
[[ -f $w/shot.png && -f $w/dbg/d1/kroki.pkl ]] || fail "a dry run deleted"
expect 0 env KOMBINAT_CONFIG='{"sweep": {"dry_run": true}}' KOMBINAT_DATA="$data" "$base/wf" sweep
[[ -f $w/shot.png ]] || fail "sweep.dry_run deleted"

expect 0 wfc --json sweep
[[ $(jq -c '[.files, .bytes, .dirs[0].kept, .dirs[0].dirs_removed, .dry_run]' <<<"$out") == '[2,5100,1,2,false]' ]] || fail "sweep: $out"
for f in shot.png dbg; do [[ ! -e $w/$f ]] || fail "$f was not removed"; done
for f in fresh.png scene.blend scene.blend1 model.BLEND keep/notes.txt nested/old.png secrets/token to-outside.png dir-link empty-new .kombinat-workfiles; do
  [[ -e $w/$f || -L $w/$f ]] || fail "$f must stay"
done
[[ -f $base/real/outside.png ]] || fail "a link's target was deleted"
expect 0 wf --json log
[[ $(jq -c '[.[] | select((.summary or .dry_run) | not) | .path] | sort' <<<"$out") == "$(jq -cn --arg w "$w" '[$w + "/dbg/d1/kroki.pkl", $w + "/shot.png"]')" ]] || fail "log: $out"
[[ $(jq -c '[.[] | select(.summary) | .dry_run]' <<<"$out") == '[true,true,false]' ]] || fail "log summaries: $out"
expect 0 wf log --last 1
[[ $(jq -r .files <<<"$out") == 2 ]] || fail "log --last: $out"

# a marker's own days win
mkdir -p "$base/work/long"
expect 0 wf mark "$base/work/long" --days 30
echo a >"$base/work/long/a.png"; old "$base/work/long/a.png"
expect 0 wf sweep
[[ -f $base/work/long/a.png ]] || fail "days=30 must keep a file 10 days old"
grep -q '^days=30$' "$base/work/long/.kombinat-workfiles" || fail "marker days"

# ---- markers found under the roots ---------------------------------------------------------
mkdir -p "$base/scan/a/b/tmp" "$base/scan/repo/x" "$base/scan/prot/y" "$base/scan/deep/1/2/3"
touch "$base/scan/a/b/tmp/.kombinat-workfiles" "$base/scan/repo/x/.kombinat-workfiles" "$base/scan/prot/y/.kombinat-workfiles" "$base/scan/deep/1/2/3/.kombinat-workfiles"
mkdir "$base/scan/repo/.git"
echo o >"$base/scan/a/b/tmp/o.jpg"; echo o >"$base/scan/repo/x/o.jpg"; echo o >"$base/scan/prot/y/o.jpg"; echo o >"$base/scan/a/b/top.jpg"
old "$base/scan/a/b/tmp/o.jpg" "$base/scan/repo/x/o.jpg" "$base/scan/prot/y/o.jpg" "$base/scan/a/b/top.jpg"
scfg='{"scan": {"roots": ["'$base'/scan"], "max_depth": 3}, "protect": {"paths": ["'$base'/scan/prot"]}}'
expect 0 env KOMBINAT_CONFIG="$scfg" KOMBINAT_DATA="$data" "$base/wf" --json sweep
[[ $(jq -c --arg b "$base" '[.dirs[] | select(.found) | .dir | ltrimstr($b)]' <<<"$out") == '["/scan/a/b/tmp"]' ]] || fail "scan found: $out"
[[ ! -e $base/scan/a/b/tmp/o.jpg ]] || fail "found marker not swept"
for f in repo/x/o.jpg prot/y/o.jpg a/b/top.jpg; do [[ -f $base/scan/$f ]] || fail "$f must stay"; done

# a remembered directory whose marker is gone is forgotten, its files stay
rm "$base/work/long/.kombinat-workfiles"
expect 0 wf --json sweep
[[ $(jq -c --arg b "$base" '[.forgotten[] | ltrimstr($b)]' <<<"$out") == '["/work/long"]' ]] || fail "forgotten: $out"
[[ -f $base/work/long/a.png ]] || fail "forgetting deleted files"
expect 0 wf unmark "$w"
[[ ! -e $w/.kombinat-workfiles && -f $w/fresh.png ]] || fail "unmark"
expect 3 wf unmark "$w"

# ---- through the core ----------------------------------------------------------------------
root=$base/root
mkdir -p "$root/modules" "$root/config"
cp -R "$here" "$root/modules/workfiles"
export KOMBINAT_ROOT=$root
core_cfg=$("$bin" --json config show workfiles)
for k in sweep scan protect log; do
  diff <(jq -S ".$k" <<<"$core_cfg") <("$base/wf" config | jq -S ".$k") >/dev/null || fail "config.default.toml and the Go defaults disagree on $k"
done
"$bin" module check >/dev/null 2>&1 || fail "module check: $("$bin" module check 2>&1)"
"$bin" module enable workfiles >/dev/null 2>&1
expect 4 "$bin" module run workfiles -- mark "$root/modules"
[[ $err == *"Kombinat root"* ]] || fail "root: $err"
mkdir -p "$base/work/core"
expect 0 "$bin" module run workfiles -- mark "$base/work/core"
echo z >"$base/work/core/z.png"; old "$base/work/core/z.png"
expect 0 "$bin" module run workfiles -- sweep
[[ ! -e $base/work/core/z.png ]] || fail "core sweep"
"$bin" --json log --action workfiles --tail 10 | jq -e '[.[].action] == ["workfiles.refused", "workfiles.marked", "workfiles.swept"] and .[-1].payload.files == 1' >/dev/null ||
  fail "events: $("$bin" --json log --action workfiles --tail 10)"
echo "✓ workfiles"
