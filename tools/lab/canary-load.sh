#!/bin/bash
# canary-load.sh (task wk5, CN8 of docs/design/Canary-plan.md): the canary's
# paced workload on Rocky: what it does now, its clean stop, its start, a check;
# and what else the driver needs there: one command of the smoke, the marks in
# the kernel's log and that log. docs/design/Canary-plan/07-failures.md, "The
# workload's names", and 08-load.md.
#
# Runs as root on Rocky, on stdin: ssh ... 'bash -s -- ACTION --run RUN [...]' < tools/lab/canary-load.sh
#
# The names, for this and for every later step of the driver:
#   the unit     hfs-RUN.service, transient (systemd-run): no unit file, gone with a boot
#   the volume   /var/tmp/hfs-nfs7-RUN/mnt-a/canary, in the namespace of nfs7-client.sh's holder
#   the log      /var/tmp/hfs-nfs7-RUN/workload/acks.log, with acks.log.run and acks.log.lock
#   the outputs  /var/tmp/hfs-nfs7-RUN/workload/paced-NN.out, one for each lifetime
#   the program  /var/tmp/hfs-nfs7-RUN/bin/canary-client.py, beside nfs7-client.py
#
# Actions (those that change something: a dry run unless --apply):
#   status       read-only; its lines are below, "LOAD END" is the last
#   stop         `systemctl stop`: SIGTERM, and the client ends after its round. Never
#                SIGKILL from here: a unit that does not end within STOP_S is said (1)
#   start --first|--resume --pace S --max-seconds S --py-sha S
#                the unit; done when the log has the new lifetime's START
#   check        canary-client.py check in the namespace: its output and nothing else
#   read-only    the flag workload/read-only: from the next round on the workload only reads
#   smoke --tool nfs7-client.py|guestgate-client.py --py-sha S --seconds S -- WORKLOAD ARGS
#                one command of canary_smoke.py's list in the namespace, ended after its
#                seconds: its output and nothing else. An argument @a or @b is that mount.
#                Without --apply it says the command
#   mark --step watch|stop-workload
#                one line "hfs-canary-mark RUN STEP" in the kernel's log; not a second one
#   kernlog --since EPOCH
#                read-only: this boot's kernel lines about NFS, hung tasks and the marks, in
#                UTC; how many others were left out (they can hold addresses); END
#
# status prints: UNIT active|inactive|STATE; LIVES n (outputs); LOG yes|no; INTENT n TIME
# and ENDED n TIME (the newest begun and the newest whole round, "0 0" for none; the
# client's clock, whole seconds, INTENT rounded down and ENDED up); OPEN yes|no (a round
# is under way or was cut); ERRORS n (ERR, RERR, BAD and FAILED lines); STARTS n; NOW TIME.
# Exit status: 0 done, 1 failed, 2 refused or usage; check and smoke: the client's own.
# The unit ends by itself, also with no driver left: the client after --max-seconds, and
# systemd ends the unit OVER_S later (SIGTERM, then after UNIT_STOP_S SIGKILL). The driver
# gives the seconds so that all of it lies before the watcher ends the volume.
set -uo pipefail

ROOT=
PROC=$ROOT/proc
STOP_S=150  # below the driver's limit of a call (180 s)
START_S=20
UNIT_STOP_S=900 # the unit's own patience: longer than one call may wait on a hard mount
OVER_S=600      # for the last round and the last check after --max-seconds
SERVER=172.31.254.1 # the daemon's address on the run's own wire (nfs7-jail.sh)
MARK=hfs-canary-mark # canary_eval.py's
KMSG=$ROOT/dev/kmsg

ACTION='' RUN='' APPLY=0 HOW='' PACE='' MAX='' SHA='' TOOL='' SECS='' STEP='' SINCE=''
EXTRA=()

usage() {
	echo 'Usage: canary-load.sh {status|stop|start|check|read-only|smoke|mark|kernlog} --run canary-YYYYMMDD-rN [--first|--resume --pace S --max-seconds S --py-sha S] [--tool T --py-sha S --seconds S -- WORKLOAD ARGS] [--step watch|stop-workload] [--since EPOCH] [--apply]' >&2
	exit 2
}
say() { printf '%s\n' "$*"; }
refuse() { say "REFUSED $*"; exit 2; }
fail() { say "FAIL $*"; exit 1; }

