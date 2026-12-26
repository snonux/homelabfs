#!/bin/sh
# nfs7-serve.sh (task a55 phase 2): the run's homelabfs nfs-serve on f3.
# docs/lab/NFS7-window-plan.md sections 4, 5 and 5a, steps W4 and W6-W9.
#
# Runs on f3 as root, on stdin (never named on a command line there):
#     ssh -o BatchMode=yes f3 "doas -n /bin/sh -s -- ACTION --run RUN --name N ..." \
#         < tools/lab/nfs7-serve.sh
# A copy staged by the driver as /var/tmp/hfs-nfs7-RUN/bin/nfs7-serve.sh runs
# the dead-man under daemon(8); the staged homelabfs is next to it.
#
# homelabfs itself always runs in the VNET jail hfsnfs7 (nfs7-jail.sh, fill
# r8: f3's pf drops everything for an address of f3), whose root is
# /var/tmp/hfs-nfs7-RUN. A link in that root makes the same path name the same
# file inside, so the daemon's command line is what it was; the directories in
# the config are named from the jail's root (/N/control), because homelabfs
# takes no link in them. jexec(8) keeps the PID, and f3 sees and signals a
# jail's processes: every PID check here is as before. The port is read in the
# jail (netstat -j): f3's own sockstat does not show it. Without the jail no
# lifetime starts; a running dead-man says so once and keeps looking, so the
# next `nfs7-jail.sh apply` lets it start refuse-all.
#
# Actions (a dry run unless --apply: every changing command is printed with
# its inputs, only read-only checks run):
#   volume-init --bin-sha S   W4: /var/tmp/hfs-nfs7-RUN/N (0700), node-init,
#                             config (0600, 172.31.254.1:32049 for client
#                             172.31.254.2, 64 MiB; for a canary also
#                             "metrics":true), volume-init
#   start [--refuse-all]      a new lifetime under daemon(8); waits for the
#                             ready line and checks it declares
#                             fail_for_good (and refuse_all for --refuse-all,
#                             which runs under daemon -r); starts the dead-man
#   fail                      SIGUSR1 to this run's daemon (PID and command
#                             line checked); refused unless the lifetime's
#                             ready line declared "fail_for_good":true
#   hold                      SIGUSR2, the drill hold; refused unless the
#                             ready line declared "drill_hold":true
#   hung                      the daemon did not answer within the grace
#                             after fail: SIGQUIT (goroutine dump into
#                             server.err), then start --refuse-all on the
#                             same address. With no daemon at all: refuse-all
#                             at once. No SIGKILL: if SIGQUIT does not end
#                             it, the mount stays pinned (exit 3) and R2's
#                             separate review decides
#   stop --pin clear|held     SIGTERM, clean exit awaited (no SIGKILL). With
#                             the pin held (or the f3 marker present) stop is
#                             refused unless a server takes the port in the
#                             same step: --then-refuse-all, --restart (W7: a
#                             new lifetime, refuse-all if it fails) or --g8
#                             (W6.5: the dead-man starts refuse-all after 30
#                             s unless `release` comes first; refused unless
#                             the dead-man runs)
#   release                   the normal umount worked and pin-check is
#                             clear: the dead-man ends
#   heartbeat                 the driver's liveness, every <= 30 s
#   deadman                   internal, under daemon(8): heartbeat older
#                             than 120 s runs the fail path itself (SIGUSR1;
#                             no nfs-status answer within the grace: hung),
#                             and refuse-all when no daemon is left. Each
#                             tick, and each start, stop, fail, hold, hung
#                             and release with --apply, and cleanup's
#                             removal, holds the volume lock $VOL/lock (task
#                             n65; see "the volume lock"). A lock held over
#                             LOCK_S keeps it from looking: one WATCHDOG line
#   status                    lifetime, PID, ready line, NFSSTATUS (JSON),
#                             RSS (KiB) of a live daemon and SWAP (KiB in
#                             use on f3), "-" when unreadable (phase C)
#   mark --passed|--failed    the driver's verdict for the volume
#   cleanup --pin clear       removes a passed volume only (never a failed
#                             one, never while pinned)
#   pin --set|--clear         the f3 marker /var/tmp/hfs-nfs7-PINNED
#
# Journal /var/tmp/hfs-nfs7-RUN/serve.journal ("intent", then "result");
# signals are also WATCHDOG lines in /var/tmp/hfs-nfs7-RUN/watchdog.log.
# Exit status: 0 done, 1 failed (STOP), 2 refused or usage, 3 pinned.
#
# A canary (task rk5, docs/design/Canary-plan.md) is a run named
# canary-YYYYMMDD-rN. Its paths are made from the run name as a window's
# (/var/tmp/hfs-nfs7-canary-YYYYMMDD-rN), and the configuration that
# volume-init writes for it has one more key, "metrics":true: the canary's
# watcher reads `homelabfs metrics` and `health`. For a run named nfs7-* the
# configuration and everything else are as before.
set -eu

ROOT=
BASE=$ROOT/var/tmp
MARKER=$ROOT/var/tmp/hfs-nfs7-PINNED
LISTEN=172.31.254.1:32049
CLIENT=172.31.254.2
LOGICAL=67108864
PORT=32049
JAIL=hfsnfs7
DEADMAN_S=120
G8_S=30
GRACE_S=10
READY_S=15
STOP_S=15
POLL_S=5
END_S=20
EXIT_S=5
# The longest holds of the volume lock (batch review 6, N5): stop --restart
# whose new lifetime fails (the SIGTERM wait, the exit status, a failed launch
# and refuse-all; about 50 s on f3), and a tick's fail path (SIGUSR1, the
# grace, SIGQUIT, the grace and refuse-all). The limit is the longer plus
# 10 s (lock_s), derived when the lock is taken, from the values then: a
# caller that sets READY_S later (guestgate-f3.sh: 100 s) gets its own.
# The holder writes it into $VOL/lock/limit, and both uses read it there
# (bc5 review round 2, N5): an action that waits for the lock, and the
# dead-man's "lock held" line; without one, their own. LOCK_S, if set, is
# the limit itself (the tests set it short).
LOCK_S=
lock_s() {
	[ -z "$LOCK_S" ] || { echo "$LOCK_S"; return 0; }
	lock_h=$((STOP_S + EXIT_S + 2 * READY_S)) lock_t=$((2 * GRACE_S + READY_S))
	echo $(((lock_h > lock_t ? lock_h : lock_t) + 10))
}
# held_s: the limit of the lock as it is held now.
held_s() {
	held_limit=$(cat "$VOL/lock/limit" 2>/dev/null) || held_limit=''
	case $held_limit in '' | *[!0-9]*) lock_s ;; *) echo "$held_limit" ;; esac
}

APPLY=0 RUN='' NAME='' BIN_SHA='' PIN='' MODE=run AFTER='' VERDICT='' PINOP=''

