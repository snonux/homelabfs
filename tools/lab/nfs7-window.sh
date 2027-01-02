#!/bin/bash
# nfs7-window.sh (task a55 phase 2): the NFS7 window driver on the
# workstation. docs/lab/NFS7-window-plan.md: every rule there binds; this
# script implements sections 2 (memory and VM order), 3 (replication
# waits), 5 (the hard-mount watchdog), 5a (the pin) and 6 (W0-W9).
#
#   nfs7-window.sh plan      --run RUN --bin HOMELABFS --nfsfront-test BIN --expect-slot SLOT:FUNCTION
#                            [--repl PAIR]... [--evidence DIR]
#   nfs7-window.sh preflight --run RUN [--evidence DIR]          (W0, read-only)
#   nfs7-window.sh run       --run RUN --step Wn [--apply] [--evidence DIR]
#   nfs7-window.sh rollback  --run RUN [--apply] [--evidence DIR]
#   nfs7-window.sh cleanup   --run RUN [--apply] [--evidence DIR] (= W9)
#   nfs7-window.sh undo-w3   --run RUN --from OLDRUN [--apply] [--evidence DIR] (B6; B7: RUN is its own)
#   nfs7-window.sh close-line --run RUN --line N [--apply] [--evidence DIR] (a person's: a cut journal line)
#
# Without --apply every step is a dry run: it calls each tool's own dry run
# and prints every changing command with its inputs; only read-only checks
# reach f3 and Rocky. plan writes $E/plan.json and its SHA-256; every later
# action refuses unless the tools and binaries still match that reviewed
# fill. Each step journals "intent STEP" before and "result STEP rc=N"
# after in $E/journal and its outcome in $E/state.json, so rollback and
# cleanup can resume after an apply that was cut short.
#
# Memory (section 2): available = (free + inactive) x pagesize + ARC above
# c_min. W0 STOPs unless M0 + 12 GiB >= 13 GiB with Rocky running; Rocky is
# started (W5b, rollbacks) only when all four FreeBSD VMs are stopped, no
# vmm context and no hfs-zq3 launch exist, swap is 0, no run daemon runs
# and available >= 13 GiB (re-read every 30 s for 5 min).
#
# Hard-mount watchdog (section 5.3), for every W6-W8 workload: progress is
# ONLY a completed operation of nfs7-client.py (a PROGRESS or ERROR line:
# the call returned) or a rise of the lifetime's non-JUKEBOX replies in
# nfs-status (calls - jukebox_replies - dropped_replies). Raw calls and
# mountstats bytes are not progress: a JUKEBOX loop raises both. After
# HFS_NFS_WATCHDOG (120 s; W8-d 300 s) without progress, or at the step's
# wall-clock cap, it runs `nfs7-serve.sh fail` (SIGUSR1), never stop. No
# completed operation and no rise of non-JUKEBOX replies within
# HFS_NFS_WATCHDOG_GRACE (10 s) of a fail, planned or not (a bare nfs-status
# reply is not enough): `nfs7-serve.sh hung` (SIGQUIT, then refuse-all). No
# daemon at all while a mount exists: `hung`, which starts refuse-all at
# once. The f3 heartbeat is touched on every poll (<= 30 s). Phase C
# (section 2) on every poll: the daemon's RSS <= 512 MiB and f3's swap 0,
# read by `nfs7-serve.sh status`; a breach, or a value that cannot be read,
# runs fail and STOPs the step.
#
# The server runs in a VNET jail on f3 (nfs7-jail.sh, fill r8): f3's pf drops
# all traffic to an address of f3 itself. W1a makes switch and jail and proves
# the path with a second jail in Rocky's place, before Rocky is ever stopped.
#
# Any STOP runs pin-check, then the rollbacks that are safe at that point in
# reverse order, none that the pin forbids, and writes RESULT STOP (or
# RESULT STOP PINNED). Never: kill -9, umount -f or -l, vm poweroff.
#
# Signals (task bc5): Ctrl-C (INT), TERM and HUP end the action with its own
# last RESULT line, which says what is done, what is not and the next command,
# also when the terminal signals the whole group (the step log's tee ignores
# them). A signal waits for the command running then (an ssh can take long):
# `kill PID` may seem to do nothing for a while. Nothing is rolled back.
#
# The lock (task vc5): an apply takes the one lock of fence-owed.sh, which a
# guest gate, a fence and a power cut run take too, so a second driver is
# refused at once, before anything changes. rollback, cleanup (W9) and undo-w3
# only undo: they go on when the lock file cannot be written. A dry run and W0
# only read and take none.
set -uo pipefail

REPO=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
LAB=$REPO/tools/lab
GIB=1073741824
WATCHDOG=${HFS_NFS_WATCHDOG:-120}
GRACE=${HFS_NFS_WATCHDOG_GRACE:-10}
POLL=${HFS_NFS7_POLL:-5}
MEM_RETRY=${HFS_NFS7_MEM_RETRY:-30}
MEM_WAIT=${HFS_NFS7_MEM_WAIT:-300}
REPL_WAIT=${HFS_NFS7_REPL_WAIT:-600}
STOP_LATE=300 # s after a stop's request that it may still come (vms.sh waits 120 s; J1)
SSH_S=${HFS_NFS7_SSH_S:-2} # the slowest ssh call W6.3's limits allow for (r7 review N2)
TOOLS=(vms.sh nfs7-net.sh nfs7-jail.sh nfs7-rocky.sh nfs7-serve.sh nfs7-client.sh nfs7-client.py nfs7-window.sh fence-owed.sh)
F3=(ssh -o BatchMode=yes -o ConnectTimeout=10 f3)
# Rocky: strict checking against the pinned file, which names the host
# `rocky,10.20.0.123`; the alias makes `rocky.lan` look up that line (W0 B2).
ROCKY=(ssh -o BatchMode=yes -o StrictHostKeyChecking=yes -o "UserKnownHostsFile=$REPO/docs/lab/rocky-known_hosts" -o HostKeyAlias=rocky -o ConnectTimeout=10 root@rocky.lan)
F2=(ssh -o BatchMode=yes -o ConnectTimeout=10 f2)

ACTION='' RUN='' STEP='' APPLY=0 E='' BIN='' NFT='' SLOT='' FROM='' LINE=''
REPL=()
AF=()
WD_ACTED=none
# shellcheck source=tools/lab/fence-owed.sh disable=SC1091 # followed from the top of the checkout
. "$LAB/fence-owed.sh" # the lock: take_lock, note_lock

say() { printf '%s\n' "$*"; }
# act CMD...: a changing local command (vms.sh). Runs only with --apply;
# a dry run prints it.
act() {
	if [ "$APPLY" = 1 ]; then "$@"; else say "+ $*"; fi
}
die() {
	printf 'REFUSED %s\n' "$*" >&2
	REFUSAL=$*
	exit 2
}

# --- the last line (task bc5, review round 1) ----------------------------------------
# Every end of a window action (preflight, run, rollback, cleanup, undo-w3)
# prints its own RESULT line as the last line on stdout: a pass, a dry run,
# a failure, a refusal, an error and a signal (not SIGKILL, which no shell
# sees). result prints one; result_at_exit prints one for an end that had
# none. A dry run says so in it (W0 only reads, so never for W0).
RESULT_SAID=0 RESULT_NAME='' REFUSAL='' SIGNAL=''
result() { say "RESULT $*"; RESULT_SAID=1; }
dry_note() { [ "$APPLY" = 1 ] || [ "$RESULT_NAME" = W0 ] || printf ' (dry run: nothing was done)'; }

# Progress (review round 2, B2): an action that changes hosts in parts
# (rollback_all, w9, undo_w3) names them with parts LABEL "PART..." NEXT and
# each one with part PART as it begins. An apply cut off without its own line
# then says which parts are behind it (done, or not needed), which one was cut
# off, which did not start, whether Rocky may be stopped, and the next command.
# A step cut off before any rollback says that its changes may be done.
PARTS_OF='' PARTS='' PART='' NEXT=''
parts() { PARTS_OF=$1 PARTS=$2 PART='' NEXT=$3; }
part() { PART=$1; }
progress_note() {
	local p before='' after='' seen=0
	[ "$APPLY" = 1 ] || return 0
	if [ -n "$PARTS" ]; then
		for p in $PARTS; do
			if [ "$p" = "$PART" ]; then
				seen=1
			elif [ "$seen" = 0 ]; then
				before="$before $p"
			else
				after="$after $p"
			fi
		done
		[ -n "$PART" ] || { after=$before before=''; }
		printf '; %s parts behind it (see their lines above):%s; cut off in: %s; not started:%s' "$PARTS_OF" "${before:- none}" "${PART:-none}" "${after:- none}"
	else
		printf '; changes of %s may be done (journal %s)' "$RESULT_NAME" "$E/journal"
	fi
	if grep -q ' intent rocky-stopped$' "$E/journal" 2>/dev/null; then
		printf '; Rocky may be stopped (vm list on f3)'
	fi
	printf '; next: inspect, then %s' "${NEXT:-$(next_default)}"
}
# next_default: the next command of an action cut off before it named parts.
next_default() {
	case $RESULT_NAME in
	W9) echo "nfs7-window.sh cleanup --run $RUN --evidence $E --apply" ;;
	undo-w3) echo "nfs7-window.sh undo-w3 --run $RUN --from $FROM --evidence $E --apply" ;;
	*) echo "nfs7-window.sh rollback --run $RUN --evidence $E --apply" ;;
	esac
}
result_at_exit() {
	local rc=$?
	# A subshell or background function that inherited the trap before bash
	# reset it (review round 2, N2) prints nothing: the driver itself does.
	[ "$BASHPID" = "$$" ] || exit "$rc"
	trap - EXIT
	# A signal that comes while a function runs with its stdout in a file
	# (f3_snapshot >"$snap", pin_state's log) runs this trap inside that
	# redirection: the line goes to the action's own stdout, kept on fd 9.
	if { true >&9; } 2>/dev/null; then exec >&9; fi
	if [ -n "$RESULT_NAME" ] && [ "$RESULT_SAID" = 0 ]; then
		if [ -n "$SIGNAL" ]; then
			result "STOP $RESULT_NAME SIG$SIGNAL: ended by a signal, not finished$(progress_note)$(dry_note)"
		elif [ "$REFUSAL" = usage ]; then
			result "REFUSED $RESULT_NAME: usage (nothing was done)"
		elif [ -n "$REFUSAL" ]; then
			result "REFUSED $RESULT_NAME: $REFUSAL$(dry_note)"
		elif [ "$rc" = 2 ]; then
			result "REFUSED $RESULT_NAME: see the lines above and stderr$(dry_note)"
		else
			result "STOP $RESULT_NAME rc $rc: ended without its own line (an error above)$(progress_note)$(dry_note)"
		fi
	fi
	exit "$rc"
}
# result_trap NAME: from here on every end of the action NAME has its line.
result_trap() {
	RESULT_NAME=$1
	exec 9>&1 # the action's stdout, for result_at_exit (run_step: its tee)
	trap result_at_exit EXIT
	trap 'SIGNAL=INT; exit 130' INT
	trap 'SIGNAL=TERM; exit 143' TERM
	trap 'SIGNAL=HUP; exit 129' HUP
}
# action_name ACTION: the name an action's line carries before its arguments
# are parsed (review round 2, N3: a usage error has its line too); none for
# plan, which writes the fill and changes no host.
action_name() {
	case ${1-} in
	plan) ;; preflight) echo W0 ;; cleanup) echo W9 ;; run) echo run ;;
	rollback | undo-w3) echo "$1" ;; *) echo "${1:-none}" ;;
	esac
}
now() { date +%s; }
stamp() { date -u +%Y-%m-%dT%H:%M:%SZ; }
# journal TEXT: one line. A last line that a full disk cut (no newline) is ended
# first, so that only it is lost and this one stays readable (review round 3,
# H1: a stop of Rocky written behind it would be lost too). A person closes the
# cut one (close-line).
journal() {
	[ "$APPLY" = 1 ] || return 0
	[ -z "$(tail -c 1 "$E/journal" 2>/dev/null)" ] || printf '\n' >>"$E/journal" || return 1
	# On the disk before the step goes on, the folder's entry too (a new run's
	# first line): a power cut of this machine must not take back a stop of
	# Rocky (review round 4, J4; as fence-window.sh's journal).
	printf '%s %s\n' "$(stamp)" "$*" >>"$E/journal" && sync "$E/journal" "$E"
}
watchdog_line() {
	say "WATCHDOG $*"
	printf '%s %s\n' "$(stamp)" "$*" >>"$E/watchdog.log"
}

usage() {
	sed -n '6,14p' "${BASH_SOURCE[0]}" >&2
	REFUSAL=usage
	exit 2
}

parse() {
	ACTION=${1-}
	[ $# -gt 0 ] && shift
	while [ $# -gt 0 ]; do
		case $1 in
		--apply) APPLY=1 ;;
		--run | --step | --evidence | --bin | --nfsfront-test | --expect-slot | --repl | --from | --line)
			[ $# -ge 2 ] || usage
			case $1 in
			--run) RUN=$2 ;; --step) STEP=$2 ;; --evidence) E=$2 ;; --bin) BIN=$2 ;; --from) FROM=$2 ;; --line) LINE=$2 ;;
			--nfsfront-test) NFT=$2 ;; --expect-slot) SLOT=$2 ;; --repl) REPL+=("$2") ;;
			esac
			shift
			;;
		*) usage ;;
		esac
		shift
	done
	[ -z "$FROM" ] || [[ $FROM =~ ^nfs7-[0-9]{8}-r[0-9]{1,3}$ && $FROM != "$RUN" ]] || usage
	# Absolute: the lock and owed name this folder from anywhere.
	if [[ $ACTION == close-line && $RUN =~ ^canary-([0-9]{8})-(r[0-9]{1,3})$ ]]; then
		# A canary's cut journal line is closed here too (fence-owed.sh, task
		# rk5); no other action of the window takes a canary.
		E=$(realpath -m "${E:-$REPO/docs/lab/results/${BASH_REMATCH[1]}-canary-${BASH_REMATCH[2]}}")
	else
		[[ $RUN =~ ^nfs7-([0-9]{8})-r[0-9]{1,3}$ ]] || usage
		E=$(realpath -m "${E:-$REPO/docs/lab/results/${BASH_REMATCH[1]}-nfs7}")
	fi
	[ "$APPLY" = 0 ] || AF=(--apply)
	mkdir -p "$E"
}

# --- remote tools -------------------------------------------------------------

# safe_args: only plain words cross to a remote shell (no quoting needed).
safe_args() {
	local a
	for a; do [[ $a =~ ^[A-Za-z0-9._:=/,+@-]*$ ]] || die "unsafe argument for a remote tool: $a"; done
	printf '%s ' "$@"
}
f3_tool() {
	local tool=$1 args
	shift
	args=$(safe_args "$@") || exit 2
	"${F3[@]}" "doas -n /bin/sh -s -- $args" <"$LAB/$tool"
}
rocky_tool() {
	local tool=$1 args
	shift
	args=$(safe_args "$@") || exit 2
	"${ROCKY[@]}" "bash -s -- $args" <"$LAB/$tool"
}
serve() { f3_tool nfs7-serve.sh "$1" --run "$RUN" "${@:2}"; }
client() { rocky_tool nfs7-client.sh "$1" --run "$RUN" "${@:2}"; }

# --- plan and its check -----------------------------------------------------------

sha_of() { sha256sum "$1" | cut -d' ' -f1; }

plan() {
	local t
	[ -f "$BIN" ] && [ -f "$NFT" ] || die "plan needs --bin (FreeBSD homelabfs with 865) and --nfsfront-test"
	[[ $SLOT =~ ^[0-9]{1,2}:[0-7]$ ]] ||
		die "plan needs --expect-slot SLOT:FUNCTION: network1's PCI slot and function from vm-bhyve's code (W0; 1.7.5 gives 5:1)"
	{
		printf '{"run":"%s","switch":"hfsnfs","f3":"172.31.254.1/24","rocky":"172.31.254.2/24","port":32049,"jail":"hfsnfs7",' "$RUN"
		printf '"mac":"58:9c:fc:0a:55:02","expect_slot":"%s","watchdog_s":%s,"grace_s":%s,' "$SLOT" "$WATCHDOG" "$GRACE"
		printf '"repl":[%s],"artifacts":{' "$(printf '"%s",' "${REPL[@]}" | sed 's/,$//')"
		printf '"homelabfs":"%s","nfsfront.test":"%s"' "$(sha_of "$BIN")" "$(sha_of "$NFT")"
		for t in "${TOOLS[@]}"; do printf ',"%s":"%s"' "$t" "$(sha_of "$LAB/$t")"; done
		printf '}}\n'
	} >"$E/plan.json"
	python3 -m json.tool "$E/plan.json" >/dev/null || die "plan.json is not valid JSON"
	cp "$BIN" "$E/homelabfs.bin" && cp "$NFT" "$E/nfsfront.test.bin"
	sha_of "$E/plan.json" >"$E/plan.sha256"
	say "plan $E/plan.json sha256 $(cat "$E/plan.sha256")"
}

plan_get() { python3 -c 'import json,sys; v=json.load(open(sys.argv[1])); [v:=v[k] for k in sys.argv[2:]]; print(v)' "$E/plan.json" "$@"; }

# plan_ok: only the reviewed fill runs: plan.json unchanged, every tool and
# binary still has the SHA-256 recorded in it.
plan_ok() {
	local t
	[ -f "$E/plan.json" ] || die "no $E/plan.json (run plan first; the review checks its hash)"
	[ "$(sha_of "$E/plan.json")" = "$(cat "$E/plan.sha256")" ] || die "plan.json changed after its hash was recorded"
	for t in "${TOOLS[@]}"; do
		[ "$(sha_of "$LAB/$t")" = "$(plan_get artifacts "$t")" ] || die "$t differs from the reviewed fill"
	done
	[ "$(sha_of "$E/homelabfs.bin")" = "$(plan_get artifacts homelabfs)" ] || die "homelabfs differs from the reviewed fill"
}

# --- state -------------------------------------------------------------------------

