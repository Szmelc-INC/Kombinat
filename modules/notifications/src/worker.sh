#!/bin/sh
# Notifications worker entrypoint: follows the event log and tells the human
# about the few events in `module.follow.events`. `kombinat serve` keeps it
# running once the module holds the grants `worker` and `events.read`.
# Each message goes out through src/cli.sh, so levels, mute and the sound limit
# hold here too. Titles, details and errors in events are never shown: they can
# hold prompts. Only ids, tiers and plain names leave the log.
# shellcheck disable=SC2016 # $names in single quotes belong to the jq programs
set -eu
cd "$(dirname "$0")/.."

PAGE=200
log() { printf '%s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*" >&2; }
die() { log "$*"; exit 1; }
for tool in curl jq timeout; do
  command -v "$tool" >/dev/null 2>&1 || die "missing $tool: following needs curl, jq and timeout"
done
bus=${KOMBINAT_BUS:-}
[ -n "$bus" ] || die 'no module bus: grant notifications:events.read and restart the core'
cursor=${KOMBINAT_DATA:?KOMBINAT_DATA must be set}/follow-cursor

gather=${KOMBINAT_CFG_MODULE_FOLLOW_GATHER_SECONDS:-5}
case $gather in '' | *[!0-9]* | ????*) gather=5 ;; esac
case ${KOMBINAT_CFG_MODULE_FOLLOW_LOCALE:-en} in pl) texts=locales/pl.json ;; *) texts=locales/en.json ;; esac
events=${KOMBINAT_CFG_MODULE_FOLLOW_EVENTS:-'["approvals.request"]'}
known='["approvals.request","worker.failed","dispatcher.failed","schedule.failed"]'
wrong=$(jq -rn --argjson e "$events" --argjson k "$known" '$e - $k | map(tostring) | join(", ")') || die 'module.follow.events must be a list'
[ -z "$wrong" ] || log "module.follow.events: ignored, not one of $known: $wrong"

events=$(jq -cn --argjson e "$events" --argjson k "$known" '$k - ($k - $e)')

if [ "$events" = '[]' ]; then
  # Nothing to follow. Without a position, a later start tells nothing old.
  rm -f "$cursor"
  log 'following nothing'
  while :; do sleep 3600; done
fi

sent=$(mktemp)
trap 'rm -f "$sent"' EXIT
trap 'exit 0' TERM INT

get() { curl -sS --max-time 40 --unix-socket "$bus" "http://bus/events?$1"; }

# keep ID: the position is on disk before anything is sent, so a restart can
# lose the message it interrupts but never repeats one.
keep() {
  if [ "$1" != "$saved" ]; then
    { printf '%s\n' "$1" >"$cursor.tmp" && mv "$cursor.tmp" "$cursor"; } || die 'cannot store the position'
    saved=$1
  fi
}

