#!/usr/bin/env bash
# Claude Code in print mode. read: no tools of its own. full: every
# permission skipped (the agent is tier exec). look: reading tools only, kept
# by Claude Code itself to the web, to the folders given, or to both. MCP servers come only from
# --mcp-config, never from the user's or the project's own Claude config;
# the conversation is saved only for a job that asks for it.
here=$(cd "$(dirname "$0")" && pwd)
can="mcp session look"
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

# True when `claude` is a Windows program or a small script that starts one
# (WSL): it knows folders by their Windows names only.
windows_claude() {
  local p
  command -v wslpath >/dev/null || return 1
  p=$(readlink -f "$(command -v claude)")
  case $(head -c 2 "$p" | tr -d '\0') in
    MZ) return 0 ;;
    '#!') [[ $(stat -c %s "$p") -lt 4096 ]] && grep -qi '\.exe' "$p" ;;
    *) return 1 ;;
  esac
}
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
elif [[ $access == look ]]; then
  [[ -z $mcp ]] || usage "--access look takes no --mcp-config"
  # --restricted closes everything outside the job's empty directory and the
  # folders of --add-dir, for tools and for @file in the prompt alike, and leaves
  # out the user's own settings and instructions. A Claude Code too old for the
  # flag refuses to start.
  args+=(--restricted --permission-mode dontAsk --disable-slash-commands)
  tools=()
  if ((${#folders[@]})); then
    tools+=(Read Grep Glob)
    windows=""
    ! windows_claude || windows=1
    for d in "${folders[@]}"; do
      # The fleet looked at the folder when the job was queued; look again.
      [[ -d $d && $(realpath -e -- "$d") == "$d" ]] || usage "--folder $d is gone or is a link"
      [[ -z $windows ]] || d=$(wslpath -w "$d")
      args+=(--add-dir "$d")
    done
  fi
  if [[ -n $web ]]; then
    tools+=(WebSearch WebFetch)
    args+=(--allowedTools "WebSearch,WebFetch")
  fi
  args+=(--tools "$(IFS=, && printf '%s' "${tools[*]}")")
else
  # Without tools, @file in a prompt would still attach any file of the disk:
  # --restricted closes that too.
  args+=(--restricted --tools "")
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