state_set() {
	[ "$APPLY" = 1 ] || [ "$1" = W0 ] || return 0
	python3 - "$E/state.json" "$1" "$2" "${3:-}" <<'EOF'
import json, os, sys, time
path, step, outcome, why = sys.argv[1:]
s = json.load(open(path)) if os.path.exists(path) else {}
s[step] = {"outcome": outcome, "why": why, "utc": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())}
json.dump(s, open(path, "w"), indent=1, sort_keys=True)
EOF
}
# state_undone: from the start of a rollback on, no step before it counts as
# passed for step_gate, but W0, which only read: a step that waited for the
# lock meanwhile is refused, and a window takes the next run.
state_undone() {
	python3 - "$E/state.json" <<'EOF'
import json, os, sys
path = sys.argv[1]
s = json.load(open(path)) if os.path.exists(path) else {}
for step, v in s.items():
    if step != "W0" and v.get("outcome") == "passed":
        v["outcome"] = "rolled back"
json.dump(s, open(path, "w"), indent=1, sort_keys=True)
EOF
}
state_of() { python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get(sys.argv[2],{}).get("outcome","none"))' "$E/state.json" "$1" 2>/dev/null || echo none; }

# W1b needs W1a: no Rocky stop before the self-test proved f3's side (B3).
# step_gate: a step runs only after the steps it depends on (W5 failing
# sends the window to W5b and then W9; W6-W8 need W5 and W5c passed).
step_gate() {
	local need=()
	case $1 in
	W0 | W9) return 0 ;;
	W1) need=(W0) ;; W1a) need=(W1) ;; W1b) need=(W1a) ;; W2) need=(W1b) ;; W3) need=(W2) ;; W4) need=(W3) ;; W5) need=(W4) ;;
	# B1: no second NIC before the LAN name pin was proven by a reboot (W1b).
	W5b) [ "$(state_of W5)" != none ] || die "W5b needs W5 run (passed or failed)"; need=(W1b W3) ;;
	W5c) need=(W5b) ;; W6) need=(W5 W5c) ;; W7) need=(W6) ;; W8) need=(W7) ;;
	*) die "unknown step $1" ;;
	esac
	local n
	for n in "${need[@]}"; do [ "$(state_of "$n")" = passed ] || die "$1 needs $n passed (state: $(state_of "$n"))"; done
}

# --- section 2: memory ---------------------------------------------------------------

# snap_section FILE NAME: one "== NAME" section of a read-only snapshot.
snap_section() { awk -v n="== $2" '$0 == n {on = 1; next} /^== / {on = 0} on' "$1"; }
sysctl_of() { snap_section "$1" sysctl | awk -v k="$2:" '$1 == k {print $2}'; }

# mem_available FILE: section 2's available memory in bytes.
mem_available() {
	local ps free inact arc cmin above
	ps=$(sysctl_of "$1" hw.pagesize) free=$(sysctl_of "$1" vm.stats.vm.v_free_count)
	inact=$(sysctl_of "$1" vm.stats.vm.v_inactive_count) arc=$(sysctl_of "$1" kstat.zfs.misc.arcstats.size)
	cmin=$(sysctl_of "$1" kstat.zfs.misc.arcstats.c_min)
	[[ $ps$free$inact$arc$cmin =~ ^[0-9]+$ && -n $ps && -n $free && -n $inact && -n $arc && -n $cmin ]] || return 1
	above=$((arc - cmin))
	[ "$above" -gt 0 ] || above=0
	echo $(((free + inact) * ps + above))
}
vm_state_of() { snap_section "$1" 'vm list' | awk -v n="$2" '$1 == n {print $NF}'; }
# foreign_running FILE: VMs this window does not own (iormesh's iom1-3 or any
# other) that are not Stopped. They are observed, never stopped or started:
# one running stops admission and W0 (plan sections 1 and 2).
foreign_running() {
	snap_section "$1" 'vm list' | awk 'NR > 1 && $1 !~ /^(rocky|freebsd|hfs-test[0-2])$/ && $NF != "Stopped" {print $1}'
}
swap_used() { snap_section "$1" swap | awk 'NR > 1 {u += $3} END {print u + 0}'; }

f3_snapshot() {
	"${F3[@]}" 'doas -n /bin/sh -s' <<'EOF'
echo '== vm list'; vm list
echo '== vmm'; ls /dev/vmm 2>/dev/null || true
echo '== swap'; swapinfo -k
echo '== sysctl'; sysctl hw.physmem hw.pagesize vm.stats.vm.v_free_count vm.stats.vm.v_inactive_count kstat.zfs.misc.arcstats.size kstat.zfs.misc.arcstats.c_min net.inet.ip.forwarding
echo '== daemons'; ps -ax -ww -o pid= -o args= | grep -E 'nfs-serve --config /var/tmp/hfs-nfs7-|hfs-zq3-' | grep -v grep || true
echo '== sockstat'; s=$(sockstat -4l -p 32049 2>&1) || s="x sockstat failed: $s"; printf '%s\n' "$s" | awk 'NR > 1 || /^x /'
EOF
}

# admit_rocky FILE: the phase C admission of section 2, on one snapshot.
# admit_rocky FILE [AVAIL]: AVAIL replaces the memory read from FILE (the
# projected dry run below).
admit_rocky() {
	local vm avail=${2:-}
	for vm in freebsd hfs-test0 hfs-test1 hfs-test2; do
		[ "$(vm_state_of "$1" "$vm")" = Stopped ] || { say "admission: $vm is not stopped"; return 1; }
	done
	vm=$(foreign_running "$1" | tr '\n' ' ')
	[ -z "$vm" ] || { say "admission: foreign VM ${vm% } runs (never stopped by this window)"; return 1; }
	[ -z "$(snap_section "$1" vmm)" ] || { say "admission: vmm contexts exist: $(snap_section "$1" vmm | tr '\n' ' ')"; return 1; }
	[ -z "$(snap_section "$1" daemons)" ] || { say "admission: a run daemon or hfs-zq3 launch exists"; return 1; }
	[ "$(swap_used "$1")" = 0 ] || { say "admission: swap in use"; return 1; }
	[ -n "$avail" ] || avail=$(mem_available "$1") || { say "admission: no memory evidence"; return 1; }
	[ "$avail" -ge $((13 * GIB)) ] || { say "admission: available $avail < 13 GiB"; return 1; }
	say "admission: available $avail bytes"
}

# rocky_start: the memory rule, retried every MEM_RETRY s for MEM_WAIT s
# (ARC shrinks slowly), then vms.sh start-rocky, which judges the same once more
# on f3. The replication is waited for first: no wait between reading and start.
rocky_start() {
	local t0 snap=$E/$STEP-admission.txt
	if [ "$APPLY" = 0 ] && f3_snapshot >"$snap" && [ "$(vm_state_of "$snap" rocky)" != Stopped ]; then
		rocky_start_projected "$snap"
		return
	fi
	[ "$APPLY" = 0 ] || repl_idle || return 1
	t0=$(now)
	until f3_snapshot >"$snap" && admit_rocky "$snap"; do
		if [ $(($(now) - t0)) -ge "$MEM_WAIT" ]; then
			say "STOP: Rocky start not admitted after $MEM_WAIT s; Rocky $([ "$(vm_state_of "$snap" rocky)" = Stopped ] && echo stays stopped || echo is not stopped)"
			return 1
		fi
		sleep "$MEM_RETRY"
	done
	[ "$APPLY" = 1 ] || { say "+ vms.sh --approved-action start-rocky"; return 0; }
	"$LAB/vms.sh" --approved-action start-rocky
}
# rocky_up: a start of Rocky by this run, noted before it as every change is: a
# start that was cut off may have happened, and the journal says so (journal_debt:
# "rocky starting", whose way out looks at Rocky first). No start without the note.
rocky_up() {
	journal "intent rocky-started" || { say "STOP $STEP: $E/journal does not take 'intent rocky-started' (a full disk?): Rocky is not started"; return 1; }
	rocky_start
}

# project_stopped SNAP OUT: SNAP as `vms.sh stop-rocky` would leave it: rocky
# Stopped and its vmm context gone; every other VM, context, daemon and swap
# as read.
project_stopped() {
	awk '/^== / {sec = $0} sec == "== vm list" && $1 == "rocky" {$NF = "Stopped"} sec == "== vmm" && $0 == "rocky" {next} {print}' "$1" >"$2"
}

# rocky_start_projected SNAP: a dry run's start admission while Rocky still
# runs (W1b; review a55b round 1): the stop was only printed, so the live
# snapshot still holds Rocky's context and memory. Admit on the projection,
# with available memory = W0's recorded M0 + Rocky's 12 GiB; print the start.
# undo-w3 runs before any W0 of its run (B7, G2): M0_LIVE=1 takes M0 from
# SNAP itself, read now with Rocky running, as W0 reads its M0.
M0_LIVE=0
rocky_start_projected() {
	local proj=$E/$STEP-admission-projected.txt w0=$E/W0-preflight/f3.txt m0 what="W0's M0"
	[ "$M0_LIVE" = 0 ] || { w0=$1; what="M0 read now with Rocky running ($1)"; }
	project_stopped "$1" "$proj"
	if [ ! -f "$w0" ] || ! m0=$(mem_available "$w0"); then
		say "STOP (dry run): no $([ "$M0_LIVE" = 0 ] && echo W0 || echo snapshot) memory record in $w0; Rocky is running and was not stopped"
		return 1
	fi
	say "dry run: admission projected as after stop-rocky (Rocky's vmm context dropped, available = $what $m0 + 12 GiB)"
	admit_rocky "$proj" $((m0 + 12 * GIB)) || {
		say "STOP (dry run): the projected Rocky start is not admitted; Rocky is running and was not stopped"
		return 1
	}
	say "+ vms.sh --approved-action start-rocky"
}

# --- section 3: replication -----------------------------------------------------

# repl_idle: zrepl shows no transfer in progress; polled every 30 s for at
# most REPL_WAIT s, then STOP before the step. Read-only.
# What is waited for is the transfer: none may run while a VM stops or starts.
# "planning-error" is a try that ended before it had one: the target is not
# there. That is idle, and it is said: waiting for a target that is gone would
# keep Rocky from its start for ever (X3 of the review of wk5). Whether the
# replication is well is repl_done's question, and there it stays an error.
repl_idle() {
	local t0 out busy
	t0=$(now)
	while :; do
		out=$("${F3[@]}" 'doas -n zrepl status --mode dump' </dev/null 2>&1) || out="zrepl status failed"
		busy=$(sed -E '/^[[:space:]]*Problem:/d; s/planning-error//g' <<<"$out")
		if ! grep -Eqi 'replicating|planning|fan-out-filesystems|stepping|status failed' <<<"$busy"; then
			! grep -q 'planning-error' <<<"$out" ||
				say "NOTE the replication has NO TARGET (zrepl: planning-error): no transfer runs, so this step does not wait for one. The copies on the other host get old: a person looks at the target"
			return 0
		fi
		[ $(($(now) - t0)) -lt "$REPL_WAIT" ] || { say "STOP: replication busy for $REPL_WAIT s"; return 1; }
		sleep 30
	done
}

# --- section 5a: the pin ------------------------------------------------------------

# pin_state: clear or held. Rocky stopped means no mount can exist (unless
# an f3 marker says otherwise); anything that cannot be read is held.
pin_state() {
	local snap=$E/pin-snapshot.txt
	f3_snapshot >"$snap" 2>/dev/null || { echo held; return; }
	if "${F3[@]}" 'test -e /var/tmp/hfs-nfs7-PINNED' </dev/null 2>/dev/null; then echo held; return; fi
	if [ "$(vm_state_of "$snap" rocky)" = Stopped ]; then echo clear; return; fi
	if rocky_tool nfs7-rocky.sh pin-check --run "$RUN" "${AF[@]}" >>"$E/pin-check.log" 2>&1; then echo clear; else echo held; fi
}

mark_pinned() {
	say "PINNED: a mount from 172.31.254.1 is left; server, jail, switch, NIC, connection, table and holder stay"
	f3_tool nfs7-serve.sh pin --run "$RUN" --set "${AF[@]}" || true
	[ "$APPLY" = 1 ] || return 0
	# Its own file: the fill's README.md is never rewritten.
	printf 'PINNED %s: Rocky must not be stopped or rebooted until the pin is released (plan section 5a)\n' "$RUN" >"$E/PINNED.md"
}

# --- section 5.3: the hard-mount watchdog ------------------------------------------

# replies_of JSON: calls - jukebox_replies - dropped_replies, or - if the
# daemon gave no nfs-status reply. Raw calls are never progress.
replies_of() {
	python3 -c '
import json, sys
try:
    s = json.loads(sys.argv[1])
    print(int(s["calls"]) - int(s["jukebox_replies"]) - int(s["dropped_replies"]))
except Exception:
    print("-")' "$1"
}

# serve_look VOL: "ALIVE MODE REPLIES RSS_KB SWAP_KB" of the volume's
# current lifetime ("-" for a value that could not be read).
serve_look() {
	local out alive mode rss swap
	out=$(serve status --name "$1" 2>/dev/null) || { echo "unknown unknown - - -"; return; }
	printf '%s\n' "$out" >>"$E/$STEP/status.log"
	alive=$(awk '$1 == "ALIVE" {print $2}' <<<"$out")
	mode=$(awk '$1 == "LIFETIME" {print $4}' <<<"$out")
	rss=$(awk '$1 == "RSS" {print $2}' <<<"$out")
	swap=$(awk '$1 == "SWAP" {print $2}' <<<"$out")
	printf '%s %s %s %s %s\n' "${alive:-unknown}" "${mode:-unknown}" "$(replies_of "$(sed -n 's/^NFSSTATUS //p' <<<"$out")")" \
		"${rss:--}" "${swap:--}"
}
completed() { grep -cE '^(PROGRESS|ERROR) ' "$1" 2>/dev/null || true; }

# watch_tick VOL OUT: one look; sets PROGRESSED, ALIVE, MODE, REPLIES, RSS,
# SWAP.
watch_tick() {
	local n
	serve heartbeat --name "$1" "${AF[@]}" >/dev/null 2>&1 || true
	read -r ALIVE MODE REPLIES RSS SWAP <<<"$(serve_look "$1")"
	n=$(completed "$2")
	PROGRESSED=0
	[ "$n" -gt "$W_DONE" ] && PROGRESSED=1
	if [ "$REPLIES" != - ] && [ "$W_REPLIES" != - ] && [ "$REPLIES" -gt "$W_REPLIES" ]; then PROGRESSED=1; fi
	W_DONE=$n
	[ "$REPLIES" = - ] || W_REPLIES=$REPLIES
}

# phase_c VOL T: section 2's phase C limits on a live daemon: RSS <= 512 MiB
# and swap 0. A breach (or no value) runs fail once and marks the STOP.
phase_c() {
	local why=''
	[ "$ALIVE" = yes ] && [ "$W_PHASEC" = 0 ] || return 1
	[[ $RSS =~ ^[0-9]+$ ]] && [ "$RSS" -le 524288 ] || why="daemon RSS ${RSS} KiB > 512 MiB or unreadable"
	[[ $SWAP =~ ^[0-9]+$ ]] && [ "$SWAP" = 0 ] || why="${why:+$why; }f3 swap ${SWAP} KiB in use or unreadable"
	[ -n "$why" ] || return 1
	W_PHASEC=1
	wd_fail "$1" "$2" phase-c "phase C: $why; STOP"
}

# watch_act VOL T: the watchdog's decision for one tick (section 5.3).
watch_act() {
	local vol=$1 t=$2
	[ "$PROGRESSED" = 0 ] || [ "$W_FAILED_AT" = 0 ] || W_ANSWERED=1
	if phase_c "$vol" "$t"; then
		return 0
	elif [ "$ALIVE" = no ]; then
		[ "$W_NODAEMON" = 0 ] || return 0
		watchdog_line "$STEP $vol: no daemon while mounted: refuse-all at once"
		W_NODAEMON=1 WD_ACTED=nodaemon
		serve hung --name "$vol" "${AF[@]}" >>"$E/$STEP/watchdog-actions.log" 2>&1 || W_PINNED=1
	elif [ "$W_FAILED_AT" -gt 0 ]; then
		[ "$W_HUNG" = 0 ] && [ "$W_ANSWERED" = 0 ] || return 0
		[ $((t - W_FAILED_AT)) -ge "$GRACE" ] || return 0
		watchdog_line "$STEP $vol: no completed operation and no non-JUKEBOX reply $GRACE s after fail: hung"
		W_HUNG=1 WD_ACTED=hung
		serve hung --name "$vol" "${AF[@]}" >>"$E/$STEP/watchdog-actions.log" 2>&1 || W_PINNED=1
	elif [ "$MODE" != refuse-all ] && [ $((t - W_LAST)) -ge "$W_WD" ]; then
		wd_fail "$vol" "$t" fail "no progress for $((t - W_LAST)) s (completed operations or non-JUKEBOX replies)"
	elif [ "$MODE" != refuse-all ] && [ $((t - W_T0)) -ge "$W_CAP" ]; then
		wd_fail "$vol" "$t" cap "wall-clock cap $W_CAP s reached"
	fi
}

# wd_fail VOL T KIND WHY: nfs7-serve.sh fail, never stop. A refused fail
# (no live daemon of this run, or no fail_for_good) goes to the hung path.
wd_fail() {
	watchdog_line "$STEP $1: $4: fail"
	W_FAILED_AT=$2 WD_ACTED=$3
	serve fail --name "$1" "${AF[@]}" >>"$E/$STEP/watchdog-actions.log" 2>&1 && return 0
	watchdog_line "$STEP $1: fail refused: hung path (SIGQUIT, refuse-all)"
	W_HUNG=1
	serve hung --name "$1" "${AF[@]}" >>"$E/$STEP/watchdog-actions.log" 2>&1 || W_PINNED=1
}

