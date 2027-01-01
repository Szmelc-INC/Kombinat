#!/usr/bin/env bash
# Page test: ui/page.js asks only for texts that both language packs hold, the
# packs hold the same keys, and the page never writes HTML.
# Run by `make modules-test`; needs no core.
set -euo pipefail
here=$(cd "$(dirname "$0")/.." && pwd)
page=$here/ui/page.js
fail() {
  printf '✗ worker page: %s\n' "$*" >&2
  exit 1
}
keys() { jq -r 'keys[]' "$here/locales/$1.json"; }
diff <(keys en) <(keys pl) >/dev/null || fail "en.json and pl.json hold different keys"
# whole keys in the page, then the ones it builds from a value
want=$(
  grep -oE "'ui\.[a-z_.]*[a-z]'" "$page" | tr -d "'"
  printf 'ui.%s\n' state.{all,pending_approval,queued,running,"done",failed,cancelled} tier.{read,write,exec} \
    now.{slots,agent,adapter,dir,next,nobody,usage} error.{time,empty,exit,gone,rejected,expired,stopped,dir,uncovered}
)
[[ $(wc -l <<<"$want") -gt 80 ]] || fail "no texts found in the page"
while read -r k; do
  keys pl | grep -xF "module.worker.$k" >/dev/null || fail "no text for $k"
done <<<"$want"
# and no text that nothing asks for
while read -r k; do
  grep -qxF "${k#module.worker.}" <<<"$want" || fail "nothing uses $k"
done < <(keys en | grep -F '.ui.')
# every reason a queued job waits has its text
while read -r k; do
  grep -qxF "ui.now.$k" <<<"$want" || fail "the page does not know the reason $k"
done < <(sed -n '/^func (w \*Worker) waitReason/,/^}/s/.*return "\([a-z]\{1,\}\)".*/\1/p' "$here/src/internal/wk/jobs.go")
# the approval of a whole run is written from texts of its own, and from the words for a tier
used=$(grep -oE '"run\.[a-z.]*[a-z]"' "$here/src/internal/wk/runstamp.go" | tr -d '"' | sort -u)
diff <(echo "$used") <(keys en | sed -n 's/^module\.worker\.\(run\.\)/\1/p' | sort -u) >/dev/null || fail "the texts of a run's approval and those in the packs differ"
if grep -nE 'innerHTML|outerHTML|insertAdjacentHTML|document\.write' "$page"; then fail "the page writes HTML"; fi
# the page at work, when a JavaScript runtime is there
if command -v node >/dev/null; then
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  cp "$page" "$tmp/page.mjs"
  node "$here/tests/page.test.mjs" "$tmp/page.mjs" || fail "the page at work"
fi
echo "✓ worker page"
