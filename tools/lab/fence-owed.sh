# shellcheck shell=bash
# fence-owed.sh (task 7b5): which run may have left Rocky down. Sourced by
# fence-window.sh and nfs7-window.sh, and so by every driver that sources one
# of them (o55's power-cut-window.sh, qc5's guest-vm-window.sh, 205's
# native-suite-window.sh, guestgate.sh);
# it is the one place for this, and for the lock (vc5). A driver that brings its
# own kind of run adds it to RUN_NAME and names its script tools/lab/KIND-window.sh.
#
# Rule: "nothing owed" is printed only when everything that could say otherwise
# was found and read. That is the state file of every run in the results folder
# and beside this run's, and every folder that the lock file names. What is
# missing, damaged or older than its journal or than the lock counts as owing.
#
# The caller sets REPO, E (this run's folder, or empty), SELF (the same, once the
# run is known), FRUN, ACTION and APPLY, and has say, die and stamp. `plan` must
# write the first line of the state (note_plan), the driver note_lock after its
# last refusal and note_lock end at its end.
#
# The lock is the one of every driver that changes the lab (task vc5): an NFS7
# window (nfs7-window.sh), a guest gate (guestgate.sh), a fence run and a power
# cut run keep each other out: a second one is refused at once. Read-only
# actions and NFS7 dry runs take none. A step that only undoes or finishes is
# never refused because the file cannot be written. An NFS7 window or a guest gate
# names itself in the file (its run is OTHER_RUN). It owes no finish. What it owes
# is what its own journal shows done and not undone (journal_debt, review round 2),
# whatever its line says; ", owes nothing" is written only when that is nothing.
#
# A canary (task rk5, CN3 of docs/design/Canary-plan.md) is a run named
# canary-YYYYMMDD-rN. Its driver takes this lock as a gate does and names itself
# in the file, so a canary, a gate, a window, a fence run and a power cut run
# keep each other out. It is known by its name alone. From the first step in its
# journal until its cleanup writes "undone" it owes that cleanup (CANARY_CHANGES):
# a canary lives for a day, and nothing else may take the lab meanwhile. Its way
# out is the cleanup of the driver's copy in its own folder (undo_command). The
# lines of the other kinds are read and written as before.

LOCK=$HOME/.hfs-fence.lock # one driver per workstation user, whatever the run or checkout
# shellcheck disable=SC2088 # written into the evidence as it is
TILDE='~/'
RUN_NAME='(fence|power-cut|guest-vm|native-suite)-([0-9]{8})-r([0-9]{1,2})'
# No group: LOCK_LINE's groups keep their numbers. Both stand inside one there.
OTHER_RUN='nfs7-[0-9]{8}-r[0-9]{1,3}|canary-[0-9]{8}-r[0-9]{1,3}'
# Groups: 2 run, 6 action, 7 dry run, 8 what is owed, 9 its run, 13 owes nothing, 14 folder.
LOCK_LINE="^(pid [0-9]+, ($RUN_NAME|$OTHER_RUN) ([A-Za-z0-9-]+)( \(dry run\))? since [^ ]+|owes a (finish|rollback|cleanup): (\?|$RUN_NAME|$OTHER_RUN))(, owes nothing)?, log (/.+)/[A-Za-z0-9.-]+\$"
SINCE=''

