#!/bin/bash
# guestgate.sh (task tb5, for b55): the driver of the NFS guest gate G1-G10 on
# the workstation. Rules: docs/lab/Guest-gate.md. How to run it, the undo of
# every step and what a fault leaves behind: docs/lab/Guest-gate-run.md.
#
#   guestgate.sh plan    --run RUN --bin HOMELABFS --mount-bin GUESTGATE_MOUNT [--evidence DIR]
#   guestgate.sh check   --run RUN                      read-only
#   guestgate.sh prepare --run RUN [--apply]            server jail, private network, tools
#   guestgate.sh run     --run RUN --gate Gn|all [--apply]
#   guestgate.sh stop    --run RUN                      end after the running attempt
#   guestgate.sh status  --run RUN                      read-only
#   guestgate.sh cleanup --run RUN [--apply]            the undo, from every state
#
# Without --apply nothing is changed. The verdicts are guestgate_eval.py's.
#
# It sources nfs7-window.sh and uses its remote calls, plan check, memory
# reading, hard-mount watchdog (watch, workload), pin marker and lifetime steps;
# nfs7-serve.sh, nfs7-jail.sh, nfs7-rocky.sh and nfs7-client.sh run unchanged on
# the hosts. What is different here, because of the five faults of REVIEW-7b5:
#
# - Rocky is never stopped or started. There is no such step: the functions that
#   could do it are replaced by a refusal, and vms.sh is not even in the plan.
# - One exclusive lock per workstation for every changing action, cleanup
#   included. A second one refuses at once.
# - Two locks (task vc5). Its own (GATE_LOCK, in /var/tmp, also without
#   --apply) keeps guest gates apart and is taken first. Then, with --apply, the
#   one of fence-owed.sh, which NFS7 windows, fence and power cut runs take too:
#   a gate is refused at once while one of them runs, and they while a gate
#   runs. cleanup only undoes: it goes on when that file cannot be written.
# - Every remote call has a time limit and notices a dead connection in 30 s.
# - Reads are tried three times; a changing call is never repeated blindly.
# - plan copies every tool into the evidence directory. Every other action runs from
#   that copy, and each call compares what it sends with the plan (review of the fill,
#   F3): a merge in the checkout during the run changes nothing.
# - With --apply the driver runs in its own session and writes its own log. The
#   terminal only shows that log: Ctrl-C, a closed terminal or a broken pipe end
#   the view, never the run. To end the run: guestgate.sh stop.
#
# Exit status: 0 done or PASS, 1 failed or FAIL, 2 refused, 3 PINNED, 4 stopped
# before the end or INCONCLUSIVE. Without --apply, prepare, run and cleanup end with
# "RESULT DRY RUN NAME: nothing was changed or tested" and 3, never 0; on a pinned
# host with 1 and a last line that names the mount.
set -uo pipefail

SELF=$(realpath "${BASH_SOURCE[0]}")
OWN='' # the evidence directory that holds this copy
case $SELF in */reviewed/tools/lab/guestgate.sh) OWN=${SELF%/reviewed/tools/lab/guestgate.sh} ;; esac

# handoff ARGS...: every action but plan goes on in the copy that plan made, before
# anything else of this checkout is read.
handoff() {
	local args=("$@") run='' e='' copy
	case ${1-} in check | status | prepare | run | cleanup | stop) ;; *) return 0 ;; esac
	while [ $# -gt 0 ]; do
		case $1 in --run) run=${2-} ;; --evidence) e=${2-} ;; esac
		shift
	done
	[[ $run =~ ^nfs7-([0-9]{8})-(r[0-9]{1,3})$ ]] || return 0 # parse says the usage
	e=$(realpath -m "${e:-${OWN:-$(dirname "$SELF")/../../docs/lab/results/${BASH_REMATCH[1]}-guest-gate-${BASH_REMATCH[2]}}}")
	copy=$e/reviewed/tools/lab/guestgate.sh
	[ "$copy" != "$SELF" ] || return 0
	[ -f "$e/plan.json" ] || { echo "REFUSED no $e/plan.json (run plan first; the review checks its hash)" >&2; exit 2; }
	python3 -c '
import hashlib, json, sys
sha = lambda p: hashlib.sha256(open(p, "rb").read()).hexdigest()
e, copy = sys.argv[1:]
sys.exit(sha(e + "/plan.json") != open(e + "/plan.sha256").read().strip() or sha(copy) != json.load(open(e + "/plan.json"))["artifacts"]["guestgate.sh"])' "$e" "$copy" 2>/dev/null ||
		{ echo "REFUSED plan.json, or the run's copy $copy, is missing or not as planned" >&2; exit 2; }
	exec bash "$copy" "${args[@]}" --evidence "$e"
}
if [ "${BASH_SOURCE[0]}" = "$0" ]; then handoff "$@"; fi

# shellcheck source=nfs7-window.sh
. "$(dirname "$SELF")/nfs7-window.sh" # its main runs only as a command

EVAL=$LAB/guestgate_eval.py
LIST=${GUESTGATE_PLACEHOLDERS:-$REPO/docs/lab/guest-gate-placeholders.json}
GATE_LOCK=${GUESTGATE_LOCK:-/var/tmp/hfs-guest-lab.lock} # its own; LOCK is fence-owed.sh's
CALL_S=${GUESTGATE_CALL_S:-150}  # one remote call; a workload has its own cap
LOOK_S=${GUESTGATE_LOOK_S:-40}   # one call of the watchdog: status, heartbeat, fail
RETRY_S=${GUESTGATE_RETRY_S:-5}  # between the three tries of a read
MIN_AVAILABLE=$GIB               # with Rocky running, as W0 of the window
MIN_DISK_KB=8388608              # in f3's /var/tmp; failed volumes stay there
# What `podman image inspect` said of G7_IMAGE on Rocky on 2026-12-23. An entrypoint
# would take the pods' `sh -c` as its arguments.
IMAGE_FACTS='user=[] entrypoint=null cmd=["/bin/bash"] arch=amd64 os=linux volumes=null'
TOOLS=(nfs7-net.sh nfs7-jail.sh nfs7-rocky.sh nfs7-serve.sh nfs7-client.sh nfs7-client.py nfs7-window.sh fence-owed.sh
	guestgate.sh guestgate_eval.py guestgate-client.py guestgate-f3.sh guestgate-rocky.sh)
GATE='' MOUNT_BIN='' STOP_ASKED=0
G='' CASE='' NN='' D='' VOL='' WHY='' T0=0 NM_STAGED=0 PLANNED=''
DRILL='' DRILL_FROM=- DRILL_TO=- DRILL_RC=0
ACTS=()
declare -A WANT=() # {tool: SHA-256} of the plan, read once

# --- no way to Rocky's power switch --------------------------------------------------

for f in rocky_stop rocky_start rocky_start_projected rollback_all stop_window run_step w1b w2 w3 act; do
	eval "$f() { die \"the guest gate never stops or starts a VM ($f)\"; }"
done

# --- remote calls: bounded, reads repeated --------------------------------------------

KEEPALIVE=(-o ServerAliveInterval=10 -o ServerAliveCountMax=3)
F3_PLAIN=("${F3[@]:1}") ROCKY_PLAIN=("${ROCKY[@]:1}")
# remotes SECONDS: every later call to f3 and Rocky ends after SECONDS. timeout
# puts ssh into its own process group, away from the terminal's signals.
remotes() {
	F3=(timeout -k 5 "$1" ssh "${KEEPALIVE[@]}" "${F3_PLAIN[@]}")
	ROCKY=(timeout -k 5 "$1" ssh "${KEEPALIVE[@]}" "${ROCKY_PLAIN[@]}")
}
remotes "$CALL_S"