# usage: a window's line as it always was; the canary's form only for a name
# that begins like one.
usage() {
	case $RUN in canary*) form=canary-YYYYMMDD-rN ;; *) form=nfs7-YYYYMMDD-rN ;; esac
	echo "Usage: nfs7-serve.sh ACTION --run $form --name NAME [--apply] [--bin-sha S] [--refuse-all] [--pin clear|held] [--then-refuse-all|--restart|--g8] [--passed|--failed] [--set|--clear]" >&2
	exit 2
}
# A line that cannot be written (the caller's ssh is gone) does not end the
# tool: start must still come to its dead-man (review 5 of tk5, F4).
say() { printf '%s\n' "$*" 2>/dev/null || true; }
refuse() {
	printf 'REFUSED %s\n' "$*" >&2
	exit 2
}
fail() {
	printf 'FAIL %s\n' "$*" >&2
	exit 1
}
now() { date +%s; }
# mono: seconds since boot, which no step of the clock changes (FreeBSD moves
# kern.boottime with the clock). Empty when it cannot be read.
mono() {
	boot=$(sysctl -n kern.boottime 2>/dev/null | sed -n 's/^{ sec = \([0-9]*\),.*/\1/p') || boot=''
	case $boot in '' | *[!0-9]*) echo '' ;; *) echo $(($(now) - boot)) ;; esac
}
# beat: the heartbeat, whole or not at all (task vk5). Written in place it is
# empty between the shell's truncation and date's write; a dead-man's tick
# that read it then took it for 0 and failed a healthy volume. Each writer
# has a temporary file of its own (review vk5, W9): the driver and the
# canary's watcher both write, and with one name the second emptied the file
# that the first then put in place.
beat() {
	if now >"$VOL/heartbeat.new.$$" && mv "$VOL/heartbeat.new.$$" "$VOL/heartbeat"; then return 0; fi
	rm -f "$VOL/heartbeat.new.$$"
	return 1
}
stamp() { date -u +%Y-%m-%dT%H:%M:%SZ; }
# In the dead-man a word never decides (review vk5, A3): a line that the
# journal or watchdog.log does not take ended it (set -e) before its signal,
# and a daemon that hangs stayed. Every other action still fails on it.
journal() {
	[ "$APPLY" = 1 ] || return 0
	(printf '%s %s %s\n' "$(stamp)" "$NAME" "$*" >>"$JOURNAL") 2>/dev/null || [ "$ACTION" = deadman ]
}
watchdog() {
	say "WATCHDOG $*"
	[ "$APPLY" = 1 ] || return 0
	(printf '%s %s %s\n' "$(stamp)" "$NAME" "$*" >>"$RUNDIR/watchdog.log") 2>/dev/null || [ "$ACTION" = deadman ]
}
# ps: every ps of this tool goes through here (review vk5, A2, B1, B2 and
# C1 to C3).
# - The caller waits PS_S for the answer: 30 s, as the proof's SLOW_S, for on
#   a host that swaps ps takes seconds and that is where a daemon may hang.
#   After PS_SAY_S the one that waits says so (the dead-man in watchdog.log, once a minute at most).
# - The answer goes to a file and not to a pipe, and the caller's timeout
#   ends the small shell that waits, not ps: a ps that hangs in the kernel
#   takes no signal, timeout(1) would wait for it, and a pipe would stay
#   open with it. So the caller goes on in any case, with exit status 124
#   and no output: "no reading".
# - ps itself runs under its own `timeout -k`, which ends it after PS_S if
#   it takes a signal at all. Of one question (the same arguments for the
#   same volume) one ps at a time: the question's file is made with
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
PS_SAY_S=5
PS_S=30
PS_GONE_S=10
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
	ps_k=$ps_d/$(printf '%s %s' "${VOL-}" "$*" | sed "s/,$$\$//" | cksum | tr ' ' '-')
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
	if [ "$APPLY" != 1 ] || [ "$ACTION" != deadman ] || [ -z "${VOL-}" ]; then return 0; fi
	pl_t=$(now)
	pl_o=$(cat "$VOL/ps-late" 2>/dev/null) || pl_o=0
	case $pl_o in '' | *[!0-9]*) pl_o=0 ;; esac
	[ $((pl_t - pl_o)) -ge 60 ] || return 0
	(echo "$pl_t" >"$VOL/ps-late") 2>/dev/null || true
	watchdog "dead-man: $1; it signals and starts nothing without a reading, and asks again at every look"
}
cmd() {
	say "+ $*"
	[ "$APPLY" = 1 ] || return 0
	"$@"
}

# --- the proof before a signal (review vk5, X1; the operator's requirement of 2026-12-25) --------------
#
# f3 runs a production VM. No signal of this tool may reach a process that is
# not proved, at that moment, to be this run's own: one ps call right before
# the signal shows the PID begun at the second since boot that was written
# down when its lifetime became ready (a step of the clock does not change
# it), of this tool's user, in the run's jail, with the daemon's command line
# of this run (binary and config). The supervisor of a refuse-all lifetime
# (daemon(8), on the host, with a title of its own) is proved by its child:
# that one is the daemon as above and names it as its parent, in the same ps
# call. Any reading that fails means no signal. What is left is the moment
# between the ps call and the signal.
# After the last look of that review (Y2, Y3, Y5): the time since boot is read
# before and after ps, and the start must fit between the two readings with
# SAME_S (a host that swaps); over SLOW_S between them is no reading. A start
# that could not be read is replaced by the launch's time (launched.since),
# READY_S wide. And the dead-man, which got no proof, asks again at every tick.
SAME_S=2
SLOW_S=30
# whole TEXT: a whole number of at most 15 digits.
whole() { case $1 in '' | *[!0-9]* | ????????????????*) return 1 ;; esac; }
SINCE_TRIES=5
# record_since PID FILE: when PID began, in seconds since boot, into FILE. One
# reading that fails is read again, up to SINCE_TRIES times (review vk5, Y3).
record_since() {
	rs_i=0
	while [ "$rs_i" -lt "$SINCE_TRIES" ]; do
		rs_a=$(mono)
		rs_e=$(ps -o etimes= -p "$1" 2>/dev/null | tr -d ' ') || rs_e=''
		rs_m=$(mono)
		# Only from a reading with the time since boot before and after ps at
		# most 1 s apart (review vk5, Z3): a start written down by a slow ps
		# is late, and no later proof would pass. A wrong start is worse than
		# none, which goes by launched.since.
		if whole "$rs_a" && whole "$rs_m" && whole "$rs_e" && [ "$rs_m" -ge "$rs_a" ] && [ $((rs_m - rs_a)) -le 1 ] &&
			(echo $((rs_m - rs_e)) >"$2") 2>/dev/null; then return 0; fi
		rs_i=$((rs_i + 1))
		sleep 0.2
	done
	rm -f "$2"
	return 1
}
# mono_again: the time since boot, read up to SINCE_TRIES times (Z4).
mono_again() {
	ma_i=0
	while [ "$ma_i" -lt "$SINCE_TRIES" ]; do
		ma=$(mono)
		if whole "$ma"; then echo "$ma"; return 0; fi
		ma_i=$((ma_i + 1))
		sleep 0.2
	done
	return 1
}
# proved PID FILE [CHILD]: 0 only if PID is proved as above; FILE holds its
# start since boot. With CHILD (another PID), PID is CHILD's parent on the host.
proved() {
	case $1 in '' | *[!0-9]* | 0 | 1 | ??????????*) return 1 ;; esac
	case ${3-} in *[!0-9]* | 0 | 1) return 1 ;; esac
	[ "$1" != "$$" ] && [ "${3-}" != "$$" ] || return 1
	# When it began: the one second in FILE. FILE is not there or empty (the start
	# could not be read in SINCE_TRIES readings; Y3): from the launch's time
	# in launched.since, written before anything was started, to the end of
	# its time to get ready.
	pv_since=$(cat "$2" 2>/dev/null) || pv_since=''
	pv_high=$pv_since
	if [ ! -s "$2" ]; then
		pv_since=$(cat "${2%/*}/launched.since" 2>/dev/null) || return 1
		whole "$pv_since" || return 1
		pv_high=$((pv_since + READY_S + 1))
	fi
	pv_jid=$(jls -j "$JAIL" jid 2>/dev/null) || return 1
	pv_uid=$(id -u 2>/dev/null) || return 1
	whole "$pv_since" && whole "$pv_high" && whole "$pv_jid" && whole "$pv_uid" && [ "$pv_jid" -gt 0 ] || return 1
	jail_up || return 1
	pv_m=$(mono)
	[ -n "$pv_m" ] || return 1
	# No PID is named twice: some ps print a row for each naming, and two
	# rows of one PID are no proof.
	pv_k=${3-}
	[ "$pv_k" != "$1" ] || pv_k=''
	pv_out=$(ps -ww -o pid= -o ppid= -o etimes= -o jid= -o uid= -o command= -p "$1${pv_k:+,$pv_k},$$" 2>/dev/null) || true
	# The time since boot before and after ps (review vk5, Y5): on a host
	# that swaps ps takes seconds, and the age it shows is of some moment
	# between the two. Over SLOW_S between them is no reading.
	pv_n=$(mono)
	[ -n "$pv_n" ] && [ "$pv_n" -ge "$pv_m" ] && [ $((pv_n - pv_m)) -le "${SLOW_S:-30}" ] || return 1
	printf '%s\n' "$pv_out" | awk -v me="$$" -v p="$1" -v k="${3-}" -v s="$pv_since" -v h="$pv_high" -v m="$pv_m" -v n="$pv_n" -v j="$pv_jid" -v u="$pv_uid" \
		-v b="$JBIN" -v c="$JCONFIG" -v tol="$SAME_S" '
		function daemon(   i) {
			for (i = 6; i + 3 <= NF; i++)
				if (substr($i, length($i) - length(b) + 1) == b && $(i + 1) == "nfs-serve" && $(i + 2) == "--config" && $(i + 3) == c) return 1
			return 0
		}
		$1 == me { self++ }
		$1 == p { np++; pe = $3; pj = $4; pu = $5; pc = daemon() }
		k != "" && $1 == k { nk++; kpp = $2; kj = $4; ku = $5; kc = daemon() }
		END {
			if (self != 1 || np != 1 || pe !~ /^[0-9]+$/ || pu != u) exit 1
			if (n - pe < s - tol || m - pe > h + tol) exit 1
			if (k == "" || k == p) exit !(pj == j && pc)
			exit !(nk == 1 && kpp == p && kj == j && ku == u && kc && pj == 0)
		}'
}
# send SIG PID FILE [CHILD]: the only signal of this tool, and only to a
# process that `proved` has just proved.
# In the dead-man UNPROVED is 4: it must tell "not proved at this moment",
# after which it asks again, from every other refusal (review vk5, Y2).
UNPROVED=2
need_proof() {
	proved "$2" "$3" "${4-}" && return 0
	printf 'REFUSED %s\n' "PID $2 is not proved to be this run's own process at this moment (its start since boot in $3, its jail, its user, its command line): no SIG$1" >&2
	exit "${UNPROVED:-2}"
}
send() {
	if ! proved "$2" "$3" "${4-}"; then
		printf 'REFUSED PID %s is not proved to be this run'"'"'s own process at this moment: no SIG%s\n' "$2" "$1" >&2
		exit "${UNPROVED:-2}"
	fi
	cmd kill "-$1" "$2"
}

