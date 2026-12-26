# shellcheck shell=bash
# canary-verdictsteps.sh (CN5 of docs/design/Canary-plan.md): the evidence's own
# journal, its two states and the clocks, the verdict that lets a served volume
# go, and `verdict`. Sourced by canary-window.sh after canary-loadsteps.sh.
# docs/design/Canary-plan/08-load.md, "The evidence".
#
# The driver's journal ($E/journal) has every call and is the lab's record of
# what is owed. The evidence wants another one: thirteen steps, each once
# (part 5). It is $E/steps.journal, written while they happen.

ev_line() { printf '%s %s\n' "$(utc)" "$1" >>"$E/steps.journal" || { say "STOP $E/steps.journal does not take a line"; return 1; }; }
# ev_begin STEP: its intent, once: a step that is taken up again keeps its first.
ev_begin() { grep -q " intent $1\$" "$E/steps.journal" 2>/dev/null || ev_line "intent $1"; }
# ev_end STEP RC: its result, once, and only right behind its own intent: anything
# else would be a journal that nobody can read, and is left as it is: a gap.
ev_end() {
	[[ $(tail -n 1 "$E/steps.journal" 2>/dev/null) == *" intent $1" ]] || { say "NOTE the evidence's journal takes no result of $1: its intent is not the last line"; return 0; }
	ev_line "result $1 rc=$2"
}
ev_done() { grep -q " result $1 rc=" "$E/steps.journal" 2>/dev/null; }
ev_good() { grep -q " result $1 rc=0\$" "$E/steps.journal" 2>/dev/null; }

evidence_py() { python3 -B "$LAB/canary_evidence.py" "$@"; }

# state_json NAME: $E/NAME/f3.txt as state-NAME.json, the evaluator's four lists.
state_json() { evidence_py state "$E/$1/f3.txt" >"$STEPS/state-$1.json" && put_ev "state-$1.json" "$STEPS/state-$1.json" 1; }

# clock_off HOST: that clock less this machine's, whole seconds, into OFF; 0 while
# it lies between the begin and the end of the call.
clock_off() {
	local t0 t1 at
	t0=$(date +%s)
	rd "clock-$1" '^== end$' "${1}_text" "$(text_of clock $'echo "NOW $(date +%s)"\necho "== end"')" || { say "$RD_WHY"; return 1; }
	t1=$(date +%s) at=$(sed -n 's/^NOW //p' "$RD")
	[[ $at =~ ^[0-9]+$ ]] || { say "the clock of $1 was not read ($RD)"; return 1; }
	OFF=0
	[ "$at" -ge "$t0" ] || OFF=$((at - t0))
	[ "$at" -le "$t1" ] || OFF=$((at - t1))
	[ "${OFF#-}" -le "$H_CLOCKS_S" ] || { say "NOT TRUE the clock of $1 is within $H_CLOCKS_S s of this machine's: it is $OFF s off"; return 1; }
}

# check_kept BEGAN: the evidence's step `check`: the state before the run and the
# clocks, read under prepare's lock right after its check passed. Nothing was
# changed yet, so a prepare that stopped here begins anew, with new files.
check_kept() {
	local f3 OFF n
	mkdir -p "$STEPS" || return 1
	for n in steps.journal taken.list state-before.json clocks.json; do
		[ ! -e "$E/$n" ] || mv "$E/$n" "$STEPS/$n.earlier-$$" || return 1
	done
	state_read before || return 1
	clock_off f3 || return 1
	f3=$OFF
	clock_off rocky || return 1
	state_json before || return 1
	printf '{"f3_seconds": %s, "rocky_seconds": %s, "run": "%s"}\n' "$f3" "$OFF" "$RUN" >"$STEPS/clocks.json" && put_ev clocks.json "$STEPS/clocks.json" 0 || return 1
	printf '%s intent check\n' "$1" >>"$E/steps.journal" && ev_line 'result check rc=0'
}

# --- the verdict -------------------------------------------------------------------------------