# watch VOL OUT PID CAP WD [N ACTION]: watch the workload PID until it ends.
# A planned ACTION (fail or hold, the drills) is sent once N operations
# completed. Sets WD_ACTED (none, fail, cap, hung, nodaemon, phase-c),
# W_PHASEC and PLANNED_AT. A failed `fail` goes straight to the hung path; a
# failed `hung` (the daemon survived SIGQUIT) leaves the mount pinned and
# ends the watch. A planned fail arms the grace like the watchdog's own.
watch() {
	local vol=$1 out=$2 pid=$3 t limit
	W_CAP=$4 W_WD=$5 W_T0=$(now) W_DONE=0 W_REPLIES=- W_FAILED_AT=0 W_HUNG=0 W_NODAEMON=0 W_PINNED=0
	W_LAST=$W_T0 WD_ACTED=none PLANNED_AT=0 W_PHASEC=0 W_ANSWERED=0
	limit=$((W_CAP + W_WD + 4 * GRACE + 2 * POLL))
	while kill -0 "$pid" 2>/dev/null; do
		sleep "$POLL"
		t=$(now)
		watch_tick "$vol" "$out"
		[ "$PROGRESSED" = 0 ] || W_LAST=$t
		if [ -n "${6:-}" ] && [ "$PLANNED_AT" = 0 ] && [ "$W_DONE" -ge "$6" ]; then
			PLANNED_AT=$t W_T0=$t # a drill's cap counts from its planned action
			[ "$7" != fail ] || W_FAILED_AT=$t
			say "planned drill action: $7"
			serve "$7" --name "$vol" "${AF[@]}" >>"$E/$STEP/drill-actions.log" 2>&1 || { say "planned $7 refused"; WD_ACTED=refused; }
			continue
		fi
		watch_act "$vol" "$t"
		if [ "$W_PINNED" = 1 ] || [ $((t - W_T0)) -ge "$limit" ]; then
			watchdog_line "$STEP $vol: the workload does not end; PINNED (section 5a); its ssh is left to the operator"
			W_PINNED=1
			return 3
		fi
	done
	wait "$pid"
}

# workload NAME VOL CAP WD MNT OTHER [N ACTION] -- ARGS: one watched workload,
# its output in $E/STEP/NAME.out (PROGRESS, ERROR, RESULT lines).
workload() {
	local name=$1 vol=$2 cap=$3 wd=$4 mnt=$5 other=$6 n='' act='' out pid rc
	shift 6
	if [ "$1" != -- ]; then n=$1 act=$2; shift 2; fi
	shift
	out=$E/$STEP/$name.out
	mkdir -p "$(dirname "$out")"
	if [ "$APPLY" = 0 ]; then
		client workload --mnt "$mnt" ${other:+--other "$other"} -- "$@"
		return 0
	fi
	journal "intent $STEP-$name"
	{ lock_closed; client workload --mnt "$mnt" ${other:+--other "$other"} --apply -- "$@"; } >"$out" 2>&1 &
	pid=$!
	watch "$vol" "$out" "$pid" "$cap" "$wd" "$n" "$act"
	rc=$?
	if [ "$W_PHASEC" = 1 ]; then
		say "STOP $STEP: phase C limit broken during $name (see watchdog.log)"
		rc=1
	fi
	journal "result $STEP-$name rc=$rc acted=$WD_ACTED"
	client mountstats >"$E/$STEP/$name.mountstats" 2>&1 || true
	serve status --name "$vol" >"$E/$STEP/$name.nfs-status" 2>&1 || true
	return "$rc"
}
# result_of NAME: the workload's RESULT (JSON); a dry run's own last line is none (bc5).
result_of() { sed -n '/^RESULT DRY RUN /d; s/^RESULT //p' "$E/$STEP/$1.out" | tail -n 1; }
result_field() { python3 -c 'import json,sys; print(json.loads(sys.argv[1]).get(sys.argv[2]))' "$(result_of "$1")" "$2" 2>/dev/null; }

# --- W0: preflight (read-only) ---------------------------------------------------------

# KEEP_LS (B5, fill r4): appended to both preflight reads (POSIX sh, read
# only). "run dirs": every /var/tmp/hfs-nfs7-* but the keep directory, which
# section 9 keeps. "keep": one line per entry of the keep directory, D for a
# directory, F for a plain file in one, X for anything else (a symlink, a
# file at the top, a deeper directory), and J for each line of a run's
# journal (net.journal on f3, rocky.journal on Rocky). "run dir entries"
# (B6, window r5): each run directory as D (X if not a plain directory) and
# its entries as D, F or X, so W0 can accept a failed window's kept volumes.
# keep_ok judges it.
# shellcheck disable=SC2016 # the remote shell expands it, not this one.
KEEP_LS='echo "== run dirs"; ls -d /var/tmp/hfs-nfs7-* 2>/dev/null | grep -vx /var/tmp/hfs-nfs7-keep || true
echo "== keep"; k=/var/tmp/hfs-nfs7-keep
if [ -h "$k" ] || { [ -e "$k" ] && [ ! -d "$k" ]; }; then echo "X ."; elif [ -d "$k" ]; then
	for e in "$k"/* "$k"/.[!.]* "$k"/..?*; do
		[ -e "$e" ] || [ -h "$e" ] || continue
		n=${e#"$k"/}
		if [ -h "$e" ] || [ ! -d "$e" ]; then echo "X $n"; continue; fi
		echo "D $n"
		for g in "$e"/* "$e"/.[!.]* "$e"/..?*; do
			[ -e "$g" ] || [ -h "$g" ] || continue
			m=${g#"$k"/}
			if [ -h "$g" ] || [ ! -f "$g" ]; then echo "X $m"; continue; fi
			echo "F $m"
			case $m in */net.journal | */jail.journal | */rocky.journal) sed "s|^|J $m |" "$g" ;; esac
		done
	done