# TAKE: [state, answer of the bus] -> state. waiting: requests nobody stamped yet;
# failed: work that failed; count: how many events this page held.
TAKE='
def name: if type == "string" and test("^[A-Za-z0-9][A-Za-z0-9._:-]{0,39}$") then . else "" end;
def ref: if type == "string" and test("^[a-z][a-z0-9-]{0,30}/[0-9]{1,12}$") then . else "" end;
def on($a): $events | index($a) != null;
.[0] as $state | .[1] as $r
| if $r.ok != true then error($r.error // "bad answer") else
  reduce ($r.data | sort_by(.id))[] as $e ($state + {count: ($r.data | length)};
    .after = ([.after, $e.id] | max)
    | if $e.action == "approvals.request" then
        if on($e.action) and $e.payload.request.state == "pending" then
          .waiting += [{ref: $e.subject, id: $e.payload.request.id, tier: ($e.payload.request.tier | name),
            by: ($e.payload.request.requester | name), for: ($e.payload.request.subject | ref)}]
        else . end
      elif ($e.action | IN("approvals.approve", "approvals.reject", "approvals.withdraw")) then
        .waiting |= map(select(.ref != $e.subject))
      # Work asked for by a module is that module'"'"'s to report, or it would be told twice.
      elif on($e.action) and (($e.payload.requested_by // "") | tostring | startswith("module:") | not) then
        .failed += [{ref: ($e.subject | ref), agent: ($e.payload.agent | name)}]
      else . end)
  end'

# TELL: state -> three lines (level, title, body) per message, at most two messages.
TELL='
def say($k; $v): reduce ($v | to_entries[]) as $x ($t[0]["module.notifications.follow." + $k]; split("{" + $x.key + "}") | join($x.value | tostring));
def few(f): (.[:5] | map(f) | join(", ")) + (if length > 5 then say("more"; {count: (length - 5)}) else "" end);
(.waiting | select(length > 0)
  | "attention",
    (if length == 1 then .[0] as $r | say("waiting.one"; {id: $r.id, tier: $r.tier}) else say("waiting.many"; {count: length}) end),
    ((if length == 1 then .[0] | [.by, .for] | map(select(. != "")) | join(", ") else few("#\(.id) \(.tier)") end)
      | (if . == "" then "" else . + ". " end) + say("waiting.where"; {}))),
(.failed | select(length > 0)
  | "error",
    (if length == 1 then say("failed.one"; {}) else say("failed.many"; {count: length}) end),
    few(.ref + (if .agent == "" then "" else " (\(.agent))" end)))'

tell() {
  printf '%s' "$state" | jq -r --slurpfile t "$texts" "$TELL" | while IFS= read -r level && IFS= read -r title && IFS= read -r body; do
    : >"$sent"
    KOMBINAT_EVENTS=$sent timeout 60 sh src/cli.sh send "$level" "$title" "$body" </dev/null >/dev/null || log "a message was not sent (exit $?)"
    while IFS= read -r line; do
      printf '%s' "$line" | curl -sS --max-time 10 --unix-socket "$bus" --data-binary @- http://bus/events \
        | jq -e '.ok' >/dev/null || log 'the event of a message was not written'
    done <"$sent"
  done
}

# The first start tells nothing old; a log that began anew restarts the position.
until newest=$(get limit=1 | jq -er 'if .ok then .data | map(.id) | max // 0 else error(.error) end'); do
  log 'cannot read the event log, trying again'
  sleep 10
done
saved=
if [ -f "$cursor" ]; then saved=$(cat "$cursor"); fi
case $saved in '' | *[!0-9]*) saved=-1 ;; esac
after=$saved
if [ "$saved" -lt 0 ] || [ "$saved" -gt "$newest" ]; then
  after=$newest
  keep "$after"
fi
empty='"waiting":[],"failed":[]}'
state="{\"after\":$after,$empty"
due=0
log "following $events after event $after"

while :; do
  wait=25
  if [ "$due" -gt 0 ]; then
    wait=$((due - $(date +%s)))
    if [ "$wait" -lt 0 ]; then wait=0; elif [ "$wait" -gt 25 ]; then wait=25; fi
  fi
  if ! page=$(get "after=$after&limit=$PAGE&wait=$wait") ||
    ! next=$(printf '%s\n%s' "$state" "$page" | jq -cs --argjson events "$events" "$TAKE"); then
    log 'cannot read the event log, trying again'
    sleep 10
    continue
  fi
  state=$next
  # shellcheck disable=SC2046 # three integers
  set -- $(printf '%s' "$state" | jq -r '.after, .count, (.waiting + .failed | length)')
  after=$1
  if [ "$3" -eq 0 ]; then
    due=0
    keep "$after"
  elif [ "$due" -eq 0 ]; then
    due=$(($(date +%s) + gather))
  fi
  # A full page means there is more to read first: a stamp may already be in it.
  if [ "$2" -ge "$PAGE" ]; then continue; fi
  if [ "$due" -gt 0 ] && [ "$(date +%s)" -ge "$due" ]; then
    keep "$after"
    tell
    state="{\"after\":$after,$empty"
    due=0
  elif [ "$2" -gt 0 ]; then
    sleep 1 # a busy log wakes this loop at most once a second
  fi
done