parse() {
	ACTION=${1-}
	[ $# -gt 0 ] && shift
	while [ $# -gt 0 ]; do
		case $1 in
		--apply) APPLY=1 ;;
		--refuse-all) MODE=refuse-all ;;
		--then-refuse-all | --restart | --g8) AFTER=${1#--} ;;
		--passed | --failed) VERDICT=${1#--} ;;
		--set | --clear) PINOP=${1#--} ;;
		--run | --name | --bin-sha | --pin)
			[ $# -ge 2 ] || usage
			case $1 in --run) RUN=$2 ;; --name) NAME=$2 ;; --bin-sha) BIN_SHA=$2 ;; --pin) PIN=$2 ;; esac
			shift
			;;
		*) usage ;;
		esac
		shift
	done
	printf '%s' "$RUN" | tr '\n' '/' | grep -Eq '^(nfs7|canary)-[0-9]{8}-r[0-9]{1,3}$' || usage # tr: grep reads each line by itself
	# What a canary's configuration has more than a window's, and how a dry run names it.
	case $RUN in canary-*) MORE_KEYS=',"metrics":true' MORE_SAID=', metrics on' ;; *) MORE_KEYS='' MORE_SAID='' ;; esac
	case $ACTION in pin) ;; *) printf '%s\n' "$NAME" | grep -Eq '^[a-z0-9][a-z0-9-]{0,31}$' || usage ;; esac
	case $PIN in '' | clear | held) ;; *) usage ;; esac
	RUNDIR=$BASE/hfs-nfs7-$RUN
	BIN=$RUNDIR/bin/homelabfs
	SELF=$RUNDIR/bin/nfs7-serve.sh
	VOL=$RUNDIR/$NAME
	CONFIG=$VOL/config.json
	JOURNAL=$RUNDIR/serve.journal
	# The same files as the jail names them.
	JRUN=/var/tmp/hfs-nfs7-$RUN
	JBIN=$JRUN/bin/homelabfs
	JCONFIG=$JRUN/$NAME/config.json
}

# --- lifetimes ---------------------------------------------------------------

current() { cat "$VOL/current" 2>/dev/null || true; }
life() { printf '%s/life-%s\n' "$VOL" "$(current)"; }
mode_of() { cat "$1/mode" 2>/dev/null || true; }
# What the daemon wrote is read with a bound: a first line without an end
# would be held in memory whole, on a host where memory is short (f3).
READ_MAX=65536
ready_line() {
	for rl in "$1/server.out" "$1/server.log"; do
		if [ -f "$rl" ]; then head -c "$READ_MAX" "$rl"; fi
	done 2>/dev/null | grep '^{"profile"' | head -n 1
}
declares() { ready_line "$1" | grep -q "\"$2\":true"; }

# alive DIR: 0 only if the lifetime's PID runs and is this volume's nfs-serve.
# ALIVE has one of three answers (review vk5, Z1): `lives`; `gone`; or
# `unknown`, when a reading failed. "No reading" is never "no daemon": nothing
# is started, signalled or called done on it.
# - gone with a PID: a second ps shows this shell and not the PID, or the PID
#   with another command line (as in the proof, a ps that failed shows neither).
# - without a PID (server.pid is not there or no number; on a full disk it
#   could not be written): gone only if there is no such lifetime, its exit
#   status is written, or the jail is up and nothing listens on the port: a
#   dead daemon does not.
ALIVE=unknown
alive() {
	ALIVE=unknown
	pid=$(cat "$1/server.pid" 2>/dev/null) || pid=''
	case $pid in '' | *[!0-9]*)
		# jail_up too: port_free takes a jls that failed for "no jail, so free".
		if [ ! -d "$1" ] || [ -s "$1/server.exit" ] || { jail_up && port_free; }; then ALIVE=gone; fi
		return 1
		;;
	esac
	al_rc=0
	al=$(ps -ww -p "$pid" -o command= 2>/dev/null) || al_rc=$?
	if printf '%s\n' "$al" | grep -qF -- "nfs-serve --config $JCONFIG"; then
		ALIVE=lives
		return 0
	fi
	# No answer in time: the second question would only wait as long again.
	[ "$al_rc" != 124 ] || return 1
	# A refuse-all server that died is started again by its supervisor a
	# second later: with a supervisor that lives the lifetime is not gone (A4).
	al_k=''
	[ "$(cat "$1/mode" 2>/dev/null)" = run ] || al_k=$(cat "$1/supervisor.pid" 2>/dev/null) || al_k=''
	case $al_k in '' | *[!0-9]* | "$pid") al_k='' ;; esac
	# A ps that ended with an error after some rows gave no whole answer (A1).
	al=$(ps -ww -o pid= -o command= -p "$pid${al_k:+,$al_k},$$" 2>/dev/null) || return 1
	# `[homelabfs]` is a process that lives and whose arguments ps could
	# not read (ps(1)): not known, never "gone" (A1). `<defunct>` is a zombie.
	if printf '%s\n' "$al" | awk -v me="$$" -v p="$pid" -v k="$al_k" -v w="nfs-serve --config $JCONFIG" '
		{c = $0; sub(/^[ \t]*[0-9]+[ \t]*/, "", c)}
		$1 == me {s++}
		$1 == p {n++; if (index($0, w)) d++; if (c ~ /^\[.*\]$/) u++}
		k != "" && $1 == k && c != "<defunct>" {v++}
		END {exit !(s == 1 && !d && !u && !v && n <= 1)}'; then ALIVE=gone; fi
	return 1
}
# live: the current lifetime, as alive. A `current` that is there and names
# nothing is no reading.
live() {
	if [ -z "$(current)" ]; then
		if [ -e "$VOL/current" ]; then ALIVE=unknown; else ALIVE=gone; fi
		return 1
	fi
	alive "$(life)"
}
# gone DIR, dead: the lifetime, or the current one, is gone for sure.
gone() { ! alive "$1" && [ "$ALIVE" = gone ]; }
dead() { ! live && [ "$ALIVE" = gone ]; }
# mode_known DIR: its mode is `run` or `refuse-all`. A mode that cannot be
# read was taken for "refuse-all; nothing to signal": after one such reading
# the dead-man had fired, for good, without a signal.
mode_known() {
	case $(mode_of "$1") in run | refuse-all) return 0 ;; esac
	not_known "the mode of ${1##*/} cannot be read"
}
# not_known WHAT: an action refuses; the dead-man (UNPROVED=4) asks again.
not_known() {
	printf 'REFUSED %s\n' "whether lifetime $(current) of $VOL lives is not known at this moment (ps gave no answer, or its PID is not written down while port $PORT is in use): $1" >&2
	exit "${UNPROVED:-2}"
}
# jail_up: the server's jail exists and its root is this run's directory.
jail_up() { [ "$(jls -j "$JAIL" path 2>/dev/null)" = "$RUNDIR" ]; }
# port_free: nothing listens on the port in the jail. netstat reads its own
# protocol table (sockstat -j wants /etc/protocols in the jail's root). A
# netstat that fails is "not free".
port_free() {
	jail_up || return 0
	ns=$(netstat -j "$JAIL" -an -p tcp 2>/dev/null) || return 1
	! printf '%s\n' "$ns" | awk -v p=".$PORT" '$NF == "LISTEN" && substr($4, length($4) - length(p) + 1) == p {f = 1} END {exit !f}'
}
nfs_status() { jexec "$JAIL" "$JBIN" nfs-status --config "$JCONFIG"; }
pinned() { [ "$PIN" != clear ] || [ -e "$MARKER" ]; }