fi
echo "== run dir entries"; b=/var/tmp
for d in "$b"/hfs-nfs7-*; do
	[ "$d" != "$b"/hfs-nfs7-keep ] && { [ -e "$d" ] || [ -h "$d" ]; } || continue
	n=${d#"$b"/}
	if [ -h "$d" ] || [ ! -d "$d" ]; then echo "X $n"; continue; fi
	echo "D $n"
	for e in "$d"/* "$d"/.[!.]* "$d"/..?*; do
		[ -e "$e" ] || [ -h "$e" ] || continue
		m=${e#"$b"/}
		if [ -h "$e" ]; then echo "X $m"; elif [ -d "$e" ]; then echo "D $m"; elif [ -f "$e" ]; then echo "F $m"; else echo "X $m"; fi
	done
done'

# What the later steps run on each host (B6 review round 2, condition e):
# the external commands of nfs7-rocky.sh, nfs7-client.sh, nfs7-client.py,
# nfs7-serve.sh, nfs7-net.sh, nfs7-jail.sh and this driver's own remote calls. W0 reads
# each with command -v, the client's Python modules with an import, and
# /var/tmp's real path and free space (TOOLS_PY). The free-space minimums
# come from the plan's volumes (section 9: 64 MiB each; w6 and W8's 18):
# f3 holds them all, 19 x 64 MiB = 1216 MiB plus the staged binary and
# logs, rounded up to 2 GiB; Rocky holds only the run directory (client
# script, journals, mount points; the data are on f3's volumes): 4 volume
# sizes, 256 MiB.
ROCKY_TOOLS='awk cat chmod cut date df dnf findmnt grep id install ip lsinitrd mkdir mktemp mount needs-restarting nft nmcli nsenter ping python3 readlink realpath rm rpm sed setsid sha256sum sleep socat sort ss stat systemctl systemd-inhibit tail tee timeout tr udevadm umount uname unshare wc who'
F3_TOOLS='awk cat chmod cp cut daemon date df diff grep head ifconfig jail jexec jls kldload kldstat ln mkdir nc netstat od pfctl ping ps readlink realpath rm rmdir sed sha256 sleep sockstat sort swapinfo sysctl sysrc tail touch tr uniq uuidgen vm zfs zrepl'
PY_MODULES='argparse errno fcntl hashlib json mmap os sqlite3 sys time'
ROCKY_MIN_FREE=268435456
F3_MIN_FREE=2147483648
f3_preflight() {
	{
		cat <<'EOS'
c=/zroot/bhyve/rocky/rocky.conf
echo '== uname'; uname -a
echo '== vm list'; vm list
echo '== switch list'; vm switch list
echo '== vmm'; ls /dev/vmm 2>/dev/null || true
echo '== swap'; swapinfo -k
echo '== sysctl'; sysctl hw.physmem hw.pagesize vm.stats.vm.v_free_count vm.stats.vm.v_inactive_count kstat.zfs.misc.arcstats.size kstat.zfs.misc.arcstats.c_min net.inet.ip.forwarding
echo '== ifconfig'; ifconfig -a
echo '== routes'; netstat -rn -f inet
echo '== listen'; sockstat -4l
echo '== sockstat'; s=$(sockstat -4l -p 32049 2>&1) || s="x sockstat failed: $s"; printf '%s\n' "$s" | awk 'NR > 1 || /^x /'
echo '== pf'; pfctl -s info 2>&1; pfctl -s Anchors 2>&1; pfctl -s rules 2>&1
echo '== jail facts'; sysctl kern.features.vimage net.link.bridge.pfil_member net.link.bridge.pfil_bridge net.link.bridge.ipfw 2>&1
if [ -f /boot/kernel/if_epair.ko ] || kldstat -q -m if_epair; then echo 'if_epair: present'; else echo 'if_epair: absent'; fi
j=$(jls name 2>&1) || j="FAILED $j"; echo "jails:" $j
i=$(ifconfig -l 2>&1) || i="FAILED $i"; echo "interfaces:" $i
e=$(pfctl -s ethernet 2>/dev/null) || e=FAILED; echo "pf ether rules:" $e
echo "ifconfig_DEFAULT:" $(sysrc -n ifconfig_DEFAULT 2>/dev/null)
k=$(freebsd-version -k 2>&1) || k="FAILED $k"; echo "installed kernel:" $k; echo "running kernel:" $(uname -r)
echo '== rocky.conf'; sysrc -f "$c" -a
echo '== rocky.conf sha256'; sha256 -q "$c"
echo '== vm-bhyve.log'; tail -n 200 /zroot/bhyve/rocky/vm-bhyve.log
echo '== zrepl'; zrepl status --mode dump 2>&1
echo '== var-tmp dataset'; zfs list -H -o name /var/tmp 2>&1
echo '== daemons'; ps -ax -ww -o pid= -o args= | grep -E 'nfs-serve --config /var/tmp/hfs-nfs7-|hfs-zq3-' | grep -v grep || true
echo '== console'; grep -F 'bhyve console:' /zroot/bhyve/rocky/vm-bhyve.log | tail -n 1; ls -l /dev/nmdm-rocky.1B 2>&1; sockstat -4l -p 5900 2>&1 | awk '$6 == "127.0.0.1:5900" {print "vnc " $6}'
EOS
		printf "TOOLS='%s'\n" "$F3_TOOLS"
		cat <<'EOS'
echo '== tools'; for c in $TOOLS; do if command -v "$c" >/dev/null 2>&1; then echo "ok $c"; else echo "MISSING $c"; fi; done
echo '== var tmp'; realpath /var/tmp 2>&1; df -k /var/tmp 2>&1
EOS
		printf '%s\n' "$KEEP_LS"
	} | "${F3[@]}" 'doas -n /bin/sh -s'
}

# console_ok FILE: the "== console" section shows the fbuf VNC listener on
# f3's 127.0.0.1:5900, Rocky's only console with a login (R2: Rocky has no
# console=ttyS0 and no serial getty, so `vm console rocky`'s nmdm device
# gives none; it is recorded, not counted). Reached as
# `ssh -L 5900:127.0.0.1:5900 f3`, then a VNC client on localhost:5900.
# Read-only; only `ls` and `sockstat` were run. It is the rescue path of
# plan section 8 if Rocky loses its LAN address (B1).
console_ok() {
	local c
	c=$(snap_section "$1" console)
	if grep -q '^vnc 127\.0\.0\.1:5900$' <<<"$c"; then
		say "console: $(grep -E 'nmdm-rocky\.1B$|^vnc' <<<"$c" | tr '\n' ' ')"
		return 0
	fi
	say "console: no VNC listener on f3 127.0.0.1:5900 for Rocky (rescue path of section 8 missing; the nmdm console has no login)"
	return 1
}

# console_check: W1b's read-only console check through f3 before Rocky is
# stopped; the attempt and its output are recorded in $E/STEP-console.txt.
console_check() {
	local f=$E/$STEP-console.txt
	printf 'console check tried %s (read-only: vm-bhyve.log, ls /dev/nmdm-rocky.1B, sockstat :5900)\n' "$(stamp)" >"$f"
	f3_preflight 2>&1 | awk '/^== / {on = ($0 == "== console")} on' >>"$f"
	journal "console-check tried"
	local verdict rc=0
	verdict=$(console_ok "$f") || rc=1
	printf '%s\n' "$verdict" | tee -a "$f"
	return "$rc"
}

rocky_preflight() {
	{
		cat <<'EOS'
echo '== uname'; uname -r
echo '== grubby'; grubby --default-kernel
echo '== rpm'; rpm -q nfs-utils kernel-core || true
echo '== addr'; ip -br addr
echo '== route'; ip route
echo '== nmcli'; nmcli -t connection show
echo '== nft'; nft list ruleset
echo '== forward'; sysctl net.ipv4.ip_forward
echo '== k3s'; systemctl is-active k3s k3s-agent || true
echo '== podman'; if command -v podman >/dev/null; then podman network ls; podman network inspect --all 2>/dev/null | grep -i subnet || true; fi
echo '== nfs mounts'; findmnt -n -t nfs,nfs4 || true
echo '== free'; free -m
echo '== console'; cat /proc/cmdline; systemctl is-active serial-getty@ttyS0 getty@tty1 || true
echo '== lan'; ls -l /etc/systemd/network/ 2>&1; nmcli -t -f NAME,UUID,DEVICE connection show --active
echo '== links'; ip -o link show
echo '== units'; systemctl show -p Id -p ActiveState -p Result NetworkManager-wait-online.service wg-quick@wg0.service firewalld.service rpc-statd.service rpcbind.socket rpcbind.service nfs-server.service
echo '== nm config'; NetworkManager --print-config 2>&1
echo '== nft tables'; nft list tables
echo '== firewalld zone'; firewall-cmd --get-default-zone 2>&1
echo '== mount helper'; ls -l /usr/sbin/mount.nfs 2>&1; modinfo -F filename nfs 2>&1
echo '== hosts 172.31.254'; grep -c '172\.31\.254\.' /etc/hosts || true
echo '== port 111'; ss -Hlntu '( sport = :111 )'
EOS
		printf "TOOLS='%s'\nPYMODS='%s'\n" "$ROCKY_TOOLS" "${PY_MODULES// /, }"
		# W5c's table text, for the parse check below (nft -c loads nothing).
		sed -n '/^\(TABLE\|F3\|PORT\)=/p;/^nft_file() {/,/^}/p' "$LAB/nfs7-rocky.sh"
		cat <<'EOS'
echo '== tools'; for c in $TOOLS; do if command -v "$c" >/dev/null 2>&1; then echo "ok $c"; else echo "MISSING $c"; fi; done
echo '== python modules'; if python3 -c "import $PYMODS" 2>/dev/null; then echo ok; else echo FAILED; fi
echo '== nft table'; if nft_file enp0s5f1 | nft -c -f - 2>&1; then echo ok; else echo FAILED; fi
echo '== var tmp'; realpath /var/tmp 2>&1; df -B1 -T /var/tmp 2>&1
EOS
		printf '%s\n' "$KEEP_LS"
	} | "${ROCKY[@]}" 'bash -s'
}

# repl_done F3: the zrepl dump, read per job (W0 B3). The push job
# f3_to_f2_freebsd must exist, its replication status be done and no line
# in it name an error, a failure or a transfer in progress. Every other job
# must be free of errors, except one known, unrelated error that is named
# exactly: job local_zfs_snapshots, prune of zroot/ROOT/default failing
# because its snapshots have dependent clones (boot environments). Any other
# error, in that job too, fails. Prints each reason; the raw dump is kept.
# repl_done F3 no-target (205): the same, but a person has stated that the other
# host is out (fence-window.sh, facts --no-target). Then the push job may be
# missing, or its latest try may have ended before there was a transfer, if the
# reason it names is that the target does not answer; the pruning on the target
# may fail for the same reason. Nothing else of that job may: not its snapshots,
# not the pruning here, not a planning error of another kind.
REPL_PY='
import re, sys
PUSH, LOCAL, DS = "f3_to_f2_freebsd", "local_zfs_snapshots", "zroot/ROOT/default"
BAD = re.compile(r"err|fail", re.I)
OK = [re.compile(p) for p in (
    r"^\s+" + re.escape(DS) + r"\s+ERROR:destroys failed: \(@\S+: zfs exited with error: exit status 1$",
    r"^\s+\), \(@\S+: zfs exited with error: exit status 1$",
    r"^\s+stderr:$",
    r"^\s+cannot destroy \x27" + re.escape(DS) + r"@[^\x27]+\x27: snapshot has dependent clones$")]
jobs, cur, bad = {}, None, []
for line in sys.stdin.read().splitlines():
    m = re.match(r"^Job: (\S+)\s*$", line)
    if m:
        cur = m.group(1)
        if cur in jobs:
            bad.append("job %s listed twice" % cur)
        jobs[cur] = []
    elif cur is not None:
        jobs[cur].append(line)
    elif BAD.search(line):
        bad.append("outside any job: " + line.strip())
def known_block(lines):
    """Lines of the known prune error removed; None if it is not exactly that."""
    out, i, seen = [], 0, 0
    while i < len(lines):
        if not re.match(r"^\s+" + re.escape(DS) + r"\s+ERROR:", lines[i]):
            out.append(lines[i]); i += 1; continue
        block = [lines[i]]; i += 1
        while i < len(lines) and re.match(r"^ {6,}\S", lines[i]):
            block.append(lines[i]); i += 1
        errs = [l for l in block if BAD.search(l) or "cannot" in l]
        if any(not any(p.match(l) for p in OK) for l in errs):
            return None
        if sum("exit status 1" in l for l in errs) != sum("dependent clones" in l for l in errs):
            return None
        seen += 1
    if seen:
        status = [k for k, l in enumerate(out) if re.match(r"^\s+Status: ExecErr$", l)]
        if len(status) != 1:
            return None
        del out[status[0]]
    return out
AWAY = re.compile(r"no route to host|host is down|connection refused|network is unreachable|no such host|i/o timeout|operation timed out|connection timed out|context deadline exceeded", re.I)
NEVER = re.compile(r"^\s+\S+\s+ERROR: replication cursor bookmark does not exist \(one successful replication is required before pruning works\)\s*$")
BUSY = re.compile(r"replicating|planning|fan-out-filesystems|stepping", re.I)
def no_target(lines):
    """What speaks against "the target does not answer, and all else is well"."""
    parts, cur, out = {}, None, []
    for l in lines:
        m = re.match(r"^(Replication|Pruning Sender|Pruning Receiver|Snapshotting):\s*$", l)
        if m:
            cur = m.group(1)
            if cur in parts:
                out.append("%s: listed twice" % cur)
            parts[cur] = []
        elif cur:
            parts[cur].append(l)
        elif BAD.search(l):
            out.append(l.strip())
    for name in ("Replication", "Pruning Sender", "Pruning Receiver", "Snapshotting"):
        if name not in parts:
            out.append("%s: missing" % name)
    def reason(what, word):
        """The lines of WHAT without the error that begins with WORD and goes to its end."""
        ls = parts.get(what, [])
        at = [k for k, l in enumerate(ls) if re.match(r"^\s+" + word + ":", l)]
        if len(at) != 1:
            out.append("%s: %d lines \"%s:\", not one" % (what, len(at), word))
            return ls
        if not AWAY.search(" ".join(ls[at[0]:])):
            out.append("%s: not because the target does not answer: %s" % (what, ls[at[0]].strip()))
        return ls[:at[0]]
    rep = reason("Replication", "Problem")
    st = [l.split(":", 1)[1].strip() for l in rep if re.match(r"^\s+Status:", l)]
    if st != ["planning-error"]:
        out.append("Replication: status %s, not planning-error" % (", ".join(st) or "missing"))
    known = re.compile(r"^\s+(Status: planning-error|Connectivity: .*|Attempt #\d+\. Previous attempts failed with the following statuses:|#\d+: (planning|filesystem)-error \(failed at [^()]*\) \(ran [^()]*\))\s*$")
    out += ["Replication: " + l.strip() for l in rep if not known.match(l) and re.search(r"err|fail|replicating|planning", l, re.I)]
    far = parts.get("Pruning Receiver", [])
    if any(re.match(r"^\s+Status: PlanErr\s*$", l) for l in far):
        far = [l for l in reason("Pruning Receiver", "Error") if not re.match(r"^\s+Status: PlanErr\s*$", l)]
    # A dataset made since the target went was never sent, and zrepl does not prune it before.
    here = parts.get("Pruning Sender", [])
    rest = [l for l in here if not NEVER.match(l)]
    if len(rest) != len(here):
        rest = [l for l in rest if not re.match(r"^\s+Status: ExecErr\s*$", l)]
    for name, ls in (("Pruning Receiver", far), ("Pruning Sender", rest), ("Snapshotting", parts.get("Snapshotting", []))):
        out += ["%s: %s" % (name, l.strip()) for l in ls if BAD.search(l)]
    return out
def push_bad(lines):
    st = [l.split(":", 1)[1].strip() for l in lines if re.match(r"^\s+Status:", l)]
    out = []
    if not st or st[0].lower() != "done":
        out.append("replication status %s, not done" % (st[0] if st else "missing"))
    return out + [l.strip() for l in lines if re.search(r"err|fail|replicating|planning", l, re.I)]
push = jobs.get(PUSH)
stated = sys.argv[1:] == ["no-target"]
if push is None and stated and jobs:
    print("repl: NOTE job %s is not there; a person stated that it has no target" % PUSH)
    # Under another name it may have a target again, and then the statement is wrong.
    for job, lines in jobs.items():
        bad += ["%s: %s, and no job %s is there" % (job, l.strip(), PUSH) for l in lines if re.match(r"^\s*Type: (push|pull)\s*$", l) or BUSY.search(l)]
elif push is None:
    bad.append("job %s missing" % PUSH)
elif stated and push_bad(push):
    why = no_target(push)
    bad += ["%s: %s" % (PUSH, l) for l in why]
    if not why:
        print("repl: NOTE job %s has no target, as a person stated: nothing is copied, no transfer runs" % PUSH)
else:
    bad += ["%s: %s" % (PUSH, l) for l in push_bad(push)]
for job, lines in jobs.items():
    if job == PUSH:
        continue
    rest = known_block(lines) if job == LOCAL else lines
    if rest is None:
        bad.append("%s: an error that is not the known %s dependent-clones prune error" % (job, DS))
        continue
    bad += ["%s: %s" % (job, l.strip()) for l in rest if BAD.search(l)]
for b in bad:
    print("repl: " + b)
sys.exit(1 if bad else 0)'
repl_done() { snap_section "$1" zrepl | python3 -c "$REPL_PY" "${@:2}"; }

# KEEP_PY HOST RUN REPO (B5): the keep section on stdin. Each entry must be
# a FINISHED earlier run: a run name other than RUN; only the files that
# host's tools keep; a committed evidence folder under docs/lab/results/
# whose plan.json names the run (state.json holds no run name) beside a
# committed state.json with no pinned step; and a finished journal. A
# journal is finished when every "intent X" has a later "result X rc=0", no
# result has another rc, and each change is undone after its last apply:
# f3 (nfs7-net.sh) switch-apply by rollback-switch, nic-apply by
# rollback-conf, pf-load by pf-flush; Rocky (nfs7-rocky.sh) prep-net-conn by
# rollback-conn, prep-net-nft by rollback-nft. W1's packages, rpcbind-off,
# LAN pin and NetworkManager drop-in (nm-conf, B6) are kept by section 9.
# jail.journal (nfs7-jail.sh, fill r8) must end with its finished rollback.
# Run directories (lines "R path" and "E type path", B6): on f3 only, each
# /var/tmp/hfs-nfs7-<run> of an earlier run with such an evidence folder,
# holding only bin/, bin.sha256, serve.journal, watchdog.log and the volumes
# that run's committed journal names ("intent vol NAME"): a failed window's
# kept volumes (section 7). W0 also finds no run daemon and nothing on 32049.
# Anything else fails (prints why).
KEEP_PY='
import json, os, re, subprocess, sys
host, run, repo = sys.argv[1:4]
FILES = {"f3": {"net.journal", "jail.journal", "self-test-end.log", "rocky.conf.before", "rocky.conf.before.sha256"},
         "rocky": {"rocky.journal", "dnf-assumeno.txt", "10-hfs-lan.link", "hfsnfs7.nft", "90-hfs-nfs7-private.conf"}}
JOURNAL = {"f3": "net.journal", "rocky": "rocky.journal"}[host]
UNDO = {"f3": {"switch-apply": "rollback-switch", "nic-apply": "rollback-conf", "pf-load": "pf-flush"},
        "rocky": {"prep-net-conn": "rollback-conn", "prep-net-nft": "rollback-nft"}}[host]
RUN_RE = re.compile(r"nfs7-[0-9]{8}-r[0-9]{1,3}$")
LINE = re.compile(r"\S+ (intent|result) ([a-z0-9-]+)((?: \S+)*)$")
dirs, files, jl, bad, rundirs, entries = [], {}, {}, [], [], {}
for l in sys.stdin.read().splitlines():
    kind, _, rest = l.partition(" ")
    if kind == "R":
        rundirs.append(rest)
    elif kind == "E":
        t, _, rel = rest.partition(" ")
        d, _, n = rel.partition("/")
        entries.setdefault(d, set()).add((t, n))
    elif kind == "D":
        dirs.append(rest)
    elif kind == "F":
        d, _, f = rest.partition("/")
        files.setdefault(d, []).append(f)
    elif kind == "J":
        path, _, text = rest.partition(" ")
        jl.setdefault(path, []).append(text)
    else:
        bad.append("not a run directory: %s" % l)
def tracked(pattern):
    out = subprocess.run(["git", "-C", repo, "ls-files", "--", pattern], capture_output=True, text=True)
    return set(out.stdout.split()) if out.returncode == 0 else None
def evidence(name, folder=None):
    plans, states = tracked("docs/lab/results/*/plan.json"), tracked("docs/lab/results/*/state.json")
    if plans is None or states is None:
        return "git ls-files failed"
    named = []
    for p in sorted(plans):
        d = os.path.dirname(p)
        if not re.fullmatch(r"docs/lab/results/[^/]+", d):
            continue
        try:
            if json.load(open(os.path.join(repo, p))).get("run") == name:
                named.append(d)
        except (OSError, ValueError, AttributeError):
            return "unreadable evidence in " + d
    if len(named) > 1:
        return "%d committed folders name it (one run, one folder; B7): %s" % (len(named), " ".join(named))
    for d in named:
        if d + "/state.json" not in states:
            continue
        try:
            state = json.load(open(os.path.join(repo, d, "state.json")))
        except (OSError, ValueError, AttributeError):
            return "unreadable evidence in " + d
        pinned = [k for k, v in state.items() if v.get("outcome") == "pinned"]
        if folder is not None:
            folder.append(d)
        return "%s has pinned steps %s" % (d, pinned) if pinned else None
    return "no committed docs/lab/results/*/ folder with plan.json naming it and state.json"
def unfinished(lines):
    opened, done = {}, []
    for i, t in enumerate(lines):
        m = LINE.match(t)
        if not m:
            return "unreadable journal line %r" % t
        what, name, rest = m.group(1), m.group(2), m.group(3).split()
        if what == "intent":
            opened[name] = i
            continue
        if not rest or rest[0] != "rc=0":
            return "result %s %s" % (name, rest[0] if rest else "without rc")
        opened.pop(name, None)
        done.append((i, name))
    if opened:
        return "intent %s without a result" % ", ".join(sorted(opened))
    for change, undo in sorted(UNDO.items()):
        last = max([i for i, n in done if n == change], default=None)
        if last is not None and not any(i > last and n == undo for i, n in done):
            return "%s not undone (no %s after it)" % (change, undo)
    return None
def jail_left(lines):
    """nfs7-jail.sh: its rollback ends with "result jail-rollback rc=0" only
    once jail, tester and epairs are gone, whatever failed before; nothing
    may come after it."""
    for t in lines:
        if not LINE.match(t):
            return "unreadable journal line %r" % t
    if not lines or not re.search(r" result jail-rollback rc=0$", lines[-1]):
        return "no jail-rollback at its end"
    return None
for d in dirs:
    if not RUN_RE.match(d):
        bad.append("%s: not a run name" % d)
        continue
    if d == run:
        bad.append("%s: the current run already has a keep directory" % d)
        continue
    why = evidence(d)
    if why:
        bad.append("%s: %s" % (d, why))
    extra = sorted(set(files.get(d, [])) - FILES[host])
    if extra:
        bad.append("%s: files the tools do not keep: %s" % (d, " ".join(extra)))
    if JOURNAL not in files.get(d, []):
        bad.append("%s: no %s" % (d, JOURNAL))
    else:
        why = jail_left(jl.get(d + "/jail.journal", [])) if "jail.journal" in files.get(d, []) else None
        if why:
            bad.append("%s: jail.journal unfinished: %s" % (d, why))
        why = unfinished(jl.get(d + "/" + JOURNAL, [])) if jl.get(d + "/" + JOURNAL) else "empty " + JOURNAL
        if why:
            bad.append("%s: %s unfinished: %s" % (d, JOURNAL, why))
def volumes(d):
    j = d + "/journal"
    if j not in (tracked(j) or set()):
        return None
    return {m.group(1) for m in re.finditer(r" intent vol ([a-z0-9-]+)$", open(os.path.join(repo, j)).read(), re.M)}
for p in rundirs:
    if p == "/var/tmp/hfs-nfs7-keep":
        continue
    n = p[len("/var/tmp/"):] if p.startswith("/var/tmp/hfs-nfs7-") else p
    name = n[len("hfs-nfs7-"):]
    if host != "f3":
        bad.append("%s: a run directory on Rocky; only f3 keeps a failed window run directory" % p)
    elif n == p or not RUN_RE.match(name):
        bad.append("%s: not a run directory name" % p)
    elif name == run:
        bad.append("%s: the current run already has a run directory" % p)
    elif ("D", "") not in entries.get(n, set()):
        bad.append("%s: not a plain directory" % p)
    else:
        found = []
        why = evidence(name, found)
        vols = volumes(found[0]) if found and not why else None
        if why or vols is None:
            bad.append("%s: %s" % (p, why or "no committed journal in " + found[0]))
            continue
        # selftest: the volume of a failed self-test in W1a (nfs7-jail.sh).
        keep = {("D", ""), ("D", "bin"), ("D", "selftest"), ("F", "bin.sha256"), ("F", "serve.journal"),
                ("F", "watchdog.log")} | {("D", v) for v in vols}
        extra = sorted("%s %s" % e for e in entries[n] - keep)
        if extra:
            bad.append("%s: entries a failed window does not keep: %s" % (p, ", ".join(extra)))
bad += ["%s: entries of a directory the run dirs read did not list" % d for d in entries
        if "/var/tmp/" + d not in rundirs]
bad += ["%s: a file outside a run directory" % d for d in files if d not in dirs]
bad += ["%s: a journal outside a run directory" % p for p in jl if p.split("/")[0] not in dirs]
for b in bad:
    print(b)
sys.exit(1 if bad else 0)'

# keep_ok FILE HOST: the read has the B5 and B6 sections; keep holds only
# finished earlier runs, and every other hfs-nfs7-* directory is a failed
# window's run directory that KEEP_PY accepts.
keep_ok() {
	local s why
	for s in 'run dirs' keep 'run dir entries'; do
		grep -qx "== $s" "$1" || { say "W0: the $2 read has no '$s' section (fail closed)"; return 1; }
	done
	why=$({
		snap_section "$1" keep
		snap_section "$1" 'run dirs' | sed '/^$/d; s/^/R /'
		snap_section "$1" 'run dir entries' | sed 's/^/E /'
	} | python3 -c "$KEEP_PY" "$2" "$RUN" "$REPO" 2>&1) && return 0
	while IFS= read -r s; do say "W0: $2 keep: $s"; done <<<"$why"
	return 1
}

# ASSUME_PY FILE MAC LAN_IF (B6, window r5): what W5b-W9 assume of Rocky's
# network and services, checked read-only in W0 (NFS7-r5-fixes, "What W6-W9
# assume"). Prints each failure; exit 1 if any, or if a section is missing.
ASSUME_PY='
import re, sys
path, mac, lan = sys.argv[1:4]
secs, cur = {}, None
for l in open(path).read().splitlines():
    if l.startswith("== "):
        cur = l[3:]
        secs[cur] = []
    elif cur is not None:
        secs[cur].append(l)
need = ("links", "units", "nm config", "nft tables", "firewalld zone", "mount helper", "hosts 172.31.254",
        "port 111", "route", "forward", "rpm", "nmcli")
missing = [s for s in need if s not in secs]
if missing:
    print("no section(s) %s in the read (fail closed)" % ", ".join(missing))
    sys.exit(1)
bad, links = [], {}
for l in secs["links"]:
    m = re.match(r"\d+: ([^:@ ]+)(?:@\S+)?: .* mtu (\d+) ", l)
    a = re.search(r"link/ether ([0-9A-Fa-f:]{17})", l)
    if m:
        links[m.group(1)] = (int(m.group(2)), a.group(1).lower() if a else "")
card = sorted(n for n, (_, a) in links.items() if a == mac)
if card:
    bad.append("the private card (MAC %s) is present as %s: an earlier run left its W3; "
               "run nfs7-window.sh undo-w3 --from that run first (NFS7-r5-fixes, B6)" % (mac, " ".join(card)))
if links.get(lan, (0, ""))[0] != 1500:
    bad.append("%s has no MTU 1500 (links); the private card and the f3 bridge are planned at 1500" % lan)
on_card = [l.split(":")[0] for l in secs["nmcli"] if l.split(":")[3:4] and l.split(":")[3] in card]
if on_card:
    bad.append("NetworkManager connection(s) on the private card: %s" % ", ".join(on_card))
units = {}
for block in "\n".join(secs["units"]).split("\n\n"):
    kv = dict(l.split("=", 1) for l in block.splitlines() if "=" in l)
    if "Id" in kv:
        units[kv["Id"]] = kv
def unit(n, k):
    return units.get(n, {}).get(k, "?")
w = "NetworkManager-wait-online.service"
if (unit(w, "ActiveState"), unit(w, "Result")) != ("active", "success"):
    bad.append("%s is %s (result %s) this boot: network-online and wg0 wait on it" % (w, unit(w, "ActiveState"), unit(w, "Result")))
for n in ("wg-quick@wg0.service", "firewalld.service"):
    if unit(n, "ActiveState") != "active":
        bad.append("%s is %s, not active" % (n, unit(n, "ActiveState")))
for n in ("rpc-statd.service", "rpcbind.socket", "rpcbind.service", "nfs-server.service"):
    if unit(n, "ActiveState") != "inactive":
        bad.append("%s is %s: the mounts use nolock and fixed ports, no RPC service (R1)" % (n, unit(n, "ActiveState")))
main, sec = [], None
for l in secs["nm config"]:
    if l.startswith("["):
        sec = l.strip()
    elif sec == "[main]" and re.match(r"no-auto-default\+?=", l):
        main += [v.strip() for v in re.split(r"[,;]", l.split("=", 1)[1])]
    if re.match(r"ethernet\.mtu\s*=", l):
        bad.append("NetworkManager sets a default MTU: %s" % l)
if "*" in main:
    bad.append("NetworkManager has a global no-auto-default=*: only the private card may be left out")
if [l for l in secs["nft tables"] if l.strip()] != ["table inet firewalld"]:
    bad.append("nft tables %s: W5c expects firewalld alone beside its own table" % [l for l in secs["nft tables"] if l.strip()])
if secs["firewalld zone"] != ["public"]:
    bad.append("firewalld default zone %s, not public (the private card joins it)" % secs["firewalld zone"])
helper = secs["mount helper"]
if any(l.startswith("nfs-utils-") for l in secs["rpm"]) and not any(
        re.match(r"-..[xs]\S* .* /usr/sbin/mount\.nfs$", l) for l in helper):
    bad.append("nfs-utils is installed but /usr/sbin/mount.nfs is not an executable file")
if not any(re.match(r"/lib/modules/\S+/nfs\.ko(\.xz)?$", l) for l in helper):
    bad.append("no nfs kernel module for the running kernel (modinfo nfs)")
if secs["hosts 172.31.254"] != ["0"]:
    bad.append("/etc/hosts names 172.31.254.0/24 (%s): the plan uses addresses only" % secs["hosts 172.31.254"])
if [l for l in secs["port 111"] if l.strip()]:
    bad.append("something listens on port 111 (R1)")
if not any(re.match(r"default via \S+ dev %s( |$)" % re.escape(lan), l) for l in secs["route"]):
    bad.append("the default route is not on %s" % lan)
if "net.ipv4.ip_forward = 0" not in secs["forward"]:
    bad.append("net.ipv4.ip_forward is not 0")
for b in bad:
    print(b)
sys.exit(1 if bad else 0)'

# rocky_assumed FILE: ASSUME_PY on W0's Rocky read; prints each failure.
rocky_assumed() {
	local why s
	why=$(python3 -c "$ASSUME_PY" "$1" 58:9c:fc:0a:55:02 enp0s5 2>&1) && return 0
	while IFS= read -r s; do say "W0: Rocky: $s"; done <<<"$why"
	return 1
}
# TOOLS_PY FILE HOST TOOLS MODULES MIN_BYTES: W0's tools, python modules
# and var tmp sections (B6 review round 2, condition e); fail closed.
TOOLS_PY='
import sys
path, host, tools, mods, need = sys.argv[1:6]
need = int(need)
secs, cur = {}, None
for l in open(path).read().splitlines():
    if l.startswith("== "):
        cur = l[3:]
        secs[cur] = []
    elif cur is not None:
        secs[cur].append(l)
want = ["tools", "var tmp"] + (["python modules", "nft table"] if mods else [])
missing = [s for s in want if s not in secs]
if missing:
    print("no section(s) %s in the read (fail closed)" % ", ".join(missing))
    sys.exit(1)
why = {"socat": "W5c drop-counter probe (prep-net)", "ping": "W5c reach check (prep-net)",
       "python3": "W6-W8 workloads (nfs7-client.py)", "unshare": "the namespace holder (nfs7-client.sh ns-up)",
       "nsenter": "every client call in the namespace", "setsid": "the namespace holder",
       "systemd-inhibit": "the namespace holder", "timeout": "bounded client and probe calls",
       "jail": "the server\x27s jail (nfs7-jail.sh)", "jexec": "homelabfs in the jail", "jls": "the jail checks",
       "kldload": "if_epair (nfs7-jail.sh)", "netstat": "the port check in the jail", "nc": "W1a\x27s self-test",
       "od": "W1a\x27s self-test", "daemon": "nfs7-serve.sh lifetimes and the dead-man", "uuidgen": "nfs7-serve.sh volume-init",
       "sha256": "binary and rocky.conf checks", "vm": "nfs7-net.sh (W3)"}
seen = {}
for l in secs["tools"]:
    f = l.split()
    if len(f) == 2 and f[0] in ("ok", "MISSING"):
        seen[f[1]] = f[0]
bad = []
for t in tools.split():
    if seen.get(t) != "ok":
        bad.append("%s %s (command -v): %s needs it" % (t, "is missing" if seen.get(t) == "MISSING" else "was not read", why.get(t, "a later step")))
if mods and secs["python modules"] != ["ok"]:
    bad.append("python3 cannot import %s (nfs7-client.py, W6-W8)" % mods)
if mods and secs["nft table"] != ["ok"]:
    bad.append("nft does not accept W5c\x27s table: %s" % " ".join(secs["nft table"]))
vt = [l for l in secs["var tmp"] if l.strip()]
if not vt or vt[0] != "/var/tmp":
    bad.append("/var/tmp resolves to %s, not /var/tmp (the run directories must lie under it)" % (vt[0] if vt else "nothing"))
head = [i for i, l in enumerate(vt) if l.startswith("Filesystem")]
avail = None
if head and head[0] + 1 < len(vt):
    cols, row = vt[head[0]].split(), vt[head[0] + 1].split()
    unit = {"1B-blocks": 1, "1024-blocks": 1024}.get(next((c for c in cols if c.endswith("-blocks")), ""))
    col = next((i for i, c in enumerate(cols) if c in ("Available", "Avail")), None)
    if unit and col is not None and col < len(row) and row[col].isdigit():
        avail = int(row[col]) * unit
if avail is None:
    bad.append("no free space read for /var/tmp (df; fail closed)")
elif avail < need:
    bad.append("/var/tmp has %d MiB free, below the %d MiB the plan needs" % (avail >> 20, need >> 20))
for b in bad:
    print(b)
sys.exit(1 if bad else 0)'

# host_tools FILE f3|Rocky: TOOLS_PY on that host's W0 read; prints each failure.
host_tools() {
	local why s
	if [ "$2" = f3 ]; then
		why=$(python3 -c "$TOOLS_PY" "$1" f3 "$F3_TOOLS" '' "$F3_MIN_FREE" 2>&1) && return 0
	else
		why=$(python3 -c "$TOOLS_PY" "$1" Rocky "$ROCKY_TOOLS" "${PY_MODULES// /, }" "$ROCKY_MIN_FREE" 2>&1) && return 0
	fi
	while IFS= read -r s; do say "W0: $2: $s"; done <<<"$why"
	return 1
}
# jail_facts FILE: what the server's jail rests on (fill r8, B3), from W0's
# f3 read; prints each fact that does not hold. A line that is missing, or a
# read that failed, fails too. pf's rules are recorded, not judged: the jail
# is there because they drop everything for f3 on the bridge.
jail_facts() {
	local s bad=0 k v
	s=$(snap_section "$1" 'jail facts')
	while read -r k v; do
		grep -qx "$k: $v" <<<"$s" || { say "W0: f3: $k is not $v ($(grep "^$k:" <<<"$s" || echo 'not read')): the server's jail needs it"; bad=1; }
	done <<<'kern.features.vimage 1
net.link.bridge.pfil_member 0
net.link.bridge.pfil_bridge 0
net.link.bridge.ipfw 0
if_epair present'
	for k in jails interfaces 'pf ether rules' ifconfig_DEFAULT 'installed kernel' 'running kernel'; do
		grep -q "^$k:" <<<"$s" || { say "W0: f3: '$k' was not read (fail closed)"; bad=1; }
	done
	! grep -q '^[a-zA-Z_ ]*: FAILED' <<<"$s" || { say "W0: f3: a read failed: $(grep ': FAILED' <<<"$s")"; bad=1; }
	v=$(grep -E '^(jails|interfaces):' <<<"$s" | tr ' ' '\n' | grep -E '^(hfsnfs7|epair[0-9])' | tr '\n' ' ')
	[ -z "$v" ] || { say "W0: f3: jails or interfaces of an earlier run, or an epair of someone else: $v"; bad=1; }
	v=$(sed -n 's/^pf ether rules: *//p' <<<"$s")
	[ -z "$v" ] || { say "W0: f3: pf has Ethernet rules, which see bridged frames: $v"; bad=1; }
	v=$(sed -n 's/^ifconfig_DEFAULT: *//p' <<<"$s")
	[ -z "$v" ] || { say "W0: f3: rc.conf's ifconfig_DEFAULT ($v) would configure a new epair through devd"; bad=1; }
	# A kernel installed since the last boot: kldload would take its if_epair.ko.
	k=$(sed -n 's/^installed kernel: *//p' <<<"$s") v=$(sed -n 's/^running kernel: *//p' <<<"$s")
	[ -n "$k" ] && [ "$k" = "$v" ] || { say "W0: f3: the installed kernel (${k:-none}) is not the running kernel (${v:-none}): f3 waits for a reboot, no module is loaded before it"; bad=1; }
	grep -q '^Status: ' <<<"$(snap_section "$1" pf)" || { say "W0: f3: pf's state and rules were not read"; bad=1; }
	return "$bad"
}
kernel_default() {
	local k
	k=$(snap_section "$1" uname)
	[ -n "$k" ] && grep -q 'el9' <<<"$k" && grep -qF "$k" <<<"$(snap_section "$1" grubby)"
}

# w0_checks F3 ROCKY IORMESH_RC: every W0 expectation; prints each failure.
w0_checks() {
	local f=$1 r=$2 bad=0 vm m0
	[ "$(vm_state_of "$f" rocky)" != Stopped ] || { say "W0: Rocky found stopped: the window stops after W0"; bad=1; }
	for vm in freebsd hfs-test0 hfs-test1 hfs-test2; do
		[ "$(vm_state_of "$f" "$vm")" = Stopped ] || { say "W0: $vm is not stopped"; bad=1; }
	done
	for vm in $(foreign_running "$f"); do say "W0: foreign VM $vm runs (iormesh or other; never touched): STOP"; bad=1; done
	console_ok "$f" >/dev/null || { say "W0: $(console_ok "$f")"; bad=1; }
	[ "$(swap_used "$f")" = 0 ] || { say "W0: swap in use"; bad=1; }
	[ "$(sysctl_of "$f" net.inet.ip.forwarding)" = 0 ] || { say "W0: f3 forwarding is not 0"; bad=1; }
	m0=$(mem_available "$f") || m0=0
	[ $((m0 + 12 * GIB)) -ge $((13 * GIB)) ] || { say "W0: M0 $m0 + 12 GiB < 13 GiB: Rocky's restart could not be admitted"; bad=1; }
	for s in 'switch list' ifconfig routes; do
		! grep -q '172\.31\.254\.' <<<"$(snap_section "$f" "$s")" || { say "W0: 172.31.254.0/24 already in f3 $s"; bad=1; }
	done
	for s in addr route podman; do
		! grep -q '172\.31\.254\.' <<<"$(snap_section "$r" "$s")" || { say "W0: 172.31.254.0/24 already in Rocky $s"; bad=1; }
	done
	[ -z "$(snap_section "$f" sockstat)" ] || { say "W0: something listens on 32049"; bad=1; }
	[ -z "$(snap_section "$r" 'nfs mounts')" ] || { say "W0: Rocky has an NFS mount"; bad=1; }
	! grep -q '^network1_' <<<"$(snap_section "$f" rocky.conf)" || { say "W0: rocky.conf has network1 keys (an earlier run's W3: undo-w3 first, B6)"; bad=1; }
	jail_facts "$f" || bad=1
	keep_ok "$f" f3 || bad=1
	keep_ok "$r" rocky || bad=1
	rocky_assumed "$r" || bad=1
	host_tools "$f" f3 || bad=1
	host_tools "$r" Rocky || bad=1
	repl_done "$f" || { say "W0: replication is not DONE (see the zrepl section)"; bad=1; }
	kernel_default "$r" || { say "W0: Rocky does not run its default el9 kernel"; bad=1; }
	[ "$3" = 0 ] || { say "W0: rocky-iormesh-check is not clean (rc $3)"; bad=1; }
	return "$bad"
}

preflight() {
	local d=$E/W0-preflight rc=0 io=0
	# Round 2's sweep: W0's record is the window's start. A W0 after an
	# applied step would write the changed rocky.conf's SHA-256 as W0's
	# conf_sha (the rollback proves rocky.conf against it) and a new M0.
	! grep -Eq ' intent (W[1-9]|rocky-|vol |guest)' "$E/journal" 2>/dev/null ||
		die "W0 ran before: $E/journal has applied steps, and W0's record ($d: conf_sha, M0) stays as it is"
	mkdir -p "$d"
	f3_preflight >"$d/f3.txt" 2>&1 || { say "STOP W0: the f3 read failed"; return 1; }
	rocky_preflight >"$d/rocky.txt" 2>&1 || { say "STOP W0: the Rocky read failed"; return 1; }
	"${ROCKY[@]}" 'bash -s' <"$LAB/rocky-iormesh-check.sh" >"$d/rocky-iormesh.txt" 2>&1 || io=$?
	{
		sha256sum "$E/homelabfs.bin" "$E/nfsfront.test.bin"
		for t in "${TOOLS[@]}"; do sha256sum "$LAB/$t"; done
	} | tee "$d/workstation.txt" >"$E/artifacts.txt"
	f3_tool nfs7-net.sh dry-run --run "$RUN" --expect-slot "$(plan_get expect_slot)" >"$d/f3-net.txt" 2>&1 || {
		say "W0: the PCI slot check of nfs7-net.sh failed (see f3-net.txt)"
		rc=1
	}
	w0_checks "$d/f3.txt" "$d/rocky.txt" "$io" || rc=1
	printf '{"conf_sha":"%s","kernel":"%s"}\n' "$(snap_section "$d/f3.txt" 'rocky.conf sha256')" \
		"$(snap_section "$d/rocky.txt" uname)" >"$d/facts.json"
	return "$rc"
}
fact() { python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))[sys.argv[2]])' "$E/W0-preflight/facts.json" "$1"; }

