#!/usr/bin/env bash
# Worker tests for one approval over a whole run of another module (DECISIONS.md 87):
# the path that works, and one refusal for every limit of it. It runs the real approvals
# and fleet modules, two stand-ins for modules that queue jobs, and a made-up claude.
# Run by `make modules-test` with KOMBINAT_BIN set to the built core.
set -euo pipefail
mods=$(cd "$(dirname "$0")/../.." && pwd)
bin=${KOMBINAT_BIN:?KOMBINAT_BIN must point at the built kombinat binary}
root=$(mktemp -d)
proj=$(mktemp -d) # a human's projects, outside the Kombinat root
trap 'rm -rf "$root" "$proj"' EXIT
proj=$(cd "$proj" && pwd -P)
GOCACHE=$(go env GOCACHE)
export GOCACHE KOMBINAT_ROOT=$root HOME=$root/home NO_COLOR=1 PATH="$root/fakebin:$PATH"
unset KOMBINAT_DATA KOMBINAT_EVENTS KOMBINAT_CONFIG KOMBINAT_BUS
data=$root/var/modules/worker
fail() {
  printf '✗ worker runs: %s\n' "$*" >&2
  exit 1
}
expect() {
  local want=$1 rc=0
  shift
  out=$("$@" 2>"$root/.stderr") || rc=$?
  err=$(cat "$root/.stderr")
  [[ $rc == "$want" ]] || fail "$* exited $rc, want $want; stdout: $out; stderr: $err"
}
run() { "$bin" module run worker -- "$@"; }
job() { run --json show "$1" | jq -r ".$2"; }
approve() { expect 0 "$bin" module run approvals -- approve "$1"; }
ran() { # ran ID: one turn, after which the job must be done; out is its answer
  expect 0 run run --once
  [[ $(job "$1" state) == "done" ]] || fail "job $1: $(run --json show "$1")"
  expect 0 run output "$1"
}

mkdir -p "$root/modules" "$root/config" "$root/fakebin" "$HOME" "$proj/run" "$proj/elsewhere"
for m in worker approvals fleet; do cp -R "$mods/$m" "$root/modules/$m"; done
# Two stand-ins for modules that queue jobs: each runs another module's cli over the bus,
# so the core says who asks.
for m in workflows other; do
  mkdir -p "$root/modules/$m/src" "$root/modules/$m/locales"
  jq -n --arg m "$m" '{name: $m, display_name: $m, version: "0.1.0", description: "A stand-in for a module that queues jobs.", depends: [],
    provides: {api: [], events: [], capabilities: [], config: ["enabled"]}, entrypoints: {api: false, cli: true, ui: false, worker: false},
    locales: ["en", "pl"], grants: ["modules.call"]}' >"$root/modules/$m/module.json"
  for f in MODULE ASSERTIONS; do echo "# $m" >"$root/modules/$m/$f.md"; done
  printf -- '---\nname: %s\ndescription: A stand-in for a module that queues jobs.\n---\n# %s\n' "$m" "$m" >"$root/modules/$m/SKILL.md"
  for l in en pl; do echo '{}' >"$root/modules/$m/locales/$l.json"; done
  echo 'enabled = true' >"$root/modules/$m/config.default.toml"
  cat >"$root/modules/$m/src/cli.sh" <<'EOF'
#!/bin/sh
to=$1
shift
in=$(cat)
res=$(printf '%s\n' "$@" | jq -Rsc --arg in "$in" '{entrypoint: "cli", args: (split("\n")[:-1]), stdin: $in}' |
  curl -sS --unix-socket "$KOMBINAT_BUS" -H 'Content-Type: application/json' --data-binary @- "http://bus/modules/$to/run")
printf '%s' "$res" | jq -j '.data.stdout // ""'
printf '%s' "$res" | jq -j '.data.stderr // .error // ""' >&2
exit "$(printf '%s' "$res" | jq -r '.data.exit_code // 70')"
EOF
  chmod +x "$root/modules/$m/src/cli.sh"
done
# A stand-in for the projects module, which the worker asks right before it starts a job: while its file
# "end" names an approval, that one is taken back before the answer comes.
sed 's/"api": false/"api": true/; s/"cli": true/"cli": false/' "$root/modules/other/module.json" | jq '.name = "cards" | .display_name = "cards"' >"$root/cards.json"
cp -R "$root/modules/other" "$root/modules/cards"
mv "$root/cards.json" "$root/modules/cards/module.json"
sed -i 's/^name: other$/name: cards/' "$root/modules/cards/SKILL.md"
rm "$root/modules/cards/src/cli.sh"
cat >"$root/modules/cards/src/api.sh" <<'EOF'
#!/bin/sh
cat >/dev/null
if [ -s "$KOMBINAT_DATA/end" ]; then
  jq -nc --arg ap "$(cat "$KOMBINAT_DATA/end")" '{entrypoint: "cli", args: ["runstamp", "end", $ap]}' |
    curl -sS --unix-socket "$KOMBINAT_BUS" -H 'Content-Type: application/json' --data-binary @- http://bus/modules/worker/run >/dev/null
