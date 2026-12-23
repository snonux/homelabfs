# shellcheck shell=bash
# fence-owed.sh (task 7b5): which run may have left Rocky down. Sourced by
# fence-window.sh and nfs7-window.sh, and so by every driver that sources one
# of them (o55's power-cut-window.sh, qc5's guest-vm-window.sh, guestgate.sh);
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
# names itself in the file (its run is OTHER_RUN). It owes no finish, but its
# line owes its own way out (rollback, cleanup) until an apply of that run passes
# and writes ", owes nothing" behind it (note_lock ended): a killed or failed step
# may have left Rocky down or the jail up.

LOCK=$HOME/.hfs-fence.lock # one driver per workstation user, whatever the run or checkout
# shellcheck disable=SC2088 # written into the evidence as it is
TILDE='~/'
RUN_NAME='(fence|power-cut|guest-vm)-([0-9]{8})-r([0-9]{1,2})'
OTHER_RUN='nfs7-[0-9]{8}-r[0-9]{1,3}' # no group: LOCK_LINE's groups keep their numbers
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
# lock_lines FILE: KIND is nothing (that run ended and owed nothing), window
# (its window had begun), step, rollback (an NFS7 window's apply without an
# end), cleanup (a guest gate's), or unread for a line, or an empty file, that
# names no folder.
lock_lines() {
	local l kind n=0
	{ tr '\0' '?' <"$1"; } 2>/dev/null | {
		while IFS= read -r l || [ -n "$l" ]; do
			n=1
			[ "$l" != 'no run yet' ] || continue
			if [[ $l =~ $LOCK_LINE ]]; then
				case "${BASH_REMATCH[6]}${BASH_REMATCH[7]}${BASH_REMATCH[8]}" in
				'' | window | finish | close-by-hand) kind=window ;;
				rollback | cleanup) kind=${BASH_REMATCH[8]} ;;
				*) kind=step ;;
				esac
				[[ ${BASH_REMATCH[2]} != nfs7-* ]] || case ${BASH_REMATCH[6]} in gate-*) kind=cleanup ;; *) kind=rollback ;; esac
				[ -z "${BASH_REMATCH[13]}" ] || kind=nothing
				printf '%s\t%s\t%s\n' "${BASH_REMATCH[2]}${BASH_REMATCH[9]}" "$kind" "${BASH_REMATCH[14]}"
			else
				printf '?\tunread\t%s\n' "$l"
			fi
		done
		[ "$n" = 1 ] || printf '?\tunread\t-\n'
	}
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
	elif [[ $name =~ ^([0-9]{8})-(fence|power-cut|guest-vm)-(r[0-9]{1,2})$ ]]; then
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
# undo_command rollback|cleanup RUN DIR: the way out of an NFS7 window, or of a
# guest gate, whose later actions run from the copy that its plan made.
undo_command() {
	if [ "$1" = rollback ]; then
		printf 'cd %q && tools/lab/nfs7-window.sh rollback --run %s --evidence %q --apply\n' "$REPO" "$2" "$3"
	else
		printf '%q/reviewed/tools/lab/guestgate.sh cleanup --run %s --evidence %q --apply\n' "$3" "$2" "$3"
	fi
}
# own_line RUN DIR: an NFS7 window's or a gate's line of this driver's own run
# (FRUN), or of its folder: no debt to it, and its new line takes its place. On
# the hosts a run's things are named by the run (/var/tmp/hfs-nfs7-RUN).
own_line() { [ "$1" = "${FRUN-}" ] || { [ -n "${E-}" ] && [ "$2" -ef "$E" ]; }; }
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
			say "OWES FINISH ? ($LOCK is empty or damaged, so a run elsewhere may be missed). Look for its folder, *-fence-r*, *-power-cut-r* or *-guest-vm-r*, on another branch, in git stash list and in another checkout"
		elif [ "$why" = rollback ] || [ "$why" = cleanup ]; then
			if ! own_line "$run" "$d"; then
				say "OWES ${why^^} $run (its last apply in $LOCK has no end: it was cut off or did not pass$([ "$why" = cleanup ] || echo ', and Rocky may be down')): $(undo_command "$why" "$run" "$d")"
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
# fence run, by its state; ended: an NFS7 window's or a gate's apply that passed.
# An NFS7 window's or a gate's line without an end stays until a later line of
# the same run ($E) takes its place. LOCK_LOG: the log to follow, if not
# $E/driver.log (an NFS7 window's step log).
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
			rollback | cleanup) own_line "$run" "$d" || echo "owes a $kind: $run, log $d/journal" ;;
			*) if [ ! -d "$d" ] || [ -z "$(run_of "$d")" ]; then echo "owes a finish: $run, log $d/driver.log"; fi ;;
			esac
		done
	} | sort -u)
	SINCE=${SINCE:-$(stamp)}
	[ "$APPLY" = 1 ] || [ "$ACTION" = facts ] || dry=' (dry run)'
	case ${1-} in
	ended) ended=', owes nothing' ;;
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