# again CMD...: a read-only call, at most three times; only a complete answer
# is printed.
again() {
	local i out
	for i in 1 2 3; do
		if out=$("$@"); then
			printf '%s\n' "$out"
			return 0
		fi
		[ "$i" = 3 ] || sleep "$RETRY_S"
	done
	return 1
}
eval "once_$(declare -f f3_snapshot)"
f3_snapshot() { again once_f3_snapshot; }

# f3_sh TEXT: a read-only POSIX sh text on f3, always on stdin. The login shell
# there is tcsh: it must never read more than `doas -n /bin/sh -s`.
f3_sh() { "${F3[@]}" 'doas -n /bin/sh -s' <<<"$1"; }

load_hashes() {
	local n h
	while read -r n h; do WANT[$n]=$h; done < <(python3 -c '
import json, sys
for a in json.load(open(sys.argv[1]))["artifacts"].items(): print(*a)' "$E/plan.json")
}

# reviewed TOOL: the caller's TEXT becomes the tool's text, if it has the hash of the
# plan. What was compared is what is sent: the file is read once. A changed tool is an
# error of that call (2), not the driver's end: what is mounted must still be settled.
reviewed() {
	[ ${#WANT[@]} != 0 ] || load_hashes
	TEXT=$(cat "$LAB/$1" && echo .) && TEXT=${TEXT%.} &&
		[ "$(printf '%s' "$TEXT" | sha256sum | cut -d' ' -f1)" = "${WANT[$1]-none}" ] ||
		{ printf 'REFUSED %s is not as in the plan; it is not used\n' "$LAB/$1" >&2; return 2; }
}
# with_reviewed TOOL CMD...: CMD is a function of the window that reads TOOL itself.
with_reviewed() {
	local TEXT
	reviewed "$1" && "${@:2}"
}
f3_tool() {
	local args TEXT
	args=$(safe_args "${@:2}") || exit 2
	reviewed "$1" || return
	"${F3[@]}" "doas -n /bin/sh -s -- $args" < <(printf '%s' "$TEXT")
}
rocky_tool() {
	local args TEXT
	args=$(safe_args "${@:2}") || exit 2
	reviewed "$1" || return
	"${ROCKY[@]}" "bash -s -- $args" < <(printf '%s' "$TEXT")
}

# joined BASE ADDITION: TEXT becomes BASE without its last line, main "$@", then
# ADDITION: the additions use the reviewed tool's own functions, not copies of them.
joined() {
	local base
	reviewed "$1" || return
	base=${TEXT%$'\nmain "$@"\n'}
	[ "$base" != "$TEXT" ] || die "$1 does not end with main \"\$@\""
	reviewed "$2" || return
	TEXT=$base$'\n'$TEXT
}
gate_f3() {
	local args TEXT
	args=$(safe_args "$1" --run "$RUN" "${@:2}") || exit 2
	joined nfs7-serve.sh guestgate-f3.sh || return
	"${F3[@]}" "doas -n /bin/sh -s -- $args" < <(printf '%s' "$TEXT")
}
gate_rocky() {
	local args TEXT
	args=$(safe_args "$1" --run "$RUN" "${@:2}") || exit 2
	joined nfs7-client.sh guestgate-rocky.sh || return
	"${ROCKY[@]}" "bash -s -- $args" < <(printf '%s' "$TEXT")
}

# pins pin-check|rollback ARGS: nfs7-rocky.sh's, which reads the threads of live
# processes itself (5d5 added that here; it moved into the tool in vc5-zc5).
pins() {
	local args TEXT
	args=$(safe_args "$1" --run "$RUN" "${@:2}") || exit 2
	reviewed nfs7-rocky.sh || return
	"${ROCKY[@]}" "bash -s -- $args" < <(printf '%s' "$TEXT")
}

# evaluator ARGS: guestgate_eval.py of the plan. While the plan is made there is none
# yet: the checkout's, which plan then records.
evaluator() {
	local TEXT
	if [ "$ACTION" = plan ]; then python3 -B "$EVAL" "$@"; return; fi
	reviewed guestgate_eval.py || return 3 # as the evaluator's INCONCLUSIVE: never a PASS
	python3 -B - "$@" < <(printf '%s' "$TEXT")
}

# serve: nfs7-serve.sh, and three planned actions for the window's watch():
# kill9 (SIGKILL, then a new lifetime), restart9 (clean, new lifetime in the same
# step) and gstop (stopped; refuse-all follows, by the watchdog or the dead-man).
serve() {
	local action=$1
	# wl's planned action, once, at the time that watch chose for it.
	if [ "$action" = "$DRILL" ] && [ "$PLANNED_AT" != 0 ]; then drill "$@"; return; fi
	shift
	case $action in
	kill9) gate_f3 kill9 "$@" && gate_f3 start "$@" ;;
	restart9) gate_f3 stop --pin held --restart "$@" ;;
	gstop) gate_f3 stop --pin held --g8 "$@" ;;
	start | stop | init-small | logs) gate_f3 "$action" "$@" ;;
	status | heartbeat | fail)
		local F3=("${F3[@]}")
		F3[3]=$LOOK_S
		f3_tool nfs7-serve.sh "$action" --run "$RUN" "$@"
		;;
	*) f3_tool nfs7-serve.sh "$action" --run "$RUN" "$@" ;;
	esac
}

# clock: Rocky's clock, which the workloads print too. One bounded try: the
# watchdog waits for it, and an attempt without it is inconclusive.
clock() {
	local ROCKY=("${ROCKY[@]}") t
	ROCKY[3]=$LOOK_S
	t=$("${ROCKY[@]}" 'date +%s.%3N' </dev/null 2>/dev/null) && [[ $t =~ ^[0-9]+\.[0-9]{3}$ ]] && echo "$t" || echo -
}

# drill ACTION ARGS: the planned action between two looks at Rocky's clock.
drill() {
	DRILL='' DRILL_RC=0
	DRILL_FROM=$(clock)
	serve "$@" || DRILL_RC=$?
	DRILL_TO=$(clock)
	return "$DRILL_RC"
}

# client: nfs7-client.sh; a workload goes to the script that has it, to
# nodemount's mount (--mnt n) or to the two pods, with its own time limit.
client() {
	[ "$1" = workload ] || { rocky_tool nfs7-client.sh "$1" --run "$RUN" "${@:2}"; return; }
	shift
	local args=() mnt='' ROCKY=("${ROCKY[@]}")
	ROCKY[3]=${WL_LIMIT:-$CALL_S}
	while [ "$1" != -- ]; do
		if [ "$1" = --mnt ]; then mnt=$2; shift; else args+=("$1"); fi
		shift
	done
	case $mnt:$2 in
	n:*) gate_rocky workload-root "${args[@]}" -- "$VOL" "${@:2}" ;;
	*:pods) gate_rocky pods --mnt "$mnt" "${args[@]}" -- "$3" ;;
	*) gate_rocky workload --mnt "$mnt" "${args[@]}" "$@" ;;
	esac
}

