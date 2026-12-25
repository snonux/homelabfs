#!/bin/bash
# canary-load.sh (task wk5, CN8 of docs/design/Canary-plan.md): the canary's
# paced workload on Rocky: what it does now, its clean stop, its start, a check.
# docs/design/Canary-plan/07-failures.md, "The workload's names".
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
# Actions (stop and start: a dry run unless --apply):
#   status       read-only; its lines are below, "LOAD END" is the last
#   stop         `systemctl stop`: SIGTERM, and the client ends after its round. Never
#                SIGKILL from here: a unit that does not end within STOP_S is said (1)
#   start --first|--resume --pace S --max-seconds S --py-sha S
#                the unit; done when the log has the new lifetime's START
#   check        canary-client.py check in the namespace: its output and nothing else
#
# status prints: UNIT active|inactive|STATE; LIVES n (outputs); LOG yes|no; INTENT n TIME
# and ENDED n TIME (the newest begun and the newest whole round, "0 0" for none; the
# client's clock, whole seconds, INTENT rounded down and ENDED up); OPEN yes|no (a round
# is under way or was cut); ERRORS n (ERR, RERR, BAD and FAILED lines); STARTS n; NOW TIME.
# Exit status: 0 done, 1 failed, 2 refused or usage; check: the client's own.
set -uo pipefail

ROOT=
PROC=$ROOT/proc
STOP_S=150  # below the driver's limit of a call (180 s)
START_S=20
UNIT_STOP_S=900 # the unit's own patience: longer than one call may wait on a hard mount

ACTION='' RUN='' APPLY=0 HOW='' PACE='' MAX='' SHA=''

usage() {
	echo 'Usage: canary-load.sh {status|stop|start|check} --run canary-YYYYMMDD-rN [--first|--resume --pace S --max-seconds S --py-sha S] [--apply]' >&2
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
		--run | --pace | --max-seconds | --py-sha)
			[ $# -ge 2 ] || usage
			case $1 in --run) RUN=$2 ;; --pace) PACE=$2 ;; --max-seconds) MAX=$2 ;; --py-sha) SHA=$2 ;; esac
			shift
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

# holder: the PID of the live holder of the run's namespace, with the volume mounted in it.
holder() {
	local pid
	pid=$(cat "$RUNDIR/holder.pid" 2>/dev/null) && [[ $pid =~ ^[0-9]+$ ]] || return 1
	tr '\0' ' ' <"$PROC/$pid/cmdline" 2>/dev/null | grep -q -- '--who=hfs-nfs7' || return 1
	awk -v d="$RUNDIR/mnt-a" '$5 == d {for (i = 6; i < NF; i++) if ($i == "-") break; if ($(i + 1) ~ /^nfs4?$/ && index($(i + 2), "172.31.254.1:") == 1) f = 1} END {exit !f}' "$PROC/$pid/mountinfo" 2>/dev/null || return 1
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
	args=(python3 "$PY" paced "$HOW" --dir "$DIR" --log "$LOG" --seed "$RUN" --rounds 300 --interval "$PACE" --max-seconds "$MAX" --read-only-flag "$W/read-only")
	say "+ systemd-run --unit=$UNIT --collect: nsenter into $pid: ${args[*]} >$out"
	[ "$APPLY" = 1 ] || return 0
	(umask 077 && mkdir -p "$W") || fail "$W cannot be made"
	[ "$HOW" != --first ] || nsenter --target "$pid" --mount -- mkdir -p -m 0700 "$DIR" || fail "$DIR cannot be made"
	before=$(log_facts | sed -n 's/^STARTS //p')
	# shellcheck disable=SC2016 # the unit's sh expands them
	systemd-run --unit="$UNIT" --collect --property=TimeoutStopSec="$UNIT_STOP_S" --property=RuntimeMaxSec="$((MAX + 1800))" \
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
	exec nsenter --target "$pid" --mount -- timeout 150 python3 "$PY" check --dir "$DIR" --log "$LOG" --seed "$RUN" </dev/null
}

main() {
	parse "$@"
	case $ACTION in
	status) status ;;
	check) check ;;
	stop | start)
		[ "$APPLY" = 1 ] || say 'DRY RUN: nothing is changed (add --apply)'
		"$ACTION"
		[ "$APPLY" = 1 ] || say "RESULT DRY RUN $ACTION: nothing was done"
		;;
	*) usage ;;
	esac
}

main "$@"
