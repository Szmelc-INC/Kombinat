# Shared by the fleet's adapters (sourced, not run). The adapter contract:
# the prompt arrives on stdin, the answer goes to stdout, a non-zero exit
# fails the job. Flags: --access read|full, --model M, --effort E; a value
# must not start with "-" and holds only letters, digits and ._:/@+-.
# An adapter names in `can`, before parse_flags, what else its program does:
#   mcp      --mcp-config JSON: the MCP servers of this job, and no others
#   session  --session-id UUID: save the conversation under this id
#            --resume UUID: go on with it, or fail when it is gone
#            --check (with --resume): only say whether it is there
# shellcheck shell=bash disable=SC2034  # the sourcing adapter reads the variables
set -euo pipefail
access=read model="" effort="" mcp="" session="" resume="" check=""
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
      --check)
        can_do session "$1"
        check=1
        shift
        ;;
      *) usage "unknown argument $1" ;;
    esac
  done
  [[ $access == read || $access == full ]] || usage "--access must be read or full"
  [[ -z $session || -z $resume ]] || usage "give --session-id or --resume, not both"
  [[ -z $check || -n $resume ]] || usage "--check goes with --resume"
}
need() { command -v "$1" >/dev/null || usage "$1 is not on PATH"; }