parse() {
	ACTION=${1-}
	[ $# -gt 0 ] && shift
	while [ $# -gt 0 ]; do
		case $1 in
		--apply) APPLY=1 ;;
		--first | --resume) [ -z "$HOW" ] || usage; HOW=$1 ;;
		--run | --pace | --max-seconds | --py-sha | --tool | --seconds | --step | --since)
			[ $# -ge 2 ] || usage
			case $1 in
			--run) RUN=$2 ;; --pace) PACE=$2 ;; --max-seconds) MAX=$2 ;; --py-sha) SHA=$2 ;;
			--tool) TOOL=$2 ;; --seconds) SECS=$2 ;; --step) STEP=$2 ;; --since) SINCE=$2 ;;
			esac
			shift
			;;
		--)
			[ "$ACTION" = smoke ] || usage
			shift
			EXTRA=("$@")
			break
			;;
		*) usage ;;
		esac
		shift
	done
	[[ $RUN =~ ^canary-[0-9]{8}-r[0-9]{1,3}$ ]] || usage
	RUNDIR=$ROOT/var/tmp/hfs-nfs7-$RUN
	UNIT=hfs-$RUN.service
	W=$RUNDIR/workload
	LOG=$W/acks.log
	PY=$RUNDIR/bin/canary-client.py
	DIR=$RUNDIR/mnt-a/canary
}

# unit_state: systemd's word; a unit that it does not know is "inactive".
unit_state() {
	local s
	s=$(systemctl is-active "$UNIT" 2>/dev/null)
	say "${s:-unread}"
}

# log_facts: from the log's whole, sealed lines. A last line without its end is
# being written now, or was cut: it says nothing.
log_facts() {
	python3 - "$LOG" <<'PY'
import hashlib, math, os, sys
rounds, errors, starts, there = {'INTENT': (0, 0), 'END': (0, 0)}, 0, 0, os.path.exists(sys.argv[1])
data = open(sys.argv[1], 'rb').read() if there else b''
for line in data[:data.rfind(b'\n') + 1].decode('ascii', 'replace').splitlines():
    text, _, seal = line.rpartition(' ')
    f = text.split()
    if not f or seal != hashlib.sha256(text.encode()).hexdigest()[:8]:
        continue
    if f[0] == 'INTENT':
        rounds['INTENT'] = (int(f[1]), math.floor(float(f[4])))
    elif f[0] == 'END':
        rounds['END'] = (int(f[1]), math.ceil(float(f[2])))
    errors += f[0] in ('ERR', 'RERR', 'BAD', 'FAILED')
    starts += f[0] == 'START'
print('LOG %s\nINTENT %d %d\nENDED %d %d' % (('yes' if there else 'no',) + rounds['INTENT'] + rounds['END']))
print('OPEN %s\nERRORS %d\nSTARTS %d' % ('yes' if rounds['INTENT'][0] > rounds['END'][0] else 'no', errors, starts))
PY
}

lives() { find "$W" -maxdepth 1 -name 'paced-*.out' 2>/dev/null | wc -l | tr -d ' '; }

status() {
	say "UNIT $(unit_state)"
	say "LIVES $(lives)"
	log_facts || fail "$LOG was not read"
	say "NOW $(date +%s)"
	say 'LOAD END'
}

stop() {
	local s t=0
	s=$(unit_state)
	[ "$s" != unread ] || fail "systemctl does not say what $UNIT does"
	if [ "$s" = inactive ]; then say "PASS stop: $UNIT does not run"; return 0; fi
	say "+ systemctl stop --no-block $UNIT (SIGTERM; it ends after its round)"
	[ "$APPLY" = 1 ] || return 0
	systemctl stop --no-block "$UNIT" || fail "systemctl stop $UNIT"
	while s=$(unit_state) && [ "$s" != inactive ] && [ "$s" != failed ]; do
		[ "$t" -lt "$STOP_S" ] || fail "$UNIT is still $s after $STOP_S s: it ends after its round; nothing is forced"
		sleep 1
		t=$((t + 1))
	done
	say "PASS stop: $UNIT ended"
}

