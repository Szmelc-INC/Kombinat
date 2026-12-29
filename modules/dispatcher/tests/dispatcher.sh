#!/usr/bin/env bash
# Dispatcher tests: the cli standalone, then the mesh with the fleet, the
# worker, the proposals and the schedule: the pick and its parts, catalog
# entries the fleet cannot take, a retry on another agent under the same id,
# an agent the caller chose, waiting and blocking, cancel, the schedule
# sending through the dispatcher, the events, and what an optional module
# says about the agents (quality, capabilities).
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
  printf '✗ dispatcher: %s\n' "$*" >&2
  exit 1
}
expect() {
  local want=$1 rc=0
  shift
  out=$("$@" 2>"$root/.stderr") || rc=$?
  err=$(cat "$root/.stderr")
  [[ $rc == "$want" ]] || fail "$* exited $rc, want $want; stdout: $out; stderr: $err"
}

# ---- standalone ----------------------------------------------------------------------
(cd "$here" && go vet ./... && go test ./... >/dev/null) || fail "go vet / go test"
(cd "$here" && CGO_ENABLED=0 go build -o "$root/dp" ./src/cli)
dp() { (cd "$here" && KOMBINAT_DATA="$root/sa" "$root/dp" "$@"); }
expect 0 dp help
expect 0 dp list
[[ $out == "no dispatches" ]] || fail "empty list: $out"
expect 5 dp enqueue auto --prompt "Say hi"
[[ $err == *"module bus"* ]] || fail "enqueue without a bus: $err"
expect 4 dp enqueue auto --prompt "Fix the build" --hint code
[[ $err == *"changes files"* ]] || fail "code work is held: $err"
expect 4 dp enqueue auto --prompt "Call mum" --hint human
expect 2 dp enqueue auto --prompt "x" --dir /tmp
[[ $err == *"needs full"* ]] || fail "a dir goes with work that changes files: $err"
expect 2 dp enqueue auto --prompt "x" --hint code --dir tmp
KOMBINAT_ACTOR=module:schedule expect 7 dp enqueue auto --prompt "x" --hint code --dir /tmp
[[ $err == *"gates.dir_actors"* ]] || fail "a module gives no dir unless listed: $err"
KOMBINAT_ACTOR=module:schedule KOMBINAT_CONFIG='{"gates": {"dir_actors": ["module:schedule"]}}' expect 5 dp enqueue auto --prompt "x" --hint code --dir /tmp
[[ $err == *"module bus"* ]] || fail "a listed actor passes the gate: $err"
expect 2 dp enqueue auto --prompt "x" --tools "Not A Name"
expect 2 dp enqueue auto --prompt "x" --continue none
expect 3 dp enqueue auto --prompt "x" --continue 1
KOMBINAT_ACTOR=module:schedule expect 7 dp enqueue auto --prompt "x" --tools cad
[[ $err == *"gates.tools_actors"* ]] || fail "a module names no tools unless listed: $err"
KOMBINAT_ACTOR=module:schedule KOMBINAT_CONFIG='{"gates": {"tools_actors": ["module:schedule"]}}' expect 5 dp enqueue auto --prompt "x" --tools cad
[[ $err == *"module bus"* ]] || fail "a listed actor passes the tools gate: $err"
expect 2 dp enqueue auto --prompt "x" --stdin
expect 2 dp enqueue auto --prompt "x" --size XXL
expect 2 dp enqueue auto --prompt "x" --role code --hint write
expect 3 dp show 1
KOMBINAT_ACTOR=claude expect 7 dp tick
expect 5 env KOMBINAT_CONFIG='{"retry": {"max_attempts": 0}}' "$root/dp" list
expect 5 env KOMBINAT_CONFIG='{"catalog": [{"id": "auto-x", "agent": "x", "tier": 1, "tools": "none", "where": "cloud"}]}' "$root/dp" list
expect 5 env KOMBINAT_CONFIG='{"weights": {"luck": 1}}' "$root/dp" list

# ---- mesh ------------------------------------------------------------------------------
mkdir -p "$root/modules" "$root/config"
for m in fleet worker tasks proposals schedule dispatcher; do cp -R "$mods/$m" "$root/modules/$m"; done
core_cfg=$("$bin" --json config show dispatcher)
diff <(jq -S . <<<"$core_cfg") <("$root/dp" config | jq -S .) >/dev/null || fail "config.default.toml and the Go defaults disagree: $(diff <(jq -S . <<<"$core_cfg") <("$root/dp" config | jq -S .) | head -20)"
"$bin" module check >/dev/null 2>&1 || fail "module check: $("$bin" module check 2>&1)"
for m in fleet worker tasks proposals schedule dispatcher; do "$bin" module enable "$m" >/dev/null 2>&1; done
printf '[modules]\ngrants = ["worker:*", "fleet:*", "proposals:*", "schedule:*", "dispatcher:*"]\n' >"$root/config/core.toml"
# bad fails every job and wins the first pick (a tie goes by name); good answers;
# ghost is not installed; claude is known to the catalog but lists no models.
cat >"$root/config/fleet.toml" <<'EOF'
[[agents]]
name = "bad"
command = ["false"]
tier = "read"
[[agents]]
name = "good"
command = ["cat"]
tier = "read"
[[agents]]
name = "ghost"
command = ["kombinat-no-such-program"]
tier = "read"
[[agents]]
name = "claude"
command = ["cat"]
tier = "read"
[[agents]]
name = "echo"
driver = "echo"
tier = "read"
EOF
run() { "$bin" module run dispatcher -- "$@"; }
runin() { "$bin" module run --stdin dispatcher -- "$@"; }
wk() { "$bin" module run worker -- "$@"; }

