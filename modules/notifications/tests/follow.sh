#!/usr/bin/env bash
# Notifications worker tests: a throwaway server with the real approvals module, a
# stub module that writes worker.* events, and a stub notifier; then the toast
# wrapper against a stub powershell.exe. Nothing shows on screen.
# Run by `make modules-test` with KOMBINAT_BIN set to the built core.
# shellcheck disable=SC2016 # $names in single quotes are hostile text or jq's
set -euo pipefail
here=$(cd "$(dirname "$0")/.." && pwd)
bin=${KOMBINAT_BIN:?KOMBINAT_BIN must point at the built kombinat binary}
root=$(mktemp -d)
server_pid=""
cleanup() {
  if [[ -n $server_pid ]]; then kill "$server_pid" 2>/dev/null && wait "$server_pid" 2>/dev/null || true; fi
  rm -rf "$root"
}
trap cleanup EXIT
export KOMBINAT_ROOT=$root NO_COLOR=1
unset KOMBINAT_DATA KOMBINAT_EVENTS KOMBINAT_CONFIG KOMBINAT_BUS
wlog=$root/var/log/modules/notifications.log
fail() {
  printf '✗ notifications follow: %s\n' "$*" >&2
  for f in "$root/serve.log" "$wlog" "$root/stubs/notify.log"; do
    if [[ -f $f ]]; then sed "s|^|   $(basename "$f"): |" "$f" >&2; fi
  done
  exit 1
}

stubs=$root/stubs
mkdir -p "$stubs" "$root/home" "$root/modules" "$root/config"
export PATH="$stubs:$PATH" HOME=$root/home
cat >"$stubs/kn-notify" <<'EOF'
#!/bin/sh
for a; do printf '[%s]' "$a"; done >>"$(dirname "$0")/notify.log"
echo >>"$(dirname "$0")/notify.log"
EOF
chmod +x "$stubs/kn-notify"
: >"$stubs/notify.log"
count() { wc -l <"$stubs/notify.log" | tr -d ' '; }
wait_for() { # wait_for WHAT COMMAND...: at most 20 s
  local what=$1
  shift
  for ((i = 0; i < 200; i++)); do
    if "$@"; then return 0; fi
    sleep 0.1
  done
  fail "timeout: $what"
}
has() { [[ $(count) -ge $1 ]]; }
# told N TEXT: the Nth message is the newest one, and is exactly TEXT.
told() {
  wait_for "message $1" has "$1"
  [[ $(count) == "$1" && $(tail -n 1 "$stubs/notify.log") == "$2" ]] || fail "message $1 should be the only new one: $2"
}
quiet() { # quiet N: nothing follows message N, longer than gather_seconds
  sleep 4.5
  [[ $(count) == "$1" ]] || fail "expected no message after number $1"
}

cp -R "$here" "$root/modules/notifications"
cp -R "$here/../approvals" "$root/modules/approvals"
# The stub: it writes the event line it is given.
cp -R "$here/../hello" "$root/modules/worker"
find "$root/modules/worker" -type f -exec sed -i 's/hello/worker/g' {} +
sed -i 's/worker\.greeted/worker.failed/' "$root/modules/worker/module.json"
printf '#!/bin/sh\nprintf "%%s\\n" "$1" >>"$KOMBINAT_EVENTS"\n' >"$root/modules/worker/src/cli.sh"

config() { # config [LINE...]: the module's config, with LINEs in [module.follow]
  {
    printf '[module]\nfind_session = false\n[module.notifier]\ncommand = "kn-notify"\n[module.player]\ncommand = ""\n[module.follow]\ngather_seconds = 3\n'
    printf '%s\n' "$@"
  } >"$root/config/notifications.local.toml"
}
core() { printf '[api]\nport = 0\n[modules]\ngrants = [%s]\n' "$1" >"$root/config/core.local.toml"; }
serve() {
  rm -f "$root/var/run/api.json"
  "$bin" serve >"$root/serve.log" 2>&1 &
  server_pid=$!
  wait_for "the server" test -s "$root/var/run/api.json"
}
unserve() {
  kill -TERM "$server_pid"
  wait "$server_pid" || fail "the server exited non-zero"
  server_pid=""
}
starts=0
follows() { # one more start of the worker reached the log
  [[ -f $wlog && $(grep -c ' following ' "$wlog") -gt $starts ]]
}
following() {
  wait_for "the worker" follows
  starts=$(grep -c ' following ' "$wlog")
}
approvals() { "$bin" module run approvals -- "$@" >/dev/null || fail "approvals $*"; }
job_failed() { # job_failed ID ACTOR
  "$bin" module run worker -- "$(jq -cn --argjson id "$1" --arg by "$2" '{action: "worker.failed", subject: "job/\($id)",
    summary: "job \($id) failed: SECRET", payload: {job: $id, agent: "echo", requested_by: $by, error: "SECRET"}}')" >/dev/null || fail "job event"
}

config
core '"notifications:env"'
"$bin" module check >/dev/null 2>&1 || fail "module check: $("$bin" module check 2>&1)"
for m in approvals notifications worker; do "$bin" module enable "$m" >/dev/null 2>&1 || fail "enable $m"; done

# Without the new grants nothing changes: no process, no message.
serve
approvals request exec "Old one" "echo old"
quiet 0
[[ ! -e $wlog ]] || fail "without the worker grant nothing may run"
got=$("$bin" module run notifications status)
grep -qxF 'following: off (not granted: worker, events.read)' <<<"$got" || fail "status without grants"
unserve

