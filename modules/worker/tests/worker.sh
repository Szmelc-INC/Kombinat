#!/usr/bin/env bash
# Worker tests: standalone, then the mesh with the tasks and approvals modules
# (gate, claim, task sync), limits, cancel, abandoned jobs and the supervised
# loop under kombinat serve. Run by `make modules-test` with KOMBINAT_BIN set
# to the built core; the throwaway server binds 127.0.0.1 only.
set -euo pipefail
here=$(cd "$(dirname "$0")/.." && pwd)
mods=$(cd "$here/.." && pwd)
bin=${KOMBINAT_BIN:?KOMBINAT_BIN must point at the built kombinat binary}
root=$(mktemp -d)
proj=$(mktemp -d) # a human's projects, outside the Kombinat root
server_pid=""
cleanup() {
  if [[ -n $server_pid ]]; then kill "$server_pid" 2>/dev/null || true; fi
  rm -rf "$root" "$proj"
}
trap cleanup EXIT
export KOMBINAT_ROOT=$root NO_COLOR=1
unset KOMBINAT_DATA KOMBINAT_EVENTS KOMBINAT_CONFIG KOMBINAT_BUS
fail() {
  printf '✗ worker: %s\n' "$*" >&2
  if [[ -f $root/serve.log ]]; then sed 's/^/   serve: /' "$root/serve.log" >&2; fi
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

# ---- standalone ----------------------------------------------------------------------
(cd "$here" && CGO_ENABLED=0 go build -o "$root/wk" ./src/cli)
expect 0 "$root/wk" help
expect 5 "$root/wk" list
mkdir -p "$root/sa"
agents='{"agents": [{"name": "echo", "command": ["cat"], "tier": "read"}, {"name": "gated", "command": ["cat"], "tier": "exec"}]}'
sa() { KOMBINAT_DATA="$root/sa" KOMBINAT_CONFIG=$agents "$root/wk" "$@"; }
expect 3 sa enqueue nobody --prompt hi
expect 2 sa enqueue echo --prompt '   '
expect 2 sa enqueue echo
expect 5 sa enqueue gated --prompt hi
[[ $err == *"modules.call"* ]] || fail "a gated tier without a bus must name the grant: $err"
expect 0 sa enqueue echo --prompt 'hello api_key=SECRETVALUE'
[[ $out == *"[redacted]"* && $out != *SECRETVALUE* ]] || fail "the title must be redacted: $out"
expect 0 sa run --once
expect 0 sa output 1
[[ $out == "hello api_key=[redacted]" ]] || fail "standalone answer: $out"
# a finished job once more is a new job with the same request; one that is not finished is not
expect 0 sa --json retry 1
[[ $(jq -r '"\(.id):\(.agent):\(.state):\(.title)"' <<<"$out") == "2:echo:queued:hello api_key=[redacted]" ]] || fail "retry: $out"
expect 4 sa retry 2
expect 3 sa retry 9
expect 0 sa --json status
[[ $(jq -c '[.waiting[] | [.id, .code]]' <<<"$out") == '[[2,"nobody"]]' ]] || fail "why a job waits: $out"
# the computer's rules follow the prompt of an agent that can write, not of one that only reads
mkdir -p "$root/sr"
ruled='{"agents": [{"name": "echo", "command": ["cat"], "tier": "read"}, {"name": "scribe", "command": ["cat"], "tier": "write"}], "prompt": {"rules": "Keep work files in _work."}, "queue": {"prompt_max_bytes": 80}}'
sr() { KOMBINAT_DATA="$root/sr" KOMBINAT_CONFIG=$ruled "$root/wk" "$@"; }
expect 0 sr enqueue scribe --prompt 'draw it'
expect 0 sr enqueue echo --prompt 'draw it'
expect 2 sr enqueue scribe --prompt "$(printf 'x%.0s' {1..60})"
[[ $err == *"prompt.rules"* ]] || fail "a prompt too long with the rules must say so: $err"
expect 0 sr run --once
expect 0 sr output 1
[[ $out == $'draw it\n\n--- rules of this computer ---\nKeep work files in _work.' ]] || fail "rules for a writer: $out"
expect 0 sr --json show 1
[[ $(jq -r .title <<<"$out") == "draw it" ]] || fail "the rules must not change the title: $out"
expect 0 sr output 2
[[ $out == "draw it" ]] || fail "no rules for a reader: $out"
expect 5 env KOMBINAT_CONFIG="{\"prompt\": {\"rules\": \"$(printf 'r%.0s' {1..4001})\"}}" KOMBINAT_DATA="$root/sr" "$root/wk" list
expect 0 sa run --once
expect 0 sa output 2
[[ $out == "hello api_key=[redacted]" ]] || fail "retried answer: $out"
# what a job may name: here the worker's own list, and no directory
expect 0 sa --json registry
[[ $(jq -c '[.source, [.agents[] | [.name, .tier, .gated, .found]], .workdir.roots, .workdir.dirs]' <<<"$out") == '["worker",[["echo","read",false,true],["gated","exec",true,true]],[],[]]' ]] || fail "registry: $out"
expect 5 env KOMBINAT_CONFIG='{"agents": [{"name": "x", "command": ["cat"], "tier": "read", "pass_env": ["GITHUB_TOKEN"]}]}' KOMBINAT_DATA="$root/sa" "$root/wk" list
expect 5 env KOMBINAT_CONFIG='{"limits": {"max_parallel": 0}}' KOMBINAT_DATA="$root/sa" "$root/wk" list

# ---- mesh: worker, tasks and approvals ---------------------------------------------
mkdir -p "$root/modules" "$root/config"
for m in worker tasks approvals; do cp -R "$mods/$m" "$root/modules/$m"; done
core_cfg=$("$bin" --json config show worker)
for k in limits run queue gate tasks redact fleet sessions projects page prompt workdir tools agents; do
  diff <(jq -S ".$k" <<<"$core_cfg") <("$root/wk" config | jq -S ".$k") >/dev/null || fail "config.default.toml and the Go defaults disagree on $k"
done
cat >"$root/config/worker.toml" <<'EOF'
[limits]
max_parallel = 4
per_agent = 1
[run]
poll_ms = 100
[[agents]]
name = "echo"
command = ["cat"]
tier = "read"
[[agents]]
name = "shout"
command = ["tr", "a-z", "A-Z"]
tier = "exec"
[[agents]]
name = "broken"
command = ["sh", "-c", "echo 'boom password=hunter2' >&2; exit 3"]
tier = "read"
[[agents]]
name = "nap"
command = ["sh", "-c", "sleep 1; cat"]
tier = "read"
[[agents]]
name = "slow"
command = ["sleep", "30"]
tier = "read"
timeout_seconds = 1
[[agents]]
name = "hang"
command = ["sleep", "30"]
tier = "read"
[[agents]]
name = "env"
command = ["env"]
tier = "read"
pass_env = ["WK_BOTH", "WK_AGENT_ONLY", "WK_UNSET"]
EOF
"$bin" module check >/dev/null 2>&1 || fail "module check: $("$bin" module check 2>&1)"
for m in worker tasks approvals; do "$bin" module enable "$m" >/dev/null 2>&1; done

expect 5 run enqueue shout --prompt hi
[[ $err == *"modules.call"* ]] || fail "ungranted gate: $err"
printf '[modules]\ngrants = ["worker:*"]\n[runtime]\npass_env = ["WK_BOTH", "WK_CORE_ONLY", "WK_UNSET"]\n' >"$root/config/core.toml"

expect 0 run agents
[[ $out == *"shout"*"exec (approval)"* ]] || fail "agents: $out"

# a read job: answer stored, events carry its hash only
expect 0 run --json enqueue echo --prompt 'plain words'
[[ $(jq -r .state <<<"$out") == queued ]] || fail "read job state: $out"
expect 0 run run --once
expect 0 run output 1
[[ $out == "plain words" ]] || fail "answer: $out"
log=$("$bin" --json log --action worker --subject job/1)
[[ $(jq -r '[.[].action] | join(",")' <<<"$log") == "worker.enqueued,worker.started,worker.done" ]] || fail "events of job 1: $log"
[[ $(jq -r '.[-1].payload.output_sha256' <<<"$log") == "$(printf 'plain words' | sha256sum | cut -d' ' -f1)" ]] || fail "done event hash: $log"
if grep -q 'plain words' <<<"$(jq -c '[.[] | select(.action == "worker.done")]' <<<"$log")"; then fail "the answer leaked into an event"; fi

# the adapter's environment is minimal: a variable needs the core's list and the agent's
export WK_BOTH=b1 WK_AGENT_ONLY=a1 WK_CORE_ONLY=c1
expect 0 run enqueue env --prompt x
expect 0 run run --once
unset WK_BOTH WK_AGENT_ONLY WK_CORE_ONLY
expect 0 run output 2
[[ $out == *KOMBINAT_JOB=2* && $out == *KOMBINAT_WORKDIR=* ]] || fail "adapter env: $out"
[[ $(grep '^WK_' <<<"$out") == WK_BOTH=b1 ]] || fail "pass_env: $(grep '^WK_' <<<"$out")"
[[ $(job 2 'notes[0]') == *"without WK_AGENT_ONLY, WK_UNSET:"*runtime.pass_env* && $(job 1 notes) == null ]] || fail "missing variables must be noted: $(run --json show 2)"
if grep -Eq '^KOMBINAT_(CONFIG|BUS|DATA|EVENTS|ACTOR)=' <<<"$out"; then fail "core variables reached the adapter: $out"; fi
wd=$(grep '^KOMBINAT_WORKDIR=' <<<"$out" | cut -d= -f2-)
[[ ! -e $wd ]] || fail "work dir $wd must be removed"
got=$("$bin" --json log --tail 100)
if grep -q 'KOMBINAT_WORKDIR=' <<<"$got"; then fail "a printed answer reached the log (log_stdout)"; fi

# failure: exit code, redacted stderr tail
expect 0 run enqueue broken --prompt x
expect 0 run run --once
[[ $(job 3 state) == failed && $(job 3 exit_code) == 3 ]] || fail "broken job: $(run --json show 3)"
[[ $(job 3 error) == *"code 3"*"[redacted]"* && $(job 3 stderr_tail) != *hunter2* ]] || fail "broken job error: $(run --json show 3)"

# timeout kills the group
expect 0 run enqueue slow --prompt x
expect 0 run run --once
[[ $(job 4 error) == "time limit exceeded (1 s)" ]] || fail "timeout: $(run --json show 4)"

# the gate: exec waits for a stamp, the claim spends it
expect 0 run --json enqueue shout --prompt 'make me loud'
[[ $(jq -r .state <<<"$out") == pending_approval ]] || fail "gated job: $out"
ap=$(jq -r .approval <<<"$out")
expect 0 run run --once
[[ $(job 5 state) == pending_approval ]] || fail "a gated job ran without a stamp"
expect 0 "$bin" module run approvals -- approve "$ap"
expect 0 run run --once
[[ $(job 5 state) == "done" ]] || fail "stamped job: $(run --json show 5)"
expect 0 run output 5
[[ $out == "MAKE ME LOUD" ]] || fail "stamped answer: $out"
[[ $("$bin" module run approvals -- --json show "$ap" | jq -r .data.request.state) == claimed ]] || fail "the approval must be claimed"
expect 0 run --json enqueue shout --prompt 'no'
ap=$(jq -r .approval <<<"$out")
expect 0 "$bin" module run approvals -- reject "$ap" --reason 'not now'
expect 0 run run --once
[[ $(job 6 state) == cancelled && $(job 6 error) == *rejected* ]] || fail "rejected job: $(run --json show 6)"

# tasks: prompt from the task, status follows the job, one active job per task
expect 0 "$bin" module run tasks -- --json add 'Say hi' --status planned
tid=$(jq -r .data.task.id <<<"$out")
expect 0 run enqueue nap --task "$tid"
[[ $("$bin" module run tasks -- --json show "$tid" | jq -r .data.task.status) == queued ]] || fail "task must be queued"
expect 4 run enqueue echo --task "$tid"
expect 3 run enqueue echo --task 999
expect 0 run run --once
[[ $("$bin" module run tasks -- --json show "$tid" | jq -r .data.task.status) == "done" ]] || fail "task must be done"
expect 0 run output 7
[[ $out == *"# Task"*"Say hi"* ]] || fail "task prompt: $out"

# limits: per_agent 1 runs two nap jobs one after the other
expect 0 run enqueue nap --prompt one
expect 0 run enqueue nap --prompt two
expect 0 run enqueue echo --prompt three --priority 5
expect 0 run status
[[ $out == *"job 9 (nap): agent nap runs"* ]] || fail "status must say why job 9 waits: $out"
expect 0 run run --once
order=$("$bin" --json log --action worker --tail 50 | jq -r '[.[] | select(.subject == "job/8" or .subject == "job/9" or .subject == "job/10") | select(.action == "worker.started" or .action == "worker.done") | "\(.action | ltrimstr("worker."))-\(.subject | ltrimstr("job/"))"] | join(" ")')
[[ $order == "started-10 started-8 "* ]] || fail "priority must start job 10 first: $order"
[[ $order == *"done-8"*"started-9"* ]] || fail "per_agent must start job 9 after job 8 ended: $order"

# cancel: a queued job at once; a finished one is a conflict
expect 0 run enqueue echo --prompt later
expect 0 run cancel 11 --reason 'changed my mind'
[[ $(job 11 state) == cancelled && $(job 11 error) == *"changed my mind"* ]] || fail "cancel: $(run --json show 11)"
expect 4 run cancel 1
expect 3 run show 99

# abandoned: a running job of a dead worker fails; one of a live worker stays
data=$root/var/modules/worker
expect 0 run enqueue echo --prompt orphan
expect 0 run enqueue echo --prompt kept
jq '(.jobs[] | select(.id == 12)) |= (.state = "running" | .worker = "w-dead")
  | (.jobs[] | select(.id == 13)) |= (.state = "running" | .worker = "w-live")' "$data/jobs.json" >"$data/jobs.json.new"
mv "$data/jobs.json.new" "$data/jobs.json"
touch "$data/run/w-live.alive"
expect 0 run run --once
[[ $(job 12 state) == failed && $(job 12 error) == *"abandoned: worker w-dead"* ]] || fail "abandoned: $(run --json show 12)"
[[ $(job 13 state) == running ]] || fail "a live worker's job was touched: $(run --json show 13)"
"$bin" --json log --action worker.failed --subject job/12 | jq -e '.[-1].payload.abandoned == true' >/dev/null || fail "abandoned event"
rm "$data/run/w-live.alive"

# ---- the supervised loop under kombinat serve --------------------------------------
printf '[api]\nport = 0\n' >"$root/config/core.local.toml"
"$bin" serve >"$root/serve.log" 2>&1 &
server_pid=$!
for ((step = 0; step < 100; step++)); do
  [[ -s $root/var/run/api.json ]] && break
  kill -0 "$server_pid" 2>/dev/null || fail "server exited early"
  sleep 0.1
done
expect 0 run --json enqueue shout --prompt 'from the loop'
ap=$(jq -r .approval <<<"$out")
expect 0 "$bin" module run approvals -- approve "$ap"
for ((step = 0; step < 100; step++)); do
  [[ $(job 14 state) == "done" ]] && break
  sleep 0.1
done
[[ $(job 14 state) == "done" ]] || fail "the supervised worker did not run job 14: $(run --json show 14); $(cat "$root/var/log/modules/worker.log" 2>/dev/null)"
[[ $(job 14 worker) =~ ^w[0-9]+-[0-9a-f]{8}$ ]] || fail "worker name: $(job 14 worker)"
expect 0 run status
[[ $out == "workers: w"* ]] || fail "status must list the live worker: $out"
expect 0 run enqueue hang --prompt x
for ((step = 0; step < 50; step++)); do
  [[ $(job 15 state) == running ]] && break
  sleep 0.1
done
expect 0 run cancel 15
for ((step = 0; step < 50; step++)); do
  [[ $(job 15 state) == cancelled ]] && break
  sleep 0.1
done
[[ $(job 15 state) == cancelled && $(job 15 error) == "stopped by cli" ]] || fail "cancel of a running job: $(run --json show 15)"
kill -TERM "$server_pid"
wait "$server_pid" || fail "server exited non-zero on SIGTERM"
server_pid=""

# ---- the fleet registry: snapshots, per-job values, a chosen directory ----------------
# Until now no fleet module was installed, so every agent came from the worker's list.
cp -R "$mods/fleet" "$root/modules/fleet"
"$bin" module enable fleet >/dev/null 2>&1 || fail "enable fleet"
printf '[modules]\ngrants = ["worker:*", "fleet:*"]\n' >"$root/config/core.toml"
mkdir -p "$root/fakebin" "$proj/app"
proj=$(cd "$proj" && pwd -P)
echo mine >"$proj/app/keep.txt"
# a fake claude: leaves a file and answers with where it ran and its flags
cat >"$root/fakebin/claude" <<'EOF'
#!/bin/sh
cat >/dev/null
echo made >made.txt
printf '%s|' "$(pwd)" "$@"
EOF
chmod 755 "$root/fakebin/claude"
export PATH="$root/fakebin:$PATH"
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
name = "plain"
driver = "echo"
tier = "read"
EOF
printf '[workdir]\nroots = ["%s"]\n[gate]\ntiers = []\n' "$proj" >"$root/config/worker.local.toml"

expect 0 run --json enqueue plain --prompt 'from the registry'
fid=$(jq -r .id <<<"$out")
[[ $(jq -r .source <<<"$out") == fleet:config && $(jq -r '.command[0]' <<<"$out") == */fleet/adapters/echo.sh ]] || fail "fleet agent snapshot: $out"
expect 0 run run --once
[[ $(job "$fid" state) == "done" && $(run output "$fid") == "from the registry" ]] || fail "fleet agent run: $(run --json show "$fid")"
expect 3 run enqueue nobody --prompt hi
[[ $err == *"fleet registry"* ]] || fail "the fleet's not-found is final: $err"
expect 3 run enqueue shout --prompt hi # only in the worker's list: the fleet answered, so it is not used
# a disabled fleet cannot answer: the worker's own list stands in
"$bin" module disable fleet >/dev/null 2>&1 || fail "disable fleet"
expect 0 run --json enqueue echo --prompt 'own list'
[[ $(jq -r .source <<<"$out") == worker && $err == *"did not answer"* ]] || fail "fallback with the fleet disabled: $out; $err"
expect 0 run cancel "$(jq -r .id <<<"$out")"
"$bin" module enable fleet >/dev/null 2>&1 || fail "enable fleet"
expect 2 run enqueue coder --prompt x --model haiku
[[ $err == *"allowed: opus"* ]] || fail "model allow-list: $err"
expect 2 run enqueue plain --prompt x --model opus
expect 2 run enqueue plain --prompt x --dir "$proj/app"
expect 5 run enqueue coder --prompt x --dir "$root"
expect 5 run enqueue coder --prompt x --dir /
expect 2 run enqueue coder --prompt x --dir app

# gate.tiers is empty, yet a job in a chosen directory waits for a stamp
ln -s "$proj/app" "$proj/link"
expect 0 run --json enqueue coder --prompt 'build it' --model opus --effort high --dir "$proj/link"
cid=$(jq -r .id <<<"$out")
ap=$(jq -r .approval <<<"$out")
[[ $(jq -r .state <<<"$out") == pending_approval && $(jq -r .dir <<<"$out") == "$proj/app" ]] || fail "dir job: $out"
[[ $(jq -c '.command[1:]' <<<"$out") == '["--access","full","--model","opus","--effort","high"]' ]] || fail "one flag each: $out"
detail=$("$bin" module run approvals -- --json show "$ap" | jq -r .data.request.detail)
[[ $detail == *"directory: $proj/app"* && $detail == *'"--model","opus"'* ]] || fail "the stamp must show the directory and command: $detail"
# a later change in the fleet changes nothing that was stamped
sed -i 's/models = \["opus"\]/models = ["haiku"]/; s/model = "sonnet"/model = "haiku"/' "$root/config/fleet.toml"
expect 0 "$bin" module run approvals -- approve "$ap"
expect 0 run run --once
[[ $(job "$cid" state) == "done" ]] || fail "dir job: $(run --json show "$cid")"
[[ $(run output "$cid") == "$proj/app|-p|--strict-mcp-config|--no-session-persistence|--dangerously-skip-permissions|--model|opus|--effort|high|" ]] || fail "dir job ran as: $(run output "$cid")"
[[ $(cat "$proj/app/keep.txt") == mine && -f $proj/app/made.txt ]] || fail "the chosen directory must stay as the agent left it"
# the registry offers the fleet's agents and only directories --dir would take
expect 0 run --json registry
[[ $(jq -c '[.source, [.agents[] | [.name, .access, .found]], .workdir.allowed, .workdir.dirs]' <<<"$out") == "[\"fleet\",[[\"coder\",\"full\",true],[\"plain\",\"read\",true]],true,[\"$proj\",\"$proj/app\"]]" ]] || fail "registry: $out"
# a retry in a directory waits for a stamp of its own
sed -i 's/models = \["haiku"\]/models = ["opus"]/' "$root/config/fleet.toml"
expect 0 run --json retry "$cid"
[[ $(jq -r '"\(.state):\(.dir):\(.model):\(.effort)"' <<<"$out") == "pending_approval:$proj/app:opus:high" && $(jq -r .approval <<<"$out") != "$ap" ]] || fail "retry in a directory: $out"
expect 0 run cancel "$(jq -r .id <<<"$out")"
pl=$("$bin" --json log --action worker.enqueued | jq -c --argjson id "$cid" 'map(select(.payload.job == $id))[0].payload')
[[ $(jq -r '"\(.dir):\(.model):\(.source)"' <<<"$pl") == "$proj/app:opus:fleet:config" ]] || fail "enqueued payload: $pl"
# a directory swapped after the stamp is refused at claim
expect 0 run --json enqueue coder --prompt again --dir "$proj/link"
sid=$(jq -r .id <<<"$out")
expect 0 "$bin" module run approvals -- approve "$(jq -r .approval <<<"$out")"
mkdir "$proj/other"
mv "$proj/app" "$proj/app.old"
ln -s "$proj/other" "$proj/app"
expect 0 run run --once
[[ $(job "$sid" state) == failed && $(job "$sid" error) == *"changed since the job was queued"* ]] || fail "swapped dir: $(run --json show "$sid")"
[[ ! -e $proj/other/made.txt ]] || fail "the swapped directory was used"

# ---- sets of MCP servers ---------------------------------------------------------------
# A home of its own: the fake claude below saves conversations there, like the real one.
GOCACHE=$(go env GOCACHE)
export GOCACHE HOME=$root/home
mkdir -p "$HOME"
cat >"$root/fakebin/claude" <<'EOF'
#!/bin/sh
said=$(cat)
for a in "$@"; do
  case $prev in
    --session-id) saved=$HOME/.claude/projects/here/$a.jsonl; mkdir -p "${saved%/*}"; [ ! -e "$saved" ] || exit 8; : >"$saved" ;;
    --resume) saved=$HOME/.claude/projects/here/$a.jsonl; [ -s "$saved" ] || exit 9 ;;
  esac
  prev=$a
