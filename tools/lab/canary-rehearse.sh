#!/bin/bash
# canary-rehearse.sh (task yk5, for xk5 = CN9): the rehearsal of the canary's run
# sheet in two local VMs. docs/lab/Canary-rehearsal.md: the VMs, the hosts file,
# what differs from the lab and what a VM cannot show.
#
#   canary-rehearse.sh --hosts FILE --bin HOMELABFS [--work DIR] [--kill POINT[+SECONDS]] [--lost-write] [--no-c6]
#   canary-rehearse.sh --hosts FILE --bin HOMELABFS --dry-run      the hosts, the VMs and the steps; changes nothing
#
# It runs every block of docs/lab/Canary-run.md that is marked on=both, in the
# sheet's order and with the sheet's own words, against the REAL driver of a
# disposable copy of this checkout. `ssh` on PATH is canary_rehearse.py: it turns
# f3 and rocky.lan into the two VMs, and plays vm-bhyve, zrepl and f3's memory.
#
#   --kill POINT  ends the driver with SIGKILL, with all that it started here, once
#                 its journal has "intent POINT" (and SECONDS later); then the sheet's way back
#   --lost-write  damages the workload's ledger through the mount before the last
#                 check: check and evaluator must both say fail
#   --no-c6       without the 17 minutes of C6 (canary_c6.py)
#
# It refuses f0 to f3, every host that is not on the loopback, a FreeBSD that is
# no VM, and a VM with something of an earlier run. A step whose answer is not the
# sheet's ends it, and both VMs stay as they are.
#
# Exit status, and the last line: 0 "RESULT ALL STEPS PASS"; 4 "RESULT PASS WITH
# SKIPS: NAMES" (the steps that only the lab has: the normal end); 3 "RESULT DRY-RUN
# (...)"; 1 "RESULT FAIL AT NAME"; 2 refused.
set -uo pipefail

LAB=$(dirname "$(realpath "${BASH_SOURCE[0]}")")
REPO=$(realpath "$LAB/../..")
HOSTS='' BIN='' W='' POINT='' AFTER=0 LOST=0 C6=1 DRY=0
SKIPPED=() FAILED='' N=0 KILLED='' POWER_PID='' STEP_OUT=''
AGAIN_S=${REHEARSE_AGAIN_S:-15}      # between two tries of a step that may be repeated
BACK_S=${REHEARSE_BACK_S:-1800}      # for the way back after a kill
STEP_S=${REHEARSE_STEP_S:-5400}      # no step takes longer

usage() {
	sed -n '6,7p' "$0" >&2
	exit 2
}
say() { printf '%s %s\n' "$(date -u +%H:%M:%SZ)" "$*"; }
refuse() { echo "REFUSED $*" >&2; exit 2; }

arguments() {
	while [ $# -gt 0 ]; do
		case $1 in
		--hosts | --bin | --work | --kill)
			[ $# -ge 2 ] || usage
			case $1 in --hosts) HOSTS=$2 ;; --bin) BIN=$2 ;; --work) W=$2 ;; --kill) POINT=$2 ;; esac
			shift
			;;
		--lost-write) LOST=1 ;;
		--no-c6) C6=0 ;;
		--dry-run) DRY=1 ;;
		*) usage ;;
		esac
		shift
	done
	[ -n "$HOSTS" ] && [ -f "$BIN" ] || usage
	case $POINT in *+*) AFTER=${POINT##*+} POINT=${POINT%+*} ;; esac
	[[ $AFTER =~ ^[0-9]{1,4}$ && $POINT =~ ^[A-Za-z0-9\ -]*$ ]] || usage
	[ -z "$POINT" ] || [ "$LOST" = 0 ] || refuse "--kill and --lost-write: one at a time"
	HOSTS=$(realpath "$HOSTS") BIN=$(realpath "$BIN")
}

# --- the disposable copy -------------------------------------------------------------------