# --- W1-W5c: preparation -------------------------------------------------------------------

# w1: stock nfs-utils, then (B1) Rocky's LAN name pin: the .link file that
# keeps enp0s5 on MAC 58:9c:fc:4c:38:84 and the LAN connection bound by MAC.
# Both are runtime-safe: nothing is renamed or reactivated until the next
# boot, which W1b makes on purpose.
# B6 (window r5): then the NetworkManager drop-in that keeps NM from making a
# DHCP default profile on the private card (read at W1b's boot), and the
# removal of such a profile if the card is already there.
w1() {
	rocky_tool nfs7-rocky.sh prep-packages --run "$RUN" "${AF[@]}" || return 1
	rocky_tool nfs7-rocky.sh lan-pin --run "$RUN" "${AF[@]}" || return 1
	rocky_tool nfs7-rocky.sh nm-private --run "$RUN" "${AF[@]}"
}

# w1a (fill r8, B3): f3's side of the private network, made and proven while
# Rocky runs untouched: vm-bhyve's switch without an address, the server's
# jail, then the self-test: a disposable volume served in the jail and called
# from a second jail that has Rocky's address for these seconds. Creating the
# switch only makes a bridge; Rocky's own NIC keys (W3) are what needs Rocky
# stopped. The self-test's server and volume are gone before W1b.
w1a() {
	f3_tool nfs7-net.sh switch-apply --run "$RUN" "${AF[@]}" || return 1
	stage_f3 || return 1
	f3_tool nfs7-jail.sh apply --run "$RUN" "${AF[@]}" || return 1
	f3_tool nfs7-jail.sh self-test --run "$RUN" --bin-sha "$(plan_get artifacts homelabfs)" "${AF[@]}"
}
# jail_verify: the jail is as W1a left it (read-only).
jail_verify() { f3_tool nfs7-jail.sh verify --run "$RUN"; }

# rocky_wait: Rocky answers ssh within 300 s.
rocky_wait() {
	local i
	for ((i = 0; i < 60; i++)); do "${ROCKY[@]}" true </dev/null 2>/dev/null && return 0; sleep "$POLL"; done
	say "Rocky does not answer ssh after its start"
	return 1
}

# w1b: B1's proof before any NIC change. The console check (read-only, so
# the rescue path of section 8 exists), a clean stop as in W2, a start under
# the memory rule, then lan-check: enp0s5 by the pinned .link file, holding
# 10.20.0.123, the connection bound by MAC. W5b refuses unless this passed.
w1b() {
	console_check || { say "STOP W1b: no console for the rescue path; Rocky is not stopped"; return 1; }
	rocky_stop || return 1
	rocky_up || return 1
	[ "$APPLY" = 1 ] || { say "+ wait for ssh; nfs7-rocky.sh lan-check"; return 0; }
	rocky_wait || return 1
	[ "$("${ROCKY[@]}" 'uname -r' </dev/null)" = "$(fact kernel)" ] || { say "W1b: another kernel booted"; return 1; }
	rocky_tool nfs7-rocky.sh lan-check --run "$RUN" || return 1
	journal "result rocky-started rc=0"
}

w2() { rocky_stop; }

# rocky_stop: replication idle, nobody logged in, iormesh clean, then
# vms.sh stop-rocky (clean ACPI stop, bounded wait, never forced).
# B4: the tools reach Rocky by ssh without a terminal, so they have no line
# in `who`; empty output means nobody is logged in. Any line (another
# user, or root on a tty, which is never the tools' own) STOPs.
rocky_stop() {
	local snap=$E/$STEP-after.txt users
	repl_idle || return 1
	users=$("${ROCKY[@]}" who </dev/null) || { say "STOP $STEP: Rocky does not answer ssh (who); not stopped"; return 1; }
	users=$(grep -v '^[[:space:]]*$' <<<"$users" || true)
	[ -z "$users" ] || { say "STOP $STEP: someone is logged in on Rocky (who): $users"; return 1; }
	"${ROCKY[@]}" 'bash -s' <"$LAB/rocky-iormesh-check.sh" >"$E/$STEP-iormesh.txt" 2>&1 || { say "STOP $STEP: iormesh not clean"; return 1; }
	[ "$APPLY" = 1 ] || { say "+ vms.sh --approved-action stop-rocky"; return 0; }
	# No stop without its note: only the journal makes the rollback start Rocky.
	journal "intent rocky-stopped" || { say "STOP $STEP: $E/journal does not take 'intent rocky-stopped' (a full disk?): Rocky is not stopped"; return 1; }
	"$LAB/vms.sh" --approved-action stop-rocky || { say "STOP $STEP: Rocky did not stop within the bounded wait; never forced"; return 1; }
	f3_snapshot >"$snap"
	[ "$(vm_state_of "$snap" rocky)" = Stopped ] && ! grep -qx rocky <<<"$(snap_section "$snap" vmm)" || return 1
	journal "result rocky-stopped rc=0"
}

w3() {
	repl_idle || return 1
	jail_verify || { say "STOP W3: the server's jail is not as W1a left it"; return 1; }
	f3_tool nfs7-net.sh nic-apply --run "$RUN" --conf-sha "$(fact conf_sha)" "${AF[@]}" || return 1
	w3_copy
}