bin_ok() {
	[ -x "$BIN" ] || fail "$BIN missing (stage it first)"
	[ "$(sha256 -q "$BIN")" = "$(cat "$RUNDIR/bin.sha256" 2>/dev/null)" ] || fail "$BIN does not match the reviewed SHA-256"
}

# dry_check WHAT: a check on something only an --apply makes (the staged
# binary, a volume, a lifetime). A dry run prints it and skips it (fill r3:
# W4's dry run cannot see what its own apply stages); --apply never calls this.
dry_check() { say "+ check: $* (made with --apply; checked then)"; }

# launch MODE: a new lifetime directory, started under daemon(8). A run
# lifetime's wrapper records the exit status; refuse-all runs under -r.
# launch_names MODE N: the lifetime's own files and then `current`, which is
# renamed into place: a write that fails never empties it.
launch_names() {
	# The launch's time since boot, before anything is started (Y3): what
	# the proof before a signal goes by if the start cannot be read later.
	lm=$(mono_again) || lm=''
	if [ -z "$lm" ] || ! (echo "$lm" >"$L/launched.since") 2>/dev/null; then
		say "FAIL the time since boot could not be read or written: nothing was started"
		return 1
	fi
	(printf '%s\n' "$1" >"$L/mode") 2>/dev/null || return 1
	(printf '%s\n' "$2" >"$VOL/current.new.$$") 2>/dev/null && mv -f "$VOL/current.new.$$" "$VOL/current"
}
# unlaunch: a lifetime that could not be named leaves no directory (Y4).
unlaunch() {
	rm -f "$VOL/current.new.$$" "$L/launched.since" "$L/mode"
	rmdir "$L" 2>/dev/null || true
}
launch() {
	n=$(current)
	n=$((${n:-0} + 1))
	L=$VOL/life-$n
	say "+ lifetime $n ($1): in jail $JAIL, daemon(8) $JBIN nfs-serve --config $JCONFIG --disposable-validation$([ "$1" = run ] || echo ' --refuse-all')"
	[ "$APPLY" = 1 ] || return 0
	jail_up || fail "jail $JAIL with root $RUNDIR is absent: no server can start (nfs7-jail.sh apply)"
	# Each of the three, or no new lifetime (review vk5, X8): behind `||`, as
	# the dead-man calls it, set -e does not hold, and on a full disk `current`
	# named a lifetime that was never made.
	# A directory of that number without a PID file is a launch that gave up
	# before `current` named it (review vk5, Y4): nothing was started in it.
	mkdir -m 0700 "$L" 2>/dev/null || { [ -d "$L" ] && [ ! -e "$L/server.pid" ] && [ ! -e "$L/supervisor.pid" ]; } || return 1
	launch_names "$1" "$n" || { unlaunch; return 1; }
	journal "intent start life-$n $1"
	if [ "$1" = run ]; then
		# The single quotes are deliberate: $1-$4 are the inner shell's
		# positional arguments (the lifetime dir, binary, config and jail).
		# shellcheck disable=SC2016
		daemon -f /bin/sh -c 'cd "$1" || exit 1
jexec "$4" "$2" nfs-serve --config "$3" --disposable-validation >server.out 2>>server.err &
echo $! >server.pid; wait $!; echo $? >server.exit' nfs7-life "$L" "$JBIN" "$JCONFIG" "$JAIL"
	else
		daemon -r -f -P "$L/supervisor.pid" -p "$L/server.pid" -o "$L/server.log" \
			jexec "$JAIL" "$JBIN" nfs-serve --config "$JCONFIG" --disposable-validation --refuse-all
	fi
	# A daemon is launched: from here on a lost ssh (HUP, or a closed pipe at
	# the next line) must not end this shell before the dead-man is started,
	# else the daemon serves and nobody guards it (review 5 of tk5, F4). Set
	# after the launch, so that the daemon does not inherit it.
	trap '' HUP PIPE
	wait_ready "$L" "$1"
}

wait_ready() {
	i=0
	while [ "$i" -lt $((READY_S * 10)) ]; do
		if [ -n "$(ready_line "$1")" ] && alive "$1"; then
			say "ready: $(ready_line "$1")"
			# When it began, for the proof before every later signal.
			if [ "$2" = refuse-all ]; then since_file=supervisor; else since_file=server; fi
			record_since "$(cat "$1/$since_file.pid")" "$1/$since_file.since" ||
				watchdog "lifetime ${1##*/}: when PID $(cat "$1/$since_file.pid") began could not be read in $SINCE_TRIES readings: the proof before a signal goes by the launch's time ($1/launched.since, $READY_S s)"
			declares "$1" fail_for_good || fail "lifetime $1 did not declare fail_for_good; no hard mount may use it"
			if [ "$2" = refuse-all ]; then
				declares "$1" refuse_all || fail "lifetime $1 did not declare refuse_all"
			fi
			journal "result start ${1##*/} rc=0"
			return 0
		fi
		sleep 0.1
		i=$((i + 1))
	done
	journal "result start ${1##*/} rc=1"
	fail "lifetime $1 not ready within $READY_S s (see its server.err)"
}

# --- the volume lock (task n65) ------------------------------------------------