done
[ -z "$saved" ] || printf '%s\n' "$said" >>"$saved"
printf '%s|' "$(pwd)" "$@"
[ -z "$saved" ] || printf 'heard: %s' "$(tr '\n' ' ' <"$saved")"

EOF
cat >>"$root/config/fleet.toml" <<'EOF'
[[agents]]
name = "reader"
driver = "claude"
tier = "read"
EOF
cat >>"$root/config/worker.local.toml" <<'EOF'
[[tools.servers]]
set = "cad"
name = "modeller"
command = ["cat", "--stdio"]
env = ["MODELLER_HOST=localhost"]
[[tools.servers]]
set = "cad"
name = "viewer"
url = "http://127.0.0.1:9/mcp"
EOF
approve() { expect 0 "$bin" module run approvals -- approve "$1"; }
ran() { # ran ID: one turn, after which the job must be done; out is its answer
  expect 0 run run --once
  [[ $(job "$1" state) == "done" ]] || fail "job $1: $(run --json show "$1")"
  expect 0 run output "$1"
}

# a job that names no set gets no servers and saves nothing, as before
expect 0 run --json enqueue reader --prompt hi
rid=$(jq -r .id <<<"$out")
[[ $(jq -r '"\(.state):\(.tier):\(.tools):\(.session)"' <<<"$out") == queued:read:null:null ]] || fail "plain job: $out"
ran "$rid"
[[ $out == *'|-p|--strict-mcp-config|--no-session-persistence|--restricted|--tools||' ]] || fail "plain job ran as: $out"
expect 2 run enqueue reader --prompt x --tools nope
[[ $err == *"configured: cad"* ]] || fail "unknown set: $err"
expect 2 run enqueue plain --prompt x --tools cad
[[ $err == *"cannot take MCP servers"* ]] || fail "driver without tools: $err"