# nothing_mounted: Rocky's pin-check read the mounts of every namespace and found
# none from the server. No answer is no.
nothing_mounted() { again pins pin-check "${AF[@]}" >>"$E/pin-check.log" 2>&1; }

# pin_state: clear only if nothing is mounted and f3 says that it has no marker.
# With the marker f3's tools refuse to stop the server.
pin_state() {
	local marker
	marker=$(again f3_sh 'if test -e /var/tmp/hfs-nfs7-PINNED; then echo yes; else echo no; fi' 2>/dev/null) || marker=unread
	if [ "$marker" = no ] && nothing_mounted; then
		echo clear
	else
		echo held
	fi
}

# --- arguments, plan, lock, session ------------------------------------------------------

usage() {
	sed -n '6,12p' "$SELF" >&2
	exit 2
}

parse() {
	ACTION=${1-}
	[ $# -gt 0 ] && shift
	while [ $# -gt 0 ]; do
		case $1 in
		--apply) APPLY=1 AF=(--apply) ;;
		--run | --gate | --evidence | --bin | --mount-bin)
			[ $# -ge 2 ] || usage
			case $1 in --run) RUN=$2 ;; --gate) GATE=$2 ;; --evidence) E=$2 ;; --bin) BIN=$2 ;; --mount-bin) MOUNT_BIN=$2 ;; esac
			shift
			;;
		*) usage ;;
		esac
		shift
	done
	[[ $RUN =~ ^nfs7-([0-9]{8})-(r[0-9]{1,3})$ ]] || usage
	E=$(realpath -m "${E:-${OWN:-$REPO/docs/lab/results/${BASH_REMATCH[1]}-guest-gate-${BASH_REMATCH[2]}}}")
	[[ $GATE =~ ^(G[1-9]|G10|all)?$ ]] || usage
}

placeholders_ok() { evaluator placeholders "$1" || die "a placeholder is unset or wrong (above); no gate runs before that"; }

# value NAME [FILE]: a placeholder's value from the plan, or from the list FILE.
value() { python3 -c 'import json,sys; print({e["name"]: e["value"] for e in json.load(open(sys.argv[1]))["placeholders"]}[sys.argv[2]])' "${2:-$E/plan.json}" "$1"; }

# The one file beside the tools that every call to Rocky reads (nfs7-window.sh, ROCKY).
HOSTS=docs/lab/rocky-known_hosts

plan() {
	local t copy=$E/reviewed
	placeholders_ok "$LIST"
	[ -f "$BIN" ] && [ -f "$MOUNT_BIN" ] || die "plan needs --bin (FreeBSD homelabfs) and --mount-bin (linux guestgate-mount)"
	[ ! -e "$E/plan.json" ] || die "$E/plan.json exists: a run has one plan"
	build_ok "$BIN" "$MOUNT_BIN" "$LIST" # before anything is written
	mkdir -p "$copy/tools/lab" "$copy/docs/lab" && cp "$REPO/$HOSTS" "$copy/docs/lab/" || die "$HOSTS could not be copied"
	# The checkout that can start Rocky (vms.sh), for the way out of a window that
	# owes (one_lock): the copy has no vms.sh (review round 2, G6).
	realpath "$REPO" >"$E/checkout" || die "$E/checkout could not be written"
	for t in "${TOOLS[@]}"; do cp "$LAB/$t" "$copy/tools/lab/" || die "$t could not be copied"; done
	REPO=$copy LAB=$copy/tools/lab # from here on the copy is what counts
	{
		for t in "${TOOLS[@]}"; do printf '%s %s\n' "$t" "$(sha_of "$LAB/$t")"; done
		printf 'rocky-known_hosts %s\n' "$(sha_of "$REPO/$HOSTS")"
		printf 'homelabfs %s\nguestgate-mount %s\n' "$(sha_of "$BIN")" "$(sha_of "$MOUNT_BIN")"
	} | python3 -c '
import json, sys
arts = dict(l.split() for l in sys.stdin)
json.dump({"run": sys.argv[1], "artifacts": arts, "placeholders": json.load(open(sys.argv[2]))["placeholders"]}, open(sys.argv[3], "w"), indent=1, sort_keys=True)' "$RUN" "$LIST" "$E/plan.json" ||
		die "plan.json could not be written"
	sha_of "$E/plan.json" >"$E/plan.sha256"
	cp "$BIN" "$E/homelabfs.bin" && cp "$MOUNT_BIN" "$E/guestgate-mount.bin" || die "the binaries could not be copied"
	gate_plan_ok
	say "plan $E/plan.json sha256 $(cat "$E/plan.sha256")"
	say "every later action runs from $LAB/guestgate.sh"
}

# gate_plan_ok: the window's plan_ok (plan, every tool and binary as reviewed),
# the mount tool, the values, and the build.
gate_plan_ok() {
	plan_ok
	[ "$(sha_of "$REPO/$HOSTS")" = "$(plan_get artifacts rocky-known_hosts)" ] || die "$HOSTS differs from the plan"
	load_hashes
	placeholders_ok "$E/plan.json"
	[ "$(sha_of "$E/guestgate-mount.bin")" = "$(plan_get artifacts guestgate-mount)" ] || die "guestgate-mount differs from the plan"
	[ "$(plan_get run)" = "$RUN" ] || die "$E holds another run"
	[ "$(value R8_RUN)" != "$RUN" ] || die "the gate takes its own run name, not the window's"
	build_ok "$E/homelabfs.bin" "$E/guestgate-mount.bin" "$E/plan.json"
}

# build_ok HOMELABFS MOUNT_TOOL LIST: which build is judged: the reviewed one, and
# both binaries of the reviewed commit. No window ran it, so G1 is run first.
build_ok() {
	local f commit
	[ "$(sha_of "$1")" = "$(value HOMELABFS_SHA256 "$3")" ] || die "homelabfs is not the reviewed build (HOMELABFS_SHA256)"
	commit=$(value HOMELABFS_COMMIT "$3")
	for f in "$1" "$2"; do built_from "$f" "$commit" || die "$f was not built from a clean checkout of the reviewed commit $commit (HOMELABFS_COMMIT)"; done
}

# built_from FILE COMMIT: the build information that go writes into a binary, as
# text, unless it was built with -buildvcs=false.
built_from() {
	LC_ALL=C grep -aqE "^build[[:space:]]vcs\.revision=$2\$" "$1" && LC_ALL=C grep -aqE '^build[[:space:]]vcs\.modified=false$' "$1"
}

