# shellcheck shell=bash
# canary-failsteps.sh (task wk5, CN8 of docs/design/Canary-plan.md): the driver's
# planned failures, `fail F1|F2|F3`. Sourced by canary-window.sh after
# canary-watchsteps.sh. The rules, the order of each step and the way back from
# every point: docs/design/Canary-plan/07-failures.md.
#
# Rules of every step here:
# - Nothing is disturbed before every condition was read as true: the watcher
#   runs, look says GOOD, the workload runs and has no error, no other planned
#   failure is open. What cannot be read is not true.
# - A failure is made once. The first that does not pass ends the canary.
# - The driver sends no signal: F1's SIGKILL is guestgate-f3.sh's kill9, with
#   its own proof. F2 changes one interface, by canary-fail.sh, which arms its
#   way back on f3 first. F3 stops Rocky by vms.sh stop-rocky (ACPI, bounded,
#   never forced), and only with no mount left.
# - The record Fn.json is written on f3 with f3's clock. A step whose end is not
#   known writes none: then the evaluator says INCONCLUSIVE, not PASS.

# What these steps send or stage, beside the driver's own list; `plan` copies and hashes them too.
TOOLS+=(canary-fail.sh canary-load.sh canary-client.py vms.sh)

BETWEEN_S=900   # of good watching between two failures (canary_eval.py, BETWEEN_FAILURES)
D45_S=60        # F1 and F2 begin in the last 60 s before a round is due (D45) ...
MARGIN_S=15     # ... and not in the last 15: the kill must not meet the round
RESUMED_S=120   # writes again within (canary_eval.py, RESUMED)
KILL_READY_S=100
LINK_DOWN_S=55  # a shorter cut shows nothing (canary_eval.py, FACTS)
LINK_UP_S=90    # after the cut; then the driver sets the link up itself
UP_NOTED_S=2    # so much later than it happened the guard may note that the link is up
SHORT_S=300     # the longest F1 or F2 (D27)
LONG_S=1800     # the longest F3 (D27)
CLOCKS_S=3      # how far f3's clock may be from this machine's
VMS_S=180       # one call of vms.sh; it waits about 120 s for a clean stop
ADMIT_S=${CANARY_ADMIT_S:-900} # how long F3 waits for 13 GiB with Rocky down
BOOT_S=${CANARY_BOOT_S:-300}   # Rocky answers again after its start
POLL_S=${CANARY_POLL_S:-3}
FN='' F3_NOW='' BEFORE='' PACE='' BEGAN='' ROUND_END='' NOT_AFTER='' FACTS_SAID='' FAILED_BY='' LATE_BY='' IO_ERRORS=0
NOT_MADE='' # set while what fails is the host's or the driver's, not HomelabFS's: no record then
declare -A L=() # the workload as canary-load.sh status said it last

f3_fail() { f3_tool canary-fail.sh "$1" --run "$RUN" "${@:2}"; }
load() { rocky_tool canary-load.sh "$1" --run "$RUN" "${@:2}"; }
passed() { grep -q "^[^ ]* result $1 rc=0\$" "$E/journal" 2>/dev/null; }
rocky_owed() { journal_debt "$E" "$RUN" | grep -Eq '^rocky (stopped|starting)$'; }
fact() { FACTS_SAID+=${FACTS_SAID:+,}$1=$2; }
# not_good WHY: the failure did not pass, for this reason; the step goes on only to write it down.
not_good() { FAILED_BY=${FAILED_BY:-$1}; say "$FN: $1"; return 1; }
# not_read WHAT: not known, so no record and no PASS.
not_read() { NOT_KNOWN=$1; say "$FN: not known: $1${RD_WHY:+ ($RD_WHY)}"; return 4; }

# shellcheck disable=SC2016 # Rocky's bash expands it
T_BOOT='echo "KERNEL $(uname -r)"; echo "BOOT $(cat "$ROOT/proc/sys/kernel/random/boot_id")"
echo "SYSTEM $(systemctl is-system-running 2>/dev/null)"
w=$(who) || w="FAILED who"; printf "%s\n" "$w" | sed -n "s/^FAILED/FAILED/p; t; s/^..*/WHO &/p"
echo "== end"'
# shellcheck disable=SC2016 # f3's sh expands it
T_VMCALLS='p=$(ps -ax -ww -o pid= -o args=) || p="FAILED ps"
printf "%s\n" "$p" | grep -E "^FAILED|(start|stop)[- ]rocky( |\$)" || true
echo "== end"'

# --- reads -------------------------------------------------------------------------------------

# load_read: the workload's status into L (UNIT, INTENT, INTENT_AT, ENDED, ENDED_AT, OPEN, ERRORS, NOW).
load_read() {
	local k a b
	rd load-status '^LOAD END$' load status || return 1
	L=()
	while read -r k a b; do L[$k]=$a L[${k}_AT]=$b; done <"$RD"
	[[ ${L[INTENT]-} =~ ^[0-9]+$ && ${L[INTENT_AT]-} =~ ^[0-9]+$ && ${L[ENDED]-} =~ ^[0-9]+$ && ${L[ENDED_AT]-} =~ ^[0-9]+$ &&
		${L[ERRORS]-} =~ ^[0-9]+$ && ${L[NOW]-} =~ ^[0-9]+$ && -n ${L[UNIT]-} && -n ${L[OPEN]-} ]] && return 0
	RD_WHY="the workload's status is not whole ($RD)"
	return 1
}

# f3_now: f3's clock into F3_NOW.
f3_now() {
	F3_NOW=''
	rd f3-now '^NOW [0-9]+$' f3_fail now || return 1
	F3_NOW=$(sed -n 's/^NOW //p' "$RD")
}