# with a set the job is exec and waits for a stamp, though gate.tiers is empty
expect 0 run --json enqueue reader --prompt 'draw it' --tools cad
rid=$(jq -r .id <<<"$out")
ap=$(jq -r .approval <<<"$out")
[[ $(jq -r '"\(.state):\(.tier):\(.tools)"' <<<"$out") == pending_approval:exec:cad ]] || fail "tools job: $out"
req=$("$bin" module run approvals -- --json show "$ap" | jq -c .data.request)
[[ $req == *"with tools cad"* ]] || fail "the stamp's title must name the set: $req"
detail=$(jq -r .detail <<<"$req")
[[ $detail == *"tools: set cad"*'modeller: runs ["cat","--stdio"] with ["MODELLER_HOST=localhost"]'*"viewer: http://127.0.0.1:9/mcp"* ]] || fail "the stamp must show the servers: $detail"
# a later change of the set changes nothing that was stamped
sed -i 's/--stdio/--changed/' "$root/config/worker.local.toml"
approve "$ap"
ran "$rid"
[[ $out == *'|--mcp-config|{"mcpServers":{"modeller":{"type":"stdio","command":"cat","args":["--stdio"]'*'|--tools||--allowedTools|mcp__modeller,mcp__viewer|' ]] || fail "tools job ran as: $out"