fi
echo '{"ok": true, "op": "rules", "data": {"project": "", "excluded": false, "text": ""}}'
EOF
chmod +x "$root/modules/cards/src/api.sh"
# a made-up claude: answers with where it ran, its flags and what it heard in the conversation so far
cat >"$root/fakebin/claude" <<'EOF'
#!/bin/sh
said=$(cat)
for a in "$@"; do
  case $prev in
    --session-id) saved=$HOME/.claude/projects/here/$a.jsonl; mkdir -p "${saved%/*}"; : >"$saved" ;;
    --resume) saved=$HOME/.claude/projects/here/$a.jsonl; [ -s "$saved" ] || exit 9 ;;
  esac
  prev=$a
done
[ -z "$saved" ] || printf '%s\n' "$said" >>"$saved"
printf '%s|' "$(pwd)" "$@"
[ -z "$saved" ] || printf 'heard: %s' "$(tr '\n' ' ' <"$saved")"
EOF
chmod 755 "$root/fakebin/claude"
cat >"$root/config/fleet.toml" <<'EOF'
[[agents]]
name = "coder"
driver = "claude"
access = "full"
tier = "exec"
model = "sonnet"
models = ["opus"]
efforts = ["high"]
[[agents]]
name = "reader"
driver = "claude"
tier = "read"
[[agents]]
name = "plain"
driver = "echo"
tier = "read"
EOF
printf '[modules]\ngrants = ["worker:*", "fleet:*", "workflows:*", "other:*", "cards:*"]\n' >"$root/config/core.toml"
"$bin" module check >/dev/null 2>&1 || fail "module check: $("$bin" module check 2>&1)"
for m in worker approvals fleet workflows other cards; do "$bin" module enable "$m" >/dev/null 2>&1 || fail "enable $m"; done

said=""
as() { "$bin" module run --stdin "$1" -- "${@:2}" <<<"$said"; } # as MODULE OTHER ARGS...
runs() {                                                       # runs MINUTES: how long one stamp may cover a run
  cat >"$root/config/worker.local.toml" <<EOF
[workdir]
roots = ["$proj"]
actors = ["cli", "web", "tui", "module:workflows"]
[gate]
run_minutes = $1
[tools]
actors = ["cli", "web", "tui", "module:workflows", "module:other"]
[[tools.servers]]
set = "cad"
name = "modeller"
command = ["cat", "--stdio"]
EOF
}
plan() { # plan [FILTER]: what the module says about its run
  jq -c "${1:-.}" <<EOF
{"run": "7", "title": "Garden", "max_jobs": 5, "locale": "pl", "steps": [
  {"id": "draft", "title": "Draft it", "agent": "coder", "model": "opus", "effort": "high", "dir": "$proj/run"},
  {"id": "draw", "title": "Draw it", "agent": "reader", "tools": "cad"},
  {"id": "sum", "title": "Sum it up", "agent": "plain"},
  {"id": "pick", "title": "Whoever fits"},
  {"id": "lost", "title": "Not possible", "agent": "coder", "model": "nope"}]}
EOF
}
ask() { # ask [FILTER] [CODE]: the module asks; ap is the approval of its run
  said=$(plan "${1:-.}")
  expect "${2:-0}" as workflows worker --json runstamp ask --stdin
  said=""
  if [[ ${2:-0} == 0 ]]; then ap=$(jq -r .stamp.approval <<<"$out"); fi
}
step() { # step STEP AGENT [FLAGS...]: the module queues a job of its run under ap
  as workflows worker --json enqueue "$2" --prompt "do $1" --run-stamp "$ap" --run 7 --step "$1" "${@:3}"
}
draft=(draft coder --model opus --effort high --dir "$proj/run")
stamp() { run --json runstamp show "$ap" | jq -r "$1"; }
seen() { "$bin" module run approvals -- --json show "$1" | jq -r ".data.request.$2"; }
denied() { # denied WORDS CMD...: the approval of the run does not cover this
  local words=$1
  shift
  expect 6 "$@"
  [[ $err == *"the approval of run "*"does not cover"*"$words"* ]] || fail "want a refusal with '$words': $err"
}