sheet() { python3 -B "$LAB/canary_sheet.py" "$1" "$REPO/docs/lab/Canary-run.md" "${@:2}"; }
helper() { python3 -B "$LAB/canary_rehearse.py" "$@"; }

make_work() {
	local d
	if [ -z "$W" ]; then W=$(mktemp -d "${TMPDIR:-/var/tmp}/canary-rehearsal.XXXXXX") || exit 1; fi
	mkdir -p "$W" && W=$(realpath "$W") && [ -z "$(ls -A "$W")" ] || refuse "$W is not an empty directory"
	mkdir "$W/bin" "$W/home" "$W/steps" "$W/checkout" || exit 1
	for d in tools docs; do cp -a "$REPO/$d" "$W/checkout/" || exit 1; done
	printf '#!/bin/sh\nexec python3 -B "%s" ssh "$@"\n' "$W/checkout/tools/lab/canary_rehearse.py" >"$W/bin/ssh"
	chmod 755 "$W/bin/ssh"
	echo 'no run yet' >"$W/home/.hfs-fence.lock"
	RUN=canary-$(date -u +%Y%m%d)-r901
	E=$W/checkout/docs/lab/results/$(date -u +%Y%m%d)-canary-r901
	export REHEARSE_HOSTS=$HOSTS REHEARSE_WORK=$W
	helper plant "$W/checkout" "$BIN" "$RUN" || exit 2
	printf 'step\tresult\tseconds\n' >"$W/steps.tsv"
}

# environment: what the driver finds in a step. Shortened: the wait for the snapshot
# job (there is none) and the plan's hours and pace (values.json).
environment() {
	export PATH=$W/bin:$PATH HOME=$W/home GUESTGATE_LOCK=$W/gate.lock CANARY_VALUES=$W/values.json
	export CANARY_SNAP_S=${CANARY_SNAP_S:-20} PYTHONDONTWRITEBYTECODE=1
}

power_on() {
	local i
	setsid python3 -B "$LAB/canary_rehearse.py" power >"$W/power.log" 2>&1 </dev/null &
	POWER_PID=$!
	for ((i = 0; i < 120; i++)); do
		! grep -q '^POWER ready' "$W/power.log" || return 0
		kill -0 "$POWER_PID" 2>/dev/null || break
		sleep 0.5
	done
	refuse "the power of the Rocky VM: $(tail -n 1 "$W/power.log")"
}

# --- the steps -----------------------------------------------------------------------------------

# script_of NAME TEXT: the block `name` with this run's values, then TEXT.
script_of() {
	local head
	head=$(sheet block name | sed "s|^RUN=[^ ]*|RUN=$RUN|; s|^BIN=.*|BIN='$BIN'|; s|^SUITE=.*|SUITE='$W/planted-suite.txt'|") || return 1
	N=$((N + 1))
	STEP_FILE=$W/steps/$(printf '%03d' "$N")-$1
	STEP_OUT=$STEP_FILE.out
	printf '%s\n%s\n' "$head" "$2" >"$STEP_FILE.sh"
}

# once [TTY]: the script runs in a session of its own. If its journal reaches the
# point of --kill, the whole session ends by SIGKILL. The status is in RC.
once() {
	local pid t0=$SECONDS run=(bash -uo pipefail "$STEP_FILE.sh")
	[ "${1:-0}" = 0 ] || run=(python3 -B "$LAB/canary_rehearse.py" tty "$RUN" "${run[@]}")
	(cd "$W/checkout" && environment && exec setsid "${run[@]}") >"$STEP_OUT" 2>&1 </dev/null &
	pid=$!
	while kill -0 "$pid" 2>/dev/null; do
		if [ -n "$POINT" ] && [ -z "$KILLED" ] && grep -q "^[^ ]* intent $POINT\$" "$E/journal" 2>/dev/null; then
			sleep "$AFTER"
			kill_session "$pid"
		fi
		[ $((SECONDS - t0)) -lt "$STEP_S" ] || { say "after $STEP_S s the step is ended here"; kill_session "$pid"; }
		sleep 0.2
	done
	wait "$pid"
	RC=$?
}
kill_session() {
	KILLED=$(tail -n 1 "$E/journal" 2>/dev/null)
	say "SIGKILL to the driver; its journal ends with: $KILLED"
	pkill -KILL -s "$1" || true
}

