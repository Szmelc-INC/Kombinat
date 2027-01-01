#!/usr/bin/env bash
# Worker tests for what the human writes to a job (DECISIONS.md 89): to one that works, to one that waits, to one a usage
# limit stopped, and too late; and every boundary around it. It runs the real approvals and fleet modules with the
# fleet's own claude adapter and its hook, a stand-in for another module, and a made-up claude that runs the hook as
# Claude Code does; the throwaway server binds 127.0.0.1 only. Run by `make modules-test` with KOMBINAT_BIN set.
set -euo pipefail
mods=$(cd "$(dirname "$0")/../.." && pwd)
bin=${KOMBINAT_BIN:?KOMBINAT_BIN must point at the built kombinat binary}
root=$(mktemp -d)
proj=$(mktemp -d) # a human's projects, outside the Kombinat root
server_pid=""
cleanup() {
  if [[ -n $server_pid ]]; then kill "$server_pid" 2>/dev/null || true; fi
  rm -rf "$root" "$proj"
}
trap cleanup EXIT
proj=$(cd "$proj" && pwd -P)
GOCACHE=$(go env GOCACHE)
export GOCACHE KOMBINAT_ROOT=$root HOME=$root/home NO_COLOR=1 PATH="$root/fakebin:$PATH"
unset KOMBINAT_DATA KOMBINAT_EVENTS KOMBINAT_CONFIG KOMBINAT_BUS
fail() {
  printf '✗ worker messages: %s\n' "$*" >&2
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

mkdir -p "$root/modules" "$root/config" "$root/secrets" "$root/fakebin" "$HOME" "$proj/app"
for m in worker approvals fleet; do cp -R "$mods/$m" "$root/modules/$m"; done
m=other # a stand-in that runs the worker's cli over the bus, so the core says who asks
mkdir -p "$root/modules/$m/src" "$root/modules/$m/locales"
jq -n --arg m "$m" '{name: $m, display_name: $m, version: "0.1.0", description: "A stand-in for a module that writes to jobs.", depends: [],
  provides: {api: [], events: [], capabilities: [], config: ["enabled"]}, entrypoints: {api: false, cli: true, ui: false, worker: false},
  locales: ["en", "pl"], grants: ["modules.call"]}' >"$root/modules/$m/module.json"
