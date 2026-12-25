#!/bin/sh
# canary-watch.sh (task vk5, CN7 of docs/design/Canary-plan.md): the canary's
# watcher on f3. docs/design/Canary-plan/06-watcher.md: what it does and what
# the driver calls.
#
# Runs on f3 as root under FreeBSD's own sh, from the copy that the driver
# staged as /var/tmp/hfs-nfs7-RUN/bin/canary-watch.sh, next to the staged
# nfs7-serve.sh, which it calls for everything that tool already does:
#     doas -n /bin/sh /var/tmp/hfs-nfs7-RUN/bin/canary-watch.sh ACTION --run RUN --name N ...
#
# Actions (a dry run unless --apply):
#   start --dataset DS --end EPOCH   starts the watcher under daemon(8), apart
#                    from the ssh session. The end time is fixed by the first
#                    start of a run; a later start (after `stop`) gives the
#                    same one or none. Refused while a watcher of the run lives.
#   stop             the watcher ends at its next look. It gives no heartbeat
#                    any more, so the dead-man fails the volume 120 s later
#                    unless the daemon was stopped or released first.
#   finish           the end line of watcher/minutes.jsonl, once, when no
#                    watcher runs
#   status           read-only: the state, the end time, the last minute
#   run              internal, under daemon(8): the looks
#
# A look, every 10 s: `nfs7-serve.sh status` (alive, memory, nfs-status)
# within 30 s, the history's operations from `homelabfs metrics`, the
# dataset's used bytes from `zfs get`. Once a minute also f3's own memory:
# swap in use and in all (swapinfo), pages swapped out since the last minute
# (vm.stats.vm.v_swappgsout), and free, inactive and laundry pages. Every
# minute one line goes to
# watcher/minutes.jsonl (docs/design/Canary-plan/05-evidence.md); a value that
# could not be read is written as null, "not known". A look whose heartbeat
# differs from the look before it writes a line of its own.
#
# The heartbeat is nfs7-serve.sh's, the one its dead-man reads. A look gives
# it only if every value was read and is good, the daemon is this run's and
# is the process seen before in this lifetime, the minute's line and the
# state could be written, and the end time is not over. It never gives one
# again after the volume was ended. So a watcher that is killed, stopped or
# hung, a daemon that does not answer, and a full disk under the watcher's
# files all end the same way: the dead-man fails the volume, within 130 s.
#
# Ended at once, with nfs7-serve.sh fail (SIGUSR1 to the run's daemon, whose
# PID and command line that tool checks, after this one compared PID and
# start time with what it saw before): memory at 512 MiB, the dataset over
# 2.5 GiB, the history at 90%, the end time over, a look that comes 120 s or
# more after the last heartbeat, or the clock set back by 5 s or more.
# The host's memory ends it the same way, with a reason that begins "host:"
# (Paul, 2026-12-25: a full swap makes FreeBSD kill the largest process,
# Rocky's bhyve, which must never happen): swap at 75%, or pages going out in
# each of five minutes with under 1 GiB free. At 50% of swap it writes
# watcher/swap-warning. It changes nothing of the host for it. At 80% of the history it
# writes watcher/read-only for the driver; it cannot reach Rocky itself.
#
# It reads the host; it writes only below /var/tmp/hfs-nfs7-RUN/watcher and,
# through nfs7-serve.sh, the heartbeat and the one signal. It never touches
# Rocky, a zfs property, pf, or anything that is not the run's.
# Exit status: 0 done, 1 failed, 2 refused or usage.
set -eu

ROOT=
BASE=$ROOT/var/tmp
JAIL=hfsnfs7
TICK_S=10             # between two looks
MINUTE_S=60           # between two lines of minutes.jsonl
ASK_S=30              # for an answer of the daemon or of zfs (the plan's limit for nfs-status)
LATE_S=120            # the dead-man's time: a look that comes later than this after the last heartbeat ends the volume
JUMP_S=5              # a step of the clock that is said; set back by this much, the run ends
LONGEST_S=93600       # a run's end is at most 26 h after its first start
RSS_MAX=536870912     # 512 MiB
DATASET_MAX=2684354560 # 2.5 GiB
OPERATIONS=16384      # the history's limit `operations`
SWAP_WARN=50          # percent of f3's swap in use: watcher/swap-warning
SWAP_END=75           # percent: the canary ends, cleanly, before the host kills a process
LOW_FREE=1073741824   # 1 GiB free: below it, pages that go out to swap count
STEADY_MINUTES=5      # so many minutes in a row with pages going out and little free: the canary ends
READ_ONLY_AT=$((OPERATIONS * 80 / 100)) # 13,107: the workload should only read
END_AT=$((OPERATIONS * 90 / 100))       # 14,745

