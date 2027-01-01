#!/usr/bin/env bash
# Worker tests for the human going on with a job from another place (DECISIONS.md 88): started from the
# command line, answered from the web panel, under a stamp of its own; and every refusal around it. It runs
# the real approvals and fleet modules, a stand-in for a module that queues jobs, and a made-up claude; the
# throwaway server binds 127.0.0.1 only. Run by `make modules-test` with KOMBINAT_BIN set to the built core.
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
  printf '✗ worker answer: %s\n' "$*" >&2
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
m=workflows # a stand-in that runs the worker's cli over the bus, so the core says who asks
mkdir -p "$root/modules/$m/src" "$root/modules/$m/locales"
jq -n --arg m "$m" '{name: $m, display_name: $m, version: "0.1.0", description: "A stand-in for a module that queues jobs.", depends: [],
  provides: {api: [], events: [], capabilities: [], config: ["enabled"]}, entrypoints: {api: false, cli: true, ui: false, worker: false},
  locales: ["en", "pl"], grants: ["modules.call"]}' >"$root/modules/$m/module.json"
for f in MODULE ASSERTIONS; do echo "# $m" >"$root/modules/$m/$f.md"; done
printf -- '---\nname: %s\ndescription: A stand-in for a module that queues jobs.\n---\n# %s\n' "$m" "$m" >"$root/modules/$m/SKILL.md"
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
# a made-up claude: answers with where it ran, its flags and what it heard in the conversation so far
cat >"$root/fakebin/claude" <<'EOS'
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
EOS
chmod 755 "$root/fakebin/claude"
cat >"$root/config/fleet.toml" <<'EOS'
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
EOS
# no `worker` grant: jobs run only when the test says so
printf '[modules]\ngrants = ["worker:modules.call", "fleet:*", "workflows:*"]\n' >"$root/config/core.toml"
printf '[api]\nport = 0\n' >"$root/config/core.local.toml"
settings() { # settings HUMAN_ACTORS: the module may choose a directory, as a workflow needs, and is not the human for that
  cat >"$root/config/worker.local.toml" <<EOS
[workdir]
roots = ["$proj"]
actors = ["cli", "web", "tui", "module:workflows"]
[gate]
conversation_minutes = 60
$1
[[tools.servers]]
set = "cad"
name = "modeller"
command = ["cat", "--stdio"]
EOS
}
settings ""
"$bin" module check >/dev/null 2>&1 || fail "module check: $("$bin" module check 2>&1)"
for m in worker approvals fleet workflows; do "$bin" module enable "$m" >/dev/null 2>&1 || fail "enable $m"; done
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
flow() { "$bin" module run workflows -- --json "$@"; }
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
reply() { "$1" show "$2" | jq -c .reply; } # reply WHO ID: what the page of WHO learns about writing on
detail() { "$bin" module run approvals -- --json show "$1" | jq -r .data.request.detail; }
queued() { # queued STATE: the job just queued is in STATE; id and ap are its numbers
  id=$(jq -r .id <<<"$out") ap=$(jq -r .approval <<<"$out")
  [[ $(jq -r .state <<<"$out") == "$1" ]] || fail "want a job in $1: $out"
}
ran() { # ran ID: one turn, after which the job must be done; out is its answer
  expect 0 "$bin" module run worker -- run --once
  [[ $(job "$1" state) == "done" ]] || fail "job $1: $(cli show "$1")"
  expect 0 "$bin" module run worker -- output "$1"
}
stamped() { # stamped: the human approves the job just queued, and it runs
  expect 0 "$bin" module run approvals -- approve "$ap"
  ran "$id"
}

# ---- started from the command line, answered from the panel --------------------------------
expect 0 cli enqueue coder --prompt first --model opus --effort high --dir "$proj/app" --keep-session
queued pending_approval
one=$id first=$ap
[[ $(reply web "$one") == '{"ok":false,"why":"active"}' ]] || fail "nobody writes into a job that waits: $(reply web "$one")"
stamped
sess=$(job "$one" session)
[[ $(reply cli "$one" | jq -r '"\(.ok):\(.gated):\(.until)"') == "true:null:$(job "$one" stamp_until)" ]] || fail "the stamp covers the place it was given for: $(reply cli "$one")"
[[ $(reply web "$one") == '{"ok":true,"gated":true}' ]] || fail "the panel may answer, and has no stamp yet: $(reply web "$one")"
expect 0 web list --limit 5
[[ $(jq -c --argjson id "$one" '.[] | select(.id == $id) | .reply' <<<"$out") == '{"ok":true,"gated":true}' ]] || fail "the list says the same: $out"
expect 0 web enqueue coder --continue "$one" --prompt second
queued pending_approval
two=$id
[[ $(jq -r '"\(.requested_by):\(.session):\(.continues):\(.covered_by)"' <<<"$out") == "web:$sess:$one:null" && $ap != "$first" ]] || fail "the answer needs a stamp of its own: $out"
[[ $(jq -r '"\(.agent):\(.dir):\(.model):\(.effort):\(.tools)"' <<<"$out") == "coder:$proj/app:opus:high:null" ]] || fail "the answer keeps agent, directory, model and effort: $out"
text=$(detail "$ap")
[[ $text == *"continues: the conversation of job $one (session $sess), which came from cli; this message comes from web"* && $text == *"covers: "*"from the same place (web)"* ]] ||
  fail "the stamp must say whose conversation goes on, and for whom it counts: $text"
