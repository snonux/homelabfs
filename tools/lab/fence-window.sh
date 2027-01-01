#!/bin/bash
# fence-window.sh (task 7b5): the workstation driver of the isolated fence
# exercise. docs/lab/Fence-exercise-sheet.md binds; read it first.
#
#   fence-window.sh plan      --run RUN --bin HFS-FENCE
#   fence-window.sh facts     --run RUN [--no-target REASON] (read-only; --no-target: below)
#   fence-window.sh install   --run RUN [--apply]
#   fence-window.sh window    --run RUN [--apply]
#   fence-window.sh finish    --run RUN [--apply]         (repeatable)
#   fence-window.sh finish    --run RUN --close-by-hand REASON [--apply] (a debt that finish cannot end; Rocky runs)
#   fence-window.sh uninstall --run RUN [--reviewed] [--apply]
#   fence-window.sh owed                                  (which run may have left Rocky down; read-only)
#
# RUN is fence-YYYYMMDD-rN. --evidence DIR and --private DIR replace
# docs/lab/results/YYYYMMDD-fence-rN and $HOME/hfs-RUN (key and binary).
# Without --apply a step only runs read-only checks and prints each change.
#
# --no-target REASON, for the other drivers built on this one too: a person states
# that the host to which zrepl copies f3 is out. REASON is one line of text without
# names or addresses; it stays in the evidence (no-target.txt). Then facts and this
# run's finish take a push job whose target does not answer, or none, and nothing
# else that is wrong. Without it replication has to be done. Each facts says it anew.
#
# Rocky and the memory rule come from nfs7-window.sh (rocky_stop,
# rocky_start, rocky_wait), the VM commands from vms.sh. Nothing here forces
# a VM off, starts a guest beside Rocky or Rocky beside a guest, or opens a
# connection to f2 (the received sink).
# One driver at a time ($HOME/.hfs-fence.lock). Output goes to driver.log in
# the evidence. `window` always ends in `finish`. Exit: 0 passed, 1 STOP, 2
# refused, 3 a dry run (install, window, finish or uninstall without --apply):
# its checks passed and nothing was done, so it is never 0. `owed`: 0 if no run
# owes a finish, else 1.
# shellcheck disable=SC2034 # E, STEP and AF are nfs7-window.sh's.
# shellcheck source=tools/lab/nfs7-window.sh
source "$(dirname "${BASH_SOURCE[0]}")/nfs7-window.sh"

# Every ssh of this driver, of nfs7-window.sh and of vms.sh (an exported
# function reaches that child; both files stay unchanged): its own connection,
# given up after 15 s of silence and cut after a fixed time. A cut call may go
# on on f3: fence-host.sh's *-down checks look for it. hfs-fence starts ssh
# itself and has its own bounds.
export FENCE_CALL=${HFS_FENCE_CALL:-150} FENCE_VMS_CALL=${HFS_FENCE_VMS_CALL:-300}
ssh() {
	local rc=0 limit=$FENCE_CALL
	case $0 in */vms.sh) limit=$FENCE_VMS_CALL ;; esac
	timeout -k 5 "$limit" ssh -o ConnectTimeout=10 -o ServerAliveInterval=5 -o ServerAliveCountMax=3 \
		-o ControlMaster=no -o ControlPath=none "$@" || rc=$?
	case $rc in 124 | 137) echo "remote call cut after $limit s" >&2 ;; esac
	return "$rc"
}
export -f ssh

FENCE_TOOLS=(tools/lab/fence-window.sh tools/lab/fence-host.sh tools/lab/nfs7-window.sh tools/lab/nfs7-rocky.sh
	tools/lab/vms.sh tools/lab/rocky-iormesh-check.sh internal/fencebroker/sshexec/hfs-fence-host.sh
	docs/lab/f3-host-known_hosts docs/lab/f3-known_hosts docs/lab/rocky-known_hosts tools/lab/fence-owed.sh)
HELPER=$REPO/internal/fencebroker/sshexec/hfs-fence-host.sh
CASES=(clean-stop changed-launch lost-supervisor hung-guest lost-connection)
LIMIT=${HFS_FENCE_LIMIT:-2700} # no new case later than this after Rocky's stop
FACTS_AGE=${HFS_FENCE_FACTS_AGE:-3600}
CHECK_AGE=${HFS_FENCE_CHECK_AGE:-60} # Rocky's stop: age of the last look at f3's processes
LATE=${HFS_FENCE_LATE:-600}          # finish: wait for a late stop of Rocky
GUEST_WAIT=${HFS_FENCE_GUEST_WAIT:-180}
CUT=${HFS_FENCE_CUT:-40} # lost-connection: seconds without SSH
TICK=${HFS_FENCE_TICK:-2}
RETRY=${HFS_FENCE_RETRY:-600}   # finish: how long a failing call is repeated
SETTLE=${HFS_FENCE_SETTLE:-240} # after a stop request, "running" means nothing earlier than this
RUN_MAX=300                     # one exercise; its own bound is about 150 s
FRUN='' PRIV='' REVIEWED=0 FENCE_PID='' FAILS=0 NEWBOOT=0 TAIL='' OWED=0 WHY=''
SELF='' UNASKED=0 # this run's folder; 1 once Rocky's stop was cancelled before the request
CLOSING=0 REASON='' # finish --close-by-hand
NOTARGET=''         # facts --no-target
# The lock, and which runs owe a finish.
# shellcheck source=tools/lab/fence-owed.sh
source "$LAB/fence-owed.sh"
exec 8>&1

# say: to the log; to the terminal if the log cannot be written. A reader that
# is gone never fails a step. The log is committed to a public repository, so
# it names neither the local user nor the workstation: the home directory
# becomes ~ (a printed command still works), and Rocky's `who`, which
# nfs7-window.sh's rocky_stop prints and which says from where, is left out.
say() {
	local s=$*
	s=${s//"$HOME/"/"$TILDE"}
	case $s in *'(who): '*) s="${s%%'(who): '*}(who), see who on Rocky" ;; esac
	printf '%s\n' "$s" 2>/dev/null || printf '%s\n' "$s" 2>/dev/null >&8 || true
}
# die replaces nfs7-window.sh's: a refusal also names the runs that owe a finish.
die() {
	printf 'REFUSED %s\n' "$*" >&2
	owing >&2
	exit 2
}
# again SECONDS CMD...: repeat it until it works or the time is up.
again() {
	local t0 max=$1
	shift
	t0=$(now)
	until "$@"; do
		[ $(($(now) - t0)) -lt "$max" ] || return 1
		sleep "$TICK"
	done
}

