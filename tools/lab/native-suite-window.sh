#!/bin/bash
# native-suite-window.sh (task 205): the workstation driver of the native suite
# on hfs-test0 to hfs-test2. docs/lab/Native-suite.md binds; read it first.
#
#   native-suite-window.sh plan   --run RUN --bin HOMELABFS --guest-bin HOMELABFS-FREEBSD --tool HFS-NATIVE --guest-tool HFS-NATIVE-FREEBSD [--rows DIR]
#   native-suite-window.sh facts  --run RUN [--no-target REASON] (read-only; --no-target: fence-window.sh)
#   native-suite-window.sh window --run RUN [--parts A,B] [--apply]
#   native-suite-window.sh finish --run RUN [--apply]       (repeatable)
#   native-suite-window.sh finish --run RUN --close-by-hand REASON [--apply] (a debt that finish cannot end; Rocky runs)
#   native-suite-window.sh owed                             (which run may have left Rocky down; read-only)
#   native-suite-window.sh judge EVIDENCE                   (offline)
#
# The parts are `routes` to `pause`, and with --rows also those that only run if --parts
# names them: row-etcd-and-links row-slow-replica row-full-disk row-broken-disk row-slow-pair.
# Each is a test of internal/daemoncli (TestLabRow...ThreeVMs) with clients that write at B
# and C, on this workstation against the three guests, on a pool of its own in each. DIR
# holds rows.test for here and daemon-with-client for FreeBSD, both from `go test -c`.
#
# RUN is native-suite-YYYYMMDD-rN. --evidence DIR and --private DIR replace
# docs/lab/results/YYYYMMDD-native-suite-rN and $HOME/hfs-RUN (the four binaries,
# the run's keys and certificates).
# Log, Rocky's stop and start and `finish` are fence-window.sh's, the lock and
# what a run owes fence-owed.sh's, both sourced. So are the exit codes: 0
# passed, 1 STOP, 2 refused, 3 a dry run. judge has its own: 0 every part HELD, 1
# one FAILED, 4 INCONCLUSIVE or not run.
# No VM is ever powered off hard here: guests and Rocky stop by ACPI, and one
# that does not is a STOP with everything left as it is.
# shellcheck disable=SC2034 # fence-window.sh and nfs7-window.sh use them.
# shellcheck source=tools/lab/fence-window.sh
source "$(dirname "${BASH_SOURCE[0]}")/fence-window.sh"

FENCE_TOOLS=(tools/lab/native-suite-window.sh tools/lab/native-suite-way.sh tools/lab/native-suite-host.sh tools/lab/native-suite-guest.sh
	tools/lab/fence-window.sh tools/lab/fence-owed.sh tools/lab/fence-host.sh tools/lab/nfs7-window.sh tools/lab/nfs7-rocky.sh
	tools/lab/vms.sh tools/lab/rocky-iormesh-check.sh docs/lab/f3-known_hosts docs/lab/rocky-known_hosts)
LIMIT=${HFS_NATIVE_LIMIT:-4500}  # no new part later than this after Rocky's stop
SOON=${HFS_NATIVE_SOON:-180}     # what a daemon has to do is seen within this
HOLD=${HFS_NATIVE_HOLD:-75}      # a fault lasts this long: more than two transport timeouts
FRAMES=${HFS_NATIVE_FRAMES:-600} # one seeded journal; "many" are five times as many
ROW_MAX=${HFS_NATIVE_ROW:-2700}  # one part row-*
ROWS=(row-etcd-and-links row-slow-replica row-full-disk row-broken-disk row-slow-pair)
CASES=(routes etcd sessions delivery catch-up partition kill pause)
ROWDIR='' ROW_SESSION='' GBIN='' NTOOL='' GTOOL='' TOOL='' ROOT='' UP=0 OUTCOME='' BY='' INC_A='' INC_B='' BROKEN='' SOME='' DIRTY=''