# daemon_read: the daemon's PID and its lifetime's number into D_PID and D_LIFE.
daemon_read() {
	D_PID='' D_LIFE=''
	rd daemon-status '^HEARTBEAT ' serve status --name "$CVOL" || return 1
	D_PID=$(sed -n 's/^ALIVE yes PID \([0-9][0-9]*\)$/\1/p' "$RD")
	D_LIFE=$(sed -n 's/^LIFETIME life-\([0-9][0-9]*\) MODE run$/\1/p' "$RD")
	[[ $D_PID =~ ^[0-9]+$ && $D_LIFE =~ ^[0-9]+$ ]] || { RD_WHY="no live daemon in mode run ($RD)"; return 1; }
}

# --- the conditions ----------------------------------------------------------------------------

# fail_refused: what this run's own files say, before any call.
fail_refused() {
	local f s before=''
	named daemon && grep -q '^[^ ]* watching end=[0-9]' "$E/journal" || die "fail needs a watch of this run that passed (its journal has no line 'watching')"
	for s in watcher-stop daemon-stop watcher-finish end-volume 'undo-.*'; do
		! named "$s" || die "this canary's end has begun (its journal names $s): no failure is made any more. Go on with: $(way_out)"
	done
	! grep -q '^[^ ]* ended-by-watcher ' "$E/journal" || die "the watcher ended this volume: no failure is made. Go on with: $(way_out)"
	for f in F1 F2 F3; do
		if named "$f" && ! passed "$f"; then die "$f is open or did not pass: it ended this canary, and no other failure is made (F1 to F3 are never repeated). Go on with: $(way_out)"; fi
	done
	! named "$FN" || die "$FN passed already: each failure is made once"
	for f in F1 F2 F3; do
		[ "$f" != "$FN" ] || break
		passed "$f" || die "$FN comes after $f, which was not made yet: the order is F1, F2, F3"
		before=$f
	done
	BEFORE=$before
	PACE=$(plan_field pace_seconds) && [[ $PACE =~ ^[0-9]+$ ]] || die "plan.json has no pace_seconds"
	[ "$FN" = F3 ] || [ "$PACE" -ge $((D45_S + MARGIN_S)) ] || die "the pace of $PACE s leaves no time between two rounds in which $FN may begin (D45)"
}

# still_good: look says GOOD, by its own rules, and the workload may still write.
still_good() {
	look_settled
	[ "$VERDICT" = good ] || { say "NOT TRUE look is GOOD: it says $VERDICT, ${WHY:-no reason}"; return 1; }
	rd watcher-status '^LAST ' watcher status && grep -q '^WATCHER runs PID [0-9]' "$RD" || { say "NOT TRUE the watcher runs (${RD_WHY:-$RD})"; return 1; }
	grep -qx 'READONLY no' "$RD" || { say "NOT TRUE the workload may write: the history is at 80%, it only reads, so no failure can show that writes go on"; return 1; }
}

# clock_near WHOSE AT T0 T1: AT was read between T0 and T1 of this machine's clock.
# f3 judges a late call by a time that comes from Rocky's clock (NOT_AFTER), and
# the record must lie in the journal's step: so both are compared with this one.
clock_near() {
	local off=0
	[ "$2" -ge "$3" ] || off=$(($3 - $2))
	[ "$2" -le "$4" ] || off=$(($2 - $4))
	[ "$off" -le "$CLOCKS_S" ] || { say "NOT TRUE $1 clock is within $CLOCKS_S s of this machine's: it is $off s off"; return 1; }
}
clocks_true() {
	local t0 bad=0
	t0=$(date +%s)
	f3_now || { say "NOT TRUE f3's clock was read: $RD_WHY"; return 1; }
	clock_near "f3's" "$F3_NOW" "$t0" "$(date +%s)" || bad=1
	t0=$(date +%s)
	load_true || return 1
	clock_near "Rocky's" "${L[NOW]}" "$t0" "$(date +%s)" || bad=1
	return "$bad"
}

# time_true: 900 s since the failure before, and room before the watcher's end.
time_true() {
	local end last after need=$((SHORT_S + 600)) bad=0
	[ "$FN" != F3 ] || need=$((LONG_S + 900))
	end=$(sed -n 's/^[^ ]* watching end=\([0-9][0-9]*\)$/\1/p' "$E/journal" | tail -n 1)
	[ $((end - F3_NOW)) -ge "$need" ] || { say "NOT TRUE $need s are left before the watcher ends the volume: $((end - F3_NOW)) s"; bad=1; }
	[ -n "$BEFORE" ] || return "$bad"
	last=$(python3 -c 'import calendar, json, sys, time
print(calendar.timegm(time.strptime(json.load(open(sys.argv[1]))["ended"], "%Y-%m-%dT%H:%M:%SZ")))' "$E/failures/$BEFORE.json" 2>/dev/null) || { say "NOT TRUE the end of $BEFORE is known ($E/failures/$BEFORE.json)"; return 1; }
	# Part 5 counts from the end of the step, its check included: the later of the two.
	after=$(date -u -d "$(sed -n "s/^\([^ ]*\) result $BEFORE rc=0\$/\1/p" "$E/journal")" +%s) || { say "NOT TRUE the journal's result of $BEFORE was read"; return 1; }
	[ "$after" -le "$last" ] || last=$after
	[ $((F3_NOW - last)) -ge "$BETWEEN_S" ] || { say "NOT TRUE $BETWEEN_S s of good watching since $BEFORE ended: $((F3_NOW - last)) s; again in $((BETWEEN_S - F3_NOW + last)) s"; bad=1; }
	return "$bad"
}

load_true() {
	load_read || { say "NOT TRUE the workload was read: $RD_WHY"; return 1; }
	[ "${L[UNIT]}" = active ] || { say "NOT TRUE the workload runs: its unit is ${L[UNIT]}"; return 1; }
	[ "${L[ERRORS]}" = 0 ] || { say "NOT TRUE the workload's log has no error: ${L[ERRORS]}"; return 1; }
	[ "${L[ENDED]}" -ge 1 ] || { say "NOT TRUE the workload completed a round"; return 1; }
}

fail_ready() {
	local bad=0
	still_good || bad=1
	clocks_true || bad=1
	[ -z "$F3_NOW" ] || time_true || bad=1
	[ "$FN" != F3 ] || rocky_may_stop || bad=1
	return "$bad"
}

# --- D45: the time before a round ----------------------------------------------------------------

# due_in: the seconds until the next round, by Rocky's clock at the last load_read.
due_in() { echo $((L[INTENT_AT] + PACE - L[NOW])); }

# in_window: right now no round is open and one is due in MARGIN_S to D45_S seconds.
# NOT_AFTER: f3 itself refuses the disturbing call later than this.
in_window() {
	local left
	load_true || return 1
	left=$(due_in)
	[ "${L[OPEN]}" = no ] && [ "$left" -le "$D45_S" ] && [ "$left" -gt "$MARGIN_S" ] || return 2
	NOT_AFTER=$((L[INTENT_AT] + PACE - MARGIN_S))
}

# wait_window: waits for that time, looks once more, and is still in it.
wait_window() {
	local t0=$SECONDS left rc
	while [ $((SECONDS - t0)) -le $((3 * PACE + 60)) ]; do
		rc=0
		in_window || rc=$?
		case $rc in
		0) still_good || return 1
			in_window && return 0 ;;
		1) return 1 ;;
		*)
			left=$(($(due_in) - D45_S + 2))
			if [ "${L[OPEN]}" = no ] && [ "$left" -gt "$POLL_S" ]; then
				say "the next round is due in $(due_in) s: waiting $left s (D45)"
				sleep "$left"
			else sleep "$POLL_S"; fi
			;;
		esac
	done
	say "NOT TRUE a round is due in $MARGIN_S to $D45_S s (D45): that time was not met in $((SECONDS - t0)) s"
	return 1
}