# One lock per volume, the directory $VOL/lock (mkdir is atomic; f3's tool
# list has no lockf). With --apply, start, stop (with its --restart or
# --then-refuse-all), fail, hold, hung, release and cleanup's removal hold it
# for the whole action, and the dead-man for each tick: its look, its fail or
# refuse-all and its decision to end. So no tick acts on a heartbeat, lifetime
# or G8 window it read before an action changed them. The holder's PID is in
# $VOL/lock/pid. Stale rule: a lock whose recorded PID no longer runs
# (kill -0; every holder runs as root) is removed, by one contender at a time
# (lock_break, task 4b5); a lock with no PID yet, or whose PID runs, is never
# removed: an action waits LOCK_S and then fails closed (inspect $VOL/lock by
# hand), a tick skips its look. So a lock with no PID for good, or with a
# reused one, stops the actions (closed) but also the dead-man (not closed:
# nothing fails the mount any more). Its line in watchdog.log says so
# (lock_skipped).
LOCKED=0
BREAKING=0
# lock_break PID: remove the lock of the dead PID. Two contenders that both saw
# PID dead must not both remove: the second would remove the first one's new
# lock. So a removal holds $VOL/lock.break and reads the PID again in it. A
# removal killed half way leaves lock.break: then nobody removes (closed).
lock_break() {
	mkdir "$VOL/lock.break" 2>/dev/null || return 1
	BREAKING=1
	broken=1
	if [ "$(cat "$VOL/lock/pid" 2>/dev/null)" = "$1" ] && ! kill -0 "$1" 2>/dev/null; then
		rm -rf "$VOL/lock" && broken=0
	fi
	rmdir "$VOL/lock.break"
	BREAKING=0
	return "$broken"
}
# lock_sign: this shell's PID into the lock it has just made, and when (for
# the canary's watcher, which so tells one long hold from many short ones). A
# lock whose PID cannot be written is removed again (review vk5, X9): at the
# edge of the quota mkdir passes and no byte can be written, and a lock
# without a PID is one that nobody ever removes. NOPID says so to the dead-man.
NOPID=0
lock_sign() {
	# LOCKED first: a shell that is ended right here still removes its lock.
	LOCKED=1
	if (echo $$ >"$VOL/lock/pid") 2>/dev/null; then
		(now >"$VOL/lock/since") 2>/dev/null || true
		(lock_s >"$VOL/lock/limit") 2>/dev/null || true
		return 0
	fi
	rm -rf "$VOL/lock"
	LOCKED=0 NOPID=1
	return 1
}
# While the lock is made and signed a signal is only noted (review vk5, Y7):
# the trap would run after mkdir and before LOCKED=1, and leave a lock
# without a PID, which nobody ever removes.
LOCKING=0 SIGNALLED=0
on_signal() {
	[ "$LOCKING" = 1 ] || exit 1
	SIGNALLED=1
}
lock_try() {
	LOCKING=1
	lt=0
	lock_take || lt=$?
	LOCKING=0
	[ "$SIGNALLED" = 0 ] || exit 1
	return "$lt"
}
lock_take() {
	NOPID=0
	if mkdir "$VOL/lock" 2>/dev/null; then
		lock_sign
		return
	fi
	held=$(cat "$VOL/lock/pid" 2>/dev/null) || return 1
	case $held in '' | *[!0-9]*) return 1 ;; esac
	! kill -0 "$held" 2>/dev/null || return 1
	lock_break "$held" || return 1
	say "stale lock of PID $held removed"
	mkdir "$VOL/lock" 2>/dev/null || return 1
	lock_sign
}
# unlock goes by LOCKED, this shell's own memory, not by the file (X9).
unlock() {
	[ "$BREAKING" = 0 ] || rmdir "$VOL/lock.break" 2>/dev/null || true
	BREAKING=0
	[ "$LOCKED" = 1 ] || return 0
	LOCKED=0
	rm -rf "$VOL/lock"
}
# lock: an action's lock, released when the action exits.
lock() {
	[ "$APPLY" = 1 ] && [ -d "$VOL" ] || return 0
	trap unlock EXIT
	trap on_signal INT TERM HUP
	i=0
	until lock_try; do
		[ "$i" -gt 0 ] || say "waiting for the lock $VOL/lock (PID $(cat "$VOL/lock/pid" 2>/dev/null || echo none))"
		lim=$(held_s)
		[ "$i" -lt $((lim * 10)) ] || fail "$VOL/lock held over $lim s (PID $(cat "$VOL/lock/pid" 2>/dev/null || echo none)); not removed: inspect it$([ ! -e "$VOL/lock.break" ] || echo " and $VOL/lock.break, left by a removal that died")"
		sleep 0.1
		i=$((i + 1))
	done
}
# lock_skipped: a tick found the lock held. One WATCHDOG line per holder once
# it has kept the dead-man from looking for LOCK_S.
SKIP_PID='' SKIP_T=0
lock_skipped() {
	t=$(now)
	held=$(cat "$VOL/lock/pid" 2>/dev/null) || held=''
	held=${held:-none}
	if [ "$held" != "$SKIP_PID" ]; then
		SKIP_PID=$held SKIP_T=$t
	elif [ "$SKIP_T" != 0 ] && [ $((t - SKIP_T)) -ge "$(held_s)" ]; then
		SKIP_T=0
		watchdog "dead-man: lock held over $(held_s) s (PID $held): no heartbeat check and no refuse-all until $VOL/lock is free; inspect it$([ ! -e "$VOL/lock.break" ] || echo " and $VOL/lock.break, left by a removal that died")"
	fi
}

deadman_runs() { [ -f "$VOL/deadman.pid" ] && kill -0 "$(cat "$VOL/deadman.pid")" 2>/dev/null; }

start_deadman() {
	if deadman_runs; then return 0; fi
	if [ "$APPLY" = 0 ] && [ ! -e "$BIN" ]; then
		dry_check "the staged nfs7-serve.sh is there for the dead-man"
	else
		[ -f "$SELF" ] || refuse "$SELF missing: the dead-man runs the staged copy (stage it first)"
	fi
	cmd rm -f "$VOL/deadman.stop"
	cmd daemon -f -p "$VOL/deadman.pid" /bin/sh "$SELF" deadman --run "$RUN" --name "$NAME" --apply
}

start() {
	if [ "$APPLY" = 0 ] && [ ! -f "$CONFIG" ]; then
		dry_check "$CONFIG exists (volume-init --apply makes it); $BIN matches bin.sha256 (the first volume-init --apply writes it)"
		# A staged binary is checked once there is something to compare it with.
		[ ! -e "$BIN" ] || [ ! -e "$RUNDIR/bin.sha256" ] || bin_ok
	else
		[ -f "$CONFIG" ] || fail "no volume $VOL (volume-init first)"
		bin_ok
	fi
	L=$(life)
	if live; then
		refuse "lifetime $(current) still runs; stop it first"
	fi
	[ "$ALIVE" = gone ] || [ "$APPLY" = 0 ] || not_known "nothing is started"
	if [ "$APPLY" = 0 ] && ! jail_up; then
		dry_check "jail $JAIL with root $RUNDIR exists (nfs7-jail.sh apply)"
	else
		jail_up || fail "jail $JAIL with root $RUNDIR is absent (nfs7-jail.sh apply first)"
	fi
	port_free || fail "port $PORT is already in use in jail $JAIL, or netstat failed"
	# A fresh heartbeat before anything else (task n65): a dead-man that
	# runs, or the new one's first tick, must not read a missing heartbeat
	# as 0 or an earlier lifetime's as stale, and then fail the new
	# lifetime (SIGUSR1) or start refuse-all while this start runs.
	[ "$APPLY" = 0 ] || beat
	# A new lifetime starts with no G8 window and no release of an old one.
	cmd rm -f "$VOL/released" "$VOL/g8-deadline.start" "$VOL/deadman.stop"
	launch "$MODE"
	start_deadman
}

# signal_daemon SIG KEY: SIGUSR1 (fail) or SIGUSR2 (hold) to this run's live
# daemon, only if its ready line declared KEY.
signal_daemon() {
	L=$(life)
	if ! live; then
		[ "$ALIVE" = gone ] || not_known "no SIG$1"
		refuse "no live nfs-serve of $VOL"
	fi
	mode_known "$L"
	[ "$(mode_of "$L")" = run ] || refuse "lifetime $(current) is refuse-all; nothing to signal"
	declares "$L" "$2" || refuse "lifetime $(current) did not declare \"$2\":true; SIGUSR would end the process"
	pid=$(cat "$L/server.pid")
	journal "intent $1 life-$(current) pid=$pid"
	watchdog "SIG$1 to nfs-serve PID $pid (life-$(current), $2)"
	send "$1" "$pid" "$L/server.since"
	# The signal is sent: nothing after it may change the exit status (review
	# vk5, Z2). On a full disk this line fails, and the dead-man took that
	# for a refusal: SIGQUIT to a daemon that had failed the volume as asked.
	(journal "result $1 rc=0") 2>/dev/null || true
}