# holder [M]: the PID of the live holder of the run's namespace, with the volume mounted
# in it at mnt-M (a if it is not named).
holder() {
	local pid
	pid=$(cat "$RUNDIR/holder.pid" 2>/dev/null) && [[ $pid =~ ^[0-9]+$ ]] || return 1
	tr '\0' ' ' <"$PROC/$pid/cmdline" 2>/dev/null | grep -q -- '--who=hfs-nfs7' || return 1
	awk -v d="$RUNDIR/mnt-${1:-a}" -v s="$SERVER:" '$5 == d {for (i = 6; i < NF; i++) if ($i == "-") break; if ($(i + 1) ~ /^nfs4?$/ && index($(i + 2), s) == 1) f = 1} END {exit !f}' "$PROC/$pid/mountinfo" 2>/dev/null || return 1
	say "$pid"
}

start() {
	local pid nn out before t=0 args
	[ -n "$HOW" ] && [ -n "$SHA" ] && [[ $PACE =~ ^[0-9]{1,4}$ && $MAX =~ ^[0-9]{1,6}$ ]] || usage
	[ "$(unit_state)" = inactive ] || refuse "$UNIT is $(unit_state): one workload at a time"
	pid=$(holder) || refuse "no live holder with $RUNDIR/mnt-a mounted from f3 (nfs7-client.sh ns-up, mount)"
	[ "$(sha256sum "$PY" | cut -d' ' -f1)" = "$SHA" ] || refuse "$PY is not the reviewed file"
	nn=$(printf '%02d' $(($(lives) + 1)))
	out=$W/paced-$nn.out
	[ ! -e "$out" ] || refuse "$out is there already"
	args=(python3 -B "$PY" paced "$HOW" --dir "$DIR" --log "$LOG" --seed "$RUN" --rounds 300 --interval "$PACE" --max-seconds "$MAX" --read-only-flag "$W/read-only")
	say "+ systemd-run --unit=$UNIT --collect: nsenter into $pid: ${args[*]} >$out"
	[ "$APPLY" = 1 ] || return 0
	(umask 077 && mkdir -p "$W") || fail "$W cannot be made"
	[ "$HOW" != --first ] || nsenter --target "$pid" --mount -- mkdir -p -m 0700 "$DIR" || fail "$DIR cannot be made"
	before=$(log_facts | sed -n 's/^STARTS //p')
	# shellcheck disable=SC2016 # the unit's sh expands them
	systemd-run --unit="$UNIT" --collect --property=TimeoutStopSec="$UNIT_STOP_S" --property=RuntimeMaxSec="$((MAX + OVER_S))" \
		/bin/sh -c 'out=$1; shift; umask 077; exec "$@" >"$out" 2>&1' sh "$out" nsenter --target "$pid" --mount -- "${args[@]}" || fail "systemd-run $UNIT"
	until [ "$(log_facts | sed -n 's/^STARTS //p')" -gt "$before" ]; do
		[ "$t" -lt "$START_S" ] && [ "$(unit_state)" = active ] || fail "$UNIT is $(unit_state) and its log has no new START after $t s: $(tail -n 1 "$out" 2>/dev/null)"
		sleep 1
		t=$((t + 1))
	done
	say "PASS start: $UNIT, lifetime $nn"
}

check() {
	local pid
	pid=$(holder) || refuse "no live holder with $RUNDIR/mnt-a mounted from f3"
	exec nsenter --target "$pid" --mount -- timeout -k 10 150 python3 -B "$PY" check --dir "$DIR" --log "$LOG" --seed "$RUN" </dev/null
}

read_only() {
	say "+ $W/read-only"
	[ "$APPLY" = 1 ] || return 0
	[ -d "$W" ] || refuse "$W is not there: no workload was started"
	(umask 077 && : >>"$W/read-only") || fail "$W/read-only cannot be made"
	say "PASS read-only: from the next round on the workload only reads"
}