record() {
	printf '%s\t%s\t%s\n' "$1" "$2" "$3" >>"$W/steps.tsv"
	say "$2 $1 ($3 s)"
}

# step NAME: one block of the sheet; repeated for as long as its wait= says.
step() {
	local name=$1 t0=$SECONDS wait why
	wait=$(sheet wait "$name") && script_of "$name" "$(sheet block "$name")" || return 1
	while :; do
		once "$(sheet tty "$name")"
		[ -z "$KILLED" ] || return 0
		why=$(sheet good "$name" "$RUN" "$RC" "$STEP_OUT") && break
		[ $((SECONDS - t0)) -lt "$wait" ] || { failed "$name" "$t0" "$why"; return 1; }
		sleep "$AGAIN_S"
	done
	record "$name" PASS $((SECONDS - t0))
}
failed() {
	record "$1" FAIL $((SECONDS - $2))
	say "  $3 ($STEP_OUT)"
	FAILED=${FAILED:-$1}
}
# want NAME TEXT STATUS LAST: a step that the sheet has no block for.
want() {
	local t0=$SECONDS
	script_of "$1" "$2" && once 0
	# shellcheck disable=SC2053 # LAST is a pattern
	if [[ " $3 " == *" $RC "* ]] && [[ $(grep . "$STEP_OUT" | tail -n 1) == $4 ]]; then record "$1" PASS $((SECONDS - t0)); return 0; fi
	failed "$1" "$t0" "status $RC, last line: $(tail -n 1 "$STEP_OUT")"
	return 1
}

# --- what only the rehearsal does ----------------------------------------------------------------

# The mount's calls before and after the first part of the smoke (C6).
calls_now() { want "$1" 'client mountstats' 0 '*'; }

# c6: a budget that is passed over is a finding, not the end: the steps go on.
c6() {
	want c6 "python3 -B tools/lab/canary_c6.py run $RUN '$W/c6'" 0 'RESULT {*' && return 0
	say "  C6 did not come out as planned; the sheet goes on"
}

# lost_write: 8 bytes in the middle of the ledger, through the mount.
lost_write() {
	# shellcheck disable=SC2016 # the step's bash and Rocky's expand it
	want lost-write 'rocky "nsenter --target \$(cat $R/holder.pid) --mount -- python3 -c '"'"'
import os, sys
fd = os.open(sys.argv[1], os.O_RDWR)
os.pwrite(fd, b\"DAMAGED!\", os.fstat(fd).st_size // 2)
os.fsync(fd)
print(\"DAMAGED\")'"'"' $R/mnt-a/canary/ledger" </dev/null' 0 DAMAGED
}
# After it the last check must say fail, and the evaluator FAIL.
damaged_step() {
	case $1 in
	check-final) want check-final "$(sheet block check-final)" 1 'RESULT {*"verdict": "fail"*' ;;
	evaluate) want evaluate "$(sheet block evaluate)" 1 '*' ;;
	*) step "$1" ;;
	esac
}

before_step() {
	case $1 in
	smoke-before) calls_now smoke-calls-0 ;;
	remount) [ "$LOST" = 0 ] || lost_write ;;
	esac
}
after_step() {
	case $1 in
	smoke-before) calls_now smoke-calls-1 ;;
	smoke-clear) [ "$C6" = 0 ] || c6 ;;
	esac
}

# --- the way back after a kill ---------------------------------------------------------------------

