#!/usr/bin/env bash
# Claude Code in print mode. read: no tools of its own. full: every
# permission skipped (the agent is tier exec). MCP servers come only from
# --mcp-config, never from the user's or the project's own Claude config;
# the conversation is saved only for a job that asks for it.
here=$(cd "$(dirname "$0")" && pwd)
can="mcp session"
# shellcheck source=lib.sh
. "$here/lib.sh"
parse_flags "$@"
if [[ -n $resume ]]; then
  # Claude Code keeps a conversation as projects/DIRECTORY/ID.jsonl.
  saved=${CLAUDE_CONFIG_DIR:-${HOME:?}/.claude}/projects
  found=("$saved"/*/"$resume.jsonl")
  if [[ ! -s ${found[0]} ]]; then
    printf 'claude.sh: the saved conversation %s is gone (or was never saved)\n' "$resume" >&2
    exit 4
  fi
fi
[[ -z $check ]] || exit 0
need claude
args=(-p --strict-mcp-config)
if [[ -n $resume ]]; then
  args+=(--resume "$resume")
elif [[ -n $session ]]; then
  args+=(--session-id "$session")
else
  args+=(--no-session-persistence)
fi
[[ -z $mcp ]] || args+=(--mcp-config "$mcp")
if [[ $access == full ]]; then
  args+=(--dangerously-skip-permissions)
else
  args+=(--tools "")
  if [[ -n $mcp ]]; then
    # Print mode has nobody to ask: without this every call is refused.
    need jq
    allow=$(jq -er '.mcpServers | keys | map("mcp__" + .) | join(",")' <<<"$mcp") || usage "--mcp-config names no servers"
    args+=(--allowedTools "$allow")
  fi
fi
[[ -z $model ]] || args+=(--model "$model")
[[ -z $effort ]] || args+=(--effort "$effort")
exec claude "${args[@]}"
