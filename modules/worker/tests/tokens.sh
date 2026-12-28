#!/usr/bin/env bash
# Worker tests for agents that hand work on (DECISIONS.md 65): a fake agent
# calls the API of a throwaway server with its token. Off by default, a chain
# that ends, what the token opens, no trace of it, and a killed worker.
set -euo pipefail
mods=$(cd "$(dirname "$0")/../.." && pwd)
bin=${KOMBINAT_BIN:?KOMBINAT_BIN must point at the built kombinat binary}
root=$(mktemp -d)
out_dir=$(mktemp -d) # what the fake agent tells the test, outside the root
server_pid=""
cleanup() {
  if [[ -n $server_pid ]]; then kill "$server_pid" 2>/dev/null || true; fi
  rm -rf "$root" "$out_dir"
}
trap cleanup EXIT
export KOMBINAT_ROOT=$root NO_COLOR=1
unset KOMBINAT_DATA KOMBINAT_EVENTS KOMBINAT_CONFIG KOMBINAT_BUS KOMBINAT_ORIGIN KOMBINAT_DEPTH KOMBINAT_ORIGIN_REF
fail() {
  printf '✗ worker tokens: %s\n' "$*" >&2
  sed 's/^/   serve: /' "$root/serve.log" >&2 || true
  sed 's/^/   worker: /' "$root/var/log/modules/worker.log" >&2 || true
  exit 1
}
run() { "$bin" module run worker -- "$@"; }
job() { run --json show "$1" | jq -r ".$2"; }
queue() { run --json enqueue "$@" | jq -r .id; }
until_true() { # WHAT COMMAND...
  local what=$1
  shift
  for ((step = 0; step < 150; step++)); do
    if "$@"; then return 0; fi
    sleep 0.1
  done
  fail "timed out waiting for $what"
}
ended() { [[ $(job "$1" state) == "done" || $(job "$1" state) == failed ]]; }
start_server() {
  rm -f "$root/var/run/api.json"
  "$bin" serve >"$root/serve.log" 2>&1 &
  server_pid=$!
  until_true "the server" test -s "$root/var/run/api.json"
}
stop_server() {
  kill -TERM "$server_pid"
  wait "$server_pid" || fail "the server exited non-zero"
  server_pid=""
}

mkdir -p "$root/modules" "$root/config"
for m in worker fleet approvals tasks; do cp -R "$mods/$m" "$root/modules/$m"; done
# The fake agent: its prompt says what to do.
cat >"$out_dir/agent.sh" <<'EOF'
dir=$1
IFS= read -r what || true
code() { # METHOD PATH BODY: the HTTP status
  printf 'Authorization: Bearer %s' "$KOMBINAT_API_TOKEN" | curl -s -o "$dir/body" -w '%{http_code}' -X "$1" -H @- -H 'Content-Type: application/json' -d "$3" "$KOMBINAT_API_URL$2"
}
ask() { # ARGS as a JSON array: the exit code of a worker run
  c=$(code POST /api/modules/worker/run "{\"args\":$1}")
  if [ "$c" = 200 ]; then jq -r .data.exit_code "$dir/body"; else echo "http $c"; fi
}
[ -n "${KOMBINAT_API_TOKEN:-}" ] || { echo "no token"; exit 0; }
printf '%s\n%s\n' "$KOMBINAT_API_URL" "$KOMBINAT_API_TOKEN" >"$dir/token"
case $what in
  chain) ask '["enqueue","boss","--prompt","chain"]' ;;
  tell) echo "it is $KOMBINAT_API_TOKEN"; echo "err $KOMBINAT_API_TOKEN" >&2; exit 3 ;;
  hang) sleep 60 ;;
  policy) ask '["enqueue","writer","--prompt","w"]' ;;
  spam)
    for _ in 1 2 3 4 5; do
      ask '["--json","enqueue","writer","--prompt","s"]'
      child=$(jq -r '.data.stdout | fromjson | .id' "$dir/body" 2>/dev/null) && ask "[\"cancel\",\"$child\"]" >/dev/null
    done | paste -sd' '
    ;;
  tour)
    {
      echo "events=$(code GET /api/events '')"
      echo "config=$(code GET /api/config '')"
      echo "note=$(code POST /api/events '{"action":"x.y"}')"
      echo "stop=$(code POST /api/modules/approvals/stop '{}')"
      echo "approve=$(code POST /api/modules/approvals/run '{"args":["approve","1"]}')"
      echo "worker-api=$(code POST /api/modules/worker/run '{"entrypoint":"api"}')"
      echo "status=$(ask '["status"]')"
      echo "once=$(ask '["run","--once"]')"
      echo "wconfig=$(ask '["config"]')"
      echo "other=$(ask '["show","1"]')"
      echo "cancel=$(ask '["cancel","1"]')"
      echo "task=$(ask '["enqueue","plain","--task","1"]')"
      echo "first=$(ask '["enqueue","plain","--prompt","x","--priority","1"]')"
      echo "dir=$(ask '["enqueue","plain","--prompt","x","--dir","/tmp"]')"
      echo "own=$(ask "[\"enqueue\",\"plain\",\"--prompt\",\"use $KOMBINAT_API_TOKEN\"]")"
      echo "write=$(ask '["enqueue","writer","--prompt","w1"]')"
      echo "write2=$(ask '["enqueue","writer","--prompt","w2"]')"
      echo "third=$(ask '["enqueue","writer","--prompt","w3"]')"
      ask '["--json","list"]' >/dev/null
      echo "list=$(jq -r '.data.stdout | fromjson | map(.origin) | unique | join(",")' "$dir/body")"
    } >"$dir/tour"
    echo toured
    ;;