# off: nobody gets such an approval, and every job asks for its own, as before
runs 0
ask . 5
[[ $err == *"are off (gate.run_minutes)"* ]] || fail "off by default: $err"
expect 0 as workflows worker --json enqueue coder --prompt x --dir "$proj/run"
[[ $(jq -r '"\(.state):\(.covered_by)"' <<<"$out") == pending_approval:null ]] || fail "without the setting every job asks: $out"
other=$(jq -r .approval <<<"$out")
expect 0 run cancel "$(jq -r .id <<<"$out")"

# only the modules of gate.run_actors ask for one, never a terminal, which an agent has too
runs 60
expect 5 "$bin" module run --stdin worker -- runstamp ask --stdin <<<"$(plan)"
[[ $err == *"actor cli may not ask"*"gate.run_actors"* ]] || fail "who may ask: $err"
said=$(plan)
expect 5 as other worker runstamp ask --stdin
said='{"run": "7", "max_jobs": 1, "steps": [{"id": "a", "agent": "coder", "hidden": true}]}'
expect 2 as workflows worker runstamp ask --stdin

# one request shows the whole run, and asking again is the same request
ask
[[ $(jq -c '[.stamp.state, .stamp.run, .stamp.max_jobs, .stamp.minutes, [.steps[] | "\(.id):\(.cover)"]]' <<<"$out") == '["pending","7",5,60,["draft:run","draw:run","sum:none","pick:own","lost:error"]]' ]] || fail "the approval of a run: $out"
[[ $(seen "$ap" title) == 'Cały przepływ „Garden”: jedna zgoda na wszystkie zlecenia (etapy: 2, zleceń najwyżej: 5)' ]] || fail "its title: $(seen "$ap" title)"
[[ $(seen "$ap" subject):$(seen "$ap" tier) == module:workflows/run/7:exec ]] || fail "its subject: $(seen "$ap" subject)"
detail=$(seen "$ap" detail)
for t in "Agent coder, model opus, wysiłek high" "katalogu $proj/run," "1. Draft it [draft]" "Agent reader" "cad" "2. Draw it [draw]" \
  "3. Sum it up [sum]" "4. Whoever fits [pick]" "5. Not possible [lost]: " "ważna 1 godz. od zatwierdzenia. Zleceń najwyżej: 5." \
  '"--access","full","--model","opus","--effort","high"]' 'modeller: runs ["cat","--stdio"]'; do
  [[ $detail == *"$t"* ]] || fail "the human must see '$t': $detail"
done
first=$ap
ask
[[ $ap == "$first" ]] || fail "asking again must be the same request: $ap, $first"

# nothing starts before the human's stamp, and only the human gives it
denied "still waits for the human" step "${draft[@]}"
expect 7 as workflows approvals approve "$ap"
expect 0 run run --once
denied "still waits for the human" step "${draft[@]}"
approve "$ap"
expect 0 run run --once
[[ $(stamp '"\(.state):\(.stamped_by):\(.jobs)"') == active:cli:0 && $(seen "$ap" state) == claimed ]] || fail "a stamped run: $(run --json runstamp show "$ap")"

# then its jobs start by themselves: the first, one more after remarks, and the next step with tools
expect 0 step "${draft[@]}" --keep-session
one=$(jq -r .id <<<"$out")
[[ $(jq -r '"\(.state):\(.covered_by):\(.approval):\(.run):\(.step)"' <<<"$out") == "queued:$ap:null:7:draft" ]] || fail "a covered job: $out"
ran "$one"
[[ $out == "$proj/run|"*"heard: do draft"* ]] || fail "a covered job ran as: $out"
expect 0 step "${draft[@]}" --continue "$one"
two=$(jq -r .id <<<"$out")
ran "$two"
[[ $out == "$proj/run|"*"heard: do draft do draft"* ]] || fail "a covered repeat ran as: $out"
expect 0 step draw reader --tools cad
three=$(jq -r .id <<<"$out")
ran "$three"
[[ $out == *'|--mcp-config|{"mcpServers":{"modeller"'* ]] || fail "a covered job with tools ran as: $out"
[[ $("$bin" module run approvals -- --json list | jq -c '[.data.requests[].id]') == "[$ap,$other]" ]] || fail "a run asks once: $("$bin" module run approvals -- list)"
[[ $(stamp .jobs) == 3 ]] || fail "its jobs are counted: $(run --json runstamp show "$ap")"
for id in "$one" "$two" "$three"; do
  [[ $("$bin" --json log --action worker --subject "job/$id" | jq -c --argjson ap "$ap" '[.[] | select(.payload.covered_by == $ap and .payload.run == "7") | .action]') == '["worker.enqueued","worker.started","worker.done"]' ]] || fail "every event of job $id must name the approval"
