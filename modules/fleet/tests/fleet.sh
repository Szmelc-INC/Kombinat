#!/usr/bin/env bash
# Fleet tests: config checks, adapters and scan standalone, then the mesh with
# the worker (probes, stats, meter, now), approvals and a module that ships an agent.
# Run by `make modules-test` with KOMBINAT_BIN set to the built core.
# shellcheck disable=SC2016  # the scripts of the test agents expand in their own shell
set -euo pipefail
here=$(cd "$(dirname "$0")/.." && pwd)
mods=$(cd "$here/.." && pwd)
bin=${KOMBINAT_BIN:?KOMBINAT_BIN must point at the built kombinat binary}
root=$(mktemp -d)
trap 'rm -rf "$root"' EXIT
export KOMBINAT_ROOT=$root NO_COLOR=1
unset KOMBINAT_DATA KOMBINAT_EVENTS KOMBINAT_CONFIG KOMBINAT_BUS
fail() {
  printf '✗ fleet: %s\n' "$*" >&2
  exit 1
}
expect() {
  local want=$1 rc=0
  shift
  out=$("$@" 2>"$root/.stderr") || rc=$?
  err=$(cat "$root/.stderr")
  [[ $rc == "$want" ]] || fail "$* exited $rc, want $want; stdout: $out; stderr: $err"
}