# --- after a disturbance -------------------------------------------------------------------------

# resumed N ERRORS LIMIT: the first round after round N was acknowledged.
# ROUND_END: when, on f3's clock: its age by Rocky's own clock, taken from f3's
# clock read right after it (so it is late by the time of one call, never early).
resumed() {
	local n=$1 errors=$2 t0=$SECONDS age read=0
	while [ $((SECONDS - t0)) -le "$3" ]; do
		if load_read; then
			read=1
			[ "${L[ERRORS]}" -le "$errors" ] || { IO_ERRORS=$((L[ERRORS] - errors)); not_good "the workload got an I/O error (its log has ${L[ERRORS]} error lines, $errors before)"; return 1; }
			[ "${L[UNIT]}" = active ] || { not_good "the workload does not run any more: its unit is ${L[UNIT]}"; return 1; }
			if [ "${L[ENDED]}" -gt "$n" ]; then
				age=$((L[NOW] - L[ENDED_AT]))
				[ "$age" -ge 0 ] || age=0
				f3_now || { not_read "f3's clock after the first round"; return 4; }
				ROUND_END=$((F3_NOW - age))
				[ "$ROUND_END" -ge "$BEGAN" ] || ROUND_END=$BEGAN
				say "$FN: round ${L[ENDED]} was acknowledged"
				return 0
			fi
		else read=0; fi
		sleep "$POLL_S"
	done
	[ "$read" = 1 ] || { not_read "the workload after the failure"; return 4; }
	not_good "no round was acknowledged within $3 s"
}

# within WHAT VALUE LOW HIGH: the plan's limit, judged here as the evaluator does later.
within() { [ "$2" -ge "$3" ] && [ "$2" -le "$4" ] || not_good "$1 is $2, the plan has $3 to $4"; }

# by_clock WHAT VALUE LOW HIGH: the same for a time taken from f3's clock. It is a
# failure only once the clocks were compared: one that was set makes any such time (X6).
by_clock() { [ "$2" -ge "$3" ] && [ "$2" -le "$4" ] || { LATE_BY=${LATE_BY:-"$1 is $2, the plan has $3 to $4"}; say "$FN: $1 is $2, the plan has $3 to $4"; }; }

# load_check: the check after a failure, on the volume as it is mounted. A
# check beside a round that checks says `unknown`: it is made again (part 2).
load_check() {
	local i v
	for i in 1 2 3; do
		rd "$FN-check" '^RESULT \{' load check && v=pass || v=$(sed -n '$s/^RESULT .*"verdict": "\([a-z]*\)".*/\1/p' "$RD")
		[ "$v" = unknown ] && [ "$i" != 3 ] || break
		sleep "$POLL_S"
	done
	[ -n "$v" ] || { not_read "the check of the ledger"; return 4; }
	put_ev "failures/$FN-check.out" "$RD" 0 || return 1
	case $v in
	pass) say "$FN: every acknowledged entry is there" ;;
	unknown) RD_WHY=$RD not_read "whether every acknowledged entry is there" ;;
	*) not_good "the check of the ledger says $v ($RD)" ;;
	esac
}

good_again() {
	look_settled
	case $VERDICT in good) return 0 ;; unknown) RD_WHY=$WHY not_read "look after the failure" ;; *) not_good "look says $VERDICT after it: $WHY" ;; esac
}

# recorded OK: Fn.json on f3, and home into the evidence.
recorded() {
	local n=hfs-nfs7-$RUN/failures/$FN.json
	if [ -z "$ROUND_END" ]; then
		f3_now || { say "$FN: no record: $RD_WHY"; return 1; }
		ROUND_END=$F3_NOW
	fi
	cstep "$FN-record" '^RECORD ' f3_fail record --fail "$FN" --ok "$1" --ended "$ROUND_END" --facts "${FACTS_SAID:-,}" --apply || return
	fetch f3 "$n" && put_ev "failures/$FN.json" "$E/home/f3/$n" 0
}