APPLY=0 RUN='' NAME='' DATASET='' END=''

usage() {
	echo "Usage: canary-watch.sh {start|stop|finish|status} --run canary-YYYYMMDD-rN --name NAME [--apply] [--dataset DS --end EPOCH (start)]" >&2
	exit 2
}
say() { printf '%s\n' "$*"; }
refuse() {
	printf 'REFUSED %s\n' "$*" >&2
	exit 2
}
now() { date +%s; }
stamp() { date -u +%Y-%m-%dT%H:%M:%SZ; }
# number TEXT: 0 if it is a whole number of at most 15 digits.
number() { case $1 in '' | *[!0-9]* | ????????????????*) return 1 ;; esac; }
# mono: seconds since boot, which no step of the clock changes (FreeBSD moves
# kern.boottime with the clock). Empty when it cannot be read.
mono() {
	boot=$(sysctl -n kern.boottime 2>/dev/null | sed -n 's/^{ sec = \([0-9]*\),.*/\1/p') || boot=''
	number "$boot" && echo $(($(now) - boot)) || echo ''
}
note() { printf '%s %s\n' "$(stamp)" "$*" >>"$W/watcher.log" 2>/dev/null || true; }

parse() {
	ACTION=${1-}
	[ $# -gt 0 ] && shift
	while [ $# -gt 0 ]; do
		case $1 in
		--apply) APPLY=1 ;;
		--run | --name | --dataset | --end)
			[ $# -ge 2 ] || usage
			case $1 in --run) RUN=$2 ;; --name) NAME=$2 ;; --dataset) DATASET=$2 ;; --end) END=$2 ;; esac
			shift
			;;
		*) usage ;;
		esac
		shift
	done
	printf '%s' "$RUN" | tr '\n' '/' | grep -Eq '^canary-[0-9]{8}-r[0-9]{1,3}$' || usage
	printf '%s' "$NAME" | tr '\n' '/' | grep -Eq '^[a-z0-9][a-z0-9-]{0,31}$' || usage
	case $DATASET in '') ;; *) printf '%s' "$DATASET" | tr '\n' ' ' | grep -Eq '^[A-Za-z0-9][A-Za-z0-9_.:/-]{0,200}$' || usage ;; esac
	case $END in '') ;; *) number "$END" || usage ;; esac
	RUNDIR=$BASE/hfs-nfs7-$RUN
	SERVE=$RUNDIR/bin/nfs7-serve.sh
	SELF=$RUNDIR/bin/canary-watch.sh
	VOL=$RUNDIR/$NAME
	W=$RUNDIR/watcher
	MINUTES=$W/minutes.jsonl
	# The same files as the jail names them.
	JRUN=/var/tmp/hfs-nfs7-$RUN
	JBIN=$JRUN/bin/homelabfs
	JCONFIG=$JRUN/$NAME/config.json
}

serve() { /bin/sh "$SERVE" "$@" --run "$RUN" --name "$NAME"; }
# put FILE TEXT: the whole file or nothing; 1 if the disk did not take it.
put() {
	printf '%s\n' "$2" >"$1.new" 2>/dev/null && mv "$1.new" "$1" 2>/dev/null
}
# started PID: when that process began, as ps says it; empty if there is none
# or only its remains (a zombie that nobody has reaped yet).
started() { ps -o state= -o lstart= -p "$1" 2>/dev/null | tr -s ' ' | sed -n 's/^ //; s/ $//; /^Z/d; s/^[^ ]* //p'; }

# --- one watcher at a time ---------------------------------------------------

