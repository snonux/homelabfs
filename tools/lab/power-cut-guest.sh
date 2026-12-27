#!/bin/sh
# power-cut-guest.sh (task o55): the guest side of the power-cut test
# (docs/lab/Power-cut.md). Runs as root in hfs-test0, always on stdin:
#     ssh hfs-test0 '/bin/sh -s -- ACTION RUN ARGS' < tools/lab/power-cut-guest.sh
#
#   setup RUN            the run's own dataset hfsdata0/pc-RUN, which must be
#                        new; everything else happens below it
#   tool RUN SHA256      check the uploaded hfs-powercut and enable it
#   extra RUN NAME SHA256   the same for homelabfs or storagecrash.test
#   round RUN NN         make the round's volumes from rNN.json
#   verify RUN NN        snapshot the volumes, then open and compare them
#   start RUN C NN       the same two for round NN of start case C (6 is the
#   startverify RUN C NN counter-test), from rsC-NN.json
#   left RUN NN          open and compare the volume that round NN left for a
#                        next round, if there is none
#   fill RUN K SIZE      one volume whose journal dataset (record size SIZE)
#                        runs full; prints its result
#   refill RUN K         raise that quota, start the volume again
#   j0 RUN N             the sync of a whole journal of N segments
#   bench RUN SIZE KIND REP   one measurement at one record size
#   bound RUN redo|history   the bounds of a start over a trimmed journal, on ZFS
#   look RUN OLD         read-only: all that the dataset of the older run OLD
#                        holds; refused if a clone elsewhere depends on it
#   clean RUN OLD        the same look, then destroy hfsdata0/pc-OLD, and
#                        remove its mount point if that is an empty folder
#   free RUN             read-only: the free bytes of the pool, and what each
#                        run's dataset uses
# It never touches hfsdata0/data, journal or control. The one thing it destroys
# is the dataset of the older run that `clean` names.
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
# The daemon job's server and client (internal/powercut/daemon.go), on lo0 alone.
SERVED='10.254.254.1 10.254.254.2'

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

tool() { extra hfs-powercut "$1"; }
extra() {
	new=$ROOT/bin/$1
	[ "$(sha256 -q "$new.new")" = "$2" ] || refuse "the uploaded $1 differs"
	chmod 0500 "$new.new"
	mv "$new.new" "$new"
	# On the disk before the first cut: the run's tool and names must survive.
	sync
	zpool sync "$POOL"
}

# addresses: those of the daemon job, for as long as this boot lasts. The guest's
# configuration stays as it is, and lo0 leads nowhere outside.
addresses() {
	[ -e "$ROOT/bin/homelabfs" ] || return 0
	for a in $SERVED; do
		on=$(ifconfig -a inet | awk -v a="$a" '/^[^ \t]/ {i = $1} $1 == "inet" && $2 == a {print i}')
		case $on in
		lo0:) ;;
		'') ifconfig lo0 inet "$a/32" alias ;;
		*) refuse "$a is in use on $on" ;;
		esac
	done
}