# clocks_same: the clocks as before the failure. One that was set meanwhile makes
# every time of the record worth nothing (W6).
clocks_same() {
	local t0 bad=0
	t0=$(date +%s)
	f3_now || { not_read "f3's clock at the end"; return 4; }
	clock_near "f3's" "$F3_NOW" "$t0" "$(date +%s)" || bad=1
	t0=$(date +%s)
	load_read || { not_read "Rocky's clock at the end"; return 4; }
	clock_near "Rocky's" "${L[NOW]}" "$t0" "$(date +%s)" || bad=1
	[ "$bad" = 0 ] || RD_WHY='a clock was set during the failure' not_read "how long $FN took"
}

# failure_made: the step Fn of the journal, from its intent to its result. A failure
# that did not pass gets its record too (ok false): it is known, whatever later could not
# be read (W3). One that is not
# known, or that the host kept from being made, gets none: INCONCLUSIVE, not FAIL.
failure_made() {
	local rc=0
	ev_begin "$FN" || return 1
	jline "intent $FN" || { say "STOP $FN: $E/journal does not take its line; nothing was begun"; return 1; }
	"body_$FN" || rc=$?
	if [ "$rc" = 0 ] && [ -n "$FAILED_BY" ]; then rc=1; fi
	# Too late by f3's clock alone: known only if no clock was set. What failed without
	# a clock (a lost entry, an I/O error) stays a failure either way.
	if [ "$rc" = 0 ] || { [ -z "$FAILED_BY" ] && [ -n "$LATE_BY" ]; }; then
		if ! clocks_same; then rc=4; elif [ -n "$LATE_BY" ]; then
			FAILED_BY=$LATE_BY
			[ "$rc" != 0 ] || rc=1
		fi
	fi
	if [ "$rc" = 0 ]; then
		recorded true || rc=$?
	elif { [ "$rc" != 4 ] || [ -n "$FAILED_BY" ]; } && [ -n "$BEGAN" ] && [ -z "$NOT_MADE" ]; then
		recorded false || true
	fi
	ev_end "$FN" "$rc" || true
	jline "result $FN rc=$rc" || { say "STOP $FN: $E/journal does not take its result"; return 1; }
	return "$rc"
}