done
[[ $("$bin" --json log --action worker.run | jq -c --argjson ap "$ap" '[.[] | select(.payload.approval == $ap) | .action]') == '["worker.run.asked","worker.run.stamped"]' ]] || fail "events of the approval: $("$bin" --json log --action worker.run)"
expect 0 run show "$one"
[[ $out == *"covered by"*"approval $ap of the whole run 7, as its step draft"* ]] || fail "show: $out"

# whatever differs from what the human saw is refused, whoever asks
denied "belongs to module:workflows, and this job comes from cli" run enqueue coder --prompt x --run-stamp "$ap" --run 7 --step draft "${draft[@]:2}"
denied "belongs to module:workflows, and this job comes from module:other" as other worker enqueue reader --prompt x --run-stamp "$ap" --run 7 --step draw --tools cad
denied "is that of run 7" as workflows worker enqueue reader --prompt x --run-stamp "$ap" --run 8 --step draw --tools cad
denied "belongs to run 7" as workflows worker enqueue coder --prompt x --run-stamp "$ap" --run 8 --step draft --continue "$two"
denied "is not that of a run" as workflows worker enqueue reader --prompt x --run-stamp 1 --run 7 --step draw --tools cad
denied "shows no such step" step sum plain
denied "shows no such step" step other plain
denied "the agent is not what" step draft reader
denied "the tier is not what" step draw reader
denied "the directory is not what" step draft coder --model opus --effort high --dir "$proj/elsewhere"
denied "the directory is not what" step draft coder --model opus --effort high
denied "the model is not what" step draft coder --effort high --dir "$proj/run"
denied "the effort is not what" step draft coder --model opus --dir "$proj/run"
denied "the set of tools is not what" step "${draft[@]}" --tools cad
expect 2 as workflows worker enqueue reader --prompt x --run-stamp "$ap" --run 7
expect 2 as workflows worker enqueue reader --prompt x --run 7 --step draw
[[ $(stamp .jobs) == 3 ]] || fail "a refused job must not count: $(run --json runstamp show "$ap")"
# the same work without naming the approval, and the human's own repeat of a covered job, ask for themselves
expect 0 as workflows worker --json enqueue coder --prompt x --model opus --effort high --dir "$proj/run"
[[ $(jq -r '"\(.state):\(.covered_by)"' <<<"$out") == pending_approval:null ]] || fail "a job outside of the run: $out"
expect 0 run cancel "$(jq -r .id <<<"$out")"
expect 0 run --json retry "$three"
[[ $(jq -r '"\(.state):\(.covered_by):\(.run)"' <<<"$out") == pending_approval:null:null ]] || fail "a human's retry of a covered job: $out"
expect 0 run cancel "$(jq -r .id <<<"$out")"

# the set of tools or the agent changed in the config: refused, and the run needs a new approval, which ends the old one
sed -i 's/"--stdio"/"--changed"/' "$root/config/worker.local.toml"
denied "the command is not what" step draw reader --tools cad
runs 60
expect 0 step draw reader --tools cad
expect 0 run cancel "$(jq -r .id <<<"$out")"
sed -i 's/^efforts = \["high"\]$/&\ntimeout_seconds = 60/' "$root/config/fleet.toml"
denied "the time limit is not what" step "${draft[@]}"
ask
[[ $ap != "$first" && $(run --json runstamp show "$first" | jq -r '"\(.state):\(.end)"') == ended:replaced ]] || fail "a changed agent needs a new approval: $out"
denied "still waits for the human" step "${draft[@]}"
new=$ap ap=$first
denied "ended: the run asked for approval $new instead" step "${draft[@]}"
ap=$new

# the number of jobs: no more than the human saw, then a new approval
expect 0 run --json runstamp end "$ap" --reason 'start over'
[[ $(jq -r '.ended[0] | "\(.state):\(.end):\(.reason)"' <<<"$out") == "ended:taken:taken back by cli: start over" && $(seen "$ap" state) == withdrawn ]] || fail "a request taken back: $out"
expect 4 run runstamp end "$ap"
expect 3 run runstamp end 1
ask '.max_jobs = 1'
approve "$ap"
expect 0 run run --once
expect 0 step "${draft[@]}"
ran "$(jq -r .id <<<"$out")"
denied "all 1 jobs of approval $ap are used up" step "${draft[@]}"
used=$ap
ask
[[ $ap != "$used" ]] || fail "a run without jobs left needs a new approval"

