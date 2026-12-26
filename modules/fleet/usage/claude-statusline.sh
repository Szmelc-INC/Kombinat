#!/bin/sh
# claude-statusline.sh FILE [COMMAND [ARG...]] — a status line command for
# Claude Code that keeps the subscription's usage shares in FILE for the
# fleet's meter (meter.usage). Claude Code gives them to its status line on
# stdin; nothing here reads a login or asks a server. With COMMAND, that status
# line gets the same stdin and prints; without one, the shares are printed.
# Needs jq. Works under Git Bash too: copy it to where Claude Code runs.
umask 077
file=${1:?usage: claude-statusline.sh FILE [COMMAND [ARG...]]}
shift
input=$(cat)

# A status line also runs again without news (a timer, a key), so an idle
# session would date its old shares as new. They count only when the session's
# API time moved since its last call; sessions holds that time for the last 50.
merge() {
  printf '%s\n%s\n' "$1" "$input" | jq -cs '
    .[0] as $old | .[1] as $new | (now | floor) as $now
    | [$new.session_id, $new.cost.total_api_duration_ms] as $seen
    | ($new.rate_limits // {} | {five_hour, seven_day}
       | map_values(select((.used_percentage? | type) == "number")
         | {used_percentage, resets_at, read_at: $now} | with_entries(select(.value != null)))) as $got
    | if $got == {} or ($seen[1] != null and any($old.sessions[]?; . == $seen)) then $old
      else {rate_limits: (($old.rate_limits // {}) + $got),
            sessions: ([$old.sessions[]? | select(.[0] != $seen[0])] + [$seen] | .[-50:])} end' 2>/dev/null | tr -d '\r' # jq on Windows ends lines with CR LF
}

if command -v jq >/dev/null 2>&1; then
  old='{}'
  [ ! -s "$file" ] || old=$(cat "$file")
  # a broken file is started afresh
  new=$(merge "$old")
  [ -n "$new" ] || { old='{}' && new=$(merge '{}'); }
  if [ -n "$new" ] && [ "$new" != '{}' ] && [ "$new" != "$old" ]; then
    trap 'rm -f "$file.$$"' EXIT
    trap 'exit 1' HUP INT TERM
    mkdir -p "$(dirname "$file")"
    printf '%s\n' "$new" >"$file.$$" && mv -f "$file.$$" "$file"
  fi
  if [ $# = 0 ]; then
    printf '%s\n' "$input" | jq -r '.rate_limits // {}
      | [(.five_hour.used_percentage | numbers | "5h \(round)%"), (.seven_day.used_percentage | numbers | "7d \(round)%")]
      | join("  ")' 2>/dev/null | tr -d '\r'
  fi
elif [ $# = 0 ]; then
  echo 'usage not kept: jq is missing'
fi
[ $# = 0 ] || printf '%s\n' "$input" | "$@"