# ---- continuing a conversation ---------------------------------------------------------
expect 2 run enqueue plain --prompt x --keep-session
expect 0 run --json enqueue reader --prompt first --keep-session
one=$(jq -r .id <<<"$out")
sess=$(jq -r .session <<<"$out")
expect 4 run enqueue reader --prompt x --continue "$one"
[[ $err == *"not finished"* ]] || fail "continue of a queued job: $err"
ran "$one"
[[ $out == *"/sessions/$sess|"*"|--session-id|$sess|"*"heard: first" ]] || fail "kept job ran as: $out"
where=${out%%|*}
expect 4 run enqueue coder --prompt x --continue "$one"
[[ $err == *"ran agent reader"* ]] || fail "continue with another agent: $err"
expect 4 run enqueue reader --prompt x --continue "$rid"
[[ $err == *"kept no conversation"* ]] || fail "continue of a job that kept nothing: $err"
expect 3 run enqueue reader --prompt x --continue 999
expect 4 env KOMBINAT_ACTOR=module:x KOMBINAT_DATA="$data" KOMBINAT_CONFIG="$(jq -nc '{fleet: {module: ""}, agents: [{name: "reader", command: ["cat"], tier: "read"}]}')" "$root/wk" enqueue reader --prompt x --continue "$one"
[[ $err == *"only its requester"* ]] || fail "continue by another requester: $err"
expect 0 run --json enqueue reader --prompt second --continue "$one"
two=$(jq -r .id <<<"$out")
[[ $(jq -r '"\(.session):\(.continues)"' <<<"$out") == "$sess:$one" ]] || fail "continuing job: $out"
ran "$two"
[[ $out == "$where|"*"|--resume|$sess|"*"heard: first second" ]] || fail "continuing job ran as: $out"
# a retry of a turn that ran goes on from it, never from the older one
expect 0 run --json retry "$two"
[[ $(jq -r '"\(.session):\(.continues)"' <<<"$out") == "$sess:$two" ]] || fail "retry of a continuing job: $out"
expect 0 run cancel "$(jq -r .id <<<"$out")"
expect 4 run enqueue reader --prompt x --continue "$one"
[[ $err == *"continue job $two"* ]] || fail "continue of an older turn: $err"
# a stamped one says that its directory is not empty
expect 0 run --json enqueue reader --prompt x --continue "$two" --tools cad
detail=$("$bin" module run approvals -- --json show "$(jq -r .approval <<<"$out")" | jq -r .data.request.detail)
[[ $detail == *"directory: the one job $two ran in"* ]] || fail "the stamp must show the shared directory: $detail"
expect 0 run cancel "$(jq -r .id <<<"$out")"
# the conversation goes away: before the start the job fails, later enqueue refuses
expect 0 run --json enqueue reader --prompt third --continue "$two"
three=$(jq -r .id <<<"$out")
rm "$HOME/.claude/projects/here/$sess.jsonl"
expect 0 run run --once
[[ $(job "$three" state) == failed && $(job "$three" error) == *"is gone"* ]] || fail "a conversation gone before the start: $(run --json show "$three")"
expect 4 run enqueue reader --prompt x --continue "$three"
[[ $err == *"is gone"* ]] || fail "a conversation that is gone: $err"