expect 0 run --json pick
pick=$out
[[ $(jq -r '"\(.pick.agent):\(.pick.entry):\(.pick.required_tier)"' <<<"$pick") == "bad:auto-bad:3" ]] || fail "pick: $pick"
why() { jq -r --arg e "$1" '.pick.candidates[] | select(.entry == $e) | .why // "ok"' <<<"$pick"; }
[[ $(why auto-good) == ok ]] || fail "good is a candidate: $pick"
[[ $(why auto-ghost) == *"not on PATH"* ]] || fail "ghost is missing: $(why auto-ghost)"
[[ $(why auto-echo) == "a test agent" ]] || fail "echo is a test agent: $(why auto-echo)"
[[ $(why claude-sonnet-medium) == "params: model sonnet is not in the agent's models (fleet)" ]] || fail "catalog params: $(why claude-sonnet-medium)"
[[ $(why auto-claude) == ok ]] || fail "claude gets an automatic entry: $(why auto-claude)"
[[ $(jq -r '.pick.parts | keys | join(",")' <<<"$pick") == "cost,fit,good_at,headroom" ]] || fail "parts: $pick"
expect 0 run pick --role chat --complexity 1
[[ $out == "role chat, complexity 1, needs none → tier 1;"* ]] || fail "pick text: $out"
expect 4 run pick --role code --needs full
expect 4 run pick --agent nobody-here

# An agent that shares prompts is a free service: refused while share is off, also when named, and by its
# catalog entry too. One of a module that does not say is refused the same way.
gifts=$root/modules/gifts
mkdir -p "$gifts/src" "$gifts/locales"
cat >"$gifts/module.json" <<'EOF'
{"name": "gifts", "display_name": "Gifts", "version": "0.1.0", "description": "Ships an agent for the dispatcher test.",
 "depends": [], "provides": {"api": [], "events": [], "capabilities": [], "config": ["enabled"]},
 "entrypoints": {"api": false, "cli": true, "ui": false, "worker": false}, "locales": ["en", "pl"]}
EOF
printf 'enabled = false\n' >"$gifts/config.default.toml"
for f in MODULE.md ASSERTIONS.md; do printf '# Gifts\n' >"$gifts/$f"; done
printf -- '---\nname: gifts\ndescription: Ships an agent for the dispatcher test.\nlicense: MIT\n---\n\n# Gifts\n' >"$gifts/SKILL.md"
for l in en pl; do printf '{"module.gifts.title": "Gifts", "module.gifts.description": "Test."}\n' >"$gifts/locales/$l.json"; done
printf '#!/bin/sh\nprintf %%s '"'"'[{"name": "gift", "command": ["cat"], "tier": "read"}]'"'"'\n' >"$gifts/src/cli.sh"
"$bin" module enable gifts >/dev/null 2>&1 || fail "enable gifts"
cp "$root/config/fleet.toml" "$root/fleet.keep"
{ printf '[sources]\nmodules = ["gifts"]\n'; cat "$root/fleet.keep"; printf '[[agents]]\nname = "open"\ncommand = ["cat"]\ntier = "read"\nshares_prompts = true\n'; } >"$root/config/fleet.toml"
printf '[[catalog]]\nid = "open-cloud"\nagent = "open"\ntier = 3\ncost = 0\nspeed = 3\ntools = "read"\nwhere = "cloud"\ngood_at = ["write"]\n' >"$root/config/dispatcher.toml"
expect 0 run --json pick
pick=$out
[[ $(why open-cloud) == "it shares prompts with third parties: share is off" ]] || fail "a sharing agent: $(why open-cloud)"
[[ $(why auto-gift) == "the fleet does not say whether it shares prompts (shares_prompts): share is off" ]] || fail "an unknown agent: $(why auto-gift)"
expect 4 run pick --agent open
expect 4 run pick --agent gift
{ printf 'share = true\n'; cat "$root/config/dispatcher.toml"; } >"$root/dp.toml" && mv "$root/dp.toml" "$root/config/dispatcher.toml"
expect 0 run --json pick --agent open
[[ $(jq -r '.pick.candidates[0] | "\(.agent):\(.where)"' <<<"$out") == open:free ]] || fail "with share on: $out"
rm "$root/config/dispatcher.toml"
mv "$root/fleet.keep" "$root/config/fleet.toml"

# Quality from an optional module: off, missing, failing, senseless, empty or slow, the pick stays the same.
answer() { printf '#!/bin/sh\n[ "$*" = "--json quality" ] || exit 2\n%s\n' "$1" >"$gifts/src/cli.sh"; }
rated() { answer "printf '%s' '{\"ok\": true, \"op\": \"quality\", \"data\": {\"agents\": [$1]}}'"; }
expect 0 run --json pick
plain=$(jq -S 'del(.notes)' <<<"$out")
[[ $(jq -c .notes <<<"$out") == '[]' && $plain != *quality* ]] || fail "no quality by default: $out"
same() { # WHAT NOTE
  expect 0 run --json pick
  [[ $(jq -S 'del(.notes)' <<<"$out") == "$plain" ]] || fail "$1 changed the pick: $out"
  # shellcheck disable=SC2053 # the note is a pattern
  [[ $(jq -r '.notes | join(" ")' <<<"$out") == $2 ]] || fail "$1, notes: $(jq -c .notes <<<"$out")"
}
printf '[modules]\nquality = "nobody"\n' >"$root/config/dispatcher.toml"
same "a missing module" "no quality: *"
printf '[modules]\nquality = "gifts"\n' >"$root/config/dispatcher.toml"
answer 'echo broken >&2; exit 1'
same "a failing module" "no quality: gifts exited 1: broken"
answer 'echo no json'
same "an answer that is no JSON" "no quality: gifts: bad JSON answer*"
answer 'echo "[]"'
same "another shape" "no quality: gifts: bad JSON answer*"
rated '{"agent": "good", "value": null}, {"agent": "bad", "value": 7}, {"agent": "nobody", "value": 1}'
same "no usable value" ""
answer 'exec sleep 12'
same "a slow module" "no quality: *"
rated '{"agent": "good", "value": 0.95}, {"agent": "ghost", "value": 1}'
expect 0 run --json pick
[[ $(jq -r '.pick | "\(.agent):\(.parts.quality):\(.candidates[0].quality)"' <<<"$out") == good:0.2:0.95 && $(jq -r .pick.reason <<<"$out") == *"; quality 0.95"* ]] || fail "a better agent: $out"
expect 0 run pick
grep -q '^auto-good .*quality +0.2.*; quality 0.95$' <<<"$out" || fail "the value among the reasons: $out"
rm "$root/config/dispatcher.toml"

