#!/bin/bash
# parts.sh PACKAGE K [GO TEST FLAG...]: one large package in K processes at once, each with a
# TMPDIR of its own. The parts together must run exactly the names of -test.list; the line it
# prints says how many did not. Exit 0 only if every part is green and none is missing.
#
# PART_LIMIT is Go's time limit for one part, for a hang only: 60m, and below 16 CPUs 6h.
# On 4 CPUs normalnode in two parts had run a third of its tests after an hour.
set -u
if [ "$(nproc)" -ge 16 ]; then limit=60m; else limit=6h; fi
limit=${PART_LIMIT:-$limit}
p=$1 k=$2
shift 2
D=$(mktemp -d "${TMPDIR:-/tmp}/p.XXXX") # short: a daemon's socket path may have 107 bytes
go test "$@" -c -o "$D/t" "./$p" >"$D/build" 2>&1 || { echo "$p: build failed"; tail -20 "$D/build"; exit 1; }
cd "$p" || exit 2
"$D/t" -test.list . | grep -E '^(Test|Example|Fuzz)' | sort >"$D/list"

run() {
	local names
	names=$(awk -v i="$1" -v k="$k" 'NR%k==i' "$D/list" | paste -sd'|')
	mkdir "$D/$1"
	[ -n "$names" ] || { echo 'part exit 0' >"$D/$1.log"; return; }
	TMPDIR=$D/$1 "$D/t" -test.v -test.count=1 -test.timeout "$limit" -test.run "^($names)\$" >"$D/$1.log" 2>&1
	echo "part exit $?" >>"$D/$1.log"
}

for ((i = 0; i < k; i++)); do run "$i" & done
wait
cat "$D"/*.log >"$D/all"
# A name counts as run if it began or has a result.
grep -aoE '^(=== RUN   |--- (PASS|FAIL|SKIP): )[A-Za-z0-9_]+( |$)' "$D/all" | awk '{print $NF}' | sort -u >"$D/ran"
missing=$(comm -23 "$D/list" "$D/ran" | wc -l)
green=$(grep -ac '^part exit 0$' "$D/all")
failed=$(grep -ac '^--- FAIL' "$D/all")
echo "$p: listed $(wc -l <"$D/list"), not run $missing, parts green $green of $k, passed $(grep -ac '^--- PASS' "$D/all"), skipped $(grep -ac '^--- SKIP' "$D/all"), failed $failed, logs $D"
grep -aE '^ *--- FAIL|^panic|DATA RACE' "$D/all" | sort | uniq -c | head -20
[ "$missing" = 0 ] && [ "$green" = "$k" ] && [ "$failed" = 0 ]