# in a chosen directory: taken over from the job, stamped again, refused once it changed
expect 0 run --json enqueue coder --prompt build --dir "$proj/other" --keep-session
one=$(jq -r .id <<<"$out")
approve "$(jq -r .approval <<<"$out")"
ran "$one"
expect 0 run --json enqueue coder --prompt 'once more' --continue "$one"
two=$(jq -r .id <<<"$out")
ap=$(jq -r .approval <<<"$out")
[[ $(jq -r '"\(.state):\(.dir)"' <<<"$out") == "pending_approval:$proj/other" ]] || fail "continuing in a directory: $out"
detail=$("$bin" module run approvals -- --json show "$ap" | jq -r .data.request.detail)
[[ $detail == *"continues: the conversation of job $one"* ]] || fail "the stamp must show what is continued: $detail"
approve "$ap"
ran "$two"
[[ $out == "$proj/other|"*"heard: build once more" ]] || fail "continuing in a directory ran as: $out"
expect 4 run enqueue coder --prompt x --continue "$two" --dir "$proj/app.old"
mv "$proj/other" "$proj/moved"
expect 4 run enqueue coder --prompt x --continue "$two"
[[ $err == *"changed"* ]] || fail "a directory that changed: $err"

# ---- resuming a conversation that no job started --------------------------------------
mkdir -p "$proj/hand" "$HOME/.claude/projects/here"
hand=0b5c2f7e-1d3a-4c5b-8e9f-a1b2c3d4e5f6
printf 'by hand\n' >"$HOME/.claude/projects/here/$hand.jsonl"
expect 2 run enqueue coder --prompt x --resume "$hand"
[[ $err == *"needs --dir"* ]] || fail "resume without a directory: $err"
expect 2 run enqueue coder --prompt x --resume "$hand" --dir "$proj/hand" --keep-session
expect 2 run enqueue coder --prompt x --resume NOT-AN-ID --dir "$proj/hand"
expect 2 run enqueue plain --prompt x --resume "$hand" --dir "$proj/hand"
expect 4 run enqueue coder --prompt x --resume 11111111-2222-4333-8444-555555555555 --dir "$proj/hand"
[[ $err == *"is gone"* ]] || fail "resume of a conversation that is not there: $err"
# no sessions module here: nobody can tell whether the conversation is open, so it is refused
expect 5 run enqueue coder --prompt x --resume "$hand" --dir "$proj/hand"
[[ $err == *"cannot tell whether conversation $hand is open"* ]] || fail "resume without the sessions module: $err"
printf '[sessions]\nmodule = ""\n' >>"$root/config/worker.local.toml"
expect 0 run --json enqueue coder --prompt 'go on' --resume "$hand" --dir "$proj/hand"
r1=$(jq -r .id <<<"$out")
ap=$(jq -r .approval <<<"$out")
[[ $(jq -r '"\(.state):\(.session):\(.resumes)"' <<<"$out") == "pending_approval:$hand:$hand" ]] || fail "resuming job: $out"
detail=$("$bin" module run approvals -- --json show "$ap" | jq -r .data.request.detail)
[[ $detail == *"resumes: the conversation $hand"* && $detail == *"directory: $proj/hand"* ]] || fail "the stamp must name the conversation: $detail"
expect 4 run enqueue coder --prompt x --resume "$hand" --dir "$proj/hand"
[[ $err == *"holds conversation $hand already: continue job $r1"* ]] || fail "a second resume: $err"
approve "$ap"
ran "$r1"
[[ $out == "$proj/hand|"*"|--resume|$hand|"*"heard: by hand go on" ]] || fail "resuming job ran as: $out"
# then it is an ordinary turn, and a turn after it is looked at again before it starts
expect 0 run --json enqueue coder --prompt more --continue "$r1"
r2=$(jq -r .id <<<"$out")
[[ $(jq -r '"\(.session):\(.resumes):\(.continues)"' <<<"$out") == "$hand:$hand:$r1" ]] || fail "continuing a resumed job: $out"
approve "$(jq -r .approval <<<"$out")"
sed -i 's/^module = ""$/module = "sessions"/' "$root/config/worker.local.toml"
expect 0 run run --once
[[ $(job "$r2" state) == failed && $(job "$r2" error) == *"cannot tell whether"* ]] || fail "an unchecked resumed conversation must not start: $(run --json show "$r2")"
expect 5 run --json retry "$r2"
[[ $err == *"cannot tell whether"* ]] || fail "a retry is looked at too: $err"
sed -i "s/^module = \"sessions\"$/module = \"\"/" "$root/config/worker.local.toml"
expect 0 run --json retry "$r2"
[[ $(jq -r "\"\\(.continues):\\(.resumes)\"" <<<"$out") == "$r2:$hand" ]] || fail "a retry goes on from the latest turn: $out"
expect 0 run cancel "$(jq -r .id <<<"$out")"

