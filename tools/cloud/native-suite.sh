#!/bin/bash
# native-suite.sh [--parts A,B] [--out DIR]: the native suite of task 205 on three FreeBSD VMs of
# this machine (docs/lab/Native-suite.md). What is missing of n0, n1 and n2 is made, what
# is off is started. The steps, the script inside a guest and the judge are those of the lab's driver,
# tools/lab/native-suite-window.sh; only the way to a guest and what surrounds a window are
# replaced here, since no Rocky has to stop and no f3 is there.
#
# It is no lab run: the VMs are emulated without KVM, all three share one host, and the clock
# and the disks are not real. Its verdicts are of the parts and the driver, never of a row.
#
# Files: DIR (default HFS_VMS/native-suite/RUN) gets the evidence; the keys of the run go beside
# it into RUN.private. Each run leaves its dataset hfsdata0/ns-DATE-rN on every VM. The ports 2400 to
# 2402 of 127.0.0.1 must be free for VMs that are not made yet. About 6 GB of memory. The VMs
# run on afterwards (tools/cloud/vm.sh stop NAME). One run at a time: a second one is refused.
# After a run that was killed hard its daemons and routes stay, and the next run stops at once:
# then stop n0, n1 and n2.
# HFS_NATIVE_SOON, HFS_NATIVE_HOLD, HFS_NATIVE_FRAMES as for the lab's driver.
# Exit: 0 every part that was asked for held, 1 one failed, 4 one is inconclusive or did not run,
# 2 refused, 3 all held but the undo in a VM failed, 130 interrupted.
set -euo pipefail
TOP=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
readonly TOP VM=$TOP/tools/cloud/vm.sh VMS_DIR=${HFS_VMS:-$HOME/hfs-vms}
export HFS_NATIVE_SOON=${HFS_NATIVE_SOON:-300} HFS_NATIVE_LIMIT=${HFS_NATIVE_LIMIT:-28800}
PARTS_ONLY='' OUT=''

while [ $# -gt 0 ]; do
	case $1 in
	--parts | --out) [ $# -ge 2 ] || { echo "$1 needs a value" >&2; exit 2; } ;;&
	--parts) PARTS_ONLY=$2 ;;
	--out) OUT=$2 ;;
	*) sed -n '2,/^set /p' "$0" | grep '^#' >&2; exit 2 ;;
	esac
	shift 2
done

# vms_up: one after the other for the download, together for the slow first start.
vms_up() {
	local n running pids=() p bad=0
	for n in 0 1 2; do "$VM" address "n$n" >/dev/null 2>&1 || "$VM" make freebsd "n$n" "240$n"; done
	running=$("$VM" list | grep ' running$' || true)
	for n in 0 1 2; do
		# Without the lock, which a VM would keep for as long as it runs.
		grep -q "^n$n port" <<<"$running" || { "$VM" start "n$n" 7>&- & pids+=($!); }
	done
	for p in "${pids[@]}"; do wait "$p" || bad=1; done
	[ "$bad" = 0 ] || { echo 'a VM did not start' >&2; exit 2; }
}

# build DIR: the daemon and the tool, for here and for the guests. The same source gives the
# same bytes, from whatever folder: mixed-versions.sh compares two builds by them.
SAME=(-trimpath -buildvcs=false)
build() {
	local c
	for c in homelabfs hfs-native; do
		CGO_ENABLED=0 go -C "$TOP" build "${SAME[@]}" -ldflags="-s -w" -o "$1/$c" "./cmd/$c"
		CGO_ENABLED=0 GOOS=freebsd GOARCH=amd64 go -C "$TOP" build "${SAME[@]}" -ldflags="-s -w" -o "$1/$c.freebsd" "./cmd/$c"
	done
}

# free_run: a run number that no VM and no folder here has had today.
free_run() {
	local day n g used
	day=$(date -u +%Y%m%d)
	used=$(for g in 0 1 2; do "$VM" ssh "n$g" 'zfs list -H -o name -r -d 1 hfsdata0' </dev/null; done)
	for n in {1..99}; do
		if ! grep -qx "hfsdata0/ns-$day-r$n" <<<"$used" && [ ! -e "$VMS_DIR/native-suite/native-suite-$day-r$n.private" ]; then
			echo "native-suite-$day-r$n"
			return 0
		fi
	done
	echo 'no free run number today' >&2
	return 1
}