gate_lock() {
	exec 9>>"$GATE_LOCK" || die "cannot open the lock $GATE_LOCK"
	flock -n 9 || die "another driver holds $GATE_LOCK: $(tail -n 1 "$GATE_LOCK" 2>/dev/null)"
	printf '%s pid %s %s %s\n' "$(stamp)" "$$" "$RUN" "$ACTION" >&9
}
# one_lock: with --apply, fence-owed.sh's lock too, named with the gate's
# action and log (vc5). What another run owes (owing) is named, with a way out
# from the checkout that plan recorded (CHECKOUT), and then only cleanup goes
# on; it also goes on when that file cannot be written.
one_lock() {
	# shellcheck disable=SC2034 # FRUN and LOCK_LOG are note_lock's, CHECKOUT undo_command's
	local FRUN=$RUN ACTION=gate-$ACTION LOCK_LOG=$E/guestgate.log undo='' debts CHECKOUT=''
	[ "$APPLY" = 1 ] || return 0
	[ ! -f "$E/checkout" ] || IFS= read -r CHECKOUT <"$E/checkout"
	[ "$ACTION" != gate-cleanup ] || undo=1
	take_lock
	debts=$(owing)
	if [ -n "$debts" ]; then
		say "$debts"
		[ -n "$undo" ] || die "another run owes its end (the lines above): Rocky may be down. $ACTION starts nothing until then; cleanup still runs"
	fi
	# shellcheck disable=SC2119 # not its end: that is gate_end's
	note_lock || [ -n "$undo" ] || die "cannot write $LOCK"
}
# gate_end: at the end of an apply that passed the line says ", owes nothing" if
# the gate's journal shows nothing done and not undone (journal_debt): after its
# cleanup, not after prepare. Else owed names this run's cleanup.
gate_end() {
	# shellcheck disable=SC2034 # note_lock's
	local FRUN=$RUN ACTION=gate-$ACTION LOCK_LOG=$E/guestgate.log
	[ -n "${LOCK_FD-}" ] || return 0
	note_lock ended || say "$LOCK does not take the end of $ACTION: owed reads this run's journal still"
}

# detach ARGS...: run this action again in its own session with its own log,
# and show that log until it ends. Nothing that happens to the terminal reaches it.
detach() {
	local log=$E/guestgate.log pid view from rc
	mkdir -p "$E" && touch "$log" || die "no log in $E"
	from=$(($(wc -l <"$log") + 1))
	GUESTGATE_INNER=1 setsid bash "$SELF" "$@" </dev/null >>"$log" 2>&1 &
	pid=$!
	tail -n "+$from" -s 0.2 -f --pid="$pid" "$log" &
	view=$!
	# shellcheck disable=SC2064 # the values of now
	trap "kill $view 2>/dev/null; echo 'only this view ended; the run goes on (driver $pid, log $log). End it with: guestgate.sh stop --run $RUN' 2>/dev/null; exit 130" INT TERM HUP PIPE
	wait "$pid"
	rc=$?
	wait "$view" 2>/dev/null
	return "$rc"
}

stop_asked() { [ "$STOP_ASKED" = 1 ] || [ -e "$E/STOP" ]; }

# --- admission: read again directly before every attempt -------------------------------------

# rocky_runs SNAP: Rocky is the only VM that is not stopped.
only_rocky_runs() {
	local vm
	case $(snap_section "$1" 'vm list' | awk '$1 == "rocky"') in *Running*) ;; *) say "admission: Rocky does not run"; return 1 ;; esac
	for vm in freebsd hfs-test0 hfs-test1 hfs-test2; do
		[ "$(vm_state_of "$1" "$vm")" = Stopped ] || { say "admission: $vm is not stopped"; return 1; }
	done
	vm=$(foreign_running "$1" | tr '\n' ' ')
	[ -z "$vm" ] || { say "admission: VM ${vm% } runs; it is not this run's to stop"; return 1; }
	[ "$(snap_section "$1" vmm)" = rocky ] || { say "admission: vmm contexts other than Rocky's"; return 1; }
}

admit() {
	local snap=$E/admission.txt avail
	f3_snapshot >"$snap" || { say "admission: f3 was not read"; return 1; }
	only_rocky_runs "$snap" || return 1
	[ -n "$(snap_section "$snap" swap)" ] && [ "$(swap_used "$snap")" = 0 ] || { say "admission: swap is in use or was not read"; return 1; }
	[ -z "$(snap_section "$snap" daemons)" ] || { say "admission: an nfs-serve or hfs-zq3 process runs"; return 1; }
	avail=$(mem_available "$snap") || { say "admission: memory was not read"; return 1; }
	[ "$avail" -ge "$MIN_AVAILABLE" ] || { say "admission: $avail bytes available, 1 GiB needed"; return 1; }
	[ "$(pin_state)" = clear ] || { say "admission: a mount from the server is left, or could not be ruled out"; return 1; }
	f3_has && [ "$F3_FREE" -ge "$MIN_DISK_KB" ] || { say "admission: f3 has less than 8 GiB free in /var/tmp, or it was not read"; return 1; }
	say "admission: Rocky alone runs, swap 0, $avail bytes available, no mount left"
}

