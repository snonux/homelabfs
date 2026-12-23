#!/bin/sh
# power-cut-guest.sh (task o55): the guest side of the power-cut test
# (docs/lab/Power-cut.md). Runs as root in hfs-test0, always on stdin:
#     ssh hfs-test0 '/bin/sh -s -- ACTION RUN ARGS' < tools/lab/power-cut-guest.sh
#
#   setup RUN            the run's own dataset hfsdata0/pc-RUN, which must be
#                        new; everything else happens below it
#   tool RUN SHA256      check the uploaded hfs-powercut and enable it
#   round RUN NN         make the round's volumes from rNN.json
#   verify RUN NN        snapshot the volumes, then open and compare them
#   left RUN NN          open and compare the volume that round NN left for a
#                        next round, if there is none
#   fill RUN K SIZE      one volume whose journal dataset (record size SIZE)
#                        runs full; prints its result
#   refill RUN K         raise that quota, start the volume again
#   j0 RUN N             the sync of a whole journal of N segments
#   bench RUN SIZE KIND REP   one measurement at one record size
# It never touches hfsdata0/data, journal or control, destroys no dataset and
# removes no volume.
# Exit: 0 done, 2 refused, else a command failed.
set -eu
umask 077
LC_ALL=C TZ=UTC
export LC_ALL TZ
PATH=/sbin:/bin:/usr/sbin:/usr/bin:/usr/local/sbin:/usr/local/bin
export PATH
P=
POOL=hfsdata0
QUOTA=11 # GiB for the whole run
FULL=96  # MiB for one journal that has to run full

refuse() {
	echo "REFUSED $*" >&2
	exit 2
}
match() { printf '%s\n' "$1" | grep -Eqx -- "$2"; }

# over DIR NAME SIZE: a dataset over the empty workspaces of the new volume
# DIR: payload and index get their record size, the journal keeps its own.
over() {
	[ -z "$(ls -A "$1/workspaces")" ] || refuse "$1/workspaces is not empty"
	zfs create -o recordsize="$3" -o mountpoint="$1/workspaces" "$2"
}

# flushes: whether the kernel sends flushes to the disk under the pool. Every disk
# driver sets CANFLUSHCACHE only if the disk announces a write cache.
flushes() {
	for d in $(sysctl -n kern.disks); do
		gpart list "$d" 2>/dev/null | grep -q "label: hfs-data0\$" || continue
		flags=$(sysctl -n "kern.geom.disk.$d.flags" 2>&1) || true
		case $flags in
		*CANFLUSHCACHE*) echo "the disk of $POOL, $d, takes flushes: $flags" ;;
		*) echo "the disk of $POOL, $d, takes NO flushes: $flags" ;;
		esac
		return 0
	done
	echo "the disk of $POOL was not found: whether it takes flushes is unknown"
}

setup() {
	[ "$(zpool list -H -o health "$POOL")" = ONLINE ] || refuse "$POOL is not ONLINE"
	! zfs list -H -o name "$SET" >/dev/null 2>&1 || refuse "$SET exists: a run is never reused"
	[ ! -e "$ROOT" ] || refuse "$ROOT exists"
	free=$(zfs get -Hp -o value available "$POOL")
	[ "$free" -ge $((QUOTA * 1073741824)) ] || refuse "$free bytes free in $POOL, want $QUOTA GiB"
	zfs create -o quota="${QUOTA}G" -o mountpoint="$ROOT" "$SET"
	for d in bin vol frames undo undows full fullws bench; do zfs create "$SET/$d"; done
	uname -a
	sysctl vfs.zfs.txg.timeout vfs.zfs.nocacheflush 2>&1 || true
	zfs get -r -t filesystem recordsize,compression,sync,logbias,atime "$SET/vol" "$SET/frames"
	zpool status "$POOL"
	flushes
}

tool() {
	[ "$(sha256 -q "$TOOL.new")" = "$1" ] || refuse 'the uploaded tool differs'
	chmod 0500 "$TOOL.new"
	mv "$TOOL.new" "$TOOL"
	# On the disk before the first cut: the run's tool and names must survive.
	sync
	zpool sync "$POOL"
}