began_of() { BEGAN=$(sed -n 's/^BEGAN \([0-9][0-9]*\)$/\1/p' "$STEPS"/*-"$1".txt | tail -n 1); }

# --- F1: the daemon is killed ---------------------------------------------------------------------

# kill_timed: guestgate-f3.sh's kill9, whose proof decides, behind one line that
# refuses on f3 when the call came too late (D45). kill9 reads the same time once
# more after its lock and its proof: the rest of this text may come later (W1).
kill_timed() {
	local args TEXT
	args=$(safe_args kill9 --run "$RUN" --name "$CVOL" --apply) || return 2
	joined nfs7-serve.sh guestgate-f3.sh || return
	# shellcheck disable=SC2016 # f3's sh expands it
	TEXT="$(printf 'KILL_LATEST=%s; [ "$(date +%%s)" -le "$KILL_LATEST" ] || { echo "REFUSED too late"; exit 2; }' "$NOT_AFTER")"$'\n'$TEXT
	"${F3[@]}" "doas -n /bin/sh -s -- $args" < <(printf '%s' "$TEXT")
}

# no_round_met ROUND: read after the kill, with no daemon: no round began or ended
# since ROUND. Else the kill met a round, or came after one that would pass for the
# first after it (W1).
no_round_met() {
	if ! load_read; then echo "$RD_WHY"; return 1; fi
	[ "${L[INTENT]}" = "$1" ] && [ "${L[ENDED]}" = "$1" ] || { echo "round ${L[INTENT]} began since round $1 was the last"; return 1; }
}

body_F1() {
	local rounds=${L[ENDED]} life=$D_LIFE pid=$D_PID t0 s rc=0 met=''
	NOT_MADE=1
	cstep F1-began '^BEGAN [0-9]+$' f3_fail began --fail F1 --not-after "$NOT_AFTER" --apply || return
	began_of F1-began
	cstep F1-kill '^KILLED pid=[0-9]+ life=[0-9]+ status=' kill_timed || return
	NOT_MADE=''
	s=$(sed -n 's/^KILLED pid=[0-9]* life=[0-9]* status=\([0-9][0-9]*\)$/\1/p' "$STEPS"/*-F1-kill.txt)
	[ -z "$s" ] || fact daemon_status "$s"
	[ "${s:-137}" = 137 ] || not_good "the daemon ended with $s, not 137" || true
	no_round_met "$rounds" >"$STEPS/F1-round.txt" || met=$(tail -n 1 "$STEPS/F1-round.txt")
	t0=$SECONDS
	cstep F1-start '' serve start --name "$CVOL" --apply || return
	# Around the whole call: never shorter than the daemon needed.
	fact ready_seconds $((SECONDS - t0 + 1))
	within "the time to the ready line" $((SECONDS - t0 + 1)) 0 "$KILL_READY_S" || true
	serves_now >"$STEPS/F1-serves.txt" || rc=$?
	[ "$rc" != 4 ] || { not_read 'whether the new daemon serves'; return 4; }
	[ "$rc" = 0 ] || { not_good "the new daemon does not serve: $(tail -n 1 "$STEPS/F1-serves.txt")"; return 1; }
	[ -z "$met" ] || { RD_WHY=$met not_read 'which round is the first after the kill'; return 4; }
	resumed "$rounds" 0 "$SHORT_S" || return
	fact writes_resumed_seconds $((ROUND_END - BEGAN))
	by_clock "the time until writes went on" $((ROUND_END - BEGAN)) 0 "$RESUMED_S"
	daemon_read || { not_read "the daemon after F1"; return 4; }
	fact daemons_ended $((D_LIFE - life))
	[ "$D_LIFE" = $((life + 1)) ] && [ "$D_PID" != "$pid" ] || not_good "not exactly one daemon ended: lifetime $life then, $D_LIFE now" || true
	load_check || return
	[ -n "$s" ] || { not_read 'the status with which the daemon ended'; return 4; }
	good_again
}

# --- F2: the network is gone -----------------------------------------------------------------------

link_field() { sed -n "s/^$1 //p" "$RD"; }

# link_back: the guard's work, read; after LINK_UP_S the driver's own `up`. 1: it had to, or could not.
link_back() {
	local t0=$SECONDS
	while [ $((SECONDS - t0)) -le "$LINK_UP_S" ]; do
		if rd link '^== end$' f3_fail link && [ "$(link_field LINK)" = UP ] && [[ $(link_field UP) =~ ^[0-9]+$ ]]; then return 0; fi
		sleep "$POLL_S"
	done
	say "F2: the link is not read as up $LINK_UP_S s after the cut: setting it up from here"
	cstep F2-up '^PASS up$' f3_fail up --apply || true
	rd link '^== end$' f3_fail link || true
	return 1
}

arm_F2() {
	cstep F2-arm '^PASS arm PID [0-9]+$' f3_fail arm --sha "${WANT[canary-fail.sh]}" --apply || return
	in_window && return 0
	cstep F2-disarm '^PASS disarm$' f3_fail disarm --apply || true
	say "NOT TRUE a round is due in $MARGIN_S to $D45_S s after the way back was armed (D45): the link was not cut, and the guard ends by itself"
	return 1
}

body_F2() {
	local rounds=${L[ENDED]} life=$D_LIFE pid=$D_PID down rc=0
	IO_ERRORS=0 NOT_MADE=1
	cstep F2-cut '^PASS cut$' f3_fail cut --not-after "$NOT_AFTER" --apply || rc=$?
	began_of F2-cut
	# Whatever became of the call: the link is looked after until it is up.
	# A guard that did not do it is this tool's fault: no record against the volume (W4).
	if [ "$rc" != 2 ] && ! link_back; then
		not_good "the link did not come up by its armed way back within $LINK_UP_S s" || true
		[ "$rc" != 0 ] || rc=1
	fi
	[ "$rc" = 0 ] || return "$rc"
	NOT_MADE=''
	down=$(link_field DOWN) UP_AT=$(link_field UP)
	[ "$(link_field LINK)" = UP ] && fact link_up true || fact link_up false
	[[ $down =~ ^[0-9]+$ && $UP_AT =~ ^[0-9]+$ ]] || { not_read "when the link was down and up"; return 4; }
	fact link_down_seconds $((UP_AT - down + 1))
	by_clock "the time without the link" $((UP_AT - down + 1)) "$LINK_DOWN_S" "$LINK_UP_S"
	resumed "$rounds" 0 "$SHORT_S" || { rc=$?; fact io_errors "$IO_ERRORS"; return "$rc"; }
	fact io_errors 0
	# A round that was acknowledged while the link was down did not use it: nothing was cut (W5).
	[ "$ROUND_END" -ge $((UP_AT - UP_NOTED_S)) ] || { RD_WHY="round ${L[ENDED]} was acknowledged $((UP_AT - ROUND_END)) s before the link was up" not_read 'whether the cut cut anything'; return 4; }
	[ "$ROUND_END" -ge "$UP_AT" ] || UP_AT=$ROUND_END # through before `up` was noted
	fact writes_resumed_seconds $((ROUND_END - UP_AT))
	by_clock "the time until writes went on" $((ROUND_END - UP_AT)) 0 "$RESUMED_S"
	daemon_read || { not_read "the daemon after F2"; return 4; }
	if [ "$D_LIFE" = "$life" ] && [ "$D_PID" = "$pid" ]; then fact daemon_restarted false; else fact daemon_restarted true; not_good "the daemon restarted" || true; fi
	load_check || return
	good_again
}

# --- F3: the client host is restarted --------------------------------------------------------------

boot_read() { rd "$1" '^== end$' rocky_text "$(text_of boot "$T_BOOT")"; }
boot_field() { sed -n "s/^$1 //p" "$RD"; }

# foreign_vms FILE: the VMs in f3's inventory that are not the lab's, running or stopped.
foreign_vms() { snap_section "$1" 'vm list' | awk 'NR > 1 && NF && $1 !~ /^(rocky|freebsd|hfs-test[0-2])$/ {print $1}'; }

# rocky_may_stop: nobody is on Rocky, iormesh is clean, no replication runs, and
# f3 could take Rocky back: swap 0, no other VM, 13 GiB with what its bhyve holds (B10).
rocky_may_stop() {
	local bad=0 why f vm
	# Said at once: such a VM does not go away while the replication is waited for.
	if rd f3-early '^== end$' f3_first_read && vm=$(foreign_vms "$RD" | paste -sd, -) && [ -n "$vm" ]; then
		only_rocky_runs "$RD" || say "NOT TRUE only Rocky runs on f3"
		say "NOT TRUE no VM that is not the lab's is on f3: $vm. Started while Rocky is down it would leave Rocky no way back (D80)"
		return 1
	fi
	repl_idle || { say "NOT TRUE no replication runs"; bad=1; } # first: it may wait for minutes, and the rest must be new
	boot_read rocky-before || { say "NOT TRUE Rocky was read: $RD_WHY"; return 1; }
	KERNEL0=$(boot_field KERNEL) BOOT0=$(boot_field BOOT)
	[ -n "$KERNEL0" ] && [ -n "$BOOT0" ] || { say "NOT TRUE Rocky's kernel and boot were read ($RD)"; return 1; }
	[ -z "$(boot_field WHO)" ] || { say "NOT TRUE nobody is logged in on Rocky: $(boot_field WHO | head -n 1)"; bad=1; }
	rd rocky-iormesh '^iormesh-check: clean$' rocky_iormesh || { say "NOT TRUE iormesh is clean: ${RD_WHY}"; bad=1; }
	rd f3-before '^== end$' f3_first_read || { say "NOT TRUE f3 was read: $RD_WHY"; return 1; }
	f=$RD
	only_rocky_runs "$f" || { say "NOT TRUE only Rocky runs on f3"; bad=1; }
	vm=$(foreign_vms "$f" | paste -sd, -)
	[ -z "$vm" ] || { say "NOT TRUE no VM that is not the lab's is on f3: $vm. Started while Rocky is down it would leave Rocky no way back (D80)"; bad=1; }
	for why in b10_swap b10_arc b10_room; do why=$("$why" "$f") || { say "NOT TRUE Rocky could be started again: $why"; bad=1; }; done
	return "$bad"
}

unpinned() { rd pin-check '^RESULT NOT PINNED$' pins pin-check; }

# vms ACTION: vms.sh of the plan, as it was compared, under a time limit of its own.
vms() {
	local TEXT
	reviewed vms.sh || return
	timeout -k 5 "$VMS_S" bash -c "$TEXT" vms.sh --approved-action "$1"
}

do_rocky_stop() {
	vms stop-rocky || return
	rd f3-stopped '^== end$' f3_first_read || { echo "$RD_WHY"; NOT_KNOWN=rocky-stopped; return 4; }
	[ "$(vm_state_of "$RD" rocky)" = Stopped ] && ! grep -qx rocky <<<"$(snap_section "$RD" vmm)" || { echo "Rocky does not read as stopped ($RD)"; return 1; }
	echo 'ROCKY stopped'
}

# admitted: Rocky is down and f3 has room for it, by the window's own rule
# (admit_rocky: every guest stopped, no other VM, no daemon, swap 0, 13 GiB).
# Asked again every MEM_RETRY s for ADMIT_S s; never started without it. The
# replication is waited for first: the reading of f3 is the last thing before
# the start, and vms.sh judges the same once more on f3 (W2 of the review).
admitted() {
	local t0=$SECONDS
	while :; do
		if ! repl_idle; then :
		elif rd f3-admission '^== end$' f3_first_read; then
			if [ "$(vm_state_of "$RD" rocky)" = Stopped ] && swap_read "$RD" && admit_rocky "$RD"; then return 0; fi
		else say "admission: $RD_WHY"; fi
		[ $((SECONDS - t0)) -lt "$ADMIT_S" ] || break
		sleep "$MEM_RETRY"
	done
	not_good "Rocky's start was not admitted within $ADMIT_S s (the lines above say why; swap that stays in use needs a person: swapoff, swapon): it stays down, and nothing is forced"
}

# do_rocky_start: the start, a new boot that answers, its LAN and its units.
do_rocky_start() {
	local t0=$SECONDS b=''
	vms start-rocky || return
	until boot_read rocky-after && b=$(boot_field BOOT) && [ -n "$b" ] && [ "$b" != "${BOOT0:-none}" ]; do
		[ $((SECONDS - t0)) -lt "$BOOT_S" ] || { echo "Rocky does not answer from a new boot within $BOOT_S s"; return 1; }
		sleep "$POLL_S"
	done
	boot_field KERNEL >"$STEPS/kernel-after"
	rd rocky-lan '^PASS lan-check' rocky_tool nfs7-rocky.sh lan-check --run "$RUN" --with-nic || { echo "$RD_WHY"; return 1; }
	rd rocky-boot '^PASS boot-check' rocky_tool nfs7-rocky.sh boot-check --run "$RUN" || { echo "$RD_WHY"; return 1; }
	echo 'ROCKY up'
}

# daemon_down: a last heartbeat, so that the dead-man's 120 s begin now, the
# clean stop, and `release`: no refuse-all is started while Rocky is away.
daemon_down() {
	serve heartbeat --name "$CVOL" --apply || return
	serve stop --name "$CVOL" --pin clear --apply || return
	serve release --name "$CVOL" --apply || return
	echo 'DAEMON down'
}

rocky_leaves() {
	cstep F3-load-stop '^PASS stop' load stop --apply || return
	cstep F3-umount '^PASS umount ' client umount --mnt a --apply || return
	cstep F3-ns-down '^PASS ns-down$' client ns-down --apply || return
	unpinned || { grep -q '^RESULT PINNED' "$RD" || { not_read 'whether a mount is left on Rocky: Rocky is NOT stopped'; return 4; }
		fact pin_clear false; not_good "PINNED: a mount from the server is left, or could not be ruled out ($RD_WHY): Rocky is NOT stopped, the daemon and its watcher go on"; return 3; }
	rd nfsfs '^NFSFS (GONE|ABSENT) ' gate_rocky superblock -- 60 || { grep -q '^NFSFS ALIVE ' "$RD" || { not_read "whether Rocky's kernel dropped the export: Rocky is NOT stopped"; return 4; }
		fact pin_clear false; not_good "Rocky's kernel still holds the export ($RD_WHY): Rocky is NOT stopped"; return 3; }
	fact pin_clear true
	NOT_MADE=1 # from here to Rocky's network, what fails is not HomelabFS's
	rocky_may_stop || { not_good "Rocky may not be stopped now (above): it was NOT stopped, the daemon and its watcher go on"; return 1; }
	cstep F3-watcher-stop "^PASS no watcher of $RUN runs\$" watcher stop --apply || return
	cstep F3-daemon-stop '^DAEMON down$' daemon_down || return
	# Minutes may have passed: everything is read once more right before the stop.
	rocky_may_stop && unpinned || { not_good "Rocky may not be stopped now (above): it was NOT stopped"; return 1; }
	# The kernel's log of this boot is the evidence's, and may be gone after the start.
	kernel_take 1-before-F3 || { not_good "the kernel's log on Rocky was not read (above): it was NOT stopped"; return 1; }
	jline "rocky-before boot=$BOOT0 kernel=$KERNEL0" || return 1
	cstep rocky-stopped '^ROCKY stopped$' do_rocky_stop
}

server_again() {
	local rc=0
	cstep F3-net '^PASS prep-net' rocky_tool nfs7-rocky.sh prep-net --run "$RUN" --apply || return
	NOT_MADE=''
	cstep F3-daemon '^SERVES ok$' daemon_again || rc=$?
	[ "$rc" != 0 ] || cstep F3-watcher '^WATCHER ok$' watcher_up || rc=$?
	[ "$rc" != 0 ] || return 0
	say "no daemon stays without its watcher: stopping the daemon"
	cstep F3-daemon-end '' serve stop --name "$CVOL" --pin clear --apply || not_stopped
	return "$rc"
}
daemon_again() {
	local rc=0
	serve start --name "$CVOL" --apply || return
	serves_now || rc=$?
	[ "$rc" != 4 ] || NOT_KNOWN=F3-daemon
	[ "$rc" != 0 ] || echo 'SERVES ok'
	return "$rc"
}

client_again() {
	cstep F3-ns-up '^PASS ns-up' client ns-up --py-sha "${WANT[nfs7-client.py]}" --apply || return
	cstep F3-mount '^PASS mount ' client mount --mnt a --profile p2 --apply || return
	fact mounted true
	cstep F3-load-start '^PASS start' load start --resume --pace "$PACE" --max-seconds "$(load_seconds)" --py-sha "${WANT[canary-client.py]}" --apply
}

body_F3() {
	local rounds kernel same=false admit whole
	cstep F3-began '^BEGAN [0-9]+$' f3_fail began --fail F3 --apply || return
	began_of F3-began
	rocky_leaves || return
	admit=$SECONDS
	admitted || return
	admit=$((SECONDS - admit))
	cstep rocky-started '^ROCKY up$' do_rocky_start || return
	kernel=$(cat "$STEPS/kernel-after")
	[ "$kernel" != "$KERNEL0" ] || same=true
	fact same_kernel "$same"
	[ "$same" = true ] || not_good "Rocky came up with another kernel ($kernel, before $KERNEL0)" || true
	load_read || { not_read "the workload's log after the boot"; return 4; }
	rounds=${L[INTENT]}
	server_again || return
	client_again || return
	resumed "$rounds" "${L[ERRORS]}" "$SHORT_S" || return
	load_check || return
	whole=$((ROUND_END - BEGAN))
	if [ "$whole" -gt "$LONG_S" ] && [ $((whole - admit)) -le "$LONG_S" ]; then
		RD_WHY="$whole s, of them $admit s for f3's memory" not_read "whether the volume alone keeps F3 within $LONG_S s"
		return 4
	fi
	by_clock "the whole of F3" "$whole" 0 "$LONG_S"
	good_again
}

# --- F3's way back: Rocky only ----------------------------------------------------------------------

# rocky_back: `fail F3 --apply` again, after an F3 that left Rocky down or did
# not see it start. It starts nothing but Rocky: no daemon, no mount.
rocky_back() {
	local t0=$SECONDS state asked calls
	asked=$(date -u -d "$(sed -n 's/^\([^ ]*\) intent rocky-stopped$/\1/p' "$E/journal" | tail -n 1)" +%s) || return 1
	BOOT0=$(sed -n 's/^[^ ]* rocky-before boot=\([^ ]*\) .*/\1/p' "$E/journal" | tail -n 1)
	while [ $((SECONDS - t0)) -le $((STOP_LATE + VMS_S)) ]; do
		calls=unread state=''
		rd vm-calls '^== end$' f3_text "$(text_of vm-calls "$T_VMCALLS")" && calls=$(grep -v '^== end$' "$RD")
		rd f3-state '^== end$' f3_first_read && state=$(vm_state_of "$RD" rocky)
		if [ -z "$calls" ] && [ "$state" = Stopped ]; then
			admitted || return
			cstep rocky-started '^ROCKY up$' do_rocky_start
			return
		fi
		# Up: an answer only when the stop that was asked for can no longer come.
		if [ -z "$calls" ] && [[ $state =~ ^\([0-9]+\)$ ]] && [ $(($(date +%s) - asked)) -ge "$STOP_LATE" ] &&
			boot_read rocky-now && [[ $(boot_field SYSTEM) =~ ^(running|degraded)$ ]]; then
			say "Rocky runs and answers: nothing was started"
			jline rocky-seen-running
			return
		fi
		say "Rocky reads as ${state:-not known}${calls:+, and a start or stop of it may still run on f3}; again in $MEM_RETRY s"
		sleep "$MEM_RETRY"
	done
	say "Rocky is neither stopped nor up for sure: a person looks (docs/Lab-operations.md). Nothing was started or forced"
	return 1
}

canary_rocky_back() {
	local rc=0
	if [ "$APPLY" != 1 ]; then
		say "+ F3 is not repeated. Rocky's state on f3 is read; if it is stopped: the memory rule (13 GiB, swap 0), then vms.sh start-rocky, lan-check, boot-check. No daemon and no mount"
		say "RESULT DRY RUN fail F3: nothing was changed"
		return 3
	fi
	STEPS=$E/fail-F3-back BACK=1
	dlog_on
	canary_lock
	rocky_back || rc=$?
	canary_end
	case $rc in
	0) say "RESULT ROCKY IS BACK fail F3 $RUN: F3 did not pass and this canary is over. The one command: $(way_out)"; return 1 ;;
	4) say "RESULT NOT KNOWN fail F3 at $NOT_KNOWN. Again: $CANARY_SELF fail F3 --run $RUN --evidence $E --apply"; return 4 ;;
	*) say "RESULT STOP fail F3: Rocky is not back (above). Again: $CANARY_SELF fail F3 --run $RUN --evidence $E --apply"; return 1 ;;
	esac
}

