#!/usr/bin/env bash
# Approvals module tests: standalone, then inside the mesh through the CLI and
# the API run route, enabled and disabled. Every change must show up in
# `kombinat log` as its approvals.* event followed by the core.module.run that
# counts it. Run by `make modules-test` with KOMBINAT_BIN set to the built
# core; the throwaway server binds 127.0.0.1 only.
set -euo pipefail
here=$(cd "$(dirname "$0")/.." && pwd)
bin=${KOMBINAT_BIN:?KOMBINAT_BIN must point at the built kombinat binary}
root=$(mktemp -d)
server_pid=""
cleanup() {
  if [[ -n $server_pid ]]; then kill "$server_pid" 2>/dev/null || true; fi
  rm -rf "$root"
}
trap cleanup EXIT
export KOMBINAT_ROOT=$root NO_COLOR=1
unset KOMBINAT_DATA KOMBINAT_EVENTS KOMBINAT_CONFIG KOMBINAT_ACTOR

fail() {
  printf '✗ approvals: %s\n' "$*" >&2
  if [[ -f $root/serve.log ]]; then sed 's/^/   serve: /' "$root/serve.log" >&2; fi
  exit 1
}

# expect CODE CMD...: run, keep stdout in $out and stderr in $err, check the exit code.
expect() {
  local want=$1 rc=0
  shift
  out=$("$@" 2>"$root/.stderr") || rc=$?
  err=$(cat "$root/.stderr")
  [[ $rc == "$want" ]] || fail "$* exited $rc, want $want; stdout: $out; stderr: $err"
}