# w3_copy: the plan's second copy of the byte copy nic-apply kept on f3, read
# only, into $E/W3/ with its SHA-256, which must be W0's (fill r3 took it by
# hand). An existing copy is never overwritten; it must match.
w3_copy() {
	local k=/var/tmp/hfs-nfs7-keep/$RUN/rocky.conf.before d=$E/W3 tmp
	if [ "$APPLY" = 0 ]; then
		say "+ copy f3:$k (read-only) to $d/rocky.conf.before and .sha256; its SHA-256 must be W0's $(fact conf_sha)"
		return 0
	fi
	mkdir -p "$d"
	tmp=$(mktemp "$d/.copy.XXXXXX")
	"${F3[@]}" "doas -n cat $k" </dev/null >"$tmp" || { rm -f "$tmp"; say "W3: cannot read the byte copy f3:$k"; return 1; }
	[ "$(sha_of "$tmp")" = "$(fact conf_sha)" ] || { say "W3: the byte copy's SHA-256 $(sha_of "$tmp") is not W0's $(fact conf_sha) (kept as $tmp)"; return 1; }
	if [ -e "$d/rocky.conf.before" ]; then
		cmp -s "$tmp" "$d/rocky.conf.before" || { say "W3: $d/rocky.conf.before exists and differs (kept; new copy $tmp)"; return 1; }
		rm -f "$tmp"
	else
		mv "$tmp" "$d/rocky.conf.before"
	fi
	sha_of "$d/rocky.conf.before" >"$d/rocky.conf.before.sha256"
	say "W3: second copy $d/rocky.conf.before, SHA-256 $(cat "$d/rocky.conf.before.sha256") (W0's)"
}

# stage_f3: the reviewed homelabfs and nfs7-serve.sh into the run's bin
# directory on f3 (stdin, never a command line).
stage_f3() {
	local dir=/var/tmp/hfs-nfs7-$RUN/bin
	if [ "$APPLY" = 0 ]; then
		say "+ stage homelabfs ($(plan_get artifacts homelabfs)) and nfs7-serve.sh into f3:$dir"
		return 0
	fi
	"${F3[@]}" "doas -n /bin/sh -c 'umask 077; mkdir -p $dir && cat >$dir/homelabfs && chmod 0700 $dir/homelabfs'" <"$E/homelabfs.bin" &&
		"${F3[@]}" "doas -n /bin/sh -c 'umask 077; cat >$dir/nfs7-serve.sh'" <"$LAB/nfs7-serve.sh"
}
# w4: volume w6, journaled first like every volume, so rollback and W9
# find it (its daemon and dead-man) whatever step stops later. The binary is
# the one W1a staged; volume-init checks its SHA-256.
w4() {
	journal "intent vol w6"
	serve volume-init --name w6 --bin-sha "$(plan_get artifacts homelabfs)" "${AF[@]}"
}

GUEST=(ssh -o BatchMode=yes -o StrictHostKeyChecking=yes -o "UserKnownHostsFile=$REPO/docs/lab/f3-known_hosts" -o ConnectTimeout=10 -J paul@f3 root@172.31.253.11)

# test_passed FILE: the send-queue test passed, and was not skipped.
test_passed() {
	grep -q -- '--- PASS: TestSendQueueCountsUnacknowledgedBytes' "$1" || return 1
	grep -qx PASS "$1" || return 1
	! grep -q -- '--- SKIP' "$1"
}

# guest_tests: W5's send-queue test as root and as nobody; PASS, never SKIP.
guest_tests() {
	local d=$E/W5 g=/var/tmp/hfs-nfs7-$RUN who
	"${GUEST[@]}" "mkdir -m 0755 $g && cat >$g/nfsfront.test && chmod 0755 $g/nfsfront.test && sha256 -q $g/nfsfront.test" \
		<"$E/nfsfront.test.bin" >"$d/sha256.txt" || return 1
	[ "$(cat "$d/sha256.txt")" = "$(plan_get artifacts nfsfront.test)" ] || { say "W5: nfsfront.test SHA-256 differs on the guest"; return 1; }
	grep -qx TestSendQueueCountsUnacknowledgedBytes <<<"$("${GUEST[@]}" "cd $g && ./nfsfront.test -test.list '^TestSendQueue'" </dev/null)" || return 1
	for who in root nobody; do
		if [ "$who" = root ]; then
			"${GUEST[@]}" "cd $g && ./nfsfront.test -test.run '^TestSendQueue' -test.v -test.count=1 -test.timeout=120s" </dev/null >"$d/test-$who.txt" 2>&1
		else
			"${GUEST[@]}" "cd $g && su -m nobody -c './nfsfront.test -test.run ^TestSendQueue -test.v -test.count=1 -test.timeout=120s'" </dev/null >"$d/test-$who.txt" 2>&1
		fi
		test_passed "$d/test-$who.txt" || { say "W5: FAIL or SKIP as $who"; return 1; }
	done
	"${GUEST[@]}" 'uname -a' </dev/null >"$d/uname.txt"
	"${GUEST[@]}" "rm -rf $g" </dev/null
}

w5() {
	local i rc=0
	mkdir -p "$E/W5"
	"$LAB/vms.sh" --dry-run start-guest0 || return 1
	[ "$APPLY" = 1 ] || { say "+ vms.sh --approved-action start-guest0; the guest tests; vms.sh --approved-action stop-lab"; return 0; }
	repl_idle || return 1
	journal "intent guest0-started"
	"$LAB/vms.sh" --approved-action start-guest0 || return 1
	for ((i = 0; i < 36; i++)); do "${GUEST[@]}" true </dev/null 2>/dev/null && break; sleep 5; done
	guest_tests || rc=1
	repl_idle || true
	"$LAB/vms.sh" --approved-action stop-lab || rc=1
	journal "result guest0-started rc=0 stopped"
	return "$rc"
}

# slot_line_ok LINE: one "bhyve devices:" line has network1 as virtio-net at
# the planned bus 0 slot and function (vm-bhyve 1.7.5: network0's slot,
# function 1, e.g. 0:5:1) and no bus:slot:function twice (W5b).
slot_line_ok() {
	local slots
	slots=$(awk '{for (i = 1; i < NF; i++) if ($i == "-s") {split($(i+1), a, ","); n = split(a[1], p, ":")
		if (n == 1) print "0:" p[1] ":0", a[2]; else if (n == 2) print "0:" p[1] ":" p[2], a[2]; else print a[1], a[2]}}' <<<"$1")
	printf '%s\n' "$slots" >"$E/W5b-slots.txt"
	[ -z "$(cut -d' ' -f1 <<<"$slots" | sort | uniq -d)" ] || { say "W5b: a PCI slot and function is used twice"; return 1; }
	grep -qx "0:$(plan_get expect_slot) virtio-net" <<<"$slots" || { say "W5b: network1 is not at 0:$(plan_get expect_slot)"; return 1; }
}
# slot_after: the newest "bhyve devices:" line of Rocky's vm-bhyve.log, read
# on f3, checked by slot_line_ok; W5b-slots.txt holds this start's slots only.
slot_after() {
	slot_line_ok "$("${F3[@]}" 'doas -n grep -F "bhyve devices:" /zroot/bhyve/rocky/vm-bhyve.log' </dev/null | tail -n 1)"
}

w5b() {
	rocky_up || return 1
	[ "$APPLY" = 1 ] || { say "+ slot check (vm-bhyve.log); nfs7-jail.sh verify; wait for ssh; uname -r; ip -br link; nfs7-rocky.sh lan-check --with-nic; nfs7-rocky.sh boot-check"; return 0; }
	slot_after || return 1
	# Rocky's tap has joined the bridge: still no checksum offload, no pf.
	jail_verify || { say "W5b: the server's jail changed with Rocky's start"; return 1; }
	rocky_wait || return 1
	[ "$("${ROCKY[@]}" 'uname -r' </dev/null)" = "$(fact kernel)" ] || { say "W5b: another kernel booted"; return 1; }
	"${ROCKY[@]}" 'ip -br link' </dev/null >"$E/W5b-links.txt" || return 1
	# B1: enp0s5 still holds 10.20.0.123 and network1's function exists.
	rocky_tool nfs7-rocky.sh lan-check --run "$RUN" --with-nic || { say "W5b: Rocky's LAN or the new NIC is not as planned"; return 1; }
	# B6 (window r5): no NM profile on the card, network-online without the
	# 60 s wait, wg0 on time. Read-only; a failure is a STOP.
	rocky_tool nfs7-rocky.sh boot-check --run "$RUN" || { say "W5b: NetworkManager, network-online or wg0 not as planned"; return 1; }
	journal "result rocky-started rc=0"
}

# from_evidence: the committed evidence folder whose plan.json names FROM.
from_evidence() {
	python3 -c 'import glob,json,os,sys
d = [os.path.dirname(p) for p in sorted(glob.glob(sys.argv[1] + "/docs/lab/results/*/plan.json")) if json.load(open(p)).get("run") == sys.argv[2]]
print(d[0]) if len(d) == 1 else sys.exit("undo-w3: %d evidence folders name %s" % (len(d), sys.argv[2]))' "$REPO" "$FROM"
}

# undo_w3 (B6, window r5; B7): FROM's W3 is still applied: its W5b started
# Rocky with network1 and its rollback skipped W3 (Rocky ran). Its own run
# (B7: never a window's run, so one run name has one evidence folder), in
# D4's order: (0) FROM's evidence, Rocky answers ssh if it runs; (1) the
# pin; f3 exactly as FROM's W3 left it (nfs7-net.sh undo-check: the
# rollback's read-only part, real in the dry run too); (2) W2's checks and
# a clean stop; (3) FROM's W3 rollback (byte copy back, checked against
# FROM's W0 SHA-256; switch destroyed); (4) start-rocky under section 2's
# memory rule (the dry run: projected from the snapshot read now); (5) ssh,
# FROM's kernel, lan-check and boot-check. Every tool call names FROM, so
# this run has no keep or run directory. A failed rollback after the stop
# starts Rocky again as it was. Run again (owed names it after a kill), it
# goes by this run's journal: a rollback that was cut off runs again without
# undo-check, which refuses an f3 on which it ran (review round 3, H3); one that
# passed is not repeated. Rocky is started only after this run's own stop
# (undo_w3_start, H4).
undo_w3() {
	local fe conf kernel slot snap=$E/undo-w3-before.txt net
	fe=$(from_evidence) || return 1
	conf=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["conf_sha"])' "$fe/W0-preflight/facts.json") || return 1
	kernel=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["kernel"])' "$fe/W0-preflight/facts.json") || return 1
	slot=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["expect_slot"])' "$fe/plan.json") || return 1
	grep -q ' intent W3$' "$fe/journal" || { say "undo-w3: $FROM's journal has no W3: nothing to undo"; return 1; }
	# Named with this run, before RUN becomes FROM below (review round 2, B2).
	parts undo-w3 "checks rocky-stop net-rollback rocky-start rocky-checks" \
		"nfs7-window.sh undo-w3 --run $RUN --from $FROM --evidence $E --apply (it checks f3 before it changes anything; if its undo-check refuses, finish by hand: W3's Rollback in docs/lab/NFS7-window-plan.md (and NFS7-r5-fixes.md, D4))"
	part checks
	local RUN=$FROM M0_LIVE=1
	# "This call changed nothing" (round 2's sweep): an earlier undo-w3 that was
	# cut off may have changed f3 or stopped Rocky; its journal says so.
	f3_snapshot >"$snap" || { say "undo-w3: cannot read f3 (snapshot); this call changed nothing"; return 1; }
	rocky_known "$snap" undo-w3 || return 1
	if [ "$(vm_state_of "$snap" rocky)" != Stopped ] && ! "${ROCKY[@]}" true </dev/null; then
		say "undo-w3: Rocky runs but does not answer ssh; this call changed nothing (plan section 8: Rocky's VNC console)"
		return 1
	fi
	[ "$(pin_state)" = clear ] || { say "undo-w3: the pin of section 5a holds or cannot be read; this call changed nothing"; return 1; }
	net=$(awk '/ intent undo-net$/ {n = "cut"} / result undo-net rc=0$/ {n = "done"} END {print n}' "$E/journal" 2>/dev/null)
	case $net in
	done) say "undo-w3: this run rolled $FROM's W3 back already (its journal): Rocky's start after this run's stop, and its checks, are left" ;;
	cut) undo_w3_again "$conf" "$snap" || return 1 ;;
	*)
		undo_w3_net "$conf" "$slot" "$snap" || return 1
		[ "$APPLY" = 1 ] || { say "+ wait for ssh; uname -r = $kernel; nfs7-rocky.sh lan-check; nfs7-rocky.sh boot-check"; return 0; }
		;;
	esac
	part rocky-start
	undo_w3_start || return 1
	[ "$APPLY" = 1 ] || { say "+ wait for ssh; uname -r = $kernel; nfs7-rocky.sh lan-check; nfs7-rocky.sh boot-check"; return 0; }
	part rocky-checks
	rocky_wait || return 1
	[ "$("${ROCKY[@]}" 'uname -r' </dev/null)" = "$kernel" ] || { say "undo-w3: another kernel booted"; return 1; }
	rocky_tool nfs7-rocky.sh lan-check --run "$FROM" || return 1
	rocky_tool nfs7-rocky.sh boot-check --run "$FROM" || return 1
	journal "result rocky-started rc=0"
}

# undo_w3_net CONF SLOT SNAP: undo-w3's steps (1) to (3) under FROM, noted in
# this run's journal (undo-net). The dry run ends with the projected start.
undo_w3_net() {
	local rc=0
	f3_tool nfs7-net.sh undo-check --run "$FROM" --pin-clear --expect-slot "$2" --conf-sha "$1" || rc=$?
	[ "$rc" = 0 ] || { say "undo-w3: f3 is not as $FROM's W3 left it (nfs7-net.sh undo-check rc $rc above; 3: pinned); this call changed nothing"; return 1; }
	part rocky-stop
	if [ "$(vm_state_of "$3" rocky)" != Stopped ]; then rocky_stop || return 1; fi
	part net-rollback
	if [ "$APPLY" = 0 ]; then
		say "+ nfs7-net.sh rollback --run $FROM --pin-clear --conf-sha $1 --apply (Rocky stopped; its read-only part passed in undo-check above)"
		rocky_start
		return
	fi
	journal "intent undo-net" || return 1
	if ! f3_tool nfs7-net.sh rollback --run "$FROM" --pin-clear --conf-sha "$1" --apply; then
		say "undo-w3: W3's rollback failed; Rocky is started again as it was if this run stopped it (or without network1 if only the switch destroy failed); not checked here: check ssh and nfs7-rocky.sh lan-check by hand"
		part rocky-start
		undo_w3_start # never a Rocky that somebody else stopped (review round 4, J3)
		return 1
	fi
	journal "result undo-net rc=0"
}

# undo_w3_again CONF SNAP: W3's rollback after an undo-w3 of this run that was
# cut off in it: Rocky is stopped by that run (its stop is journaled before the
# rollback's intent), and nfs7-net.sh rollback is made to be repeated. A Rocky
# that runs now was started by somebody: a person decides, nothing is changed.
undo_w3_again() {
	say "undo-w3: an earlier undo-w3 of this run was cut off in W3's rollback (its journal $E/journal): it runs again, without undo-check, which refuses an f3 on which it ran"
	if [ "$(vm_state_of "$2" rocky)" != Stopped ]; then
		say "undo-w3: Rocky runs, although this run stopped it before W3's rollback: somebody started it. The rollback needs it stopped; a person decides. This call changed nothing"
		return 1
	fi
	part net-rollback
	if [ "$APPLY" = 0 ]; then
		say "+ nfs7-net.sh rollback --run $FROM --pin-clear --conf-sha $1 --apply (again; Rocky stopped)"
		return 0
	fi
	f3_tool nfs7-net.sh rollback --run "$FROM" --pin-clear --conf-sha "$1" --apply ||
		{ say "undo-w3: W3's rollback failed again: Rocky stays stopped; a person decides (W3's Rollback in docs/lab/NFS7-window-plan.md)"; return 1; }
	journal "result undo-net rc=0"
}

# undo_w3_start: Rocky after W3's rollback, read from f3 now. Stopped by this run
# and not started since (its journal): started. Running: nothing to start (a
# run that stopped it notes the sight). Stopped by somebody else: left as it is,
# a person decides (review round 3, H4; as the rollback, G5).
undo_w3_start() {
	local now=$E/undo-w3-start.txt ours=''
	if journal_debt "$E" | grep -q '^rocky '; then ours=1; fi
	f3_snapshot >"$now" || { say "undo-w3: cannot read f3: Rocky is not started"; return 1; }
	rocky_known "$now" undo-w3 || return 1
	if [ "$(vm_state_of "$now" rocky)" != Stopped ]; then
		[ -z "$ours" ] || journal rocky-seen-running
		return 0
	fi
	if [ -n "$ours" ]; then
		rocky_up
		return
	fi
	say "undo-w3: Rocky is Stopped, and this run's journal shows no stop of it that was not followed by its start: Rocky is stopped by somebody else and is left as it is; a person decides who starts it (vms.sh --approved-action start-rocky), then undo-w3 again checks it"
	return 1
}

w5c() { rocky_tool nfs7-rocky.sh prep-net --run "$RUN" "${AF[@]}"; }

# --- W6-W8: hard-mount runs ------------------------------------------------------------

life() { serve start --name "$@" "${AF[@]}"; }
mnt() { client mount --mnt "$1" --profile "${2:-p1}" "${AF[@]}"; }
umnt() { client umount --mnt "$1" "${AF[@]}"; }
nfs_field() { sed -n 's/^NFSSTATUS //p' <<<"$(serve status --name "$1")" | python3 -c 'import json,sys; print(json.load(sys.stdin)[sys.argv[1]])' "$2" 2>/dev/null; }

# stop_clean VOL: stop a lifetime once pin-check is clear (section 5a).
stop_clean() {
	local pin
	pin=$(pin_state)
	[ "$pin" = clear ] || { say "pin holds: $1 is not stopped"; return 3; }
	serve stop --name "$1" --pin clear "${AF[@]}"
}

# stage_rocky: nfs7-client.py into Rocky's run directory (stdin), then the
# holder of the private mount namespace.
stage_rocky() {
	local dir=/var/tmp/hfs-nfs7-$RUN
	if [ "$APPLY" = 1 ]; then
		"${ROCKY[@]}" "umask 077; mkdir -p $dir/bin && chmod 0700 $dir && cat >$dir/bin/nfs7-client.py" <"$LAB/nfs7-client.py" || return 1
	else
		say "+ stage nfs7-client.py into rocky:$dir/bin"
	fi
	client ns-up --py-sha "$(plan_get artifacts nfs7-client.py)" "${AF[@]}"
}

