#!/bin/sh
# native-suite-guest.sh (task 205): the guest side of the native suite
# (docs/lab/Native-suite.md). Runs as root in hfs-test0 to hfs-test2, always on
# stdin:
#     ssh GUEST '/bin/sh -s -- ACTION RUN ARGS' < tools/lab/native-suite-guest.sh
#
#   facts RUN              read-only: what a window needs here; exit 1 on any BAD
#   setup RUN              the run's own dataset hfsdataN/ns-DATE-rN, which must be
#                          new, and the second address of this guest
#   enable RUN SHA SHA     check the uploaded homelabfs and hfs-native, enable them
#   cut RUN PEER           a blackhole route to guest PEER's second address
#   heal RUN PEER          take exactly that route away
#   tool RUN COMMAND ARGS  hfs-native COMMAND -root DIR ARGS
#   keep RUN PART          a snapshot of the run's dataset, and PART's record as
#                          a tar on stdout
#   rows-facts RUN         read-only: what the parts row-* need beside facts
#   rows-on RUN PART       a pool of the part's own, hfsrow, on a file in the run's
#                          dataset, over a layer (gnop) that can fail or delay it
#   rows-off RUN           mend that layer, end what runs from that pool, take the
#                          pool and the layer away; repeatable. The file stays. It
#                          touches them only if rows-on of this run made them
#   rows-gone RUN          read-only: nothing of them is left, so the guest can shut down
#   undo RUN               rows-off; end what the run started, take its routes and the
#                          second address away; repeatable. Nothing if RUN was
#                          never set up here: they are another run's then
# It touches no other dataset and destroys none. It signals a process only through the
# supervisor that started it, or if its program lies on the pool hfsrow. Only for
# the parts row-* it loads a module, geom_nop; the tests of these parts load ipfw, open
# by default, and rows-off takes their rules away. Both modules stay until the guest ends.
# Exit: 0 done, 1 a check failed or an answer that was not wanted, 2 refused.
set -eu
umask 077
LC_ALL=C TZ=UTC
export LC_ALL TZ
PATH=/sbin:/bin:/usr/sbin:/usr/bin:/usr/local/sbin:/usr/local/bin
export PATH
P=
NET=172.31.253
PORTS='32379 32380 32443 32444'
QUOTA=2 # GiB for the whole run
ROWS=4  # GiB more for each part row-*: the size of its pool, in a sparse file that stays
ROW=hfsrow
UNIT=77 # of the memory disk under that pool
RULES='7641 7642' # of ipfw, in internal/daemoncli/rows_vms_linux_test.go
BAD=0 CALL=0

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

# card ADDRESS: the interface that has it, or nothing.
card() { ifconfig -a | awk -v a="$1" '/^[a-z]/ {i = $1; sub(/:$/, "", i)} $1 == "inet" && $2 == a {print i}'; }
# who_am_i sets N, the number of this guest: its address says so.
who_am_i() {
	N=
	for n in 0 1 2; do
		if [ -n "$(card "$NET.1$((n + 1))")" ]; then N=$n; fi
	done
	[ -n "$N" ] || refuse 'this is none of the three guests'
}
second() { echo "$NET.2$(($1 + 1))"; }
# holed ADDRESS: a host route to it is a blackhole.
holed() { route -n get -host "$1" 2>/dev/null | grep -q BLACKHOLE; }