# start_log: the driver writes only to its log. A tail shows it on the
# terminal; if the terminal, a pipe or the tail dies, the driver goes on.
# Signals that would end or stop a shell without a word are ignored, first of
# all Ctrl-\ and Ctrl-Z. This comes before the tail and every other ( ... ):
# a subshell inherits an ignored signal, but not the driver's traps, nor
# that bash itself ignores QUIT.
start_log() {
	local at
	trap '' PIPE QUIT TSTP TTIN TTOU USR1 USR2
	# On a full evidence disk this and every record keep Rocky down (zc5).
	echo "== $(stamp) $ACTION apply=$APPLY pid $$" >>"$E/driver.log" || die "cannot write $E/driver.log (a full disk?)"
	# After the last refusal. finish goes on without its name in the lock: a lock
	# that cannot be written must not keep Rocky down.
	note_lock || [ "$ACTION" = finish ] || die "cannot write $LOCK"
	at=$(($(wc -c <"$E/driver.log") + 1))
	(
		trap '' INT TERM HUP
		exec tail -c "+$at" -s 0.2 -f --pid=$$ "$E/driver.log" 2>/dev/null 8>&- {LOCK_FD}>&-
	) &
	TAIL=$!
	exec >>"$E/driver.log" 2>&1
	trap on_exit EXIT
}
# on_exit: whatever ended the driver, a window that was begun gets its finish.
# Only SIGKILL and a dead workstation escape this.
on_exit() {
	local rc=$?
	trap '' INT TERM HUP
	# A signal can come while a function runs with redirected output.
	exec </dev/null >>"$E/driver.log" 2>&1
	if [ "$OWED" = 1 ]; then
		OWED=0 rc=1
		say "the window ends early (${WHY:-unexpected exit}): finish follows"
		mark window failed
		end_well
		lock_end
		say "RESULT STOP $ACTION"
	fi
	sleep 0.5
	kill -KILL "$TAIL" 2>/dev/null
	exit "$rc"
}
# lock_end: the end of a step in the lock; one that cannot be written is named,
# also after a signal (zc5).
lock_end() {
	note_lock end && return 0
	say "STOP: the step has ended, but $LOCK cannot be written: the lines above say how it ended. Clear that (a full disk?), then run owed"
	return 1
}
# end_well: finish, in a subshell, so that its unexpected end is still
# reported, with Rocky's state. No runner of a failed case is left before it.
end_well() {
	local rc=0
	trap '' INT TERM HUP
	end_runner
	(fence_finish) || rc=$?
	if [ "$rc" != 0 ]; then say "Rocky on f3 now: $(rocky_now). finish has not passed"; fi
	return "$rc"
}