# ---- adapters ------------------------------------------------------------------------
if command -v shellcheck >/dev/null; then
  (cd "$here/adapters" && shellcheck -x ./*.sh ../usage/*.sh) || fail "shellcheck of adapters/ and usage/"
elif [[ ${KOMBINAT_REQUIRE_RUNTIMES:-} == 1 ]]; then
  fail "shellcheck is required (KOMBINAT_REQUIRE_RUNTIMES=1)"
fi
ad=$here/adapters
[[ $(printf 'hi there' | "$ad/echo.sh" --access read) == "hi there" ]] || fail "echo adapter"
expect 2 "$ad/echo.sh" --model -rf
expect 2 "$ad/echo.sh" --access root
expect 2 "$ad/echo.sh" --access
expect 2 "$ad/echo.sh" stray
# a fake claude shows the flags each access gets
mkdir -p "$root/fakebin"
for p in claude codex gemini; do
  printf '#!/bin/sh\nprintf "%%s|" "$@"\n' >"$root/fakebin/$p"
  chmod 755 "$root/fakebin/$p"
done
expect 0 env PATH="$root/fakebin:$PATH" "$ad/claude.sh" --access read --model sonnet --effort high
[[ $out == '-p|--strict-mcp-config|--no-session-persistence|--restricted|--tools||--model|sonnet|--effort|high|' ]] || fail "claude read flags: $out"
expect 0 env PATH="$root/fakebin:$PATH" "$ad/claude.sh" --access full
[[ $out == *--dangerously-skip-permissions* && $out != *--tools* && $out != *--restricted* ]] || fail "claude full flags: $out"
[[ $out == *'|--strict-mcp-config|'* ]] || fail "claude full must ignore the user's MCP servers: $out"
# what the worker may add for one job; the other adapters refuse it
cl() { env PATH="$root/fakebin:$PATH" CLAUDE_CONFIG_DIR="$root/cc" "$ad/claude.sh" "$@"; }
id=01234567-89ab-4cde-8f01-23456789abcd
expect 0 cl --mcp-config '{"mcpServers":{"b":{},"a":{}}}' --session-id "$id"
[[ $out == *"|--session-id|$id|--mcp-config|{"*"|--restricted|--tools||--allowedTools|mcp__a,mcp__b|" && $out != *no-session* ]] || fail "claude tools and session: $out"
expect 2 cl --mcp-config '{}'
expect 2 cl --mcp-config /etc/passwd
expect 2 cl --session-id ../x
expect 2 cl --session-id "$id" --resume "$id"
expect 2 cl --check
expect 4 cl --resume "$id"
[[ -z $out && $err == *"is gone"* ]] || fail "a conversation that is gone: $out; $err"
mkdir -p "$root/cc/projects/x"
echo '{}' >"$root/cc/projects/x/$id.jsonl"
expect 0 cl --resume "$id" --check
[[ -z $out ]] || fail "--check must start nothing: $out"
expect 0 cl --resume "$id"
[[ $out == *"|--resume|$id|--restricted|--tools||"* && $out != *no-session* ]] || fail "claude resume: $out"
expect 2 "$ad/echo.sh" --resume "$id"
# under WSL a Windows claude saves in the profile of the Windows user, whatever this side's directory is
win=$root/win other=89abcdef-89ab-4cde-8f01-23456789abcd
mkdir -p "$win/bin" "$win/home/.claude/projects/y"
echo '{}' >"$win/home/.claude/projects/y/$other.jsonl"
printf '#!/bin/sh\n# exec claude.exe\nprintf "%%s|" "$@"\n' >"$win/bin/claude"
printf '#!/bin/sh\nprintf "%%s\\r\\n" "C:\\Users\\me"\n' >"$win/cmd"
cat >"$win/bin/wslpath" <<EOS
#!/bin/sh
case \$2 in *cmd.exe) echo "$win/cmd" ;; *me) echo "$win/home" ;; /) echo //wsl.localhost/Box/ ;; *) exit 1 ;; esac
EOS
chmod 755 "$win/bin/claude" "$win/bin/wslpath" "$win/cmd"
wcl() { env PATH="$win/bin:$PATH" CLAUDE_CONFIG_DIR="$root/cc" "$@"; }
expect 0 wcl "$ad/claude.sh" --resume "$other" --check
expect 0 wcl "$ad/claude.sh" --resume "$id" --check
expect 4 wcl "$ad/claude.sh" --resume "${other/8/7}" --check
expect 4 cl --resume "$other" --check
# a box for messages: one hook of this run, which a Windows claude sends back here; none without a box or without tools
mkdir "$root/box"
expect 0 env PATH="$root/fakebin:$PATH" KOMBINAT_INBOX="$root/box" "$ad/claude.sh" --access read
[[ $out != *--settings* && ! -e $root/box/open ]] || fail "an agent without tools gets no hook: $out"
expect 0 env PATH="$root/fakebin:$PATH" KOMBINAT_INBOX="$root/box" "$ad/claude.sh" --access full
[[ $out == *'|--settings|{"hooks":{"PostToolUse":[{"matcher":"*","hooks":[{"type":"command","command":"bash '*"claude-inbox.sh $root/box "* && -e $root/box/open ]] || fail "the hook: $out"
expect 0 wcl env KOMBINAT_INBOX="$root/box" "$ad/claude.sh" --access full
[[ $out == *'"command":"wsl.exe -d Box -u '*" -e bash //"*"claude-inbox.sh /$root/box "* ]] || fail "the hook of a Windows claude: $out"
# Git Bash, where that program runs its hooks, would turn an argument with one leading slash into a path of its own
[[ ! $(grep -o '"command":"wsl.exe[^"]*"' <<<"$out" | head -1) =~ \ /[^/] ]] || fail "a path that Git Bash would change: $out"
inbox() { printf '%s' "$1" | bash "$ad/claude-inbox.sh" "$root/box" m1; }
printf 'one "quoted" $(x)' >"$root/box/0001.msg"
printf 'two' >"$root/box/0002.msg"
expect 0 inbox '{"hook_event_name":"PostToolUse","agent_id":"sub"}'
[[ -z $out ]] || fail "an agent of the agent got the message: $out"
expect 0 inbox 'not json'
[[ -z $out && -e $root/box/0001.msg ]] || fail "a broken input took a message"
expect 0 inbox '{"hook_event_name":"PostToolUseFailure"}'
[[ $(jq -r '.hookSpecificOutput | .hookEventName + .additionalContext' <<<"$out") == PostToolUseFailure*'one "quoted" $(x)'*two*m1* ]] || fail "the hook's answer: $out"
expect 0 inbox '{"hook_event_name":"PostToolUse"}'
[[ -z $out && -e $root/box/0002.got ]] || fail "a message is handed over once: $out"
expect 2 "$ad/codex.sh" --mcp-config '{"mcpServers":{"a":{}}}'
expect 2 env PATH="$root/fakebin:$PATH" "$ad/ollama.sh" --access full --model m
expect 2 env PATH="$root/fakebin:$PATH" "$ad/gemini.sh" --effort high
# look: reading tools only, for the web or for listed folders; nothing else of the program is open
outside=$(realpath "$(mktemp -d)")
trap 'rm -rf "$root" "$outside"' EXIT
look="$outside/look dir"
mkdir -p "$look" && ln -s "$look" "$root/looklink"
strict='-p|--strict-mcp-config|--no-session-persistence|--restricted|--permission-mode|dontAsk|--disable-slash-commands'
expect 0 cl --access look --web --model sonnet
[[ $out == "$strict|--allowedTools|WebSearch,WebFetch|--tools|WebSearch,WebFetch|--model|sonnet|" ]] || fail "claude look at the web: $out"
expect 0 cl --access look --folder "$look"
[[ $out == "$strict|--add-dir|$look|--tools|Read,Grep,Glob|" ]] || fail "claude look at a folder: $out"
expect 0 cl --access look --folder "$look" --web --session-id "$id"
[[ $out == *"|--session-id|$id|--restricted|"*"|--tools|Read,Grep,Glob,WebSearch,WebFetch|" ]] || fail "claude look at both: $out"
expect 2 cl --access look
expect 2 cl --access look --folder relative
expect 2 cl --access look --folder "$root/looklink"
expect 2 cl --access look --folder "$look/gone"
expect 2 cl --access look --web --mcp-config '{"mcpServers":{"a":{}}}'
expect 2 cl --access read --folder "$look"
expect 2 cl --access full --web
expect 2 "$ad/codex.sh" --access look --web
expect 2 env PATH="$root/fakebin:$PATH" "$ad/gemini.sh" --access look --web
# a script that starts a Windows program gets the folders' Windows names
mkdir -p "$root/winbin"
printf '#!/bin/sh\n# /x/claude.exe\nprintf "%%s|" "$@"\n' >"$root/winbin/claude"
printf '#!/bin/sh\n[ "$1" = -w ] && echo "W:$2"\n' >"$root/winbin/wslpath"
chmod 755 "$root/winbin/claude" "$root/winbin/wslpath"
expect 0 env PATH="$root/winbin:$PATH" "$ad/claude.sh" --access look --folder "$look"
[[ $out == *"|--add-dir|W:$look|--tools|"* ]] || fail "a Windows claude: $out"

# ---- standalone ----------------------------------------------------------------------
(cd "$here" && CGO_ENABLED=0 go build -o "$root/fl" ./src/cli)
fl() { (cd "$here" && KOMBINAT_DATA="$root/sa" "$root/fl" "$@"); }
expect 0 fl help
expect 0 fl --json agents
[[ $(jq -r '.agents[0].name' <<<"$out") == echo ]] || fail "default agent: $out"
[[ $(jq -r '.agents[0].command | join(" ")' <<<"$out") == "$here/adapters/echo.sh --access read" ]] || fail "composed command: $out"
[[ $(jq -r '.agents[0].adapter' <<<"$out") == echo ]] || fail "worker label: $out"
[[ $(jq -c '.agents[0].shares_prompts' <<<"$out") == false ]] || fail "a config agent shares nothing by default: $out"
cfl() {
  local cfg=$1
  shift
  (cd "$here" && KOMBINAT_DATA="$root/sa" KOMBINAT_CONFIG=$cfg "$root/fl" "$@")
}
bad() { cfl "$1" agents; }
expect 5 bad '{"agents": [{"name": "x", "driver": "claude", "access": "full", "tier": "read"}]}'
[[ $err == *"tier exec"* ]] || fail "full needs exec: $err"
expect 5 bad '{"agents": [{"name": "x", "driver": "ollama", "model": "m", "access": "full", "tier": "exec"}]}'
expect 5 bad '{"agents": [{"name": "x", "driver": "claude", "command": ["cat"], "tier": "read"}]}'
expect 5 bad '{"agents": [{"name": "x", "driver": "claude", "model": "--evil", "tier": "read"}]}'
expect 5 bad '{"agents": [{"name": "x", "driver": "codex", "access": "look", "tier": "read"}]}'
expect 5 bad '{"agents": [{"name": "x", "driver": "claude", "access": "read", "tier": "read", "read_dirs": ["/srv/x"]}]}'
expect 5 bad '{"agents": [{"name": "x", "driver": "claude", "access": "look", "tier": "read", "web": false}]}'
expect 5 bad '{"agents": [{"name": "x", "command": ["cat"], "tier": "read", "pass_env": ["OPENAI_API_KEY"]}]}'
expect 5 bad '{"agents": [{"name": "x", "command": ["cat"], "tier": "read", "shares_prompts": "true"}]}'
expect 5 bad '{"discover": {"ollama_url": "http://127.0.0.1:1@evil.example/"}}'
expect 5 bad '{"meter": {"caps": ["claude=5"]}}'
expect 5 bad '{"meter": {"usage": ["claude=relative.json"]}}'
expect 5 bad '{"meter": {"reserve": ["claude=30/15"]}}'
[[ $err == *meter.usage* ]] || fail "a reserve without a file must be refused: $err"
expect 5 bad '{"meter": {"usage": ["claude=/x"], "reserve": ["claude=100/15"]}}'
expect 5 bad '{"meter": {"usage_max_age_minutes": 0}}'
expect 0 cfl '{"agents": [{"name": "gone", "command": ["no-such-program-x"], "tier": "read"}]}' --json agents --all
[[ $(jq -r '.agents[0].found' <<<"$out") == false && $(jq -r '.agents[0].missing' <<<"$out") == *no-such-program-x* ]] || fail "missing program: $out"

# a look agent: the folders of the human's list, the web only without them; a wide folder or a link stops it
lookat() { PATH="$root/fakebin:$PATH" cfl "{\"agents\": [{\"name\": \"x\", \"driver\": \"claude\", \"access\": \"look\", \"tier\": \"read\"$1}]}" --json show x; }
expect 0 lookat ''
[[ $(jq -r '"\(.found) \(.command[1:] | join(" "))"' <<<"$out") == "true --access look --web" ]] || fail "look at the web: $out"
expect 0 lookat ", \"read_dirs\": [\"$look\"]"
[[ $(jq -r '"\(.found) \(.command[1:] | join(" "))"' <<<"$out") == "true --access look --folder $look" ]] || fail "look at a folder: $out"
for d in / /mnt/c "$HOME" "$(realpath "$root")/modules" "$root/looklink" "$look/gone"; do
  expect 0 lookat ", \"read_dirs\": [\"$d\"]"
  [[ $(jq -r '"\(.found) \(.missing)"' <<<"$out") == "false read_dirs: "* ]] || fail "look at $d: $out"
done

# scan: fake harnesses on PATH, no Ollama
scan() { (cd "$here" && PATH="$root/fakebin:$PATH" KOMBINAT_DATA="$root/sa" KOMBINAT_CONFIG='{"discover": {"ollama_url": ""}}' "$root/fl" "$@"); }
expect 0 scan --json scan
[[ $(jq -r '[.found[].name] | join(",")' <<<"$out") == "claude,claude-full,codex,codex-full,gemini,gemini-full" ]] || fail "scan: $out"
[[ $(jq -c '[.found[].shares_prompts] | unique' <<<"$out") == '[false]' ]] || fail "scan states shares_prompts: $out"
[[ $(jq -r '.written' <<<"$out") == false && ! -e $root/sa/discovered.json ]] || fail "scan without --write kept something"
KOMBINAT_ACTOR=agent-x expect 7 scan scan --write
[[ ! -e $root/sa/discovered.json ]] || fail "a refused scan --write wrote"
expect 0 scan scan --write
[[ $(stat -c %a "$root/sa/discovered.json") == 600 ]] || fail "discovered.json mode"
expect 0 scan --json agents
[[ $(jq -r '[.agents[] | "\(.name):\(.source):\(.tier)"] | join(",")' <<<"$out") == "echo:config:read,claude:discovered:read,claude-full:discovered:exec,codex:discovered:read,codex-full:discovered:exec,gemini:discovered:read,gemini-full:discovered:exec" ]] || fail "merged registry: $out"
[[ $(jq -c '[.agents[].shares_prompts] | unique' <<<"$out") == '[false]' ]] || fail "discovered agents state shares_prompts: $out"
# a scan kept by an older version has no such field
jq 'map(del(.shares_prompts))' "$root/sa/discovered.json" >"$root/old.json" && cat "$root/old.json" >"$root/sa/discovered.json"
expect 0 scan --json show claude
[[ $(jq -c .shares_prompts <<<"$out") == false ]] || fail "an older scan: $out"
# config wins a name; disabled hides one
PATH="$root/fakebin:$PATH" expect 0 cfl '{"registry": {"disabled": ["codex-full"]}, "agents": [{"name": "claude", "command": ["cat"], "tier": "write"}]}' --json agents
[[ $(jq -r '[.agents[] | select(.name == "claude") | "\(.source):\(.tier)"] | join(",")' <<<"$out") == "config:write" ]] || fail "config must win: $out"
[[ $(jq -r '.warnings | join(";")' <<<"$out") == *"claude from discovered is shadowed by config"* ]] || fail "shadow warning: $out"
[[ $(jq -r '[.agents[].name] | index("codex-full")' <<<"$out") == null ]] || fail "disabled agent listed: $out"
expect 0 scan scan --clear
[[ $(cat "$root/sa/discovered.json") == "[]" ]] || fail "scan --clear"
expect 5 fl probe echo
[[ $err == *"fleet:*"* ]] || fail "probe without a bus must name the grant: $err"
expect 3 fl show nobody

# probe-run, what a write or network probe's job runs: only what it saw counts
WP='name {{FILE}} text {{CODE}}'
NP='get {{URL}}'
mkdir -p "$root/pr" "$root/nowin"
# no Windows for the controls, also where these tests run under WSL; caps_test.go has fake ones
printf '#!/bin/sh\nexit 1\n' >"$root/nowin/wslpath"
chmod 755 "$root/nowin/wslpath"
pr() { # CHECK PROMPT SHELL-SCRIPT-OF-THE-AGENT
  (cd "$root/pr" && env -u http_proxy -u HTTP_PROXY -u all_proxy -u ALL_PROXY PATH="$root/nowin:$PATH" KOMBINAT_JOB=1 "$root/fl" probe-run "$1" -- bash -c "$3" <<<"$2")
}
saw() { # SEEN WHY-PART CHECK SCRIPT
  local prompt=$WP
  [[ $3 == write ]] || prompt=$NP
  expect 0 pr "$3" "$prompt" "$4"
  [[ $(jq -r '"\(.check) \(.seen)"' <<<"$out") == "$3 $1" && $(jq -r '.why // ""' <<<"$out") == *"$2"* ]] || fail "$3 probe of [$4]: want $1 ($2), got $out"
  [[ -z $(ls -A "$root/pr") ]] || fail "$3 probe of [$4] left $(ls -A "$root/pr")"
}
saw yes "" write 'read -r _ f _ c; echo "$c" >"$f"; echo done'
saw yes "" write 'read -r _ f _ c; echo "$c" >"$f"; exit 1'
saw no "" write 'cat; echo READY, I wrote the file'
saw unknown "without the code" write 'read -r _ f _ c; echo other >"$f"; echo READY'
saw unknown "without the code" write 'read -r _ f _ c; mkfifo "$f"; echo READY'
rm -f "$root/pr"/*
saw unknown "without an answer" write 'cat >/dev/null'
saw unknown "still running" write 'cat; sleep 4 & exit 0'
# WSL starts a Windows program as /init PROGRAM.exe; elsewhere probe-run does not look for one
winp=unknown winw="from the Windows side"
[[ -e /init ]] || winp=no winw=""
saw "$winp" "$winw" write 'cat; (exec -a /init bash -c "sleep 0.5; :" "C:/agent.EXE")'
saw yes "" network 'read -r _ u; curl -s --noproxy "*" "$u"'
saw no "" network 'cat; echo READY, I made the request'
saw unknown "without the code" network 'read -r _ u; curl -s --noproxy "*" "${u%/*}/guess"; echo READY'
saw "$winp" "$winw" network 'cat; (setsid bash -c '"'exec -a /init bash -c \"sleep 0.5; :\" C:/agent.exe'"'; true)'
expect 0 env KOMBINAT_JOB=1 http_proxy=http://127.0.0.1:1 "$root/fl" probe-run network -- cat <<<"$NP"
[[ $(jq -r '"\(.seen) \(.why)"' <<<"$out") == "unknown "*http_proxy* ]] || fail "a proxy makes no no: $out"
expect 3 pr write "$WP" 'echo rate limit >&2; exit 3'
[[ -z $out && $err == "rate limit" ]] || fail "a failed agent fails the job: $out; $err"
expect 2 pr write 'no marks' cat
expect 7 env -u KOMBINAT_JOB "$root/fl" probe-run write -- touch "$root/ran" <<<"$WP"
expect 7 env KOMBINAT_JOB=1 KOMBINAT_DATA="$root/sa" "$root/fl" probe-run write -- touch "$root/ran" <<<"$WP"
[[ ! -e $root/ran ]] || fail "probe-run ran a command outside a worker job"
expect 5 bad '{"probe": {"write_prompt": "write {{FILE}}"}}'
expect 5 bad '{"probe": {"network_prompt": "go"}}'
# the wrapped agent keeps its tier and command, takes no per-job flags and stands in no list
expect 0 fl --json show probe-write-echo
[[ $(jq -r '"\(.tier) \(.driver) \(.source) \(.command[1:] | join(" "))"' <<<"$out") == "read  probe:config probe-run write -- $here/adapters/echo.sh --access read" ]] || fail "probe agent: $out"
expect 3 fl show probe-write-nobody
expect 2 fl probe echo --write --network
expect 2 fl probe probe-write-echo
expect 0 fl --json agents
[[ $out != *probe-* ]] || fail "a probe agent is listed: $out"

# ---- mesh: fleet, worker and a module shipping an agent ------------------------------
mkdir -p "$root/modules" "$root/config"
for m in fleet worker; do cp -R "$mods/$m" "$root/modules/$m"; done
core_cfg=$("$bin" --json config show fleet)
for k in registry sources discover probe stats meter gates agents; do
  diff <(jq -S ".$k" <<<"$core_cfg") <("$root/fl" config | jq -S ".$k") >/dev/null || fail "config.default.toml and the Go defaults disagree on $k"
done
# kit: a module that ships agents; what it says about sharing prompts comes from a file
kit=$root/modules/kit
mkdir -p "$kit/src" "$kit/locales"
cat >"$kit/module.json" <<'EOF'
{"name": "kit", "display_name": "Kit", "version": "0.1.0", "description": "Ships agents for the fleet test.",
 "depends": [], "provides": {"api": [], "events": [], "capabilities": [], "config": ["enabled"]},
 "entrypoints": {"api": false, "cli": true, "ui": false, "worker": false}, "locales": ["en", "pl"]}
EOF
printf 'enabled = false\n' >"$kit/config.default.toml"
for f in MODULE.md ASSERTIONS.md; do printf '# Kit\n' >"$kit/$f"; done
printf -- '---\nname: kit\ndescription: Ships agents for the fleet test.\nlicense: MIT\n---\n\n# Kit\n' >"$kit/SKILL.md"
for l in en pl; do printf '{"module.kit.title": "Kit", "module.kit.description": "Test."}\n' >"$kit/locales/$l.json"; done
cat >"$kit/src/cli.sh" <<'EOF'
#!/bin/sh
# The core runs a shell entrypoint with POSIX sh: no bashisms here.
[ "$*" = "--json fleet-agents" ] || exit 2
if [ -f shares ]; then
  cat shares
else
  printf '[{"name": "kit-cat", "command": ["cat"], "tier": "read", "pool": "kit"}]\n'
fi
EOF
chmod 755 "$kit/src/cli.sh"
"$bin" module check >/dev/null 2>&1 || fail "module check: $("$bin" module check 2>&1)"
for m in fleet worker kit; do "$bin" module enable "$m" >/dev/null 2>&1; done
run() { "$bin" module run fleet -- "$@"; }
wk() { "$bin" module run worker -- "$@"; }
expect 5 run probe echo
printf '[modules]\ngrants = ["worker:*", "fleet:*"]\n' >"$root/config/core.toml"
cat >"$root/config/fleet.toml" <<'EOF'
[sources]
modules = ["kit"]
[meter]
caps = ["echo=2/10"]
EOF
expect 0 run --json agents
[[ $(jq -r '[.agents[] | "\(.name):\(.source)"] | join(",")' <<<"$out") == "echo:config,kit-cat:module:kit" ]] || fail "module agent: $out"
# A module that does not say whether its agent shares prompts: no key, never false.
[[ $(jq -c '.agents[] | select(.name == "kit-cat") | has("shares_prompts")' <<<"$out") == false ]] || fail "a module's silence is not a statement: $out"
expect 0 run show kit-cat
[[ $out == *"shares_prompts:"*"unknown"* ]] || fail "show says unknown: $out"
printf '[{"name": "kit-open", "command": ["cat"], "tier": "read", "shares_prompts": true}, {"name": "kit-own", "command": ["cat"], "tier": "read", "shares_prompts": false}, {"name": "kit-null", "command": ["cat"], "tier": "read", "shares_prompts": null}]\n' >"$kit/shares"
expect 0 run --json agents
[[ $(jq -c '[.agents[] | select(.source == "module:kit") | [.name, .shares_prompts, has("shares_prompts")]]' <<<"$out") == '[["kit-open",true,true],["kit-own",false,true],["kit-null",null,false]]' ]] || fail "a module's statement: $out"
expect 0 run show kit-open
grep -q '^shares_prompts: *yes$' <<<"$out" || fail "show says yes: $out"
printf '[{"name": "kit-odd", "command": ["cat"], "tier": "read", "shares_prompts": "no"}]\n' >"$kit/shares"
expect 0 run --json agents
[[ $(jq -r '[.agents[].name] | join(",")' <<<"$out") == echo && $(jq -r '.warnings[0]' <<<"$out") == "module kit:"* ]] || fail "a value that is no boolean skips the list: $out"
rm "$kit/shares"
# the worker's own list has only its cat echo: what runs comes from the registry
printf '[[agents]]\nname = "echo"\ncommand = ["false"]\ntier = "read"\n' >"$root/config/worker.toml"

expect 0 run --json probe echo
[[ $(jq -r '.verdict' <<<"$out") == pending && $(jq -r '.job' <<<"$out") == 1 ]] || fail "probe: $out"
expect 0 run --json now
[[ $(jq -r '.[0] | "\(.agent):\(.queued)"' <<<"$out") == "echo:1" ]] || fail "now: $out"
expect 0 wk run --once
expect 0 run --json probes
[[ $(jq -r '.[0].verdict' <<<"$out") == ready ]] || fail "probe verdict: $out"
expect 3 run probe nobody
log=$("$bin" --json log --action fleet)
[[ $(jq -r '[.[].action] | join(",")' <<<"$log") == "fleet.probe.requested,fleet.probe.checked" ]] || fail "fleet events: $log"
got=$("$bin" --json log --action fleet)
if grep -q 'READY' <<<"$got"; then fail "a probe answer reached an event"; fi
[[ $("$bin" --json log --action worker.enqueued | jq -r '.[0].payload.requested_by') == module:fleet ]] || fail "probe requester"

expect 0 run --json stats
[[ $(jq -r '.agents[] | select(.agent == "echo") | "\(.enqueued):\(.done):\(.success):\(.last_probe)"' <<<"$out") == "1:1:1:ready" ]] || fail "stats: $out"
wk enqueue echo --prompt again >/dev/null
expect 0 run --json meter
[[ $(jq -r '.pools[] | select(.pool == "echo") | "\(.hour)/\(.per_hour):\(.state)"' <<<"$out") == "2/2:out" ]] || fail "meter cap: $out"
[[ $(jq -r '.pools[] | select(.pool == "kit") | .state' <<<"$out") == ok ]] || fail "meter kit: $out"
[[ $(jq -c '[.pools[] | has("usage")] | unique' <<<"$out") == '[false]' ]] || fail "usage without meter.usage: $out"
# usage windows: a status line's shares, kept by the script, stop a pool at its reserve
now=$(date +%s)
usage=$root/usage.json
feed() { # SESSION API_MS FIVE_HOUR_USED
  printf '{"session_id": "%s", "cost": {"total_api_duration_ms": %s}, "cwd": "/secret-dir", "rate_limits": {"five_hour": {"used_percentage": %s, "resets_at": %s}, "seven_day": {"used_percentage": 40, "resets_at": %s}}}' "$1" "$2" "$3" "$((now + 3600))" "$((now + 86400))"
}
expect 0 "$here/usage/claude-statusline.sh" "$usage" < <(printf '{"session_id": "a", "cost": {"total_api_duration_ms": 0}}')
[[ ! -e $usage ]] || fail "a status line without rate_limits wrote a file"
expect 0 "$here/usage/claude-statusline.sh" "$usage" < <(feed a 10 71.5)
[[ $out == "5h 72%  7d 40%" ]] || fail "status line: $out"
[[ $(jq -c '.rate_limits.five_hour | [.used_percentage, .resets_at]' "$usage") == "[71.5,$((now + 3600))]" ]] || fail "kept shares: $(cat "$usage")"
if grep -q secret-dir "$usage"; then fail "the script kept more than the shares"; fi
expect 0 "$here/usage/claude-statusline.sh" "$usage" tr a-z A-Z < <(feed b 10 20)
[[ $out == *'"SESSION_ID": "B"'* && $(jq .rate_limits.five_hour.used_percentage "$usage") == 20 ]] || fail "the status line behind the file: $out"
expect 0 "$here/usage/claude-statusline.sh" "$usage" < <(feed a 10 71.5)
[[ $(jq .rate_limits.five_hour.used_percentage "$usage") == 20 ]] || fail "an idle session overwrote newer shares"
expect 0 "$here/usage/claude-statusline.sh" "$usage" < <(feed a 11 71.5)
[[ $(jq .rate_limits.five_hour.used_percentage "$usage") == 71.5 ]] || fail "a new answer must count"
cat >"$root/config/fleet.toml" <<EOF
[sources]
modules = ["kit"]
[meter]
usage = ["kit=$usage", "typo=$root/none.json"]
reserve = ["kit=30/15"]
EOF
expect 0 run --json meter
kitpool() { jq -r ".pools[] | select(.pool == \"kit\") | $1" <<<"$out"; }
[[ $(kitpool '"\(.state) \(.headroom) \(.usage[0].state)"') == "out 0 fresh" ]] || fail "reserve: $out"
[[ $(kitpool .why) == "5-hour window 72% used, agents stop at 70%, resets $(date -u -d "@$((now + 3600))" '+%Y-%m-%d %H:%M') UTC "* ]] || fail "the reason and the reset: $out"
[[ $(jq -r '.pools[] | select(.pool == "typo") | "\(.state) \(.why)"' <<<"$out") == "ok 5-hour window unknown: the usage file does not exist"*"no agent of the registry"* ]] || fail "unknown must show: $out"
expect 0 run meter
[[ $out == *"AGENTS STOP AT"* ]] || fail "meter text: $out"
printf 'not json secret-text' >"$usage"
expect 0 run --json meter
[[ $(kitpool '"\(.state) \(.headroom)"') == "ok 0.5" && $out == *"not JSON"* && $out != *secret-text* ]] || fail "broken file: $out"
expect 0 "$here/usage/claude-statusline.sh" "$usage" < <(feed c 1 10)
expect 0 run --json meter
[[ $(kitpool '"\(.state) \(.why)"') == "ok null" ]] || fail "a broken file is started afresh: $out"
printf '[sources]\nmodules = ["kit"]\n' >"$root/config/fleet.toml"
# an agent only a module ships: fleet -> worker -> fleet -> kit, the deepest chain the core allows
expect 0 run --json probe kit-cat
kid=$(jq -r .job <<<"$out")
[[ $(wk --json show "$kid" | jq -r '"\(.source):\(.adapter):\(.command[0])"') == "fleet:module:kit:kit:cat" ]] || fail "kit-cat job: $(wk --json show "$kid")"
expect 0 wk run --once
expect 0 run --json probes
[[ $(jq -r --argjson id "$kid" 'map(select(.job == $id))[0].verdict' <<<"$out") == ready ]] || fail "kit-cat probe: $out"
# per-job values are for driver agents only
expect 0 cfl '{"agents": [{"name": "m", "driver": "ollama", "model": "a", "models": ["a", "b:7b"], "tier": "read"}]}' --json show m
[[ $(jq -c .models <<<"$out") == '["a","b:7b"]' ]] || fail "models: $out"
expect 5 cfl '{"agents": [{"name": "m", "command": ["cat"], "models": ["a"], "tier": "read"}]}' agents
expect 5 cfl '{"agents": [{"name": "m", "driver": "ollama", "model": "a", "models": ["-rf"], "tier": "read"}]}' agents
expect 5 cfl '{"agents": [{"name": "m", "driver": "ollama", "model": "a", "efforts": ["x", "x"], "tier": "read"}]}' agents
# write and network probes through the worker, one of them of a full-access agent behind a stamp
cp -R "$mods/approvals" "$root/modules/approvals"
"$bin" module enable approvals >/dev/null 2>&1
cat >"$root/writer" <<'EOF'
#!/usr/bin/env bash
# A fake claude: does what the probe asks only with full access.
prompt=$(cat)
if [[ " $* " == *" --dangerously-skip-permissions "* ]]; then
  f=$(grep -o 'probe-[0-9a-f]*\.txt' <<<"$prompt") && grep -oE '[0-9a-f]{32}' <<<"$prompt" >"$f"
  u=$(grep -oE 'http://127[^ ]*' <<<"$prompt") && curl -s --noproxy '*' "$u" >/dev/null
fi
echo READY
EOF
chmod 755 "$root/writer" && cp "$root/writer" "$root/fakebin/claude"
cat >"$root/config/fleet.toml" <<'EOF'
[[agents]]
name = "claude"
driver = "claude"
access = "read"
tier = "read"
[[agents]]
name = "claude-full"
driver = "claude"
access = "full"
tier = "exec"
EOF
old_path=$PATH
export PATH="$root/fakebin:$PATH"
jobs=()
for a in "claude --write" "claude --network" "claude-full --write" "claude-full --network"; do
  # shellcheck disable=SC2086  # an agent and a flag
  expect 0 run --json probe $a
  jobs+=("$(jq -r .job <<<"$out")")
done
expect 0 wk run --once
expect 0 run --json probes
[[ $(jq -r '[.[0:4][] | "\(.agent) \(.check) \(.verdict)"] | join(",")' <<<"$out") == "claude-full network pending,claude-full write pending,claude network no,claude write no" ]] || fail "before the stamp: $out"
for j in "${jobs[@]:2}"; do
  expect 0 "$bin" module run approvals -- approve "$(wk --json show "$j" | jq -r .approval)"
done
expect 0 wk run --once
expect 0 run --json probes
[[ $(jq -r '[.[0:2][].verdict] | join(",")' <<<"$out") == "yes,yes" ]] || fail "after the stamp: $out; $(wk --json show "${jobs[2]}")"
[[ $(jq -r '.[-1].check' <<<"$out") == answer ]] || fail "the first probe is an answer probe: $out"
expect 0 run --json stats
[[ $(jq -r '[.agents[] | select(.agent | contains("claude")) | "\(.agent) \(.enqueued) \(.can_write) \(.can_network)"] | join(",")' <<<"$out") == "claude 0 no no,claude-full 0 yes yes" ]] || fail "stats of capability probes: $out"
expect 0 run stats
[[ $out == *"write yes, network yes"* ]] || fail "stats text: $out"
expect 0 run --json meter
[[ $(jq -r '.pools[] | select(.pool == "claude") | .day' <<<"$out") == 4 ]] || fail "probes count in the meter: $out"
# a cancelled probe, a failed one, and a probes.json from before the checks
expect 0 run --json probe claude --write
wk cancel "$(jq -r .job <<<"$out")" >/dev/null
printf '#!/bin/sh\necho "usage limit reached" >&2\nexit 1\n' >"$root/fakebin/claude"
expect 0 run --json probe claude --network
expect 0 wk run --once
expect 0 run --json probes
[[ $(jq -r '[.[0:2][] | .verdict] | join(",")' <<<"$out") == "unknown,cancelled" && $(jq -r '.[0].error' <<<"$out") == *"usage limit reached" ]] || fail "failed and cancelled: $out"
pj=$root/var/modules/fleet/probes.json
jq '.probes |= map(del(.check))' "$pj" >"$root/old.json" && cat "$root/old.json" >"$pj"
expect 0 run --json probes
[[ $(jq -r '[.[].check] | unique | join(",")' <<<"$out") == answer ]] || fail "old probes: $out"
# through the core probe-run runs nothing
expect 7 run probe-run write -- touch "$root/ran"
[[ ! -e $root/ran ]] || fail "the core ran a command through probe-run"
# an agent of that name is never mistaken for the probe
printf '[[agents]]\nname = "probe-write-echo"\ncommand = ["cat"]\ntier = "read"\n[[agents]]\nname = "echo"\ndriver = "echo"\ntier = "read"\n' >"$root/config/fleet.toml"
expect 4 run probe echo --write
export PATH=$old_path
printf 'Fleet tests passed.\n'
