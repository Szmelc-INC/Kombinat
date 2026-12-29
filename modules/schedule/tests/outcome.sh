#!/usr/bin/env bash
# A proposal follows its work: taken when a slot is sent, done when it ended
# well, back to new when it did not; with and without a module that judges the
# job, through the dispatcher, with the human changing the proposal meanwhile,
# with a module missing for a while, and with slots from before this existed.
# Run by `make modules-test` with KOMBINAT_BIN set to the built core.
set -euo pipefail
here=$(cd "$(dirname "$0")/.." && pwd)
mods=$(cd "$here/.." && pwd)
bin=${KOMBINAT_BIN:?KOMBINAT_BIN must point at the built kombinat binary}
root=$(mktemp -d)
trap 'rm -rf "$root"' EXIT
export KOMBINAT_ROOT=$root NO_COLOR=1 TZ=UTC
unset KOMBINAT_DATA KOMBINAT_EVENTS KOMBINAT_CONFIG KOMBINAT_BUS KOMBINAT_ACTOR
fail() {
  printf '✗ outcome: %s\n' "$*" >&2
  exit 1
}
expect() {
  local want=$1 rc=0
  shift
  out=$("$@" 2>"$root/.stderr") || rc=$?
  err=$(cat "$root/.stderr")
  [[ $rc == "$want" ]] || fail "$* exited $rc, want $want; stdout: $out; stderr: $err"
}
pr() { "$bin" module run proposals -- "$@"; }
run() { "$bin" module run schedule -- "$@"; }
wk() { "$bin" module run worker -- "$@"; }
is() { # ID WANT: status, state of the work, who checked it
  local got
  got=$(pr --json show "$1" | jq -r '"\(.status):\(.work.state // "-"):\(.work.checked_by // "-")"')
  [[ $got == "$2" ]] || fail "proposal $1 is $got, want $2 ($(run --json list --status all | jq -c 'map({id, proposal, status, link, waits})'))"
}
plan() { # ID: approve it, plan it, print its slot
  pr approve "$1" >/dev/null
  run --json plan | jq -r '.planned[0]'
}

mkdir -p "$root/modules" "$root/config"
cp -R "$mods"/{fleet,worker,proposals,schedule,dispatcher} "$root/modules/"
printf '[modules]\ngrants = ["worker:*", "fleet:*", "proposals:*", "schedule:*", "dispatcher:*"]\n' >"$root/config/core.toml"
cat >"$root/config/fleet.toml" <<'TOML'
[[agents]]
name = "good"
command = ["cat"]
tier = "read"
shares_prompts = false

[[agents]]
name = "bad"
command = ["false"]
tier = "read"
shares_prompts = false
TOML
config() { # AGENT [LINES of [modules]]
  printf '[hours]\nfrom = "00:00"\nto = "00:00"\n[pace]\nmin_gap_minutes = 0\nper_hour = 12\n[send]\nagent = "%s"\n[modules]\n%s\n' "$1" "${2:-}" >"$root/config/schedule.toml"
}
config good
for m in fleet worker proposals schedule dispatcher; do "$bin" module enable "$m" >/dev/null 2>&1 || fail "enable $m"; done
for i in 1 2 3 4 5 6; do pr add "Idea number $i, $RANDOM$RANDOM" --category build --hint write >/dev/null; done

# sent by hand: taken; the job ended without an error: done, but said to be unchecked
slot=$(plan 1)
is 1 approved:-:-
expect 0 run --json send "$slot"
[[ $(jq -r '"\(.status):\(.link)"' <<<"$out") == sent:taken ]] || fail "send: $out"
is 1 taken:taken:-
[[ $(pr --json list --status approved | jq length) == 0 ]] || fail "a taken proposal still reads as approved"
expect 4 pr edit 1 --impact 5
expect 7 pr mark 1 "done" --slot "$slot" --approval x
expect 0 wk run --once
expect 0 run --json sync
is 1 "done:done:-"
expect 0 pr show 1
[[ $out == *"done, not checked"*"module:schedule: The job ended without an error"*"nobody checked"* ]] || fail "an unchecked end: $out"
expect 0 run --json sync
[[ $(pr --json show 1 | jq '.comments | length') == 1 ]] || fail "told twice"

# failed: back to the human, whose new approval gives a new slot that ends well
config bad
slot=$(plan 2)
expect 0 run send "$slot"
expect 0 wk run --once
expect 0 run sync
is 2 new:back:-
[[ $(pr --json show 2 | jq -r '.comments[0].text') == "Not finished (slot $slot, job 2): job failed"* ]] || fail "failure comment: $(pr --json show 2)"
config good
sleep 1 # an approval is known by its second, and a human never gives two in one
again=$(plan 2)
[[ $again != "$slot" && $again != null ]] || fail "no new slot after a failure: $again"
expect 0 run send "$again"
is 2 taken:taken:-
# the proposals module is away while the job ends: a later sync tells it
expect 0 wk run --once
"$bin" module disable proposals >/dev/null 2>&1
expect 0 run --json sync
[[ $(jq '.errors | length' <<<"$out") == 1 && $(run --json show "$again" | jq -r '"\(.status):\(.link)"') == "done:taken" ]] || fail "without the proposals module: $out"
"$bin" module enable proposals >/dev/null 2>&1
expect 0 run --json sync
is 2 "done:done:-"