# f3_has: F3_SWITCH and F3_JAIL (yes or no) and F3_FREE, KiB in /var/tmp.
f3_has() {
	local h
	F3_SWITCH='' F3_JAIL='' F3_FREE=0
	# shellcheck disable=SC2016 # f3's sh expands it
	h=$(again f3_sh 's=no j=no
ifconfig vm-hfsnfs >/dev/null 2>&1 && s=yes
jls -j hfsnfs7 jid >/dev/null 2>&1 && j=yes
echo HAS $s $j $(df -k /var/tmp | awk "NR == 2 {print \$4}")') && [[ $h =~ ^HAS\ (yes|no)\ (yes|no)\ ([0-9]+)$ ]] || return 1
	F3_SWITCH=${BASH_REMATCH[1]} F3_JAIL=${BASH_REMATCH[2]} F3_FREE=${BASH_REMATCH[3]}
}

check() {
	local rc=0 k jail=no
	admit || rc=1
	f3_has || { say "check: switch, jail and disk of f3 were not read"; return 1; }
	[ "$F3_SWITCH" = yes ] || { say "check: f3 has no switch vm-hfsnfs"; rc=1; }
	[ "$(state_of prepare)" != passed ] || jail=yes
	[ "$F3_JAIL" = "$jail" ] || { say "check: jail hfsnfs7 on f3: $F3_JAIL, expected $jail ($([ "$jail" = yes ] && echo 'prepare passed; was cleanup run?' || echo 'before prepare'))"; rc=1; }
	again gate_rocky facts >"$E/check-facts.json" || { say "check: Rocky's facts were not read"; return 1; }
	k=$(python3 -c 'import json,sys; f=json.load(open(sys.argv[1])); print(f["kernel"], f["selinux"])' "$E/check-facts.json" 2>/dev/null)
	[ "$k" = "$(value KERNEL) Enforcing" ] || { say "check: Rocky has '$k', planned '$(value KERNEL) Enforcing'"; rc=1; }
	k=$(again gate_rocky image -- "$(value G7_IMAGE)") || k='not read'
	[ "$k" = "IMAGE $IMAGE_FACTS" ] || { say "check: G7_IMAGE is '$k', planned 'IMAGE $IMAGE_FACTS'"; rc=1; }
	[ "$rc" = 0 ] && say "PASS check" || say "STOP check: nothing was changed"
	return "$rc"
}

# --- prepare and its undo ------------------------------------------------------------------------

step() {
	local name=$1 rc=0
	shift
	journal "intent $name"
	"$@" || rc=$?
	journal "result $name rc=$rc"
	[ "$rc" = 0 ] || say "STOP $name (rc $rc)"
	return "$rc"
}

stage_gate() {
	local dir=/var/tmp/hfs-nfs7-$RUN/bin TEXT
	if [ "$APPLY" = 0 ]; then
		say "+ stage guestgate-client.py and guestgate-mount into rocky:$dir"
	else
		reviewed guestgate-client.py && "${ROCKY[@]}" "umask 077; cat >$dir/guestgate-client.py" < <(printf '%s' "$TEXT") || return 1
		"${ROCKY[@]}" "umask 077; cat >$dir/guestgate-mount && chmod 0700 $dir/guestgate-mount" <"$E/guestgate-mount.bin" || return 1
	fi
	gate_rocky staged "${AF[@]}" -- "$(plan_get artifacts guestgate-client.py)" "$(plan_get artifacts guestgate-mount)"
}

# prepare: from the window's end state (W9: switch and private NIC stay, no
# jail, no connection). The jail comes first: it touches Rocky in no way.
prepare() {
	STEP=prepare
	[ "$(state_of prepare)" = none ] || die "prepare ran already ($(state_of prepare)); cleanup first, then a new run name"
	check || return 1
	state_set prepare started
	step stage-f3 with_reviewed nfs7-serve.sh stage_f3 &&
		step jail f3_tool nfs7-jail.sh apply --run "$RUN" "${AF[@]}" &&
		step net rocky_tool nfs7-rocky.sh prep-net --run "$RUN" "${AF[@]}" &&
		step stage-rocky with_reviewed nfs7-client.py stage_rocky &&
		step stage-gate stage_gate || {
		state_set prepare failed
		say "RESULT STOP prepare: Rocky runs as before; undo with: guestgate.sh cleanup --run $RUN --apply"
		return 1
	}
	state_set prepare passed
	[ "$APPLY" = 0 ] || say "RESULT PASS prepare"
}

# left_over: what is there of a jail on f3, and of connection, table and holder on
# Rocky, by looking, whatever the journal says; fails if one was not read.
left_over() {
	local jails rocky
	# shellcheck disable=SC2016 # f3's sh expands it
	jails=$(again f3_sh 'n=$(jls name) || exit 1; echo jails $n .') && [[ $jails == "jails "*. ]] &&
		rocky=$(again gate_rocky left) && [[ $rocky == *"LEFT END" ]] || return 1
	[[ $jails != *" hfsnfs7 "* ]] || echo "jail hfsnfs7"
	sed -n '/^LEFT END$/d; s/^LEFT //p' <<<"$rocky"
}

# cleanup_result RC: PASS only for what was seen after the steps.
cleanup_result() {
	local left undo=1
	journaled jail || journaled net || journaled stage-rocky || [ -n "$(volumes)" ] || undo=0
	left=$(left_over) || { say "RESULT STOP cleanup: jail, connection, table or holder were not read; nobody knows whether they are gone"; return 1; }
	left=$(paste -sd, - <<<"$left")
	if [ -n "$left" ]; then
		[ "$undo" = 1 ] && say "RESULT STOP cleanup: still there: ${left//,/, }; Rocky runs; cleanup can run again" ||
			say "RESULT STOP cleanup: still there: ${left//,/, }; the journal in $E has nothing to undo: use the evidence directory of the prepare"
		return 1
	fi
	[ "$1" = 0 ] || { say "RESULT STOP cleanup: something is left (above); Rocky runs; cleanup can run again"; return 1; }
	# Seen gone: the journal's end of what this run made (journal_debt).
	journal undone || { say "RESULT STOP cleanup: all is gone, but $E/journal does not take its end, so owed names this run still"; return 1; }
	[ "$undo" = 1 ] || { say "RESULT NOTHING TO UNDO cleanup: the journal in $E has no step; no jail, connection, table or holder was seen"; return 0; }
	say "RESULT PASS cleanup: seen: no jail on f3; no connection, table or holder on Rocky, which runs; switch, private NIC and nfs-utils stay as after the window"
}

# cleanup: the undo, from every state and any number of times. Rocky's mounts
# decide first, not the marker on f3: that one only says that a mount was left
# when it was written. Then every step is tried, whatever the one before gave.
cleanup() {
	local v rc=0
	STEP=cleanup
	nothing_mounted || { pinned; return 3; }
	f3_tool nfs7-serve.sh pin --run "$RUN" --clear "${AF[@]}" || rc=1
	if [ "$APPLY" = 1 ] && [ "$(pin_state)" != clear ]; then
		say "RESULT STOP cleanup: nothing is mounted, but the marker of a pin on f3 stays or was not read, so nothing was stopped; is it another run's?"
		return 1
	fi
	for v in $(volumes); do step "stop-$v" serve stop --name "$v" --pin clear "${AF[@]}" || rc=1; done
	if journaled stage-gate; then step pods-rm gate_rocky pods-rm "${AF[@]}" || rc=1; fi
	if journaled stage-rocky; then step ns-down client ns-down "${AF[@]}" || rc=1; fi
	if journaled net; then step net-rollback pins rollback "${AF[@]}" || rc=1; fi
	for v in $(volumes); do
		[ "$APPLY" = 0 ] || logs_kept "$v" || { say "volume $v is kept: its daemon's logs were not fetched"; continue; }
		serve cleanup --name "$v" --pin clear "${AF[@]}" || say "volume $v is kept"
	done
	if journaled jail; then step jail-rollback f3_tool nfs7-jail.sh rollback --run "$RUN" --pin-clear "${AF[@]}" || rc=1; fi
	[ "$APPLY" = 1 ] || return "$rc"
	cleanup_result "$rc"
}

pinned() {
	mark_pinned
	say "RESULT PINNED $RUN: Rocky runs and must not be stopped; server and network stay. Look at: guestgate.sh status --run $RUN"
}

# --- the parts of an attempt ------------------------------------------------------------------------

# cap FILE CMD...: the command's output is evidence FILE of the attempt. That nobody
# answered (time limit, ssh) is in it too: only then a start or a mount that is not
# there is no finding.
cap() {
	local f=$D/$1 rc=0
	shift
	[ "$APPLY" = 1 ] || { "$@"; return; }
	"$@" >>"$f" 2>&1 || rc=$?
	case $rc in 124 | 137 | 255) printf '\nNO ANSWER rc=%s\n' "$rc" >>"$f" ;; esac
	return "$rc"
}
why() { WHY=${WHY:-$1}; say "$G $CASE-$NN: $1"; return "${2:-1}"; }
beat() { serve heartbeat --name "$VOL" "${AF[@]}" >/dev/null 2>&1 || true; }

wl_done() { [ "$APPLY" = 0 ] || [ -n "$(result_of "$1")" ] || grep -Eq '^POD [ab] (DONE|FAIL)' "$D/$1.out"; }

# wl NAME CAP WD MNT OTHER [N ACTION] -- ARGS: one watched workload. Its verdict
# is the evaluator's; this is 0 if it ran to its end as planned, 3 if it pins.
wl() {
	local name=$1 action='' rc=0 acted
	if [ "$APPLY" = 0 ]; then # nothing is written: a directory would count as an attempt
		local mnt=$4 other=$5
		shift 5
		while [ "$1" != -- ]; do shift; done
		client workload --mnt "$mnt" ${other:+--other "$other"} "$@"
		return
	fi
	[ "$6" = -- ] || action=$7
	WL_LIMIT=$(($2 + $3 + 120))
	WD_ACTED=none PLANNED_AT=0 W_PINNED=0 W_PHASEC=0
	DRILL=$action DRILL_FROM=- DRILL_TO=- DRILL_RC=0
	workload "$name" "$VOL" "${@:2}" || rc=$?
	WL_LIMIT='' DRILL=''
	# A stop for memory stays one, also if the daemon then hung or went away.
	acted=$WD_ACTED
	# No answer (timeout or ssh): perhaps nobody started the new lifetime. A
	# refusal or failure that the tool itself reports is not that.
	case $DRILL_RC in 124 | 137 | 255) acted=lost ;; esac
	[ "$W_PHASEC" = 0 ] || acted=phase-c
	ACTS+=("$name=$acted")
	[ -z "$action" ] || PLANNED="$action $PLANNED_AT $DRILL_FROM $DRILL_TO"
	[ ! -e "$D/drill-actions.log" ] || case $action in # what it printed is evidence
	kill9) cp "$D/drill-actions.log" "$D/kill.txt" ;;
	restart9) cp "$D/drill-actions.log" "$D/restart.txt" ;;
	gstop) cp "$D/drill-actions.log" "$D/dead.txt" ;;
	esac
	[ "$W_PINNED" = 0 ] || why "$name does not end; its mount is kept" 3 || return
	[ -z "$action" ] || [ "$PLANNED_AT" != 0 ] || why "$name ended before the planned $action" || return
	case $acted in none | nodaemon) ;; lost) why "the answer to the planned $action was lost"; return ;; *) why "the watchdog acted during $name: $acted (last: $WD_ACTED)"; return ;; esac
	wl_done "$name" || why "$name gave no result (rc $rc)"
}