esac
EOF
printf '[limits]\nper_agent = 4\n[run]\npoll_ms = 100\n[queue]\nmax_active_per_agent = 2\nmax_per_job = 4\n' >"$root/config/worker.toml"
cat >"$root/config/fleet.toml" <<EOF
[[agents]]
name = "boss"
command = ["sh", "$out_dir/agent.sh", "$out_dir"]
tier = "read"
api = true
[[agents]]
name = "plain"
command = ["sh", "$out_dir/agent.sh", "$out_dir"]
tier = "read"
[[agents]]
name = "writer"
command = ["cat"]
tier = "write"
EOF
grants='[modules]\ngrants = ["worker:*", "fleet:*"]\n[api]\nport = 0\n'
# shellcheck disable=SC2059  # the grants hold the line breaks
printf "$grants" >"$root/config/core.toml"
for m in worker fleet approvals tasks; do "$bin" module enable "$m" >/dev/null 2>&1 || fail "enable $m"; done

# ---- off by default: the flag alone gives nothing ----------------------------------------
start_server
one=$(queue boss --prompt chain)
until_true "job $one" ended "$one"
[[ $(run output "$one") == "no token" && $(job "$one" 'notes[0]') == *"max_depth is 0"* ]] || fail "off by default: $(run --json show "$one")"
stop_server

# ---- on: a chain that asks itself ends ----------------------------------------------------
# shellcheck disable=SC2059
printf "$grants"'[agents]\nmax_depth = 2\ncalls = ["worker:cli"]\n' >"$root/config/core.toml"
start_server
first=$(queue boss --prompt chain)
until_true "the end of the chain" ended $((first + 2)) 2>/dev/null
[[ $(run --json list | jq -c --argjson f "$first" 'map(select(.id >= $f) | [.requested_by, .origin, .depth]) | reverse') == '[["cli",null,null],["agent-boss","agent-boss",1],["agent-boss","agent-boss",2]]' ]] || fail "chain: $(run --json list)"
[[ $(run output $((first + 2))) == "no token" && $(job $((first + 2)) 'notes[0]') == *"too deep"* ]] || fail "past the maximum: $(run --json show $((first + 2)))"
sleep 0.5
[[ $(run --json list | jq length) == 4 ]] || fail "the chain went on: $(run --json list)"