# First start with the grants: nothing old.
core '"notifications:*"'
serve
following
quiet 0
got=$("$bin" module run notifications status)
grep -qxF 'following: approvals.request' <<<"$got" || fail "status with grants"

# One waiting request, one message; the title and the detail stay in the log. A read request is approved by policy.
approvals request read "Policy SECRET" "cat SECRET"
approvals request exec 'Run agent x: SECRET $(touch pwned)' "echo SECRET" --subject job/7 --requester worker
told 1 '[-a][Kombinat][-u][normal][--][Waiting for your stamp: request 3 (exec)][worker, job/7. Open Approvals in Kombinat.]'
quiet 1
sent=$("$bin" --json log --action notifications.sent)
jq -e 'length == 1 and .[0].actor == "module:notifications" and .[0].payload.desktop == "sent"' <<<"$sent" >/dev/null || fail "event: $sent"
[[ $sent != *SECRET* ]] || fail "the message must not repeat the request"

# A burst is one message, without the request that got its stamp in the meantime.
approvals request exec "Four" "4"
approvals request write "Five" "5"
approvals request exec "Six" "6"
approvals approve 6
told 2 '[-a][Kombinat][-u][normal][--][2 requests wait for your stamp][#4 exec, #5 write. Open Approvals in Kombinat.]'
job_failed 1 cli # not in the default list
quiet 2

# A restart repeats nothing, and tells what came while nobody listened and still waits.
unserve
approvals request exec "Seven" "7"
approvals request exec "Eight" "8"
approvals reject 7 --reason no
serve
following
told 3 '[-a][Kombinat][-u][normal][--][Waiting for your stamp: request 8 (exec)][operator. Open Approvals in Kombinat.]'
unserve
serve
following
quiet 3

# Failed work, when config lists it: only what no module asked for. In Polish. An unknown name is ignored.
config 'events = ["approvals.request", "worker.failed", "core.module.run"]' 'locale = "pl"'
stopped() { [[ $("$bin" --json log --action core.module.worker.stop | jq length) -gt $1 ]]; }
restart() {
  local stops
  stops=$("$bin" --json log --action core.module.worker.stop | jq length)
  "$bin" module stop notifications >/dev/null 2>&1
  wait_for "the end of the worker" stopped "$stops"
  "$bin" module start notifications >/dev/null 2>&1
  following
}
restart
grep -q 'ignored, not one of .*: core.module.run$' "$wlog" || fail "an unknown event must be named"
job_failed 21 module:dispatcher
job_failed 22 cli
told 4 '[-a][Kombinat][-u][critical][--][Praca się nie powiodła][job/22 (echo)]'
for n in 31 32 33 34 35 36 37; do job_failed "$n" web; done
told 5 '[-a][Kombinat][-u][critical][--][Nieudane prace: 7][job/31 (echo), job/32 (echo), job/33 (echo), job/34 (echo), job/35 (echo) i jeszcze 2]'

# An empty list follows nothing and forgets the position.
config 'events = []'
restart
approvals request exec "Nine" "9"
quiet 5
[[ ! -e $root/var/modules/notifications/follow-cursor ]] || fail "an empty list must forget the position"
[[ $("$bin" --json log --action core.module.worker.exit) == "[]" ]] || fail "the worker must not exit by itself"
unserve

# The toast wrapper: a constant program, the texts on stdin as base64.
cat >"$stubs/powershell.exe" <<'EOF'
#!/bin/sh
d=$(dirname "$0")
for a; do printf '%s\n' "$a"; done >"$d/ps.args"
while IFS= read -r l; do printf '%s' "$l" | base64 -d; echo '|'; done >"$d/ps.stdin"
EOF
chmod +x "$stubs/powershell.exe"
toast() { sh "$here/src/toast-wsl.sh" "$@"; }
toast -a Kombinat -u normal -- "Plain" "text"
cp "$stubs/ps.args" "$stubs/ps.first"
toast --sound -a Kombinat -u critical -- "'; \$(touch $root/pwned) \"<b>" $'zażółć `id`\n--x'
cmp -s "$stubs/ps.args" "$stubs/ps.first" || fail "a text reached the program"
[[ $(cat "$stubs/ps.stdin") == "sound|"$'\n'"Kombinat: '; \$(touch $root/pwned) \"<b>|"$'\n'$'zażółć `id`\n--x|' ]] || fail "toast stdin: $(cat "$stubs/ps.stdin")"
if grep -q '"' "$stubs/ps.args"; then fail "the program must hold no double quote"; fi
if toast 2>/dev/null || toast --bad x 2>/dev/null; then fail "usage errors must be refused"; fi
[[ ! -e $root/pwned ]] || fail "a text ran as a command"
# As the notifier in config the wrapper needs no full path.
printf '[module.notifier]\ncommand = "sh src/toast-wsl.sh"\n' >"$root/config/notifications.local.toml"
got=$("$bin" module run notifications send "done" "From config" "body")
grep -qxF 'desktop: sent' <<<"$got" || fail "the wrapper as notifier"
[[ $(cat "$stubs/ps.stdin") == $'silent|\nKombinat: From config|\nbody|' ]] || fail "the wrapper got: $(cat "$stubs/ps.stdin")"
printf '✓ notifications: following the log and the toast wrapper passed\n'
