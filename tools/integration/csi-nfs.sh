#!/bin/bash
# The CSI driver, the host API and the real daemon over a Linux NFS mount: cases K01
# to K05 of docs/spec/CSI.md (task xa5). Synthetic volumes on this machine only.
#
#   tools/integration/csi-nfs.sh build DIR        as yourself: two binaries in DIR
#   sudo tools/integration/csi-nfs.sh run DIR     as root: DIR/result.txt, DIR/logs
#
# "run" says PASS, FAIL or SKIP for every case by name; a case that ended in any
# other way is a FAIL, and a skip is never a PASS. Exit status: 0 if none failed and
# one passed, 1 if one failed, 77 if every case was skipped, 2 for a wrong call.
#
# Each case mounts only in mount and PID namespaces of its own (unshare), softly, below
# /var/tmp, with a watchdog (internal/csiintegration/main_test.go and lab_test.go).
#
#   HFS_CSI_CASES=REGEXP  only these cases      HFS_CSI_JOBS=N  so many at once (2)
#   HFS_CSI_HARD=1        the real hard mounts: only in a disposable VM
set -euo pipefail

root=$(cd "$(dirname "$0")/../.." && pwd)

die() {
	echo "csi-nfs: $*" >&2
	exit 2
}

build() {
	cd "$root"
	CGO_ENABLED=0 go build -o "$dir/homelabfs" ./cmd/homelabfs
	CGO_ENABLED=0 go test -c -o "$dir/cases.test" ./internal/csiintegration
}

# one CASE: runs it and writes its line of the result.
one() {
	local log=$dir/logs/$1.log status=0 verdict
	HFS_CSI_NFS=1 HFS_CSI_DAEMON=$dir/homelabfs HFS_CSI_SPEC=$root/docs/spec/CSI-deployment.md \
		"$dir/cases.test" -test.run "^$1\$" -test.v -test.timeout 10m >"$log" 2>&1 || status=$?
	if [ "$status" = 0 ] && grep -q "^--- SKIP: $1 " "$log"; then
		verdict="SKIP $1: $(sed -n 's/^ *[a-z0-9_]*_test\.go:[0-9]*: //p' "$log" | tail -n 1)"
	elif [ "$status" = 0 ] && grep -q "^--- PASS: $1 " "$log"; then
		verdict="PASS $1"
	else
		verdict="FAIL $1: exit status $status, see logs/$1.log"
	fi
	echo "$verdict" | tee "$dir/logs/$1.verdict"
}

run() {
	local cases passed failed skipped
	if [ ! -x "$dir/homelabfs" ] || [ ! -x "$dir/cases.test" ]; then
		die "no binaries in $dir; first: $0 build $dir"
	fi
	cases=$("$dir/cases.test" -test.list "${HFS_CSI_CASES:-.}" | grep '^Test') || die "no such case"
	rm -rf "$dir/logs" "$dir/result.txt"
	mkdir "$dir/logs"
	export dir root
	export -f one
	# A case that breaks its shell has no verdict; the count below finds it.
	xargs -P "${HFS_CSI_JOBS:-2}" -I{} bash -c 'one {}' <<<"$cases" || true
	{
		echo "CSI over NFS, $(date -u +%FT%TZ), Linux $(uname -r), mounts: $([ "${HFS_CSI_HARD:-}" = 1 ] && echo hard || echo soft)"
		for c in $cases; do
			cat "$dir/logs/$c.verdict" 2>/dev/null || echo "FAIL $c: no verdict"
		done
	} >"$dir/result.txt"
	passed=$(grep -c '^PASS ' "$dir/result.txt") || true
	failed=$(grep -c '^FAIL ' "$dir/result.txt") || true
	skipped=$(grep -c '^SKIP ' "$dir/result.txt") || true
	echo "total: $passed passed, $failed failed, $skipped skipped" | tee -a "$dir/result.txt"
	[ "$failed" = 0 ] || exit 1
	[ "$passed" != 0 ] || exit 77
}

if [ $# != 2 ] || [ ! -d "$2" ]; then
	die "usage: $0 build|run DIR (an existing directory)"
fi
dir=$(cd "$2" && pwd)
case $1 in
build | run) "$1" ;;
*) die "unknown action $1" ;;
esac
