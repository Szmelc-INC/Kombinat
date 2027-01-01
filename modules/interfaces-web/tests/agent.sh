#!/usr/bin/env bash
# The pane of a step's agent (src/ui/static/agent.js): every text it builds from a value is in both packs, it writes no
# HTML, keeps no reader of its own, and reaches no module but the three it names; with a JavaScript runtime, its rules
# for every state (agent.test.mjs). Needs no core.
set -euo pipefail
here=$(cd "$(dirname "$0")/.." && pwd)
page=$here/src/ui/static/agent.js
fail() { printf '✗ interfaces-web agent: %s\n' "$*" >&2; exit 1; }
for k in how.{now,start,wait,limit,reject,retry,note,reopen} do.{now,start,wait,reject,retry,note,reopen} sent.{now,start,wait,reject,retry,note,reopen} \
  mail.{wait,sent,"read",unread,remark} ended.{"done",limit,stopped,failed} no.{asking,earlier,over,starting,actor,off,full,stopping,settings,agent}; do
  for l in en pl; do jq -e --arg k "module.interfaces-web.studio.agent.$k" 'has($k)' "$here/locales/$l.json" >/dev/null || fail "no text $k in $l"; done
done
if grep -nE 'innerHTML|outerHTML|insertAdjacentHTML|document\.write' "$page"; then fail "the pane writes HTML"; fi
grep -q "tools.borrow('sessions')" "$page" || fail "the conversation comes from the reader of sessions"
if grep -n "op: 'page'" "$page"; then fail "a second reader"; fi
used=$(grep -oE "pageContext\('[a-z-]+'" "$page" | sort -u | tr '\n' ' ')
[[ $used == "pageContext('sessions' pageContext('worker' pageContext('workflows' " ]] || fail "other modules: $used"
# what changes the step is never sent by a key
grep -q "const PLAIN = \['now', 'start', 'wait', 'note'\];" "$page" || fail "Ctrl+Enter sends only what changes no step"
if command -v node >/dev/null; then
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  printf 'export const h = null, lang = "en", pageContext = null, status = null, t = null, toast = null;\n' >"$tmp/lib.mjs"
  sed "s|'/static/lib.js'|'./lib.mjs'|" "$page" >"$tmp/agent.mjs"
  node "$here/tests/agent.test.mjs" "$tmp/agent.mjs" || fail "the rules"
fi
echo "✓ interfaces-web: the pane of an agent"