# --- the action ------------------------------------------------------------------------------------

fail_plan() {
	case $FN in
	F1)
		say "+ wait until a round is due in $MARGIN_S to $D45_S s (D45), and look once more"
		say "+ guestgate-f3.sh kill9 --name $CVOL --apply (one SIGKILL, by its own proof); nfs7-serve.sh start --apply" ;;
	F2)
		say "+ wait until a round is due in $MARGIN_S to $D45_S s (D45), and look once more"
		say "+ canary-fail.sh arm --apply: the way back runs on f3; then cut --apply: hfsnfs7h down; f3 itself puts it up after 60 s" ;;
	F3)
		say "+ the workload stops; umount; ns-down; pin-check: NOT PINNED, else Rocky is not stopped"
		say "+ canary-watch.sh stop; nfs7-serve.sh stop, release; vms.sh stop-rocky (clean, never forced)"
		say "+ wait for 13 GiB and swap 0; vms.sh start-rocky; lan-check; boot-check; nfs7-rocky.sh prep-net"
		say "+ nfs7-serve.sh start; canary-watch.sh start; ns-up; mount; the workload goes on" ;;
	esac
	say "+ the first round after it; canary-client.py check; look; the record failures/$FN.json"
}

fail_dry() {
	local rc=3
	STEPS=$E/fail-$FN-dry
	fail_ready || rc=1
	[ "$FN" = F3 ] || [ -z "${L[NOW]-}" ] || say "the next round is due in $(due_in) s"
	fail_plan
	say "RESULT DRY RUN fail $FN: nothing was changed$([ "$rc" = 3 ] || echo '; a condition is not true (above), so --apply would begin nothing')"
	return "$rc"
}

