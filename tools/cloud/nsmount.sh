#!/bin/bash
# nsmount.sh, inside a checkout: the tests that mount a tmpfs, a bind or a loop device. They
# skip for a normal user; here they run as root of a user and mount namespace of their own, so
# nothing of the machine is changed. Whole test files are chosen, by what they say when they
# skip. RACE=-race builds them with the race detector. LIMIT is the seconds for one part (280,
# with -race 1200): a machine with few cores, or a busy one, needs more. One line for each
# package and part, and the reasons of what still skips; exit 0 only without a failure.
set -u
L=$(mktemp -d "${TMPDIR:-/tmp}/nsm.XXXX")
if [ -n "${RACE:-}" ]; then LIMIT=${LIMIT:-1200}; else LIMIT=${LIMIT:-280}; fi
files=$(git grep -lE 'no tmpfs|no bind mount|no mount: |onSmallDisk\(' -- 'internal/*_test.go' | grep -v freebsd)

# part BINARY NAMES I: every fourth test of NAMES, beginning with the I-th
part() {
	local tests tmp
	tests=$(echo "$2" | awk -v i="$3" 'NR%4==i' | paste -sd'|')
	[ -n "$tests" ] || return 0
	tmp=$(mktemp -d "${TMPDIR:-/tmp}/n.XXXX")
	TMPDIR=$tmp timeout $((LIMIT + 10)) unshare -rm "$1" -test.v -test.timeout "${LIMIT}s" \
		-test.run "^($tests)\$" >"$1.$3.log" 2>&1
	echo $? >"$1.$3.x"
}

package() {
	local name bin names i
	name=$(echo "$1" | tr / -)
	bin=$L/$name
	names=$(echo "$files" | grep "^$1/[^/]*$" | xargs grep -hoE '^func Test[A-Za-z0-9_]+' | cut -c6-)
	# shellcheck disable=SC2086 # RACE is a flag or nothing
	if ! go test ${RACE:-} -c -o "$bin" "./$1" >"$bin.0.log" 2>&1; then
		echo 1 >"$bin.0.x"
		return
	fi
	cd "$1" || return
	for i in 0 1 2 3; do part "$bin" "$names" "$i" & done
	wait
}

for p in $(echo "$files" | xargs -n1 dirname | sort -u); do (package "$p") & done
wait
bad=0
for x in "$L"/*.x; do
	l=${x%.x}.log
	echo "$(basename "$l" .log): exit $(cat "$x"), passed $(grep -acE '^--- PASS' "$l"), failed $(grep -acE '^--- FAIL' "$l"), skipped with cases $(grep -acE '^ *--- SKIP' "$l")"
	[ "$(cat "$x")" = 0 ] || { bad=1; grep -aE '^ *--- FAIL|_test.go:[0-9]+: ' "$l" | tail -12 | cut -c1-220; }
	grep -aE '_test.go:[0-9]+: (no |needs)' "$l" | sort | uniq -c | cut -c1-160 | head -5
done
echo "logs $L"
exit $bad