# The lock is the directory $W/lock; lock/owner holds the PID and the start
# time of the watcher. A watcher lives if that PID still began then: a PID
# that another process got later is not it.
owner_lives() {
	owner=$(cat "$W/lock/owner" 2>/dev/null) || return 1
	pid=${owner%%|*}
	number "$pid" || return 1
	[ -n "${owner#*|}" ] && [ "$(started "$pid")" = "${owner#*|}" ]
}
# clear_lock: remove the lock of a watcher that is gone. Only `start` does it,
# one at a time (lock.break). A lock without an owner is never removed here:
# a watcher may be between making it and signing it.
clear_lock() {
	[ -d "$W/lock" ] || return 0
	[ -f "$W/lock/owner" ] || refuse "$W/lock has no owner: a watcher is starting, or one died while it started; look, then remove the directory by hand"
	! owner_lives || refuse "a watcher of $RUN runs (PID $(cat "$W/lock/owner" | cut -d'|' -f1))"
	mkdir "$W/lock.break" 2>/dev/null || refuse "$W/lock.break exists: another start clears the lock, or one died doing it; look, then remove it by hand"
	if ! owner_lives; then
		rm -f "$W/lock/owner"
		rmdir "$W/lock"
	fi
	rmdir "$W/lock.break"
}
take_lock() {
	mkdir "$W/lock" 2>/dev/null || refuse "a watcher of $RUN holds $W/lock"
	put "$W/lock/owner" "$$|$(started $$)" || {
		rmdir "$W/lock" 2>/dev/null || true
		refuse "$W/lock/owner cannot be written"
	}
}

# --- a look -------------------------------------------------------------------

# field KEY: the rest of the status line that begins with KEY.
field() { printf '%s\n' "$STATUS" | sed -n "s/^$1 //p" | head -n 1; }
# kib TEXT: bytes of a number of KiB, or null.
kib() { number "$1" && echo $(($1 * 1024)) || echo null; }

# look_daemon: ALIVE (yes, no or null), PID, LIFE, RSS and SERVING (true,
# false or null) from one answer of nfs7-serve.sh status; BEGAN, when that
# process started, from ps.
look_daemon() {
	ALIVE=null PID='' LIFE='' RSS=null SERVING=null BEGAN=''
	STATUS=$(timeout "$ASK_S" /bin/sh "$SERVE" status --run "$RUN" --name "$NAME" 2>/dev/null) || return 0
	case $(field ALIVE) in
	"yes PID "*)
		ALIVE=yes PID=$(field ALIVE | cut -d' ' -f3)
		! number "$PID" || BEGAN=$(started "$PID")
		;;
	no) ALIVE=no SERVING=false ;;
	*) return 0 ;;
	esac
	LIFE=$(field LIFETIME | cut -d' ' -f1)
	RSS=$(kib "$(field RSS)")
	[ "$ALIVE" = yes ] || return 0
	case $(field LIFETIME) in *" MODE run") ;; *) SERVING=false; return 0 ;; esac
	case $(field NFSSTATUS) in
	*'"serving":true'*'"domain_closed":false'*) SERVING=true ;;
	*'"serving":'*) SERVING=false ;;
	esac
}