facts() {
	echo "guest $N: $(uname -sr), $(date +%s) seconds since 1970"
	health=$(zpool list -H -o health "$POOL" 2>&1) || true
	if [ "$health" = ONLINE ]; then ok "$POOL is ONLINE"; else bad "$POOL: $health"; fi
	free=$(zfs get -Hp -o value available "$POOL" 2>&1) || true
	if match "$free" '[0-9]{1,18}' && [ "$free" -ge $((QUOTA * 1073741824)) ]; then ok "$free bytes free"; else bad "$free bytes free, want $QUOTA GiB"; fi
	if zfs list -H -o name "$SET" >/dev/null 2>&1 || [ -e "$ROOT" ]; then bad "$SET or $ROOT exists: a run is never reused"; else ok "$SET is new"; fi
	for port in $PORTS; do
		used=$(sockstat -4l -p "$port" | awk 'NR > 1')
		if [ -z "$used" ]; then ok "port $port is free"; else bad "port $port: $used"; fi
	done
	for n in 0 1 2; do
		a=$(second "$n")
		if [ -n "$(card "$a")" ] || ping -c 1 -t 1 "$a" >/dev/null 2>&1; then bad "somebody has $a"; else ok "nobody has $a"; fi
		if holed "$a"; then bad "a blackhole route to $a is there"; fi
	done
	missing=
	for c in awk grep ifconfig ping ps route sha256 sockstat tar zfs zpool; do command -v "$c" >/dev/null || missing="$missing $c"; done
	if [ -z "$missing" ]; then ok 'commands'; else bad "commands missing:$missing"; fi
}

setup() {
	! zfs list -H -o name "$SET" >/dev/null 2>&1 || refuse "$SET exists: a run is never reused"
	[ ! -e "$ROOT" ] || refuse "$ROOT exists"
	zfs create -o quota="${QUOTA}G" -o mountpoint="$ROOT" "$SET"
	chmod 0700 "$ROOT"
	mkdir -p "$ROOT/bin" "$ROOT/conf" "$ROOT/parts" "$ROOT/run"
	ifconfig "$(card "$NET.1$((N + 1))")" inet "$(second "$N")/32" alias
	[ -n "$(card "$(second "$N")")" ] || refuse 'the second address is not there'
	ok "guest $N is set up"
}

enable() {
	for f in homelabfs hfs-native; do
		[ "$(sha256 -q "$ROOT/bin/$f.new")" = "$1" ] || refuse "the uploaded $f differs"
		chmod 0500 "$ROOT/bin/$f.new"
		mv "$ROOT/bin/$f.new" "$ROOT/bin/$f"
		shift
	done
	[ "$(cat "$ROOT/conf/self")" = "$N" ] || refuse 'the configuration is another guest'"'"'s'
}

peer() {
	match "$1" '[012]' && [ "$1" != "$N" ] || refuse "peer $1"
	ADDRESS=$(second "$1")
}
cut() {
	peer "$1"
	holed "$ADDRESS" || route -n add -host "$ADDRESS" 127.0.0.1 -blackhole
	holed "$ADDRESS" || refuse "no blackhole route to $ADDRESS after route add"
}
heal() {
	peer "$1"
	! holed "$ADDRESS" || route -n delete -host "$ADDRESS"
	! holed "$ADDRESS" || refuse "the blackhole route to $ADDRESS stays"
}

tool() {
	command=$1
	shift
	exec "$ROOT/bin/hfs-native" "$command" -root "$ROOT" "$@"
}

# keep writes nothing but the tar to stdout.
keep() {
	zfs snapshot "$SET@$1" >&2 || echo "NOTE no snapshot of $SET for $1" >&2
	exec tar -cf - --exclude '*.pipe' -C "$ROOT/parts" "$1"
}