# expect_eio NAME SECONDS: the workload ended on EIO, and the call that got
# it had waited at most SECONDS (+1 s for the writer's interval).
expect_eio() {
	local ms
	[ "$(result_field "$1" error)" = EIO ] || { say "$STEP $1: no EIO ($(result_of "$1"))"; return 1; }
	ms=$(awk '$1 == "ERROR" {print int($NF)}' "$E/$STEP/$1.out" | tail -n 1)
	[ "${ms:-999999}" -le $((($2 + 1) * 1000)) ] || { say "$STEP $1: EIO after $ms ms"; return 1; }
}

w6_refusal() {
	local before after
	life w6 || return 1
	before=$(nfs_field w6 refused_connections)
	client refusal-probe "${AF[@]}" || return 1
	[ "$APPLY" = 1 ] || return 0
	after=$(nfs_field w6 refused_connections)
	# The probe itself checks Rocky's drop counter; f3 must not see the port.
	[ -n "$before" ] && [ "$after" = "$before" ] || { say "W6.1: f3 counted a refused connection ($before -> $after): W5c's table let it out"; return 1; }
}

w6_fail_drill() {
	mnt a || return 1
	workload 2-drill w6 120 "$WATCHDOG" a '' -- drill || return 1
	workload 2-writer w6 120 "$WATCHDOG" a '' 3 fail -- writer --max-seconds 110
	[ "$APPLY" = 1 ] || return 0
	[ "$WD_ACTED" = none ] || { say "W6.2: unplanned watchdog action $WD_ACTED"; return 1; }
	expect_eio 2-writer 10 || return 1
	umnt a && stop_clean w6
}

# W6.3's limits (r7 review N2), for ssh calls of up to SSH_S seconds. A tick
# is POLL plus two calls (heartbeat, status). The hold is planned in one tick
# and takes one more call; an operation that completed before it is seen in
# the next tick and restarts the no-progress time; the watchdog then acts in
# the first tick WATCHDOG seconds later.
hold_limit() { echo $((WATCHDOG + 2 * (POLL + 2 * SSH_S) + SSH_S)); }
JUKEBOX_RETRY=5 # Linux's NFS client asks again 5 s after a JUKEBOX answer (NFS_JUKEBOX_RETRY_TIME)

w6_jukebox_drill() {
	life w6 || return 1
	mnt a || return 1
	# The no-progress time starts again if an operation completes just after
	# the hold, so the cap must lie above hold_limit.
	workload 3-writer w6 $(($(hold_limit) + GRACE)) "$WATCHDOG" a '' 3 hold -- writer --max-seconds $((WATCHDOG + 60))
	[ "$APPLY" = 1 ] || return 0
	[ "$WD_ACTED" = fail ] || { say "W6.3: the watchdog did not fail the held lifetime ($WD_ACTED)"; return 1; }
	[ $((W_FAILED_AT - PLANNED_AT)) -le "$(hold_limit)" ] || { say "W6.3: fail came $((W_FAILED_AT - PLANNED_AT)) s after the hold"; return 1; }
	grep -q '"jukebox_replies": *[1-9]' "$E/$STEP/status.log" || { say "W6.3: no JUKEBOX reply seen"; return 1; }
	# The fail's own call, and the client's next try, come after the limit.
	expect_eio 3-writer $(($(hold_limit) + SSH_S + JUKEBOX_RETRY)) || return 1
	umnt a && stop_clean w6
}

w6_refuse_all_drill() {
	life w6 --refuse-all || return 1
	if mnt a; then
		workload 4-read w6 120 "$WATCHDOG" a '' -- verify --file drill --sha256 0
		[ "$APPLY" = 0 ] || [ "$(result_field 4-read error)" = EIO ] || { say "W6.4: a read on refuse-all did not get EIO"; return 1; }
		umnt a || return 1
	else
		say "W6.4: the HARD mount failed against refuse-all (expected)"
	fi
	stop_clean w6
}

w6_basic() {
	life w6 || return 1
	mnt a || return 1
	workload 5-basic w6 120 "$WATCHDOG" a '' -- basic --total 67108864 || return 1
	if [ "$APPLY" = 1 ]; then
		[ "$(nfs_field w6 serving)" = True ] || { say "W6.5: nfs-status is not serving"; return 1; }
		[ "$(nfs_field w6 client)" = 172.31.254.2 ] || { say "W6.5: nfs-status names another client"; return 1; }
	fi
	umnt a || return 1
	mnt a || return 1
	# G8's clean-stop rule with the pin held: refuse-all follows unless the
	# normal umount below works and pin-check is clear.
	serve stop --name w6 --pin held --g8 "${AF[@]}" || return 1
	umnt a || return 1
	[ "$(pin_state)" = clear ] || return 3
	serve release --name w6 "${AF[@]}"
}

# vol_verdict VOL RC: the driver's verdict for a volume (journaled), so W9
# removes a passed volume and keeps a failed one; returns RC.
vol_verdict() {
	local v=passed
	[ "$2" = 0 ] || v=failed
	serve mark --name "$1" "--$v" "${AF[@]}" || true
	journal "result vol $1 $v"
	return "$2"
}

# w6: the drills on volume w6; a failure marks w6 failed (kept). W7 gives
# w6 its final verdict.
w6() {
	stage_rocky || return 1
	if ! { w6_refusal && w6_fail_drill && w6_jukebox_drill && w6_refuse_all_drill && w6_basic; }; then
		vol_verdict w6 1
		return
	fi
	client ns-down "${AF[@]}"
}

w7() {
	w7_body
	vol_verdict w6 $?
}

# reads_of NAME: the READ calls of this step's one mount since it was mounted,
# as workload NAME left them (NAME.mountstats). No count, or more than one
# mount: an error.
reads_of() {
	awk '$1 == "device" {d++} $1 == "READ:" {r++; n = $2}
		END {if (d != 1 || r != 1 || n !~ /^[0-9]+$/) exit 1; print n}' "$E/$STEP/$1.mountstats" 2>/dev/null
}

# w7_server_read: the read-back reached the new server (task 4b5: in window r8
# the client's page cache answered it, READ 0).
w7_server_read() {
	local before after
	if ! before=$(reads_of put) || ! after=$(reads_of read); then
		say "W7: no READ count in put.mountstats or read.mountstats"
		return 1
	fi
	[ "$after" -gt "$before" ] || { say "W7: the server answered no READ for the read-back (READ $before -> $after)"; return 1; }
	say "W7: $((after - before)) READ calls answered by the new lifetime"
}

w7_body() {
	local sum t0
	stage_rocky || return 1
	life w6 && mnt a || return 1
	workload put w6 300 "$WATCHDOG" a '' -- put --file w7.bin --size 1048576 || return 1
	sum=$(result_field put sha256)
	t0=$(now)
	serve stop --name w6 --pin held --restart "${AF[@]}" || { say "W7: restart failed (refuse-all took the port)"; return 1; }
	say "W7: new lifetime after $(($(now) - t0)) s"
	[ "$APPLY" = 0 ] || [ $(($(now) - t0)) -le 10 ] || { say "W7: the new lifetime took more than 10 s"; return 1; }
	workload read w6 300 "$WATCHDOG" a '' -- verify --file w7.bin --direct --sha256 "${sum:-0}" || return 1
	if [ "$APPLY" = 1 ]; then
		[ "$WD_ACTED" = none ] || { say "W7: watchdog action $WD_ACTED"; return 1; }
		[ "$(result_field read ok)" = True ] || { say "W7: data differs"; return 1; }
		w7_server_read || return 1
		python3 -c 'import sys; sys.exit(float(sys.argv[1]) > 60)' "$(result_field read wait_s)" || { say "W7: wait > 60 s"; return 1; }
		say "W7: the old mount waited $(result_field read wait_s) s"
	fi
	umnt a && stop_clean w6 && client ns-down "${AF[@]}"
}

# w8_body P S VOL: the workload of W8 sub-step S under profile P.
w8_body() {
	local p=$1 s=$2 vol=$3 sum must=()
	[ "$p" != p3 ] || must=(--must-see)
	case $s in
	a)
		workload "$p/a/put" "$vol" 600 "$WATCHDOG" a '' -- put --file fsync.bin --count 64 || return 1
		sum=$(result_field "$p/a/put" sha256)
		serve stop --name "$vol" --pin held --restart "${AF[@]}" || return 1
		mnt b "$p" || return 1
		workload "$p/a/read" "$vol" 600 "$WATCHDOG" b '' -- verify --file fsync.bin --direct --sha256 "${sum:-0}"
		;;
	b) mnt b "$p" && workload "$p/b/mmap" "$vol" 600 "$WATCHDOG" a b -- mmap ;;
	c) workload "$p/c/locks" "$vol" 600 "$WATCHDOG" a '' -- locks ;;
	d)
		workload "$p/d/sqlite" "$vol" 900 300 a '' -- sqlite || return 1
		serve stop --name "$vol" --pin held --restart "${AF[@]}" || return 1
		workload "$p/d/check" "$vol" 900 300 a '' -- sqlite --check
		;;
	e) mnt b "$p" && workload "$p/e/rename" "$vol" 600 "$WATCHDOG" a b -- rename ;;
	f) mnt b "$p" && workload "$p/f/stale" "$vol" 3000 "$WATCHDOG" a b -- staleness --count 20 "${must[@]}" ;;
	esac
}

w8_sub() {
	local p=$1 s=$2 vol=w8-$1-$2 rc m
	journal "intent vol $vol"
	serve volume-init --name "$vol" --bin-sha "$(plan_get artifacts homelabfs)" "${AF[@]}" || return 1
	life "$vol" && mnt a "$p" || return 1
	w8_body "$p" "$s" "$vol"
	rc=$?
	if [ "$APPLY" = 1 ] && [ "$rc" = 0 ] && [ "$WD_ACTED" != none ]; then
		say "W8 $p $s: watchdog action $WD_ACTED"
		rc=1
	fi
	for m in a b; do umnt "$m" || return 3; done
	stop_clean "$vol" || return $?
	vol_verdict "$vol" "$rc"
}

w8_summary() {
	python3 - "$E/W8" <<'PY'
import json, pathlib, sys
root = pathlib.Path(sys.argv[1])
out = {"clients": "two caches, one host", "results": {}}
for f in sorted(root.rglob("*.out")):
    lines = [l[7:] for l in f.read_text().splitlines() if l.startswith("RESULT ") and not l.startswith("RESULT DRY RUN ")]
    if lines:
        out["results"][str(f.relative_to(root))[:-4]] = json.loads(lines[-1])
(root / "summary.json").write_text(json.dumps(out, indent=1, sort_keys=True) + "\n")
PY
}

w8() {
	local p s
	stage_rocky || return 1
	for p in p1 p2 p3; do
		for s in a b c d e f; do
			w8_sub "$p" "$s" || { [ "$APPLY" = 0 ] || w8_summary; return 1; }
		done
	done
	[ "$APPLY" = 0 ] || w8_summary
	client ns-down "${AF[@]}"
}

# --- W9, rollback ------------------------------------------------------------------------

volumes() { sed -n 's/.* intent vol \([a-z0-9-]*\)$/\1/p' "$E/journal" 2>/dev/null | sort -u; }
journaled() { grep -q " intent $1\( \|\$\)" "$E/journal" 2>/dev/null; }

# unwind_mounts: stop every lifetime and end the namespace (pin clear only).
# A volume whose stop failed goes into STOP_FAILED (batch review 6, N4): W9
# keeps it and ends with 1; the rollback goes on as before (it removes no
# volume, and must still start Rocky). It is also marked failed (review
# round 2, B3): its next stop may find no live lifetime and pass, and
# nfs7-serve.sh's cleanup never removes a failed volume, in any later call.
STOP_FAILED=''
unwind_mounts() {
	local v
	STOP_FAILED=''
	for v in $(volumes); do
		serve stop --name "$v" --pin clear "${AF[@]}" && continue
		STOP_FAILED="$STOP_FAILED $v"
		say "stop of volume $v failed (above); it is marked failed and kept"
		serve mark --name "$v" --failed "${AF[@]}" || say "volume $v could not be marked failed (above): do not run W9 before you inspect it"
	done
	journaled W6 || journaled W7 || journaled W8 || return 0
	client ns-down "${AF[@]}"
}

# net_rollback [--keep-switch]: W3's rollback, rocky.conf's bytes checked
# against W0's; with --keep-switch the switch stays.
net_rollback() { f3_tool nfs7-net.sh rollback --run "$RUN" --pin-clear --conf-sha "$(fact conf_sha)" "$@" "${AF[@]}"; }

# jail_rollback: the server's jail and epair (pin clear only).
jail_rollback() {
	journaled W1a || return 0
	f3_tool nfs7-jail.sh rollback --run "$RUN" --pin-clear "${AF[@]}"
}

# rollback_all: section 6's STOP: pin-check, then the rollbacks that are
# safe at this point, in reverse order. W3's rollback needs Rocky stopped:
# once Rocky runs with its NIC (W5b) it is skipped, NIC and switch stay
# (section 9) and this ends with 1. The jail and its epair go before the
# switch (W1a), and with Rocky running too: they need no Rocky stop. While
# rocky.conf is W0's the switch goes the same way. Exit 3 while the pin holds.
# A jail or a switch that cannot be removed must not leave Rocky stopped
# (review of r8, N1): it is noted, the switch stays, rocky.conf goes back to
# W0's bytes, which name no private switch, and Rocky starts; exit 1. Only a
# rocky.conf that is not proven to be W0's keeps Rocky stopped.
rollback_all() {
	local snap=$E/rollback-snapshot.txt rc=0 r=0
	parts rollback "pin-check stops rocky-net lab-stop jail rocky.conf-switch rocky-start" \
		"nfs7-window.sh rollback --run $RUN --evidence $E --apply"
	part pin-check
	if [ "$(pin_state)" != clear ]; then
		mark_pinned
		return 3
	fi
	[ "$APPLY" = 0 ] || state_undone # not before: a PINNED rollback undid nothing
	part stops
	unwind_mounts || return 1
	part rocky-net
	if journaled W5c; then rocky_tool nfs7-rocky.sh rollback --run "$RUN" "${AF[@]}" || return 1; fi
	part lab-stop
	if journaled guest0-started && ! grep -q ' result guest0-started rc=0 stopped$' "$E/journal" 2>/dev/null; then
		act "$LAB/vms.sh" --approved-action stop-lab || return 1
	fi
	part jail
	jail_rollback || r=$?
	[ "$r" != 3 ] || { mark_pinned; return 3; }
	[ "$r" = 0 ] || { say "rollback: the server's jail is not removed (rc $r, above): it and the switch stay"; rc=1; }
	part rocky.conf-switch
	f3_snapshot >"$snap" || return 1
	rollback_rocky "$snap" "$rc" || rc=$?
	[ "$rc" != 3 ] || return 3
	# The journal's end of what this run did (journal_debt); without it, it owes.
	[ "$rc:$APPLY" != 0:1 ] || journal undone || { say "rollback: $E/journal does not take its end: owed names this run still"; rc=1; }
	return "$rc"
}

# rollback_rocky SNAP RC: rollback_all's end, RC its result so far. With Rocky
# stopped: rocky.conf back to W0's bytes, then the start, but only of a Rocky that
# this run stopped and has not started since (its journal, review round 2, G5);
# never a PASS with Rocky down. With Rocky running: the switch, unless W3's NIC
# stays (section 9). Returns the new result.
rollback_rocky() {
	local rc=$2 r
	rocky_known "$1" rollback || return 1
	if [ "$(vm_state_of "$1" rocky)" = Stopped ]; then
		if journaled W3 || journaled W1a; then
			conf_back "$rc" || { r=$?; [ "$r" = 4 ] || return "$r"; rc=1; }
			journal "result rocky-conf-w0 rc=0"
		fi
		part rocky-start
		if journal_debt "$E" | grep -q '^rocky '; then
			rocky_up || return 1
		else
			say "rollback: Rocky is Stopped, and $E/journal shows no stop of it by this run that was not followed by its start: Rocky is stopped by somebody else and is left as it is; a person decides who starts it (vms.sh --approved-action start-rocky, section 2's rule)"
			rc=1
		fi
		return "$rc"
	fi
	# Not Stopped while this run's stop may still be on its way: no sight of a
	# running Rocky (review round 4, J1; as fence-window.sh's stop_to_come).
	if stop_on_its_way; then
		say "rollback: Rocky was asked to stop at $(stop_asked_at) and nothing shows that it stopped: it may still be shutting down. Nothing of Rocky was changed; this run still owes. Run the rollback again once Rocky is Stopped, or after ${STOP_LATE} s from that request"
		return 1
	fi
	# Running although the journal says that this run stopped it: somebody started
	# it (review round 3, H2). Seen, so owed names W9 if the NIC stays.
	if journal_debt "$E" | grep -q '^rocky '; then journal rocky-seen-running || rc=1; fi
	if journaled W3 || journaled W1a; then
		[ "$rc" != 0 ] || conf_w0 || rc=1
		[ "$rc" != 0 ] || net_rollback || rc=$?
		[ "$rc" != 3 ] || { mark_pinned; return 3; }
		[ "$rc" = 0 ] || {
			say "W3 rollback skipped: Rocky runs; the switch, and the NIC if rocky.conf has it, stay (section 9) with the byte copy kept"
			say "  later, Rocky stopped or rocky.conf W0's: nfs7-net.sh rollback --run $RUN --pin-clear --conf-sha $(fact conf_sha) --apply"
			rc=1
		}
	fi
	return "$rc"
}

