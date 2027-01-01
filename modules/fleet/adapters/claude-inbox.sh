#!/usr/bin/env bash
# A hook of Claude Code, set by claude.sh for a job that takes messages: after a step of the agent it hands over what
# the human has written to this job since. claude-inbox.sh BOX MARK; the hook's input is on stdin. Whatever goes wrong,
# the work goes on: it always exits 0, and a message that was not handed over stays in the box.
box=$1 mark=$2 most=8000
shopt -s nullglob
input=$(cat)
new=("$box"/*.msg)
((${#new[@]})) || exit 0
# Agents that the agent starts run the same hook, with their own id in it: the message is not for them.
event=$(jq -er 'select((.agent_id // "") == "") | .hook_event_name' <<<"$input" 2>/dev/null) || exit 0
text="" took=() size=0
for f in "${new[@]}"; do
  n=$(wc -c <"$f" 2>/dev/null) || continue
  ((size == 0 || size + n <= most)) || break
  # Two steps may end at once: who renames the file hands it over.
  mv "$f" "${f%.msg}.got" 2>/dev/null || continue
  took+=("${f%.msg}") size=$((size + n))
  text+=$(<"${f%.msg}.got")$'\n\n'
done
((${#took[@]})) || exit 0
jq -cn --arg e "$event" --arg m "$mark" --arg t "$text" '{hookSpecificOutput: {hookEventName: $e, additionalContext:
  ("--- message from the human, " + $m + " ---\n" + $t + "--- end of the message, " + $m + " ---")}}' ||
  for f in "${took[@]}"; do mv "$f.got" "$f.msg"; done
exit 0