rocky_open() {
	grep -q '^[^ ]* intent rocky-stopped$' "$E/journal" && ! grep -Eq '^[^ ]* (result rocky-started rc=0|rocky-seen-running)$' "$E/journal"
}
# repeated NAME LAST...: one block until its last line begins with one of LAST.
repeated() {
	local name=$1 t0=$SECONDS last l
	shift
	script_of "$name" "$(sheet block "$name")" || return 1
	while [ $((SECONDS - t0)) -lt "$BACK_S" ]; do
		once 0
		last=$(grep . "$STEP_OUT" | tail -n 1)
		cp "$STEP_OUT" "$STEP_OUT.$((SECONDS - t0))"
		for l; do
			if [[ $last == "$l"* ]]; then record "$name" PASS $((SECONDS - t0)); BACK=$l; return 0; fi
		done
		sleep "$AGAIN_S"
	done
	failed "$name" "$t0" "the way back did not end within $BACK_S s: $last"
	return 1
}
way_back() {
	local name end=('RESULT KEPT cleanup')
	record "kill at $POINT" DONE 0
	if rocky_open; then repeated rocky-back "RESULT ROCKY IS BACK fail F3 $RUN" || return; fi
	# Before the first daemon nothing may be kept; after it the volume is.
	if ! grep -q '^[^ ]* intent daemon$' "$E/journal"; then end=('RESULT PASS cleanup'); fi
	repeated cleanup "${end[@]}" || return
	if [ "$BACK" = 'RESULT KEPT cleanup' ]; then step kept || return; fi
	for name in owed-after state-after left-f3 left-rocky; do step "$name" || return; done
}

# --- the whole --------------------------------------------------------------------------------------------

all_steps() {
	local name on why
	while read -r name on why <&3; do
		case $on in
		bad) continue ;;
		lab)
			record "$name" SKIP 0
			say "  only on the lab: $why"
			SKIPPED+=("$name")
			continue
			;;
		esac
		before_step "$name" || return
		if [ "$LOST" = 1 ]; then damaged_step "$name" || return; else step "$name" || return; fi
		if [ -n "$KILLED" ]; then way_back; return; fi
		after_step "$name" || return
	done 3< <(sheet steps)
	[ -z "$POINT" ] || { failed "kill at $POINT" "$SECONDS" "no step's journal had 'intent $POINT'"; return 1; }
}

summary() {
	python3 -c '
import json, sys
rows = [l.rstrip("\n").split("\t") for l in open(sys.argv[1] + "/steps.tsv")][1:]
json.dump({"run": sys.argv[2], "result": sys.argv[3], "kill": sys.argv[4], "steps": [{"name": n, "result": r, "seconds": int(s)} for n, r, s in rows]},
          open(sys.argv[1] + "/summary.json", "w"), indent=1)' "$W" "$RUN" "$1" "$POINT"
}

finish() {
	: >"$W/power.stop"
	wait "$POWER_PID" 2>/dev/null
	if [ -n "$FAILED" ]; then
		summary FAIL
		say "The VMs stay as they are. The run's folder: $E; the calls that were played: $W/played.log"
		say "RESULT FAIL AT $FAILED"
		exit 1
	fi
	if [ ${#SKIPPED[@]} = 0 ]; then summary PASS; say 'RESULT ALL STEPS PASS'; exit 0; fi
	summary 'PASS WITH SKIPS'
	say "RESULT PASS WITH SKIPS: ${SKIPPED[*]}"
	exit 4
}

main() {
	arguments "$@"
	export REHEARSE_HOSTS=$HOSTS REHEARSE_WORK=${W:-/nonexistent}
	helper hosts && helper look || exit
	if [ "$DRY" = 1 ]; then
		sheet steps | awk '$2 != "bad" {print $1 ($2 == "lab" ? "(SKIP)" : "")}'
		say 'RESULT DRY-RUN (the two VMs were only read; nothing was changed)'
		exit 3
	fi
	make_work
	say "run $RUN in $W"
	power_on
	all_steps || FAILED=${FAILED:-unknown}
	finish
}

if [ "${BASH_SOURCE[0]}" = "$0" ]; then main "$@"; fi