# rocky_known SNAP WHO: the snapshot names a state of Rocky. A failed `vm list`
# leaves its section empty (f3_snapshot still ends 0): unknown, never "runs"
# (review round 4, J2). WHO ends 1 then and changes nothing of Rocky.
rocky_known() {
	[ -z "$(vm_state_of "$1" rocky)" ] || return 0
	say "$2: f3's vm list named no state of Rocky ($1): whether it runs is unknown; nothing of Rocky was changed, this run still owes; the same command again"
	return 1
}
# stop_asked_at: the stamp of this run's last "intent rocky-stopped", if no
# "result rocky-stopped" follows it; else nothing.
stop_asked_at() { awk '/ intent rocky-stopped$/ {t = $1} / result rocky-stopped rc=0$/ {t = ""} END {print t}' "$E/journal" 2>/dev/null; }
# stop_on_its_way: that stop is younger than STOP_LATE (vms.sh waits 120 s for
# a stop and then gives up, but Rocky may still go down after that). An
# unreadable stamp counts as young: fail closed.
stop_on_its_way() {
	local t at
	t=$(stop_asked_at)
	[ -n "$t" ] || return 1
	at=$(date -d "$t" +%s 2>/dev/null) || return 0
	[ $(($(now) - at)) -lt "$STOP_LATE" ]
}

# conf_w0: by the journal W3 did not run, or rocky.conf was proven to be W0's
# after it. nfs7-net.sh proves it again before it removes the switch.
conf_w0() { [ "$(awk '/ intent W3$/ {n = 1} / result rocky-conf-w0 rc=0$/ {n = 0} END {print n + 0}' "$E/journal")" = 0 ]; }

# conf_back RC: with Rocky stopped, rocky.conf is W0's again and, if RC (the
# jail's rollback) is 0, the switch is gone. 0: both; 4: rocky.conf only, the
# switch stays and Rocky can start; 1: rocky.conf not proven; 3: pinned.
conf_back() {
	local r=1
	if [ "$1" = 0 ]; then
		r=0
		net_rollback || r=$?
		case $r in 0) return 0 ;; 3) mark_pinned; return 3 ;; esac
		say "rollback: W3's rollback failed (rc $r); now rocky.conf alone, the switch stays"
	fi
	r=0
	net_rollback --keep-switch || r=$?
	case $r in
	0) return 4 ;;
	3) mark_pinned; return 3 ;;
	esac
	say "rollback: rocky.conf is not proven to be W0's; Rocky is not started: compare it with the byte copy (W3's Rollback in the plan)"
	return 1
}

final_state() {
	local d=$E/W9-final
	mkdir -p "$d"
	f3_snapshot >"$d/f3.txt" 2>&1 || true
	"${ROCKY[@]}" 'uname -r; findmnt -n -t nfs,nfs4 || true' </dev/null >"$d/rocky.txt" 2>&1 || true
}

# replication: after the next zrepl cycle, the newest snapshot GUIDs of each
# planned "f3-dataset=f2-dataset" pair must match (read-only on f3 and f2).
replication() {
	local pair a b ga gb out=$E/replication.txt rc=0
	[ "$APPLY" = 1 ] || { say "+ wait for the next zrepl snapshot, then compare GUIDs"; return 0; }
	sleep "$REPL_WAIT"
	repl_idle || rc=1
	"${F3[@]}" 'doas -n zrepl status --mode dump' </dev/null >"$out" 2>&1 || rc=1
	for pair in $(python3 -c 'import json,sys; print(" ".join(json.load(open(sys.argv[1]))["repl"]))' "$E/plan.json"); do
		a=${pair%%=*} b=${pair#*=}
		ga=$("${F3[@]}" "doas -n zfs list -H -t snapshot -o guid -s creation $a" </dev/null | tail -n 1)
		gb=$("${F2[@]}" "doas -n zfs list -H -t snapshot -o guid -s creation $b" </dev/null | tail -n 1)
		printf '%s %s %s %s\n' "$a" "$ga" "$b" "$gb" >>"$out"
		[ -n "$ga" ] && [ "$ga" = "$gb" ] || { say "W9: GUIDs differ for $pair"; rc=1; }
	done
	return "$rc"
}

# w9's record goes to W9-README.md, never over an existing file (the
# fill's README.md and an earlier W9 record are kept).
w9_readme() {
	local f=$E/W9-README.md n=1
	while [ -e "$f" ]; do n=$((n + 1)); f=$E/W9-README.$n.md; done
	printf '%s\n' "$f"
}

# w9_rocky: W9 never starts a VM, and its end settles the journal. So while the
# journal says that this run stopped Rocky or began its start (journal_debt), W9
# looks first: running, the journal says so; stopped, W9 changes nothing and
# stops. owed names the rollback then, which starts Rocky after this run's stop.
w9_rocky() {
	local snap=$E/W9-rocky.txt
	journal_debt "$E" | grep -q '^rocky ' || return 0
	f3_snapshot >"$snap" || { say "W9: f3 was not read: whether Rocky runs is unknown; nothing was changed"; return 1; }
	rocky_known "$snap" W9 || return 1
	if [ "$(vm_state_of "$snap" rocky)" = Stopped ] || stop_on_its_way; then
		say "W9: Rocky is Stopped, or a stop of it by this run may still be on its way (J1), and this run's journal says that this run stopped it or began its start: W9 starts no VM and changed nothing; the rollback starts it (fence-window.sh owed names it)"
		return 1
	fi
	journal rocky-seen-running
}

w9() {
	local v rc=0 readme
	parts W9 "pin-check rocky stops rocky-net volumes jail final-state replication record" \
		"nfs7-window.sh cleanup --run $RUN --evidence $E --apply"
	part pin-check
	if [ "$(pin_state)" != clear ]; then
		mark_pinned
		final_state
		return 3
	fi
	part rocky
	w9_rocky || return 1
	part stops
	unwind_mounts || rc=1
	[ -z "$STOP_FAILED" ] || rc=1
	part rocky-net
	rocky_tool nfs7-rocky.sh rollback --run "$RUN" "${AF[@]}" || rc=1
	part volumes
	for v in $(volumes); do
		case " $STOP_FAILED " in *" $v "*) say "W9: volume $v kept: its stop failed"; continue ;; esac
		serve cleanup --name "$v" --pin clear "${AF[@]}" || say "W9: volume $v kept"
	done
	part jail
	jail_rollback || rc=1
	part final-state
	final_state
	part replication
	replication || rc=1
	part record
	readme=$(w9_readme)
	{
		printf '# NFS7 window %s\n\nSteps:\n' "$RUN"
		python3 -c 'import json,sys; [print("- %s: %s %s" % (k, v["outcome"], v["why"])) for k, v in sorted(json.load(open(sys.argv[1])).items())]' "$E/state.json" 2>/dev/null
		printf '\nKept: NIC, switch (without an address on f3), nfs-utils, LAN pin, NetworkManager drop-in for the private card (section 9); the server jail and its epair are removed, if_epair stays loaded until the next reboot of f3; byte copy in f3:/var/tmp/hfs-nfs7-keep/%s/; failed volumes.\n' "$RUN"
	} >"$readme"
	say "W9: record in $readme"
	return "$rc"
}

# --- steps -------------------------------------------------------------------------------

# dry_run_end STEP (task bc5): a dry run's last line, never an apply's RESULT PASS.
dry_run_end() { result "DRY RUN $1: nothing was done"; }

# run_step STEP FUNCTION: journal, log, state; a STOP rolls back (section 6).
run_step() {
	local step=$1 rc
	STEP=$step
	mkdir -p "$E/$step"
	# The terminal signals the whole group (review round 2, B1): tee ignores
	# it and ends with its last writer, so the driver's last line still gets
	# to the screen and the log. tee ignores SIGINT itself (-i): bash 5.3 gives
	# it back its default in a process substitution, whatever trap '' said.
	exec > >(trap '' INT TERM HUP; lock_closed; exec tee -i -a "$E/$step.log") 2>&1
	exec 9>&1
	say "== $step $(stamp) $([ "$APPLY" = 1 ] && echo apply || echo 'dry run')"
	# Before its intent, so that a kill right after the intent still leaves the
	# run that owed's way out (undo-w3 again) names (review round 2, G3).
	[ "$step" != undo-w3 ] || journal "undo-w3-from $FROM"
	journal "intent $step"
	"$2"
	rc=$?
	journal "result $step rc=$rc"
	if [ "$rc" = 0 ]; then
		state_set "$step" passed
		# bc5: a dry run has its own last line; W0 only reads, its PASS is real.
		if [ "$APPLY" = 1 ] || [ "$step" = W0 ]; then
			window_end
			result "PASS $step"
		else
			dry_run_end "$step"
		fi
		return 0
	fi
	state_set "$step" "$([ "$rc" = 3 ] && echo pinned || echo failed)" "rc $rc"
	# Review round 1, N1: only an applied W5 sends the window on to W5b.
	if [ "$step" = W5 ] && [ "$rc" = 1 ] && [ "$APPLY" = 1 ]; then
		result "FAIL W5: W6-W8 do not run; next W5b, then W9"
		return 1
	fi
	stop_window "$step" "$rc"
}

# rocky_lost: Rocky's bhyve runs but ssh does not answer (three tries).
rocky_lost() {
	local snap=$E/lost-snapshot.txt i
	f3_snapshot >"$snap" 2>/dev/null || return 1
	[ "$(vm_state_of "$snap" rocky)" != Stopped ] || return 1
	for i in 1 2 3; do
		"${ROCKY[@]}" true </dev/null 2>/dev/null && return 1
		[ "$i" = 3 ] || sleep "$POLL"
	done
	return 0
}

stop_window() {
	local r=0
	# Review round 1, N2: W0 only reads; its STOP is no dry run.
	[ "$1" != W0 ] || [ "$APPLY" = 1 ] || { result "STOP W0 rc $2 (read-only: nothing to roll back)"; return 1; }
	[ "$APPLY" = 1 ] || { result "STOP $1 (dry run: nothing to roll back)"; return 1; }
	# B1, section 8: Rocky running without ssh. Stop and report; no rollback
	# (each needs ssh or a Rocky stop), never a forced stop: the operator
	# repairs through Rocky's VNC console on f3 (R2).
	if rocky_lost; then
		journal "rocky-unreachable $1"
		say "  rescue through Rocky's VNC console as plan section 8 says: ssh -L 5900:127.0.0.1:5900 f3, then a VNC client on localhost:5900 (vm console rocky gives no login)"
		result "STOP $1 ROCKY-UNREACHABLE: Rocky runs but ssh fails; nothing rolled back, what $1 did stays, Rocky never forced (rescue: the line above)"
		return 1
	fi
	local how
	if [ "$2" = 3 ] || [ "$1" = W0 ] || [ "$1" = W9 ] || [ "$1" = undo-w3 ]; then
		# Round 2's sweep: no rollback ran, so the line must not read as one
		# that passed (it said "rollback rc 0"); what the step did stays.
		how="no rollback after $1: what it did stays"
	else
		rollback_all || r=$?
		window_end
		how="rollback rc $r"
	fi
	if [ "$2" = 3 ] || [ "$r" = 3 ]; then
		mark_pinned
		result "STOP PINNED $1"
		return 3
	fi
	result "STOP $1 rc $2 ($how; failed resources kept)"
	return 1
}

# folder_runs: the run that this folder's plan names, and each run that a line of
# the lock names for it; "?" for a plan that cannot be read (review of rk5, R3).
folder_runs() {
	local run d
	[ ! -e "$E/plan.json" ] || python3 -c 'import json, sys
try:
    r = json.load(open(sys.argv[1]))["run"]
except Exception:
    r = None
print(r if isinstance(r, str) and r.strip() == r and r else "?")' "$E/plan.json"
	lock_read | while IFS=$'\t' read -r run _ d; do [ ! "$d" -ef "$E" ] || printf '%s\n' "$run"; done
}
# close_line_ok: this folder is RUN's, and line LINE of this folder's journal is one that owed names as no
# journal line (journal_debt). Read under the lock, before its line (window_lock).
close_line_ok() {
	local names
	names=$(folder_runs | LC_ALL=C sort -u | paste -sd ' ' -)
	[ -n "$names" ] || die "nothing says whose folder $E is (no plan.json with a run, no line for it in $LOCK): nothing was done"
	[ "$names" = "$RUN" ] || die "$E is the folder of $names, not of $RUN: close-line takes the folder's own run (the name decides how its journal is read); nothing was done"
	journal_debt "$E" "$RUN" | grep -qx "line $LINE" ||
		die "line $LINE of $E/journal is no line that cannot be read (owed names those): nothing was done"
}
# close_line: a person's end of a journal line that cannot be read, a window's,
# a gate's or a canary's (review round 3, H1; task rk5). It changes no host and decides nothing: the
# person read that line and those around it, looked at Rocky and f3, and decided
# what it was (a start of Rocky by hand, if it was a stop: vms.sh's own rules).
# The line stays as it is; "closed-by-hand line N" says that it was read by hand.
# Everything else the journal shows still decides.
close_line() {
	say "line $LINE of $E/journal, as it is: $(sed -n "${LINE}p" "$E/journal" | tr -c '[:print:]' '?')"
	if [ "$APPLY" != 1 ]; then
		dry_run_end close-line
		return 0
	fi
	journal "closed-by-hand line $LINE" || { result "STOP close-line: $E/journal does not take its line (a full disk?)"; return 1; }
	window_end
	result "PASS close-line: line $LINE is read by hand; the rest of the journal still decides (fence-window.sh owed)"
}

# undo_free: no window action (W0-W9, rollback) runs in an undo-w3 run's folder (B7).
undo_free() {
	! grep -q ' intent undo-w3$' "$E/journal" 2>/dev/null ||
		die "$E is undo-w3's run; a window takes the next run number and its own folder (B7)"
}

# rollback_end: the rollback action and its own last line (review round 1,
# B1 and N4): a pass, a dry run, a failure or the pin; the exit status is
# rollback_all's.
rollback_end() {
	local rc=0
	rollback_all || rc=$?
	window_end
	case $rc:$APPLY in
	0:1) result "PASS rollback${STOP_FAILED:+ (stop failed, kept and marked failed:$STOP_FAILED)}" ;;
	0:*) dry_run_end rollback ;;
	3:*) result "STOP PINNED rollback$(dry_note)" ;;
	*) result "STOP rollback rc $rc$([ "$APPLY" = 0 ] || echo " (failed resources kept${STOP_FAILED:+; stop failed, kept and marked failed:$STOP_FAILED})")$(dry_note)" ;;
	esac
	return "$rc"
}

# window_lock [CHECK ARGS...] (vc5): before anything changes. The lock names the
# run, the action (as its RESULT line does) and the log to follow. What another
# run owes (owing: a fence run's finish, another window's way out, a gate's
# cleanup) is named, and only a step that undoes goes on then. CHECK (the step
# gate) is read under the lock but before its line is written: a step it refuses
# leaves the file as it was (review round 2, G4).
window_lock() {
	# shellcheck disable=SC2034 # FRUN and LOCK_LOG are note_lock's, SELF owing's
	local FRUN=$RUN ACTION=$RESULT_NAME LOCK_LOG=$E/$RESULT_NAME.log undo='' SELF='' debts
	if [ "$APPLY" != 1 ] || [ "$RESULT_NAME" = W0 ]; then
		"$@"
		return
	fi
	case $RESULT_NAME in rollback | W9 | undo-w3 | close-line) undo=1 ;; esac
	# shellcheck disable=SC2034 # note_lock's; neither has a log of its own
	case $RESULT_NAME in rollback | close-line) LOCK_LOG=$E/journal ;; esac
	take_lock
	debts=$(owing)
	if [ -n "$debts" ]; then
		say "$debts"
		[ -n "$undo" ] || die "another run owes its end (the lines above): Rocky may be down. $RESULT_NAME starts nothing until then; rollback, cleanup and undo-w3 still run"
	fi
	"$@"
	# shellcheck disable=SC2119 # not its end: that is window_end's
	note_lock || [ -n "$undo" ] || die "cannot write $LOCK"
}
# window_end: at the end of every apply the line in the lock says ", owes
# nothing" if this run's journal shows nothing done and not undone (note_lock
# ended, journal_debt); else owed names its way out.
window_end() {
	# shellcheck disable=SC2034 # note_lock's
	local FRUN=$RUN ACTION=$RESULT_NAME LOCK_LOG=$E/$RESULT_NAME.log
	[ -n "${LOCK_FD-}" ] || return 0
	# shellcheck disable=SC2034 # note_lock's; neither has a log of its own
	case $RESULT_NAME in rollback | close-line) LOCK_LOG=$E/journal ;; esac
	note_lock ended || say "$LOCK does not take the end of $RESULT_NAME: owed reads this run's journal still"
}

step_fn() {
	case $1 in
	W0) echo preflight ;; W1) echo w1 ;; W1a) echo w1a ;; W1b) echo w1b ;; W2) echo w2 ;; W3) echo w3 ;; W4) echo w4 ;; W5) echo w5 ;;
	W5b) echo w5b ;; W5c) echo w5c ;; W6) echo w6 ;; W7) echo w7 ;; W8) echo w8 ;; W9) echo w9 ;;
	*) die "unknown step $1" ;;
	esac
}

main() {
	local name
	name=$(action_name "${1-}")
	[ -z "$name" ] || result_trap "$name"
	parse "$@"
	[ "$ACTION" != run ] || RESULT_NAME=${STEP:-run}
	case $ACTION in
	plan) plan ;;
	preflight) plan_ok && undo_free && run_step W0 preflight ;;
	run)
		plan_ok
		undo_free
		window_lock step_gate "$STEP" # the gate under the lock: a rollback may run meanwhile
		run_step "$STEP" "$(step_fn "$STEP")"
		;;
	rollback)
		plan_ok
		undo_free
		window_lock
		STEP=rollback
		mkdir -p "$E/rollback"
		rollback_end
		;;
	cleanup) plan_ok && undo_free && window_lock && run_step W9 w9 ;;
	undo-w3)
		[ -n "$FROM" ] || usage
		plan_ok
		! grep -Eq ' intent W[0-9]' "$E/journal" 2>/dev/null ||
			die "undo-w3 runs under its own run, never a window's: $E/journal has window steps (B7)"
		window_lock
		run_step undo-w3 undo_w3
		;;
	close-line)
		[[ $LINE =~ ^[1-9][0-9]{0,6}$ ]] || usage
		window_lock close_line_ok
		close_line
		;;
	*) usage ;;
	esac
}

# Sourced by the tests (test_nfs7_window.py) for the watchdog and the memory
# rule; run as a command otherwise.
if [ "${BASH_SOURCE[0]}" = "$0" ]; then main "$@"; fi