expect 0 "$bin" module run worker -- run --once
[[ $(job "$two" state) == pending_approval ]] || fail "the answer ran without a stamp: $(cli show "$two")"
stamped
[[ $out == "$proj/app|"*"|--resume|$sess|"*"|--model|opus|--effort|high|heard: first second"* ]] || fail "the answer ran as: $out"
second=$ap
# the new stamp covers what the panel writes next, and only the panel
[[ $(reply web "$two" | jq -r '"\(.ok):\(.gated):\(.until)"') == "true:null:$(job "$two" stamp_until)" ]] || fail "the panel's own stamp: $(reply web "$two")"
[[ $(reply cli "$two") == '{"ok":true,"gated":true}' ]] || fail "the panel's stamp is not the terminal's: $(reply cli "$two")"
expect 0 web enqueue coder --continue "$two" --prompt third
queued queued
[[ $(jq -r .covered_by <<<"$out") == "$second" ]] || fail "the panel's next message runs under its stamp: $out"
three=$id
ran "$three"
expect 0 cli enqueue coder --continue "$three" --prompt back
queued pending_approval
# stopping is open to everybody, as before; a message that never ran leaves the conversation where it was
expect 0 web cancel "$id"
[[ $(reply web "$three" | jq -r .ok) == true && $(reply web "$one") == '{"ok":false,"why":"later"}' && $(reply web "$id" | jq -r .why) == unstarted ]] || fail "after a cancelled turn: $(web list)"
expect 4 web enqueue coder --continue "$one" --prompt x
[[ $err == *"job $two went on with this conversation"* ]] || fail "an older turn cannot go on: $err"
# the other conditions stay: the same agent, the same directory
expect 4 web enqueue reader --continue "$three" --prompt x
expect 4 web enqueue coder --continue "$three" --dir "$proj" --prompt x
# trying the panel's turn again from the terminal is a turn of the terminal
expect 0 cli retry "$three"
queued pending_approval
[[ $(jq -r '"\(.requested_by):\(.continues)"' <<<"$out") == "cli:$three" ]] || fail "a retry from another place: $out"
expect 0 cli cancel "$id"

# the tools go along, and with tools every message asks
expect 0 cli enqueue reader --prompt draw --tools cad --keep-session
queued pending_approval
stamped
expect 0 web enqueue reader --continue "$id" --prompt more
queued pending_approval
[[ $(jq -r .tools <<<"$out") == cad && $(detail "$ap") == *"tools: set cad"* ]] || fail "the answer keeps the tools: $out"
stamped
[[ $out == *'"modeller":{"type":"stdio"'*"heard: draw more"* ]] || fail "the answer with tools ran as: $out"
[[ $(reply web "$id") == '{"ok":true,"gated":true}' ]] || fail "tools always ask: $(reply web "$id")"

# an agent whose jobs need no stamp needs none here either
expect 0 cli enqueue reader --prompt look --keep-session
queued queued
ran "$id"
[[ $(reply web "$id") == '{"ok":true}' ]] || fail "an agent without a stamp: $(reply web "$id")"
expect 0 web enqueue reader --continue "$id" --prompt closer
queued queued
ran "$id"
human=$id

# ---- a module's job is not the human's, and the other way round ------------------------------
no='{"ok":false,"why":"requester"}'
expect 0 flow enqueue coder --prompt stage --dir "$proj/app" --keep-session
queued pending_approval
[[ $(reply web "$id") == "$no" ]] || fail "a stage that waits is still the module's: $(reply web "$id")"
# the module stands in workdir.actors, so its stamp covers its own next turn, and the request says whose
[[ $(detail "$ap") == *"covers: what module:workflows sends in this conversation"* ]] || fail "the stamp of a module must not speak of the human: $(detail "$ap")"
stamped
expect 0 flow enqueue coder --continue "$id" --prompt remarks
[[ $(jq -r .requested_by <<<"$out") == module:workflows ]] || fail "the module goes on with its own job: $out"
queued queued
ran "$id"
for who in cli web; do
  [[ $(reply $who "$id") == "$no" ]] || fail "a stage offers $who no answer: $(reply $who "$id")"
  expect 4 $who enqueue coder --continue "$id" --prompt x
  [[ $err == *"was queued by module:workflows, and only its requester may continue it (you are $who)"* ]] || fail "$who went on with a stage: $err"
  expect 4 $who retry "$id" # it went on with a conversation, so trying again would go on with it
done
for j in "$three" "$human"; do
  [[ $(flow show "$j" | jq -c .reply) == "$no" ]] || fail "the human's job offers a module no answer: $(flow show "$j")"
  expect 4 flow enqueue "$(job "$j" agent)" --continue "$j" --prompt x
  [[ $err == *"only its requester may continue it (you are module:workflows)"* ]] || fail "a module went on with the human's job: $err"
done
# the shared token is nobody's place: an agent may hold it
expect 4 over api enqueue coder --continue "$three" --prompt x
[[ $err == *"(you are api)"* ]] || fail "the shared token went on with the human's job: $err"

# ---- the list is the human's own setting -----------------------------------------------------
settings 'human_actors = ["web", "tui"]'
[[ $(reply cli "$three") == "$no" ]] || fail "a place that is not on the list: $(reply cli "$three")"
expect 4 cli enqueue coder --continue "$three" --prompt x
expect 0 web enqueue coder --continue "$three" --prompt mine # its own requester always may
expect 0 web cancel "$(jq -r .id <<<"$out")"
settings 'human_actors = ["cli", "web", "module:workflows"]'
expect 5 cli list
[[ $err == *'gate.human_actors "module:workflows"'*"a module never is"* ]] || fail "a module on the list: $err"

printf '✓ worker answer: from another place, its stamp, tools, modules and the list of places passed\n'
