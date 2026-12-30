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
#                    start of a run, by the clock and (by its first watcher)
#                    in time since boot; a later start (after `stop`) gives
#                    the same one or none. Refused while a watcher of the run lives.
#   stop             the watcher ends at its next look. It gives no heartbeat
#                    any more, so the dead-man fails the volume 120 s later
#                    unless the daemon was stopped or released first.
#   finish           the end line of watcher/minutes.jsonl, once, when no
#                    watcher runs
#   status           read-only: the state, the end time, the last minute
#   run              internal, under daemon(8): the looks
#
# A look, every 10 s: the history's operations from `homelabfs metrics`, the
# dataset's used bytes from `zfs get`, f3's swap in use and in all
# (swapinfo), and last `nfs7-serve.sh status` (alive, memory, nfs-status),
# each within 30 s. Once a minute also the pages swapped out since the last
# minute (vm.stats.vm.v_swappgsout), and free, inactive and laundry pages. Every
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
# PID and command line that tool checks, after this one compared the PID and
# when it began with what it saw before): memory at 512 MiB, the dataset over
# 2.5 GiB, the history at 90%, the end time over, a look that comes 120 s or
# more after the last heartbeat, the clock set back by 5 s or more, a dead-man
# that is gone (three looks in a row) or that cannot look (the volume's lock
# held by one holder for 300 s). If that tool cannot do it within 60 s (the
# volume's lock is held), the watcher sends the one SIGUSR1 itself, to the
# process that it has just proven to be the daemon seen first. An end that
# could not be made is said in watcher/not-ended, and the exit status is 1.
#
# A process is known by its PID and by when it began, counted in seconds
# since boot (the time since boot now, less ps's etimes): a step of the clock
# moves `ps -o lstart` of every process on FreeBSD, and leaves that
# (review vk5, W1). The same lstart to the second counts too.
# The host's memory ends it the same way, with a reason that begins "host:"
# (the operator, 2026-12-25: a full swap makes FreeBSD kill the largest process,
# Rocky's bhyve, which must never happen): swap at 75%, or pages going out in
# each of five minutes with under 1 GiB free. At 50% of swap it writes
# watcher/swap-warning. It changes nothing of the host for it. At 80% of the history it
# writes watcher/read-only for the driver; it cannot reach Rocky itself.
#
# It reads the host; it writes only below /var/tmp/hfs-nfs7-RUN/watcher and,
# through nfs7-serve.sh, the heartbeat and the one signal. It never touches
# Rocky, a zfs property, pf, or anything that is not the run's.
# Exit status: 0 done, 1 failed (also: the volume could not be ended), 2 refused or usage.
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
PS_SAY_S=5            # a ps that has not answered by then: the watcher says that it waits
PS_S=30               # for an answer of ps; none in time is no reading
PS_GONE_S=10          # a ps whose loop wrote the time less than this ago is under way
SLOW_S=30             # a ps call that takes longer than this is no reading for a proof
SAME_S=2              # two readings of when one process began differ by at most this
MISSED=3              # looks in a row without the dead-man: it is gone
LOCK_LONG_S=300       # the volume's lock held so long by one holder: the dead-man cannot look
FAIL_S=60             # for nfs7-serve.sh fail; then the watcher's own signal
END_TRIES=12          # looks, 10 s apart, in which an end is tried
KILL=/bin/kill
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
# ps: every ps of the watcher goes through here, as in nfs7-serve.sh (review vk5, A2, B1, B2 and
# C1 to C3).
# - The caller waits PS_S for the answer: 30 s, as the proof's SLOW_S, for on
#   a host that swaps ps takes seconds and that is where a daemon may hang.
#   After PS_SAY_S the one that waits says so (in watcher.log, once a minute at most).
# - The answer goes to a file and not to a pipe, and the caller's timeout
#   ends the small shell that waits, not ps: a ps that hangs in the kernel
#   takes no signal, timeout(1) would wait for it, and a pipe would stay
#   open with it. So the caller goes on in any case, with exit status 124
#   and no output: "no reading".
# - ps itself runs under its own `timeout -k`, which ends it after PS_S if
#   it takes a signal at all. Of one question (the same arguments for the
#   same watcher's directory) one ps at a time: the question's file is made with
#   the shell's noclobber, so of two askers at one moment one has it, and
#   each asker has the answer and the exit status in files of its own. The
#   other waits for the first one's end and then asks itself; a question
#   whose ps has not ended is "no reading" at once. So nothing piles up.
# - Whether an earlier ps is still there is read from a fifo that it holds
#   open, with its timeout and its shell: an open for reading comes back at
#   once while one of them lives and waits when none does. That needs no
#   ps and no signal, and a host that swaps cannot make it say "gone". A
#   loop that writes the time each second is the cheaper sign, looked at
#   first.
# - A ps that never ends keeps its question for as long as it is there:
#   nothing more is asked of it, so nothing is signalled and nothing is
#   started on it; that is the safe side, for no signal goes out without a
#   proof, and a second ps would hang as the first. It is said once a
#   minute, and a person has to look. A ps that was killed with its tool
#   (a status ended by a key, a reboot) holds no fifo and keeps nothing.
# - Where the files cannot be (ps_dir refuses the directory, or a full
#   disk, also one with a last block that the answer's file takes) ps runs under timeout alone, for PS_SAY_S: the last guard still
#   gets its reading, and a ps that hangs there holds its caller for 5 s,
#   if it takes a signal. A slow ps is no reading then: two faults at once.
# --foreground: FreeBSD's timeout waits for all descendants without it.
# The small shell: beside the ps the loop that writes the time, and the ps
# with the question's fifo open as 3. /bin/date and /bin/sleep by their
# paths: it is the life of a real process, not a time of the run.
# The loop ends 5 s after the last moment of `timeout -k`: a shell that is
# killed before it hands the answer over (the mv) would else leave a
# question that is under way for good. A ps that lives on holds the fifo.
# One line, for those who take the PS_ lines out of this file.
# shellcheck disable=SC2016 # the small shell expands them
PS_ONE='k=$1 f=$2 s=$3; shift 3; exec </dev/null >/dev/null 2>&1; (i=$((s + 7)); while [ "$i" -gt 0 ] && [ -e "$f" ] && [ ! -s "$f.rc" ]; do i=$((i - 1)); /bin/date +%s >"$k.beat"; /bin/sleep 1; done) & ([ ! -p "$k.life" ] || exec 3<>"$k.life"; timeout -k 2 "$s" ps "$@" >"$f" 2>/dev/null; echo $? >"$f.new"; mv "$f.new" "$f.rc") & wait $!'
ps() {
	if ! ps_dir; then
		timeout "$PS_SAY_S" ps "$@"
		return
	fi
	ps_k=$ps_d/$(printf '%s %s' "${W-}" "$*" | sed "s/,$$\$//" | cksum | tr ' ' '-')
	ps_t=$(now)
	ps_f=$(mktemp "$ps_d/hfs-ps.XXXXXX" 2>/dev/null) || ps_f=''
	if [ -z "$ps_f" ] || ! (echo >"$ps_f") 2>/dev/null; then
		[ -z "$ps_f" ] || rm -f "$ps_f"
		timeout "$PS_SAY_S" ps "$@"
		return
	fi
	ps_x=0
	ps_take || ps_x=$?
	if [ "$ps_x" = 1 ] && ps_free; then
		ps_x=0
		ps_take || ps_x=$?
	fi
	if [ "$ps_x" != 0 ]; then
		rm -f "$ps_f"
		if [ "$ps_x" = 2 ]; then
			# No line fits into the question's file (review vk5, D1): the way without a file.
			timeout "$PS_SAY_S" ps "$@"
			return
		fi
		ps_late "an earlier ps with the same question has not ended: no other is started" >/dev/null 2>&1 || true
		return 124
	fi
	timeout --foreground "$PS_SAY_S" /bin/sh -c "$PS_ONE" ps "$ps_k" "$ps_f" "$PS_S" "$@" </dev/null || true
	if [ ! -s "$ps_f.rc" ]; then
		ps_late "ps has given no answer for $PS_SAY_S s: waiting for it up to $PS_S s" >/dev/null 2>&1 || true
		# shellcheck disable=SC2016
		timeout --foreground "$((PS_S - PS_SAY_S))" /bin/sh -c 'while [ ! -s "$1" ]; do sleep 0.2; done' ps "$ps_f.rc" </dev/null || true
	fi
	# No answer: the question stays taken, for its ps is under way.
	[ -s "$ps_f.rc" ] || return 124
	ps_rc=$(cat "$ps_f.rc" 2>/dev/null) || ps_rc=1
	[ "$ps_rc" = 124 ] || [ "$ps_rc" = 137 ] || cat "$ps_f" 2>/dev/null || ps_rc=1
	case $ps_rc in
	# Its timeout had to end it: the question rests (ps_free), the files stay for that.
	124 | 137) ps_rc=124 ;;
	*) rm -f "$ps_f" "$ps_f.rc" "$ps_k.beat" "$ps_k.life" "$ps_k.at" ;;
	esac
	return "$ps_rc"
}
# ps_dir: the directory of the questions, in ps_d; 1 if it may not be used
# (review vk5, C1). As root, and where no TMPDIR is set, it lies below
# /var/run, where only root writes and which a boot empties; otherwise
# below TMPDIR or /tmp, under a name that all can know. So it is taken only
# if it is a directory and no link, one's own, and closed to all others,
# looked at before each use: in a directory with the sticky bit nobody else
# can put another in its place after that. It is not on the volume: a full
# volume must not blind its guard.
ps_dir() {
	ps_u=$(id -u 2>/dev/null) || ps_u=''
	case ${TMPDIR:+t}$ps_u in
	0) ps_d=/var/run/hfs-ps ;;
	*) ps_d=${TMPDIR:-/tmp}/hfs-ps-$ps_u ;;
	esac
	mkdir -m 0700 "$ps_d" 2>/dev/null || true
	# ls -ldn of the name itself: "d" is no link, then the mode, the owner's number third.
	# shellcheck disable=SC2012 # one name, and the mode is what is asked
	ps_l=$(ls -ldn "$ps_d" 2>/dev/null | { read -r pd_m _ pd_u _ && echo "$pd_m" | cut -c1-10 | tr '\n' ' ' && echo "$pd_u"; }) || ps_l=''
	if [ -n "$ps_u" ] && [ "$ps_l" = "drwx------ $ps_u" ]; then return 0; fi
	ps_late "$ps_d is not a directory of this user alone (a link, another owner or open to others): not used, each ps has $PS_SAY_S s" >/dev/null 2>&1 || true
	return 1
}
# ps_take: the question is this asker's: its file did not exist and names
# this asker's time and file now. noclobber makes that one step. 1: another
# asker has it. 2: nobody has it and it cannot be written (one free block:
# the file is made and takes no line; review vk5, D1). The question of a ps
# that is under way always has its line, so 2 never stands beside one.
ps_take() {
	[ -p "$ps_k.life" ] || mkfifo -m 0600 "$ps_k.life" 2>/dev/null || true
	if ! (set -C && echo "$ps_t $ps_f" >"$ps_k.at") 2>/dev/null; then
		[ -s "$ps_k.at" ] || return 2
		return 1
	fi
	(/bin/date +%s >"$ps_k.beat") 2>/dev/null || true
}
# ps_free: no ps of this question is under way; what an earlier asker left
# is removed. An asker that began less than PS_S + 2 ago may still take its
# answer and is waited for. After that: the question rests for PS_S after a
# ps that its timeout had to end; a ps whose loop wrote the time less than
# PS_GONE_S ago, or which holds the fifo, is under way. All else was left by
# a killed asker, a reboot or another clock. Two askers that find such a
# question at one moment can each take it once (mv is one step, the look
# before it is not): one ps too many, each with its own answer.
ps_free() {
	# shellcheck disable=SC2016
	timeout --foreground "$((PS_S + 2))" /bin/sh -c 'while a=$(cat "$1" 2>/dev/null) && [ "$a" = "$2" ] && d=$(($(date +%s) - ${a%% *})) && [ "$d" -ge 0 ] && [ "$d" -lt "$3" ]; do sleep 0.2; done' \
		ps "$ps_k.at" "$(grep '^[0-9][0-9]* ' "$ps_k.at" 2>/dev/null)" "$((PS_S + 2))" </dev/null || true
	[ -e "$ps_k.at" ] || return 0
	read -r pf_t pf_f <"$ps_k.at" 2>/dev/null || pf_t=''
	case $pf_t in '' | *[!0-9]*) pf_t=0 ;; esac
	case $pf_f in "$ps_d"/hfs-ps.*/*) pf_f='' ;; "$ps_d"/hfs-ps.*) ;; *) pf_f='' ;; esac
	pf_n=$(now)
	if [ -n "$pf_f" ] && [ -s "$pf_f.rc" ]; then
		if [ $((pf_n - pf_t)) -ge 0 ] && [ $((pf_n - pf_t)) -lt $((PS_S * 2)) ]; then
			case $(cat "$pf_f.rc" 2>/dev/null) in 124 | 137) return 1 ;; esac
		fi
	else
		pf_b=$(cat "$ps_k.beat" 2>/dev/null) || pf_b=''
		case $pf_b in '' | *[!0-9]*) pf_b=0 ;; esac
		pf_n=$(/bin/date +%s)
		if [ $((pf_n - pf_b)) -ge 0 ] && [ $((pf_n - pf_b)) -lt "$PS_GONE_S" ]; then return 1; fi
		! ps_held || return 1
	fi
	mv "$ps_k.at" "$ps_f.old" 2>/dev/null || return 0
	rm -f "$ps_f.old" ${pf_f:+"$pf_f" "$pf_f.rc" "$pf_f.new"}
}
# ps_held: a process of an earlier ps holds the question's fifo. The small
# shell says s, opens the fifo for reading and says y: the open waits while
# nobody holds it for writing. "s" alone: nobody. Nothing at all: the shell
# did not get that far in PS_SAY_S, which is no "gone".
ps_held() {
	[ -p "$ps_k.life" ] || return 1
	# shellcheck disable=SC2016
	ph=$(timeout --foreground "$PS_SAY_S" /bin/sh -c 'echo s; : <"$1"; echo y' ps "$ps_k.life" </dev/null 2>/dev/null) || true
	[ "$ph" != s ]
}
ps_late() {
	[ -d "${W-}" ] || return 0
	pl_t=$(now)
	pl_o=$(cat "$W/ps-late" 2>/dev/null) || pl_o=0
	case $pl_o in '' | *[!0-9]*) pl_o=0 ;; esac
	[ $((pl_t - pl_o)) -ge 60 ] || return 0
	(echo "$pl_t" >"$W/ps-late") 2>/dev/null || true
	note "$1; without an answer that is no reading, and the watcher asks again at the next look"
}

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
	# The daemon's binary and config as the jail names them, and so as ps shows them.
	JBIN=/var/tmp/hfs-nfs7-$RUN/bin/homelabfs
	JCONFIG=/var/tmp/hfs-nfs7-$RUN/$NAME/config.json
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
near() { [ $(($1 - $2)) -le "$SAME_S" ] && [ $(($2 - $1)) -le "$SAME_S" ]; }
# same_start SINCE LSTART: the process that proc has just read began when the
# one written down did: by the seconds since boot (which a step of the clock
# leaves where it moves lstart), or by ps's lstart to the second (on a system
# whose step leaves lstart and moves the other). SINCE must be a number.
# ps's age is of some moment in the P_SLOW seconds that ps took (review vk5, Z3).
same_start() { number "$1" && { { [ $(($1 - P_SINCE)) -le "$SAME_S" ] && [ $((P_SINCE - P_SLOW - $1)) -le "$SAME_S" ]; } || [ "$2" = "$P_LSTART" ]; }; }
# shows OUT PID: ps's answer OUT has a line of PID.
shows() { printf '%s\n' "$1" | awk -v p="$2" '$1 == p {f = 1} END {exit !f}'; }

# proc PID: P is `lives`, `gone` (no process, or only a zombie's remains) or
# `unknown`: ps must show this shell too, so a ps that failed is not read as
# "gone". P_SINCE: when it began, in seconds since boot; P_LSTART: as ps
# prints it. A step of the clock changes P_LSTART and not P_SINCE.
proc() {
	P=unknown P_SINCE='' P_LSTART='' P_SLOW=0
	pa=$(mono)
	out=$(ps -o pid= -o state= -o etimes= -o lstart= -p "$1,$$" 2>/dev/null) || true
	pm=$(mono)
	shows "$out" "$$" || return 0
	line=$(printf '%s\n' "$out" | awk -v p="$1" '$1 == p {print; exit}')
	# shellcheck disable=SC2086
	set -- $line
	if [ $# -lt 3 ]; then P=gone; return 0; fi
	case $2 in Z*) P=gone; return 0 ;; esac
	e=$3
	shift 3
	number "${e#-}" && [ -n "$pm" ] && [ -n "$pa" ] && [ "$pm" -ge "$pa" ] || return 0
	P=lives P_SINCE=$((pm - e)) P_LSTART=$* P_SLOW=$((pm - pa))
}

# --- one watcher at a time ---------------------------------------------------

# The lock is the directory $W/lock; lock/owner holds the watcher's PID and
# when it began (seconds since boot, and as ps prints it). owner_state: O is `lives`, `gone` (no
# owner, no such process, or that PID began at another time: another process
# got it later) or `unknown`. Only `gone` lets a start clear the lock: a
# second watcher never takes the lock of one that may live (review vk5, W1).
owner_state() {
	O=unknown OPID=''
	owner=$(cat "$W/lock/owner" 2>/dev/null) || { O=gone; return 0; }
	OPID=${owner%%|*}
	number "$OPID" || return 0
	proc "$OPID"
	case $P in
	gone) O=gone ;;
	lives)
		rest=${owner#*|}
		if ! number "${rest%%|*}"; then O=unknown; elif same_start "${rest%%|*}" "${rest#*|}"; then O=lives; else O=gone; fi
		;;
	esac
}
# clear_lock: remove the lock of a watcher that is gone. Only `start` does it,
# one at a time (lock.break). A lock without an owner is never removed here:
# a watcher may be between making it and signing it.
clear_lock() {
	[ -d "$W/lock" ] || return 0
	[ -f "$W/lock/owner" ] || refuse "$W/lock has no owner: a watcher is starting, or one died while it started; look, then remove the directory by hand"
	owner_state
	[ "$O" != lives ] || refuse "a watcher of $RUN runs (PID $OPID)"
	[ "$O" = gone ] || refuse "whether the watcher of $W/lock (PID $OPID) lives is not known: its lock stays; look, then remove the directory by hand"
	mkdir "$W/lock.break" 2>/dev/null || refuse "$W/lock.break exists: another start clears the lock, or one died doing it; look, then remove it by hand"
	owner_state
	if [ "$O" = gone ]; then
		rm -f "$W/lock/owner"
		rmdir "$W/lock"
	fi
	rmdir "$W/lock.break"
}
# take_lock: when this shell began is asked up to five times: one reading
# that fails ends nothing (review vk5, W3).
take_lock() {
	mkdir "$W/lock" 2>/dev/null || refuse "a watcher of $RUN holds $W/lock"
	i=0
	while proc $$ && [ "$P" != lives ] && [ "$i" -lt 4 ]; do
		sleep 1
		i=$((i + 1))
	done
	if [ "$P" != lives ] || ! put "$W/lock/owner" "$$|$P_SINCE|$P_LSTART"; then
		rmdir "$W/lock" 2>/dev/null || true
		refuse "$W/lock/owner cannot be written, or when this watcher began cannot be read"
	fi
}

# --- a look -------------------------------------------------------------------

# field KEY: the rest of the status line that begins with KEY.
field() { printf '%s\n' "$STATUS" | sed -n "s/^$1 //p" | head -n 1; }
# kib TEXT: bytes of a number of KiB, or null.
kib() { number "$1" && echo $(($1 * 1024)) || echo null; }

# look_daemon: ALIVE (yes, no or null), PID, LIFE, RSS and SERVING (true,
# false or null) from one answer of nfs7-serve.sh status.
look_daemon() {
	ALIVE=null PID='' LIFE='' RSS=null SERVING=null
	STATUS=$(timeout --foreground "$ASK_S" /bin/sh "$SERVE" status --run "$RUN" --name "$NAME" 2>/dev/null) || return 0
	case $(field ALIVE) in
	"yes PID "*)
		ALIVE=yes PID=$(field ALIVE | cut -d' ' -f3)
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
# `metrics` writes below the watcher's directory. --textfile is that
# directory as the jail names it from its own root: there /var/tmp/hfs-nfs7-RUN is a
# link, and the program refuses a --textfile with a link in it (D98). Why it
# failed goes into the log, once for each new reason.
METRICS_SAID=''
look_history() {
	HISTORY=null rc=0
	rm -f "$W/metrics"/*.prom 2>/dev/null || true
	why=$(timeout "$ASK_S" jexec "$JAIL" "$JBIN" metrics --config "$JCONFIG" --textfile /watcher/metrics 2>&1 >/dev/null) || rc=$?
	if [ "$rc" != 0 ]; then
		why="status $rc: $(printf '%s' "${why:-no word}" | tr '\n' ' ' | cut -c1-300)"
		[ "$why" = "$METRICS_SAID" ] || note "the history's use is not known: homelabfs metrics, $why"
		METRICS_SAID=$why
		return 0
	fi
	METRICS_SAID=''
	# The daemon wrote them: regular files only, and a megabyte of each at most.
	h=$(for f in "$W/metrics"/*.prom; do if [ -f "$f" ]; then head -c 1048576 "$f"; fi; done 2>/dev/null | sed -n 's/^homelabfs_history_use{[^}]*limit="operations"[^}]*} \([0-9]*\)$/\1/p') || return 0
	number "$h" && HISTORY=$h
	return 0
}

# look_host DUE: f3's own memory. The swap at every look (review vk5, W6: it
# can fill within a minute, and swapinfo costs nothing); the pages once a
# minute (DUE 1), and what could not be read again at the next look. SWAP
# and SWAP_TOTAL (bytes, all devices), SWAP_OUT (pages swapped out since the last reading; 0 at the
# first), FREE, INACTIVE and LAUNDRY (bytes); null what could not be read.
look_host() {
	look_swap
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

# identity: SAME is `yes` (the PID is the one seen first in this lifetime,
# begun at the same time since boot), `no`, `unknown` (ps or the time since
# boot gave no answer) or `unwritten`. A new lifetime (the driver started the
# daemon again) is seen new. BEGAN: when it began as ps said it at the first
# look, so that a step of the clock does not make a new daemon of it.
identity() {
	SAME=no BEGAN=''
	[ "$ALIVE" = yes ] && number "$PID" && [ -n "$LIFE" ] || return 0
	proc "$PID"
	case $P in gone) return 0 ;; unknown) SAME=unknown; return 0 ;; esac
	BEGAN=$P_LSTART seen=''
	if [ -f "$W/daemon.seen" ]; then
		seen=$(cat "$W/daemon.seen" 2>/dev/null) || seen=''
		[ -n "$seen" ] || { SAME=unknown; return 0; }
	fi
	case $seen in
	"$LIFE|"*)
		rest=${seen#*|}
		spid=${rest%%|*} rest=${rest#*|}
		if [ "$spid" = "$PID" ] && same_start "${rest%%|*}" "${rest#*|}"; then SAME=yes BEGAN=${rest#*|}; fi
		;;
	*)
		# Written down only from a reading with the time since boot before
		# and after ps at most 1 s apart (review vk5, Z3): else the start is
		# late, and no proof before the watcher's own signal would pass.
		if [ "$P_SLOW" -gt 1 ]; then
			SAME=unknown
		elif put "$W/daemon.seen" "$LIFE|$PID|$P_SINCE|$P_LSTART"; then SAME=yes; else SAME=unwritten; fi
		;;
	esac
}

# look_deadman: DEADMAN is `yes`, `no` (not there in MISSED looks in a row) or
# null (ps gave no answer, or it was not there in fewer looks). Without it
# nobody ends the canary when the watcher dies (review vk5, W7). It is only
# read: the PID of $VOL/deadman.pid and its command line.
look_deadman() {
	DEADMAN=null DM=$(cat "$VOL/deadman.pid" 2>/dev/null) || DM=''
	if number "$DM"; then
		# -ww: with a terminal, ps cuts the command at its width (review vk5, X10).
		out=$(ps -ww -o pid= -o state= -o command= -p "$DM,$$" 2>/dev/null) || true
		shows "$out" "$$" || return 0
		if printf '%s\n' "$out" | awk -v p="$DM" '$1 == p && $2 !~ /^Z/' | grep -qF -- "nfs7-serve.sh deadman --run $RUN --name $NAME"; then
			DEADMAN=yes DM_MISSED=0
			return 0
		fi
	fi
	DM_MISSED=$((DM_MISSED + 1))
	[ "$DM_MISSED" -lt "$MISSED" ] || DEADMAN=no
}

# look_lock M: BLIND, the seconds for which one holder other than the dead-man
# has held the volume's lock: the dead-man skips every look meanwhile.
look_lock() {
	BLIND=0
	if [ ! -d "$VOL/lock" ]; then LOCK_HOLDER=''; return 0; fi
	holder=$(cat "$VOL/lock/pid" 2>/dev/null) || holder=''
	# One hold is one holder and one time of taking it (lock/since). The
	# dead-man's own lock counts too (review vk5, X3): it takes one for every
	# look, a new one each time; one that stays is a dead-man that hangs.
	holder="${holder:-none} since $(cat "$VOL/lock/since" 2>/dev/null || echo '?')"
	if [ "$holder" != "$LOCK_HOLDER" ] || [ -z "$LOCK_SINCE" ]; then LOCK_HOLDER=$holder LOCK_SINCE=$1; return 0; fi
	[ -z "$1" ] || BLIND=$(($1 - LOCK_SINCE))
}

# broken: the limit that a read value breaks, or nothing.
broken() {
	if [ "$RSS" != null ] && [ "$RSS" -ge "$RSS_MAX" ]; then echo "memory $RSS bytes, the limit is $RSS_MAX"; fi
	if [ "$USED" != null ] && [ "$USED" -gt "$DATASET_MAX" ]; then echo "dataset $USED bytes, the limit is $DATASET_MAX"; fi
	if [ "$HISTORY" != null ] && [ "$HISTORY" -ge "$END_AT" ]; then echo "history $HISTORY operations, 90% of $OPERATIONS"; fi
	# The host's own limits come last: what HomelabFS broke is said first.
	if swap_at "$SWAP_END"; then echo "host: swap $SWAP of $SWAP_TOTAL bytes in use, $SWAP_END% or more"; fi
	if [ "$STEADY" -ge "$STEADY_MINUTES" ]; then echo "host: pages went out to swap in each of the last $STEADY minutes with under $LOW_FREE bytes free"; fi
	# And the guard's own: without the dead-man nothing ends a canary whose watcher dies.
	if [ "$DEADMAN" = no ]; then echo "the dead-man of the volume is gone (not seen in $MISSED looks): nobody would end the canary if the watcher died"; fi
	if [ "$BLIND" -ge "$LOCK_LONG_S" ]; then echo "the volume's lock is held for $BLIND s (PID ${LOCK_HOLDER% since *}): the dead-man cannot look"; fi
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
	case $SAME in
	no) echo "PID $PID is not the daemon that was seen first in $LIFE"; return 0 ;;
	unknown) echo "whether PID $PID is the daemon seen first in $LIFE is not known: ps or the time since boot gave no answer"; return 0 ;;
	unwritten) echo "watcher/daemon.seen cannot be written"; return 0 ;;
	esac
	[ "$DEADMAN" = yes ] || echo "the dead-man of the volume was not seen"
}

# --- the end ------------------------------------------------------------------

# end_volume WHY: once. The volume is failed by the reviewed tool, which
# checks the PID and its command line itself and holds the volume's lock; this
# one first proves that the PID is the process seen first. A watcher that ends
# always says why and acts (review vk5, W1, W8): it tries at END_TRIES looks
# until the signal is sent, the dead-man has acted or no daemon is alive; if
# the tool cannot (the volume's lock is held), it sends the signal itself.
# 1: nothing of that; watcher/not-ended says so.
end_volume() {
	note "END $1"
	put "$W/ended" "$(stamp) $1" || note "watcher/ended could not be written"
	tries=1
	until end_try; do
		[ "$tries" -lt "$END_TRIES" ] || {
			note "NOT ENDED after $tries looks: $1"
			put "$W/not-ended" "$(stamp) the volume could not be ended ($SAID): $1" || true
			return 1
		}
		tries=$((tries + 1))
		sleep "$TICK_S"
	done
}

# end_try: one try; 0 when nothing is left to do. SAID: why not.
end_try() {
	# A new look right before the signal; with no answer, what the last one saw.
	was="$ALIVE|$PID|$LIFE"
	look_daemon
	read_now=$ALIVE
	[ "$ALIVE" != null ] || { ALIVE=${was%%|*} LIFE=${was##*|} PID=${was#*|}; PID=${PID%|*}; }
	identity
	life=$(cat "$VOL/current" 2>/dev/null) || life=''
	if [ -f "$VOL/life-$life/deadman.fired" ]; then
		note "the dead-man has failed the volume already: no signal"
	elif [ "$ALIVE" = no ]; then
		note "no daemon of the run is alive: nothing to end"
	elif [ "$read_now" = yes ] && case $(field LIFETIME) in *" MODE refuse-all") ;; *) false ;; esac then
		# Most often the dead-man was first. Neither the tool nor own_signal ever
		# signals such a server, so twelve looks would end in "not ended", later
		# than stop waits. Only if this very look read both: never the mode of a
		# cut-off answer with what the last look saw alive.
		note "$LIFE is a refuse-all server in the daemon's place: no daemon to end, no signal"
	elif [ "$SAME" != yes ]; then
		said="no signal: PID ${PID:-?} is not proven to be the process seen first in ${LIFE:-this lifetime} ($SAME)"
		[ "$said" = "${SAID-}" ] || note "$said"
		SAID=$said
		return 1
	elif timeout --foreground "$FAIL_S" /bin/sh "$SERVE" fail --run "$RUN" --name "$NAME" --apply >>"$W/watcher.log" 2>&1; then
		note "nfs7-serve.sh fail: sent"
	else
		SAID="nfs7-serve.sh fail was refused or failed, and the watcher's own signal was not sent"
		note "nfs7-serve.sh fail was refused, failed or took over $FAIL_S s: the watcher's own signal"
		own_signal
	fi
}

# own_signal: the second way (review vk5, W8), when the tool cannot take the
# volume's lock. SIGUSR1 to the one PID that was just proven to be the daemon
# seen first, of a run lifetime whose ready line has fail_for_good (without
# that, SIGUSR1 would end the process). Nothing else of the host is touched.
# proved PID SINCE: 0 only if one ps call, right now, shows PID begun at SINCE
# (seconds since boot, which a step of the clock does not change), of this
# tool's user, in the run's jail, with the daemon's command line of this run
# (binary and config). f3 runs a production VM: any reading that fails, and
# anything that differs, means no signal (review vk5, X1; the operator's requirement of 2026-12-25).
# The same proof as nfs7-serve.sh's before each of its signals.
proved() {
	case $1 in '' | *[!0-9]* | 0 | 1 | ??????????*) return 1 ;; esac
	number "$2" && [ "$1" != "$$" ] || return 1
	pv_jid=$(jls -j "$JAIL" jid 2>/dev/null) || return 1
	pv_uid=$(id -u 2>/dev/null) || return 1
	number "$pv_jid" && number "$pv_uid" && [ "$pv_jid" -gt 0 ] || return 1
	[ "$(jls -j "$JAIL" path 2>/dev/null)" = "$RUNDIR" ] || return 1
	pv_m=$(mono)
	[ -n "$pv_m" ] || return 1
	pv_out=$(ps -ww -o pid= -o ppid= -o etimes= -o jid= -o uid= -o command= -p "$1,$$" 2>/dev/null) || true
	# The time since boot before and after ps (review vk5, Y5): on a host
	# that swaps ps takes seconds, and the age it shows is of some moment
	# between the two. Over SLOW_S between them is no reading.
	pv_n=$(mono)
	[ -n "$pv_n" ] && [ "$pv_n" -ge "$pv_m" ] && [ $((pv_n - pv_m)) -le "${SLOW_S:-30}" ] || return 1
	printf '%s\n' "$pv_out" | awk -v me="$$" -v p="$1" -v s="$2" -v m="$pv_m" -v n="$pv_n" -v j="$pv_jid" -v u="$pv_uid" \
		-v b="$JBIN" -v c="$JCONFIG" -v tol="$SAME_S" '
		$1 == me { self++ }
		$1 == p {
			np++; pe = $3; pj = $4; pu = $5
			for (i = 6; i + 3 <= NF; i++)
				if (substr($i, length($i) - length(b) + 1) == b && $(i + 1) == "nfs-serve" && $(i + 2) == "--config" && $(i + 3) == c) pc = 1
		}
		END {
			if (self != 1 || np != 1 || pe !~ /^[0-9]+$/ || pu != u || pj != j || !pc) exit 1
			exit !(n - pe >= s - tol && m - pe <= s + tol)
		}'
}
own_signal() {
	case $(field LIFETIME) in *" MODE run") ;; *) note "no signal: the lifetime is no run lifetime, or status gave no answer"; return 1 ;; esac
	case $(field READY) in *'"fail_for_good":true'*) ;; *) note "no signal: the lifetime's ready line has no fail_for_good"; return 1 ;; esac
	seen=$(cat "$W/daemon.seen" 2>/dev/null) || seen=''
	case $seen in "$LIFE|$PID|"*) since=${seen#"$LIFE|$PID|"} ;; *) note "no signal: PID $PID of $LIFE is not the one written down first"; return 1 ;; esac
	proved "$PID" "${since%%|*}" ||
		{ note "no signal: PID $PID is not proved to be this run's daemon at this moment (start since boot, jail, user, command line)"; return 1; }
	"$KILL" -USR1 "$PID" 2>>"$W/watcher.log" || { note "SIGUSR1 to PID $PID failed"; return 1; }
	note "SIGUSR1 to PID $PID ($LIFE, begun $BEGAN) by the watcher itself"
}

# minute GOOD: one line of minutes.jsonl; 1 if the disk did not take it. The
# daemon's PID and start time (as ps prints it) are in every line: the reader
# sees each new daemon, planned or not (review uk5, E14).
minute() {
	pid=null began=null
	if number "$PID"; then pid=$PID; fi
	case $BEGAN in '' | *[!A-Za-z0-9\ :]*) ;; *) began="\"$BEGAN\"" ;; esac
	# The second at which f3 began, by its clock now: FreeBSD moves it with every
	# step of the clock, so the evaluator sees a step also between two lines (D99).
	bt=$(sysctl -n kern.boottime 2>/dev/null | sed -n 's/^{ sec = \([0-9]*\),.*/\1/p') || bt=''
	number "$bt" || bt=null
	printf '{"at":"%s","boot_at":%s,"daemon_pid":%s,"daemon_started":%s,"dataset_used_bytes":%s,"free_bytes":%s,"guard":%s,"heartbeat":%s,"history_operations":%s,"inactive_bytes":%s,"laundry_bytes":%s,"rss_bytes":%s,"serving":%s,"swap_bytes":%s,"swap_out_pages":%s,"swap_total_bytes":%s}\n' \
		"$(stamp)" "$bt" "$pid" "$began" "$USED" "$FREE" "$GUARD" "$1" "$HISTORY" "$INACTIVE" "$LAUNDRY" "$RSS" "$SERVING" "$SWAP" "$SWAP_OUT" "$SWAP_TOTAL" >>"$MINUTES" 2>/dev/null
}