there() { zpool list -H -o name "$ROW" >/dev/null 2>&1; }
layered() { gnop list "md$UNIT.nop" >/dev/null 2>&1; }
filed() { mdconfig -l -u "$UNIT" >/dev/null 2>&1; }
# of_rows: the processes whose program lies on the rows' pool.
of_rows() { ps -axww -o pid= -o command= | awk -v at="$P/$ROW/" 'index($2, at) == 1 {print $1}'; }
# within SECONDS COMMAND: repeat it until it succeeds.
within() {
	left=$1
	shift
	until "$@"; do
		left=$((left - 1))
		[ "$left" -gt 0 ] || return 1
		sleep 1
	done
}
none_of_rows() { [ -z "$(of_rows)" ]; }
# ours: the memory disk is one of this run's files.
ours() { mdconfig -l -v -u "$UNIT" 2>/dev/null | grep -qF "$ROOT/rows/"; }
# bounded SECONDS COMMAND: give up on it then, even if it hangs in the kernel, where no
# signal ends it and timeout(1) would wait with it.
bounded() {
	max=$1 CALL=$((CALL + 1))
	shift
	at_end=$ROOT/rows/status.$$.$CALL # of its own: one that was given up may still end
	{
		status=0
		"$@" || status=$?
		echo "$status" >"$at_end"
	} >"$at_end.said" 2>&1 &
	within "$max" test -s "$at_end" || {
		kill -KILL "$!" 2>/dev/null || true # no further try of a loop in it
		echo "no end within $max s: $*"
		return 1
	}
	cat "$at_end.said"
	status=$(cat "$at_end")
	rm -f "$at_end" "$at_end.said"
	return "$status"
}

rows_facts() {
	free=$(zfs get -Hp -o value available "$POOL" 2>&1) || true
	if match "$free" '[0-9]{1,18}' && [ "$free" -ge $(((QUOTA + ROWS) * 1073741824)) ]; then ok "$free bytes free"; else bad "$free bytes free, want $((QUOTA + ROWS)) GiB"; fi
	if there; then bad "a pool $ROW is there"; else ok "no pool $ROW"; fi
	if [ -n "$(ls -A "$P/$ROW" 2>/dev/null)" ]; then bad "$P/$ROW holds files: no pool can be mounted there"; fi
	if filed; then bad "a memory disk $UNIT is there"; else ok "no memory disk $UNIT"; fi
	used=$(sockstat -4l -p 7640 | awk 'NR > 1')
	if [ -z "$used" ]; then ok 'port 7640 is free'; else bad "port 7640: $used"; fi
	# 65535 is its own, in two lines once a rule was there.
	if kldstat -q -m ipfw && ipfw list | grep -qv '^65535 '; then bad 'ipfw has rules'; else ok 'ipfw has no rule of its own'; fi
	missing=
	for c in fsync gnop jot kldload mdconfig mount nc pwait timeout truncate umount; do command -v "$c" >/dev/null || missing="$missing $c"; done
	if [ -z "$missing" ]; then ok 'commands'; else bad "commands missing:$missing"; fi
}

rows_on() {
	! there && ! filed || refuse "a pool $ROW or a memory disk $UNIT is there: rows-off first"
	[ ! -e "$ROOT/rows/$1.img" ] || refuse "$1 ran already"
	mkdir -p "$ROOT/rows" "$ROOT/parts/$1"
	truncate -s "${ROWS}G" "$ROOT/rows/$1.img"
	# The files of earlier parts stay, so each of them has its room too.
	zfs set quota="$((QUOTA + ROWS * $(find "$ROOT/rows" -name '*.img' | wc -l)))G" "$SET"
	echo "$1" >"$ROOT/rows/on"
	kldload -n geom_nop
	mdconfig -a -t vnode -f "$ROOT/rows/$1.img" -u "$UNIT"
	gnop create "md$UNIT"
	# In no cache file: the guest must not look for it at its next start.
	zpool create -o cachefile=none -O atime=off -m "$P/$ROW" "$ROW" "/dev/md$UNIT.nop"
	ok "guest $N has the pool $ROW for $1"
}

