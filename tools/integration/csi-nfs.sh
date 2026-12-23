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
# Each case mounts only in mount, PID and network namespaces of its own (unshare),
# softly, below /var/tmp, with a watchdog (internal/csiintegration/main_test.go and
# lab_test.go). The machine's own mounts are visible there: another NFSv3 mount is not
# touched, but it counts as left behind and makes cases fail. Unmount it before.
# Unmount no disk during a run: a case has a copy of every mount and keeps the disk in
# use until it ends, although your umount has worked.
#
# SIGTERM, SIGHUP or Ctrl-C ends the running cases too; there is no result.txt then.
# SIGKILL to this script does not end them. A case that failed or was interrupted leaves
# its directory /var/tmp/hfs-csi-* (root's, about 120 MB). It has no keys: they are in
# memory and end with the case. Nothing removes it later: look at it, then delete it.
#
# "run" replaces DIR/logs and DIR/result.txt only if an earlier run made them.
#
#   HFS_CSI_CASES=REGEXP  only these cases      HFS_CSI_JOBS=N  so many at once (2)
#   HFS_CSI_HARD=1        the real hard mounts: only in a disposable VM
# sudo drops the environment, so name them after it: sudo HFS_CSI_CASES=… …/csi-nfs.sh run DIR
set -euo pipefail

root=$(cd "$(dirname "$0")/../.." && pwd)
marker=.made-by-csi-nfs
title="CSI over NFS"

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

# own_results refuses a DIR whose logs or result.txt are somebody else's: this is root.
own_results() {
	if [ -e "$dir/logs" ] && [ ! -e "$dir/logs/$marker" ]; then
		die "$dir/logs was not made by this script; use another DIR"
	fi
	if [ -s "$dir/result.txt" ] && ! head -n 1 "$dir/result.txt" | grep -q "^$title, "; then
		die "$dir/result.txt was not made by this script; use another DIR"
	fi
}

# verdict CASE: the case's line. One that is missing, empty or cut off, for example by
# a full disk, is a failure.
verdict() {
	grep -E -m 1 "^(PASS $1\$|(FAIL|SKIP) $1: )" "$dir/logs/$1.verdict" 2>/dev/null || echo "FAIL $1: no verdict"
}

# stop SIGNAL NUMBER: ends the running cases with this script. Each has the group of
# xargs; its namespaces, and so its daemons and mounts, end with its first process. A
# case that does not end within 5 s is killed, and unshare kills that first process.
group=''
stop() {
	trap '' INT TERM HUP
	if [ -n "$group" ]; then
		kill -TERM -- "-$group" 2>/dev/null || true
		for _ in {1..50}; do
			kill -0 -- "-$group" 2>/dev/null || break
			sleep 0.1
		done
		kill -KILL -- "-$group" 2>/dev/null || true
	fi
	echo "csi-nfs: ended by SIG$1, no result; the cases leave their /var/tmp/hfs-csi-* there, without keys" >&2
	exit $((128 + $2))
}

run() {
	local cases passed failed skipped
	echo "csi-nfs: with another NFSv3 mount on this machine cases fail; see the head of $0" >&2
	if [ ! -x "$dir/homelabfs" ] || [ ! -x "$dir/cases.test" ]; then
		die "no binaries in $dir; first: $0 build $dir"
	fi
	cases=$("$dir/cases.test" -test.list "${HFS_CSI_CASES:-^TestK}" | grep '^Test') || die "no such case"
	own_results
	rm -rf "$dir/logs" "$dir/result.txt"
	mkdir "$dir/logs"
	: >"$dir/logs/$marker"
	export dir root
	export -f one
	# A case that breaks its shell has no verdict; verdict and the count below find it.
	# In the background, because bash handles a signal only between commands or in wait;
	# with -m, so that it has a process group of its own.
	trap 'stop INT 2' INT
	trap 'stop TERM 15' TERM
	trap 'stop HUP 1' HUP
	set -m
	xargs -P "${HFS_CSI_JOBS:-2}" -I{} bash -c 'one {}' <<<"$cases" &
	group=$!
	set +m
	wait "$group" || true
	group=''
	{
		echo "$title, $(date -u +%FT%TZ), Linux $(uname -r), mounts: $([ "${HFS_CSI_HARD:-}" = 1 ] && echo hard || echo soft)"
		for c in $cases; do
			verdict "$c"
		done
	} >"$dir/result.txt"
	passed=$(grep -c '^PASS ' "$dir/result.txt") || true
	failed=$(grep -c '^FAIL ' "$dir/result.txt") || true
	skipped=$(grep -c '^SKIP ' "$dir/result.txt") || true
	echo "total: $passed passed, $failed failed, $skipped skipped" | tee -a "$dir/result.txt"
	if [ $((passed + failed + skipped)) != "$(wc -w <<<"$cases")" ]; then
		echo "csi-nfs: result.txt does not have every case" >&2
		exit 1
	fi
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