up() { cap server.txt life "$VOL" || why "the daemon did not start"; }
on() { beat; cap mount.txt mnt "$1" p2 || why "mount $1 failed"; }
off() { beat; cap umount.txt umnt "$1" || why "umount $1 failed" 3; }
# dropped: the kernel holds nothing of the export any more; before any stop.
dropped() { beat; cap nfsfs.txt gate_rocky superblock "${AF[@]}" -- 60 || why "the kernel still holds the export after 60 s" 3; }
again_on() { off "$1" && dropped && on "$1"; } # a new mount: no page cache

# made: the volume exists; journaled first, so cleanup finds it.
made() {
	local init=volume-init
	[ "$G-$CASE" != G4-journal ] || init='init-small'
	! grep -q " result vol $VOL made\$" "$E/journal" 2>/dev/null || return 0
	journal "intent vol $VOL"
	cap server.txt serve "$init" --name "$VOL" --bin-sha "$(plan_get artifacts homelabfs)" "${AF[@]}" || why "volume-init failed" || return
	journal "result vol $VOL made"
}

# settle: whatever happened, nothing is mounted and no daemon runs, or pinned
# (3). What is found here decides, not a call before that gave no answer: umount
# reads the mounts first, so each is tried a second time. If one still fails,
# Rocky's own mounts decide: nodemount also refuses when it never mounted.
settle() {
	local m rc=0
	[ "$NM_STAGED" = 0 ] || nm_off || nm_off || rc=1
	for m in b a; do off "$m" || off "$m" || rc=1; done
	[ "$rc" = 0 ] || nothing_mounted || return 3
	dropped || dropped || return 3
	cap stop.txt stop_clean "$VOL" || { [ $? != 3 ] || return 3; why "the daemon did not stop cleanly"; }
}

# A planned action comes at a poll of the watchdog, so its workload lasts 30 s: with
# polls of 5 s and calls of 2 s it is in time also if it is one poll late.

# --- the cases --------------------------------------------------------------------------------------------

# slow_cap N: 60 s and twice N operations of the slowest time in the window.
slow_cap() { python3 -c 'import sys; print(int(min(3600, 60 + 2 * int(sys.argv[1]) * float(sys.argv[2]) / 1000)))' "$1" "$(value OP_SLOWEST_MS)"; }

one() { up && on a && wl "$@" && off a; } # one workload on one mount

g1_mount() { one basic 120 "$WATCHDOG" a '' -- basic --total 67108864; }
g2_ids() { one ids 120 "$WATCHDOG" a '' -- ids; }
g3_kill() {
	up && on a && wl acks 300 "$WATCHDOG" a '' 12 kill9 -- acks --count 150 --interval 0.2 &&
		again_on a && wl check 120 "$WATCHDOG" a '' -- acks-check && off a
}
g4_names() {
	up && on a && wl names "$(slow_cap 4000)" "$WATCHDOG" a '' -- names &&
		again_on a && wl fresh 120 "$WATCHDOG" a '' -- names-check && off a
}
g4_fill() {
	local made=0
	up && on a && wl fill "$(slow_cap "$2")" "$WATCHDOG" a '' -- fill --kind "$1" && off a && dropped || return
	cap restart.txt stop_clean "$VOL" && cap restart.txt life "$VOL" || why "the exhausted volume did not restart" || return
	[ "$APPLY" = 0 ] || made=$(result_field fill made)
	on a && wl check "$(slow_cap 1200)" "$WATCHDOG" a '' -- fill-check --kind "$1" --made "$made" && off a
}
g4_objects() { g4_fill objects 4200; }
g4_payload() { g4_fill payload 1400; }
g4_journal() { g4_fill journal 1400; }
g5_mmap() { up && on a && on b && wl mmap 600 "$WATCHDOG" a b -- mmap && off b && off a; }
g6_locks() { one locks 120 "$WATCHDOG" a '' -- locks; }
# The audit log gets one record of ours before the pods and one after them; the
# search for denials counts only if it finds both.
g7_pods() {
	local token=hfs-gate-$RUN-$CASE-$NN
	up || return
	cap audit.txt gate_rocky audit-mark "${AF[@]}" -- "$token" || say "$G $CASE-$NN: no record could be written to the audit log"
	cap mount.txt gate_rocky mount-context --mnt a "${AF[@]}" || why "the mount with an SELinux context failed" || return
	wl pods 300 "$WATCHDOG" a '' -- pods "$(value G7_IMAGE)" && off a || return
	cap avc.txt again gate_rocky avc "${AF[@]}" -- "$T0" "$token" || why "the audit log was not read"
}
g8_open() {
	up && on a && wl acks 300 "$WATCHDOG" a '' 12 restart9 -- acks --count 150 --interval 0.2 &&
		again_on a && wl check 120 "$WATCHDOG" a '' -- acks-check && off a
}

# nm_call OP ARGS...: guestgate-mount for this volume, with this attempt's number as
# the stage: it only grows on the volume's own target. The authority is the
# daemon's lifetime, which nfs7-serve.sh numbers and never uses twice.
nm_call() {
	local life
	life=$(serve status --name "$VOL" | awk '$1 == "LIFETIME" {print $2}')
	[[ $life =~ ^life-[0-9]+$ ]] || [ "$APPLY" = 0 ] || return 1
	gate_rocky nm "${AF[@]}" -- "$VOL" "$1" --stage "$((10#$NN))" --authority "$VOL/${life:-life-0}" "${@:2}"
}
nm_off() {
	local rc=0
	beat
	cap nm.txt nm_call umount --stop "$NM_STOP" --wait 60s || rc=$?
	[ "$APPLY" = 0 ] || again gate_rocky nm-record -- "$VOL" "$((10#$NN))" >"$D/record.json" 2>>"$D/nm.txt" || why "nodemount's record was not read"
	[ "$rc" != 0 ] || NM_STAGED=0
	return "$rc"
}