# fail_begin: everything up to the last moment before the journal's `intent Fn`.
fail_begin() {
	fail_ready || return 1
	daemon_read || { say "NOT TRUE the daemon was read: $RD_WHY"; return 1; }
	[ "$FN" != F3 ] || return 0
	wait_window || return 1
	[ "$FN" != F2 ] || arm_F2
}

canary_fail() {
	local rc=0
	FN=$FAIL_WORD
	[ -n "$FN" ] || usage
	not_closed
	if [ "$FN" = F3 ] && rocky_owed; then canary_rocky_back; return; fi
	fail_refused
	[ "$APPLY" = 1 ] || { fail_dry; return; }
	STEPS=$E/fail-$FN
	dlog_on
	canary_lock
	if ! fail_begin; then
		canary_end
		say "RESULT STOP fail $FN: a condition is not true (above); $FN was not begun and may be tried again"
		return 1
	fi
	failure_made || rc=$?
	canary_end
	fail_end "$rc"
}

fail_end() {
	local way
	way=$(way_out)
	! rocky_owed || way="$CANARY_SELF fail F3 --run $RUN --evidence $E --apply (it only brings Rocky back), then $way"
	case $1 in
	0) say "RESULT PASS fail $FN $RUN: it was survived; its record and check are in $E/failures. The next not before $BETWEEN_S s" ;;
	4) say "RESULT NOT KNOWN fail $FN at $NOT_KNOWN: nothing more was started, and no other failure is made. The one command: $way"; return 4 ;;
	*) say "RESULT FAILED fail $FN: ${FAILED_BY:-a step did not pass (above)}. It ends this canary; no other failure is made. The one command: $way"; return 1 ;;
	esac
}