# a prompt beside the task is what the agent gets, also in a retry; the task follows the job
expect 0 "$bin" module run tasks -- --json add 'Say bye' --status planned
tid=$(jq -r .data.task.id <<<"$out")
expect 0 run --json enqueue reader --task "$tid" --prompt 'my own words'
own=$(jq -r .id <<<"$out")
[[ $("$bin" module run tasks -- --json show "$tid" | jq -r .data.task.status) == queued ]] || fail "a task beside a prompt must be queued"
expect 0 run run --once
[[ $("$bin" module run tasks -- --json show "$tid" | jq -r .data.task.status) == "done" ]] || fail "a task beside a prompt must be done"
expect 0 run --json retry "$own"
[[ $(jq -r .task <<<"$out") == "$tid" && $(run --json show "$(jq -r .id <<<"$out")" | jq -r .prompt) == 'my own words' ]] || fail "retry of a job with its own prompt: $out"
expect 0 run cancel "$(jq -r .id <<<"$out")"
expect 2 run enqueue reader --task "$tid" --prompt a --stdin
expect 2 run enqueue reader
# turns of a conversation: left out on demand, counted apart, never lost
expect 0 run --json status
before=$(jq -c '[.jobs.queued, .talks.queued]' <<<"$out")
expect 0 run --json list --no-talks
n=$(jq length <<<"$out")
cat >"$root/config/worker.toml" <<'EOF'
[page]
talks = ["cli"]
EOF
expect 0 run --json enqueue reader --prompt "a turn"
turn=$(jq -r .id <<<"$out")
expect 0 run --json status
[[ $(jq -r '"\(.jobs.queued):\(.talks.queued)"' <<<"$out") == "$(jq -r '.[0] + 1' <<<"$before"):"[1-9]* && $n -gt 0 ]] || fail "talks in status: $before, $out"
expect 0 run --json list --no-talks
[[ $(jq --argjson id "$turn" 'map(select(.id == $id or .requested_by == "cli")) | length' <<<"$out") == 0 ]] || fail "list --no-talks: $out"
expect 0 run --json list --limit 1
[[ $(jq -r '.[0].id' <<<"$out") == "$turn" ]] || fail "a turn stays in the plain list: $out"
expect 0 run cancel "$turn"
# ---- one stamp for a conversation the human writes in ----------------------------------
mkdir -p "$proj/talk"
gate() { printf '[gate]\nconversation_minutes = %s\n' "$1" >"$root/config/worker.toml"; }
gate 0
expect 0 run --json enqueue coder --prompt build --dir "$proj/talk" --keep-session
one=$(jq -r .id <<<"$out")
approve "$(jq -r .approval <<<"$out")"
ran "$one"
gate 60
expect 0 run --json enqueue coder --prompt again --continue "$one"
two=$(jq -r .id <<<"$out")
ap=$(jq -r .approval <<<"$out")
[[ $(jq -r .state <<<"$out") == pending_approval ]] || fail "a stamp from before the setting covers nothing: $out"
detail=$("$bin" module run approvals -- --json show "$ap" | jq -r .data.request.detail)
[[ $detail == *"covers: what you write in this conversation in the next 60 minutes"* ]] || fail "the stamp must say what it covers: $detail"
approve "$ap"
ran "$two"
expect 0 run --json enqueue coder --prompt third --continue "$two"
three=$(jq -r .id <<<"$out")
[[ $(jq -r '"\(.state):\(.covered_by):\(.approval)"' <<<"$out") == "queued:$ap:null" ]] || fail "the next message must run under the stamp: $out"
until=$(jq -r .stamp_until <<<"$out")
ran "$three"
expect 0 run --json enqueue coder --prompt fourth --continue "$three"
[[ $(jq -r '"\(.covered_by):\(.stamp_until)"' <<<"$out") == "$ap:$until" ]] || fail "use must not prolong the stamp: $out"
expect 0 run cancel "$(jq -r .id <<<"$out")"
expect 0 run --json enqueue coder --prompt tools --continue "$three" --tools cad
[[ $(jq -r .state <<<"$out") == pending_approval ]] || fail "tools must ask: $out"
expect 0 run cancel "$(jq -r .id <<<"$out")"
expect 0 run --json enqueue coder --prompt new --dir "$proj/talk" --keep-session
[[ $(jq -r .state <<<"$out") == pending_approval ]] || fail "a new conversation must ask: $out"
expect 0 run cancel "$(jq -r .id <<<"$out")"
# turned off while a covered message waits: it does not run, and the next one asks
expect 0 run --json enqueue coder --prompt late --continue "$three"
late=$(jq -r .id <<<"$out")
gate 0
expect 0 run run --once
[[ $(job "$late" state) == failed ]] || fail "a covered message ran after the setting was turned off"
expect 0 run --json enqueue coder --prompt asks --continue "$late"
[[ $(jq -r .state <<<"$out") == pending_approval ]] || fail "without the setting every message asks: $out"
expect 0 run cancel "$(jq -r .id <<<"$out")"