round() {
	addresses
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
	addresses
	# As the cut left them, before the first open. A full dataset gets room
	# first, or its snapshot could fail; that changes no file.
	if zfs list -H -o name "$SET/undo/r$1" >/dev/null 2>&1; then
		zfs set quota=256M "$SET/undo/r$1"
		zfs snapshot "$SET/undo/r$1@r$1"
	fi
	zfs snapshot -r "$SET/vol@r$1"
	"$TOOL" verify -round "$ROOT/r$1.json" -acks "$ROOT/acks-$1.json" -drop-clean-frames
}
# start: the case's dataset comes with its first round. That of the counter-test has
# sync=disabled: there the daemon's syncs do nothing, and a cut takes what it acknowledged.
start() {
	addresses
	case $1 in 6) sync=disabled ;; *) sync=standard ;; esac
	[ "$2" != 01 ] || zfs create -p -o sync="$sync" "$SET/starts/c$1"
	"$TOOL" init -round "$ROOT/rs$1-$2.json"
	sync
	zpool sync "$POOL"
}
startverify() {
	mounted
	addresses
	# A round of the removal may have left it full.
	zfs set quota=none "$SET/starts/c$1"
	zfs snapshot "$SET/starts/c$1@r$2"
	zfs snapshot "$SET/starts@c$1-r$2" # the daemon's log and control_dir, which lie beside it
	"$TOOL" verify -round "$ROOT/rs$1-$2.json" -acks "$ROOT/acks-s$1-$2.json" -drop-clean-frames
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

# older OLD: the dataset and the root folder of another run.
older() {
	[ "$1" != "$run" ] || refuse 'this run itself is never cleaned'
	OLD=$POOL/pc-$1
	OLDROOT=$P/pc-$1
}
# named: every dataset, snapshot and bookmark of the pool that is OLD or below it. It
# reads the whole pool, so that "not there" is an answer and no failed question.
named() {
	all=$(zfs list -H -r -t all -o name "$POOL") || refuse "the datasets of $POOL cannot be listed"
	printf '%s\n' "$all" | awk -v s="$OLD" '$0 == s || (index($0, s) == 1 && substr($0, length(s) + 1, 1) ~ /[\/@#]/)' | sort
}
# look: sets there, which is empty if OLD is gone already.
look() {
	older "$1"
	there=$(named)
	if [ -z "$there" ]; then
		echo "OK $OLD is gone already"
		return 0
	fi
	zfs list -r -t all "$OLD"
	inside=$(zfs list -H -r -t all -o name "$OLD") || refuse "$OLD cannot be listed"
	[ "$(printf '%s\n' "$inside" | sort)" = "$there" ] || refuse "the list of $OLD names something that is not below it, or not all"
	# A clone is always in the same pool, and its origin is a snapshot.
	origins=$(zfs list -H -r -t filesystem,volume -o name,origin "$POOL") || refuse 'the origins cannot be listed'
	clones=$(printf '%s\n' "$origins" | awk -F '\t' -v s="$OLD" '
		function under(n) {return n == s || (index(n, s) == 1 && substr(n, length(s) + 1, 1) ~ /[\/@]/)}
		NF != 2 {print "unread: " $0; next}
		under($2) && !under($1) {print $1}')
	[ -z "$clones" ] || refuse "outside $OLD these depend on it: $clones"
	echo "OK $OLD: $(printf '%s\n' "$there" | wc -l) names, all below it, no clone elsewhere"
}
# undestroyed: why, and what is left. The reason comes last, where the driver shows it.
undestroyed() {
	printf '%s\n' "$err"
	echo 'still there:'
	named
	case $err in *'dataset is busy'*) refuse "$OLD is busy: no running process may use or have mounted anything of that run ($OLDROOT). What is destroyed stays so; the next --clean goes on" ;; esac
	refuse "$OLD could not be destroyed: $err. What is destroyed stays so; the next --clean goes on"
}
clean() {
	look "$1"
	if [ -n "$there" ]; then
		# The workspaces first: fullws/aN is mounted inside full/aN (undows/rN inside
		# undo/rN), so a destroy of the whole run that reaches full/aN first finds it
		# busy (measured: 6 of 6); with fullws gone first it goes through.
		for ws in fullws undows; do
			if zfs list -H -o name "$OLD/$ws" >/dev/null 2>&1; then
				err=$(zfs destroy -r "$OLD/$ws" 2>&1) || undestroyed
			fi
		done
		err=$(zfs destroy -r "$OLD" 2>&1) || undestroyed
		left=$(named)
		[ -z "$left" ] || refuse "still there: $left"
		# ZFS frees the blocks later, in the background, and setup wants the room now.
		timeout 600 zpool wait -t free "$POOL" || echo 'NOTE ZFS still frees blocks'
	fi
	# setup's zfs create made the mount point on the guest's own disk, where destroy
	# may leave it. rmdir takes only an empty folder.
	if [ -L "$OLDROOT" ] || [ -e "$OLDROOT" ]; then
		ls -ldA "$OLDROOT"
		if [ ! -L "$OLDROOT" ] && rmdir "$OLDROOT"; then echo "OK the empty folder $OLDROOT is removed"; else echo "NOTE $OLDROOT is no empty folder: it stays"; fi
	fi
	zfs list -r "$POOL"
	echo "OK $OLD is gone"
}
free() {
	zpool sync "$POOL"
	bytes=$(zfs get -Hp -o value available "$POOL")
	echo "available $bytes"
	zfs list -Hp -d 1 -t filesystem -o name,used "$POOL" | awk -v s="$POOL/pc-" 'index($1, s) == 1 {print "used", $1, $2}'
}

j0() { "$TOOL" j0 -dir "$ROOT/j0-$1" -segments "$1"; }

# bound: two tests of internal/storage/storagecrash with their directories on ZFS, in
# 16K records like the workspaces of the rounds. They run no more than their name says.
bound() {
	case $1 in redo) t=TestRepeatedRedoBounded ;; history) t=TestRestartBoundedByHistory ;; esac
	zfs create -o recordsize=16K "$SET/bound-$1"
	cd "$ROOT/bound-$1"
	TMPDIR=$ROOT/bound-$1 "$ROOT/bin/storagecrash.test" -test.run "^$t\$" -test.v
}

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
	'setup ' | 'free ') ;;
	'look '* | 'clean '*) match "$*" 'power-cut-[0-9]{8}-r[0-9]{1,2}' || refuse 'older run' ;;
	'tool '*) match "$*" '[0-9a-f]{64}' || refuse 'sha256' ;;
	'extra '*) match "$*" '(homelabfs|storagecrash\.test) [0-9a-f]{64}' || refuse 'extra binary' ;;
	'bound '*) match "$*" '(redo|history)' || refuse 'bound arguments' ;;
	'round '* | 'verify '* | 'left '*) match "$*" '[0-9]{2}' || refuse 'round' ;;
	'start '* | 'startverify '*) match "$*" '[1-6] [0-9]{2}' || refuse 'start case and round' ;;
	'fill '*) match "$*" '[1-9] (128K|16K)' || refuse 'fill arguments' ;;
	'refill '*) match "$*" '[1-9]' || refuse 'attempt' ;;
	'j0 '*) match "$*" '(64|1024)' || refuse 'segments' ;;
	'bench '*) match "$*" '(4K|16K|128K) (payload|index) [1-9]' || refuse 'bench arguments' ;;
	*) refuse "action: $action" ;;
	esac
	"$action" "$@"
}
main "$@"