for f in MODULE ASSERTIONS; do echo "# $m" >"$root/modules/$m/$f.md"; done
printf -- '---\nname: %s\ndescription: A stand-in for a module that writes to jobs.\n---\n# %s\n' "$m" "$m" >"$root/modules/$m/SKILL.md"
for l in en pl; do echo '{}' >"$root/modules/$m/locales/$l.json"; done
echo 'enabled = true' >"$root/modules/$m/config.default.toml"
cat >"$root/modules/$m/src/cli.sh" <<'EOS'
#!/bin/sh
res=$(jq -nc '{entrypoint: "cli", args: $ARGS.positional}' --args -- "$@" |
  curl -sS --unix-socket "$KOMBINAT_BUS" -H 'Content-Type: application/json' --data-binary @- http://bus/modules/worker/run)
printf '%s' "$res" | jq -j '.data.stdout // ""'
printf '%s' "$res" | jq -j '.data.stderr // .error // ""' >&2
exit "$(printf '%s' "$res" | jq -r '.data.exit_code // 70')"
EOS
chmod +x "$root/modules/$m/src/cli.sh"
# a made-up claude: a step ends when the test makes the file step or, for an agent it started, sub; the file end ends the work
cat >"$root/fakebin/claude" <<'EOS'
#!/bin/bash
said=$(cat) hook="" got=""
case $said in LIMIT*) [[ -e $HOME/limited ]] || { : >"$HOME/limited"; echo "You've hit your session limit · resets 11:50pm (UTC)"; exit 1; } ;; esac
while (($#)); do
  if [[ $1 == --settings ]]; then hook=$(jq -r '.hooks.PostToolUse[0].hooks[0].command' <<<"$2"); fi
  shift
done
: >"$HOME/began"
while [[ ! -e $HOME/end ]]; do
  for k in step sub; do
    [[ -e $HOME/$k ]] || continue
    in='{"hook_event_name":"PostToolUse"}'
    [[ $k == step ]] || in='{"hook_event_name":"PostToolUse","agent_id":"a1"}'
    [[ -z $hook ]] || got+=$(bash -c "$hook" <<<"$in" | jq -r .hookSpecificOutput.additionalContext)
    mv "$HOME/$k" "$HOME/$k.was"
  done
  sleep 0.05
done
printf 'prompt: %s; got: %s;' "$said" "$got"
EOS
chmod 755 "$root/fakebin/claude"
cat >"$root/config/fleet.toml" <<'EOS'
[[agents]]
name = "coder"
driver = "claude"
access = "full"
tier = "exec"
[[agents]]
name = "reader"
driver = "claude"
tier = "read"
EOS
# no `worker` grant: jobs run only when the test says so
printf '[modules]\ngrants = ["worker:modules.call", "fleet:*", "other:*"]\n' >"$root/config/core.toml"
printf '[api]\nport = 0\n' >"$root/config/core.local.toml"
# no tier waits for a stamp here: answer.sh and runs.sh test those
settings() { printf '[gate]\ntiers = []\n[messages]\nmax_bytes = 60\nmax_per_job = 2\n%s\n%s\n' "$1" "${2:-}" >"$root/config/worker.local.toml"; }
settings 'live = true'
"$bin" module check >/dev/null 2>&1 || fail "module check: $("$bin" module check 2>&1)"
for m in worker approvals fleet other; do "$bin" module enable "$m" >/dev/null 2>&1 || fail "enable $m"; done
(umask 077 && head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n' >"$root/secrets/token-web")
"$bin" serve >"$root/serve.log" 2>&1 &
server_pid=$!
for _ in {1..100}; do
  [[ -s $root/var/run/api.json ]] && break
  kill -0 "$server_pid" 2>/dev/null || fail "server exited early"
  sleep 0.1
done
[[ -s $root/var/run/api.json ]] || fail "server did not record var/run/api.json"
base="http://127.0.0.1:$(jq -r .port "$root/var/run/api.json")"
# The tokens go to curl through header files, never on a command line.
printf 'Authorization: Bearer %s\n' "$(cat "$root/secrets/token-web")" >"$root/.auth-web"
printf 'Authorization: Bearer %s\n' "$(cat "$root/secrets/api_token")" >"$root/.auth-api"

cli() { "$bin" module run worker -- --json "$@"; }
other() { "$bin" module run other -- --json "$@"; }
over() { # over TOKEN ARGS...: the worker's cli over the API, as the panel does it
  local res
  res=$(jq -nc '{entrypoint: "cli", args: $ARGS.positional}' --args -- --json "${@:2}" |
    curl -sS -H "@$root/.auth-$1" -H 'Content-Type: application/json' --data-binary @- "$base/api/modules/worker/run")
  jq -j '.data.stdout // ""' <<<"$res"
  jq -j '.data.stderr // .error // ""' <<<"$res" >&2
  return "$(jq -r '.data.exit_code // 70' <<<"$res")"
}
web() { over web "$@"; }
job() { cli show "$1" | jq -r ".$2"; }
add() { id=$(web enqueue "$1" --prompt "$2" | jq -r .id); }
gone() { if [[ -e $HOME/$1 ]]; then mv "$HOME/$1" "$HOME/$1.was"; fi; }
begin() { # the next job starts and works
  gone began
  gone end
  cli run --once >"$root/.ran" 2>&1 &
  runner=$!
  for _ in {1..100}; do if [[ -e $HOME/began ]]; then return; fi; sleep 0.1; done
  fail "no agent started: $(cat "$root/.ran")"
}
finish() {
  : >"$HOME/end"
  wait "$runner" || fail "run --once: $(cat "$root/.ran")"
}
does() { # does step|sub: one step of the agent ends, or of an agent it started
  : >"$HOME/$1"
  for _ in {1..100}; do if [[ ! -e $HOME/$1 ]]; then return; fi; sleep 0.05; done
  fail "the agent did no $1"
}
takes() { web messages "$1" | jq -r '.takes | .when // .why'; }
states() { web messages "$1" | jq -r '[.messages[].state] | join(",")'; }
answer() { cli output "$1" | jq -r .output; }

# --- it works: the agent gets the message after a step, without a new job, and an agent it started does not
add coder "Build the fence."
before=$(cli show "$id" | jq -c '[.agent, .command, .dir, .model, .tools, .tier]')
begin
[[ $(takes "$id") == now ]] || fail "a working agent takes messages now: $(web messages "$id")"
expect 0 web tell "$id" --text "Make it 12 m, not 10 zażółć."
[[ $(jq -r '"\(.when) \(.message.state)"' <<<"$out") == "now sent" && $(states "$id") == sent ]] || fail "a message on its way: $out"
does sub
[[ $(states "$id") == sent ]] || fail "an agent of the agent took the message"
does step
[[ $(states "$id") == read ]] || fail "after a step it is read: $(web messages "$id")"
# --- too late: the work ends first, and the message stays with the job
expect 0 web tell "$id" --text "Paint it green."
# --- limits of length and number
expect 2 web tell "$id" --text "$(printf 'x%.0s' {1..61})"
expect 4 web tell "$id" --text "a third one"
[[ $err == *max_per_job* ]] || fail "the number of messages: $err"
finish
[[ $(job "$id" state) == "done" && $(states "$id") == read,unread && $(takes "$id") == ended ]] || fail "the end: $(web messages "$id")"
got=$(answer "$id")
[[ $got == "prompt: Build the fence.; got: "*"message from the human"*"Make it 12 m, not 10 zażółć."* && $got != *green* ]] || fail "what the agent got: $got"
expect 4 web tell "$id" --text "too late"
[[ $(cli show "$id" | jq -c '[.agent, .command, .dir, .model, .tools, .tier]') == "$before" && $(cli list | jq length) == 1 ]] || fail "a message changed the job or made another"
# the human tries again: both messages go along, since the new agent knows none
new=$(web retry "$id" | jq -r .id)
[[ $(states "$new") == sent,sent ]] || fail "a retry keeps what was written: $(web messages "$new")"
cli cancel "$new" >/dev/null

# --- it waits: the message goes with the prompt, to that job alone
add coder "First."
one=$id
add coder "Second."
two=$id
[[ $(takes "$two") == start ]] || fail "a waiting job takes messages for its start"
expect 0 web tell "$two" --text "Only for the second."
[[ $(states "$one") == "" && $(states "$two") == sent ]] || fail "the message is in one box"
begin
[[ $(job "$one" state) == running ]] || fail "the first job runs first"
does step
finish
[[ $(answer "$one") == "prompt: First.; got: ;" ]] || fail "the other job saw it: $(answer "$one")"
[[ $(answer "$two") == "prompt: Second."*"the human adds"*"Only for the second."* && $(states "$two") == read ]] || fail "with the prompt: $(answer "$two")"

# --- a usage limit stopped it: the message goes along when it starts again
add coder "LIMIT work"
cli run --once >/dev/null 2>&1 || true
[[ $(job "$id" state) == queued && $(job "$id" limit) == true && $(takes "$id") == start ]] || fail "after a limit: $(cli show "$id")"
expect 0 web tell "$id" --text "While you waited."
jobs=$root/var/modules/worker/jobs.json
jq '.jobs |= map(del(.not_before))' "$jobs" >"$root/.jobs" && cat "$root/.jobs" >"$jobs"
begin
finish
[[ $(answer "$id") == *"LIMIT work"*"While you waited."* && $(states "$id") == read ]] || fail "after the limit: $(answer "$id")"

# --- who may write: the human's places alone; not a shell of an agent, not a module, not the shared token
add coder "Whose?"
expect 5 cli tell "$id" --text "from a shell"
[[ $err == *messages.actors* ]] || fail "the command line is an agent's too: $err"
expect 5 other tell "$id" --text "from a module"
expect 5 over api tell "$id" --text "from the shared token"
[[ $(states "$id") == "" && $(cli show "$id" | jq -r .takes.why) == actor ]] || fail "somebody else wrote"
expect 3 web tell 999 --text "nobody"
expect 2 web tell "$id" --text "  "
expect 0 web cancel "$id"
settings 'actors = ["web", "module:other"]'
expect 5 cli list
[[ $err == *"a module never is"* ]] || fail "a module on the list: $err"

# --- off by default: the agent starts as it always did, and the page learns why it takes nothing
settings ''
add coder "Plain."
begin
[[ $(takes "$id") == settings && ! -e $root/var/modules/worker/jobs/$id.box/open ]] || fail "live is off: $(web messages "$id")"
expect 4 web tell "$id" --text "now"
finish
# an agent without tools has no step after which it could read
settings 'live = true'
add reader "Think."
begin
[[ $(takes "$id") =~ ^(starting|agent)$ ]] || fail "a reading agent: $(takes "$id")"
finish

# --- sessions.keep: the conversation of a full agent is saved without asking; others as before
settings '' $'[sessions]\nkeep = true'
add coder "Kept."
[[ $(job "$id" session) =~ ^[0-9a-f-]{36}$ ]] || fail "sessions.keep"
add reader "Not kept."
[[ $(job "$id" session) == null ]] || fail "sessions.keep is for full access only"

# --- no words in the log
log=$(curl -sS -H "@$root/.auth-api" "$base/api/events?limit=1000")
[[ $log == *worker.told* ]] || fail "no event of a message"
for w in "12 m, not" green "Only for" "While you waited"; do
  [[ $log != *"$w"* ]] || fail "the log holds a message: $w"
done
printf '✓ worker: messages of the human reach one job, at work, at its start or not at all\n'