# A failed job goes to another agent under the same dispatch id, one tier stronger.
expect 0 runin --json enqueue auto --stdin --title "Write the guide" --size M <<<"Write a short guide."
[[ $(jq -r '"\(.id):\(.state):\(.agent):\(.job):\(.status)"' <<<"$out") == "1:queued:bad:1:sent" ]] || fail "enqueue: $out"
[[ $(wk --json show 1 | jq -r '"\(.agent):\(.requested_by):\(.title)"') == "bad:module:dispatcher:Write the guide" ]] || fail "job 1: $(wk --json show 1)"
expect 0 wk run --once
expect 0 run --json show 1
[[ $(jq -r '"\(.id):\(.state):\(.agent):\(.job):\(.attempts | length):\(.attempts[0].job_state)"' <<<"$out") == "1:queued:claude:2:2:failed" ]] || fail "retry: $out"
[[ $(jq -r '.attempts[1].reason' <<<"$out") == *"attempt 2 → tier 4"* ]] || fail "retry asks one tier more: $out"
[[ $(wk --json show 2 | jq -r .prompt) == "Write a short guide." ]] || fail "the work order reaches the retry"
expect 0 wk run --once
expect 0 run --json show 1
[[ $(jq -r '"\(.state):\(.status):\(.agent)"' <<<"$out") == "done:done:claude" ]] || fail "done: $out"
[[ ! -e "$root/var/modules/dispatcher/orders/1.txt" ]] || fail "a final dispatch keeps its work order"

# The caller's agent: that one or none, never retried elsewhere.
expect 0 run --json enqueue bad --prompt "Try once"
[[ $(jq -r '"\(.id):\(.forced):\(.job)"' <<<"$out") == "2:bad:3" ]] || fail "forced: $out"
expect 0 wk run --once
expect 0 run --json show 2
[[ $(jq -r '"\(.state):\(.attempts | length)"' <<<"$out") == "failed:1" ]] || fail "forced fails once: $out"
[[ $(jq -r .error <<<"$out") == *"no retry elsewhere"* ]] || fail "forced reason: $out"
expect 0 run --json enqueue echo --prompt "A test agent when named"
[[ $(jq -r .agent <<<"$out") == echo ]] || fail "a named test agent: $out"

# Nobody can take it: the dispatch waits (callers see queued), and fails once blocked.
printf 'exclude = ["*"]\n[retry]\nmax_postpones = 1\n' >"$root/config/dispatcher.toml"
expect 0 run --json enqueue auto --prompt "Wait for me"
[[ $(jq -r '"\(.id):\(.state):\(.status):\(.job // 0)"' <<<"$out") == "4:queued:waiting:0" ]] || fail "waiting: $out"
[[ $(jq -r .reason <<<"$out") == "no agent can take it now"*"excluded in config (exclude)"* ]] || fail "waiting reason: $out"
expect 0 run cancel 4 --reason "not needed"
expect 4 run cancel 4
printf 'exclude = ["*"]\n[retry]\nmax_postpones = 0\n' >"$root/config/dispatcher.toml"
expect 0 run --json enqueue auto --prompt "Blocked"
[[ $(jq -r '"\(.state):\(.error)"' <<<"$out") == "failed:blocked after 1 tries: no agent can take it now"* ]] || fail "blocked: $out"
rm "$root/config/dispatcher.toml"

# Cancel a sent dispatch: its job is cancelled at the worker.
expect 0 run --json enqueue auto --prompt "Cancel me"
job=$(jq -r .job <<<"$out")
KOMBINAT_ACTOR=claude KOMBINAT_DATA="$root/var/modules/dispatcher" expect 7 "$root/dp" cancel 6
expect 0 run --json cancel 6
[[ $(wk --json show "$job" | jq -r .state) == cancelled ]] || fail "the job is cancelled: $(wk --json show "$job")"
# A job cancelled at the worker (as a rejected stamp does) ends the dispatch: never retried elsewhere.
expect 0 run --json enqueue auto --prompt "Stamp refused"
job=$(jq -r .job <<<"$out")
expect 0 wk cancel "$job" --reason "approval rejected"
expect 0 run --json show 7
[[ $(jq -r '"\(.state):\(.attempts | length)"' <<<"$out") == "cancelled:1" ]] || fail "a cancelled job is final: $out"
expect 0 run --json list
[[ $(jq length <<<"$out") == 1 ]] || fail "open dispatches: $out"
expect 0 run tick

# Three failed jobs: bad's success rate now costs it the pick.
expect 0 run --json pick
[[ $(jq -r '[.pick.candidates[] | select(.entry == "auto-bad") | .parts.success < 0] | .[0]' <<<"$out") == true ]] || fail "success part: $out"

# The schedule sends through the dispatcher: its job id is the dispatch's.
cat >"$root/config/schedule.toml" <<'EOF'
mode = "plan"
[send]
agent = "auto"
[modules]
worker = "dispatcher"
EOF
pr() { "$bin" module run proposals -- "$@"; }
sc() { "$bin" module run schedule -- "$@"; }
pr add "Sum up the week" --category research --impact 3 --effort S --hint write --summary "A summary." >/dev/null
pr approve 1 >/dev/null
sc plan >/dev/null
expect 0 sc --json send 1
[[ $(jq -r '"\(.status):\(.job):\(.sent_agent)"' <<<"$out") == "sent:8:auto" ]] || fail "schedule send: $out"
expect 0 run --json show 8
[[ $(jq -r '"\(.requested_by):\(.agent)"' <<<"$out") == "module:schedule:claude" ]] || fail "dispatch from the schedule: $out"
expect 0 wk run --once
expect 0 sc --json sync
expect 0 sc --json show 1
[[ $(jq -r '"\(.status):\(.job):\(.job_state)"' <<<"$out") == "done:8:done" ]] || fail "the slot follows the dispatch: $out"

