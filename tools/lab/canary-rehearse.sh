#!/bin/bash
# canary-rehearse.sh (task yk5, for xk5 = CN9): the rehearsal of the canary's run
# sheet in two local VMs. docs/lab/Canary-rehearsal.md: the VMs, the hosts file,
# what differs from the lab and what a VM cannot show.
#
#   canary-rehearse.sh --hosts FILE --bin HOMELABFS [--work DIR] [--kill POINT[+SECONDS] | --lost-write | --c6]
#   canary-rehearse.sh --hosts FILE --bin HOMELABFS --day --i-may-stay-on [--suite RECORD] [--work DIR]
#   canary-rehearse.sh --hosts FILE --bin HOMELABFS --dry-run      the hosts, the VMs and the steps; changes nothing
#   canary-rehearse.sh --after DIR [--hosts FILE]                  what became of a run whose script is gone
#
# It runs every block of docs/lab/Canary-run.md that is marked on=both, in the
# sheet's order and with the sheet's own words, against the REAL driver of a
# disposable copy of this checkout. `ssh` on PATH is canary_rehearse.py: it turns
# f3 and rocky.lan into the two VMs, and plays vm-bhyve, zrepl and f3's memory.
#
#   --day         "24 hours on the laptop pair" (docs/design/Canary-plan/09-laptop-pair.md):
#                 the plan's own times. NOT the canary on f3. Its owner agrees to a laptop that
#                 stays on for 26 hours with --i-may-stay-on; without that word it does not run
#   --suite       the full suite's record for the program's commit; without it one is planted
#   --kill POINT  ends the driver with SIGKILL, with all that it started here, once
#                 its journal has "intent POINT" (and SECONDS later); then the sheet's way back
#   --lost-write  damages the workload's ledger through the mount before unload:
#                 its last check and the verdict must both say fail
#   --c6          a run of its own: the sheet up to `watch`, then the 17 minutes of
#                 C6 (canary_c6.py) in the place of the workload, then the way back
#
# It runs in a network that has the loopback and nothing else (canary-pair-net.sh),
# and refuses any other:
#   --f3-can-be-reached   runs beside other links or routes all the same. Then only
#                         `ssh` on PATH stands between a step and the REAL f3, which is production
#
# It refuses f0 to f3, every host that is not on the loopback, a FreeBSD that is
# no VM, and a VM with something of an earlier run. A step whose answer is not the
# sheet's ends it, and both VMs stay as they are.
#
# Exit status, and the last line: 0 "RESULT ALL STEPS PASS"; 4 "RESULT PASS WITH
# SKIPS: NAMES" (the steps that only the lab has: the normal end); 3 "RESULT DRY-RUN
# (...)"; 1 "RESULT FAIL AT NAME"; 2 refused; 5 "RESULT INTERRUPTED WHY": the laptop slept,
# stood still, was restarted or had its clock moved: no FAIL of HomelabFS and never a PASS.
set -uo pipefail

LAB=$(dirname "$(realpath "${BASH_SOURCE[0]}")")
REPO=$(realpath "$LAB/../..")
HOSTS='' BIN='' W='' POINT='' AFTER=0 LOST=0 C6=0 DRY=0 DAY=0 STAY=0 SUITE='' OLD='' OPEN=0
SKIPPED=() FAILED='' N=0 KILLED='' NOW=0 POWER_PID='' STEP_OUT='' PAIR_PID='' FAILED_AT='' T0=0
AGAIN_S=${REHEARSE_AGAIN_S:-15}      # between two tries of a step that may be repeated
BACK_S=${REHEARSE_BACK_S:-1800}      # for the way back after a kill
STEP_S=${REHEARSE_STEP_S:-5400}      # no step takes longer
HOUR_S=${REHEARSE_HOUR_S:-3600}      # an hour of --day; shorter only in the tests

usage() {
	sed -n '6,9p' "$0" >&2
	exit 2
}
say() { printf '%s %s\n' "$(date -u +%H:%M:%SZ)" "$*"; }
refuse() { echo "REFUSED $*" >&2; exit 2; }