# over T M JUMP: why the time is over, or nothing. The wall clock and the time
# since boot both count, whichever says so first: a clock set back gives no
# more time. A clock set back also ends the run by itself: the heartbeat on
# the disk is then a time to come, and the dead-man would wait that much
# longer for a watcher that dies.
over() {
	if [ "$1" -ge "$END" ]; then echo "the end time $END is over"; return 0; fi
	if [ -z "$2" ]; then return 0; fi
	if [ -n "$M_END" ] && [ "$2" -ge "$M_END" ]; then echo "the run's time is over by the time since boot"; return 0; fi
	if [ "$3" -le "-$JUMP_S" ]; then echo "the clock was set back by ${3#-} s: the dead-man would wait that much longer"; return 0; fi
	# Late: this watcher gave none for the dead-man's time, and nobody else did
	# either (the driver's start gives one in F1; review vk5, W5): the file that
	# the dead-man reads is that old too, or cannot be read.
	if [ -n "$M_BEAT" ] && [ $(($2 - M_BEAT)) -ge "$LATE_S" ]; then
		# One of a time to come (the clock went back since) is not fresh: the
		# dead-man would wait that much longer (review vk5, X2).
		hb=$(cat "$VOL/heartbeat" 2>/dev/null) || hb=''
		if ! number "$hb" || [ $(($1 - hb)) -ge "$LATE_S" ] || [ $((hb - $1)) -gt "$JUMP_S" ]; then echo "no heartbeat for $(($2 - M_BEAT)) s: the dead-man's $LATE_S s have passed"; fi
	fi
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
	# The watcher's own readings, which have no value in the line: the time
	# since boot, the process behind the PID, the dead-man. One that gave no
	# answer is "not read" there too (null), not a missing heartbeat of a
	# healthy run (review vk5, X5).
	GUARD=true
	if [ -z "$2" ] || [ "$SAME" = unknown ] || [ "$DEADMAN" = null ]; then GUARD=null; fi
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
# that was held (SIGSTOP, a slow disk) past the dead-man's time gives none,
# and none without the time since boot (not known; nothing ends by it).
beat() {
	m=$(mono)
	[ -n "$m" ] || { note "no heartbeat: the time since boot cannot be read"; return 0; }
	t=$(now)
	why=$(over "$t" "$m" 0)
	if [ -n "$why" ]; then
		end_volume "$why" || CODE=1
		return 1
	fi
	[ $((t - T_ANSWER)) -le "$ASK_S" ] || { note "no heartbeat: the daemon's answer is $((t - T_ANSWER)) s old"; return 0; }
	if serve heartbeat --apply >/dev/null 2>&1; then M_BEAT=$m; fi
}

# since_boot M: what counts from the first time since boot that could be read
# (review vk5, W3: a reading that fails is not 0). The run's end in time
# since boot is fixed once for the run, in watcher/end.since-boot (W2): a
# watcher that starts after the clock was set back gets no more time by it.
since_boot() {
	[ -n "$1" ] || return 0
	[ -n "$M_BEAT" ] || M_BEAT=$1
	[ -n "$M_MINUTE" ] || M_MINUTE=$(($1 + MINUTE_S))
	[ -z "$M_END" ] || return 0
	M_END=$(cat "$W/end.since-boot" 2>/dev/null) || M_END=''
	if ! number "$M_END"; then
		M_END=$(($1 + END - t))
		put "$W/end.since-boot" "$M_END" || note "watcher/end.since-boot could not be written"
	fi
}

# tick: one look. It returns 1 when the watcher is done.
tick() {
	t=$(now) m=$(mono) jump=0
	if [ -n "$m" ] && [ -n "$M_LAST" ] && [ -n "$T_M" ]; then
		jump=$(((t - T_M) - (m - M_LAST)))
		[ "${jump#-}" -lt "$JUMP_S" ] || note "the clock jumped by $jump s"
	fi
	due=0
	[ -z "$m" ] || M_LAST=$m T_M=$t
	since_boot "$m"
	if [ -z "$m" ] || [ "$m" -ge "$M_MINUTE" ] || [ -z "$GOOD_LAST" ]; then due=1; fi
	look_history
	look_dataset
	look_host "$due"
	look_deadman
	look_lock "$m"
	# The daemon last (review vk5, W4): the heartbeat rests on its answer, so
	# no other question's 30 s lie between the two.
	look_daemon
	T_ANSWER=$(now)
	identity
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
		end_volume "$why" || CODE=1
		return 1
	fi
	[ "$good" != true ] || beat || return 1
	[ ! -f "$W/stop" ] || { note "stopped by $W/stop"; return 1; }
}

# last_minute prints the last line of the minutes, and fails without them. Only a regular file is
# read: of a device behind that name (/dev/full gives zeros without an end) tail would keep
# everything in memory until the host has none left (62 GB in 25 s, a test on 2026-12-25).
last_minute() { [ -f "$MINUTES" ] && tail -n 1 "$MINUTES" 2>/dev/null; }

run() {
	[ "$APPLY" = 1 ] || refuse "run is the watcher itself, under daemon(8) with --apply"
	END=$(cat "$W/end" 2>/dev/null) || END=''
	number "$END" || refuse "$W/end is missing: start sets it"
	DATASET=$(cat "$W/dataset" 2>/dev/null) && [ -n "$DATASET" ] || refuse "$W/dataset is missing: start sets it"
	[ ! -f "$W/ended" ] || refuse "the volume of $RUN was ended ($(cat "$W/ended")): no second try"
	! last_minute | grep -q '^{"end":' || refuse "$MINUTES has its end line (finish): no watcher after it"
	take_lock
	trap 'rm -f "$W/lock/owner"; rmdir "$W/lock" 2>/dev/null; exit 0' TERM INT
	m=$(mono) t=$(now)
	[ -n "$m" ] || note "the time since boot cannot be read: no heartbeat"
	OUT_LAST='' STEADY=0 SWAP=null SWAP_TOTAL=null FREE=null DM_MISSED=0 LOCK_HOLDER='' LOCK_SINCE='' CODE=0
	T_M=$t M_LAST=$m M_BEAT='' GUARD=true GAP_SAID='' GOOD_LAST='' M_MINUTE='' M_END=''
	since_boot "$m"
	note "watcher $$ started: end $END, dataset $DATASET"
	while tick; do sleep "$TICK_S"; done
	rm -f "$W/lock/owner"
	rmdir "$W/lock" 2>/dev/null || true
	return "$CODE"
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
	! last_minute | grep -q '^{"end":' || refuse "$MINUTES has its end line (finish): no watcher after it"
	number "$END" || usage
	[ "$END" -gt "$(now)" ] || refuse "the end time $END is over"
	[ -f "$W/end" ] || [ $((END - $(now))) -le "$LONGEST_S" ] || refuse "the end time is more than $LONGEST_S s away"
	say "+ watcher of $RUN until $END ($(date -u -r "$END" +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || echo "epoch $END")), dataset $DATASET: daemon(8) /bin/sh $SELF run"
	[ "$APPLY" = 1 ] || return 0
	look_swap
	! swap_at "$SWAP_END" || refuse "host: swap $SWAP of $SWAP_TOTAL bytes in use, $SWAP_END% or more: no canary begins on this host now"
	DM_MISSED=0
	look_deadman
	# Neither yes nor missed: ps gave no answer, as for up to a minute after a watcher
	# that was killed while it waited for one. That says nothing of the dead-man.
	[ "$DEADMAN" = yes ] || [ "$DM_MISSED" != 0 ] || refuse "no dead-man of $VOL is seen, for ps gave no answer: start again in a minute"
	[ "$DEADMAN" = yes ] || refuse "no dead-man of $VOL is seen (nfs7-serve.sh start starts it): nobody would read the watcher's heartbeat"
	# shellcheck disable=SC2174 # the run's directory is there already: only these two are made
	mkdir -p -m 0700 "$W" "$W/metrics"
	clear_lock
	rm -f "$W/stop"
	if ! put "$W/end" "$END" || ! put "$W/dataset" "$DATASET"; then refuse "$W cannot be written"; fi
	daemon -f -p "$W/daemon.pid" -o "$W/watcher.out" /bin/sh "$SELF" run --run "$RUN" --name "$NAME" --apply
	i=0
	while owner_state && [ "$O" != lives ] && [ "$i" -lt 50 ]; do
		sleep 0.1
		i=$((i + 1))
	done
	[ "$O" = lives ] || { say "FAIL the watcher did not start (see $W/watcher.out)" >&2; exit 1; }
	say "PASS watcher $OPID of $RUN runs"
}

stop() {
	say "+ $W/stop: the watcher ends at its next look and gives no heartbeat any more"
	[ "$APPLY" = 1 ] || return 0
	[ -d "$W" ] || refuse "no watcher directory $W"
	: >"$W/stop"
	i=0
	while owner_state && [ "$O" != gone ]; do
		[ "$i" -lt $((TICK_S + 3 * ASK_S + 10)) ] || { say "FAIL the watcher still runs, or whether it does is not known ($O)" >&2; exit 1; }
		sleep 1
		i=$((i + 1))
	done
	say "PASS no watcher of $RUN runs"
}

finish() {
	[ -f "$MINUTES" ] || refuse "no $MINUTES"
	owner_state
	[ "$O" != lives ] || refuse "a watcher of $RUN runs: stop it first"
	[ "$O" = gone ] || refuse "whether the watcher of $W/lock lives is not known: look first"
	[ ! -d "$W/lock" ] || refuse "$W/lock is there: a watcher died; its last line may be cut"
	! tail -n 1 "$MINUTES" | grep -q '^{"end":' || refuse "$MINUTES has its end line"
	[ -z "$(tail -c 1 "$MINUTES")" ] || refuse "$MINUTES ends in a cut line: it stays as it is, and the evaluator says so"
	lines=$(wc -l <"$MINUTES" | tr -d ' ')
	say "+ end line: $lines minutes"
	[ "$APPLY" = 1 ] || return 0
	printf '{"end":"%s","minutes":%s,"run":"%s"}\n' "$(stamp)" "$lines" "$RUN" >>"$MINUTES"
}

# guard: who would end the volume now, for a person (review vk5, X4): the
# dead-man, the volume's lock, the heartbeat's age, and in one line whether
# anybody guards. It reads only. A watcher that died and a lock that is held
# is the case that nothing ends: GUARD nobody.
guard() {
	DM_MISSED=0
	look_deadman
	holder=''
	if [ -d "$VOL/lock" ]; then holder=$(cat "$VOL/lock/pid" 2>/dev/null) || holder=''; holder=${holder:-none}; fi
	hb=$(cat "$VOL/heartbeat" 2>/dev/null) || hb=''
	# Not read and not there apart (review 5 of tk5, F6): look_deadman counts a
	# look in which it is not there, and none in which ps gave no answer.
	say "DEADMAN $(if [ "$DEADMAN" = yes ]; then echo "runs PID $DM"; elif [ "$DM_MISSED" = 0 ]; then echo "not read (ps gave no answer; deadman.pid: ${DM:-none})"; else echo "not seen (deadman.pid: ${DM:-none})"; fi)"
	say "LOCK $(if [ -z "$holder" ]; then echo free; else echo "the volume's lock is held by PID $holder"; fi)"
	say "HEARTBEAT $(if number "$hb"; then echo "$(($(now) - hb)) s old; the dead-man's time is $LATE_S s"; else echo "not readable"; fi)"
	fired=''
	for f in "$VOL"/life-*/deadman.fired; do
		if [ -e "$f" ]; then fired=$f; fi
	done
	if [ -f "$W/not-ended" ]; then
		# First (review vk5, Y6): `ended` is written before the first try.
		say "GUARD nobody: the watcher could not end the volume (watcher/not-ended): end the canary by hand"
	elif [ -f "$W/ended" ]; then
		say "GUARD none needed: the watcher ended the volume"
	elif [ "$O" = unknown ] || { [ "$DEADMAN" != yes ] && [ "$DM_MISSED" = 0 ]; }; then
		say "GUARD not known: ps gave no answer about the watcher or the dead-man: look again"
	elif [ "$O" != lives ] && [ "$DEADMAN" = yes ] && [ -z "$fired" ] && number "$hb" && [ $(($(now) - hb)) -ge $((LATE_S * 2)) ]; then
		say "GUARD nobody: the watcher does not run, and the dead-man has let a heartbeat of $(($(now) - hb)) s pass without firing: end the canary by hand"
	elif [ "$O" = lives ]; then
		say "GUARD the watcher$([ "$DEADMAN" = yes ] || echo "; NO dead-man behind it")"
	elif [ "$DEADMAN" != yes ]; then
		say "GUARD nobody: the watcher does not run and no dead-man is seen: end the canary by hand"
	elif [ -n "$holder" ] && [ "$holder" != "$DM" ]; then
		say "GUARD nobody if this stays: the watcher does not run, and while the volume's lock is held by PID $holder the dead-man cannot look"
	else
		say "GUARD the dead-man only: the watcher does not run"
	fi
}
status() {
	owner_state
	say "WATCHER $(if [ "$O" = lives ]; then echo "runs PID $OPID"; elif [ "$O" = unknown ]; then echo "not known (its lock is there)"; elif [ -d "$W/lock" ]; then echo "died (its lock is left)"; else echo no; fi)"
	say "END $(cat "$W/end" 2>/dev/null || echo -) NOW $(now)"
	say "STATE $(cat "$W/state" 2>/dev/null || echo -)"
	say "ENDED $(cat "$W/ended" 2>/dev/null || echo no)"
	say "NOTENDED $(cat "$W/not-ended" 2>/dev/null || echo no)"
	say "READONLY $(cat "$W/read-only" 2>/dev/null || echo no)"
	say "SWAPWARNING $(cat "$W/swap-warning" 2>/dev/null || echo no)"
	guard
	say "LAST $(last_minute || echo -)"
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
