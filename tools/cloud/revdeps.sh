#!/bin/bash
# revdeps.sh [BASE]: every Go package that uses, also only in its tests, a package with a
# changed file since BASE (default origin/main), without -race. Why: on 2026-12-25 main got
# about thirty red tests in a package that nobody had changed; the quick set runs changed
# packages only. normalnode and daemoncli run in parts. Exit 0 only if all are green.
set -u
here=$(cd "$(dirname "$0")" && pwd)
cd "$(git rev-parse --show-toplevel)" || exit 2
base=$(git rev-parse --verify "${1:-origin/main}^{commit}") || exit 2
module=$(go list -m)
L=$(mktemp -d "${TMPDIR:-/tmp}/revdeps.XXXX")

changed=$(git diff --name-only "$base" HEAD -- '*.go' | xargs -r -n1 dirname | sort -u | sed "s,^,$module/,")
[ -n "$changed" ] || { echo "no Go file changed"; exit 0; }
go list -test -f '{{.ImportPath}} {{join .Deps " "}}' ./... >"$L/deps" || exit 1
uses=$(awk -v c="$changed" 'BEGIN {n = split(c, a, /[ \n]+/); for (i = 1; i <= n; i++) want[a[i]] = 1}
	{p = $1; sub(/\.test$/, "", p); sub(/_test$/, "", p); hit = (p in want)
	 for (i = 2; i <= NF && !hit; i++) hit = ($i in want); if (hit) print p}' "$L/deps" | sort -u)
large=$(echo "$uses" | grep -oE 'internal/(normalnode|daemoncli)$')
small=$(echo "$uses" | grep -vE '/internal/(normalnode|daemoncli)$')
echo "changed packages $(echo "$changed" | wc -l), packages to run $(echo "$uses" | wc -l)"

bad=0
for p in $large; do bash "$here/parts.sh" "$p" 10 >"$L/$(basename "$p").parts" 2>&1 || touch "$L/bad" & done
if [ -n "$small" ]; then
	# shellcheck disable=SC2086 # one word for each package
	go test -count=1 -timeout 15m $small >"$L/small" 2>&1 || bad=1
	echo "ok $(grep -c '^ok ' "$L/small"), red $(grep -c "^FAIL.*$module" "$L/small")"
	grep -E "^FAIL.*$module|^ *--- FAIL|^panic" "$L/small" | sort | uniq -c | head -40
fi
wait
cat "$L"/*.parts 2>/dev/null
[ ! -e "$L/bad" ] || bad=1
echo "revdeps of $(git rev-parse --short HEAD): exit $bad, logs $L"
exit $bad