smoke() {
	local pid a m args=()
	[[ $TOOL =~ ^(nfs7|guestgate)-client\.py$ && $SECS =~ ^[0-9]{1,3}$ && $SHA =~ ^[0-9a-f]{64}$ ]] && [ "$SECS" -ge 1 ] && [ ${#EXTRA[@]} -ge 1 ] || usage
	for a in "${EXTRA[@]}"; do
		case $a in
		@a | @b)
			m=${a#@}
			holder "$m" >/dev/null || [ "$APPLY" = 0 ] || refuse "no live holder with $RUNDIR/mnt-$m mounted from f3"
			args+=("$RUNDIR/mnt-$m")
			;;
		*/* | @*) refuse "a path in an argument: $a" ;;
		*) args+=("$a") ;;
		esac
	done
	if [ "$APPLY" = 0 ]; then say "+ timeout -k 10 $SECS python3 -B $RUNDIR/bin/$TOOL ${args[*]}"; return 0; fi
	pid=$(holder) || refuse "no live holder with $RUNDIR/mnt-a mounted from f3"
	[ "$(sha256sum "$RUNDIR/bin/$TOOL" | cut -d' ' -f1)" = "$SHA" ] || refuse "$RUNDIR/bin/$TOOL is not the reviewed file"
	exec nsenter --target "$pid" --mount -- timeout -k 10 "$SECS" python3 -B "$RUNDIR/bin/$TOOL" "${args[@]}" </dev/null
}

kernel() { timeout 60 journalctl -k -q --no-pager --utc -o short-iso "$@" </dev/null; }

mark() {
	local text t=0
	[[ $STEP =~ ^(watch|stop-workload)$ ]] || usage
	text="$MARK $RUN $STEP"
	say "+ $text >$KMSG"
	[ "$APPLY" = 1 ] || return 0
	kernel >/dev/null || fail 'the kernel log was not read: no mark was made'
	# A call that was cut may have written it: two marks would say nothing.
	if marked "$text"; then say "PASS mark $STEP: it is there already"; return 0; fi
	printf '%s\n' "$text" >>"$KMSG" || fail "$KMSG does not take a line"
	until marked "$text"; do
		[ "$t" -lt 10 ] || fail "the mark is not in journalctl -k after $t s"
		sleep 1
		t=$((t + 1))
	done
	say "PASS mark $STEP"
}
# journald names a line that a program wrote to /dev/kmsg "unknown" (seen on Rocky 9.9), an older one "kernel".
marked() { grep -Eq -- " (kernel|unknown): $1\$" <<<"$(kernel)"; }

# kernlog: the lines about NFS, tasks that hang, and the marks. The others are only
# counted: a firewall's lines hold addresses, and the evidence is public. "NFSD:" is
# an NFS server in this very host: no part of what the canary's client saw.
kernlog() {
	local all ours
	[[ $SINCE =~ ^[0-9]{9,11}$ ]] || usage
	all=$(kernel --since "@$SINCE") || fail 'the kernel log was not read'
	ours=$(grep -Ei "$KERNEL_LINES" <<<"$all" | grep -Eiv "$SERVER_LINES") || true
	[ -z "$ours" ] || say "$ours"
	say "LEFT OUT $(($(grep -c . <<<"$all") - $(grep -c . <<<"$ours"))) other lines"
	say 'END'
}
KERNEL_LINES="$MARK|nfs|rpc|lockd|not responding|hung_task|blocked for more than"
SERVER_LINES=' kernel: NFSD: '

main() {
	parse "$@"
	case $ACTION in
	status) status ;;
	check) check ;;
	kernlog) kernlog ;;
	smoke) smoke ;;
	stop | start | read-only | mark)
		[ "$APPLY" = 1 ] || say 'DRY RUN: nothing is changed (add --apply)'
		"${ACTION//-/_}"
		[ "$APPLY" = 1 ] || say "RESULT DRY RUN $ACTION: nothing was done"
		;;
	*) usage ;;
	esac
}

main "$@"