log=$("$bin" --json log --action dispatcher --tail 200 | jq "[.[].action]")
want='dispatcher.queued,dispatcher.sent,dispatcher.sent,dispatcher.done,dispatcher.queued,dispatcher.sent,dispatcher.failed,dispatcher.queued,dispatcher.sent,dispatcher.queued,dispatcher.postponed,dispatcher.cancelled,dispatcher.queued,dispatcher.failed,dispatcher.queued,dispatcher.sent,dispatcher.cancelled,dispatcher.queued,dispatcher.sent,dispatcher.cancelled,dispatcher.queued,dispatcher.sent,dispatcher.done'
[[ $(jq -r 'join(",")' <<<"$log") == "$want" ]] || fail "events: $(jq -r 'join(",")' <<<"$log")"
sent=$("$bin" --json log --action dispatcher.sent --tail 200 | jq -c ".[0].payload")
[[ $(jq -r '"\(.agent):\(.attempt):\(.parts.fit)"' <<<"$sent") == "bad:1:3" ]] || fail "sent payload: $sent"

# Work that changes files, in a directory: a full-access agent, stamped at the worker.
proj=$(mktemp -d) # the human's projects, outside the Kombinat root
trap 'rm -rf "$root" "$proj"' EXIT
mkdir -p "$proj/app" "$root/fakebin"
proj=$(cd "$proj" && pwd -P)
printf '#!/bin/sh\ncat >/dev/null\npwd\n' >"$root/fakebin/claude"
chmod 755 "$root/fakebin/claude"
export PATH="$root/fakebin:$PATH"
cp -R "$mods/approvals" "$root/modules/approvals"
"$bin" module enable approvals >/dev/null 2>&1 || fail "enable approvals"
printf '[[agents]]\nname = "coder"\ndriver = "claude"\naccess = "full"\ntier = "exec"\n' >>"$root/config/fleet.toml"
expect 4 run enqueue auto --prompt "Fix it" --hint code
expect 0 run --json enqueue auto --prompt "Fix it" --hint code --dir "$proj/app"
[[ $(jq -r '"\(.state):\(.agent):\(.attempts | length):\(.dir)"' <<<"$out") == "failed:coder:1:$proj/app" ]] || fail "the worker's actors refuse the dispatcher once, no retry: $out"
[[ $(jq -r .error <<<"$out") == *"workdir.actors"* ]] || fail "dir refusal reason: $out"
printf '[workdir]\nroots = ["%s"]\nactors = ["cli", "web", "tui", "module:dispatcher"]\n' "$proj" >"$root/config/worker.local.toml"
expect 0 run --json enqueue auto --prompt "Fix it" --hint code --dir /tmp
[[ $(jq -r '"\(.state):\(.attempts | length)"' <<<"$out") == "failed:1" && $(jq -r .error <<<"$out") == *"workdir.roots"* ]] || fail "a dir outside the roots: $out"
expect 0 run --json enqueue auto --prompt "Fix it" --hint code --dir "$proj/app"
[[ $(jq -r '"\(.state):\(.agent):\(.dir)"' <<<"$out") == "pending_approval:coder:$proj/app" ]] || fail "dir dispatch: $out"
id=$(jq -r .id <<<"$out")
job=$(jq -r .job <<<"$out")
[[ $(wk --json show "$job" | jq -r '"\(.state):\(.dir):\(.requested_by)"') == "pending_approval:$proj/app:module:dispatcher" ]] || fail "the job runs in the dir after a stamp: $(wk --json show "$job")"
expect 0 run show "$id"
[[ $out == *"directory: $proj/app"* ]] || fail "show names the dir: $out"
[[ $("$bin" --json log --action dispatcher.sent --tail 1 | jq -r '.[0].payload.dir') == "$proj/app" ]] || fail "the sent event names the dir"

# Tools: only a driver that can, once for a refusal of the set, stamped at the worker.
# A home of its own: this fake claude saves conversations there, like the real one.
GOCACHE=$(go env GOCACHE)
export GOCACHE HOME=$root/home
mkdir -p "$HOME"
cat >"$root/fakebin/claude" <<'EOF'
#!/bin/sh
said=$(cat)
prev='' saved=''
for a in "$@"; do
  case $prev in
    --session-id | --resume) saved=$HOME/.claude/projects/here/$a.jsonl ;;
  esac
  prev=$a
done
[ -z "$saved" ] || { mkdir -p "${saved%/*}"; printf '%s\n' "$said" >>"$saved"; }
case $said in *boom*) exit 9 ;; esac
[ -z "$saved" ] || printf 'heard: %s' "$(tr '\n' ' ' <"$saved")"
printf ' args: %s' "$*"