# rows_off: first the disk, since a process that waits for a broken one cannot end, and
# a guest with a pool that stands still does not shut down.
rows_off() {
	if [ ! -e "$ROOT/rows/on" ]; then
		ok "guest $N: no part row-* of this run is on"
		return 0
	fi
	if { filed || there; } && ! ours; then
		bad "the memory disk $UNIT or the pool $ROW is not this run's: nothing is touched"
		return 0
	fi
	if layered; then gnop configure -r 0 -w 0 -q 0 -x 0 "md$UNIT.nop" || bad 'the layer under the pool is not mended'; fi
	if there; then
		# An export of a pool that still stands still would hang, and every zpool behind it.
		if ! bounded 60 zpool clear "$ROW"; then
			bad "$ROW does not go on"
			return 0
		fi
		for p in $(of_rows); do kill -TERM "$p" 2>/dev/null || true; done
		within 30 none_of_rows || for p in $(of_rows); do kill -KILL "$p" 2>/dev/null || true; done
		within 30 none_of_rows || bad "these still run from $ROW: $(of_rows | tr '\n' ' ')"
		for at in $(mount -p | awk -v at="$P/$ROW/" 'index($2, at) == 1 && $3 != "zfs" {print $2}' | sort -r); do
			bounded 20 umount "$at" || bounded 20 umount -f "$at" || bad "$at stays mounted"
		done
		if ! bounded 40 within 30 zpool export "$ROW" && ! bounded 40 zpool export -f "$ROW"; then
			bad "$ROW is not exported"
			return 0
		fi
	fi
	if kldstat -q -m ipfw; then for r in $RULES; do ipfw -q delete "$r" 2>/dev/null || true; done; fi
	! layered || gnop destroy "md$UNIT.nop" || bad 'the layer stays'
	! filed || mdconfig -d -u "$UNIT" || bad "the memory disk $UNIT stays"
	if [ "$BAD" = 0 ]; then
		rm "$ROOT/rows/on"
		ok "guest $N: no pool $ROW"
	fi
}
rows_gone() {
	if [ -e "$ROOT/rows/on" ]; then bad "rows-off did not end well"; fi
	if there; then bad "the pool $ROW is there"; fi
	if layered || filed; then bad "its disk md$UNIT is there"; fi
	[ "$BAD" = 1 ] || ok "guest $N: nothing of a part row-* is left"
}

undo() {
	if [ ! -d "$ROOT/run" ]; then
		ok "guest $N: this run was never set up here"
		return 0
	fi
	rows_off # first: a guest with that pool may not shut down
	for n in 0 1 2; do
		if [ "$n" != "$N" ]; then heal "$n"; fi
	done
	if [ -x "$ROOT/bin/hfs-native" ] && [ -e "$ROOT/conf/self" ]; then
		"$ROOT/bin/hfs-native" end-all -root "$ROOT" || BAD=1
	fi
	at=$(card "$(second "$N")")
	[ -z "$at" ] || ifconfig "$at" inet "$(second "$N")" -alias
	[ -z "$(card "$(second "$N")")" ] || bad 'the second address stays'
	for port in $PORTS; do
		used=$(sockstat -4l -p "$port" | awk 'NR > 1')
		[ -z "$used" ] || bad "port $port: $used"
	done
	[ "$BAD" = 1 ] || ok "guest $N: nothing of the run is left but its dataset"
}

main() {
	action=${1-}
	run=${2-}
	match "$run" 'native-suite-[0-9]{8}-r[0-9]{1,2}' || refuse 'run name'
	who_am_i
	POOL=hfsdata$N
	SET=$POOL/ns-${run#native-suite-}
	ROOT=$P/ns-${run#native-suite-}
	shift 2
	case "$action $#" in
	'facts 0' | 'setup 0' | 'undo 0' | 'rows-facts 0' | 'rows-off 0' | 'rows-gone 0' | 'cut 1' | 'heal 1') ;;
	'enable 2') match "$1 $2" '[0-9a-f]{64} [0-9a-f]{64}' || refuse 'sha256' ;;
	'rows-on 1') match "$1" 'row-[a-z-]{1,16}' || refuse 'part' ;;
	'keep 1') match "$1" '[a-z-]{1,20}' || refuse 'part' ;;
	'tool '*) match "${1-}" '[a-z-]{1,20}' || refuse 'command' ;;
	*) refuse "action or argument count: $action $#" ;;
	esac
	case $action in rows-*) action=rows_${action#rows-} ;; esac
	"$action" "$@"
	exit "$BAD"
}
main "$@"