# cancelled at the worker: back; reopened by the human while it runs: left alone
slot=$(plan 3)
expect 0 run send "$slot"
expect 0 wk cancel "$(run --json show "$slot" | jq -r .job)"
expect 0 run sync
is 3 new:back:-
slot=$(plan 4)
expect 0 run send "$slot"
pr reopen 4 >/dev/null
expect 0 wk run --once
expect 0 run sync
is 4 new:taken:-
[[ $(run --json show "$slot" | jq -r '"\(.status):\(.link)"') == "done:lost" ]] || fail "a proposal changed meanwhile"

# slots from before: one on its way joins in, a finished one is left alone
slot=$(plan 5)
expect 0 run send "$slot"
state=$root/var/modules
jq 'del(.slots[] | .link, .work_job)' "$state/schedule/schedule.json" >"$root/s" && cat "$root/s" >"$state/schedule/schedule.json"
jq '(.proposals[] | select(.id == 5 or .id == 1)) |= (del(.work) | .status = "approved")' "$state/proposals/proposals.json" >"$root/s" && cat "$root/s" >"$state/proposals/proposals.json"
expect 0 run sync
is 5 taken:taken:-
is 1 approved:-:-
expect 0 wk run --once
expect 0 run sync
is 5 "done:done:-"

# a module that judges jobs, reached with the worker's job behind the dispatcher
ev=$root/modules/evals
mkdir -p "$ev/src" "$ev/locales"
sed "s/^name: .*/name: evals/" "$here/SKILL.md" >"$ev/SKILL.md"
cp "$here/ASSERTIONS.md" "$ev/"
printf '# Evals\n' >"$ev/MODULE.md"
printf 'enabled = false\n' >"$ev/config.default.toml"
cat >"$ev/module.json" <<'JSON'
{"name": "evals", "display_name": "Evals", "version": "0.1.0", "description": "Canned verdicts.", "depends": [],
 "provides": {"api": [], "events": [], "capabilities": [], "config": ["enabled"]},
 "entrypoints": {"api": false, "cli": true, "ui": false, "worker": false}, "locales": ["en", "pl"]}
JSON
for l in en pl; do printf '{"module.evals.title": "Evals", "module.evals.description": "Canned verdicts."}\n' >"$ev/locales/$l.json"; done
verdict() { # JOB STATE VERDICT
  cat >"$ev/src/cli.sh" <<SH
#!/bin/sh
case \$2 in
  list) printf '%s\n' '{"ok": true, "data": {"evaluations": [{"job": $1, "state": "$2", "verdict": "$3", "by": "judge"}], "total": 1}}' ;;
  show) [ "\$3" = $1 ] && printf '%s\n' '{"ok": true, "data": {"evaluation": {"job": $1, "fixes": ["add the missing\\nchapter"]}}}' ;;
esac
SH
}
config good $'worker = "dispatcher"\nevaluations = "evals"'
slot=$(plan 6)
expect 0 run send "$slot"
job=$(wk --json list | jq 'map(.id) | max')
[[ $(run --json show "$slot" | jq .job) != "$job" ]] || fail "the test needs a dispatch and a job of different numbers"
[[ $(wk --json show "$job" | jq -r .prompt) == *"STATUS: DONE, PARTIAL or BLOCKED"* ]] || fail "no closing line asked for"
expect 0 wk run --once
expect 0 run --json sync
[[ $(jq -r '.errors[0]' <<<"$out") == evaluations:* ]] || fail "a missing judge is named: $out"
is 6 taken:taken:-
verdict "$job" open ""
"$bin" module enable evals >/dev/null 2>&1 || fail "enable evals: $("$bin" module check 2>&1)"
expect 0 run --json sync
[[ $(run --json show "$slot" | jq -r '"\(.status):\(.link):\(.waits):\(.work_job)"') == "done:taken:verdict:$job" ]] || fail "waiting: $(run --json show "$slot")"
is 6 taken:taken:-
verdict "$job" settled partial
expect 0 run --json sync
is 6 new:back:-
[[ $(pr --json show 6 | jq -r .work.note) == "the job ended, but the verdict is partial (by judge): add the missing chapter" ]] || fail "fixes: $(pr --json show 6)"
sleep 1
slot=$(plan 6)
expect 0 run send "$slot"
expect 0 wk run --once
verdict "$(wk --json list | jq 'map(.id) | max')" settled pass
expect 0 run --json sync
is 6 "done:done:judge"
[[ $(pr --json show 6 | jq -r '.comments[-1].text') == *"passed a check by judge"* ]] || fail "the check is named"

log=$("$bin" --json log --action proposals --tail 200)
[[ $(jq '[.[] | select(.action | test("taken|returned|proposals.done"))] | [.[].actor] | unique | join(",")' <<<"$log") == '"module:schedule"' ]] || fail "who reported: $log"
echo "✓ outcome"