# wait_exit DIR SECONDS: the daemon has exited; 1 if it still runs.
wait_exit() {
	i=0
	we_t=$(now)
	while [ "$i" -lt $(($2 * 10)) ]; do
		! gone "$1" || return 0
		# Seconds, not turns (review vk5, C4): a look with a slow ps takes up to
		# 30 s, and the volume's lock is held. A clock set back ends the wait too.
		we_n=$(now)
		[ $((we_n - we_t)) -ge 0 ] && [ $((we_n - we_t)) -lt "$2" ] || break
		sleep 0.1
		i=$((i + 1))
	done
	gone "$1"
}

hung() {
	L=$(life)
	if live; then
		mode_known "$L"
		[ "$(mode_of "$L")" = run ] || { say "refuse-all lifetime $(current) answers; nothing to do"; return 0; }
		pid=$(cat "$L/server.pid")
		# Asked before the journal's line too: a proof that fails writes no intent.
		need_proof QUIT "$pid" "$L/server.since"
		journal "intent hung life-$(current) pid=$pid"
		watchdog "no answer within the grace after fail: SIGQUIT to PID $pid (goroutine dump to server.err)"
		send QUIT "$pid" "$L/server.since"
		if [ "$APPLY" = 1 ] && ! wait_exit "$L" "$GRACE_S"; then
			watchdog "PID $pid still runs after SIGQUIT; no SIGKILL (task a55); PINNED, R2 needs its own review"
			journal "result hung rc=3"
			exit 3
		fi
	else
		if [ "$ALIVE" != gone ] || ! port_free; then not_known "no SIGQUIT and no refuse-all"; fi
		watchdog "no nfs-serve of $NAME runs: refuse-all at once"
	fi
	launch refuse-all
	journal "result hung rc=0"
}

stop_one() {
	L=$(life)
	if ! live; then
		[ "$ALIVE" = gone ] || not_known "nothing is stopped"
		say "no live lifetime"
		return 0
	fi
	mode_known "$L"
	if [ "$(mode_of "$L")" = refuse-all ]; then
		send TERM "$(cat "$L/supervisor.pid")" "$L/supervisor.since" "$(cat "$L/server.pid")"
	else
		send TERM "$(cat "$L/server.pid")" "$L/server.since"
	fi
	[ "$APPLY" = 1 ] || return 0
	wait_exit "$L" "$STOP_S" || fail "lifetime $(current) did not exit within $STOP_S s after SIGTERM (not killed)"
	if [ "$(mode_of "$L")" = run ]; then
		i=0
		while [ ! -s "$L/server.exit" ] && [ "$i" -lt $((EXIT_S * 10)) ]; do sleep 0.1; i=$((i + 1)); done
		say "exit status $(cat "$L/server.exit" 2>/dev/null || echo unknown)"
		[ "$(cat "$L/server.exit" 2>/dev/null)" = 0 ] || return 1
	fi
	return 0
}

stop() {
	[ -n "$PIN" ] || refuse "stop needs --pin clear|held (nfs7-rocky.sh pin-check first)"
	# A removed volume has no daemon to stop (a W9 after a W9 that removed it,
	# bc5 review round 3); a stop that starts a server after it still fails.
	[ "$APPLY" = 0 ] || [ -e "$VOL" ] || [ -n "$AFTER" ] || { say "no $VOL: nothing to stop"; return 0; }
	L=$(life)
	if pinned; then
		[ -n "$AFTER" ] || refuse "pin holds: stop only with --then-refuse-all, --restart or --g8 (section 5a)"
		[ "$(mode_of "$L")" != refuse-all ] || refuse "pin holds: the refuse-all server is the mount's last answer"
	fi
	if [ "$AFTER" = g8 ] && ! deadman_runs; then
		[ "$APPLY" = 0 ] || refuse "--g8 needs the dead-man running: it starts refuse-all after the window"
		dry_check "the dead-man runs (start --apply starts it)"
	fi
	journal "intent stop life-$(current) after=${AFTER:-none}"
	rc=0
	stop_one || rc=$?
	[ "$APPLY" = 1 ] || { [ -z "$AFTER" ] || say "+ then: $AFTER"; return 0; }
	port_free || { say "FAIL port $PORT still in use in jail $JAIL, or netstat failed"; rc=1; }
	journal "result stop rc=$rc"
	after_stop
}
# after_stop: what follows the stop, by --then-refuse-all, --restart or --g8;
# without one of them the dead-man is sent home. Returns stop's rc.
after_stop() {
	case $AFTER in
	then-refuse-all)
		# Only over a daemon that is gone for sure, with a free port (A1).
		if dead && port_free; then
			launch refuse-all
		else
			say "FAIL lifetime $(current) lives, or whether it does is not known (port $PORT): NO refuse-all over it"
			rc=1
		fi
		;;
	restart)
		# A fresh heartbeat first (task n65), as in start; if it cannot be
		# written, or the launch fails, refuse-all at once.
		if ! { beat && (launch run); }; then
			watchdog "restart failed: refuse-all at once"
			# Never refuse-all over a daemon that lives (review vk5, Y3):
			# `current` would leave it, and no tool would find it again.
			# A new daemon that runs and did not pass is stopped first,
			# with its proof; if it stays, nothing is launched over it.
			# "No reading" and a PID that could not be written are no "gone"
			# (Z1): gone for sure, and nothing listens on the port.
			if live; then (stop_one) || true; fi
			if ! dead || ! port_free; then
				watchdog "lifetime $(current) lives, or whether it does is not known (port $PORT): NO refuse-all over it; fail or stop it"
				return 1
			fi
			launch refuse-all
			return 1
		fi
		;;
	g8) now >"$VOL/g8-deadline.start" && say "G8 window: refuse-all in $G8_S s unless release" ;;
	'')
		# The dead-man is sent home only when the daemon is gone for sure (Z1).
		if dead && port_free; then
			printf 'stopped\n' >"$VOL/deadman.stop"
		else
			say "FAIL lifetime $(current) lives, or whether it does is not known: the dead-man goes on"
			rc=1
		fi
		;;
	esac
	return "$rc"
}

# --- dead-man -----------------------------------------------------------------

# jail_seen: a jail that is gone took the daemon with it, and nothing can
# start without it: said once, looked for again on every tick.
JAIL_GONE=0
jail_seen() {
	if jail_up; then
		JAIL_GONE=0
		rm -f "$VOL/jail-gone"
		return 0
	fi
	{ [ ! -e "$VOL/jail-gone" ] && [ "$JAIL_GONE" = 0 ]; } || return 1
	# touch, and this dead-man's memory too: `: >file` that fails ends a
	# POSIX shell, and with it the dead-man (review vk5, X8).
	JAIL_GONE=1
	touch "$VOL/jail-gone" 2>/dev/null || true
	watchdog "dead-man: jail $JAIL is gone: no server and no refuse-all can start; a mount stays unanswered until nfs7-jail.sh apply"
	return 1
}