fence_usage() {
	sed -n '5,11p' "${BASH_SOURCE[0]}" >&2
	owing >&2
	exit 2
}
fence_parse() {
	local only='' c
	ACTION=${1-}
	[ $# -gt 0 ] && shift
	while [ $# -gt 0 ]; do
		case $1 in
		--apply) APPLY=1 AF=(--apply) ;;
		--run | --bin | --guest-bin | --tool | --guest-tool | --evidence | --private | --parts | --rows | --close-by-hand)
			[ $# -ge 2 ] || fence_usage
			case $1 in
			--run) FRUN=$2 ;; --bin) BIN=$2 ;; --guest-bin) GBIN=$2 ;; --tool) NTOOL=$2 ;; --guest-tool) GTOOL=$2 ;;
			--evidence) E=$2 ;; --private) PRIV=$2 ;; --parts) only=$2 ;; --rows) ROWDIR=$2 ;;
			--close-by-hand) CLOSING=1 REASON=$2 ;;
			esac
			shift
			;;
		*) fence_usage ;;
		esac
		shift
	done
	case $ACTION in plan | facts | window | finish) ;; owed) return 0 ;; *) fence_usage ;; esac
	[ "$CLOSING" = 0 ] || [ "$ACTION" = finish ] || fence_usage
	[[ $FRUN =~ ^native-suite-([0-9]{8})-r([0-9]{1,2})$ ]] || fence_usage
	E=${E:-$REPO/docs/lab/results/${BASH_REMATCH[1]}-native-suite-r${BASH_REMATCH[2]}}
	PRIV=${PRIV:-$HOME/hfs-$FRUN}
	# The reused nfs7 tools want their own form of run name; they only read.
	RUN=nfs7-${BASH_REMATCH[1]}-r$((700 + 10#${BASH_REMATCH[2]}))
	[[ $E == /* && $PRIV =~ ^/[A-Za-z0-9._/-]+$ ]] || die '--evidence and --private must be plain absolute paths'
	SELF=$E ROOT=/ns-${FRUN#native-suite-} TOOL=$PRIV/hfs-native
	[ -n "$only" ] || return 0
	CASES+=("${ROWS[@]}")
	# In the suite's order, whatever the order they were named in.
	for c in ${only//,/ }; do [[ " ${CASES[*]} " == *" $c "* ]] || die "no part $c: ${CASES[*]}"; done
	for c in "${CASES[@]}"; do [[ ",$only," != *",$c,"* ]] || SOME="$SOME $c"; done
	read -ra CASES <<<"$SOME"
	[[ $SOME != *partition* || $SOME == *routes* ]] || die 'partition needs routes in the same window'
	[[ $SOME != *' row-'* || $ACTION != window || -f $PRIV/rows/rows.test ]] || die 'the parts row-* need a plan with --rows'
	# The parts row-* bring an etcd of their own.
	[[ $(printf '%s\n' "${CASES[@]}" | grep -v '^row-' | paste -sd ' ') =~ ^(|routes)$ || $SOME == *' etcd'* ]] || die 'the daemons need the part etcd in the same window'
}
# say: the last line of a window that ran through must not read as a verdict.
eval "base_$(declare -f say)"
say() {
	if [ "$*" = 'RESULT PASS window' ]; then
		base_say "RESULT PASS window: it ran${SOME:+ only$SOME} and Rocky is back. This is no PASS of a row; the verdicts are in verdict.txt"
	else
		base_say "$@"
	fi
}

eval "base_$(declare -f check_step)"
check_step() {
	[ "$ACTION" != facts ] || [ -z "$(owing)" ] || die 'another run owes its finish: that comes first'
	base_check_step
}
eval "base_$(declare -f fence_close)"
fence_close() {
	base_fence_close || return 1
	say '(This driver put no key and no helper on f3.)'
}

# row_test PART: the name of its test.
row_test() { echo "TestLab$(sed -E 's/(^|-)(.)/\U\2/g' <<<"$1")ThreeVMs"; }
# rows_right: the programs of the parts row-*, and what this workstation needs for them: GNU sed's \U is one.
rows_right() {
	local c want
	[ -f "$ROWDIR/rows.test" ] && is_freebsd "$ROWDIR/daemon-with-client" || die '--rows needs rows.test for this workstation and daemon-with-client for FreeBSD'
	for c in setsid pgrep pkill; do type -P "$c" >/dev/null || die "this workstation has no $c"; done
	want=$(for c in "${ROWS[@]}"; do row_test "$c"; done | sort)
	# Beside the sources: the list starts no test.
	[ "$("$ROWDIR/rows.test" -test.list '^TestLabRow' 2>/dev/null | grep -Fx -- "$want" | sort)" = "$want" ] || die "$ROWDIR/rows.test has not the tests of the parts row-*: is it from go test -c ./internal/daemoncli, for this workstation?"
}
is_freebsd() { [[ $(head -c 8 "$1" | od -An -tu1) =~ ^\ *127\ +69\ +76\ +70\ +2\ +1\ +1\ +9$ ]]; }
fence_plan() {
	local c
	for c in ssh python3 sha256sum flock timeout tail sync tar; do type -P "$c" >/dev/null || die "this workstation has no $c"; done
	[ -f "$BIN" ] && [ -f "$GBIN" ] && [ -f "$NTOOL" ] && [ -f "$GTOOL" ] || die 'plan needs --bin, --guest-bin (homelabfs) and --tool, --guest-tool (hfs-native), for this workstation and for FreeBSD'
	is_freebsd "$GBIN" && is_freebsd "$GTOOL" || die '--guest-bin and --guest-tool must be FreeBSD binaries'
	[ -z "$ROWDIR" ] || rows_right
	[ "$("$NTOOL" parts | paste -sd ' ')" = "${CASES[*]}" ] || die 'hfs-native and this driver do not have the same parts'
	[ ! -e "$E/plan.sha256sums" ] || die "$E is used: a run number and its folder are never reused"
	mkdir -p "$E"
	(umask 077 && mkdir "$PRIV") || die "cannot make $PRIV"
	cp "$BIN" "$PRIV/homelabfs" && cp "$GBIN" "$PRIV/homelabfs.freebsd" && cp "$NTOOL" "$TOOL" && cp "$GTOOL" "$TOOL.freebsd" || die "cannot copy to $PRIV"
	if [ -n "$ROWDIR" ]; then
		mkdir "$PRIV/rows" "$PRIV/rows/tmp" && cp "$ROWDIR/rows.test" "$ROWDIR/daemon-with-client" "$PRIV/rows/" && cp "$GBIN" "$PRIV/rows/homelabfs" || die "cannot copy to $PRIV"
	fi
	"$TOOL" make -run "$FRUN" -out "$PRIV/conf" -homelabfs "$PRIV/homelabfs" || die 'the configuration was not made'
	cp "$PRIV/conf/topology.json" "$E/"
	echo "$FRUN" >"$E/run"
	git -C "$REPO" rev-parse HEAD >"$E/commit" 2>/dev/null || echo unknown >"$E/commit"
	(cd "$REPO" && sha256sum "${FENCE_TOOLS[@]}") >"$E/plan.sha256sums"
	# hfs-native is last: finish_command finds the private folder by that line.
	for c in "$PRIV"/rows/{rows.test,daemon-with-client,homelabfs} "$PRIV/homelabfs" "$PRIV/homelabfs.freebsd" "$TOOL.freebsd" "$TOOL"; do [ ! -f "$c" ] || echo "$(sha_of "$c")  ${c/#"$HOME/"/"$TILDE"}" >>"$E/plan.sha256sums"; done
	note_plan
	say "plan $E/plan.sha256sums sha256 $(sha_of "$E/plan.sha256sums")"
}

# --- facts ------------------------------------------------------------------------

host_facts() {
	local rc=0
	local more=()
	[ ! -d "$PRIV/rows" ] || more=(rows)
	f3_tool native-suite-host.sh facts "${more[@]}" >"$E/facts/native-suite.txt" 2>&1 || rc=$?
	grep -E '^(BAD|REFUSED)' "$E/facts/native-suite.txt"
	return "$rc"
}
eval "base_$(declare -f fence_facts)"
fence_facts() {
	base_fence_facts || return 1
	FAILS=0
	need 'three guests can be started on f3 (facts/native-suite.txt)' host_facts
	# Nothing is installed on f3. The shared window asks for that step, so
	# the facts stand for it.
	if [ "$FAILS" = 0 ]; then
		echo "$(now) install passed" >>"$E/state"
	else
		mark facts failed
		return 1
	fi
}
# No key is ever put on f3 by this driver.
key_off() { :; }

# --- the three guests ----------------------------------------------------------------

# on N COMMAND: ssh to guest N, whose host key is pinned like hfs-test0's.
on() {
	local n=$1 last=$((${#GUEST[@]} - 1))
	shift
	ssh "${GUEST[@]:1:last-1}" "root@172.31.253.1$((n + 1))" "$@"
}
# in_guest N SECONDS ACTION ARGS: native-suite-guest.sh for this run.
in_guest() {
	local n=$1 max=$2 action=$3 args
	shift 3
	args=$(safe_args "$action" "$FRUN" "$@") || exit 2
	FENCE_CALL=$max on "$n" "/bin/sh -s -- $args" <"$LAB/native-suite-guest.sh"
}
all_ssh() {
	local n
	for n in 0 1 2; do on "$n" true </dev/null 2>/dev/null || return 1; done
}
# start_guest replaces fence-window.sh's: all three, after Rocky and every guest
# are proven down, with the record that lets finish stop them.
start_guest() {
	if [ "$APPLY" = 0 ]; then
		say '+ f3: fence-host.sh rocky-down; fence-host.sh guests-down (both must pass)'
		say '+ vms.sh --approved-action start-lab; wait for the ssh of all three'
		return 0
	fi
	gone rocky 30 || { say 'STOP: Rocky is not proven down'; return 1; }
	cp "$E/rocky-down.txt" "$E/before-stop/"
	guests_gone 30 || { say 'STOP: a guest is not down'; return 1; }
	journal 'intent guest-started' || { say 'STOP: the start of the guests could not be noted: not started'; return 1; }
	"$LAB/vms.sh" --approved-action start-lab >"$E/start-lab.txt" 2>&1 || { tail -n 3 "$E/start-lab.txt"; return 1; }
	again "$GUEST_WAIT" all_ssh || { say "STOP: not every guest gives ssh after $GUEST_WAIT s"; return 1; }
	say 'the three guests run'
}
# had_rows: a part row-* of this run began, so a guest may have the pool hfsrow.
had_rows() { compgen -G "$E/parts/row-*" >/dev/null; }
# guest_quiet N: 0 if guest N may be told to shut down. Routes, processes and the second
# address end with it; the pool of a part row-* must be gone before.
guest_quiet() {
	local n=$1
	[ "$(vm_state_of "$E/guests.txt" "hfs-test$n")" != Stopped ] || return 0
	in_guest "$n" 300 undo >"$E/finish/undo-$n.txt" 2>&1 && return 0
	if had_rows; then
		in_guest "$n" 60 rows-gone >"$E/finish/rows-gone-$n.txt" 2>&1 || { say "NOTE guest $n: the undo inside it failed: $(reason "$E/finish/undo-$n.txt")"; return 1; }
	fi
	say "NOTE guest $n: the undo inside it failed: $(reason "$E/finish/undo-$n.txt"). Its stop ends what is left"
}
# guests_quiet: what the run did in the guests is taken back.
guests_quiet() {
	local n rc=0
	row_end
	for n in 0 1 2; do
		again "$([ "$rc" = 0 ] && echo "$RETRY" || echo 0)" guest_quiet "$n" || { rc=1; say "STOP: guest $n may still have the pool hfsrow, and with it it may never shut down"; }
	done
	[ "$rc" = 0 ] || say 'STOP: no guest is told to shut down, Rocky stays down. Runbook 02, "A pool that does not go", then finish --apply again'
	return "$rc"
}
# stop_guest replaces fence-window.sh's: ACPI only, and only guests of this run.
stop_guest() {
	local n round
	if [ "$APPLY" = 0 ]; then
		say '+ if this run started the guests: undo in each, vms.sh --approved-action stop-lab, then shutdown -p now inside them'
		return 0
	fi
	if guests_gone 0 >/dev/null; then return 0; fi
	again "$RETRY" guests_read || { say 'STOP: f3 gives no answer about the guests'; return 1; }
	if none_ours; then
		say 'every guest is Stopped and this run started none: nothing to stop'
		return 0
	fi
	journaled guest-started || { say 'STOP: a guest runs, but this run started none: left alone'; return 1; }
	guests_quiet || return 1
	for round in 1 2; do
		"$LAB/vms.sh" --approved-action stop-lab || say 'vms.sh stop-lab: failed, or not stopped in its bounded wait'
		if guests_gone 10; then return 0; fi
		say "round $round, second graceful way: shutdown -p now inside each guest"
		for n in 0 1 2; do on "$n" 'shutdown -p now' </dev/null || true; done
		if guests_gone "$GUEST_WAIT"; then return 0; fi
	done
	return 1
}

# guests_up: once a window: the guests run, are checked, and get the run's
# dataset, binaries, configuration and echo service.
guests_up() {
	local n
	[ "$UP" = 0 ] || return 0
	start_guest || return 1
	if [ "$APPLY" = 0 ]; then
		say '+ each guest: native-suite-guest.sh facts, setup; upload binaries and configuration; enable'
		UP=1
		return 0
	fi
	mkdir -p "$E/guests" "$E/parts"
	for n in 0 1 2; do
		in_guest "$n" 120 facts >"$E/guests/facts-$n.txt" 2>&1 || { say "STOP: guest $n: $(grep -E '^(BAD|REFUSED)' "$E/guests/facts-$n.txt")"; return 1; }
	done
	for n in 0 1 2; do
		in_guest "$n" 120 setup >"$E/guests/setup-$n.txt" 2>&1 || { say "STOP: guest $n: $(tail -n 1 "$E/guests/setup-$n.txt")"; return 1; }
		tar -cf - -C "$PRIV/conf/node$n" . | on "$n" "tar -xof - -C $ROOT/conf" || { say "STOP: guest $n did not take its configuration"; return 1; }
		FENCE_CALL=900 on "$n" "cat >$ROOT/bin/homelabfs.new" <"$PRIV/homelabfs.freebsd" && FENCE_CALL=900 on "$n" "cat >$ROOT/bin/hfs-native.new" <"$TOOL.freebsd" &&
			in_guest "$n" 120 enable "$(sha_of "$PRIV/homelabfs.freebsd")" "$(sha_of "$TOOL.freebsd")" || { say "STOP: guest $n did not take the binaries"; return 1; }
	done
	UP=1
}

# --- steps of a part ------------------------------------------------------------------

# reason FILE...: the first line that says what was wrong, else the last one.
reason() { { grep -hm 1 -E '^(BAD|REFUSED)' "$@" || tail -qn 1 "$@"; } 2>/dev/null | head -n 1 | cut -c 1-600; }
# answer RC WHAT: what a failed step means for the part. No answer is what ssh
# and timeout say; everything else came from the guest and is a fault.
answer() {
	case $1 in
	0) return 0 ;;
	124 | 137 | 255) OUTCOME=no-answer ;;
	*) OUTCOME=failed ;;
	esac
	BY="$2: $(reason "$D/last.err" "$D/last.out")"
	say "$OUTCOME: $BY"
	return 1
}
# act_in N SECONDS ACTION ARGS: one step in a guest; a dry run prints it.
act_in() {
	local n=$1 max=$2 rc=0
	shift 2
	if [ "$APPLY" = 0 ]; then
		say "+ guest $n: $*"
		return 0
	fi
	echo "== $(stamp) guest $n: $*" >>"$D/steps.log"
	in_guest "$n" "$max" "$@" >"$D/last.out" 2>"$D/last.err" || rc=$?
	cat "$D/last.out" "$D/last.err" >>"$D/steps.log"
	answer "$rc" "guest $n, $*"
}
native() { # native N COMMAND ARGS, within 5 minutes
	local n=$1
	shift
	act_in "$n" 300 tool "$@"
}
each() { # each COMMAND ARGS, on all three
	local n
	for n in 0 1 2; do native "$n" "$@" || return 1; done
}
stage() { each stage -part "$C" -name "$1"; }
nap() {
	if [ "$APPLY" = 1 ]; then sleep "$1"; else say "+ wait $1 s"; fi
}
awaits() { act_in "$1" $((SOON + 60)) tool wait -part "$C" -want "$2" -within "${SOON}s"; } # awaits N WHAT
all_well() {
	local n
	for n in 0 1 2; do awaits "$n" delivered && awaits "$n" ready || return 1; done
}
fresh() { # fresh FRAMES: the part's own daemon state, with one seeded journal each
	each prepare -part "$C" || return 1
	[ "$1" = 0 ] || each seed -part "$C" -frames "$1"
}
begin() { # begin N...: start these daemons; A is node 0, B node 1
	local n
	for n; do
		native "$n" start -part "$C" -name daemon && native "$n" incarnation -part "$C" -within 60s || return 1
		if [ "$APPLY" = 0 ]; then INC_A=OF-A INC_B=OF-B; continue; fi
		case $n in 0) INC_A=$(cat "$D/last.out") ;; 1) INC_B=$(cat "$D/last.out") ;; esac
	done
}
authority() { # authority N...: the one that names A's and B's running daemons
	local n
	for n; do native "$n" install -part "$C" -a 0 -b 1 -incarnation-a "$INC_A" -incarnation-b "$INC_B" || return 1; done
}
# halt: a stage of its own, since READY ends with the first daemon that stops.
halt() { stage ending && each end -name daemon; }
cut_ab() { act_in "$1" 60 cut "$2" && act_in "$2" 60 cut "$1"; }
heal_ab() { act_in "$1" 60 heal "$2" && act_in "$2" 60 heal "$1"; }
reach_ab() { native "$1" reach -part "$C" -peer "$2" && native "$2" reach -part "$C" -peer "$1"; }
apart_ab() { native "$1" reach -part "$C" -peer "$2" -no && native "$2" reach -part "$C" -peer "$1" -no; }

# --- the parts ---------------------------------------------------------------------------
# A stage begins after its fault is there and before it is taken away, so that
# the whole stage shows the fault. The judge (internal/nativesuite/judge.go) reads
# what the guests recorded in each stage; the waits here only pace the run.

part_routes() {
	each start -name echo && stage open && reach_ab 0 1 || return 1
	native 0 start -part "$C" -name stream -peer 1 && nap 5 || return 1
	cut_ab 0 1 && stage cut && apart_ab 0 1 && nap 15 || return 1
	stage healed && heal_ab 0 1 && reach_ab 0 1 && nap 3 && native 0 end -name stream
}

leader() {
	if [ "$APPLY" = 0 ]; then echo 0; else python3 -c 'import json,sys; n=json.load(open(sys.argv[1]))["leader"]; print(n); sys.exit(n < 0)' "$D/last.out"; fi
}
part_etcd() {
	local first second
	stage etcd && each start -name etcd || return 1
	native 0 etcd-check -part "$C" -name three -within 90s || return 1
	first=$(leader) || { OUTCOME=failed BY='etcd names no leader'; return 1; }
	second=$(((first + 1) % 3))
	native "$first" signal -name etcd -want KILL && native 0 etcd-check -part "$C" -name leader-killed -within 60s || return 1
	native "$second" signal -name etcd -want KILL && native 0 etcd-check -part "$C" -name two-killed -no || return 1
	native "$first" start -name etcd && native "$second" start -name etcd && native 0 etcd-check -part "$C" -name healed -within 90s
}

part_sessions() {
	local n
	fresh 0 && begin 0 1 2 && stage no-authority && nap 5 || return 1
	stage ready && authority 0 1 2 || return 1
	for n in 0 1 2; do awaits "$n" ready || return 1; done
	nap 3
	halt
}

part_delivery() {
	fresh "$FRAMES" && stage first && begin 0 1 2 && authority 0 1 2 && all_well && halt || return 1
	stage second && begin 0 1 2 && authority 0 1 2 && all_well && halt
}

part_catch_up() {
	fresh $((5 * FRAMES)) && stage without-C && begin 0 1 && authority 0 1 && awaits 0 owes-2 && awaits 1 owes-2 || return 1
	stage with-C && begin 2 && authority 2 && all_well && halt
}

part_partition() {
	fresh "$FRAMES" && cut_ab 0 2 && stage apart && apart_ab 0 2 || return 1
	begin 0 1 2 && authority 0 1 2 && awaits 0 owes-2 && awaits 2 owes-0 && awaits 1 delivered || return 1
	stage joined && heal_ab 0 2 && reach_ab 0 2 && all_well || return 1
	cut_ab 0 2 && stage cut-again && apart_ab 0 2 && nap "$HOLD" && awaits 2 unready || return 1
	stage healed && heal_ab 0 2 && reach_ab 0 2 && all_well && halt
}

part_kill() {
	fresh $((5 * FRAMES)) && stage whole && begin 0 1 2 && authority 0 1 2 && awaits 1 ready || return 1
	stage killed && native 1 signal -name daemon -want KILL && stage without-B && nap 10 && halt || return 1
	stage again && begin 0 1 2 && authority 0 1 2 && all_well && halt
}

part_pause() {
	fresh "$FRAMES" && stage running && begin 0 1 2 && authority 0 1 2 && all_well || return 1
	stage paused && native 0 signal -name daemon -want STOP && nap "$HOLD" && awaits 1 unready && awaits 2 unready || return 1
	stage resumed && native 0 signal -name daemon -want CONT && all_well && halt
}

# --- the parts row-* ------------------------------------------------------------------------

# row_way: the program by which the test reaches a guest, in the place of tools/cloud/vm.sh.
row_way() { echo "$LAB/native-suite-way.sh"; }
# row_end: whatever is left of the test on this machine, its ssh calls too. They are one
# session. A driver that died left the number in the evidence.
row_end() {
	local s=${ROW_SESSION:-$(cat "$E/row-session" 2>/dev/null)} i p ours
	[[ $s =~ ^[1-9][0-9]*$ ]] || return 0
	# A signal can come before the child has its own session.
	if [ "$(ps -o ppid= -p "$s" | tr -d ' ')" = "$$" ]; then kill -TERM "$s" 2>/dev/null; fi
	# By its environment: the number could be another session's by now.
	for i in 1 2 3 4 5 6 7 8 9 10 KILL; do
		ours=0
		for p in $(pgrep -s "$s"); do if grep -zqsx "HFS_ROWS_RUN=$FRUN" "/proc/$p/environ"; then ours=1; fi; done
		[ "$ours" = 1 ] || break
		if [ "$i" = KILL ]; then pkill -KILL -s "$s"; else pkill -TERM -s "$s"; sleep 1; fi
	done
	ROW_SESSION=''
	rm -f "$E/row-session"
}
# row_room: f3 has room for one more part. Its three files do not shrink f3's again.
row_room() {
	local rc=0
	echo "== $(stamp) f3: room" >>"$D/steps.log"
	f3_tool native-suite-host.sh room >"$D/last.out" 2>"$D/last.err" || rc=$?
	cat "$D/last.out" "$D/last.err" >>"$D/steps.log"
	answer "$rc" 'f3, room for one more part'
}
part_row() {
	local test n rc=0
	test=$(row_test "$C")
	[ "$APPLY" = 0 ] || row_room || return 1
	for n in 0 1 2; do act_in "$n" 120 rows-facts && act_in "$n" 120 rows-on "$C" || return 1; done
	if [ "$APPLY" = 0 ]; then
		say "+ this machine: $test on the three guests, at most $ROW_MAX s; then each guest: rows-off"
		return 0
	fi
	say "$test runs, at most $ROW_MAX s: $D/test.log"
	(
		cd "$REPO/internal/daemoncli" || exit 2
		# Whatever outlives this driver may hold neither its lock nor its output.
		exec 8>&-
		[ -z "${LOCK_FD-}" ] || exec {LOCK_FD}>&-
		exec setsid env HFS_ROWS_RUN="$FRUN" HFS_ROWS_WAY="$(row_way)" HFS_ROWS_BUILT="$PRIV/rows" HFS_ROWS_LOGS="$ROOT/parts/$C" TMPDIR="$PRIV/rows/tmp" \
			HFS_M1_VMS='hfs-test0 hfs-test1 hfs-test2' "$PRIV/rows/rows.test" -test.v -test.count=1 -test.timeout "${ROW_MAX}s" -test.run "^$test\$" </dev/null
	) >"$D/test.log" 2>&1 &
	ROW_SESSION=$!
	echo "$ROW_SESSION" >"$E/row-session"
	wait "$ROW_SESSION" || rc=$?
	row_end
	# It goes into a public repository, as the log of this driver does.
	sed -i "s#$HOME/#$TILDE#g" "$D/test.log"
	[ "$rc" != 0 ] || return 0
	# The last thing it said before its clean-up showed the daemons' logs.
	OUTCOME=failed BY="$test ended with $rc: $(sed -n '/ daemon [0-2] on hfs-test/q;p' "$D/test.log" | grep -E '^ +[a-z0-9_]+\.go:[0-9]+: |^panic: ' | tail -n 1 | cut -c 1-400)"
	all_ssh || OUTCOME=no-answer
	return 1
}

# after_part: whatever happened, take the faults back, end the daemons, read the
# disks and fetch the record. What a failed part left stays, in its own folder of
# the guest and in a snapshot. A lost answer here is only a missing record.
after_part() {
	local n p was=$OUTCOME by=$BY
	case $C in
	row-*)
		for n in 0 1 2; do
			act_in "$n" 300 rows-off || DIRTY="$DIRTY $n"
			fetch "$n" "$C" || say "NOTE guest $n: no record of part $C"
		done 2>>"$D/after.log"
		OUTCOME=$was BY=$by # what the test showed, whatever the clean-up said
		return 0
		;;
	esac
	for n in 0 1 2; do
		for p in 0 1 2; do [ "$p" = "$n" ] || in_guest "$n" 60 heal "$p"; done
		in_guest "$n" 60 tool signal -name daemon -want CONT
		for p in stream daemon observe; do in_guest "$n" 150 tool end -name "$p"; done
		case $C in routes | etcd) ;; *) in_guest "$n" 300 tool inspect -part "$C" ;; esac
	done >>"$D/after.log" 2>&1
	for n in 0 1 2; do
		fetch "$n" "$C" || say "NOTE guest $n: no record of part $C"
		fetch "$n" services || say "NOTE guest $n: no record of its services"
	done 2>>"$D/after.log"
}
fetch() {
	local to=$E/parts/$2/node$1
	mkdir -p "$to.new"
	in_guest "$1" 300 keep "$2" </dev/null >"$to.tar" && tar -xf "$to.tar" --no-same-owner --strip-components=1 -C "$to.new" || return 1
	rm -f "$to.tar"
	[ ! -d "$to" ] || rm -r "$to"
	mv "$to.new" "$to"
}
judged() { (cd "$E" && "$TOOL" judge "$@" .); } # no local path in the evidence
# verdict: every part of this window once more, over the whole record, into verdict.txt. A
# part that held can fail here: etcd outlives its part, and its record is fetched after
# each later one. Returns 0 if all held, 1 if one failed, else 4.
verdict() {
	local c rc=0
	: >"$E/verdict.txt"
	for c in ${SOME:-all}; do
		if [ "$c" = all ]; then judged; else judged -part "$c"; fi >>"$E/verdict.txt" 2>&1
		case $? in 0) ;; 1) rc=1 ;; *) [ "$rc" = 1 ] || rc=4 ;; esac
	done
	return "$rc"
}

part_of_suite() { case $C in row-*) part_row ;; *) "part_${C//-/_}" ;; esac; }
run_case() {
	local rc=0
	C=$1 D=$E/parts/$1
	say "== part $C"
	guests_up || return 1
	if [ "$APPLY" = 0 ]; then
		part_of_suite
		return
	fi
	[ $(($(now) - STOPPED_AT)) -lt "$LIMIT" ] || { say "STOP: $LIMIT s since Rocky stopped; no new part"; return 1; }
	if [ "$C" = partition ] && ! judged -part routes >/dev/null; then
		say 'part partition is NOT RUN: a blackhole route is not shown to cut an open connection here'
		return 0
	fi
	mkdir "$D" || return 1
	OUTCOME=complete BY=''
	part_of_suite || [ "$OUTCOME" != complete ] || OUTCOME=failed
	after_part
	python3 -c 'import json,sys; json.dump({"outcome": sys.argv[1], "why": sys.argv[2]}, open(sys.argv[3], "w"))' "$OUTCOME" "$BY" "$D/part.json"
	judged -part "$C" >"$D/verdict.txt" 2>&1 || rc=$?
	say "$(cat "$D/verdict.txt")"
	if [ "$rc" = 0 ] && [ "$OUTCOME" = complete ]; then
		mark "$C" passed
		[ -z "$DIRTY" ] || { say "STOP: no further part: the pool of $C is not proven gone in guest$DIRTY"; return 1; }
		return 0
	fi
	mark "$C" failed
	BROKEN="$BROKEN $C"
	# Each part has its own daemon state, so the next one can still tell
	# something, but not without etcd, without sessions or without an answer.
	[ -z "$DIRTY" ] || { say "STOP: no further part: the pool of $C is not proven gone in guest$DIRTY"; return 1; }
	case $C$OUTCOME in etcd* | sessions* | *no-answer) say "STOP: no further part after $C"; return 1 ;; esac
}

# --- the window ---------------------------------------------------------------------------------

eval "base_$(declare -f fence_window)"
fence_window() {
	local rc=0
	base_fence_window || rc=1
	[ "$APPLY" = 1 ] && [ -d "$E/parts" ] || return "$rc"
	verdict || rc=1
	say "$(cat "$E/verdict.txt")"
	[ -z "$BROKEN" ] || { say "not held:$BROKEN"; rc=1; }
	return "$rc"
}

if [ "${BASH_SOURCE[0]}" = "$0" ]; then
	if [ "${1-}" = judge ]; then
		shift
		dir=$(mktemp -d) && trap 'rm -r "$dir"' EXIT
		# Not `go run`: it would turn every exit status into 1.
		go -C "$REPO" build -o "$dir/hfs-native" ./cmd/hfs-native || exit 2
		"$dir/hfs-native" judge "$@"
		exit
	fi
	fence_main "$@"
fi