fence_usage() {
	sed -n '5,12p' "${BASH_SOURCE[0]}" >&2
	owing >&2
	exit 2
}
fence_parse() {
	ACTION=${1-}
	[ $# -gt 0 ] && shift
	while [ $# -gt 0 ]; do
		case $1 in
		--apply) APPLY=1 AF=(--apply) ;;
		--reviewed) REVIEWED=1 ;;
		--run | --bin | --evidence | --private | --close-by-hand)
			[ $# -ge 2 ] || fence_usage
			case $1 in
			--run) FRUN=$2 ;; --bin) BIN=$2 ;; --evidence) E=$2 ;; --private) PRIV=$2 ;;
			--close-by-hand) CLOSING=1 REASON=$2 ;;
			esac
			shift
			;;
		*) fence_usage ;;
		esac
		shift
	done
	[ "$ACTION" != owed ] || return 0
	[ "$CLOSING" = 0 ] || [ "$ACTION" = finish ] || fence_usage
	[[ $FRUN =~ ^fence-([0-9]{8})-r([0-9]{1,2})$ ]] || fence_usage
	E=${E:-$REPO/docs/lab/results/${BASH_REMATCH[1]}-fence-r${BASH_REMATCH[2]}}
	PRIV=${PRIV:-$HOME/hfs-$FRUN}
	# The reused nfs7 tools want their own form of run name; they only read.
	RUN=nfs7-${BASH_REMATCH[1]}-r$((900 + 10#${BASH_REMATCH[2]}))
	[[ $E == /* && $PRIV =~ ^/[A-Za-z0-9._/-]+$ ]] || die '--evidence and --private must be plain absolute paths'
	SELF=$E
}

# $E/state: "TIME STEP OUTCOME" lines; the last one of a step counts. A torn
# last line (a full disk, a power cut) must not swallow the next one.
mark() {
	[ "$APPLY" = 0 ] && [ "$1" != facts ] && return 0
	if [ -f "$E/state" ] && [ -n "$(tail -c 1 "$E/state" 2>/dev/null | tr '\0' '?')" ]; then echo >>"$E/state" || return 1; fi
	echo "$(now) $1 $2" >>"$E/state"
}
state_lines() { [ ! -f "$E/state" ] || cat "$E/state"; }
marked() { state_lines | awk -v s="$1" '$2 == s {o = $3} END {print (o ? o : "none")}'; }
marked_at() { state_lines | awk -v s="$1" '$2 == s {t = $1} END {print t + 0}'; }

# look_age: seconds since the last look at f3's processes before Rocky's stop.
look_age() { echo $(($(now) - $(cat "$E/before-stop/checked-at" 2>/dev/null || echo 0))); }
# journal replaces nfs7-window.sh's: each line is on the disk before the step
# goes on, so that a power cut of the workstation cannot take back what finish
# needs. rocky_stop writes "intent rocky-stopped" directly before it asks for
# the stop. That is the last moment to cancel: if the look at f3's processes is
# old, or this line cannot be kept.
journal() {
	local age
	[ "$APPLY" = 1 ] || return 0
	if [ "$*" = 'intent rocky-stopped' ]; then
		age=$(look_age)
		[ "$age" -le "$CHECK_AGE" ] || cancel "the look at f3's processes is $age s old, limit $CHECK_AGE"
	fi
	if printf '%s %s\n' "$(stamp)" "$*" >>"$E/journal" && sync "$E/journal" "$E"; then return 0; fi
	[ "$*" != 'intent rocky-stopped' ] || cancel 'the stop could not be noted in the journal'
	return 1
}
# cancel WHY: ends the window before Rocky's stop; on_exit runs finish. The
# journal may hold the request all the same: UNASKED says that it was not sent.
cancel() {
	WHY=$1 UNASKED=1
	say "CANCELLED: Rocky was not asked to stop ($WHY); no guest is started"
	exit 1
}
stop_asked() { [ "$UNASKED" = 0 ] && journaled rocky-stopped; }
# stop_owed: this run asked Rocky to stop, and no start of it by this run passed
# since. Only then does finish start Rocky: once it brought Rocky back, a later
# stop is somebody else's (review round 3, H7). A start that was cut off owes.
stop_owed() {
	stop_asked && [ "$(awk '/ intent rocky-stopped$/ {s = 1} / result rocky-started rc=0$/ {s = 0} END {print s + 0}' "$E/journal")" = 1 ]
}
# stop_to_come: Rocky was asked to stop, and nothing shows that it did or that
# it was started again: it may still go down.
stop_to_come() { stop_asked && ! grep -Eq ' (result rocky-stopped|intent rocky-started)' "$E/journal"; }
# asked_at: when it was asked; now, if that cannot be read.
asked_at() {
	local t
	t=$(awk '/ intent rocky-stopped/ {t = $1} END {print t}' "$E/journal")
	date -d "${t:-now}" +%s 2>/dev/null || now
}
# dry_age: what journal would do at this point, for the dry run.
dry_age() {
	local age
	[ "$APPLY" = 0 ] || return 0
	age=$(look_age)
	need "the look at f3's processes is $age s old where Rocky's stop would be asked for, limit $CHECK_AGE" test "$age" -le "$CHECK_AGE"
	[ "$age" -le "$CHECK_AGE" ]
}

host() { f3_tool fence-host.sh "$@"; }
# host_do: a changing action; a dry run prints it.
host_do() {
	if [ "$APPLY" = 1 ]; then host "$@" apply; else say "+ f3: fence-host.sh $* apply"; fi
}

# --- plan -----------------------------------------------------------------------

fence_plan() {
	local c
	for c in ssh ssh-keygen python3 pkill sha256sum flock timeout tail sync; do type -P "$c" >/dev/null || die "this workstation has no $c"; done
	[ -f "$BIN" ] || die 'plan needs --bin (hfs-fence for this workstation)'
	[ ! -e "$E/plan.sha256sums" ] || die "$E is used: a run number and its folder are never reused"
	[ "$("$BIN" helper-sha256)" = "$(sha_of "$HELPER")" ] || die 'hfs-fence was built with another helper'
	(umask 077 && mkdir "$PRIV") || die "cannot make $PRIV"
	mkdir -p "$E"
	cp "$BIN" "$PRIV/hfs-fence"
	echo "$FRUN" >"$E/run"
	git -C "$REPO" rev-parse HEAD >"$E/commit" 2>/dev/null || echo unknown >"$E/commit"
	(cd "$REPO" && sha256sum "${FENCE_TOOLS[@]}") >"$E/plan.sha256sums"
	echo "$(sha_of "$PRIV/hfs-fence")  ${PRIV/#"$HOME/"/"$TILDE"}/hfs-fence" >>"$E/plan.sha256sums"
	note_plan
	say "plan $E/plan.sha256sums sha256 $(sha_of "$E/plan.sha256sums")"
}
# plan_now: the lines that count for this step. A close by hand runs only the
# scripts, so a lost private folder (hfs-fence) does not bar it.
plan_now() {
	if [ "$CLOSING" = 1 ]; then plan_lines "$E" | grep -v '^[0-9a-f]*  /'; else plan_lines "$E"; fi
}
# fence_plan_ok: names the changed files and, if a finish is owed, the command
# that brings back these alone: the commit's other files stay, evidence too.
fence_plan_ok() {
	local more='' bad f files=() commit
	[ "$(cat "$E/run" 2>/dev/null)" = "$FRUN" ] || die "$E holds no plan of $FRUN"
	# LC_ALL=C: the word FAILED is read below.
	if bad=$(cd "$REPO" && plan_now | LC_ALL=C sha256sum --quiet -c - 2>&1); then return 0; fi
	printf '%s\n' "$bad" >&2
	case $(debt_of "$E") in
	owes | unread)
		commit=$(cat "$E/commit" 2>/dev/null || echo unknown)
		more='. The window began and finish has not passed: ROCKY MAY BE DOWN. Bring back what changed, then finish --apply.'
		while IFS= read -r f; do
			case $f in
			/*) more="$more $f is not in git: build it again at commit $commit." ;;
			*) files+=("$f") ;;
			esac
		done < <(sed -n 's/: FAILED.*$//p' <<<"$bad")
		[ ${#files[@]} = 0 ] || more="$more In $REPO: git checkout $commit -- ${files[*]}"
		;;
	esac
	die "a tool or hfs-fence differs from the reviewed fill$more"
}

# check_step: every refusal of a step, before the log or the lock is written.
check_step() {
	local debt
	debt=$(debt_of "$E")
	case $ACTION in
	facts) [ "$debt" = none ] || die 'the window began: finish needs the baseline that facts would overwrite' ;;
	install)
		facts_fresh || die "install needs facts passed within $FACTS_AGE s"
		[ "$(marked install)" = none ] || die 'install ran already'
		;;
	window)
		[ -z "$(owing)" ] || die 'no new window while another run owes a finish: Rocky may be down. First:'
		[ "$APPLY" = 1 ] || return 0
		[ "$(marked install)" = passed ] || die 'window needs install passed'
		[ "$debt" = none ] || die 'window ran already. If finish has not passed, Rocky may be down: run finish --apply'
		facts_fresh || die "facts are older than $FACTS_AGE s: run facts again"
		[ "$(df -Pk "$E" | awk 'NR == 2 {print $4}')" -ge 102400 ] || die "less than 100 MiB free for $E"
		;;
	finish)
		[ "$APPLY" = 1 ] || [ "$CLOSING" = 1 ] || return 0
		[ "$debt" != none ] || die 'this run had no window, so finish has nothing to do; uninstall undoes the install'
		[ "$debt" != 'done' ] || die 'finish passed already: a guest that runs or a Rocky that is down now is not from this run'
		[ "$debt" != closed ] || die 'this run was closed by hand already: it owes nothing (see owed)'
		[ "$CLOSING" = 0 ] || close_ok
		;;
	uninstall)
		[ "$APPLY" = 1 ] && [ "$REVIEWED" = 0 ] || return 0
		[[ $debt =~ ^(none|done|closed)$ ]] || die 'finish has not passed: Rocky may be down. Run finish --apply first'
		;;
	esac
}

# close_ok: what a close by hand may never contradict, read now: Rocky runs and
# answers, no stop of it is still to come, and nothing shows a guest.
close_ok() {
	[[ $REASON =~ ^[^-[:space:]] ]] && ! [[ $REASON =~ [[:cntrl:]] ]] && [ "$REASON" != REASON ] ||
		die '--close-by-hand needs a reason: one line of text, in quotes'
	mkdir -p "$E/finish"
	[ "$(rocky_now)" = running ] && [[ $("${ROCKY[@]}" 'systemctl is-system-running' </dev/null 2>/dev/null) =~ ^(running|degraded)$ ]] ||
		die 'Rocky does not run, or it or f3 gives no answer: the debt stays'
	[[ $(host rocky-down 2>&1) == *'OK no lifecycle call runs'* ]] ||
		die 'a call that starts or stops Rocky may still run on f3: the debt stays'
	gone guests 0 >&2 || die 'a guest is not proven down: the debt stays'
	stop_settled
}
# stop_settled: as in late_stop, "running" is an answer only SETTLE s after the
# request. Without the journal nobody knows when that was: then three times as
# long after the state's last line.
stop_settled() {
	local left
	if [ ! -f "$E/journal" ]; then
		left=$((3 * SETTLE - $(now) + $(stat -c %Y "$E/state" 2>/dev/null || now)))
	elif stop_to_come; then
		left=$((SETTLE - $(now) + $(asked_at)))
	else
		return 0
	fi
	[ "$left" -le 0 ] || die "Rocky was asked to stop, or may have been, and may still stop: the debt stays. The same command again in $left s"
}
# fence_close: ends the debt without a finish. It only writes why; who it was,
# the commit of the evidence says.
fence_close() {
	local line
	line="closed by hand: $REASON"
	if [ "$APPLY" = 0 ]; then
		say "+ $E/state: finish $line"
		return 0
	fi
	mark finish "$line" && sync "$E/state" "$E" || { say "STOP: $E/state does not take the line"; return 1; }
	say "$FRUN: finish $line"
	say 'finish has NOT passed. The key and the helper stay on f3 until uninstall --reviewed --apply'
}

# --- facts: read-only, Rocky running ----------------------------------------------

rocky_look() {
	"${ROCKY[@]}" 'bash -s' <<'EOS'
echo "boot $(cat /proc/sys/kernel/random/boot_id)"
echo "kernel $(uname -r)"
echo "default $(basename "$(grubby --default-kernel)" | sed 's/^vmlinuz-//')"
echo "state $(systemctl is-system-running)"
for u in k3s k3s-agent sshd NetworkManager wg-quick@wg0; do echo "unit $u $(systemctl is-active $u)"; done
systemctl list-units --failed --plain --no-legend | awk '{print "failed " $1}'
systemctl list-units --type=service --state=running --plain --no-legend | awk '{print "running " $1}'
findmnt -n -t nfs,nfs4 | sed 's/^/nfs /'
echo "end"
EOS
}
look_of() { awk -v k="$2" '$1 == k {$1 = ""; sub(/^ /, ""); print}' "$1"; }

need() { # need WHAT CMD...: run it, count a failure, go on.
	local what=$1
	shift
	if "$@"; then
		say "PASS $what"
	else
		say "FAIL $what"
		FAILS=$((FAILS + 1))
	fi
}
others_stopped() {
	local g
	for g in freebsd hfs-test0 hfs-test1 hfs-test2; do [ "$(vm_state_of "$1" "$g")" = Stopped ] || return 1; done
	[ -z "$(foreign_running "$1")" ] && [[ $(vm_state_of "$1" rocky) =~ ^\([0-9]+\)$ ]]
}
look_ok() { # complete, on the kernel the next boot takes, up, without NFS
	[ "$(tail -n 1 "$1")" = end ] && [ "$(look_of "$1" kernel)" = "$(look_of "$1" default)" ] &&
		[[ $(look_of "$1" state) =~ ^(running|degraded)$ ]] && [ -z "$(look_of "$1" nfs)" ]
}
f3_says() { # f3_says ACTION FILE: all of its answer to FILE, the exceptions here
	local rc=0
	host "$1" >"$2" 2>&1 || rc=$?
	grep -E '^(BAD|NOTE|REFUSED)' "$2"
	return "$rc"
}

swap_zero() { # read, and nothing used
	[ "$(snap_section "$1" swap | awk '/^Device/ {read = 1} NR > 1 {used += $3} END {print read ? used + 0 : "unread"}')" = 0 ]
}
# no_pin: pin_state takes a failed look at the pin for "no pin"; this does not.
no_pin() {
	[ "$(pin_state)" = clear ] || return 1
	"${F3[@]}" 'test -e /var/tmp/hfs-nfs7-PINNED' </dev/null
	[ $? = 1 ]
}
# could_start FILE SNAP: rocky_start's admission as after the stop, with
# the memory that fence-host.sh projected into FILE. nfs7-window.sh's own
# projection adds Rocky's configured 12 GiB, which it never holds.
could_start() {
	local avail
	avail=$(awk '$1 == "AFTER-STOP" {print $2}' "$1")
	[[ $avail =~ ^[0-9]+$ ]] || { say 'admission: the memory after the stop is not known'; return 1; }
	project_stopped "$2" "$D/projected.txt"
	admit_rocky "$D/projected.txt" "$avail"
}

# stated_no_target: the last facts of this run was told that there is no target.
stated_no_target() { [ -f "$E/no-target.txt" ] && [[ $(tail -n 1 "$E/no-target.txt") =~ ^[^[:space:]]+Z\ stated\  ]]; }
# state_target: keep what this facts was told. facts is refused once the window
# began, so finish goes by the statement under which Rocky was stopped.
state_target() {
	# A line that was cut off must not swallow the next one (mark does the same).
	if [ -f "$E/no-target.txt" ] && [ -n "$(tail -c 1 "$E/no-target.txt" | tr '\0' '?')" ]; then echo >>"$E/no-target.txt" || return 1; fi
	if [ -n "$NOTARGET" ]; then
		printf '%s stated %s\n' "$(stamp)" "$NOTARGET" >>"$E/no-target.txt" || return 1
		say "STATED: zrepl has no target ($NOTARGET). Nothing of f3 is copied elsewhere: what is lost in this window is lost"
	elif stated_no_target; then
		printf '%s withdrawn\n' "$(stamp)" >>"$E/no-target.txt"
	fi
}
# repl_well F3: done, or without a target as this run's facts was told.
repl_well() {
	if stated_no_target; then repl_done "$1" no-target; else repl_done "$1"; fi
}

upload_right() { "${F3[@]}" 'doas -n tee /dev/null' </dev/null; }

fence_facts() {
	local was=$APPLY
	D=$E/facts FAILS=0 APPLY=0 AF=() STEP=facts/dry
	mkdir -p "$D"
	# What an earlier facts said is over with this one, even if it does not get to its end.
	mark facts started
	state_target || need 'the statement about the replication target is kept (no-target.txt)' false
	need 'every fact on f3 (facts/f3-facts.txt)' f3_says facts "$D/f3-facts.txt"
	need 'doas lets the helper be uploaded (tee)' upload_right
	f3_preflight >"$D/f3.txt" 2>&1
	need 'VM states: Rocky runs, every other VM is Stopped' others_stopped "$D/f3.txt"
	need 'f3 swap 0' swap_zero "$D/f3.txt"
	need 'VNC rescue console' console_ok "$D/f3.txt"
	if [ -n "$NOTARGET" ]; then
		need 'replication has no target, as stated, and no other error' repl_done "$D/f3.txt" no-target
	else
		need 'replication done, no error' repl_done "$D/f3.txt"
	fi
	need 'no NFS7 pin' no_pin
	rocky_look >"$D/rocky.txt" 2>&1
	need 'Rocky baseline (facts/rocky.txt)' look_ok "$D/rocky.txt"
	need 'Rocky LAN' rocky_tool nfs7-rocky.sh lan-check --run "$RUN"
	need 'Rocky boot units' rocky_tool nfs7-rocky.sh boot-check --run "$RUN"
	need 'Rocky could be stopped now (nobody logged in, iormesh clean)' rocky_stop
	need 'Rocky could be started again (13 GiB rule, projected)' could_start "$D/f3-facts.txt" "$D/f3.txt"
	APPLY=$was
	if [ "$FAILS" = 0 ]; then
		mark facts passed
	else
		mark facts failed
		return 1
	fi
}

# could_return: directly before Rocky's stop, read again all that its restart
# and the guest need. Any failure or unread value cancels while Rocky runs.
# f3's processes come last: a session can be opened at any time, and journal
# cancels a stop that comes later than CHECK_AGE s after this look.
# Called in a subshell: its APPLY=0 must not reach the finish after a signal.
could_return() {
	repl_idle || return 1
	D=$E/before-stop FAILS=0 APPLY=0 AF=()
	mkdir -p "$D"
	need 'no NFS7 pin' no_pin
	rocky_look >"$D/rocky.txt" 2>&1
	need 'Rocky is up, on its default kernel, without NFS' look_ok "$D/rocky.txt"
	f3_snapshot >"$D/f3.txt" 2>&1
	need 'VM states: Rocky runs, every other VM is Stopped' others_stopped "$D/f3.txt"
	need 'f3 swap 0' swap_zero "$D/f3.txt"
	now >"$D/checked-at" || return 1
	need 'nothing on f3 bars a start of Rocky or the guest' f3_says before-stop "$D/f3-before.txt"
	need 'Rocky could be started again (13 GiB rule, projected)' could_start "$D/f3-before.txt" "$D/f3.txt"
	[ "$FAILS" = 0 ]
}

# --- installation ---------------------------------------------------------------------

# used FILE: the configuration that hfs-fence reads for the one that the
# evidence shows as FILE. It needs absolute local paths, so it stays with the key.
used() {
	local d=${1%/*}
	echo "$PRIV/${d##*/}-${1##*/}"
}
config() { # config FILE [NAME]: a configuration with fresh UUIDs; FILE is a copy without the local paths
	python3 - "$1" "${2:-hfs-test0}" "$PRIV/key" "$REPO/docs/lab/f3-host-known_hosts" "$(used "$1")" <<'EOF'
import json, sys, uuid
path, name, key, hosts, used = sys.argv[1:]
u = lambda: str(uuid.uuid4())
c = {"ssh": {"address": "10.20.0.133", "user": "paul", "identity_file": key, "known_hosts": hosts},
     "cluster": u(), "clients_enclosed": True,
     "guests": [{"name": name, "node": u(), "incarnation": u(), "launch": u()}]}
with open(used, "x") as f:
    json.dump(c, f, indent=1)
c["ssh"].update(identity_file="key", known_hosts="docs/lab/f3-host-known_hosts")
with open(path, "x") as f:
    json.dump(c, f, indent=1)
EOF
}
blob() { cut -d' ' -f2 "$PRIV/key.pub"; }
hf() { timeout -k 5 "$RUN_MAX" "$PRIV/hfs-fence" "$@"; }

# refused FILE TEXT CMD...: CMD must fail and say TEXT.
refused() {
	local out=$1 text=$2
	shift 2
	if "$@" >"$out" 2>&1; then
		say "FAIL not refused: $*"
		return 1
	fi
	grep -Fq -- "$text" "$out" || { say "FAIL refused for another reason: $(tail -n 1 "$out")"; return 1; }
	say "PASS refused: $text"
}

facts_fresh() { [ "$(marked facts)" = passed ] && [ $(($(now) - $(marked_at facts))) -le "$FACTS_AGE" ]; }

fence_install() {
	if [ "$APPLY" = 0 ]; then
		say "+ ssh-keygen -t ed25519 -f $PRIV/key (this run only)"
		host install-dirs "$FRUN" || return 1
		say "+ upload $HELPER"
		say "+ f3: fence-host.sh install-finish $FRUN $(sha_of "$HELPER") KEY apply"
		say '+ hfs-fence preflight, which must be refused because Rocky runs'
		return 0
	fi
	mkdir -p "$E/install"
	mark install started
	ssh-keygen -q -t ed25519 -N '' -C "$FRUN" -f "$PRIV/key" </dev/null || return 1
	host install-dirs "$FRUN" apply || return 1
	"${F3[@]}" 'doas -n tee /var/db/homelabfs-fence/bin/hfs-fence-host.new' <"$HELPER" >/dev/null || return 1
	host install-finish "$FRUN" "$(sha_of "$HELPER")" "$(blob)" apply || return 1
	# The key, the forced command, the helper and its digest work, and Rocky
	# running is seen: all before anything disruptive.
	config "$E/install/config.json" || return 1
	refused "$E/install/preflight.out" 'rocky is "' hf preflight -config "$(used "$E/install/config.json")" -out "$E/install/enrolment.json" || return 1
	mark install passed
}

key_off() { [ ! -f "$PRIV/key.pub" ] || host_do key-off "$FRUN" "$(blob)"; }
key_stays() {
	local again=$ACTION
	[ "$ACTION" != window ] || again=finish
	say "STOP: the run's key is STILL ENABLED in paul's authorized_keys on f3; repeat $again --apply"
}

fence_uninstall() {
	if [ "$REVIEWED" = 0 ] && ! [[ $(debt_of "$E") =~ ^(none|done|closed)$ ]]; then
		say 'FAIL finish has not passed: Rocky may be down, and uninstall --apply is refused. First: finish --apply'
		return 1
	fi
	[ "$APPLY" = 0 ] || mkdir -p "$E/uninstall"
	key_off || { key_stays; return 1; }
	if [ "$APPLY" = 1 ]; then host launch-dump >"$E/uninstall/launch-dump.txt" || return 1; fi
	if [ "$(marked window)" != passed ] && [ "$(marked window)" != none ] && [ "$REVIEWED" = 0 ]; then
		say 'STOP: the window did not pass: uninstall --apply takes only the key line, the launch records stay on f3. After the review: uninstall --reviewed --apply'
		return 1
	fi
	host_do remove "$FRUN" || return 1
	act rm -f "$PRIV/key" "$PRIV/key.pub"
	mark uninstall passed
}

# --- the guest ----------------------------------------------------------------------------

guest_ssh() { "${GUEST[@]}" "$@" </dev/null; }

# gone rocky|guests SECONDS: wait until nothing on f3 shows Rocky or a guest.
# vm-bhyve's own process outlives the VM for a moment, so callers give time.
gone() {
	local t0
	t0=$(now)
	until host "$1-down" >"$E/$1-down.txt" 2>&1; do
		[ $(($(now) - t0)) -lt "$2" ] || { grep -E 'BAD|REFUSED' "$E/$1-down.txt"; return 1; }
		sleep "$TICK"
	done
}
# start_guest: hfs-test0 only, after Rocky and every guest are proven down, and
# with the record that lets finish stop it. Sets GPID and GSTART.
start_guest() {
	local t0
	if [ "$APPLY" = 0 ]; then
		say '+ f3: fence-host.sh rocky-down; fence-host.sh guests-down (both must pass)'
		say '+ vms.sh --approved-action start-guest0; wait for its ssh'
		return 0
	fi
	gone rocky 30 || { say 'STOP: Rocky is not proven down'; return 1; }
	cp "$E/rocky-down.txt" "$D/"
	guests_gone 30 || { say 'STOP: a guest is not down'; return 1; }
	journal 'intent guest-started' || { say 'STOP: the start of hfs-test0 could not be noted: not started'; return 1; }
	"$LAB/vms.sh" --approved-action start-guest0 >"$D/start.txt" 2>&1 || { tail -n 3 "$D/start.txt"; return 1; }
	t0=$(now)
	until guest_ssh true 2>/dev/null; do
		[ $(($(now) - t0)) -lt "$GUEST_WAIT" ] || { say "STOP: hfs-test0 gives no ssh after $GUEST_WAIT s"; return 1; }
		sleep "$TICK"
	done
	read -r GPID GSTART <<<"$(host guest)"
	[[ ${GPID-} =~ ^[0-9]+$ && -n ${GSTART-} ]] || { say 'STOP: no pid and start of hfs-test0'; return 1; }
	say "hfs-test0 runs: pid $GPID, start $GSTART"
}
# guests_gone: only now is no SIGCONT owed any more.
guests_gone() { gone guests "$1" && rm -f "$E/suspended"; }
# guests_read: GUESTS_WHY says why not: no answer, or an answer that the
# evidence disk does not take (zc5), as rocky_now does.
guests_read() {
	local g out rc=0
	GUESTS_WHY='f3 gives no answer about the guests'
	out=$(f3_snapshot 2>&1) || rc=$?
	printf '%s\n' "$out" >"$E/guests.txt" 2>/dev/null ||
		{ GUESTS_WHY="$E/guests.txt cannot be written (a full disk?): no guest is stopped, Rocky stays down. Free space, then repeat finish --apply"; return 1; }
	[ "$rc" = 0 ] || return 1
	for g in 0 1 2; do [ -n "$(vm_state_of "$E/guests.txt" "hfs-test$g")" ] || return 1; done
}
# others_up: the guests that are not this run's and not Stopped, read now. One
# failed call is no answer: it is repeated.
others_up() {
	local g
	again "$RETRY" guests_read || { echo " hfs-test1 and hfs-test2 (not read: $GUESTS_WHY)"; return; }
	for g in hfs-test1 hfs-test2; do [ "$(vm_state_of "$E/guests.txt" "$g")" = Stopped ] || printf ' %s' "$g"; done
}
# none_ours: this run started no guest, and guests.txt shows all three Stopped.
none_ours() {
	local g
	! journaled guest-started || return 1
	for g in 0 1 2; do [ "$(vm_state_of "$E/guests.txt" "hfs-test$g")" = Stopped ] || return 1; done
}
# stop_guest: graceful only, and only the hfs-test0 this run started. 0 when
# no guest is left. A suspended guest cannot act on any request, so SIGCONT is
# repeated before each.
stop_guest() {
	local own others round
	if [ "$APPLY" = 0 ]; then
		say '+ if this run'"'"'s hfs-test0 runs: vms.sh --approved-action stop-lab, then shutdown -p now inside it'
		return 0
	fi
	if guests_gone 0 >/dev/null; then return 0; fi
	again "$RETRY" guests_read || { say "STOP: $GUESTS_WHY"; return 1; }
	# A session or call that names a guest is nothing to stop. start_rocky
	# still wants guests-down before any start.
	if none_ours; then
		say 'every guest is Stopped and this run started none: nothing to stop'
		return 0
	fi
	own=$(vm_state_of "$E/guests.txt" hfs-test0)
	if [ "$own" != Stopped ] && ! journaled guest-started; then
		say 'STOP: hfs-test0 runs, but this run did not start it: left alone'
		return 1
	fi
	for round in 1 2; do
		resume_guest
		# stop-lab stops all three guests: only if the other two are down now,
		# read before each use, for a round takes minutes.
		others=$(others_up)
		if [ -z "$others" ]; then
			"$LAB/vms.sh" --approved-action stop-lab || say 'vms.sh stop-lab: failed, or not stopped in its bounded wait'
			if guests_gone 10; then return 0; fi
			resume_guest
		else
			say "STOP:$others not stopped, and not this run's: left alone"
			[ "$own" != Stopped ] || return 1
		fi
		say "round $round, second graceful way: shutdown -p now inside hfs-test0"
		guest_ssh 'shutdown -p now' || true
		if guests_gone "$GUEST_WAIT"; then return 0; fi
	done
	return 1
}

# suspend_guest: no SIGSTOP without the record, on the disk, that tells finish
# whom to continue.
suspend_guest() {
	echo "$GPID $GSTART" >"$E/suspended" && sync "$E/suspended" "$E" || { say 'FAIL the suspension could not be noted: nothing is suspended'; return 1; }
	host suspend "$GPID" "$GSTART" apply
}
# resume_guest: repeated while the call fails; a refusal (2: the pid is no
# longer this guest's) is final. The debt stays noted until the guest is
# proven down: a cut suspend call may still act later.
resume_guest() {
	local pid start t0 rc
	[ -f "$E/suspended" ] || return 0
	read -r pid start <"$E/suspended"
	t0=$(now)
	while :; do
		rc=0
		host_do resume "$pid" "$start" || rc=$?
		[ "$rc" != 0 ] || break
		if [ "$rc" = 2 ] || [ $(($(now) - t0)) -ge $((RETRY / 5)) ]; then
			say "hfs-test0 (pid $pid) was not continued"
			return 1
		fi
		sleep "$TICK"
	done
}

# --- the cases -------------------------------------------------------------------------------

enrol() { # fresh UUIDs, preflight, dry run; the enrolled pid must be the running one
	config "$D/config.json" && hf preflight -config "$(used "$D/config.json")" -out "$D/enrolment.json" || return 1
	[ "$(python3 -c 'import json,sys; g=json.load(open(sys.argv[1]))["guests"]; print(len(g), g[0]["name"], g[0]["pid"], g[0]["start"])' "$D/enrolment.json")" = "1 hfs-test0 $GPID $GSTART" ] ||
		{ say 'FAIL the enrolment is not the running guest'; return 1; }
	hf exercise -config "$(used "$D/config.json")" -enrolment "$D/enrolment.json" -target hfs-test0 -run "$FRUN-$C" >"$D/dry-run.out" 2>&1 &&
		grep -q 'matches its enrolment' "$D/dry-run.out" || { say "FAIL dry run: $(tail -n 1 "$D/dry-run.out")"; return 1; }
}
# exercise_bg: the real exercise, in the background; FENCE_PID is hfs-fence.
exercise_bg() {
	journal "intent exercise $C"
	"$PRIV/hfs-fence" exercise -config "$(used "$D/config.json")" -enrolment "$D/enrolment.json" -target hfs-test0 -run "$FRUN-$C" \
		-apply -evidence "$D/exercise" >"$D/exercise.out" 2>&1 8>&- {LOCK_FD}>&- &
	FENCE_PID=$!
}
# runner_ends SECONDS: 0 if hfs-fence has ended by itself in that time.
runner_ends() {
	local t0
	t0=$(now)
	while kill -0 "$FENCE_PID" 2>/dev/null; do
		[ $(($(now) - t0)) -lt "$1" ] || return 1
		sleep 0.2
	done
}
end_runner() {
	[ -n "$FENCE_PID" ] || return 0
	kill "$FENCE_PID" 2>/dev/null
	runner_ends 10 || kill -KILL "$FENCE_PID" 2>/dev/null
	FENCE_PID=''
}
first_observe() {
	local t0
	t0=$(now)
	until grep -q '"step":"observe"' "$D/exercise/journal.jsonl" 2>/dev/null; do
		kill -0 "$FENCE_PID" 2>/dev/null || { say 'FAIL the exercise ended before its first observe'; return 1; }
		[ $(($(now) - t0)) -lt 60 ] || { say 'FAIL no observe within 60 s'; return 1; }
		sleep 0.2
	done
}
# exercise_end OUTCOME...: the result is one of them, with the exit status
# that belongs to it, one stop attempt and never a fence proof.
exercise_end() {
	local rc=0 got
	runner_ends "$RUN_MAX" || { say "FAIL hfs-fence did not end in $RUN_MAX s"; end_runner; return 1; }
	wait "$FENCE_PID" || rc=$?
	FENCE_PID=''
	journal "result exercise $C rc=$rc"
	got=$(python3 -c 'import json,sys; r=json.load(open(sys.argv[1])); print(r["outcome"], r["attempts"], r["fence_proof"], r["target"])' "$D/exercise/result.json" 2>/dev/null) ||
		{ say "FAIL no result: $(tail -n 1 "$D/exercise.out")"; return 1; }
	say "result: $got (rc $rc)"
	case "$got $rc" in
	'STOPPED 1 False hfs-test0 0' | 'UNKNOWN 1 False hfs-test0 1') ;;
	*) say 'FAIL unexpected result'; return 1 ;;
	esac
	[[ " $* " == *" ${got%% *} "* ]] || { say "FAIL want $*"; return 1; }
}
case_clean_stop() {
	host timing >"$D/timing.txt" 2>&1 || { tail -n 1 "$D/timing.txt"; return 1; }
	tail -n 1 "$D/timing.txt"
	enrol || return 1
	refused "$D/target-rocky.out" '"rocky" is not enrolled' hf exercise -config "$(used "$D/config.json")" -enrolment "$D/enrolment.json" -target rocky -run "$FRUN-$C" || return 1
	config "$D/config-rocky.json" rocky || return 1
	refused "$D/config-rocky.out" 'target refused: "rocky"' hf preflight -config "$(used "$D/config-rocky.json")" -out "$D/never.json" || return 1
	exercise_bg
	exercise_end STOPPED && gone guests 30
}
# The enrolment of clean-stop names the previous boot of the guest.
case_changed_launch() {
	local old=$E/clean-stop
	refused "$D/refused.out" 'changed since enrolment' hf exercise -config "$(used "$old/config.json")" -enrolment "$old/enrolment.json" -target hfs-test0 -run "$FRUN-$C" \
		-apply -evidence "$D/exercise" || return 1
	! grep -Eq '"step":"(arm|stop)"' "$D/exercise/journal.jsonl" || { say 'FAIL it armed or stopped'; return 1; }
	[ "$(host guest)" = "$GPID $GSTART" ] || { say 'FAIL the guest does not run unchanged'; return 1; }
}
case_lost_supervisor() {
	enrol && suspend_guest || return 1
	exercise_bg
	first_observe && host drop-waiter "$GPID" apply && resume_guest || return 1
	exercise_end UNKNOWN && gone guests 120
}
case_hung_guest() {
	enrol && suspend_guest || return 1
	exercise_bg
	exercise_end UNKNOWN || return 1
	[ "$(host guest)" = "$GPID $GSTART" ] || { say 'FAIL the suspended guest is not there'; return 1; }
	resume_guest || return 1
	if gone guests 120; then say 'the guest powered off after SIGCONT'; else say 'the guest still runs after SIGCONT (allowed)'; fi
}
# Every SSH child of the runner is killed for CUT s: no firewall is touched.
case_lost_connection() {
	local t0
	enrol || return 1
	exercise_bg
	first_observe || return 1
	t0=$(now)
	while [ $(($(now) - t0)) -lt "$CUT" ] && kill -0 "$FENCE_PID" 2>/dev/null; do
		pkill -KILL -P "$FENCE_PID" -x ssh
		sleep 0.1
	done
	exercise_end STOPPED UNKNOWN || return 1
	python3 - "$D/exercise/journal.jsonl" "$D/exercise/result.json" <<'EOF' || return 1
import json, sys
ev = [json.loads(l) for l in open(sys.argv[1])]
seen = [e for e in ev if e["step"] == "observe"]
lost = [e for e in seen if e.get("error")]
print("observations: %d, lost: %d" % (len(seen), len(lost)))
if len(lost) < 3:
    sys.exit("FAIL fewer than 3 lost replies: the connection was not cut")
if json.load(open(sys.argv[2]))["outcome"] == "STOPPED" and seen[-1].get("error"):
    sys.exit("FAIL STOPPED without a complete last reply")
EOF
	gone guests 120
}

run_case() {
	C=$1 D=$E/$1
	say "== case $C"
	if [ "$APPLY" = 0 ]; then
		[ "$C" = lost-supervisor ] || start_guest
		say "+ $C, as in the run-sheet; then stop hfs-test0 gracefully if it still runs"
		return 0
	fi
	[ $(($(now) - STOPPED_AT)) -lt "$LIMIT" ] || { say "STOP: $LIMIT s since Rocky stopped; no new case"; return 1; }
	mkdir "$D" || return 1
	# changed-launch leaves its guest running for lost-supervisor.
	if [ "$C" != lost-supervisor ]; then start_guest || return 1; fi
	"case_${C//-/_}" || {
		host launch-dump >"$D/launch-dump.txt" 2>&1
		say "FAIL case $C"
		return 1
	}
	host launch-dump >"$D/launch-dump.txt" || return 1
	mark "$C" passed
	say "PASS case $C"
	[ "$C" = changed-launch ] || stop_guest
}

# --- the window and its end --------------------------------------------------------------------

fence_window() {
	local c rc=0 noted=1
	if [ "$APPLY" = 1 ]; then
		mark window started || noted=0
		OWED=1
		trap '' HUP
		trap 'WHY=interrupted; exit 1' INT TERM
		[ "$noted" = 1 ] && sync "$E/state" "$E" || cancel 'the start of the window could not be written to the disk'
	fi
	STEP=rocky-stop
	say '== Rocky stops cleanly'
	# A transfer that begins after the checks cancels: they would get old.
	if (could_return) && REPL_WAIT=0 rocky_stop && dry_age; then
		STOPPED_AT=$(now)
		for c in "${CASES[@]}"; do run_case "$c" || { rc=1; break; }; done
	else
		if stop_asked; then
			say 'CANCELLED: Rocky was asked to stop once, and no stop was seen in time; no guest is started'
		else
			say 'CANCELLED: Rocky was not asked to stop; no guest is started'
		fi
		rc=1
	fi
	trap '' INT TERM HUP
	OWED=0
	if [ "$rc" = 0 ]; then mark window passed; else mark window failed; fi
	end_well || rc=1
	return "$rc"
}

# rocky_healthy: compared with the baseline of facts. NEWBOOT=1 wants a new boot.
rocky_healthy() {
	local base=$E/facts/rocky.txt after=$E/finish/rocky.txt t0 bad=0 u
	t0=$(now)
	while :; do
		rocky_look >"$after" 2>&1
		[[ $(look_of "$after" state) =~ ^(running|degraded)$ ]] && break
		[ $(($(now) - t0)) -lt "$MEM_WAIT" ] || break
		sleep "$TICK"
	done
	look_ok "$after" || { say 'FAIL Rocky: incomplete answer, another default kernel, an NFS mount or not up'; bad=1; }
	[ "$(look_of "$after" kernel)" = "$(look_of "$base" kernel)" ] || { say 'FAIL Rocky: another kernel'; bad=1; }
	[ "$(look_of "$after" unit)" = "$(look_of "$base" unit)" ] || { say 'FAIL Rocky: a named unit differs'; bad=1; }
	for u in $(look_of "$after" failed); do
		grep -Fqx -- "failed $u" "$base" || { say "FAIL Rocky: new failed unit $u"; bad=1; }
	done
	for u in $(look_of "$base" running); do
		grep -Fqx -- "running $u" "$after" || say "NOTE Rocky: $u ran before and does not now"
	done
	if [ "$NEWBOOT" = 1 ] && [ "$(look_of "$after" boot)" = "$(look_of "$base" boot)" ]; then
		say 'FAIL Rocky: still the old boot'
		bad=1
	fi
	again $((RETRY / 10)) rocky_tool nfs7-rocky.sh lan-check --run "$RUN" || { say 'FAIL Rocky: LAN check'; bad=1; }
	again $((RETRY / 10)) rocky_tool nfs7-rocky.sh boot-check --run "$RUN" || { say 'FAIL Rocky: boot check'; bad=1; }
	[ "$bad" = 0 ] || return 1
	say 'PASS Rocky is healthy'
}

# rocky_now: running (PID), stopped, locked ("Locked (HOST)": down, with the
# run.lock of a crash or of a stop that has not ended), unknown, or
# unwritable: f3 may have answered, but its answer cannot be kept (zc5).
rocky_now() {
	local out rc=0
	out=$(f3_snapshot 2>&1) || rc=$?
	printf '%s\n' "$out" >"$E/finish/f3.txt" 2>/dev/null || { echo unwritable; return; }
	[ "$rc" = 0 ] || { echo unknown; return; }
	case $(vm_state_of "$E/finish/f3.txt" rocky) in
	Stopped) echo stopped ;;
	\(*[!0-9]*\)) echo locked ;;
	\([0-9]*\)) echo running ;;
	*) echo unknown ;;
	esac
}
# rocky_state: the same, repeated while f3 gives no answer.
rocky_state() {
	local t0 state
	t0=$(now)
	while state=$(rocky_now) && [ "$state" = unknown ] && [ $(($(now) - t0)) -lt "$RETRY" ]; do sleep "$TICK"; done
	echo "$state"
}