# ---- the card of a project --------------------------------------------------------------
mkdir -p "$root/modules/cards/src" "$proj/game/art/locked" "$proj/off/deep"
cat >"$root/modules/cards/module.json" <<'EOF'
{"name": "cards", "display_name": "Cards", "version": "0.1.0", "description": "A stand-in for the projects module.", "depends": [],
 "provides": {"api": [], "events": [], "capabilities": [], "config": ["enabled"]},
 "entrypoints": {"api": true, "cli": false, "ui": false, "worker": false}, "locales": ["en", "pl"]}
EOF
mkdir -p "$root/modules/cards/locales"
for f in MODULE SKILL ASSERTIONS; do echo "# Cards" >"$root/modules/cards/$f.md"; done
printf -- '---\nname: cards\ndescription: A stand-in for the projects module.\n---\n# Cards\n' >"$root/modules/cards/SKILL.md"
for l in en pl; do echo '{}' >"$root/modules/cards/locales/$l.json"; done
echo 'enabled = true' >"$root/modules/cards/config.default.toml"
cat >"$root/modules/cards/src/api.sh" <<'EOF'
#!/bin/sh
dir=$(jq -r .dir)
[ ! -e "@ROOT@/cards.broken" ] || exit 1
out=false
case $dir in */locked) out=true ;; esac
[ ! -e "@ROOT@/cards.locked" ] || out=true
case $dir in
  */game*) jq -nc --arg d "$dir" --argjson out "$out" '{ok: true, op: "rules", data: {project: "game", title: "Game", excluded: $out, excluded_by: (if $out then "game" else "" end), closed: (if $out then $d else "" end), text: "Never run git here."}}' ;;
  *) echo '{"ok": true, "op": "rules", "data": {"project": "", "excluded": false, "text": ""}}' ;;