# deadman_tick: one look. Heartbeat older than DEADMAN_S: fail a live run
# lifetime once, or start refuse-all when no daemon is left. A G8 window
# that ends without `release`: refuse-all.
# heartbeat_read: `beat`. No heartbeat file is 0, as ever: no heartbeat at all.
# One that is there and cannot be read, or is no number, was 0 too: SIGUSR1
# after one failed reading. Now it is asked again, for DEADMAN_S at most; then
# it is old.
UNREAD_T=''
heartbeat_read() {
	beat=$(cat "$VOL/heartbeat" 2>/dev/null) || beat=''
	if whole "$beat" || [ ! -e "$VOL/heartbeat" ]; then
		beat=${beat:-0} UNREAD_T=''
		return 0
	fi
	[ -n "$UNREAD_T" ] || UNREAD_T=$t
	beat=0
	[ $((t - UNREAD_T)) -lt "$DEADMAN_S" ] || return 0
	not_known_said "the heartbeat cannot be read"
	return 1
}
# not_known_said WHAT: "no reading" is not "no daemon" (Z1): nothing is done,
# the next tick asks again, and it says so at the first try and once a minute.
UNKNOWN=0
not_known_said() {
	UNKNOWN=$((UNKNOWN + 1))
	[ "$UNKNOWN" = 1 ] || [ $((UNKNOWN % 12)) = 0 ] || return 0
	watchdog "dead-man: whether a daemon of ${L##*/} lives is NOT KNOWN at this moment (ps gave no answer, or no PID is written down while port $PORT is in use; try $UNKNOWN): $1; it asks again at every look" 2>/dev/null || true
}
deadman_tick() {
	jail_seen || return 0
	t=$(now)
	L=$(life)
	heartbeat_read || return 0
	live || true
	g8=$(cat "$VOL/g8-deadline.start" 2>/dev/null) || g8=''
	# A window whose start cannot be read is asked again at the next tick
	# (it was an arithmetic error, which ends a POSIX shell: the dead-man).
	[ ! -f "$VOL/g8-deadline.start" ] || whole "$g8" || { not_known_said "the G8 window's start cannot be read"; return 0; }
	if [ -f "$VOL/g8-deadline.start" ] && [ ! -f "$VOL/released" ] && [ "$ALIVE" != lives ] &&
		[ $((t - g8)) -ge "$G8_S" ]; then
		if [ "$ALIVE" != gone ] || ! port_free; then
			not_known_said "the G8 window is over, and no refuse-all is started"
			return 0
		fi
		watchdog "dead-man: G8 window over without release: refuse-all"
		rm -f "$VOL/g8-deadline.start"
		launch refuse-all || true
		return 0
	fi
	# A heartbeat that came again, or a new lifetime, ends the tries (Z5).
	if [ $((t - beat)) -lt "$DEADMAN_S" ] || [ "$TRIES_OF" != "$L" ]; then TRIES=0 UNKNOWN=0 TRIES_OF=$L; fi
	[ $((t - beat)) -ge "$DEADMAN_S" ] || return 0
	case $ALIVE in
	lives) deadman_lives ;;
	gone)
		[ ! -f "$VOL/g8-deadline.start" ] || return 0
		port_free || { not_known_said "no refuse-all is started"; return 0; }
		watchdog "dead-man: no heartbeat for $((t - beat)) s and no daemon"
		launch refuse-all || true
		;;
	*) not_known_said "no heartbeat for $((t - beat)) s, and nothing is signalled or started" ;;
	esac
}
deadman_lives() {
	case $(mode_of "$L") in
	refuse-all) return 0 ;;
	run) ;;
	*) not_known_said "the mode of ${L##*/} cannot be read, and nothing is signalled"; return 0 ;;
	esac
	if [ -f "$L/deadman.fired" ] || [ "$FIRED" = "$L" ]; then
		# Fired, but the daemon gave no answer and its SIGQUIT had no proof: again.
		[ "$QUIT_OWED" != "$L" ] || deadman_hung
		return 0
	fi
	[ "$TRIES" != 0 ] || watchdog "dead-man: no heartbeat for $((t - beat)) s"
	deadman_fail
}

# deadman_fail: SIGUSR1; with no nfs-status answer within the grace after it
# (or a refused fail), the hung path: SIGQUIT, then refuse-all.
# A proof that fails for a moment (ps, sysctl, jls or id gave no answer) is
# not a daemon that hangs (review vk5, Y2): no mark, no SIGQUIT, and the next
# tick asks again, until the signal is sent or the daemon is gone. It says so
# at the first try and then once a minute: the last guard never gives up in
# silence. The mark deadman.fired means "SIGUSR1 was sent".
TRIES=0 TRIES_OF='' QUIT_OWED=''
unproved() {
	TRIES=$((TRIES + 1))
	[ "$TRIES" = 1 ] || [ $((TRIES % 12)) = 0 ] || return 0
	watchdog "dead-man: NO SIG$1 was sent: the daemon of ${L##*/} is not proved at this moment (try $TRIES); it asks again at every look" 2>/dev/null || true
}
deadman_fail() {
	rc=0
	(signal_daemon USR1 fail_for_good) || rc=$?
	if [ "$rc" = "$UNPROVED" ]; then
		unproved USR1
		return 0
	fi
	# The mark, and in this dead-man's memory too: on a disk that takes
	# nothing the file is not made, and it fires once all the same.
	FIRED=$L TRIES=0
	touch "$L/deadman.fired" 2>/dev/null || true
	if [ "$rc" = 0 ]; then
		sleep "$GRACE_S"
		if ! alive "$L"; then
			# Gone: done. No reading: the question is owed to the next tick.
			[ "$ALIVE" = gone ] || QUIT_OWED=$L
			return 0
		fi
		answers && return 0
		watchdog "dead-man: no nfs-status answer $GRACE_S s after SIGUSR1: hung"
	fi
	deadman_hung
}
# answers: the daemon answers nfs-status, asked up to three times: one jexec
# that failed was "hung", and SIGQUIT to a daemon that answers.
answers() {
	an=0
	while [ "$an" -lt 3 ]; do
		nfs_status >/dev/null 2>&1 && return 0
		an=$((an + 1))
		sleep 1
	done
	return 1
}
# deadman_hung: SIGQUIT and refuse-all; owed again at the next tick while its
# proof fails and the daemon still gives no answer.
deadman_hung() {
	if [ "$QUIT_OWED" = "$L" ] && answers; then
		QUIT_OWED='' TRIES=0
		return 0
	fi
	rc=0
	(hung) || rc=$?
	if [ "$rc" = "$UNPROVED" ]; then
		QUIT_OWED=$L
		unproved QUIT
	else
		QUIT_OWED='' TRIES=0
	fi
}

# lock_cannot_be_made: nobody holds the lock, and no directory can be made
# beside it either: the dataset is full or read-only (review vk5, W8). No
# action can take the lock then, so the tick runs without it; a lock that an
# action holds, or took and gave back meanwhile, is not this case.
FIRED='' NOLOCK=0
lock_cannot_be_made() {
	[ ! -d "$VOL/lock" ] || return 1
	if mkdir "$VOL/lock.probe.$$" 2>/dev/null; then
		rmdir "$VOL/lock.probe.$$"
		return 1
	fi
	[ ! -d "$VOL/lock" ]
}
# lock_of_the_dead: the lock is that of a process that is gone, and it cannot
# be taken away, because lock.break cannot be made and nobody has it (a full
# dataset; review vk5, X9). No action can take the lock then either.
lock_of_the_dead() {
	held=$(cat "$VOL/lock/pid" 2>/dev/null) || return 1
	case $held in '' | *[!0-9]*) return 1 ;; esac
	! kill -0 "$held" 2>/dev/null || return 1
	[ ! -d "$VOL/lock.break" ] || return 1
	if mkdir "$VOL/lock.probe.$$" 2>/dev/null; then
		rmdir "$VOL/lock.probe.$$"
		return 1
	fi
	[ ! -d "$VOL/lock.break" ]
}
# unlocked_tick: nothing in it ends the dead-man when a file cannot be written.
# A volume that `stop` or `release` took from the dead-man (deadman.stop) is
# left alone here too (review vk5, X7).
unlocked_tick() {
	[ ! -f "$VOL/deadman.stop" ] || return 0
	if [ "$NOLOCK" = 0 ]; then
		NOLOCK=1
		watchdog "dead-man: $VOL/lock cannot be made, signed or taken from a dead holder, and nobody holds it (dataset full?): it looks without the lock" 2>/dev/null || true
	fi
	deadman_tick 2>/dev/null || true
}

