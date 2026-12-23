#!/bin/sh
# power-cut-host.sh (task o55): the f3 side of the power-cut test
# (docs/lab/Power-cut.md). Runs as root, always on stdin:
#     ssh f3 'doas -n /bin/sh -s -- ACTION ARGS' < tools/lab/power-cut-host.sh
# No argument may be a VM name: fence-host.sh counts every process with the
# guest's name as a word as the guest.
#
#   facts                      read-only: what the test needs on f3, and how the
#                              guest's disk is attached; exit 1 on any BAD
#   space GIB                  read-only: exit 1 if the guest's disk has less
#                              room to grow on f3 (its quota counts too)
#   cut PID START [apply]      power hfs-test0 off without a word to it, only if
#                              PID is its exact bhyve of that start. Dry run
#                              unless the last argument is "apply"
#   syncs PID START SECONDS    read-only: trace that bhyve's system calls for
#                              SECONDS and print its syncs, "FD N" of disk1.img
#                              and "CALLS N", all it called
# It touches no other VM, no disk image and no dataset.
# Exit: 0 done, 1 a check failed, 2 refused.
set -eu
umask 077
LC_ALL=C TZ=UTC
export LC_ALL TZ
PATH=/sbin:/bin:/usr/sbin:/usr/bin:/usr/local/sbin:/usr/local/bin
export PATH
P=
GUEST=hfs-test0
LAB=$P/zroot/bhyve/homelabfs-lab
MINFREE=35 # GiB for the guest's disk: 12 rounds, j0 and the snapshots that keep it all
BAD=0

refuse() {
	echo "REFUSED $*" >&2
	exit 2
}
ok() { echo "OK $*"; }
bad() {
	echo "BAD $*"
	BAD=1
}
match() { printf '%s\n' "$1" | grep -Eqx -- "$2"; }

# room GIB: what is free for the guest's disk, with the quota above it.
room() {
	ds=$(zfs list -H -o name "$LAB/$GUEST/disk1.img") || refuse "no dataset for the guest's disk"
	free=$(zfs get -Hp -o value available "$ds")
	match "$free" '[0-9]{1,18}' || refuse "free space: $free"
	if [ "$free" -ge $(($1 * 1073741824)) ]; then ok "$free bytes free"; else bad "$free bytes free, want $1 GiB"; fi
}
space() {
	match "$1" '[1-9][0-9]?' || refuse 'GiB'
	room "$1"
}

facts() {
	missing=
	for c in awk grep kdump ktrace mktemp procstat ps rm sleep timeout vm zfs; do
		command -v "$c" >/dev/null || missing="$missing $c"
	done
	if [ -z "$missing" ]; then ok 'commands'; else bad "commands missing:$missing"; fi
	room "$MINFREE"
	echo "disk1.img is on $ds, sync $(zfs get -H -o value sync "$ds"), recordsize $(zfs get -H -o value recordsize "$ds")"
	# disk1_opts such as "nocache", "direct" or "sync" change what a flush does.
	grep -E '^disk[01]_' "$LAB/$GUEST/$GUEST.conf" | sed 's/^/config: /'
}

start_of() { ps -ww -p "$1" -o lstart= | awk 'NF {$1 = $1; gsub(/ /, "_"); print}'; }
# the_guest PID START: PID is hfs-test0's bhyve of that start, nothing else.
the_guest() {
	match "$1" '[1-9][0-9]{1,9}' || refuse 'pid'
	args=$(ps -ww -p "$1" -o args=) || refuse "no process $1"
	[ "$args" = "bhyve: $GUEST (bhyve)" ] || refuse "process $1 is '$args'"
	[ "$(start_of "$1")" = "$2" ] || refuse "process $1 has another start"
	[ "$(procstat -b "$1" | awk 'NR == 2 {print $NF}')" = /usr/sbin/bhyve ] || refuse "process $1 is not bhyve"
}

cut() {
	the_guest "$1" "$2"
	echo "+ vm poweroff -f $GUEST"
	[ "$APPLY" = 1 ] || return 0
	timeout 20 vm poweroff -f "$GUEST"
	ok 'power is off'
}

syncs() {
	the_guest "$1" "$2"
	match "$3" '[1-9][0-9]?' || refuse 'seconds'
	fd=$(procstat -f "$1" | awk '$NF ~ /\/disk1\.img$/ {print $3}')
	match "$fd" '[0-9]+' || refuse "descriptor of disk1.img: '$fd'"
	dir=$(mktemp -d "$P/var/tmp/hfs-power-cut.XXXXXX") || refuse mktemp
	# The trace ends whatever ends this script.
	trap 'ktrace -c -p "$1" 2>/dev/null || true; rm -f "$dir/trace"; rmdir "$dir"' EXIT
	trap 'exit 1' HUP INT TERM
	ktrace -t c -f "$dir/trace" -p "$1"
	echo READY
	sleep "$3"
	ktrace -c -p "$1"
	echo "FD $fd"
	kdump -f "$dir/trace" | awk '
		/ CALL / { calls++; if (!shown || / CALL +(fsync|fdatasync)\(/) { print; shown = 1 } }
		END { print "CALLS " calls + 0 }'
}

main() {
	APPLY=0
	action=${1-}
	[ $# = 0 ] || shift
	case "$action $#" in
	'facts 0' | 'space 1' | 'cut 2' | 'syncs 3') ;;
	'cut 3')
		[ "$3" = apply ] || refuse "last argument: $3"
		APPLY=1
		;;
	*) refuse "action or argument count: $action $#" ;;
	esac
	"$action" "$@"
	exit "$BAD"
}
main "$@"