esac
EOF
sed -i "s|@ROOT@|$root|" "$root/modules/cards/src/api.sh"
chmod +x "$root/modules/cards/src/api.sh"
"$bin" module enable cards >/dev/null 2>&1 || fail "enable cards: $("$bin" module check 2>&1)"
printf '[workdir]\nroots = ["%s"]\nexclude = ["%s/off"]\n[projects]\nmodule = "cards"\n' "$proj" "$proj" >"$root/config/worker.local.toml"
expect 5 run enqueue coder --prompt x --dir "$proj/off/deep"
[[ $err == *"workdir.exclude"* ]] || fail "an excluded directory: $err"
expect 0 run --json enqueue coder --prompt 'paint it' --dir "$proj/game/art" --keep-session
one=$(jq -r .id <<<"$out")
[[ $(jq -r '"\(.project):\(.title)"' <<<"$out") == "game:paint it" ]] || fail "the project of a job: $out"
[[ $(run --json show "$one" | jq -r .prompt) == $'paint it\n\n--- rules of this project ---\nNever run git here.' ]] || fail "the rules of the project: $(run --json show "$one")"
detail=$("$bin" module run approvals -- --json show "$(jq -r .approval <<<"$out")" | jq -r .data.request.detail)
[[ $detail == *"Never run git here."* ]] || fail "the stamp must show the project's rules: $detail"
approve "$(jq -r .approval <<<"$out")"
ran "$one"
# later turns and retries do not repeat the rules
expect 0 run --json enqueue coder --prompt more --continue "$one"
[[ $(run --json show "$(jq -r .id <<<"$out")" | jq -r .prompt) == more ]] || fail "the rules go once per conversation: $out"
expect 0 run cancel "$(jq -r .id <<<"$out")"
expect 0 run --json enqueue coder --prompt again --dir "$proj/game"
two=$(jq -r .id <<<"$out")
ap=$(jq -r .approval <<<"$out")
expect 5 run enqueue coder --prompt x --dir "$proj/game/art/locked"
[[ $err == *"the project game closes $proj/game/art/locked"* ]] || fail "a directory the card excludes: $err"
# excluded after the stamp: the job does not run; its retry has the rules once
touch "$root/cards.locked"
approve "$ap"
expect 0 run run --once
[[ $(job "$two" state) == failed && $(job "$two" error) == *"closes"* ]] || fail "excluded after the stamp: $(run --json show "$two")"
rm "$root/cards.locked"
expect 0 run --json retry "$two"
[[ $(run --json show "$(jq -r .id <<<"$out")" | jq -r .prompt | grep -c 'rules of this project') == 1 ]] || fail "a retry must not double the rules"
expect 0 run cancel "$(jq -r .id <<<"$out")"
# a module that cannot answer lets no job into a directory; jobs without one go on
touch "$root/cards.broken"
expect 5 run enqueue coder --prompt x --dir "$proj/game"
[[ $err == *"cannot be read"* ]] || fail "unreadable rules must refuse: $err"
expect 0 run --json enqueue plain --prompt fine
expect 0 run cancel "$(jq -r .id <<<"$out")"
printf '[workdir]\nroots = ["%s"]\n[gate]\ntiers = []\n' "$proj" >"$root/config/worker.local.toml"

printf '✓ worker: standalone, gate, tasks, limits, cancel, abandoned, supervised loop, fleet, tools, continue, resume, one-stamp and project tests passed\n'
