#!/usr/bin/env bash
# Page test: ui/page.js asks only for texts that both language packs hold, the
# packs hold the same keys, and the page never writes HTML.
# Run by `make modules-test`; needs no core.
set -euo pipefail
here=$(cd "$(dirname "$0")/.." && pwd)
page=$here/ui/page.js
fail() {
  printf '✗ schedule page: %s\n' "$*" >&2
  exit 1
}
keys() { jq -r 'keys[]' "$here/locales/$1.json"; }
polish=$(keys pl) # not "keys pl | grep -q": grep leaves at the first match, and with pipefail a jq still writing fails the line
diff <(keys en) <(keys pl) >/dev/null || fail "en.json and pl.json hold different keys"
# whole keys in the page, then the ones it builds from a value
want=$(
  grep -oE "'ui\.[a-z_.]*[a-z]'" "$page" | tr -d "'"
  printf 'ui.%s\n' state.{open,planned,held,sending,sent,done,failed,cancelled,all} mode.{off,plan,auto} why.{off,plan} \
    action.{plan,replan,hold,resume,cancel,edit,claim,send,done,failed,proposal}
)
[[ $(wc -l <<<"$want") -gt 50 ]] || fail "no texts found in the page"
while read -r k; do
  grep -qxF "module.schedule.$k" <<<"$polish" || fail "no text for $k"
done <<<"$want"
# and no text that nothing asks for
while read -r k; do
  grep -qxF "${k#module.schedule.}" <<<"$want" || fail "nothing uses $k"
done < <(keys en | grep -F '.ui.')
# the notes the page knows are the ones the cli writes
for n in 'no module bus: approved proposals not counted' 'proposals: '; do
  grep -qF "'$n'" "$page" || fail "the page does not know the note \"$n\""
  grep -qF "st.Notes, \"$n\"" "$here/src/internal/sc/cli.go" || fail "the cli does not write the note \"$n\""
done
if grep -nE 'innerHTML|outerHTML|insertAdjacentHTML|document\.write' "$page"; then fail "the page writes HTML"; fi
echo "✓ schedule page"