# look_history: the operations in use, from the textfile that the daemon's own
# `metrics` writes below the watcher's directory.
look_history() {
	HISTORY=null
	rm -f "$W/metrics"/*.prom 2>/dev/null || true
	timeout "$ASK_S" jexec "$JAIL" "$JBIN" metrics --config "$JCONFIG" --textfile "$JRUN/watcher/metrics" >/dev/null 2>&1 || return 0
	h=$(cat "$W/metrics"/*.prom 2>/dev/null | sed -n 's/^homelabfs_history_use{[^}]*limit="operations"[^}]*} \([0-9]*\)$/\1/p') || return 0
	number "$h" && HISTORY=$h
	return 0
}

# look_host DUE: f3's own memory, once a minute (DUE 1); what could not be
# read is asked again at the next look. SWAP and SWAP_TOTAL (bytes, all
# devices), SWAP_OUT (pages swapped out since the last reading; 0 at the
# first), FREE, INACTIVE and LAUNDRY (bytes); null what could not be read.
look_host() {
	if [ "$1" = 1 ] || [ "$SWAP" = null ] || [ "$SWAP_TOTAL" = null ]; then look_swap; fi
	if [ "$1" = 1 ] || [ "$FREE" = null ]; then look_vm; fi
}
# swapinfo's answer must begin with its header line and hold numbers only: a
# host without swap has the header alone (0 of 0), any other text is not known.
look_swap() {
	SWAP=null SWAP_TOTAL=null
	sw=$(timeout "$ASK_S" swapinfo -k 2>/dev/null) || return 0
	# shellcheck disable=SC2046
	set -- $(printf '%s\n' "$sw" | awk 'NR == 1 && $2 != "1K-blocks" {bad = 1}
		NR > 1 && $1 != "Total" {if ($2 !~ /^[0-9]+$/ || $3 !~ /^[0-9]+$/) bad = 1; t += $2; u += $3}
		END {if (bad || NR < 1) print "- -"; else printf "%d %d\n", t, u}')
	SWAP_TOTAL=$(kib "${1-}") SWAP=$(kib "${2-}")
}
# STEADY counts the readings in a row with pages going out and little free;
# a reading that fails begins the count anew.
look_vm() {
	SWAP_OUT=null FREE=null INACTIVE=null LAUNDRY=null steady=$STEADY STEADY=0
	vm=$(sysctl -n vm.stats.vm.v_swappgsout vm.stats.vm.v_free_count vm.stats.vm.v_inactive_count vm.stats.vm.v_laundry_count hw.pagesize 2>/dev/null) || vm=''
	# shellcheck disable=SC2086
	set -- $vm
	[ $# = 5 ] || return 0
	for v; do number "$v" || return 0; done
	FREE=$(($2 * $5)) INACTIVE=$(($3 * $5)) LAUNDRY=$(($4 * $5)) SWAP_OUT=0
	if [ -n "$OUT_LAST" ] && [ "$1" -ge "$OUT_LAST" ]; then SWAP_OUT=$(($1 - OUT_LAST)); fi
	OUT_LAST=$1
	if [ "$SWAP_OUT" -gt 0 ] && [ "$FREE" -lt "$LOW_FREE" ]; then STEADY=$((steady + 1)); fi
}

look_dataset() {
	USED=null
	u=$(timeout "$ASK_S" zfs get -Hp -o value used "$DATASET" 2>/dev/null) || return 0
	number "$u" && USED=$u
	return 0
}

# same_daemon: the PID is the one seen first in this lifetime, begun at the
# same time. A new lifetime (the driver started the daemon again) is seen new.
same_daemon() {
	[ "$ALIVE" = yes ] && number "$PID" && [ -n "$LIFE" ] || return 1
	began=$(started "$PID")
	[ -n "$began" ] || return 1
	seen=$(cat "$W/daemon.seen" 2>/dev/null) || seen=''
	case $seen in
	"$LIFE|"*) [ "$seen" = "$LIFE|$PID|$began" ] ;;
	*) put "$W/daemon.seen" "$LIFE|$PID|$began" ;;
	esac
}

# broken: the limit that a read value breaks, or nothing.
broken() {
	if [ "$RSS" != null ] && [ "$RSS" -ge "$RSS_MAX" ]; then echo "memory $RSS bytes, the limit is $RSS_MAX"; fi
	if [ "$USED" != null ] && [ "$USED" -gt "$DATASET_MAX" ]; then echo "dataset $USED bytes, the limit is $DATASET_MAX"; fi
	if [ "$HISTORY" != null ] && [ "$HISTORY" -ge "$END_AT" ]; then echo "history $HISTORY operations, 90% of $OPERATIONS"; fi
	# The host's own limits come last: what HomelabFS broke is said first.
	if swap_at "$SWAP_END"; then echo "host: swap $SWAP of $SWAP_TOTAL bytes in use, $SWAP_END% or more"; fi
	if [ "$STEADY" -ge "$STEADY_MINUTES" ]; then echo "host: pages went out to swap in each of the last $STEADY minutes with under $LOW_FREE bytes free"; fi
}
# swap_at PERCENT: so much of f3's swap is in use.
swap_at() {
	[ "$SWAP" != null ] && [ "$SWAP_TOTAL" != null ] && [ "$SWAP_TOTAL" -gt 0 ] && [ $((SWAP * 100)) -ge $((SWAP_TOTAL * $1)) ]
}

# unknown: why this look gives no heartbeat, or nothing.
unknown() {
	[ "$ALIVE" != null ] || { echo "nfs7-serve.sh status gave no answer within $ASK_S s"; return 0; }
	[ "$ALIVE" = yes ] || { echo "no daemon of the run is alive"; return 0; }
	[ "$SERVING" = true ] || { echo "nfs-status: serving is $SERVING"; return 0; }
	for v in "memory $RSS" "history $HISTORY" "dataset $USED" "swap $SWAP" "swap-total $SWAP_TOTAL" "swapped-out $SWAP_OUT" "free $FREE"; do
		[ "${v#* }" != null ] || { echo "${v% *} is not known"; return 0; }
	done
	same_daemon || echo "PID $PID is not the daemon that was seen first in $LIFE, or the watcher's files cannot be written"
}

# --- the end ------------------------------------------------------------------

# end_volume WHY: once. The volume is failed by the reviewed tool, which
# checks the PID and its command line itself and holds the volume's lock; this
# one first compares the PID and its start time with what it saw before, and
# sends nothing if the dead-man has acted or the process is another one.
end_volume() {
	note "END $1"
	put "$W/ended" "$(stamp) $1" || true
	# A new look right before the signal; with no answer, what the last one saw.
	was="$ALIVE|$PID|$LIFE"
	look_daemon
	[ "$ALIVE" != null ] || { ALIVE=${was%%|*} LIFE=${was##*|} PID=${was#*|}; PID=${PID%|*}; }
	life=$(cat "$VOL/current" 2>/dev/null) || life=''
	if [ -f "$VOL/life-$life/deadman.fired" ]; then
		note "the dead-man has failed the volume already: no signal"
	elif ! same_daemon; then
		note "no signal: the daemon is not alive, or PID ${PID:-?} is not the process seen first in ${LIFE:-this lifetime}; the dead-man acts"
	elif serve fail --apply >>"$W/watcher.log" 2>&1; then
		note "nfs7-serve.sh fail: sent"
	else
		note "nfs7-serve.sh fail was refused or failed: the dead-man acts"
	fi
}

# minute GOOD: one line of minutes.jsonl; 1 if the disk did not take it. The
# daemon's PID and start time (as ps prints it) are in every line: the reader
# sees each new daemon, planned or not (review uk5, E14).
minute() {
	pid=null began=null
	if number "$PID"; then pid=$PID; fi
	case $BEGAN in '' | *[!A-Za-z0-9\ :]*) ;; *) began="\"$BEGAN\"" ;; esac
	printf '{"at":"%s","daemon_pid":%s,"daemon_started":%s,"dataset_used_bytes":%s,"free_bytes":%s,"heartbeat":%s,"history_operations":%s,"inactive_bytes":%s,"laundry_bytes":%s,"rss_bytes":%s,"serving":%s,"swap_bytes":%s,"swap_out_pages":%s,"swap_total_bytes":%s}\n' \
		"$(stamp)" "$pid" "$began" "$USED" "$FREE" "$1" "$HISTORY" "$INACTIVE" "$LAUNDRY" "$RSS" "$SERVING" "$SWAP" "$SWAP_OUT" "$SWAP_TOTAL" >>"$MINUTES" 2>/dev/null
}

# over T M JUMP: why the time is over, or nothing. The wall clock and the time
# since boot both count, whichever says so first: a clock set back gives no
# more time. A clock set back also ends the run by itself: the heartbeat on
# the disk is then a time to come, and the dead-man would wait that much
# longer for a watcher that dies.
over() {
	if [ "$1" -ge "$END" ]; then echo "the end time $END is over"; return 0; fi
	if [ -z "$2" ]; then return 0; fi
	if [ "$2" -ge "$M_END" ]; then echo "the run's time is over by the time since boot"; return 0; fi
	if [ "$3" -le "-$JUMP_S" ]; then echo "the clock was set back by ${3#-} s: the dead-man would wait that much longer"; return 0; fi
	if [ $(($2 - M_BEAT)) -ge "$LATE_S" ]; then echo "no heartbeat for $(($2 - M_BEAT)) s: the dead-man's $LATE_S s have passed"; fi
}

# judge T M JUMP: WHY (what ends the run, or empty), GAP (what could not be
# read) and GOOD (true: this look may give a heartbeat), and the two warnings.
judge() {
	why=$(over "$1" "$2" "$3")
	[ -n "$why" ] || why=$(broken | head -n 1)
	good=true
	if [ -n "$why" ] || [ -z "$2" ]; then good=false; fi
	gap=$(unknown)
	[ -z "$gap" ] || good=false
	[ -z "$gap" ] || [ "$gap" = "$GAP_SAID" ] || note "no heartbeat: $gap"
	GAP_SAID=$gap
	if swap_at "$SWAP_WARN" && [ ! -f "$W/swap-warning" ]; then
		put "$W/swap-warning" "$(stamp) swap $SWAP of $SWAP_TOTAL bytes" || good=false
		note "host: swap $SWAP of $SWAP_TOTAL bytes in use, $SWAP_WARN% or more (watcher/swap-warning); at $SWAP_END% the canary ends"
	fi
	if [ "$HISTORY" != null ] && [ "$HISTORY" -ge "$READ_ONLY_AT" ] && [ ! -f "$W/read-only" ]; then
		put "$W/read-only" "$(stamp) history $HISTORY of $OPERATIONS" || good=false
		note "history $HISTORY operations, 80% of $OPERATIONS: the workload should only read (watcher/read-only)"
	fi
}

# beat: the heartbeat of a good look. The time again, right before it: a look
# that was held (SIGSTOP, a slow disk) past the dead-man's time gives none.
beat() {
	m=$(mono)
	why=$(over "$(now)" "$m" 0)
	if [ -n "$why" ]; then
		end_volume "$why"
		return 1
	fi
	if serve heartbeat --apply >/dev/null 2>&1; then M_BEAT=$m; fi
}

# tick: one look. It returns 1 when the watcher is done.
tick() {
	t=$(now) m=$(mono) jump=0
	if [ -n "$m" ] && [ -n "$M_LAST" ]; then
		jump=$(((t - T_LAST) - (m - M_LAST)))
		[ "${jump#-}" -lt "$JUMP_S" ] || note "the clock jumped by $jump s"
	fi
	T_LAST=$t M_LAST=$m due=0
	if [ -z "$m" ] || [ "$m" -ge "$M_MINUTE" ] || [ -z "$GOOD_LAST" ]; then due=1; fi
	look_daemon
	look_history
	look_dataset
	look_host "$due"
	judge "$t" "$m" "$jump"
	# A line every minute, and at every look whose heartbeat is not the last look's.
	if [ "$due" = 1 ] || [ "$good" != "$GOOD_LAST" ]; then
		minute "$good" || { good=false; note "minutes.jsonl could not be written"; }
		[ -z "$m" ] || [ "$m" -lt "$M_MINUTE" ] || M_MINUTE=$((M_MINUTE + MINUTE_S))
		[ -z "$m" ] || [ "$m" -lt "$M_MINUTE" ] || M_MINUTE=$((m + MINUTE_S))
	fi
	GOOD_LAST=$good
	put "$W/state" "$(stamp) heartbeat=$good ${why:-${gap:-good}}" || good=false
	if [ -n "$why" ]; then
		end_volume "$why"
		return 1
	fi
	[ "$good" != true ] || beat || return 1
	[ ! -f "$W/stop" ] || { note "stopped by $W/stop"; return 1; }
}

run() {
	[ "$APPLY" = 1 ] || refuse "run is the watcher itself, under daemon(8) with --apply"
	END=$(cat "$W/end" 2>/dev/null) && number "$END" || refuse "$W/end is missing: start sets it"
	DATASET=$(cat "$W/dataset" 2>/dev/null) && [ -n "$DATASET" ] || refuse "$W/dataset is missing: start sets it"
	[ ! -f "$W/ended" ] || refuse "the volume of $RUN was ended ($(cat "$W/ended")): no second try"
	take_lock
	trap 'rm -f "$W/lock/owner"; rmdir "$W/lock" 2>/dev/null; exit 0' TERM INT
	m=$(mono) t=$(now)
	[ -n "$m" ] || note "the time since boot cannot be read: no heartbeat"
	OUT_LAST='' STEADY=0 SWAP=null SWAP_TOTAL=null FREE=null
	T_LAST=$t M_LAST=$m M_BEAT=${m:-0} GAP_SAID='' GOOD_LAST='' M_MINUTE=$((${m:-0} + MINUTE_S)) M_END=$((${m:-0} + END - t))
	note "watcher $$ started: end $END, dataset $DATASET"
	while tick; do sleep "$TICK_S"; done
	rm -f "$W/lock/owner"
	rmdir "$W/lock" 2>/dev/null || true
}

# --- the driver's actions -----------------------------------------------------

start() {
	[ -n "$DATASET" ] || usage
	[ -f "$SERVE" ] && [ -f "$SELF" ] || refuse "$SERVE and $SELF must be staged"
	[ -d "$VOL" ] || refuse "no volume $VOL"
	[ ! -f "$W/ended" ] || refuse "the volume of $RUN was ended ($(cat "$W/ended")): no second try"
	if [ -f "$W/end" ]; then
		[ -z "$END" ] || [ "$END" = "$(cat "$W/end")" ] || refuse "the end time of $RUN is $(cat "$W/end"), fixed by its first start"
		END=$(cat "$W/end")
	fi
	number "$END" || usage
	[ "$END" -gt "$(now)" ] || refuse "the end time $END is over"
	[ -f "$W/end" ] || [ $((END - $(now))) -le "$LONGEST_S" ] || refuse "the end time is more than $LONGEST_S s away"
	say "+ watcher of $RUN until $END ($(date -u -r "$END" +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || echo "epoch $END")), dataset $DATASET: daemon(8) /bin/sh $SELF run"
	[ "$APPLY" = 1 ] || return 0
	mkdir -p -m 0700 "$W" "$W/metrics"
	clear_lock
	rm -f "$W/stop"
	put "$W/end" "$END" && put "$W/dataset" "$DATASET" || refuse "$W cannot be written"
	daemon -f -p "$W/daemon.pid" -o "$W/watcher.out" /bin/sh "$SELF" run --run "$RUN" --name "$NAME" --apply
	i=0
	while [ "$i" -lt 50 ] && ! owner_lives; do sleep 0.1; i=$((i + 1)); done
	owner_lives || { say "FAIL the watcher did not start (see $W/watcher.out)" >&2; exit 1; }
	say "PASS watcher $(cut -d'|' -f1 "$W/lock/owner") of $RUN runs"
}

stop() {
	say "+ $W/stop: the watcher ends at its next look and gives no heartbeat any more"
	[ "$APPLY" = 1 ] || return 0
	[ -d "$W" ] || refuse "no watcher directory $W"
	: >"$W/stop"
	i=0
	while owner_lives; do
		[ "$i" -lt $((TICK_S + 3 * ASK_S + 10)) ] || { say "FAIL the watcher still runs" >&2; exit 1; }
		sleep 1
		i=$((i + 1))
	done
	say "PASS no watcher of $RUN runs"
}

finish() {
	[ -f "$MINUTES" ] || refuse "no $MINUTES"
	! owner_lives || refuse "a watcher of $RUN runs: stop it first"
	[ ! -d "$W/lock" ] || refuse "$W/lock is there: a watcher died; its last line may be cut"
	! tail -n 1 "$MINUTES" | grep -q '^{"end":' || refuse "$MINUTES has its end line"
	[ -z "$(tail -c 1 "$MINUTES")" ] || refuse "$MINUTES ends in a cut line: it stays as it is, and the evaluator says so"
	lines=$(wc -l <"$MINUTES" | tr -d ' ')
	say "+ end line: $lines minutes"
	[ "$APPLY" = 1 ] || return 0
	printf '{"end":"%s","minutes":%s,"run":"%s"}\n' "$(stamp)" "$lines" "$RUN" >>"$MINUTES"
}

status() {
	say "WATCHER $(if owner_lives; then echo "runs PID $(cut -d'|' -f1 "$W/lock/owner")"; elif [ -d "$W/lock" ]; then echo "died (its lock is left)"; else echo no; fi)"
	say "END $(cat "$W/end" 2>/dev/null || echo -) NOW $(now)"
	say "STATE $(cat "$W/state" 2>/dev/null || echo -)"
	say "ENDED $(cat "$W/ended" 2>/dev/null || echo no)"
	say "READONLY $(cat "$W/read-only" 2>/dev/null || echo no)"
	say "SWAPWARNING $(cat "$W/swap-warning" 2>/dev/null || echo no)"
	say "LAST $(tail -n 1 "$MINUTES" 2>/dev/null || echo -)"
}

parse "$@"
case $ACTION in
start) start ;;
stop) stop ;;
finish) finish ;;
status) status ;;
run) run ;;
*) usage ;;
esac