# plan_lines DIR: its plan.sha256sums with the home directory for ~.
plan_lines() {
	local l
	while IFS= read -r l; do printf '%s\n' "${l/"  $TILDE"/"  $HOME/"}"; done <"$1/plan.sha256sums"
}
# lock_read: "RUN <tab> KIND <tab> DIR" for each line of the lock file, and of
# a copy beside it that was not copied in (lock_copy), each line once.
lock_read() {
	[ -e "$LOCK" ] || [ -L "$LOCK" ] || [ -e "$LOCK.new" ] || return 0
	{
		uncut || lock_lines "$LOCK"
		[ ! -e "$LOCK.new" ] || lock_lines "$LOCK.new"
	} | awk '!seen[$0]++'
}
# uncut: the lock begins with all of the copy beside it, so lock_copy was cut
# off before its truncate. What follows is the end of the old text, which
# note_lock had read into that copy: the copy alone is read.
uncut() {
	local n
	[ -s "$LOCK.new" ] && n=$(wc -c <"$LOCK.new") && cmp -s -n "$n" "$LOCK" "$LOCK.new"
}
# lock_lines FILE: KIND (line_kind) for each line, or unread for a line, or an
# empty file, that names no folder.
lock_lines() {
	local l n=0
	{ tr '\0' '?' <"$1"; } 2>/dev/null | {
		while IFS= read -r l || [ -n "$l" ]; do
			n=1
			[ "$l" != 'no run yet' ] || continue
			if [[ $l =~ $LOCK_LINE ]]; then
				line_kind
			else
				printf '?\tunread\t%s\n' "$l"
			fi
		done
		[ "$n" = 1 ] || printf '?\tunread\t-\n'
	}
}
# line_kind: "RUN <tab> KIND <tab> DIR" of the line in BASH_REMATCH (LOCK_LINE).
# A fence run's KIND is window (its window had begun), step, or nothing (its end
# mark). An NFS7 window's or a gate's is what its journal shows, whatever its
# line says: nothing, or its way out (journal_debt): rollback, w9, undo-w3,
# "close N", look, or cleanup in place of the first two for a gate. One that
# ended owing nothing (the mark was written from its journal) may take its folder
# away, as a fence run may (review round 3, H6); while the folder is there, its
# journal decides. The kept form "owes a rollback" is a window's, "owes a
# cleanup" a gate's or a canary's. A canary is one by its name, whatever its
# line or folder say: its way is its cleanup, after a person's close N or look.
line_kind() {
	local run=${BASH_REMATCH[2]}${BASH_REMATCH[9]} act=${BASH_REMATCH[6]}${BASH_REMATCH[7]}${BASH_REMATCH[8]} ended=${BASH_REMATCH[13]} d=${BASH_REMATCH[14]} kind
	if [[ $run == nfs7-* || $run == canary-* ]]; then
		kind=nothing
		if [ -z "$ended" ] || [ -e "$d" ] || [ -L "$d" ]; then kind=$(journal_debt "$d" "$run" | sed -n 's/^way //p'); fi
		# A gate by its line, or by its folder: close-line's line takes a gate's place.
		[ ! -e "$d/reviewed/tools/lab/guestgate.sh" ] || act=gate-$act
		case $run:$act:$kind in
		canary-*:*:close\ * | canary-*:*:look) kind=cleanup-$kind ;;
		canary-*:*:?*) [ "$kind" = nothing ] || kind=cleanup ;;
		*:gate-*:rollback | *:gate-*:w9 | *:cleanup:rollback | *:cleanup:w9) kind=cleanup ;;
		*:gate-*:?* | *:cleanup:?*) [ "$kind" = nothing ] || kind=cleanup-$kind ;; # a gate's close N or look
		esac
		kind=${kind:-nothing}
	elif [ -n "$ended" ]; then
		kind=nothing
	else
		case $act in '' | window | finish | close-by-hand) kind=window ;; *) kind=step ;; esac
	fi
	printf '%s\t%s\t%s\n' "$run" "$kind" "$d"
}