arguments() {
	while [ $# -gt 0 ]; do
		case $1 in
		--hosts | --bin | --work | --kill | --suite | --after)
			[ $# -ge 2 ] || usage
			case $1 in --hosts) HOSTS=$2 ;; --bin) BIN=$2 ;; --work) W=$2 ;; --kill) POINT=$2 ;; --suite) SUITE=$2 ;; --after) OLD=$2 ;; esac
			shift
			;;
		--lost-write) LOST=1 ;;
		--c6) C6=1 ;;
		--dry-run) DRY=1 ;;
		--day) DAY=1 ;;
		--i-may-stay-on) STAY=1 ;;
		--f3-can-be-reached) OPEN=1 ;;
		*) usage ;;
		esac
		shift
	done
	if [ -n "$OLD" ]; then
		[ -z "$BIN$W$POINT$SUITE" ] && [ -d "$OLD" ] || usage
		OLD=$(realpath "$OLD")
		return 0
	fi
	[ -n "$HOSTS" ] && [ -f "$BIN" ] || usage
	case $POINT in *+*) AFTER=${POINT##*+} POINT=${POINT%+*} ;; esac
	[[ $AFTER =~ ^[0-9]{1,4}$ && $POINT =~ ^[A-Za-z0-9\ -]*$ ]] || usage
	[ $((LOST + C6 + (${#POINT} > 0))) -le 1 ] || refuse "--kill, --lost-write and --c6: one at a time"
	if [ "$DAY" = 1 ]; then
		[ "$STAY" = 1 ] || [ "$DRY" = 1 ] || refuse "--day: 26 hours, in which this laptop stays on, awake and at its power. Its owner says so with --i-may-stay-on"
		[ -z "$POINT" ] && [ "$LOST$C6" = 00 ] || refuse "--day: --kill, --lost-write and --c6 belong to the rehearsal"
	fi
	if [ -n "$SUITE" ]; then [ -f "$SUITE" ] || usage; SUITE=$(realpath "$SUITE"); fi
	HOSTS=$(realpath "$HOSTS") BIN=$(realpath "$BIN")
}

# alone: the loopback is all there is, so no `ssh`, whichever it is, gets to the lab.
# But one way is no network: the socket file of a connection that is open already.
alone() {
	local links routes name
	if [ "$OPEN" = 1 ]; then say 'WARNING --f3-can-be-reached: this network is not the loopback alone'; return 0; fi
	links=$(ip -o link show) && routes=$(ip route show table all) && [[ $links == *' lo: '* ]] || refuse 'the links and routes of this machine were not read (ip)'
	routes+=$'\n'$(ip -6 route show table all 2>/dev/null)
	links=$(awk '$2 != "lo:" {print $2}' <<<"$links") routes=$(grep . <<<"$routes" | grep -Ev '(^| )dev lo( |$)')
	[ -z "$links$routes" ] || refuse "there is more than the loopback here ($(printf '%s ' "$links" "$routes" | tr '\n' ' ' | cut -c1-120)): the real f3 could be reached. Run it and both VMs in one tools/lab/canary-pair-net.sh"
	for name in f3 root@rocky.lan; do
		! timeout -k 5 20 ssh -O check -o BatchMode=yes "$name" >/dev/null 2>&1 </dev/null ||
			refuse "an open connection to $name (ControlMaster) leads out of this network: ssh -O exit $name"
	done
}

# --- the disposable copy -------------------------------------------------------------------

sheet() { python3 -B "$LAB/canary_sheet.py" "$1" "$REPO/docs/lab/Canary-run.md" "${@:2}"; }
helper() { python3 -B "$LAB/canary_rehearse.py" "$@"; }
# No PYTHONPATH for what watches the clocks or switches a VM: nothing may stand before Python's own time.
pair() { env -u PYTHONPATH python3 -B "$LAB/canary_pair.py" "$@"; }

make_work() {
	local d
	if [ -z "$W" ]; then W=$(mktemp -d "${TMPDIR:-/var/tmp}/canary-rehearsal.XXXXXX") || exit 1; fi
	mkdir -p "$W" && W=$(realpath "$W") && [ -z "$(ls -A "$W")" ] || refuse "$W is not an empty directory"
	[[ $W =~ ^[A-Za-z0-9/._+-]+$ ]] || refuse "$W: a work directory has only letters, digits and / . _ + - in its name, for it stands on PATH"
	mkdir "$W/bin" "$W/home" "$W/steps" "$W/pair" "$W/checkout" || exit 1
	for d in tools docs; do cp -a "$REPO/$d" "$W/checkout/" || exit 1; done
	printf '#!/bin/sh\nexec python3 -B "%s" ssh "$@"\n' "$W/checkout/tools/lab/canary_rehearse.py" >"$W/bin/ssh"
	chmod 755 "$W/bin/ssh"
	echo 'no run yet' >"$W/home/.hfs-fence.lock"
	d=$(date -u +%Y%m%d)-canary-r9$([ "$DAY" = 1 ] && echo 24 || echo 01)
	RUN=canary-${d/canary-/} E=$W/checkout/docs/lab/results/$d
	export REHEARSE_HOSTS=$HOSTS REHEARSE_WORK=$W REHEARSE_DAY=$DAY REHEARSE_SUITE=$SUITE
	LAB=$W/checkout/tools/lab REPO=$W/checkout # from here on nothing of the live checkout, which may change in a day
	helper plant "$W/checkout" "$BIN" "$RUN" || exit 2
	printf 'step\tresult\tseconds\n' >"$W/steps.tsv"
}

# environment: what the driver finds in a step. Shortened: the wait for the snapshot
# job (there is none) and the plan's hours and pace (values.json). BASH_ENV could
# set another PATH in each bash of the driver.
environment() {
	unset BASH_ENV ENV
	export PATH=$W/bin:$PATH HOME=$W/home GUESTGATE_LOCK=$W/gate.lock CANARY_VALUES=$W/values.json
	export CANARY_SNAP_S=${CANARY_SNAP_S:-20} PYTHONDONTWRITEBYTECODE=1
	only_the_vms
}
# only_the_vms: `ssh` in a step is the stand-in. An entry of PATH that cannot be used is
# passed over in silence, and the next ssh knows the real f3. It is asked before each step,
# as the driver calls it: by a bash, and by `timeout`. The real ssh only refuses the word.
only_the_vms() {
	local by_bash by_timeout
	by_bash=$(bash -uo pipefail -c 'ssh --who' 2>/dev/null </dev/null)
	by_timeout=$(timeout -k 5 100 ssh --who 2>/dev/null </dev/null)
	[ "$by_bash" = "STAND-IN $W" ] && [ "$by_timeout" = "STAND-IN $W" ] ||
		refuse "ssh in a step is not the rehearsal's own (PATH, a noexec file system, a function): it could reach the real f3. The step did not begin"
}

power_on() {
	local i
	: >"$W/power.log"
	setsid env -u PYTHONPATH python3 -B "$LAB/canary_rehearse.py" power >"$W/power.log" 2>&1 </dev/null &
	POWER_PID=$!
	for ((i = 0; i < 120; i++)); do
		! grep -q '^POWER ready' "$W/power.log" || return 0
		kill -0 "$POWER_PID" 2>/dev/null || break
		sleep 0.5
	done
	refuse "the power of the Rocky VM: $(tail -n 1 "$W/power.log")"
}

# watch_pair: the clocks of the laptop and of both VMs, for as long as the run lasts.
watch_pair() {
	local i
	: >"$W/pair/log"
	setsid env -u PYTHONPATH python3 -B "$LAB/canary_pair.py" watch "$E/journal" >"$W/pair/log" 2>&1 </dev/null &
	PAIR_PID=$!
	for ((i = 0; i < 120; i++)); do
		! grep -q '^PAIR watched' "$W/pair/log" || return 0
		kill -0 "$PAIR_PID" 2>/dev/null || break
		sleep 0.5
	done
	refuse "the clocks are not watched: $(tail -n 1 "$W/pair/log")"
}
interrupted() { [ -e "$W/pair/interrupted" ]; }

# --- the steps -----------------------------------------------------------------------------------

# script_of NAME TEXT: the block `name` with this run's values, then TEXT.
script_of() {
	local head
	head=$(sheet block name | sed "s|^RUN=[^ ]*|RUN=$RUN|; s|^BIN=.*|BIN='$BIN'|; s|^SUITE=.*|SUITE='$W/suite.txt'|") || return 1
	N=$((N + 1))
	STEP_FILE=$W/steps/$(printf '%03d' "$N")-$1
	STEP_OUT=$STEP_FILE.out
	printf '%s\n%s\n' "$head" "$2" >"$STEP_FILE.sh"
}

# once [TTY]: the script runs in a session of its own. If its journal reaches the
# point of --kill, the whole session ends by SIGKILL. The status is in RC; NOW is 1
# if this very step was killed.
once() {
	local pid t0=$SECONDS run=(bash -uo pipefail "$STEP_FILE.sh")
	[ "${1:-0}" = 0 ] || run=(python3 -B "$LAB/canary_rehearse.py" tty "$RUN" "${run[@]}")
	(cd "$W/checkout" && environment && exec setsid "${run[@]}") >"$STEP_OUT" 2>&1 </dev/null &
	pid=$! NOW=0
	while kill -0 "$pid" 2>/dev/null; do
		if [ -n "$POINT" ] && [ -z "$KILLED" ] && grep -q "^[^ ]* intent $POINT\$" "$E/journal" 2>/dev/null; then
			sleep "$AFTER"
			NOW=1 KILLED=$(tail -n 1 "$E/journal")
			say "SIGKILL to the driver; its journal ends with: $KILLED"
			kill_session "$pid"
		fi
		[ $((SECONDS - t0)) -lt "$STEP_S" ] || { say "after $STEP_S s the step is ended here"; kill_session "$pid"; }
		sleep 0.2
	done
	wait "$pid"
	RC=$?
}
kill_session() { pkill -KILL -s "$1" || true; }

record() {
	printf '%s\t%s\t%s\n' "$1" "$2" "$3" >>"$W/steps.tsv"
	say "$2 $1 ($3 s)"
}

# step NAME: one block of the sheet; repeated for as long as its wait= says, and
# only after an answer that its again= names.
step() {
	local name=$1 t0=$SECONDS wait why rc
	wait=$(sheet wait "$name") && script_of "$name" "$(sheet block "$name")" || return 1
	while :; do
		once "$(sheet tty "$name")"
		[ "$NOW" = 0 ] || return 0
		rc=0
		why=$(sheet good "$name" "$RUN" "$RC" "$STEP_OUT") || rc=$?
		[ "$rc" != 0 ] || break
		[ "$rc" = 1 ] && ! interrupted && [ $((SECONDS - t0)) -lt "$wait" ] || { failed "$name" "$t0" "$why"; return 1; }
		[ -z "$(sheet again "$name")" ] || say "  $why: the sheet tries again ($STEP_OUT)"
		sleep "$AGAIN_S"
	done
	record "$name" PASS $((SECONDS - t0))
}
failed() {
	record "$1" FAIL $((SECONDS - $2))
	say "  $3 ($STEP_OUT)"
	[ -n "$FAILED" ] || { FAILED=$1; read -r FAILED_AT _ </proc/uptime; }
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

# c6: under the watcher, on a mount of its own, which cleanup takes back. A budget
# that is passed over is a finding, not the end: the way back follows.
c6() {
	# shellcheck disable=SC2016 # the step's bash expands it
	want c6-mount 'client ns-up --py-sha "$(sha256sum "$COPIES/nfs7-client.py" | cut -d" " -f1)" --apply && client mount --mnt a --profile p2 --apply' 0 'PASS mount *' || return
	want c6 "python3 -B tools/lab/canary_c6.py run $RUN '$W/c6'" 0 'RESULT {*' || say "  C6 did not come out as planned; the way back follows"
	back_again
}

# lost_write: 8 bytes in the middle of the ledger, through the mount.
lost_write() {
	# shellcheck disable=SC2016 # the step's bash and Rocky's expand it
	want lost-write 'D=/var/tmp/hfs-nfs7-$RUN; rocky "nsenter --target \$(cat $D/holder.pid) --mount -- python3 -c '"'"'
import os, sys
fd = os.open(sys.argv[1], os.O_RDWR)
os.pwrite(fd, b\"DAMAGED!\", os.fstat(fd).st_size // 2)
os.fsync(fd)
print(\"DAMAGED\")'"'"' $D/mnt-a/canary/ledger" </dev/null' 0 DAMAGED
}
# After it the last check must say fail, the volume stays, and the verdict is FAIL.
damaged_step() {
	case $1 in
	unload) want unload "$(sheet block unload)" 1 'RESULT FAILED unload*the last check of the ledger says fail*' ;;
	cleanup) want cleanup "$(sheet block cleanup)" 1 'RESULT KEPT cleanup*' && step kept ;;
	verdict) want verdict "$(sheet block verdict)" 1 "RESULT VERDICT FAIL $RUN*" ;;
	*) step "$1" ;;
	esac
}

# --- the 24 hours -----------------------------------------------------------------------------------

# hold NAME: before some steps --day waits for their time after T0 (the sheet's "The times"),
# with a look every hour. A look that is not known is asked again, as the sheet says.
hold() {
	local at next=$(($(date +%s) + HOUR_S))
	[ "$DAY" = 1 ] || return 0
	case $1 in F1-dry) at=1260 ;; F2-dry) at=1290 ;; F3-dry) at=1320 ;; unload-dry) at=1442 ;; *) return 0 ;; esac
	say "$1 waits for T0 + $((at / 60)):$(printf %02d $((at % 60)))"
	at=$((T0 + at * HOUR_S / 60))
	while [ "$(date +%s)" -lt "$at" ] && ! interrupted; do
		if [ "$(date +%s)" -ge "$next" ]; then
			look_again || return
			next=$(($(date +%s) + HOUR_S))
		fi
		sleep 5
	done
}
look_again() {
	local i why t0=$SECONDS
	for i in 1 2 3; do
		script_of look "$(sheet block look)" && once 0
		why=$(sheet good look "$RUN" "$RC" "$STEP_OUT") && { record look PASS $((SECONDS - t0)); return 0; }
		! interrupted || break
		sleep "$AGAIN_S"
	done
	failed look "$t0" "$i times: $why"
	return 1
}