# late_stop STATE: Rocky was asked to stop and was not seen down. It may still
# go down: wait while it is stopping or silent, and take "running" for an
# answer only SETTLE s after the request and when no cut stop call is left on
# f3. Nothing is sent to it again.
late_stop() {
	local t0 st state=$1 asked
	t0=$(now)
	asked=$(asked_at)
	while [ "$state" != stopped ] && [ $(($(now) - t0)) -lt "$LATE" ]; do
		st=$("${ROCKY[@]}" 'systemctl is-system-running' </dev/null 2>/dev/null)
		[[ $st =~ ^(running|degraded)$ ]] && [ $(($(now) - asked)) -ge "$SETTLE" ] &&
			[[ $(host rocky-down 2>&1) == *'OK no lifecycle call runs'* ]] && break
		sleep "$TICK"
		state=$(rocky_now)
	done
	echo "$state"
}

# unrecorded: a full evidence disk keeps Rocky down (zc5): nothing is started
# without the record of what f3 said. The line names the disk, not f3.
unrecorded() { say "STOP: $E/finish/f3.txt cannot be written (a full disk?): Rocky stays down. Free space, then repeat finish --apply"; }

# start_rocky: only from "Stopped", with nothing of Rocky, of a guest or of a
# cut lifecycle call left. Each try reads the state first: the reply of a
# start that worked may be lost, and two bhyves must never share the disk.
start_rocky() {
	local t0
	t0=$(now)
	while :; do
		case $(rocky_state) in
		running) return 0 ;;
		stopped)
			if gone rocky 30 && gone guests 30; then
				journal 'intent rocky-started'
				if rocky_start; then
					journal 'result rocky-started rc=0' || :
					return 0
				fi
			fi
			;;
		locked) say 'vm list says "Locked" for Rocky: down, but vm-bhyve keeps a run.lock for it, and vms.sh does not start it then' ;;
		unwritable)
			unrecorded
			return 1
			;;
		*)
			say 'STOP: f3 gives no answer about Rocky, which is probably down; repeat finish --apply'
			return 1
			;;
		esac
		if [ $(($(now) - t0)) -ge "$RETRY" ]; then
			say 'STOP: Rocky is down and was not started. The lines above say why; clear that, then repeat finish --apply'
			return 1
		fi
		say 'Rocky is not started yet; its state is read again, then the next try'
		sleep "$TICK"
	done
}