# judged_as_done: the evidence as it would be if the cleanup that now begins ends
# well: only then may the volume go. PASS and nothing less; its files stay in
# $E/provisional-TIME.
judged_as_done() {
	local d rc=0
	JUDGED='the canary did not come to its last check'
	ev_done final-check || return 1
	JUDGED='the files of the watcher and the daemon were not taken by unwatch'
	passed take || return 1
	d=$E/provisional-$(date -u +%Y%m%dT%H%M%SZ)-$$
	if ! evidence_py assemble "$E" "$d" --as-if-cleaned "$(utc)" >"$STEPS/provisional.txt" 2>&1; then
		JUDGED="its evidence could not be put together ($STEPS/provisional.txt)"
		return 1
	fi
	python3 -B "$LAB/canary_eval.py" evaluate "$d" >"$STEPS/provisional.txt" 2>&1 || rc=$?
	JUDGED="$(tail -n 1 "$STEPS/provisional.txt") before the cleanup ($STEPS/provisional.txt)"
	[ "$rc" = 0 ] && [ "$(tail -n 1 "$STEPS/provisional.txt")" = 'RESULT PASS' ]
}

# volume_goes: a served volume whose run is PASS is marked passed and removed by
# the serve tool. 9: it stays.
volume_goes() {
	judged_as_done || return 9
	say "the evidence, judged as if this cleanup had ended well: PASS: the volume may go"
	cstep undo-vol-mark '' serve mark --name "$CVOL" --passed --apply && cstep undo-vol '' serve cleanup --name "$CVOL" --pin clear --apply
}

# served_files: what the watcher, the failures and an interrupted read of the use
# left in the run's directory on f3: it comes home, then goes by its SHA-256.
SERVED_LINES=()
served_files() {
	local r=hfs-nfs7-$RUN d n
	SERVED_LINES=()
	FETCH_ODD=1 fetch f3 "$r/watcher/*" "$r/watcher/metrics/*" "$r/failures/*" "$r/failures/*/*" "$r/failures/*/*/*" "$r/use/*" || return 1
	while IFS= read -r n; do SERVED_LINES+=("unlink $n $(home_sum f3 "$n")"); done < <(cd "$E/home/f3" && find "$r/watcher" "$r/failures" "$r/use" -type f 2>/dev/null | LC_ALL=C sort)
	while IFS= read -r d; do SERVED_LINES+=("rmdir $d"); done < <(cd "$E/home/f3" && find "$r/failures" -mindepth 1 -type d 2>/dev/null | LC_ALL=C sort -r)
	SERVED_LINES+=("rmdir $r/failures" "rmdir $r/watcher/metrics" "rmdir $r/watcher" "rmdir $r/use")
}

# canary_verdict: the evidence directory, once, and its verdict. No call to a host.
canary_verdict() {
	local rc=0 d=$E/evidence last
	last=$(tail -n 1 "$E/journal" 2>/dev/null | cut -d' ' -f2-)
	[ "$last" = undone ] || grep -Eq '^[^ ]* (kept .*|differs)$' "$E/journal" 2>/dev/null ||
		die "the run has not ended: cleanup comes first (or its verdict would be sealed before its end). Go on with: $(way_out)"
	if [ "$APPLY" != 1 ]; then
		say "+ $d: the run's files by the names of canary_eval.py; SHA256SUMS; then its verdict into $E/verdict.txt"
		say "RESULT DRY RUN verdict: nothing was written"
		return 3
	fi
	# A directory that is there was sealed: it is judged again, never made again.
	if [ ! -e "$d" ]; then
		[ ! -e "$d.new" ] || mv "$d.new" "$d.cut-$(date -u +%Y%m%dT%H%M%SZ)-$$" || return 1
		evidence_py assemble "$E" "$d.new" && mv "$d.new" "$d" || { say "RESULT NO VERDICT $RUN: the evidence could not be put together (above)"; return 1; }
	fi
	python3 -B "$LAB/canary_eval.py" evaluate "$d" >"$E/verdict.txt.new" 2>&1 || rc=$?
	mv "$E/verdict.txt.new" "$E/verdict.txt" || return 1
	cat "$E/verdict.txt"
	case $rc:$(tail -n 1 "$E/verdict.txt") in
	'0:RESULT PASS') say "RESULT VERDICT PASS $RUN ($d; $E/verdict.txt)" ;;
	'1:RESULT FAIL') say "RESULT VERDICT FAIL $RUN ($d; $E/verdict.txt)"; return 1 ;;
	'3:RESULT INCONCLUSIVE') say "RESULT VERDICT INCONCLUSIVE $RUN ($d; $E/verdict.txt)"; return 1 ;;
	*) say "RESULT NO VERDICT $RUN: canary_eval.py ended with $rc ($E/verdict.txt)"; return 1 ;;
	esac
}