# ---- an agent without the flag gets nothing; what a token opens -----------------------------
id=$(queue plain --prompt chain)
until_true "job $id" ended "$id"
[[ $(run output "$id") == "no token" && $(job "$id" notes) == null ]] || fail "an unmarked agent: $(run --json show "$id")"
id=$(queue boss --prompt tour)
until_true "job $id" ended "$id"
want='events=403 config=403 note=403 stop=403 approve=403 worker-api=403 status=5 once=5 wconfig=5 other=3 cancel=3 task=5 first=5 dir=2 own=http 403 write=0 write2=0 third=4 list=agent-boss'
[[ $(paste -sd' ' "$out_dir/tour") == "$want" ]] || fail "the tour: $(paste -sd' ' "$out_dir/tour")"
w=$(run --json list --limit 1 | jq '.[0]')
[[ $(jq -r '"\(.state):\(.agent):\(.depth)"' <<<"$w") == "pending_approval:writer:1" ]] || fail "a write job of an agent must wait: $w"
detail=$("$bin" module run approvals -- --json show "$(jq -r .approval <<<"$w")" | jq -r .data.request.detail)
[[ $detail == *"asked for by: agent-boss, an agent, in job $id, 1 deep"* ]] || fail "the stamp must name the agent: $detail"

# ---- the token is dead after the job and stands nowhere ------------------------------------
dead() { # the last token is refused
  local url tok
  { read -r url && read -r tok; } <"$out_dir/token"
  [[ $(printf 'Authorization: Bearer %s' "$tok" | curl -s -o /dev/null -w '%{http_code}' -H @- -H 'Content-Type: application/json' -d '{"args":["list"]}' "$url/api/modules/worker/run") == 401 ]]
}
dead || fail "a token outlived its job"
id=$(queue boss --prompt tell)
until_true "job $id" ended "$id"
[[ $(run output "$id") == "it is [redacted]" && $(job "$id" stderr_tail) == "err [redacted]" && $(job "$id" error) == *"err [redacted]" ]] || fail "a told token: $(run --json show "$id")"

# ---- queueing and cancelling in a loop ends; no stamp by policy for an agent ----------------------
for w in $(run --json list --state pending_approval | jq '.[].id'); do run cancel "$w" >/dev/null; done # the tour's
id=$(queue boss --prompt spam)
until_true "job $id" ended "$id"
[[ $(run output "$id") == "0 0 0 0 4" ]] || fail "what one job may queue in all: $(run output "$id")"
printf '[gate]\ntiers = ["exec"]\n' >"$root/config/approvals.toml"
before=$(run --json list | jq length)
id=$(queue boss --prompt policy)
until_true "job $id" ended "$id"
[[ $(run output "$id") == 5 && $(run --json list | jq length) == $((before + 1)) ]] || fail "a write job nobody stamped: $(run --json list)"
rm "$root/config/approvals.toml"

# ---- cancelled: dead at once; the worker killed: dead with it ---------------------------------
rm "$out_dir/token"
id=$(queue boss --prompt hang)
until_true "a token" test -s "$out_dir/token"
if dead; then fail "a live token must work"; fi
run cancel "$id" >/dev/null
until_true "the cancelled job's token to end" dead
until_true "the cancel" test "$(sleep 1; job "$id" state)" = cancelled
rm "$out_dir/token"
queue boss --prompt hang >/dev/null
until_true "a token" test -s "$out_dir/token"
if dead; then fail "a live token must work"; fi
wpid=$(run --json status | jq -r '.workers[0] | ltrimstr("w")')
[[ $wpid =~ ^[0-9]+$ ]] || fail "no worker to kill: $wpid"
kill -KILL "$wpid"
until_true "the killed worker's token to end" dead
stop_server
"$bin" --json log --action core.agent.token --tail 50 | jq -e 'map(.action) | index("core.agent.token.issue") != null and index("core.agent.token.revoke") != null' >/dev/null || fail "tokens must be logged"
if grep -rlaE 'kombinat_agent_[0-9a-f]{8}' --exclude-dir=cache "$root/var" "$root/config" "$root/serve.log" >&2; then fail "a token was left in the root"; fi
printf '✓ worker tokens: off by default, chain, limits, no trace, cancel and killed worker tests passed\n'