EOF
cat >>"$root/config/fleet.toml" <<'EOF'
[[agents]]
name = "able"
driver = "claude"
tier = "read"
EOF
expect 0 run --json pick --tools cad
pick=$out
[[ $(jq -r '"\(.pick.agent):\(.pick.keeps_session)"' <<<"$pick") == able:true ]] || fail "pick with tools: $pick"
[[ $(why auto-good) == *"cannot take a set of tools"* ]] || fail "good takes no tools: $(why auto-good)"
expect 0 run --json enqueue auto --prompt "Draw it" --tools cad
[[ $(jq -r '"\(.state):\(.agent):\(.attempts | length)"' <<<"$out") == failed:able:1 && $(jq -r .error <<<"$out") == *"tools.actors"* ]] || fail "the worker's actors refuse the dispatcher once: $out"
cat >>"$root/config/worker.local.toml" <<'EOF'
[tools]
actors = ["cli", "web", "tui", "module:dispatcher"]
[[tools.servers]]
set = "cad"
name = "modeller"
command = ["cat", "--stdio"]
EOF
expect 0 run --json enqueue auto --prompt "Draw it" --tools nope
[[ $(jq -r '"\(.state):\(.attempts | length)"' <<<"$out") == failed:1 && $(jq -r .error <<<"$out") == *"configured: cad"* ]] || fail "an unknown set ends it: $out"
expect 0 run --json enqueue auto --prompt "Draw it" --tools cad
[[ $(jq -r '"\(.state):\(.agent):\(.tools)"' <<<"$out") == pending_approval:able:cad ]] || fail "tools dispatch: $out"
id=$(jq -r .id <<<"$out")
[[ $(wk --json show "$(jq -r .job <<<"$out")" | jq -r .tools) == cad ]] || fail "the job has the set: $out"
[[ $("$bin" --json log --action dispatcher.sent --tail 1 | jq -r '.[0].payload.tools') == cad ]] || fail "the sent event names the set"
expect 0 run show "$id"
[[ $out == *"tools: cad"* ]] || fail "show names the set: $out"
expect 0 run cancel "$id"

# A conversation: kept when asked, continued by the same agent under a new dispatch, and only by its requester.
heard() { # heard ID TEXT: the dispatch's job runs now, and its agent heard TEXT
  expect 0 wk run --once
  expect 0 run --json show "$1"
  [[ $(jq -r .state <<<"$out") == "done" ]] || fail "dispatch $1: $out"
  expect 0 wk output "$(jq -r .job <<<"$out")"
  [[ $out == *"heard: $2  args: "* ]] || fail "dispatch $1 heard: $out, want $2"
}
expect 4 run pick --agent good --keep-session
[[ $err == *"cannot keep a conversation"* ]] || fail "good keeps none: $err"
expect 0 run --json enqueue auto --prompt first --keep-session
one=$(jq -r .id <<<"$out")
job=$(jq -r .job <<<"$out")
[[ $(jq -r '"\(.agent):\(.keep_session)"' <<<"$out") == able:true ]] || fail "keeping: $out"
expect 4 run enqueue auto --prompt x --continue "$one"
[[ $err == *"not finished"* ]] || fail "continue of an open dispatch: $err"
heard "$one" first
expect 0 run --json enqueue auto --prompt second --continue "$one"
two=$(jq -r .id <<<"$out")
[[ $(jq -r '"\(.agent):\(.continues):\(.need.role)"' <<<"$out") == "able:$one:write" && $(wk --json show "$(jq -r .job <<<"$out")" | jq -r .continues) == "$job" ]] || fail "continuing: $out"
expect 0 run show "$two"
[[ $out == *"goes on with the conversation of dispatch $one (job $job)"* ]] || fail "show names what goes on: $out"
heard "$two" "first second"
expect 4 run enqueue auto --prompt x --continue "$one"
[[ $err == *"continue dispatch $two"* ]] || fail "continue of an older turn: $err"
expect 4 run enqueue good --prompt x --continue "$two"
KOMBINAT_ACTOR=claude KOMBINAT_DATA="$root/var/modules/dispatcher" expect 7 "$root/dp" enqueue auto --prompt x --continue "$two"
# A continuing job that fails is not tried elsewhere; its conversation goes on from there.
expect 0 run --json enqueue auto --prompt boom --continue "$two"
three=$(jq -r .id <<<"$out")
expect 0 wk run --once
expect 0 run --json show "$three"
[[ $(jq -r '"\(.state):\(.attempts | length)"' <<<"$out") == failed:1 && $(jq -r .error <<<"$out") == *"belongs to this agent"* ]] || fail "a failed turn: $out"
# What the worker refuses is the caller's answer, and leaves nothing behind.
state=$root/var/modules/dispatcher
nothing() { # nothing DISPATCH WHY: continuing DISPATCH is refused with WHY
  cp "$state/dispatcher.json" "$root/before.json"
  local seen
  seen=$("$bin" --json log --action dispatcher --tail 200 | jq '[.[].id] | max')
  expect 4 run enqueue auto --prompt x --continue "$1"
  [[ $err == *"not queued: the worker refused able: "*"$2"* ]] || fail "refused continue: $err"
  cmp -s "$state/dispatcher.json" "$root/before.json" || fail "a refused continue changed the state"
  [[ $("$bin" --json log --action dispatcher --tail 200 | jq '[.[].id] | max') == "$seen" ]] || fail "a refused continue left an event"
  [[ ! -e $state/orders/$(jq .next_id "$root/before.json").txt ]] || fail "a refused continue left its work order"
}
nothing "$two" "went on with this conversation"
expect 0 run --json enqueue auto --prompt third --continue "$three"
four=$(jq -r .id <<<"$out")
heard "$four" "first second boom third"
rm -r "$HOME/.claude/projects"
nothing "$four" "is gone"

# In a directory: taken over with the conversation, and stamped again.
stamp() { "$bin" module run approvals -- approve "$(wk --json show "$1" | jq -r .approval)" >/dev/null || fail "approve job $1"; }
expect 0 run --json enqueue auto --prompt build --hint code --dir "$proj/app" --keep-session
one=$(jq -r .id <<<"$out")
stamp "$(jq -r .job <<<"$out")"
heard "$one" build
expect 0 run --json enqueue auto --prompt "once more" --continue "$one"
[[ $(jq -r '"\(.state):\(.agent):\(.dir):\(.need.needs)"' <<<"$out") == "pending_approval:coder:$proj/app:full" ]] || fail "continuing in a directory: $out"
stamp "$(jq -r .job <<<"$out")"
heard "$(jq -r .id <<<"$out")" "build once more"