# finish_rocky: Rocky up and healthy, from any state, with no guest left.
finish_rocky() {
	local state
	state=$(rocky_state)
	[ "$state" != unwritable ] || { unrecorded; return 1; }
	if [ "$state" != stopped ] && stop_to_come; then
		say 'Rocky was asked to stop: waiting for that, or for its answer that it runs on'
		state=$(late_stop "$state")
	fi
	if [[ $state =~ ^(stopped|locked)$ ]] && ! stop_owed; then
		say 'STOP: Rocky is down, but this run did not stop it, or started it again since: not started. A person decides who starts it'
		return 1
	fi
	if [ "$state" != running ]; then start_rocky || return 1; fi
	if grep -Eq ' (result rocky-stopped|intent rocky-started)' "$E/journal" 2>/dev/null; then NEWBOOT=1; fi
	rocky_wait && rocky_healthy || { say 'STOP: Rocky is not healthy. Rescue: its VNC console (run-sheet, "If something stops")'; return 1; }
}
repl_read() { f3_preflight >"$E/finish/f3-after.txt" 2>&1 && repl_well "$E/finish/f3-after.txt" >"$E/finish/replication.txt"; }

# fence_finish: from any state to "no guest, Rocky up and healthy". Every
# part can be repeated. It never starts Rocky while a guest is left. Only
# end_well calls it. A dry run reads Rocky's state once and names it.
fence_finish() {
	local rc=0 keyed=1 state
	STEP=finish/rocky NEWBOOT=0
	say '== finish'
	mkdir -p "$E/finish"
	key_off || keyed=0 # Rocky first; tried again below
	if [ "$APPLY" = 0 ]; then
		resume_guest
		stop_guest
		say '+ when nothing shows a guest: start Rocky under the 13 GiB rule, wait for ssh, compare with facts/rocky.txt'
		state=$(rocky_now)
		[ "$state" != unknown ] || state='NOT READ, f3 gave no answer'
		say "Rocky on f3 now: $state. A dry run starts nothing: only finish --apply does"
		return 0
	fi
	if stop_guest; then
		finish_rocky || rc=1
	else
		say 'STOP: a guest is not proven down. Rocky stays as it is; nothing is forced. Tell Paul, then repeat finish --apply'
		rc=1
	fi
	[ "$keyed" = 1 ] || again $((RETRY / 5)) key_off || { key_stays; rc=1; }
	[ "$rc" = 0 ] || return 1
	again $((RETRY / 5)) repl_read || {
		cat "$E/finish/replication.txt"
		say 'STOP: Rocky is healthy, but replication is not done or has an error; read finish/f3-after.txt, repeat finish --apply later'
		return 1
	}
	mark finish passed || { say "STOP: Rocky is healthy, but $E/state does not take the line 'finish passed'; clear that, then repeat finish --apply"; return 1; }
}