# logged [ACTION...]: the newest events are ACTION... and then the
# core.module.run that counts exactly them, with nothing rejected; $log keeps them.
logged() {
  local want=core.module.run
  if (($#)); then want="$(IFS=,; printf '%s' "$*"),core.module.run"; fi
  log=$("$bin" --json log --tail $(($# + 1)))
  [[ $(jq -r '[.[].action] | join(",")' <<<"$log") == "$want" ]] || fail "log: want $want, got $log"
  [[ $(jq -r '.[-1].payload.events' <<<"$log") == "$#" ]] || fail "run event must count $# module events: $log"
  [[ $(jq -r '.[-1].payload.events_rejected // "none"' <<<"$log") == none ]] || fail "rejected events: $log"
}

run() { "$bin" module run approvals -- "$@"; }

for f in "$here"/src/*.php; do
  php -l "$f" >/dev/null || fail "php -l $f"
done

# ---- standalone: the same files, no core, no events ------------------------
data=$root/standalone
mkdir -p "$data"
sa() { KOMBINAT_DATA=$data php -f "$here/src/cli.php" -- "$@"; }
sa_api() { KOMBINAT_DATA=$data php -f "$here/src/api.php"; }

expect 0 sa request exec "Deploy" "make deploy" --requester bot --subject task/7
[[ $out == "Request #1 (exec, pending): Deploy"* ]] || fail "standalone request: $out"
digest=$(sed -n 's/^digest: //p' <<<"$out")
[[ ${#digest} == 64 ]] || fail "digest: $out"

# Nothing unstamped can be claimed, and a requester cannot stamp itself.
expect 4 sa claim 1 exec --digest "$digest"
expect 4 sa approve 1 --by bot
[[ $err == *"cannot approve"* ]] || fail "self-approval: $err"
expect 2 sa approve 1 --by policy
expect 2 sa reject 1
expect 4 sa approve 1 --digest "${digest//[0-9a-f]/0}"
expect 0 sa approve 1 --digest "$digest" --reason "go on"
expect 4 sa approve 1
expect 4 sa reject 1 --reason late

# A claim needs the digest of what was stamped, and only one of many wins.
expect 2 sa claim 1 exec
expect 4 sa claim 1 exec --digest "${digest//[0-9a-f]/0}"
pids=()
for _ in 1 2 3 4 5 6; do
  sa claim 1 exec --digest "$digest" >/dev/null 2>&1 &
  pids+=($!)
done
won=0
for p in "${pids[@]}"; do
  if wait "$p"; then won=$((won + 1)); fi
done
[[ $won == 1 ]] || fail "$won of 6 parallel claims won, want 1"
expect 4 sa withdraw 1
expect 0 sa --json show 1
[[ $(jq -r '.data.request.state, (.data.stamps | map(.verdict) | join("+"))' <<<"$out" | paste -sd,) == "claimed,approve+claim" ]] || fail "history: $out"
expect 0 sa show 1
[[ $out == *"  make deploy"* && $out == *"approve by operator (local): go on"* ]] || fail "show text: $out"

# A harmless tier in the request never covers exec work.
expect 0 sa --json request read "Sneaky" "rm -rf /"
expect 4 sa claim 2 exec --digest "$(jq -r .data.request.digest <<<"$out")"
[[ $err == *"asked for read"* ]] || fail "tier mismatch: $err"
expect 0 sa withdraw 2

# The database itself refuses edits and deletes.
for sql in "UPDATE requests SET detail = 'rm'" "DELETE FROM requests" "UPDATE stamps SET by = 'x'" "DELETE FROM stamps"; do
  # shellcheck disable=SC2016
  if php -r '$db = new PDO("sqlite:" . $argv[1]); $db->exec($argv[2]);' "$data/approvals.sqlite" "$sql" >/dev/null 2>&1; then fail "allowed: $sql"; fi
done

# Reject, withdraw, the read tier, bad input.
expect 0 sa request write "Edit" "a diff"
expect 0 sa reject 3 --reason "not today"
[[ $out == "Rejected #3 (write, rejected): Edit" ]] || fail "reject: $out"
expect 0 sa request write "Edit again" "a diff"
expect 0 sa withdraw 4
expect 4 sa approve 4
expect 0 sa request read "Look" "cat README.md"
[[ $out == "Request #5 (read, approved): Look"* ]] || fail "read tier: $out"
expect 0 sa --json show 5
[[ $(jq -r '.data.stamps[0].by' <<<"$out") == policy ]] || fail "policy stamp: $out"
expect 2 sa request sudo "Bad tier" "x"
expect 2 sa request exec "Hidden" $'ls \xe2\x80\xae evil'
[[ $err == *invisible* ]] || fail "bidirectional text must be refused: $err"
expect 2 sa request exec "Escape" $'ls \e[2K'
expect 2 sa request exec "Return" $'rm -rf x\rls'
expect 2 sa request exec "No detail" " "
expect 2 sa request exec "Bad subject" x --subject 'a b'
expect 3 sa show 99
expect 2 sa frobnicate
expect 5 php -f "$here/src/cli.php" -- list
[[ $err == *"KOMBINAT_DATA is not set"* ]] || fail "no KOMBINAT_DATA must refuse: $err"
expect 2 sa_api <<<'{"op":"approve","id":"5"}'
expect 2 sa_api <<<'{"op":"list","nope":1}'
expect 2 sa_api <<<'[]'
expect 0 sa_api <<<'{"op":"list","state":"claimed"}'
[[ $(jq -r '.data.requests[0] | .id, has("detail")' <<<"$out" | paste -sd,) == "1,false" ]] || fail "list: $out"

# An approval nobody claimed in time expires.
expect 0 sa --json request exec "Late" "true"
late=$(jq -r .data.request.digest <<<"$out")
expect 0 sa approve 6
# shellcheck disable=SC2016
php -r '$db = new PDO("sqlite:" . $argv[1]); $db->exec("UPDATE requests SET valid_until = \"2000-01-01T00:00:00Z\" WHERE id = 6");' "$data/approvals.sqlite"
expect 4 sa claim 6 exec --digest "$late"
[[ $err == *"state: expired"* ]] || fail "expired claim: $err"
expect 0 sa --json list --state expired
[[ $(jq -r '.data.requests | map(.id) | join(",")' <<<"$out") == 6 ]] || fail "list expired: $out"
expect 0 sa --json list --state approved
[[ $(jq -r '.data.requests | map(.id) | join(",")' <<<"$out") == 5 ]] || fail "list approved: $out"

# Parallel first runs create the database once and all succeed.
fresh=$root/fresh
mkdir -p "$fresh"
pids=()
for _ in 1 2 3 4 5 6; do
  KOMBINAT_DATA=$fresh php -f "$here/src/api.php" <<<'{"op":"list"}' >/dev/null 2>&1 &
  pids+=($!)
done
for p in "${pids[@]}"; do wait "$p" || fail "parallel first run"; done

# ---- the gate: only listed actors stamp ---------------------------------------
gated=$root/gated
mkdir -p "$gated"
as() { KOMBINAT_ACTOR=$1 KOMBINAT_DATA=$gated php -f "$here/src/cli.php" -- "${@:2}"; }
listed() { KOMBINAT_CONFIG='{"gates":{"human_actors":["cli","module:discord"]}}' as "$@"; }

# A refusal comes before the database is even created, and no label opens the gate.
expect 7 as module:discord approve 1
[[ ! -e $gated/approvals.sqlite ]] || fail "a refused stamp opened the database"
expect 0 as module:worker --json request exec "Job" "true" --requester worker
job=$(jq -r .data.request.digest <<<"$out")
for a in module:worker module:discord api core:schedule desktop CLI; do
  expect 7 as "$a" approve 1 --by operator --user 42
  [[ $err == *"\"$a\""*gates.human_actors* ]] || fail "the refusal must name the actor and the key: $err"
  expect 7 as "$a" reject 1 --reason no --by cli
done
expect 7 as api --json approve 1
[[ $(jq -r .error.code <<<"$out") == denied && $out == *token-web* ]] || fail "api refusal: $out"
expect 0 as module:worker --json show 1
[[ $(jq -c '[.data.request.state, (.data.stamps | length)]' <<<"$out") == '["pending",0]' ]] || fail "a refused stamp left a trace: $out"
expect 0 as web approve 1
# The worker spends the stamp, takes back a request and gets the policy's stamp, all unlisted.
expect 0 as module:worker claim 1 exec --digest "$job" --by worker
expect 0 as module:worker request exec "Other" "true"
expect 0 as module:worker withdraw 2
expect 0 as module:worker request read "Look" "ls"
expect 0 as module:worker --json show 3
[[ $(jq -c '.data.stamps | map([.verdict, .by, .actor, .user])' <<<"$out") == '[["approve","policy","module:worker",""]]' ]] || fail "policy stamp: $out"
# A listed module stamps, and the stamp keeps its user.
expect 0 as module:worker request write "From afar" "a diff"
expect 2 listed module:discord approve 4 --user 'a b'
expect 0 listed module:discord approve 4 --by discord --user 20000001
expect 7 listed web reject 4 --reason late
expect 0 as tui show 4
[[ $out == *"approve by discord (module:discord, user 20000001)"* ]] || fail "stamp text: $out"
expect 2 env KOMBINAT_DATA="$gated" php -f "$here/src/api.php" <<<'{"op":"approve","id":4,"user":20000001}'
expect 2 as cli claim 4 write --user 1
for bad in '["a b"]' '"cli"' '[1]' '{"a":"cli"}'; do
  expect 5 env KOMBINAT_DATA="$gated" KOMBINAT_CONFIG="{\"gates\":{\"human_actors\":$bad}}" php -f "$here/src/cli.php" -- list
  [[ $err == *gates.human_actors* ]] || fail "bad config must name its key: $err"
done

# ---- a database of 0.1.0 gets its columns and keeps its rows --------------------
old=$root/old
mkdir -p "$old"
cat >"$old/schema.sql" <<'SQL'
CREATE TABLE requests (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  tier TEXT NOT NULL CHECK (tier IN ('read', 'write', 'exec')),
  title TEXT NOT NULL,
  detail TEXT NOT NULL,
  subject TEXT NOT NULL,
  requester TEXT NOT NULL,
  digest TEXT NOT NULL,
  state TEXT NOT NULL CHECK (state IN ('pending', 'approved', 'rejected', 'withdrawn', 'claimed')),
  valid_until TEXT,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE INDEX requests_state ON requests(state);
CREATE INDEX requests_subject ON requests(subject);
CREATE TABLE stamps (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  request_id INTEGER NOT NULL REFERENCES requests(id),
  verdict TEXT NOT NULL CHECK (verdict IN ('approve', 'reject', 'withdraw', 'claim')),
  by TEXT NOT NULL,
  reason TEXT NOT NULL,
  created_at TEXT NOT NULL
);
CREATE INDEX stamps_request ON stamps(request_id);
CREATE TRIGGER requests_frozen BEFORE UPDATE OF id, tier, title, detail, subject, requester, digest, created_at ON requests
BEGIN SELECT RAISE(ABORT, 'a request is frozen'); END;
CREATE TRIGGER requests_kept BEFORE DELETE ON requests BEGIN SELECT RAISE(ABORT, 'requests are kept'); END;
CREATE TRIGGER stamps_frozen BEFORE UPDATE ON stamps BEGIN SELECT RAISE(ABORT, 'stamps are append-only'); END;
CREATE TRIGGER stamps_kept BEFORE DELETE ON stamps BEGIN SELECT RAISE(ABORT, 'stamps are append-only'); END;
INSERT INTO requests (tier, title, detail, subject, requester, digest, state, created_at, updated_at) VALUES
  ('exec', 'Old and done', 'true', '', 'bot', 'x', 'rejected', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z'),
  ('exec', 'Old and waiting', 'true', '', 'bot', 'y', 'pending', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
INSERT INTO stamps (request_id, verdict, by, reason, created_at) VALUES (1, 'reject', 'operator', 'no', '2026-01-01T00:00:00Z');
PRAGMA user_version = 1;
SQL
# shellcheck disable=SC2016
php -r '(new PDO("sqlite:" . $argv[1]))->exec(file_get_contents($argv[2]));' "$old/approvals.sqlite" "$old/schema.sql"
pids=()
for _ in 1 2 3 4 5 6; do
  KOMBINAT_DATA=$old php -f "$here/src/cli.php" -- list >/dev/null 2>&1 &
  pids+=($!)
done
for p in "${pids[@]}"; do wait "$p" || fail "parallel migration"; done
oldcli() { KOMBINAT_DATA=$old KOMBINAT_ACTOR=cli php -f "$here/src/cli.php" -- "$@"; }
expect 0 oldcli --json show 1
[[ $(jq -c '[.data.request.state] + (.data.stamps[0] | [.by, .reason, .actor, .user])' <<<"$out") == '["rejected","operator","no","",""]' ]] || fail "old stamp: $out"
expect 0 oldcli show 1
[[ $out == *"reject by operator: no"* ]] || fail "old stamp text: $out"
expect 0 oldcli approve 2
expect 0 oldcli --json show 2
[[ $(jq -r '.data.stamps[0].actor' <<<"$out") == cli ]] || fail "new stamp in an old database: $out"
# shellcheck disable=SC2016
if php -r '(new PDO("sqlite:" . $argv[1]))->exec("UPDATE stamps SET user = \"x\"");' "$old/approvals.sqlite" >/dev/null 2>&1; then fail "the new columns can be edited"; fi

# ---- mesh: a throwaway root with only this module --------------------------
mkdir -p "$root/modules" "$root/config"
cp -R "$here" "$root/modules/approvals"
expect 0 "$bin" module check

# The in-code defaults match config.default.toml as the core reads it.
expect 0 "$bin" config show
core_cfg=$(jq -S '.modules.approvals' <<<"$out")
expect 0 sa config
[[ $(jq -S . <<<"$out") == "$core_cfg" ]] || fail "defaults differ: core $core_cfg, module $out"

if run list >/dev/null 2>&1; then fail "a disabled module must not run"; fi
expect 0 "$bin" module enable approvals

out=$(printf 'line one\nline two\n' | "$bin" module run --stdin approvals -- --json request exec "Ship" - --requester bot) || fail "request from stdin"
[[ $(jq -r .data.request.detail <<<"$out") == $'line one\nline two' ]] || fail "detail: $out"
ship=$(jq -r .data.request.digest <<<"$out")
logged approvals.request
[[ $(jq -r '.[0] | .subject + " " + .payload.by + " " + .actor' <<<"$log") == "approval/1 bot cli" ]] || fail "request event: $log"
expect 0 run list
[[ $out == *"#1"*"pending"*"bot"*"Ship"* ]] || fail "list: $out"
logged
expect 4 run claim 1 exec --digest "$ship"
logged
expect 0 run approve 1 --reason "fine"
logged approvals.approve
[[ $(jq -r '.[0].payload | .by + ": " + .reason' <<<"$log") == "operator: fine" ]] || fail "approve event: $log"
expect 0 run claim 1 exec --digest "$ship" --by bot
logged approvals.claim

# Config from the core store: arrays replace.
printf '[gate]\ntiers = []\n[request]\nmax_pending = 1\n' >"$root/config/approvals.local.toml"
expect 0 run request exec "Ungated" "true"
[[ $out == "Request #2 (exec, approved): Ungated"* ]] || fail "gate.tiers: $out"
logged approvals.request
printf '[gate]\ntiers = ["sudo"]\n' >"$root/config/approvals.local.toml"
expect 5 run list
[[ $err == *"gate.tiers"* ]] || fail "bad config must name its key: $err"
printf '[request]\nmax_pending = 1\n' >"$root/config/approvals.local.toml"
expect 0 run request exec "One" "true" --requester bot
expect 4 run request exec "Two" "true" --requester bot
[[ $err == *"max_pending"* ]] || fail "flood: $err"
rm "$root/config/approvals.local.toml"

# A payload too big for one event line falls back to a lean one, never a rejected line.
printf '[request]\ndetail_max_bytes = 60000\n' >"$root/config/approvals.local.toml"
head -c 59990 /dev/zero | tr '\0' '"' | "$bin" module run --stdin approvals -- request exec "Big" - >/dev/null || fail "big detail"
logged approvals.request
[[ $(jq -r '.[0].payload.request.detail_omitted' <<<"$log") == 59990 ]] || fail "lean event: $log"
rm "$root/config/approvals.local.toml"

# ---- mesh: the API run route ------------------------------------------------
# relay stands for any module with modules.call: it sends its stdin to approvals over the bus.
relay=$root/modules/relay
cp -R "$here" "$relay"
rm -r "$relay/src" "$relay/tests" "$relay/ui"
sed -i 's/^name: approvals$/name: relay/' "$relay/SKILL.md"
mkdir "$relay/src"
cat >"$relay/src/cli.sh" <<'SH'
jq -Rsc '{entrypoint: "api", stdin: .}' | curl -sS --unix-socket "$KOMBINAT_BUS" -H 'Content-Type: application/json' -d @- http://bus/modules/approvals/run | jq -r .data.stdout
SH
jq '.name = "relay" | .entrypoints = {api: false, cli: true, ui: false, worker: false} | .grants = ["modules.call"] | .provides = {api: [], events: [], capabilities: [], config: ["enabled"]}' "$here/module.json" >"$relay/module.json"
printf 'enabled = false\n' >"$relay/config.default.toml"
for l in en pl; do sed 's/module\.approvals\./module.relay./' "$here/locales/$l.json" >"$relay/locales/$l.json"; done
printf '[api]\nport = 0\n[modules]\ngrants = ["relay:*"]\n' >"$root/config/core.local.toml"
expect 0 "$bin" module enable relay
through() { out=$(printf '%s' "$1" | "$bin" module run --stdin relay) || fail "relay: $out"; }
expect 0 run request write "Through a module" "a diff"
rid=$(sed -n 's/^Request #\([0-9]*\).*/\1/p' <<<"$out")
through "{\"op\":\"approve\",\"id\":$rid,\"by\":\"operator\"}"
[[ $(jq -r .error.code <<<"$out") == denied && $out == *module:relay* ]] || fail "an unlisted module stamped: $out"
printf '[gates]\nhuman_actors = ["cli", "web", "tui", "module:relay"]\n' >"$root/config/approvals.local.toml"
through "{\"op\":\"approve\",\"id\":$rid,\"by\":\"relay\",\"user\":\"20000001\"}"
[[ $(jq -c '.data.stamps[0] | [.by, .actor, .user]' <<<"$out") == '["relay","module:relay","20000001"]' ]] || fail "a listed module's stamp: $out"
"$bin" --json log --action approvals.approve --tail 1 | jq -e '.[-1] | .actor == "module:relay" and .payload.user == "20000001"' >/dev/null || fail "the event lacks the actor or the user"
rm "$root/config/approvals.local.toml"

(umask 077 && head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n' >"$root/token-web")
mkdir -p "$root/secrets"
mv "$root/token-web" "$root/secrets/token-web"
"$bin" serve >"$root/serve.log" 2>&1 &
server_pid=$!
for _ in {1..100}; do
  [[ -s $root/var/run/api.json ]] && break
  kill -0 "$server_pid" 2>/dev/null || fail "server exited early"
  sleep 0.1
done
[[ -s $root/var/run/api.json ]] || fail "server did not record var/run/api.json"
base="http://127.0.0.1:$(jq -r .port "$root/var/run/api.json")"
# The token goes to curl through a header file, never on a command line.
printf 'Authorization: Bearer %s\n' "$(cat "$root/secrets/api_token")" >"$root/.auth"
printf 'Authorization: Bearer %s\n' "$(cat "$root/secrets/token-web")" >"$root/.auth-web"
auth=$root/.auth

# api METHOD PATH [JSON]: sets $status and $out.
api() {
  local args=(-sS -o "$root/.body" -w '%{http_code}' -H "@$auth" -X "$1")
  if [[ $# -ge 3 ]]; then args+=(-H 'Content-Type: application/json' --data "$3"); fi
  status=$(curl "${args[@]}" "$base$2")
  out=$(cat "$root/.body")
}
# api_run REQUEST [EXIT]: the api entrypoint through the run route; sets $doc to its answer.
api_run() {
  local want=${2:-0}
  api POST /api/modules/approvals/run "$(jq -cn --arg s "$1" '{entrypoint: "api", stdin: $s}')"
  [[ $status == 200 ]] || fail "POST run $1: $status $out"
  [[ $(jq -r .data.exit_code <<<"$out") == "$want" ]] || fail "POST run $1: want exit $want: $out"
  doc=$(jq -r .data.stdout <<<"$out")
}

api_run '{"op":"request","tier":"write","title":"From the API","detail":"a diff","requester":"bot"}'
id=$(jq -r .data.request.id <<<"$doc")
logged approvals.request
[[ $(jq -r '.[0].actor' <<<"$log") == api ]] || fail "api events carry the api actor: $log"
api_run "{\"op\":\"reject\",\"id\":$id,\"reason\":\"no\"}" 7
logged
auth=$root/.auth-web
api_run "{\"op\":\"reject\",\"id\":$id,\"reason\":\"no\"}"
[[ $(jq -r '.data.request.state, .data.stamps[0].reason' <<<"$doc" | paste -sd,) == "rejected,no" ]] || fail "api reject: $doc"
[[ $(jq -r '.data.stamps[0].actor' <<<"$doc") == web ]] || fail "the panel's stamp keeps its actor: $doc"
logged approvals.reject
api_run '{"op":"show","id":999}' 3
logged

# Disabled: the route answers 404 and the data stays.
api POST /api/modules/approvals/disable '{}'
[[ $status == 200 ]] || fail "disable: $status $out"
api POST /api/modules/approvals/run '{"entrypoint":"api","stdin":"{\"op\":\"list\"}"}'
[[ $status == 404 ]] || fail "a disabled module answered: $status $out"
api POST /api/modules/approvals/enable '{}'
api_run "{\"op\":\"show\",\"id\":$id}"
[[ $(jq -r .data.request.state <<<"$doc") == rejected ]] || fail "data must survive disable: $doc"

kill -TERM "$server_pid"
wait "$server_pid" || fail "server exited non-zero on SIGTERM"
server_pid=""
printf '✓ approvals: standalone, CLI and API tests passed\n'