# about: into the run's own folder, so that nobody takes it for the canary on f3.
about() {
	local what='A rehearsal' suite='the record given with --suite'
	[ "$DAY" = 0 ] || what='24 hours on the laptop pair'
	[ -n "$SUITE" ] || suite='**planted**, no suite ran'
	cat >"$E/README.md" <<-EOF
		# $what: $RUN

		**This is not the canary on f3, and task \`zk5\` stays open.** Two local VMs played f3 and Rocky; where a file
		here names f3, it is the FreeBSD VM. What is played and what stays unproved:
		docs/design/Canary-plan/09-laptop-pair.md.

		- The full suite (B4): $suite.
		- The guest gate (B6): **planted**, no gate ran with this program.
	EOF
}

before_step() {
	hold "$1" || return
	if [ "$1$LOST" = unload1 ]; then lost_write; fi
}
after_step() {
	case $1 in
	plan) about ;;
	watch) T0=$(date +%s) ;;
	esac
}

# --- the way back ---------------------------------------------------------------------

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
# back_again: cleanup until it ends, then what the sheet has behind it. Before the
# first daemon nothing may be kept. After it the volume is, but if the verdict was
# PASS before the kill (a kill in cleanup itself).
back_again() {
	local name end=('RESULT KEPT cleanup')
	if ! grep -Eq '^[^ ]* intent (smoke-)?daemon$' "$E/journal"; then end=('RESULT PASS cleanup')
	elif grep -q '^[^ ]* result take rc=0$' "$E/journal"; then end+=('RESULT PASS cleanup'); fi
	repeated cleanup "${end[@]}" || return
	if [ "$BACK" = 'RESULT KEPT cleanup' ]; then
		step kept && want verdict "$(sheet block verdict)" 1 "RESULT VERDICT @(INCONCLUSIVE|FAIL) $RUN*" || return
	fi
	for name in owed-after state-after left-f3 left-rocky; do step "$name" || return; done
}
way_back() {
	record "kill at $POINT" DONE 0
	if rocky_open; then repeated rocky-back "RESULT ROCKY IS BACK fail F3 $RUN" || return; fi
	back_again
}

# --- the whole --------------------------------------------------------------------------------------------

all_steps() {
	local name on why list
	list=$(sheet steps) && [ -n "$list" ] || { failed 'the sheet' "$SECONDS" 'no list of steps came from it'; return 1; }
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
		! interrupted || return 0
		before_step "$name" || return
		! interrupted || return 0
		if [ "$LOST" = 1 ]; then damaged_step "$name" || return; else step "$name" || return; fi
		if [ -n "$KILLED" ]; then way_back; return; fi
		after_step "$name" || return
		if [ "$name$C6" = watch1 ]; then c6; return; fi
	done 3<<<"$list"
	[ -z "$POINT" ] || { failed "kill at $POINT" "$SECONDS" "no step's journal had 'intent $POINT'"; return 1; }
}
# at_its_end: the last look at both hosts, and a verdict; a run that was killed may have
# ended before there was anything to judge, or after it.
at_its_end() {
	awk -F '\t' '$2 == "PASS" {good[$1] = 1} END {exit !(good["left-f3"] && good["left-rocky"] && (good["verdict"] || killed))}' killed="${KILLED:+1}" "$W/steps.tsv"
}

summary() {
	python3 -c '
import json, sys
rows = [l.rstrip("\n").split("\t") for l in open(sys.argv[1] + "/steps.tsv")][1:]
json.dump({"run": sys.argv[2], "result": sys.argv[3], "kill": sys.argv[4], "steps": [{"name": n, "result": r, "seconds": int(s)} for n, r, s in rows]},
          open(sys.argv[1] + "/summary.json", "w"), indent=1)' "$W" "$RUN" "$1" "$POINT"
}

# interruption: the last word on a run whose laptop did not run through. The VMs stay.
interruption() {
	pair keep "$RUN"
	summary INTERRUPTED
	if grep -rlE '"verdict": "fail"' "$E/failures" "$E/workload" 2>/dev/null; then say 'LOOK FIRST: a check in the file above said fail. An interruption may lose no acknowledged write'; fi
	say "Kept: $W. To begin again: both VMs back to their snapshots, then the same command (Canary-plan/09-laptop-pair.md)"
	say "RESULT $1"
	exit 5
}

finish() {
	local ran
	: >"$W/power.stop"
	: >"$W/pair/stop"
	wait "$POWER_PID" "$PAIR_PID" 2>/dev/null
	ran=$(pair judge ${FAILED_AT:+"$FAILED_AT"})
	[ ! -s "$W/pair/notes" ] || sed 's/^/NOTE /' "$W/pair/notes"
	case $ran in
	CLEAN) ;;
	'BEFORE '*) say "The step failed before this: ${ran#BEFORE }" ;;
	'INTERRUPTED '*) interruption "$ran" ;;
	'UNREAD '*) # silence may be HomelabFS itself: it excuses no failed step, and is no good end
		[ -n "$FAILED" ] || interruption "INTERRUPTED ${ran#UNREAD }"
		say "NOTE ${ran#UNREAD }"
		;;
	*) interruption "INTERRUPTED the clocks were not judged: $ran" ;;
	esac
	[ "$DAY" = 0 ] || say '24 hours on the laptop pair: not the canary on f3; zk5 stays open'
	[ -n "$FAILED" ] || at_its_end || failed 'the end' "$SECONDS" 'no verdict, or no last look at both hosts, among the steps'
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

# what_became DIR: the script is gone, by a restart, a loss of power or a kill.
what_became() {
	local ran run
	export REHEARSE_WORK=$1 REHEARSE_HOSTS=$HOSTS
	ran=$(pair after) || exit 2
	run=$(basename "$(find "$1/checkout/docs/lab/results" -maxdepth 1 -name '*-canary-r9??' | head -n 1)")
	if [ -n "$HOSTS" ] && [[ $run =~ ^([0-9]{8})-canary-(r9[0-9]{2})$ ]]; then pair keep "canary-${BASH_REMATCH[1]}-${BASH_REMATCH[2]}"; fi
	say "RESULT $ran"
	[[ $ran == ENDED* ]] || exit 5
	exit 0
}

# awake: the same command again, below a sleep inhibitor that ends with it.
awake() {
	[ -z "${HFS_PAIR_INHIBITED:-}" ] || return 0
	command -v systemd-inhibit >/dev/null || refuse "no systemd-inhibit: this machine may fall asleep in the run"
	HFS_PAIR_INHIBITED=1 exec systemd-inhibit --what=sleep:idle:handle-lid-switch --mode=block --who=canary-rehearse \
		--why='HomelabFS: a run on two local VMs' bash "$0" "$@"
}

main() {
	arguments "$@"
	[ -n "$OLD" ] && [ -z "$HOSTS" ] || alone
	[ -z "$OLD" ] || what_became "$OLD"
	[ "$DRY" = 1 ] || awake "$@"
	export REHEARSE_HOSTS=$HOSTS REHEARSE_WORK=${W:-/nonexistent}
	helper hosts && helper look || exit
	if [ "$DRY" = 1 ]; then
		sheet steps | awk '$2 != "bad" {print $1 ($2 == "lab" ? "(SKIP)" : "")}'
		say 'RESULT DRY-RUN (the two VMs were only read; nothing was changed)'
		exit 3
	fi
	REHEARSE_WORK=$(dirname "${W:-${TMPDIR:-/var/tmp}/new}") pair before || exit
	make_work
	(environment) || exit 2
	say "run $RUN in $W"
	power_on
	watch_pair
	all_steps || FAILED=${FAILED:-unknown}
	finish
}

if [ "${BASH_SOURCE[0]}" = "$0" ]; then main "$@"; fi