# --- cleanup's part on Rocky --------------------------------------------------------------------------

# client_calls_ended: before the workload is stopped and unmounted, no call of this
# run goes on on a host: a lost `mount` would mount beside it (W8 of the review).
# Not counted: the workload itself and F2's guard, which undo_client looks for.
client_calls_ended() {
	client_used || return 0
	nothing_runs '/bin/canary-client\.py paced |/bin/canary-fail\.sh guard --run '
}

# undo_client: a canary with a smoke, a workload or a planned failure has mounts. They
# end first: the workload after its round, one normal unmount, the namespace.
undo_client() {
	client_used || return 0
	rd link '^== end$' f3_fail link || { say "$RD_WHY"; return 1; }
	[ "$(link_field GUARD)" = no ] || { say "the guard of F2's link still runs on f3 (at most some minutes): then cleanup again"; return 1; }
	case $(link_field LINK) in UP | ABSENT) ;; *) cstep undo-link '^PASS up$' f3_fail up --apply || return ;; esac
	cstep undo-load '^PASS stop' load stop --apply || return
	undo_mounts || return
	# As far as it comes: a canary that ended early has marks and lines in it too.
	! named load-mark || [ -f "$E/client/kernel.log" ] || kernel_home || say "the kernel's log did not come home (above)"
	cstep undo-ns-down '^(PASS ns-down|no live holder)$' client ns-down --apply || return
	records_home
}

# records_home: a record that f3 has and the evidence has not: its way home was cut.
records_home() {
	local f n
	for f in F1 F2 F3; do
		n=hfs-nfs7-$RUN/failures/$f.json
		[ ! -e "$E/failures/$f.json" ] && named "$f" || continue
		fetch f3 "$n" || return 1
		[ ! -f "$E/home/f3/$n" ] || put_ev "failures/$f.json" "$E/home/f3/$n" 0 || return 1
	done
}

ROCKY_RUN_FILES=(client.journal client.log holder.pid holder.log)
# client_files: what the workload and nfs7-client.sh left on Rocky comes home,
# the log and the outputs into the evidence. CLIENT_LINES: how each goes, by its SHA-256.
client_files() {
	local r=hfs-nfs7-$RUN n names=()
	CLIENT_LINES=()
	client_used || return 0
	for n in "${ROCKY_RUN_FILES[@]}"; do names+=("$r/$n"); done
	fetch rocky "${names[@]}" "$r/workload/*" || return 1
	for n in "$E/home/rocky/$r/workload"/*; do
		[ -f "$n" ] || continue
		case ${n##*/} in acks.log | acks.log.run | paced-*.out) put_ev "workload/${n##*/}" "$n" 0 || return 1 ;; esac
		CLIENT_LINES+=("unlink $r/workload/${n##*/} $(home_sum rocky "$r/workload/${n##*/}")")
	done
	for n in "${ROCKY_RUN_FILES[@]}"; do CLIENT_LINES+=("unlink $r/$n $(home_sum rocky "$r/$n")"); done
	CLIENT_LINES+=("rmdir $r/workload" "rmdir $r/mnt-b" "rmdir $r/mnt-a")
}