# deadman: each tick under the volume lock (a held lock skips the tick). With
# its volume gone it ends: it could never take the lock or see deadman.stop
# again (task 4b5). It decides to end under the lock too and then drops
# deadman.pid, so a start that holds the lock either sees it run on (and
# removes deadman.stop) or starts a new one.
deadman() {
	[ "$APPLY" = 1 ] || refuse "deadman runs only under daemon(8) with --apply"
	UNPROVED=4
	trap unlock EXIT
	trap on_signal INT TERM HUP
	while :; do
		[ -d "$VOL" ] || { watchdog "dead-man: no volume $VOL any more: it ends"; return 0; }
		if lock_try; then
			SKIP_PID=''
			if [ -f "$VOL/deadman.stop" ]; then
				rm -f "$VOL/deadman.pid"
				return 0
			fi
			NOLOCK=0
			deadman_tick
			unlock
		elif [ "$NOPID" = 1 ] || lock_cannot_be_made || lock_of_the_dead; then
			unlocked_tick
		else
			lock_skipped
		fi
		sleep "$POLL_S"
	done
}

# --- volume, status, cleanup ------------------------------------------------------

volume_init() {
	[ -n "$BIN_SHA" ] || refuse "--bin-sha (the reviewed homelabfs SHA-256) is required"
	# A dry run skips only the check on what --apply stages; a binary that
	# is staged already is checked (REVIEW-a55b round 6).
	if [ "$APPLY" = 1 ] || [ -e "$BIN" ]; then
		[ -x "$BIN" ] || fail "$BIN missing (stage it first)"
		[ "$(sha256 -q "$BIN")" = "$BIN_SHA" ] || fail "$BIN does not match --bin-sha"
	else
		dry_check "$BIN is executable with SHA-256 $BIN_SHA"
	fi
	[ ! -e "$VOL" ] || fail "$VOL exists (W4 STOP)"
	if [ "$APPLY" = 0 ] && ! jail_up; then
		dry_check "jail $JAIL with root $RUNDIR exists (nfs7-jail.sh apply)"
	else
		jail_up || fail "jail $JAIL with root $RUNDIR is absent (nfs7-jail.sh apply first)"
	fi
	journal "intent volume-init"
	cmd mkdir -m 0700 "$VOL"
	[ "$APPLY" = 1 ] || { say "+ node-init, config (0600, $LISTEN for $CLIENT, $LOGICAL bytes$MORE_SAID), volume-init --disposable-validation"; return 0; }
	printf '%s\n' "$BIN_SHA" >"$RUNDIR/bin.sha256"
	node=$(jexec "$JAIL" "$JBIN" node-init --control "/$NAME/control" | sed -n 's/.*"node_id": *"\([^"]*\)".*/\1/p')
	[ -n "$node" ] || fail "node-init gave no node_id"
	volume=$(uuidgen | tr 'A-F' 'a-f')
	(umask 077 && printf '{"format_version":1,"node_id":"%s","volume_id":"%s","control_dir":"/%s/control","volume_dir":"/%s/volume","mountpoint":"/%s/fuse-unused",\n "nfs_listen":"%s","nfs_client":"%s","nfs_logical_bytes":%s%s}\n' \
		"$node" "$volume" "$NAME" "$NAME" "$NAME" "$LISTEN" "$CLIENT" "$LOGICAL" "$MORE_KEYS" >"$CONFIG")
	jexec "$JAIL" "$JBIN" volume-init --config "$JCONFIG" --disposable-validation >"$VOL/init.log" 2>&1 || { journal "result volume-init rc=1"; fail "volume-init (see $VOL/init.log)"; }
	journal "result volume-init rc=0"
	say "PASS volume-init $VOL"
}

# swap_used: KiB of swap in use on f3 (sum of swapinfo's Used column), or
# "-" when swapinfo fails.
swap_used() {
	sw=$(swapinfo -k 2>/dev/null) || { echo -; return 0; }
	printf '%s\n' "$sw" | awk 'NR > 1 {u += $3} END {print u + 0}'
}

status() {
	L=$(life)
	say "VOLUME $VOL"
	say "JAIL $(jail_up && echo up || echo absent)"
	say "LIFETIME ${L##*/} MODE $(mode_of "$L")"
	if live; then
		say "ALIVE yes PID $(cat "$L/server.pid")"
		rss=$(ps -o rss= -p "$(cat "$L/server.pid")" 2>/dev/null | tr -d ' ') || rss=''
		say "RSS ${rss:--}"
	else
		say "ALIVE $(if [ "$ALIVE" = gone ]; then echo no; else echo 'unknown (no reading)'; fi)"
		say "RSS -"
	fi
	say "SWAP $(swap_used)"
	say "READY $(ready_line "$L")"
	# By the answer above: a second question would wait once more for a ps that hangs.
	if [ "$ALIVE" = lives ] && [ "$(mode_of "$L")" = run ]; then
		say "NFSSTATUS $(nfs_status 2>/dev/null | head -c "$READ_MAX" | tr -d '\n' || true)"
	fi
	say "HEARTBEAT age $(($(now) - $(cat "$VOL/heartbeat" 2>/dev/null || echo 0))) s"
	return 0
}

# cleanup_ok: the volume may go: passed, and no lifetime runs.
cleanup_ok() {
	[ -f "$VOL/PASSED" ] && [ ! -f "$VOL/FAILED" ] || refuse "$VOL is not a passed volume; kept for inspection"
	! alive "$(life)" || refuse "a lifetime of $VOL still runs"
	[ "$ALIVE" = gone ] || not_known "nothing is removed"
}

cleanup() {
	[ "$PIN" = clear ] && [ ! -e "$MARKER" ] || { say "REFUSED cleanup: pin holds or not checked (section 5a)" >&2; exit 3; }
	[ -d "$VOL" ] || { say "no $VOL"; return 0; }
	cleanup_ok
	# The dead-man ends at its next tick, for which it needs the lock: wait
	# first, then take the lock and look again (task 4b5).
	i=0
	while [ "$APPLY" = 1 ] && deadman_runs; do
		[ "$i" -lt $((END_S * 10)) ] || refuse "the dead-man of $VOL still runs after $END_S s"
		sleep 0.1
		i=$((i + 1))
	done
	lock
	cleanup_ok
	[ "$APPLY" = 0 ] || ! deadman_runs || refuse "a new dead-man of $VOL runs"
	journal "intent cleanup"
	cmd rm -rf "$VOL"
	journal "result cleanup rc=0"
}

pin_marker() {
	case $PINOP in
	set)
		say "+ write $MARKER for $RUN"
		[ "$APPLY" = 0 ] || printf 'PINNED run %s since %s\n' "$RUN" "$(stamp)" >"$MARKER"
		;;
	clear)
		[ -f "$MARKER" ] || return 0
		grep -q "^PINNED run $RUN " "$MARKER" || refuse "$MARKER names another run"
		cmd rm -f "$MARKER"
		;;
	*) usage ;;
	esac
}

main() {
	parse "$@"
	[ "$APPLY" = 1 ] || [ "$ACTION" = status ] || say "DRY RUN: nothing is changed (add --apply)"
	if [ "$APPLY" = 1 ] && [ ! -d "$RUNDIR" ]; then mkdir -m 0700 "$RUNDIR"; fi
	case $ACTION in
	volume-init) volume_init ;;
	start) lock; start ;;
	fail) lock; signal_daemon USR1 fail_for_good ;;
	hold) lock; signal_daemon USR2 drill_hold ;;
	hung) lock; hung ;;
	stop) lock; stop ;;
	release) lock; cmd touch "$VOL/released" "$VOL/deadman.stop" ;;
	heartbeat) if [ "$APPLY" = 1 ]; then beat; else say "+ heartbeat $VOL"; fi ;;
	deadman) deadman ;;
	status) status ;;
	mark)
		[ -n "$VERDICT" ] || usage
		cmd touch "$VOL/$(echo "$VERDICT" | tr '[:lower:]' '[:upper:]')"
		;;
	cleanup) cleanup ;;
	pin) pin_marker ;;
	*) usage ;;
	esac
	dry_run_end $?
}

# dry_run_end RC (task bc5): a dry run that passed ends with its own line,
# never the PASS line of an apply; status only reads. Returns RC.
dry_run_end() {
	[ "$1" != 0 ] || [ "$APPLY" = 1 ] || [ "$ACTION" = status ] || say "RESULT DRY RUN $ACTION: nothing was done"
	return "$1"
}

main "$@"