# The intents of a window's or a gate's journal that change the lab until a
# rollback, W9 or the gate's cleanup undoes them: f3's switch and jail (W1a),
# Rocky's NIC (W3), a volume (W4, vol), Rocky's network (W5c), mounts (W6-W8),
# undo-w3, and what a gate's prepare made. W1's packages and pins stay by design
# (plan section 9). The stops and starts of Rocky and of the guest are followed
# one by one. A volume's intent has no result in every step (W4): it is a change,
# never a step that was cut off; a step's is, until its result.
CHANGES='^(W1a|W3|W4|W5c|W6|W7|W8|undo-w3|vol .+|stage-f3|jail|net|stage-rocky|stage-gate)$'
# A canary's: every step. Its driver is not written yet (CN5), so no list of its
# steps can be right, and a step that this file does not know must not read as
# "nothing owed". Its preflight (W0) changes nothing, as a window's. Only
# "undone" settles a canary (review of rk5, R1): a step of its own that is
# called W9, undo-w3, guest0-started or rocky-conf-w0 is a step like any other.
CANARY_CHANGES='.'
# rocky: 2 stopped by this run, 1 its start began and nothing proved it, 0 up:
# its start ended, or the driver saw it running (rocky-seen-running), or a
# rollback passed. conf: rocky.conf holds W3's NIC (a rollback put W0's back:
# rocky-conf-w0). A line that is no journal line is a debt until a person closes
# it (closed-by-hand line N: close-line). The way out, always one command that a
# test runs to its end (test_nfs7_way_out.py): close-line first, as long as a
# line cannot be read; undo-w3 again in its own run; W9 while Rocky runs with the
# NIC (a rollback cannot take it back then, plan section 9); else the rollback,
# which starts Rocky only after this run's own stop.
# shellcheck disable=SC2016 # the $ fields are awk's, not the shell's
JOURNAL_AWK='
function debt(s) { print s; n++ }
function settle() { split("", cut); split("", open); guest = 0; conf = 0 }
!/^[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9]Z [a-z]/ { bad[NR] = 1; next }
{ k = ($3 == "vol" || $3 == "attempt") ? $3 " " $4 : $3; ok = $4 == "rc=0" }
$2 == "closed-by-hand" && $3 == "line" { delete bad[$4]; next }
$2 == "undone" { settle(); rocky = 0; next }
$2 == "result" && (k == "W9" || k == "undo-w3") && ok && !canary { settle(); undo = 0; next }
$2 == "rocky-seen-running" { rocky = 0; next }
$2 == "intent" && k == "rocky-stopped" { rocky = 2; next }
$2 == "intent" && k == "rocky-started" { rocky = 1; next }
$2 == "result" && k == "rocky-started" && ok { rocky = 0; next }
$2 == "intent" && k == "guest0-started" && !canary { guest = 1; next }
$2 == "result" && k == "guest0-started" && !canary { guest = 0; next }
$2 == "result" && k == "rocky-conf-w0" && ok && !canary { conf = 0; next }
$2 == "intent" && k != "W0" { if (k !~ /^vol /) cut[k] = 1; if (k ~ changes) open[k] = 1; if (k == "W3") conf = 1; if (k == "undo-w3") undo = 1; next }
$2 == "result" { delete cut[k] }
END {
	for (l in bad) { debt("line " l); if (!first || l + 0 < first) first = l + 0 }
	if (rocky == 2) debt("rocky stopped")
	if (rocky == 1) debt("rocky starting")
	if (guest) debt("open guest0")
	for (k in cut) debt("cut " k)
	for (k in open) if (!(k in cut)) debt("open " k)
	if (n) print "way " (first ? "close " first : undo ? "undo-w3" : (conf && !rocky) ? "w9" : "rollback")
}'
# journal_debt DIR [RUN]: what the journal of the NFS7 window, guest gate or
# canary (RUN names one: CANARY_CHANGES) in DIR shows
# done and not undone, one line each (rocky stopped, rocky starting, cut STEP: it
# began and has no result, open WHAT, line N: no journal line, unread WHY), then
# "way KIND" (JOURNAL_AWK). Nothing: it owes nothing. What cannot be read is a
# debt; with no journal to read, the way is "look": a person finds the folder or
# the journal (no command can run without it). A folder without a journal did
# nothing (the first intent makes it), as long as its state names no step but W0;
# with such a step a missing journal, and an empty one (R2), is a debt.
journal_debt() {
	local j=$1/journal changes=$CHANGES canary=0
	[[ ${2-} != canary-* ]] || changes=$CANARY_CHANGES canary=1
	if ! { [ -d "$1" ] && [ -r "$1" ] && [ -x "$1" ]; }; then
		printf '%s\n' "unread its folder $1 is not there or cannot be read" 'way look'
	elif [ ! -e "$j" ] && [ ! -L "$j" ]; then
		no_step_ran "$1" || printf '%s\n' "unread $j is missing, but a step ran" 'way look'
	elif [ ! -f "$j" ] || [ ! -r "$j" ]; then
		printf '%s\n' "unread $j cannot be read" 'way look'
	elif [ ! -s "$j" ] && ! no_step_ran "$1"; then
		# What a crash of this machine leaves before the first lines are on its disk.
		printf '%s\n' "unread $j is empty, but a step ran" 'way look'
	else
		tr '\0' '?' <"$j" | awk -v changes="$changes" -v canary="$canary" "$JOURNAL_AWK" | LC_ALL=C sort
	fi
}
no_step_ran() {
	[ ! -e "$1/state.json" ] || python3 -c 'import json,sys; sys.exit(any(k != "W0" for k in json.load(open(sys.argv[1]))))' "$1/state.json" 2>/dev/null
}
# debt_text DIR [RUN]: journal_debt in words.
debt_text() {
	journal_debt "$1" "${2-}" | sed -n 's/^rocky stopped$/Rocky is stopped by this run and not started since/p
		s/^rocky starting$/its start of Rocky began and nothing proves it/p
		s/^cut \(.*\)$/\1 was cut off/p; s/^open \(.*\)$/\1 is not undone/p; s/^unread //p
		s/^line \(.*\)$/line \1 is no journal line (cut by a full disk?)/p' | paste -sd ';' - | sed 's/;/; /g'
}
# run_parents: the folders that hold runs: the usual one, this run's, and those
# of the runs that the lock names (another checkout, --evidence elsewhere).
run_parents() {
	local d kind
	{
		echo "$REPO/docs/lab/results"
		[ -z "$E" ] || dirname "$E"
		lock_read | while IFS=$'\t' read -r _ kind d; do [ "$kind" = unread ] || dirname "$d"; done
	} | sort -u
}
known_runs() {
	local at d
	run_parents | while IFS= read -r at; do
		for d in "$at"/*/; do
			d=${d%/}
			[ -z "$(run_of "$d")" ] || printf '%s\n' "$d"
		done
	done
}
# run_of DIR: its run, from the file `run`, else from the folder's name.
run_of() {
	local run='' name=${1##*/}
	[ ! -f "$1/run" ] || IFS= read -r run <"$1/run"
	if [[ $run =~ ^$RUN_NAME$ ]]; then
		echo "$run"
	elif [[ $name =~ ^([0-9]{8})-(fence|power-cut|guest-vm|native-suite)-(r[0-9]{1,2})$ ]]; then
		echo "${BASH_REMATCH[2]}-${BASH_REMATCH[1]}-${BASH_REMATCH[3]}"
	fi
}
# debt_of DIR: none (no window), done (finish passed after it), closed (by
# hand, after it), owes, or unread, which counts as owing: a state that is not a
# file of complete, plain lines, or one that knows no window although a journal
# (only a window writes one) or the lock does: it is older than they are.
debt_of() {
	local s=unread kind d
	if [ -r "$1" ] && [ -x "$1" ] && [ -f "$1/state" ]; then
		s=$({ tr '\0' '?' 2>/dev/null <"$1/state" || echo '?'; } 2>/dev/null | awk '
			/^[0-9]+ finish passed$/ {s = "done"; next}
			/^[0-9]+ finish closed by hand: ./ {s = "closed"; next}
			!/^[0-9]+ [a-z0-9-]+ (started|passed|failed)$/ {s = "unread"; next}
			$2 == "window" || $2 == "finish" {s = "owes"}
			END {print s ? s : NR ? "none" : "unread"}')
	fi
	if [ "$s" = none ]; then
		[ ! -e "$1/journal" ] || s=unread
		while IFS=$'\t' read -r _ kind d; do
			if [ "$kind" = window ] && [ "$d" -ef "$1" ]; then s=unread; fi
		done < <(lock_read)
	fi
	echo "$s"
}
# finish_command DIR RUN: works from any directory.
finish_command() {
	local top=${1%/docs/lab/results/*} kind priv
	[[ $2 =~ ^$RUN_NAME$ ]] || return 1
	kind=${BASH_REMATCH[1]}
	if [ "$1" = "$top/docs/lab/results/${BASH_REMATCH[2]}-$kind-r${BASH_REMATCH[3]}" ]; then
		printf 'cd %q && tools/lab/%s-window.sh finish --run %s' "$top" "$kind" "$2"
	else
		printf 'cd %q && tools/lab/%s-window.sh finish --run %s --evidence %q' "$REPO" "$kind" "$2" "$1"
	fi
	priv=$(plan_lines "$1" 2>/dev/null | sed -n '$s/^[0-9a-f]*  \(\/.*\)\/hfs-[a-z.]*$/\1/p')
	[ -z "$priv" ] || [ "$priv" = "$HOME/hfs-$2" ] || printf ' --private %q' "$priv"
	echo ' --apply'
}
# undo_command KIND RUN DIR: the way out (line_kind) as a command that works from
# any directory, whatever the copy's mode. A gate's runs from the copy its plan made: its cleanup never
# starts a VM. A canary's likewise, from its driver's copy (canary-window.sh,
# CN5). A window's needs a checkout that can start Rocky (checkout_for).
undo_command() {
	local at driver
	if [[ $2 == canary-* ]]; then driver='canary-window.sh'; else driver='guestgate.sh'; fi
	case $1 in
	cleanup)
		printf 'bash %q/reviewed/tools/lab/%s cleanup --run %s --evidence %q --apply\n' "$3" "$driver" "$2" "$3"
		return
		;;
	look)
		echo "bring the folder or its journal back (git log --all --oneline -- $3, git stash list, another checkout), then owed again; a person decides, no command can run without it"
		return
		;;
	esac
	at=$(checkout_for "$3") && at=$(printf 'cd %q' "$at") || at='cd <a checkout of this repository: one with tools/lab/vms.sh>'
	case $1 in
	close\ *) printf 'a person reads line %s and the lines around it in %q/journal, looks at Rocky and f3, decides what it was, then closes it: %s && tools/lab/nfs7-window.sh close-line --line %s --run %s --evidence %q --apply\n' "${1#close }" "$3" "$at" "${1#close }" "$2" "$3" ;;
	undo-w3) printf '%s && tools/lab/nfs7-window.sh undo-w3 --run %s --from %s --evidence %q --apply\n' "$at" "$2" "$(undo_from "$3")" "$3" ;;
	w9) printf '%s && tools/lab/nfs7-window.sh cleanup --run %s --evidence %q --apply\n' "$at" "$2" "$3" ;;
	*) printf '%s && tools/lab/nfs7-window.sh rollback --run %s --evidence %q --apply\n' "$at" "$2" "$3" ;;
	esac
}
# checkout_for DIR: a checkout with vms.sh, which the window's plan hashes and
# its start of Rocky calls: the gate's (CHECKOUT, from its plan), this one, or
# the one that holds DIR. A gate's own copy has none (review round 2, G6).
checkout_for() {
	local c
	for c in "${CHECKOUT-}" "$REPO" "${1%/docs/lab/results/*}"; do
		if [ -n "$c" ] && [ -f "$c/tools/lab/vms.sh" ]; then
			printf '%s\n' "$c"
			return 0
		fi
	done
	return 1
}
# undo_from DIR: the run whose W3 the undo-w3 run in DIR undoes (its journal).
undo_from() {
	local f
	f=$(sed -n 's/^[^ ]* undo-w3-from \(nfs7-[0-9]*-r[0-9]*\)$/\1/p' "$1/journal" 2>/dev/null | tail -n 1)
	echo "${f:-<the run whose W3 it undoes>}"
}
# way_word KIND [RUN]: as owed names it. A canary (RUN) has no rollback: what is
# not a person's close-line is its cleanup, a lost folder too.
way_word() {
	case $1 in w9 | cleanup) echo CLEANUP ;; undo-w3) echo UNDO-W3 ;; close\ *) echo CLOSE-LINE ;; *)
		if [[ ${2-} == canary-* ]]; then echo CLEANUP; else echo ROLLBACK; fi
		;;
	esac
}
# own_line RUN DIR: an NFS7 window's or a gate's line of this driver's own folder:
# no debt to it, and its new line takes its place. The folder only: a second
# folder of the same run name is another journal and does not settle the first
# one's debt (review round 3, H5).
own_line() { [ -n "${E-}" ] && [ "$2" -ef "$E" ]; }
# owing: one line for every run but this one that owes a finish or its way
# out, and for everything that could not be found or read.
owing() {
	local at d run why
	run_parents | while IFS= read -r at; do
		if [ -e "$at" ] && ! ls "$at/" >/dev/null 2>&1; then say "OWES FINISH ? (the folder $at cannot be read, so its runs are unknown)"; fi
	done
	known_runs | while IFS= read -r d; do
		if [ -n "$SELF" ] && [ "$d" -ef "$SELF" ]; then continue; fi
		case $(debt_of "$d") in
		owes) why="its window began, no 'finish passed'" ;;
		unread) why='its state is missing, damaged or older than its window' ;;
		*) continue ;;
		esac
		run=$(run_of "$d")
		say "OWES FINISH $run ($why): $(finish_command "$d" "$run")"
	done
	lock_read | awk -F '\t' '$2 != "nothing" && !seen[$1, $3, $2 == "unread"]++' | while IFS=$'\t' read -r run why d; do
		if [ "$why" = unread ]; then
			say "OWES FINISH ? ($LOCK is empty or damaged, so a run elsewhere may be missed). Look for its folder, *-fence-r*, *-power-cut-r*, *-guest-vm-r* or *-native-suite-r*, on another branch, in git stash list and in another checkout"
		elif [[ $why =~ ^(rollback|w9|undo-w3|cleanup|(cleanup-)?(look|close\ [0-9]+))$ ]]; then
			if ! own_line "$run" "$d"; then
				why=${why#cleanup-}
				say "OWES $(way_word "$why" "$run") $run (its journal $d/journal: $(debt_text "$d" "$run")): $(undo_command "$why" "$run" "$d")"
			fi
		elif [ ! -d "$d" ]; then
			say "OWES FINISH $run (its folder $d is not there, so nothing says whether Rocky is down). Look for it on another branch (git log --all --oneline -- $d), in git stash list, or in another checkout that was moved; bring it back, then run owed again"
		elif [ -z "$(run_of "$d")" ]; then
			say "OWES FINISH $run (its folder $d holds no run). Look for its files on another branch, in git stash list or in another checkout; bring them back, then run owed again"
		fi
	done
}
# closed_runs: when and why a run's debt was closed by hand.
closed_runs() {
	local d t rest
	known_runs | while IFS= read -r d; do
		[ "$(debt_of "$d")" = closed ] || continue
		grep -aE '^[0-9]+ finish closed by hand: ' "$d/state" | tail -n 1 | {
			read -r t rest
			say "CLOSED BY HAND $(run_of "$d") $(date -u -d "@$t" +%Y-%m-%dT%H:%M:%SZ): ${rest#finish closed by hand: }"
		}
	done
}
# fence_owed: a living driver first, then every run. It takes no lock, writes
# nothing and needs no unchanged checkout. 0 only for "none of the N runs".
fence_owed() {
	local runs list log live=0
	runs=$(known_runs)
	list=$(owing)
	if [ -e "$LOCK" ] && ! flock -s -n "$LOCK" true; then
		live=1
		log=$(head -n 1 "$LOCK" | tr '\0' '?' | sed -n 's/^pid .*, log \(\/.*\)$/\1/p') # its own line (vc5)
		say "A DRIVER LIVES ($(head -n 1 "$LOCK" | tr '\0' '?')). Start nothing. Follow it to its RESULT line${log:+: tail -F $log}"
	fi
	[ -z "$list" ] || say "$list"
	closed_runs
	[ -z "$list" ] && [ "$live" = 0 ] || return 1
	[ -n "$runs" ] || { say "NO RUN in $(run_parents | paste -sd ' ' -): is this the checkout of the exercise?"; return 1; }
	[ -n "$(lock_read)" ] || { say "NO RECORD of a driver of this user ($LOCK): a run elsewhere, or of another user, would not be seen. The runs here owe nothing"; return 1; }
	say "none of the $(wc -l <<<"$runs") runs in $(sed 's/\/[^/]*$//' <<<"$runs" | sort -u | paste -sd ' ' -) owes a finish"
}

# note_plan: a planned run has a state from now on, so a missing one is a loss.
note_plan() { echo "$(date +%s) plan passed" >"$E/state"; }
# take_lock: the kernel drops the lock with the last process that holds it, so
# a dead driver leaves none; a remote call of a killed driver holds it until
# that call ends. It is on a descriptor of its own (LOCK_FD, 10 or more), so a
# driver's fd 9 stays the driver's (vc5). In a read-only home it is opened
# only for reading: flock works on that too, so a finish or an undo still runs
# alone. note_lock then fails, and every other step is refused.
take_lock() {
	[ -e "$LOCK" ] || echo 'no run yet' >>"$LOCK" # an empty file is a damaged one
	{ exec {LOCK_FD}<>"$LOCK"; } 2>/dev/null || exec {LOCK_FD}<"$LOCK" || die "cannot open $LOCK"
	flock -n "$LOCK_FD" || die "another driver holds $LOCK: $(cat "$LOCK"). Start nothing. Look at it first (ps -p PID; tail -F its log). If that pid is gone, its last call or its finish still goes on: follow the log to its end, then look again"
}
# lock_closed: the first thing in a child that can outlive its driver (a job
# in the background, a tee): without the lock's descriptor, it does not keep
# the lock of a killed driver from the next one, its finish included. Nothing
# without a lock (a dry run).
lock_closed() { [ -z "${LOCK_FD-}" ] || exec {LOCK_FD}>&-; }
# note_lock [end|ended]: only a driver that was not refused writes its name into
# the lock. Every run that owes stays named, and so does what could not be read
# or found: its folder may go away, or was away already. At the end of a run
# that owes nothing any more the line says so: then its folder may go. end: a
# fence run, by its state; ended: an NFS7 window, a gate or a canary, by its journal
# (journal_debt), never by the step that ended. An NFS7 window's, a gate's or a canary's line
# that owes stays until a later line of the same run ($E) takes its place.
# LOCK_LOG: the log to follow, if not $E/driver.log (an NFS7 window's step log).
note_lock() {
	local keep dry='' ended='' run kind d
	keep=$({
		known_runs | while IFS= read -r d; do
			case $(debt_of "$d") in owes | unread) echo "owes a finish: $(run_of "$d"), log $d/driver.log" ;; esac
		done
		lock_read | while IFS=$'\t' read -r run kind d; do
			case $kind in
			nothing) ;;
			unread) echo 'an earlier content of this file was lost' ;;
			rollback | w9 | undo-w3 | look | close\ *) own_line "$run" "$d" || echo "owes a rollback: $run, log $d/journal" ;;
			cleanup*) own_line "$run" "$d" || echo "owes a cleanup: $run, log $d/journal" ;;
			*) if [ ! -d "$d" ] || [ -z "$(run_of "$d")" ]; then echo "owes a finish: $run, log $d/driver.log"; fi ;;
			esac
		done
	} | sort -u)
	SINCE=${SINCE:-$(stamp)}
	[ "$APPLY" = 1 ] || [ "$ACTION" = facts ] || dry=' (dry run)'
	case ${1-} in
	ended) [ -n "$(journal_debt "$E" "$FRUN")" ] || ended=', owes nothing' ;;
	end) if [[ $(debt_of "$E") =~ ^(done|closed)$ ]]; then ended=', owes nothing'; fi ;;
	esac
	printf '%s\n' "pid $$, $FRUN $ACTION$dry since $SINCE$ended, log ${LOCK_LOG:-$E/driver.log}" ${keep:+"$keep"} >"$LOCK.new" &&
		sync "$LOCK.new" || { rm -f "$LOCK.new"; return 1; }
	lock_copy
}
# lock_copy: a full disk must not empty the lock (zc5). The new text is
# written beside it first (note_lock), then copied into it, never renamed over
# it: flock holds the inode, so the holder would keep the old file and the next
# driver would lock the new one, and both would run. The copy writes over the
# old text instead of cutting it first, and only then cuts it to the new
# length. Until all that has worked the copy beside stays, and lock_read reads both.
lock_copy() {
	local n
	n=$(wc -c <"$LOCK.new") && cat "$LOCK.new" 1<>"$LOCK" && truncate -s "$n" "$LOCK" && sync "$LOCK" || return 1
	rm -f "$LOCK.new"
}