# Capabilities: work that names one goes only to an agent registered for it at modules.capabilities. The real
# plugin answers when a checkout of the plugins is at hand (KOMBINAT_PLUGINS, or Kombinat-Plugins beside the
# core), a stand-in with the same answer otherwise.
able=${KOMBINAT_PLUGINS:-$mods/../../Kombinat-Plugins}/modules/capabilities
expect 5 run pick --can network
[[ $err == *"modules.capabilities"* ]] || fail "a capability without a module to ask: $err"
expect 5 run enqueue auto --prompt x --can network
for bad in 'No Name' '' 'network,' 'tools:cad' 'model:opus' 'conversation'; do expect 2 run pick --can "$bad"; done
[[ $err == *"--keep-session"* ]] || fail "a capability with a flag of its own: $err"
expect 0 run --json pick
plain=$(jq -S 'del(.notes)' <<<"$out")
gift() { printf '#!/bin/sh\necho "$*" >>"%s/asked"\n[ "$*" = "--json table" ] || exit 2\n%s\n' "$root" "$1" >"$gifts/src/cli.sh"; }
if [[ -f $able/module.json ]]; then
  who=capabilities
  cp -R "$able" "$root/modules/capabilities"
  "$bin" module enable capabilities >/dev/null 2>&1 || fail "enable capabilities"
  printf '[modules]\ngrants = ["worker:*", "fleet:*", "proposals:*", "schedule:*", "dispatcher:*", "capabilities:*"]\n' >"$root/config/core.toml"
  printf '[register]\nallow = ["good=network", "able=commands"]\n' >"$root/config/capabilities.toml"
  "$bin" module run capabilities -- table >/dev/null 2>&1 || fail "the real capabilities module does not answer"
else
  who=gifts
  gift 'cat <<J
{"agents": [{"agent": "good", "capabilities": [{"capability": "network", "may": true, "state": "declared", "why": "registered"}]},
 {"agent": "able", "capabilities": [{"capability": "network", "may": false, "state": "unknown", "why": "nobody registered it"},
  {"capability": "commands", "may": true, "state": "declared", "why": "registered"}]},
 {"agent": "claude", "capabilities": [{"capability": "network", "may": false, "state": "unknown", "why": "nobody registered it"}]}], "problems": []}
J'
fi
printf '[modules]\ncapabilities = "%s"\n' "$who" >"$root/config/dispatcher.toml"
expect 0 run --json pick
[[ $(jq -S 'del(.notes)' <<<"$out") == "$plain" ]] || fail "work that names no capability is picked as before: $out"
[[ ! -e $root/asked ]] || fail "it asked although the work names nothing"
expect 0 run --json pick --can network
pick=$out
[[ $(jq -r '"\(.pick.agent):\(.need.can | join(","))"' <<<"$pick") == good:network && $(jq -r .pick.reason <<<"$pick") == *", can network → "* ]] || fail "pick with a capability: $pick"
[[ $(why auto-able) == "not cleared for network"* && $(why auto-claude) == "not cleared for network"* ]] || fail "why not: $pick"
expect 4 run pick --can network --agent able
[[ $err == *": able: not cleared for network"* ]] || fail "a named agent is refused too: $err"
expect 4 run pick --can network,commands
[[ $err == *"good: not cleared for commands"* && $err == *"able: not cleared for network"* ]] || fail "nobody, by agent: $err"
expect 0 run --json enqueue auto --prompt "Look it up" --can network
[[ $(jq -r '"\(.status):\(.agent):\(.need.can[0])"' <<<"$out") == sent:good:network ]] || fail "enqueue with a capability: $out"
[[ $("$bin" --json log --action dispatcher.sent --tail 1 | jq -r '.[0].payload.need.can[0]') == network ]] || fail "the sent event names the capability"
id=$(jq -r .id <<<"$out")
expect 0 run show "$id"
[[ $out == *"needs none, can network"* ]] || fail "show names the capability: $out"
expect 0 run cancel "$id"
# A hint's own capabilities reach work whose caller knows nothing of them, such as the schedule's.
printf '[hints.write]\ncan = ["network"]\n' >>"$root/config/dispatcher.toml"
expect 0 run --json pick --hint write --can network
[[ $(jq -c '[.pick.agent, .need.role, .need.can]' <<<"$out") == '["good","write",["network"]]' ]] || fail "a hint's capability: $out"
expect 0 run --json pick --role write
[[ $(jq -r '.need | has("can")' <<<"$out") == false ]] || fail "a role has no hint: $out"
printf '[hints.write]\ncan = ["network"]\n' >"$root/config/dispatcher.toml"
expect 5 run list
[[ $err == *"hints.write.can"* ]] || fail "a hint's capability that nobody can check: $err"