# the time: over for new jobs, and for one that still waits
approve "$ap"
expect 0 run run --once
expect 0 step "${draft[@]}"
late=$(jq -r .id <<<"$out")
jq --argjson ap "$ap" --arg at "$(date -u -d '-61 minutes' +%Y-%m-%dT%H:%M:%SZ)" '(.run_stamps[] | select(.approval == $ap)).stamped_at = $at' "$data/jobs.json" >"$data/jobs.json.new"
mv "$data/jobs.json.new" "$data/jobs.json"
denied "the time of approval $ap is over" step "${draft[@]}"
expect 0 run run --once
[[ $(run --json show "$late" | jq -r '"\(.state):\(.stamp_ended):\(.started_at)"') == cancelled:true:null && $(stamp '"\(.state):\(.end)"') == ended:time ]] || fail "a job past the time of its approval: $(run --json show "$late")"

# taking it back ends it at once, with the jobs that wait; by its run only the run's own module does
ask
approve "$ap"
expect 0 run run --once
expect 0 step "${draft[@]}"
late=$(jq -r .id <<<"$out")
expect 0 as other worker --json runstamp end --run 7
[[ $(jq -c .ended <<<"$out") == '[]' && $(stamp .state) == active ]] || fail "another module must not end it by its run: $out"
expect 0 as workflows worker --json runstamp end --run 7 --reason stopped
[[ $(run --json show "$late" | jq -r '"\(.state):\(.stamp_ended)"') == cancelled:true && $(job "$late" error) == *"the approval of run 7 ended"*"stopped"* ]] || fail "a job of a run that was stopped: $(run --json show "$late")"
denied "ended: taken back by module:workflows: stopped" step "${draft[@]}"
expect 0 as workflows worker --json runstamp end --run 7
[[ $(jq -c .ended <<<"$out") == '[]' ]] || fail "ending twice is nothing: $out"

# taken back after the job was claimed, while the worker still asks for the project's rules: it does not start
ask
approve "$ap"
expect 0 run run --once
expect 0 step "${draft[@]}"
late=$(jq -r .id <<<"$out")
printf '[projects]\nmodule = "cards"\n' >>"$root/config/worker.local.toml"
mkdir -p "$root/var/modules/cards"
echo "$ap" >"$root/var/modules/cards/end"
expect 0 run run --once
[[ $(run --json show "$late" | jq -r '"\(.state):\(.stamp_ended):\(.started_at)"') == cancelled:true:null && $(stamp '"\(.state):\(.end)"') == ended:taken ]] || fail "a job whose approval ended right before its start: $(run --json show "$late")"
rm "$root/var/modules/cards/end"
runs 60

# the human says no: the reason is there for the run, and nothing starts
ask
expect 0 "$bin" module run approvals -- reject "$ap" --reason 'too much at once'
expect 0 run run --once
[[ $(stamp '"\(.state):\(.end):\(.reason)"') == "ended:refused:refused: too much at once" ]] || fail "a refused run: $(run --json runstamp show "$ap")"
denied "ended: refused: too much at once" step "${draft[@]}"

# turned off while a covered job waits
ask
approve "$ap"
expect 0 run run --once
expect 0 step "${draft[@]}"
late=$(jq -r .id <<<"$out")
runs 0
denied "are off for module:workflows" step "${draft[@]}"
expect 0 run run --once
[[ $(job "$late" state) == cancelled && $(stamp '"\(.state):\(.end)"') == ended:off ]] || fail "a covered job ran after the setting was turned off: $(run --json show "$late")"
expect 0 run --json runstamp list --run 7
[[ $(jq '[.[] | select(.state != "ended")] | length' <<<"$out") == 0 && $(jq length <<<"$out") -gt 5 ]] || fail "the list of a run: $out"

# a policy of approvals never stands in for the human
runs 60
printf '[gate]\ntiers = ["write"]\n' >"$root/config/approvals.local.toml"
ask . 5
[[ $err == *"only the human may approve a whole run"* ]] || fail "a policy stamp must not cover a run: $err"

# a run whose text approvals does not take whole is refused for good, never shown in part
printf '[request]\ndetail_max_bytes = 500\n' >"$root/config/approvals.local.toml"
ask . 2
[[ $err == *"detail is longer than 500 bytes"* ]] || fail "a run too big for one request: $err"
rm "$root/config/approvals.local.toml"
[[ $(run --json runstamp list | jq '[.[] | select(.state != "ended")] | length') == 0 ]] || fail "nothing may stay open"

printf '✓ worker: one approval over a whole run, and every limit of it\n'
