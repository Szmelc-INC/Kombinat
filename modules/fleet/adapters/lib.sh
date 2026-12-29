# Shared by the fleet's adapters (sourced, not run). The adapter contract:
# the prompt arrives on stdin, the answer goes to stdout, a non-zero exit
# fails the job. Flags: --access read|look|full, --model M, --effort E; a value
# must not start with "-" and holds only letters, digits and ._:/@+-.
# An adapter names in `can`, before parse_flags, what else its program does:
#   mcp      --mcp-config JSON: the MCP servers of this job, and no others
#   session  --session-id UUID: save the conversation under this id
#            --resume UUID: go on with it, or fail when it is gone
#            --check (with --resume): only say whether it is there
#   look     --access look, reading tools only: --web, and --folder DIR for
#            each folder it may read; everything else on the disk is closed
# shellcheck shell=bash disable=SC2034  # the sourcing adapter reads the variables
set -euo pipefail
access=read web="" folders=() model="" effort="" mcp="" session="" resume="" check=""
usage() {
  printf '%s: %s\n' "${0##*/}" "$*" >&2
  exit 2
}
valid() { [[ $1 =~ ^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,127}$ ]]; }
uuid() { [[ $1 =~ ^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$ ]]; }
can_do() { [[ " ${can:-} " == *" $1 "* ]] || usage "this adapter takes no $2"; }
parse_flags() {
  while (($#)); do
    case $1 in
      --access | --model | --effort)
        (($# >= 2)) || usage "$1 needs a value"
        valid "$2" || usage "$1 value $2 is refused"
        case $1 in
          --access) access=$2 ;;
          --model) model=$2 ;;
          --effort) effort=$2 ;;
        esac
        shift 2
        ;;
      --mcp-config)
        can_do mcp "$1"
        [[ ${2:-} == "{"* ]] || usage "$1 needs a JSON object"
        mcp=$2
        shift 2
        ;;
      --session-id | --resume)
        can_do session "$1"
        uuid "${2:-}" || usage "$1 needs a lower-case UUID"
        if [[ $1 == --resume ]]; then resume=$2; else session=$2; fi
        shift 2
        ;;
      --web)
        can_do look "$1"
        web=1
        shift
        ;;
      --folder)
        can_do look "$1"
        [[ ${2:-} == /* && $2 != *[[:cntrl:]]* ]] || usage "$1 needs an absolute path"
        folders+=("$2")
        shift 2
        ;;
      --check)
        can_do session "$1"
        check=1
        shift
        ;;
      *) usage "unknown argument $1" ;;
    esac
  done
  case $access in
    read | full) [[ -z $web && ${#folders[@]} == 0 ]] || usage "--web and --folder go with --access look" ;;
    look)
      can_do look "--access look"
      [[ -n $web || ${#folders[@]} -gt 0 ]] || usage "--access look needs --web or --folder"
      ;;
    *) usage "--access must be read, look or full" ;;
  esac
  [[ -z $session || -z $resume ]] || usage "give --session-id or --resume, not both"
  [[ -z $check || -n $resume ]] || usage "--check goes with --resume"
}
need() { command -v "$1" >/dev/null || usage "$1 is not on PATH"; }