# g8_umount KIND: write, end the daemon (KIND), new lifetime, umount by nodemount.
g8_umount() {
	local id=''
	NM_STOP=unknown
	up && on a && wl root-id 120 "$WATCHDOG" a '' -- root-id && off a && dropped || return
	[ "$APPLY" = 0 ] || id=$(result_field root-id inode)
	[ "$APPLY" = 0 ] || [[ $id =~ ^[1-9][0-9]*$ ]] || why "the volume's root inode was not read" || return
	NM_STAGED=1
	cap nm.txt nm_call stage --stop unknown --file-id "${id:-1}" || why "nodemount did not mount" || return
	wl acks 300 "$WATCHDOG" n '' -- acks --count 20 --tag "-$NN" || return
	NM_STOP=$1
	case $1 in
	clean) cap restart.txt serve restart9 --name "$VOL" "${AF[@]}" ;;
	killed) cap kill.txt serve kill9 --name "$VOL" "${AF[@]}" ;;
	esac || why "the restart failed" || return
	nm_off || why "nodemount did not unmount" || return
	dropped && on a && wl check 120 "$WATCHDOG" a '' -- acks-check --tag "-$NN" && off a
}
g8_clean() { g8_umount clean; }
g8_killed() { g8_umount killed; }

g9_checks() { # on the old mount, then on a new one
	wl check 900 300 a '' -- sqlite-check && again_on a && wl fresh 900 300 a '' -- sqlite-check && off a
}
g9_between() {
	up && on a && wl sqlite 900 300 a '' -- sqlite-paced --interval 0.05 || return
	cap restart.txt serve restart9 --name "$VOL" "${AF[@]}" || why "the restart failed" || return
	g9_checks
}
g9_during() { up && on a && wl sqlite 900 300 a '' 15 restart9 -- sqlite-paced --interval 0.6 && g9_checks; }
g9_killed() { up && on a && wl sqlite 900 300 a '' 15 kill9 -- sqlite-paced --interval 0.6 && g9_checks; }

g10_dead() {
	cap below.txt gate_rocky below --mnt a "${AF[@]}" -- before || why "the directory below was not marked" || return
	up && on a && wl acks 300 "$WATCHDOG" a '' 12 "$1" -- acks --count 400 --interval 0.2 --until-error && off a || return
	cap below.txt gate_rocky below --mnt a "${AF[@]}" -- after || why "the directory below was not read" || return
	dropped && cap dead.txt stop_clean "$VOL" || why "the dead daemon did not stop" || return
	up && on a && wl check 120 "$WATCHDOG" a '' -- acks-check && off a
}
g10_revoked() { g10_dead fail; }
g10_stopped() { g10_dead gstop; }

# --- one attempt, one gate ------------------------------------------------------------------------------------

# frame RC: attempt.json. Written at the start without an end, so an attempt that
# is cut short stays visible and is inconclusive.
frame() {
	python3 - "$D/attempt.json" "$RUN" "$G" "$CASE-$NN" "$(stamp)" "${1-}" "$WHY" "$PLANNED" "${ACTS[@]}" <<'PY'
import json, os, sys
path, run, gate, name, now, rc, why, planned = sys.argv[1:9]
j = json.load(open(path)) if os.path.exists(path) else {'format': 1, 'run': run, 'gate': gate, 'attempt': name, 'started': now}
if rc:
    action, at, first, last = (planned or ' 0 - -').split(' ')
    first, last = (None if t == '-' else float(t) for t in (first, last))
    j.update(ended=now, rc=int(rc), why=why, acted=dict(a.split('=', 1) for a in sys.argv[9:]),
             planned={'action': action, 'at': int(at), 'from': first, 'to': last} if action else {})
with open(path + '.new', 'w') as f:
    json.dump(j, f, sort_keys=True)
    f.flush()
    os.fsync(f.fileno())
os.replace(path + '.new', path)
PY
}

seal() { (cd "$D" && find . -maxdepth 1 -type f ! -name SHA256SUMS -printf '%f\n' | sort | xargs sha256sum -- >"$D/SHA256SUMS"); }

volume_of() {
	case $G-$CASE in G8-clean | G8-killed) echo "${G,,}-$CASE" ;; *) echo "${G,,}-$CASE-$NN" ;; esac
}

# attempt CASE NN: 0 it ended (whatever its verdict), 3 pinned, 4 not started.
attempt() {
	local rc=0 quiet=0
	CASE=$1 NN=$2 WHY='' PLANNED='' NM_STAGED=0 ACTS=()
	STEP=$G/$CASE-$NN D=$E/$G/$CASE-$NN
	VOL=$(volume_of)
	say "== $G $CASE-$NN $(stamp) volume $VOL"
	if [ "$APPLY" = 0 ]; then
		T0=$(now)
		made && "${G,,}_$CASE" && settle
		return
	fi
	admit || { say "$G $CASE-$NN was not started"; return 4; }
	T0=$(again "${ROCKY[@]}" 'date +%s' </dev/null) && [[ $T0 =~ ^[0-9]+$ ]] || { say "Rocky's clock was not read; $G $CASE-$NN was not started"; return 4; }
	# The journal first: the evaluator wants it and the directories one to one.
	journal "intent attempt $STEP"
	mkdir -p "$E/$G" && mkdir "$D" && frame || { say "no evidence directory $D"; return 4; }
	again gate_rocky facts >"$D/facts-before.json" || true
	made && "${G,,}_$CASE" || rc=$?
	settle || quiet=$?
	[ "$rc" != 3 ] || rc=1
	[ "$quiet" = 0 ] || rc=$quiet
	again gate_rocky facts >"$D/facts-after.json" || true
	again gate_rocky kernlog -- "$T0" >"$D/kernel.log" || true
	again serve logs --name "$VOL" >"$D/daemon.log" || true
	frame "$rc"
	seal
	journal "result attempt $STEP rc=$rc"
	verdict
	[ "$rc" != 3 ] || { pinned; return 3; }
}