# No answer is no yes: a missing, stopped, failing, senseless or slow module leaves the work with nobody.
unchecked() { # WHAT WHY
  expect 4 run --json pick --can network
  # shellcheck disable=SC2053 # the reason is a pattern
  [[ $err == *": network cannot be checked: "$2* ]] || fail "$1: $err"
  expect 0 run --json pick
  [[ $(jq -S 'del(.notes)' <<<"$out") == "$plain" ]] || fail "$1 changed work that names nothing: $out"
}
rm "$root/config/dispatcher.toml"
expect 0 run --json pick
plain=$(jq -S 'del(.notes)' <<<"$out")
printf '[modules]\ncapabilities = "nobody"\n' >"$root/config/dispatcher.toml"
unchecked "a missing module" "module bus: "
printf '[modules]\ncapabilities = "gifts"\n' >"$root/config/dispatcher.toml"
"$bin" module disable gifts >/dev/null 2>&1
unchecked "a stopped module" "module bus: "
"$bin" module enable gifts >/dev/null 2>&1
gift 'echo broken >&2; exit 1'
unchecked "a failing module" "gifts exited 1: broken"
gift 'echo no json'
unchecked "an answer that is no JSON" "gifts: bad JSON answer"
gift 'echo "{}"'
unchecked "an answer without agents" "gifts: its answer holds no agents"
gift 'echo "{\"agents\": [{\"agent\": \"good\", \"capabilities\": [{\"capability\": \"network\", \"may\": \"yes\"}]}]}"'
unchecked "a yes that is a word" "gifts: bad JSON answer"
gift 'exec sleep 20'
unchecked "a slow module" "module bus: "
gift 'echo "{\"agents\": []}"'
expect 4 run pick --can network
[[ $err == *"good: "*"not cleared for network"* || $err == *", good"*"not cleared for network"* ]] || fail "an agent the answer leaves out: $err"
gift 'echo broken >&2; exit 1'
expect 0 run --json enqueue auto --prompt "Look it up later" --can network
id=$(jq -r .id <<<"$out")
[[ $(jq -r '"\(.status):\(.attempts | length)"' <<<"$out") == waiting:0 && $(jq -r .reason <<<"$out") == *"network cannot be checked"* ]] || fail "work waits while nobody answers: $out"
printf '[modules]\ncapabilities = "%s"\n' "$who" >"$root/config/dispatcher.toml"
if [[ $who == gifts ]]; then
  gift 'echo "{\"agents\": [{\"agent\": \"good\", \"capabilities\": [{\"capability\": \"network\", \"may\": true}]}]}"'
fi
jq --argjson id "$id" '(.dispatches[] | select(.id == $id)).next_try = "2020-01-01T00:00:00Z"' "$state/dispatcher.json" >"$root/due.json"
cat "$root/due.json" >"$state/dispatcher.json"
expect 0 run tick
expect 0 run --json show "$id"
[[ $(jq -r '"\(.status):\(.agent)"' <<<"$out") == sent:good ]] || fail "and goes out once somebody does: $out"

# A task goes along with the work: the agent gets the caller's words, the task follows the job.
rm "$root/config/dispatcher.toml"
expect 0 "$bin" module run tasks -- --json add "Water the plants" --status planned
tid=$(jq -r .data.task.id <<<"$out")
expect 0 run --json enqueue good --prompt "My own words" --task "$tid"
[[ $(jq -r .status <<<"$out") == sent ]] || fail "work with a task: $out"
[[ $(wk --json show "$(jq -r .job <<<"$out")" | jq -r '"\(.task):\(.prompt)"') == "$tid:My own words" ]] || fail "the job of work with a task: $out"
[[ $("$bin" module run tasks -- --json show "$tid" | jq -r .data.task.status) == queued ]] || fail "the task of dispatched work must be queued"

# ---- a usage limit is no failure ------------------------------------------------------
# A fake claude: over a limit it says so on stdout and exits 1, as the real one does in print mode.
cat >"$root/fakebin/claude" <<'EOF'
#!/bin/sh
cat >/dev/null
. "$(dirname "$0")/claude.mode"
EOF
mode() { printf '%s\n' "$1" >"$root/fakebin/claude.mode"; }
pool() { # POOL: the one agent of the fleet; a pool nobody used before is a fresh allowance
  printf '[[agents]]\nname = "claude"\ndriver = "claude"\ntier = "read"\npool = "%s"\nmodels = ["sonnet", "opus"]\nefforts = ["low", "medium", "high", "xhigh"]\n' "$1" >"$root/config/fleet.toml"
}
reset=$(($(date +%s) + 7200))
reset=$((reset - reset % 60))
utc() { date -u -d "@$1" +%Y-%m-%dT%H:%M:%SZ; }
over="echo \"You've hit your session limit · resets $(LC_ALL=C date -u -d "@$reset" '+%-I:%M%P') (UTC)\"; exit 1"
due() { # ID: the dispatch may be tried again now
  jq --argjson id "$1" '(.dispatches[] | select(.id == $id)).next_try = "2020-01-01T00:00:00Z"' "$state/dispatcher.json" >"$root/due.json"
  cat "$root/due.json" >"$state/dispatcher.json"
}
printf '[retry]\nmax_attempts = 1\nmax_postpones = 0\n' >"$root/config/dispatcher.toml"
pool lim-a
mode "$over"
expect 0 run --json enqueue auto --prompt "Write it"
id=$(jq -r .id <<<"$out")
job=$(jq -r .job <<<"$out")
expect 0 wk run --once
[[ $(wk --json show "$job" | jq -r '"\(.state):\(.limit):\(.limit_until)"') == "failed:true:$(utc "$reset")" ]] || fail "a job over the limit: $(wk --json show "$job")"
expect 0 run --json show "$id"
[[ $(jq -r '"\(.status):\(.state):\(.postpones):\(.next_try):\(.attempts | length):\(.attempts[0].job_state)"' <<<"$out") == "waiting:queued:0:$(utc $((reset + 60))):1:limited" ]] || fail "work over the limit waits for the reset: $out"
[[ $(jq -r .error <<<"$out") == *"hit your session limit"* ]] || fail "the reason: $out"
expect 0 "$bin" module run fleet -- --json meter
[[ $(jq -r '.pools[] | select(.pool == "lim-a") | "\(.state):\(.cooldown_until)"' <<<"$out") == "out:$(utc "$reset")" ]] || fail "the pool rests until the reset: $out"
expect 0 "$bin" module run fleet -- --json stats
[[ $(jq -r '.agents[] | select(.agent == "claude") | "\(.failed):\(.limited)"' <<<"$out") == 0:1 ]] || fail "a limit is no failure of the agent: $out"
# other work waits for the same reset, and a look too early changes nothing
expect 0 run --json enqueue auto --prompt "Write this too"
[[ $(jq -r '"\(.status):\(.postpones):\(.next_try)"' <<<"$out") == "waiting:0:$(utc $((reset + 60)))" ]] || fail "new work waits for the reset: $out"
expect 0 run cancel "$(jq -r .id <<<"$out")"
due "$id"
expect 0 run --json show "$id"
[[ $(jq -r '"\(.status):\(.postpones):\(.attempts | length)"' <<<"$out") == waiting:0:1 ]] || fail "still over the limit: $out"
# after the reset the same agent does it, with its one try unused
pool lim-b
mode 'echo written'
due "$id"
expect 0 run tick
expect 0 wk run --once
expect 0 run --json show "$id"
[[ $(jq -r '"\(.status):\(.agent):\(.attempts | length)"' <<<"$out") == "done:claude:2" ]] || fail "after the reset: $out"
[[ $("$bin" --json log --action dispatcher.sent --tail 1 | jq -r '.[0].payload.attempt') == 1 ]] || fail "the limit used up a try"
# an agent the caller named waits too, and a limit without a reset time does not wait for ever
mode 'echo "Credit balance is too low"; exit 1'
expect 0 run --json enqueue claude --prompt "By name"
id=$(jq -r .id <<<"$out")
expect 0 wk run --once
expect 0 run --json show "$id"
[[ $(jq -r '"\(.status):\(.reason | startswith("blocked: a usage limit"))"' <<<"$out") == failed:true ]] || fail "no reset time and no waits allowed: $out"
printf '[retry]\nmax_attempts = 1\nmax_postpones = 3\n' >"$root/config/dispatcher.toml"
pool lim-c
expect 0 run --json enqueue claude --prompt "By name"
id=$(jq -r .id <<<"$out")
expect 0 wk run --once
expect 0 run --json show "$id"
[[ $(jq -r '"\(.status):\(.attempts[0].job_state):\(.attempts[0].limit_guess)"' <<<"$out") == waiting:limited:true ]] || fail "a named agent waits: $out"
expect 0 run cancel "$id"
# a limit of one model leaves the others: the work goes on with another model at once
pool lim-d
mode "case \"\$*\" in *sonnet*) echo \"You've hit your Sonnet limit · resets $(LC_ALL=C date -u -d "@$reset" '+%-I:%M%P') (UTC)\"; exit 1 ;; esac; echo written"
expect 0 run --json enqueue auto --prompt "Write it"
id=$(jq -r .id <<<"$out")
[[ $(jq -r '.attempts[0].entry' <<<"$out") == claude-sonnet-* ]] || fail "the first pick is a Sonnet: $out"
expect 0 wk run --once
expect 0 run --json show "$id"
[[ $(jq -r '"\(.status):\(.attempts[-1].params.model)"' <<<"$out") == sent:opus ]] || fail "Opus goes on while Sonnet is out: $out"
expect 0 wk run --once
expect 0 run --json show "$id"
[[ $(jq -r .status <<<"$out") == "done" ]] || fail "done by Opus: $out"
# an answer that speaks of limits is an answer
pool lim-e
mode "echo \"You've hit your session limit · resets 3pm\"; exit 0"
expect 0 run --json enqueue auto --prompt "What does it say?"
id=$(jq -r .id <<<"$out")
expect 0 wk run --once
expect 0 run --json show "$id"
[[ $(jq -r .status <<<"$out") == "done" ]] || fail "an answer about limits: $out"