# The option that all drivers share is taken here: each has a parser of its own.
fence_main() {
	local rc=0 args=()
	while [ $# -gt 0 ]; do
		if [ "$1" = --no-target ]; then
			[[ ${2-} =~ ^[^-[:space:]] ]] && ! [[ $2 =~ [[:cntrl:]] ]] && [ "$2" != REASON ] ||
				die '--no-target needs a reason: one line of text, in quotes'
			NOTARGET=$2
			shift
		else
			args+=("$1")
		fi
		shift
	done
	fence_parse "${args[@]}"
	[ -z "$NOTARGET" ] || [ "$ACTION" = facts ] || die '--no-target belongs to facts; finish goes by what facts was told'
	case $ACTION in
	plan | owed)
		"fence_$ACTION"
		return
		;;
	facts | install | window | finish | uninstall) ;;
	*) fence_usage ;;
	esac
	[ "$(bash -c 'type -t ssh')" = function ] || die 'vms.sh would not get the bounded ssh'
	take_lock
	fence_plan_ok
	check_step
	[ "$CLOSING" = 0 ] || ACTION=close-by-hand # its RESULT is not that of a finish
	start_log
	if [ "$CLOSING" = 1 ]; then
		fence_close || rc=1
	elif [ "$ACTION" = finish ]; then
		end_well || rc=1
	else
		"fence_$ACTION" || rc=1
	fi
	lock_end || rc=1
	owing
	# facts only reads, so it has no dry run.
	if [ "$APPLY" = 0 ] && [ "$ACTION" != facts ]; then
		if [ "$rc" = 0 ]; then
			say "RESULT DRY RUN $ACTION: nothing was done"
			exit 3
		fi
		say "RESULT DRY RUN $ACTION: nothing was done, and a check FAILED"
	elif [ "$rc" = 0 ]; then
		say "RESULT PASS $ACTION"
	else
		say "RESULT STOP $ACTION"
	fi
	exit "$rc"
}
if [ "${BASH_SOURCE[0]}" = "$0" ]; then fence_main "$@"; fi