# verdict: the evaluator's word; a passed attempt's own volume is removed.
verdict() {
	local out v=failed rc=0
	out=$(evaluator attempt "$E" "$G" "$CASE-$NN") || rc=$?
	say "VERDICT $G $CASE-$NN $([ "$rc" = 0 ] && echo PASS || { [ "$rc" = 1 ] && echo FAIL || echo INCONCLUSIVE; }): $out"
	[ "$rc" != 0 ] || v=passed
	case $VOL-$v in
	g8-clean-passed | g8-killed-passed) return 0 ;; # the next attempt uses it
	esac
	if [ "$v" = passed ]; then drop_volume "$VOL"; else serve mark --name "$VOL" --failed "${AF[@]}" >/dev/null || true; fi
}
# logs_kept VOL: the daemon's own logs are here to their end: in the volume's last
# attempt, or else fetched now into logs/.
logs_kept() {
	local g=${1%%-*} c=${1#*-} f last=''
	for f in "$E/${g^^}/$c/daemon.log" "$E/${g^^}/$c"-??/daemon.log; do [ ! -e "$f" ] || last=$f; done
	[ -z "$last" ] || [ "$(tail -n 1 "$last")" != 'LOGS END' ] || return 0
	mkdir -p "$E/logs" && again serve logs --name "$1" >"$E/logs/$1.log" && [ "$(tail -n 1 "$E/logs/$1.log")" = 'LOGS END' ]
}

# drop_volume VOL: a passed volume goes, once its daemon's logs are here; one that is
# marked failed is refused there.
drop_volume() {
	serve mark --name "$1" --passed "${AF[@]}" >/dev/null || true
	logs_kept "$1" || { say "volume $1 is kept: its daemon's logs were not fetched"; return 0; }
	serve cleanup --name "$1" --pin clear "${AF[@]}" >/dev/null || say "volume $1 is kept"
}

# inconclusive G: how many attempts of G had to be repeated, and which of them were
# stopped for the daemon's memory.
inconclusive() {
	{ evaluator evaluate "$E" --gate "$1" --json || true; } | python3 -c '
import json, sys
cases = [c for g in json.load(sys.stdin)["gates"] for c in g["cases"]]
n, mem = sum(c["inconclusive"] for c in cases), [a for c in cases for a in c["stopped_for_memory"]]
print("%d inconclusive attempt%s" % (n, "" if n == 1 else "s") + ("; stopped for memory: " + " ".join(mem) if mem else ""))' || echo "inconclusive attempts not counted"
}

gate() {
	local next rc c
	G=$1
	if [ "$APPLY" = 0 ]; then
		for c in $(evaluator table | awk -v g="$G" '$1 == g {print $2}'); do attempt "$c" 01 || return; done
		return 0
	fi
	while :; do
		! stop_asked || { say "RESULT STOPPED before the next attempt of $G; nothing is mounted, Rocky runs"; return 4; }
		next=$(evaluator next "$E" "$G") || { say "the evaluator gave no next step: $next"; return 4; }
		case $next in
		'DONE PASS')
			[ "$G" != G8 ] || for c in g8-clean g8-killed; do drop_volume "$c"; done
			say "RESULT $G PASS ($(inconclusive "$G"))"
			return 0
			;;
		'DONE FAIL') say "RESULT $G FAIL ($(inconclusive "$G"))"; return 1 ;;
		'DONE '*) say "RESULT $G INCONCLUSIVE ($(inconclusive "$G"))"; return 4 ;;
		RUN\ *) read -r _ c rc <<<"$next"; attempt "$c" "$rc" || return ;;
		*) say "unknown next step: $next"; return 4 ;;
		esac
	done
}

run_gates() {
	local g rc=0 r list=(G1 G2 G3 G4 G5 G6 G7 G8 G9 G10)
	[ -n "$GATE" ] || usage
	[ "$GATE" = all ] || list=("$GATE")
	[ "$APPLY" = 0 ] || [ "$(state_of prepare)" = passed ] || die "prepare has not passed ($(state_of prepare))"
	rm -f "$E/STOP"
	[ "$APPLY" = 0 ] || cut_off || return
	for g in "${list[@]}"; do
		r=0
		if [ "$APPLY" = 1 ] && [ "$g" != G1 ] && [ "$(evaluator next "$E" G1)" != 'DONE PASS' ]; then
			say "REFUSED $g: G1 is the smoke case of this binary, which no window ran; it has not passed"
			[ "$GATE" = all ] || return 2
			return "$rc"
		fi
		gate "$g" || r=$?
		case $r in
		0) ;;
		# One gate's failure does not hide the others; every attempt starts from
		# a new volume and a new admission. Pinned, stopped or refused ends it.
		1) rc=1 ;;
		4) [ "$rc" != 0 ] || rc=4; ! stop_asked && gate_was_judged "$g" || return "$rc" ;;
		*) return "$r" ;;
		esac
	done
	return "$rc"
}
# cut_off: an attempt that the journal began and did not end (a killed driver)
# left its daemon, or the dead-man's refuse-all. Once nothing is mounted it is
# stopped here, as cleanup would; if something is, the admission refuses. In G8
# nodemount's record of that stage is still live and would refuse every later
# one: its own umount finds the target free and retires it.
cut_off() {
	local last out
	last=$(sed -n 's|.* \(intent\) attempt \(G[0-9]*\)/\([a-z]*\)-\([0-9]*\)$|\1 \2 \3 \4|p; s|.* result attempt .*|result|p' "$E/journal" 2>/dev/null | tail -n 1)
	[ "${last%% *}" = intent ] || return 0
	read -r _ G CASE NN <<<"$last"
	nothing_mounted || return 0
	VOL=$(volume_of)
	case $G-$CASE in
	G8-clean | G8-killed)
		out=$(nm_call umount --stop unknown --wait 60s 2>&1) || grep -q '"reason":"no-record"' <<<"$out" || {
			say "$out"
			say "RESULT STOP $G $CASE-$NN was cut off, and nodemount did not close its record: no attempt is started"
			return 4
		}
		;;
	esac
	say "$G $CASE-$NN was cut off: its daemon is stopped"
	D=$E/$G/$CASE-$NN # its stop.txt: a daemon that ended by itself is a finding there too
	if [ -d "$D" ]; then
		step stop-cut-off cap stop.txt serve stop --name "$VOL" --pin clear "${AF[@]}" || true
	else
		step stop-cut-off serve stop --name "$VOL" --pin clear "${AF[@]}" || true
	fi
}

# gate_was_judged G: G ended INCONCLUSIVE by its rules, not by an admission.
gate_was_judged() { [ "$(evaluator next "$E" "$1")" = 'DONE INCONCLUSIVE' ]; }

status() {
	say "lock $GATE_LOCK: $(flock -n "$GATE_LOCK" true 2>/dev/null && echo free || echo "held, $(tail -n 1 "$GATE_LOCK" 2>/dev/null)")"
	[ ! -e "$E/STOP" ] || say "a stop was asked for"
	tail -n 5 "$E/journal" 2>/dev/null
	say "mounts from the server on Rocky: $(pin_state)"
	evaluator evaluate "$E"
	return 0
}

locked() {
	gate_lock
	one_lock
	trap 'STOP_ASKED=1' TERM
	"$@" || return
	gate_end
}

# dry_end RC NAME: the last line of a run without --apply. A pin is 1 and in that
# line, whatever the action made of it: 3 is a dry run that found nothing. Any
# other fault was said before and keeps its code.
dry_end() {
	local pin='' mounts
	if ! nothing_mounted; then
		mounts=$(pins pin-check 2>/dev/null | awk '$1 == "PIN" {print $4}' | sort -u | paste -sd' ' -)
		pin="the mounts on Rocky were not read, so it counts as pinned"
		[ -z "$mounts" ] || pin="PINNED, a mount is left: $mounts"
	elif [ "$1" = 3 ]; then
		pin="no mount is left, but the marker of a pin is on f3 or was not read"
	fi
	[ -z "$pin" ] || { say "RESULT DRY RUN $2: $pin; nothing was changed or tested"; return 1; }
	say "RESULT DRY RUN $2: nothing was changed or tested"
	[ "$1" = 0 ] || return "$1"
	return 3
}

gate_main() {
	parse "$@"
	case $ACTION in
	plan) plan; return ;;
	check | status | prepare | run | cleanup | stop) gate_plan_ok ;;
	*) usage ;;
	esac
	case $ACTION in
	stop) : >"$E/STOP" && say "the run ends after the attempt that is running"; return ;;
	check | status) "$ACTION"; return ;;
	esac
	if [ "$APPLY" = 1 ] && [ -z "${GUESTGATE_INNER:-}" ]; then detach "$@"; return; fi
	local rc=0
	case $ACTION in
	prepare | cleanup) locked "$ACTION" || rc=$? ;;
	run) locked run_gates || rc=$? ;;
	esac
	[ "$APPLY" = 1 ] || { dry_end "$rc" "$ACTION${GATE:+ $GATE}"; return; }
	return "$rc"
}

if [ "${BASH_SOURCE[0]}" = "$0" ]; then gate_main "$@"; fi