# After an ordinary failure the same agent may try once more, with a stronger entry only.
rm "$root/config/dispatcher.toml"
pool lim-f
mode 'case "$*" in *medium*) echo boom >&2; exit 3 ;; esac; echo written'
expect 0 run --json enqueue auto --prompt "Write it"
id=$(jq -r .id <<<"$out")
[[ $(jq -r '.attempts[0].entry' <<<"$out") == claude-sonnet-medium ]] || fail "the first try: $out"
expect 0 wk run --once
expect 0 run --json show "$id"
[[ $(jq -r '"\(.status):\(.agent):\(.attempts[0].job_state):\(.attempts[1].entry_tier)"' <<<"$out") == sent:claude:failed:4 ]] || fail "a stronger entry of the same agent: $out"
expect 0 wk run --once
expect 0 run --json show "$id"
[[ $(jq -r .status <<<"$out") == "done" ]] || fail "the stronger try: $out"
# a model the caller fixed stays the same whatever the entry, so there is nothing stronger to try
mode 'echo boom >&2; exit 3'
expect 0 run --json enqueue auto --prompt "Write it" --model sonnet
id=$(jq -r .id <<<"$out")
expect 0 wk run --once
expect 0 run --json show "$id"
[[ $(jq -r '"\(.status):\(.attempts | length)"' <<<"$out") == waiting:1 && $(jq -r .reason <<<"$out") == *"already failed this work"* ]] || fail "a fixed model: $out"

# ---- research goes to an agent that reads, never to one without tools ------------------
mode 'printf "%s|" "$@"'
pool lim-g
expect 4 run pick --hint research
[[ $err == *"tools none, the work needs read"* ]] || fail "a Claude without tools reads nothing: $err"
printf '[[agents]]\nname = "claude-look"\ndriver = "claude"\naccess = "look"\ntier = "read"\nmodels = ["sonnet"]\nefforts = ["medium"]\n' >>"$root/config/fleet.toml"
expect 0 run --json enqueue auto --hint research --prompt "Look it up"
[[ $(jq -r '"\(.agent):\(.attempts[0].entry)"' <<<"$out") == claude-look:claude-look-sonnet-medium ]] || fail "research: $out"
job=$(jq -r .job <<<"$out")
expect 0 wk run --once
[[ $(wk output "$job") == *"|--restricted|"*"|--tools|WebSearch,WebFetch|"* ]] || fail "the reader's flags: $(wk output "$job")"
expect 0 run --json pick --hint write
[[ $(jq -r .pick.agent <<<"$out") == claude ]] || fail "writing needs no reader: $out"
expect 2 wk enqueue claude-look --prompt x --dir "$proj"

echo "✓ dispatcher (capabilities: $([[ $who == gifts ]] && echo "a stand-in" || echo "the real module"))"
