#!/usr/bin/env bash
# Page test: ui/page.js asks only for texts that both language packs hold, the
# packs hold the same keys, and the page never writes HTML.
# Run by `make modules-test`; needs no core.
set -euo pipefail
here=$(cd "$(dirname "$0")/.." && pwd)
page=$here/ui/page.js
fail() {
  printf '✗ proposals page: %s\n' "$*" >&2
  exit 1
}
keys() { jq -r 'keys[]' "$here/locales/$1.json"; }
polish=$(keys pl) # not "keys pl | grep -q": grep leaves at the first match, and with pipefail a jq still writing fails the line
diff <(keys en) <(keys pl) >/dev/null || fail "en.json and pl.json hold different keys"
# whole keys in the page, then the ones it builds from a value
want=$(
  grep -oE "'ui\.[a-z_.]*[a-z]'" "$page" | tr -d "'"
  printf 'ui.%s\n' {status.{new,approved,rejected,taken,done,all},run.{collecting,thinking,done,failed},horizon.{continue,new},agent_hint.{code,research,write,ops,art,human}} \
    chip.{later,big,exists,useless,vague,risky} pack.{source,bytes,items,note} action.{add,edit,comment,approve,reject,reopen,taken,done,back} work.{taken,done,back} \
    field.{title,summary,why,first_step,category,horizon,effort,impact,agent_hint,tags,sources,project}
)
[[ $(wc -l <<<"$want") -gt 50 ]] || fail "no texts found in the page"
while read -r k; do
  grep -qxF "module.proposals.$k" <<<"$polish" || fail "no text for $k"
done <<<"$want"
# and no text that nothing asks for
while read -r k; do
  grep -qxF "${k#module.proposals.}" <<<"$want" || fail "nothing uses $k"
done < <(keys en | grep -F '.ui.')
# every category of the default config has a name in both languages, and the page knows it
while read -r c; do
  grep -qxF "module.proposals.category.$c" <<<"$polish" || fail "no text for the category $c"
  grep -qF "'$c'" <<<"$(grep -E '^const CATEGORIES' "$page")" || fail "the page does not know the category $c"
done < <(sed -n '/^\[\[categories\]\]/,/^name/s/^name = "\(.*\)"/\1/p' "$here/config.default.toml")
if grep -nE 'innerHTML|outerHTML|insertAdjacentHTML|document\.write' "$page"; then fail "the page writes HTML"; fi
echo "✓ proposals page"