round() {
	dirs=$("$TOOL" volumes -round "$ROOT/r$1.json")
	for dir in $dirs; do
		case $dir in "$ROOT/undo/"*) zfs create -o quota="${FULL}M" -o recordsize=16K "$SET/undo/r$1" ;; esac # its journal has to run full
	done
	"$TOOL" init -round "$ROOT/r$1.json"
	for dir in $dirs; do
		case $dir in
		"$ROOT/undo/"*) over "$dir" "$SET/undows/r$1" 16K ;;
		*) over "$dir" "$SET/vol/${dir##*/}" 16K ;;
		esac
	done
	# Making a round is not what is tested.
	sync
	zpool sync "$POOL"
}

mounted() {
	# Without its dataset a volume would look like one without a kept store.
	off=$(zfs list -H -r -t filesystem -o name,mounted "$SET" | awk '$2 != "yes" {print $1}')
	[ -z "$off" ] || refuse "not mounted after the restart: $off"
}
verify() {
	mounted
	# As the cut left them, before the first open. A full dataset gets room
	# first, or its snapshot could fail; that changes no file.
	if zfs list -H -o name "$SET/undo/r$1" >/dev/null 2>&1; then
		zfs set quota=256M "$SET/undo/r$1"
		zfs snapshot "$SET/undo/r$1@r$1"
	fi
	zfs snapshot -r "$SET/vol@r$1"
	"$TOOL" verify -round "$ROOT/r$1.json" -acks "$ROOT/acks-$1.json" -drop-clean-frames
}
left() {
	mounted
	# The writer of a later round that was not cut may still hold the volume.
	n=0
	while pgrep -f "$TOOL write" >/dev/null; do
		n=$((n + 1))
		[ "$n" -le 30 ] || refuse 'a writer still runs'
		sleep 1
	done
	"$TOOL" verify-left -round "$ROOT/r$1.json" -acks "$ROOT/acks-$1.json"
}

fill() {
	dir=$ROOT/full/a$1/v
	zfs create -o quota="${FULL}M" -o recordsize="$2" "$SET/full/a$1"
	"$TOOL" fill-init -dir "$dir"
	over "$dir" "$SET/fullws/a$1" 16K
	"$TOOL" fill -dir "$dir" -run "$run" -seed "$1" >"$ROOT/full-$1.json"
	cat "$ROOT/full-$1.json"
}
refill() {
	zfs set quota=256M "$SET/full/a$1"
	"$TOOL" fill-verify -dir "$ROOT/full/a$1/v" -run "$run" -seed "$1" -attempt "$ROOT/full-$1.json"
}

j0() { "$TOOL" j0 -dir "$ROOT/j0-$1" -segments "$1"; }

# written: KiB written to all disks since the boot. The guest does nothing else
# meanwhile, and its other disk is idle.
written() {
	zpool sync "$POOL"
	iostat -Ixd | awk '$1 == "device" {for (i = 1; i <= NF; i++) if ($i == "kw/i") c = i; next} c {n += $c} END {if (!c) exit 1; printf "%d\n", n}'
}
bench() {
	name=$2-$1-$3
	dir=$ROOT/bench/$name
	"$TOOL" bench-init -dir "$dir"
	over "$dir" "$SET/bench/$name" "$1"
	a=$(written)
	case $2 in payload) n=400 ;; index) n=4000 ;; esac
	"$TOOL" bench -dir "$dir" -kind "$2" -n "$n"
	b=$(written)
	echo "RESULT recordsize $1 $2 repeat $3: $((b - a)) KiB written to the disk"
	zfs list -H -p -o name,used,logicalused,compressratio "$SET/bench/$name"
}

main() {
	action=${1-}
	run=${2-}
	match "$run" 'power-cut-[0-9]{8}-r[0-9]{1,2}' || refuse 'run name'
	SET=$POOL/pc-$run
	ROOT=$P/pc-$run
	TOOL=$ROOT/bin/hfs-powercut
	shift 2
	case "$action $*" in
	'setup ') ;;
	'tool '*) match "$*" '[0-9a-f]{64}' || refuse 'sha256' ;;
	'round '* | 'verify '* | 'left '*) match "$*" '[0-9]{2}' || refuse 'round' ;;
	'fill '*) match "$*" '[1-9] (128K|16K)' || refuse 'fill arguments' ;;
	'refill '*) match "$*" '[1-9]' || refuse 'attempt' ;;
	'j0 '*) match "$*" '(64|1024)' || refuse 'segments' ;;
	'bench '*) match "$*" '(4K|16K|128K) (payload|index) [1-9]' || refuse 'bench arguments' ;;
	*) refuse "action: $action" ;;
	esac
	"$action" "$@"
}
main "$@"