mkdir -p "$VMS_DIR/native-suite"
exec 7>>"$VMS_DIR/native-suite/lock"
flock -n 7 || { echo 'another run of this script has the VMs' >&2; exit 2; }
vms_up
BUILD=$(mktemp -d "${TMPDIR:-/tmp}/native-suite.XXXX")
trap 'rm -r "$BUILD"' EXIT
build "$BUILD"
RUN_NAME_HERE=$(free_run)
OUT=${OUT:-$VMS_DIR/native-suite/$RUN_NAME_HERE}
readonly OUT RUN_NAME_HERE

# --- the lab's driver, and what replaces its lab ----------------------------------------------
# From here on its own rules on errors hold: every step's status is looked at.
set +e
# shellcheck source=tools/lab/native-suite-window.sh
source "$TOP/tools/lab/native-suite-window.sh"

# on N COMMAND: a guest is a VM of this machine.
on() {
	local n=$1
	shift
	timeout -k 5 "${FENCE_CALL:-150}" "$VM" ssh "n$n" "$@"
}
# in_guest: the lab's guests have the pools hfsdata0 to hfsdata2, each of these VMs hfsdata0.
# shellcheck disable=SC2016 # $N is the guest script's
in_guest() {
	local n=$1 max=$2 action=$3 args
	shift 3
	args=$(safe_args "$action" "$FRUN" "$@") || exit 2
	sed 's/^\tPOOL=hfsdata\$N$/\tPOOL=hfsdata0/' "$LAB/native-suite-guest.sh" | FENCE_CALL=$max on "$n" "/bin/sh -s -- $args"
}
# start_guest: the lab's addresses on the private wire; they go with the VM's next start.
start_guest() {
	local n
	for n in 0 1 2; do
		on "$n" "! pgrep -l 'homelabfs|hfs-native' && { ifconfig vtnet1 | grep -q 'inet 172.31.253.1$((n + 1)) ' || ifconfig vtnet1 inet 172.31.253.1$((n + 1))/24 alias; }" </dev/null ||
			{ say "STOP: n$n has a daemon of another run, or no private wire"; return 1; }
	done
	say 'the three guests run'
}
quiet() {
	local n rc=0
	for n in 0 1 2; do
		in_guest "$n" 300 undo >"$E/undo-$n.txt" 2>&1 || { rc=1; say "NOTE n$n: the undo failed: $(tail -n 1 "$E/undo-$n.txt")"; }
	done
	return "$rc"
}
on_end() {
	local rc=$?
	trap '' INT TERM HUP
	quiet || [ "$rc" != 0 ] || rc=3
	rm -r "$BUILD"
	exit "$rc"
}

suite() {
	local c rc
	fence_parse plan --run "$RUN_NAME_HERE" --bin "$BUILD/homelabfs" --guest-bin "$BUILD/homelabfs.freebsd" --tool "$BUILD/hfs-native" \
		--guest-tool "$BUILD/hfs-native.freebsd" --evidence "$OUT" --private "$VMS_DIR/native-suite/$RUN_NAME_HERE.private"
	fence_plan
	fence_parse window --run "$RUN_NAME_HERE" --evidence "$OUT" --private "$PRIV" --apply ${PARTS_ONLY:+--parts "$PARTS_ONLY"}
	# mixed-versions.sh has a part of its own.
	[ "$(type -t more_parts)" != function ] || more_parts
	trap on_end EXIT
	trap 'exit 130' INT TERM HUP
	STOPPED_AT=$(now)
	for c in "${CASES[@]}"; do run_case "$c" || break; done
	verdict
	rc=$?
	say "== verdicts of $RUN_NAME_HERE, on VMs, not on the lab"
	say "$(cat "$E/verdict.txt")"
	say "evidence: $E"
	exit "$rc"
}
[ "${BASH_SOURCE[0]}" != "$0" ] || suite
