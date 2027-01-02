#!/bin/bash
# security-suite.sh [--parts A,B] [--out DIR]: parts of SEC01, SEC03, SEC09 and SEC10 on three
# FreeBSD VMs of this machine, with real daemons on real WireGuard addresses
# (docs/lab/Security-suite.md). The steps of a part, the supervisor and the judge are those of the
# native suite; tools/cloud/security-guest.sh is the VM's side.
#
# It is no lab run: the VMs share one host, are emulated without KVM, and the mesh, the
# outsider and the backup are made here. HELD is never a PASS of a row.
#
# Parts: mesh outsiders tunnel-loss routes-moved stateful stateful-six interface-key locked-key replay family-six. mesh always runs.
# Files, VMs, ports, lock and exit status as for tools/cloud/native-suite.sh; the evidence is in
# HFS_VMS/security-suite/RUN, the run's keys beside it in RUN.private, and each run leaves its
# dataset hfsdata0/sec-DATE-rN on every VM. A FINDING in the verdict is a weakness of the
# host's setting that the part shows and that no part counts as a fault.
set -euo pipefail
TOP=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
readonly TOP VM=$TOP/tools/cloud/vm.sh VMS_DIR=${HFS_VMS:-$HOME/hfs-vms}
export HFS_NATIVE_SOON=${HFS_NATIVE_SOON:-300} HFS_NATIVE_LIMIT=${HFS_NATIVE_LIMIT:-28800} HFS_NATIVE_FRAMES=${HFS_NATIVE_FRAMES:-200}
readonly ALL=(mesh outsiders tunnel-loss routes-moved stateful stateful-six interface-key locked-key replay family-six)
PARTS_ONLY='' OUT=''
# shellcheck source=tools/cloud/suite-vms.sh
source "$TOP/tools/cloud/suite-vms.sh"

while [ $# -gt 0 ]; do
	case $1 in
	--parts | --out) [ $# -ge 2 ] || { echo "$1 needs a value" >&2; exit 2; } ;;&
	--parts) PARTS_ONLY=,$2, ;;
	--out) OUT=$2 ;;
	*) sed -n '2,/^set /p' "$0" | grep '^#' >&2; exit 2 ;;
	esac
	shift 2
done
for p in ${PARTS_ONLY//,/ }; do [[ " ${ALL[*]} " == *" $p "* ]] || { echo "no part $p: ${ALL[*]}" >&2; exit 2; }; done

free_run() {
	local day n g used
	day=$(date -u +%Y%m%d)
	used=$(for g in 0 1 2; do "$VM" ssh "n$g" 'zfs list -H -o name -r -d 1 hfsdata0' </dev/null; done)
	for n in {1..99}; do
		if ! grep -qx "hfsdata0/sec-$day-r$n" <<<"$used" && [ ! -e "$VMS_DIR/security-suite/security-suite-$day-r$n.private" ]; then
			echo "security-suite-$day-r$n"
			return 0
		fi
	done
	echo 'no free run number today' >&2
	return 1
}

vms_locked
vms_up
mkdir -p "$VMS_DIR/security-suite"
RUN_NAME_HERE=$(free_run)
OUT=${OUT:-$VMS_DIR/security-suite/$RUN_NAME_HERE}
readonly OUT RUN_NAME_HERE KEEP=$VMS_DIR/security-suite/$RUN_NAME_HERE.private
(umask 077 && mkdir "$KEEP")
build "$KEEP"

# --- the native suite's driver, and what replaces its lab ----------------------------------------
# From here on its own rules on errors hold: every step's status is looked at.
set +e
# shellcheck source=tools/lab/native-suite-window.sh
source "$TOP/tools/lab/native-suite-window.sh"
# shellcheck disable=SC2034 # the driver's variables
FRUN=$RUN_NAME_HERE E=$OUT PRIV=$KEEP TOOL=$KEEP/hfs-native ROOT=/sec-${RUN_NAME_HERE#security-suite-} APPLY=1 SOME='' CASES=()
for p in "${ALL[@]}"; do
	if [ -z "$PARTS_ONLY" ] || [ "$p" = mesh ] || [[ $PARTS_ONLY == *",$p,"* ]]; then CASES+=("$p"); fi
done
# The verdict names each part once more; the rows are only told over all of them.
[ "${#CASES[@]}" = "${#ALL[@]}" ] || SOME="${CASES[*]}"

on() { on_n "$@"; }
in_guest() {
	local n=$1 max=$2 action=$3 args
	shift 3
	args=$(safe_args "$action" "$FRUN" "$@") || exit 2
	FENCE_CALL=$max on "$n" "/bin/sh -s -- $args" <"$TOP/tools/cloud/security-guest.sh"
}
judged() { (cd "$E" && "$TOOL" judge -tunnel "$@" .); }
act() { # act N ACTION ARGS, within 5 minutes
	local n=$1
	shift
	act_in "$n" 300 "$@"
}
all() { # all ACTION ARGS, on all three
	local n
	for n in 0 1 2; do act "$n" "$@" || return 1; done
}
tap() { act "$1" tool knock -part "$C" -name "$2" -from "$3" -to "$4" -peer "$5" ${6:+-incarnation "$6"}; } # N LABEL FROM TO CLAIM [INCARNATION]
out() { act 2 jail knock -part "$C" -name "$1" -from "$2" -to "$3" -peer "$4" ${5:+-incarnation "$5"}; }    # LABEL FROM TO CLAIM [INCARNATION]

guests_up() {
	local n g=$E/guests keys=()
	[ "$UP" = 0 ] || return 0
	mkdir -p "$g"
	for n in 0 1 2; do
		on "$n" "! pgrep -l 'homelabfs|hfs-native' && { ifconfig vtnet1 | grep -q 'inet 172.31.253.1$((n + 1)) ' || ifconfig vtnet1 inet 172.31.253.1$((n + 1))/24 alias; }" </dev/null ||
			{ say "STOP: n$n has a daemon of another run, or no private wire"; return 1; }
		in_guest "$n" 120 setup >"$g/setup-$n.txt" 2>"$g/setup-$n.err" || { say "STOP: n$n: $(tail -n 1 "$g/setup-$n.err")"; return 1; }
		tar -cf - -C "$PRIV/conf/node$n" . | on "$n" "tar -xof - -C $ROOT/conf" || { say "STOP: n$n did not take its configuration"; return 1; }
		FENCE_CALL=900 on "$n" "cat >$ROOT/bin/homelabfs.new" <"$PRIV/homelabfs.freebsd" && FENCE_CALL=900 on "$n" "cat >$ROOT/bin/hfs-native.new" <"$TOOL.freebsd" &&
			in_guest "$n" 120 enable "$(sha_of "$PRIV/homelabfs.freebsd")" "$(sha_of "$TOOL.freebsd")" || { say "STOP: n$n did not take the binaries"; return 1; }
	done
	mapfile -t keys < <(cat "$g"/setup-[012].txt) # public ones: n0, n1, n2, outsider
	[ "${#keys[@]}" = 4 ] || { say 'STOP: not every node made its key'; return 1; }
	for n in 0 1 2; do in_guest "$n" 120 mesh "${keys[@]}" >"$g/mesh-$n.txt" 2>&1 || { say "STOP: n$n: $(tail -n 1 "$g/mesh-$n.txt")"; return 1; }; done
	in_guest 2 120 outsider "${keys[0]}" "${keys[1]}" >"$g/outsider.txt" 2>&1 || { say "STOP: the outsider: $(tail -n 1 "$g/outsider.txt")"; return 1; }
	UP=1
}

readonly TOLD=15 # a refusal is in the daemon's log within 10 s, and has to be there before the stage ends
# --- the parts ----------------------------------------------------------------------------------------
# As in the driver: a stage begins after its fault is there and before it is taken away.
# internal/nativesuite/security.go judges what the VMs recorded.

all_reach() {
	stage tunnel && reach_ab 0 1 && reach_ab 0 2 && reach_ab 1 2
}
part_mesh() {
	stage setup && all guard off && each start -name etcd && each start -name echo || return 1
	native 0 etcd-check -part "$C" -name three -within 120s && all_reach
}

# n2's daemon does not run: every outsider says that it is n2, or n1, which runs, in its present lifetime.
part_outsiders() {
	all guard off && fresh "$FRAMES" && begin 0 1 && authority 0 1 && awaits 0 owes-2 && awaits 1 owes-2 || return 1
	stage outside && act 0 listen "$C" && act 1 listen "$C" || return 1
	tap 1 lan 172.31.253.12 172.31.253.11 2 && tap 1 wire "$("$VM" address n1)" "$("$VM" address n0)" 2 && tap 0 uplink 10.0.2.15 10.0.2.15 2 || return 1
	tap 1 lan-into-tunnel 172.31.253.12 10.78.0.1 2 && tap 2 other-family fd78::3 fd78::1 2 || return 1
	out mesh-peer 10.78.0.9 10.78.0.1 2 && out borrowed-address 10.78.0.3 10.78.0.1 2 || return 1
	act 2 via host && out forwarded 172.31.254.2 10.78.0.1 2 && act 2 nat && out natted-as-other 172.31.254.2 10.78.0.1 1 "$INC_B" || return 1
	tap 2 twin 10.78.0.3 10.78.0.1 1 "$INC_B" && nap 35 || return 1
	stage inside && tap 2 control 10.78.0.3 10.78.0.1 2 && out natted-as-router 172.31.254.2 10.78.0.1 2 || return 1
	act 2 via tunnel && act 2 guard off && halt
}

part_tunnel_loss() {
	all guard on && fresh "$FRAMES" && stage control || return 1
	act 1 watch control && tap 1 clear-control 172.31.253.12 172.31.253.11 2 && act 1 unwatch "$C" control || return 1
	act 0 watch part && act 1 watch part && act 1 tunnel down && stage down || return 1
	begin 0 1 2 && authority 0 1 2 && awaits 0 owes-1 && awaits 2 owes-1 && awaits 1 unready && all listen "$C" || return 1
	stage up && act 1 tunnel up && all_well || return 1
	act 1 tunnel gone && stage lost && nap "$HOLD" && awaits 1 unready && act 1 listen "$C" || return 1
	stage back && act 1 tunnel again && all_well && act 0 unwatch "$C" part && act 1 unwatch "$C" part || return 1
	# The same without the filter: what a dead tunnel lets out through the default route.
	all guard off && act 0 watch bare && act 1 watch bare && act 1 tunnel gone && stage bare && nap 45 || return 1
	act 0 unwatch "$C" bare && act 1 unwatch "$C" bare && all guard on && stage after && act 1 tunnel again && all_well && halt
}

detours() { act 0 detour "$1" 1 && act 1 detour "$1" 0 && act 2 detour "$1" 0; }
part_routes_moved() {
	all guard off && fresh "$FRAMES" && stage before && begin 0 1 2 && authority 0 1 2 && all_well || return 1
	act 0 watch open && act 1 watch open && detours on && act 2 via host && stage open && nap 45 || return 1
	out plain-open 172.31.254.2 10.78.0.1 2 && out spoofed-open 10.78.0.2 10.78.0.1 2 && nap "$TOLD" && act 0 unwatch "$C" open && act 1 unwatch "$C" open || return 1
	stage between && detours off && all strong 1 && all_well && act 0 watch strong && act 1 watch strong && detours on && stage strong && nap 45 || return 1
	act 0 unwatch "$C" strong && act 1 unwatch "$C" strong && all strong 0 || return 1
	all guard on && nap 5 && act 0 watch guarded && act 1 watch guarded && stage guarded && nap "$HOLD" && awaits 1 unready || return 1
	out plain-guarded 172.31.254.2 10.78.0.1 2 && out spoofed-guarded 10.78.0.2 10.78.0.1 2 && act 0 unwatch "$C" guarded && act 1 unwatch "$C" guarded || return 1
	stage home && detours off && act 2 via tunnel && all_well && halt
}

# The host's other rules keep state, as f3's do (docs/lab/Runbooks/05-mesh.md). With the block lines alone (the control) an
# open connection leaves wg0; with the runbook's pass lines, or with the host's own rules bound to wg0, nothing does.
part_stateful() {
	all guard off && fresh 0 && kept 1 blocks && kept 2 lines && kept 3 narrow && all guard off
}
# The same over IPv6, in a part of its own: a daemon's answer lists only so many copies, and each start adds a journal.
part_stateful_six() {
	all guard off && all wire6 on && all family 6 && fresh 0 && kept 1 blocks 6 && kept 2 lines 6 && kept 3 narrow 6 && all wire6 off && all guard off
}
# kept NUMBER RULES [6]: the daemons start behind the rules. While n1 sends n0 its frames (without them an open connection may
# carry nothing) the routes between the two move; once all is well again, wg0 of n1 goes.
kept() {
	local l=$2 six=("${@:3}")
	all guard "$2" && each seed -part "$C" -number "$1" -frames $((5 * FRAMES)) && act 0 watch "$l-moved" && act 1 watch "$l-moved" || return 1
	stage "$l" && begin 0 1 2 && authority 0 1 2 && stage "$l-moved" && awaits 1 under-way-0 || return 1
	act 1 since "$C" "$l-moved" detour on 0 "${six[@]}" && act 0 detour on 1 "${six[@]}" && kept_hold "$2" || return 1
	# The way back is watched too.
	stage "$l-moved-back" && act 0 detour off 1 "${six[@]}" && act 1 detour off 0 "${six[@]}" && all_well && all states "$C" "$l-moved-back" || return 1
	act 0 unwatch "$C" "$l-moved" && act 1 unwatch "$C" "$l-moved" || return 1
	act 0 watch "$l-gone" && act 1 watch "$l-gone" && act 1 tunnel gone && stage "$l-gone" && kept_hold "$2" || return 1
	stage "$l-gone-back" && act 1 tunnel again && all_well && all states "$C" "$l-gone-back" && act 0 unwatch "$C" "$l-gone" && act 1 unwatch "$C" "$l-gone" && halt
}
kept_hold() { # RULES: the control only has to leak
	if [ "$1" = blocks ]; then nap 30; else nap 45 && awaits 0 unready && awaits 1 unready; fi
}

# The daemons keep to wg0 by themselves (all_origin_replication_interface), and no filter is on. They act at once,
# so a stage in which the way goes begins before that.
part_interface_key() {
	all guard off && each prepare -part "$C" -interface wg0 && stage missing || return 1
	act 1 tunnel down && native 1 start -part "$C" -name keyless && act 1 refused "$C" down && act 1 tunnel gone || return 1
	native 1 start -part "$C" -name keyless && act 1 refused "$C" gone && act 1 tunnel again || return 1
	each seed -part "$C" -frames "$FRAMES" && stage start && begin 0 1 2 && authority 0 1 2 && all_well && stage healthy && nap "$HOLD" || return 1
	all watch gone && loses gone && all watch moved && loses moved && halt || return 1
	# Once more while n1 sends n0 its frames.
	loaded 2 busy-gone && loaded 3 busy-moved || return 1
	stage start-six && all family 6 && begin 0 1 2 && authority 0 1 2 && all_well && act 0 listen "$C" && stage six && nap "$HOLD" && halt
}
loaded() { # NUMBER LABEL
	each seed -part "$C" -number "$1" -frames $((5 * FRAMES)) && all watch "$2" && stage "begin-$2" && begin 0 1 2 && authority 0 1 2 && loses "$2" && halt
}
loses() { # LABEL: wg0 of n1 is destroyed (gone), or the routes to n0 and n1 go over the private wire (moved); then it is repaired
	local n
	stage "$1" || return 1
	case $1 in busy*) awaits 1 under-way-0 || return 1 ;; esac
	# Of n0 and n1 the first to lose its way ends their connections: once it is n0, once n1.
	case $1 in
	*gone) act 1 since "$C" "$1" tunnel gone ;;
	busy-moved) act 1 since "$C" "$1" detour on 0 && act 0 since "$C" "$1" detour on 1 && act 2 since "$C" "$1" detour on 0 ;;
	*) act 0 since "$C" "$1" detour on 1 && act 1 since "$C" "$1" detour on 0 && act 2 since "$C" "$1" detour on 0 ;;
	esac && nap "$HOLD" && awaits 0 unready && awaits 1 unready && stage "$1-back" || return 1
	case $1 in *gone) act 1 tunnel again ;; *) detours off ;; esac && all_well || return 1
	# A probe without data on each card shows that tcpdump saw to the end what goes in clear.
	for n in 0 1 2; do
		tap "$n" "probe-$1" "172.31.253.1$((n + 1))" "172.31.253.1$(((n + 1) % 3 + 1))" 2 && tap "$n" "probe-$1" 10.0.2.15 10.0.2.2 2 && act "$n" leaks "$C" "$1" || return 1
	done
}

part_locked_key() {
	all guard on && fresh "$FRAMES" && act 0 crypt make "$C" && stage first && begin 0 1 2 && authority 0 1 2 && all_well && halt || return 1
	stage locked && act 0 crypt lock "$C" && native 0 start -part "$C" -name keyless && act 0 crypt look "$C" empty || return 1
	act 0 crypt nodir "$C" && native 0 start -part "$C" -name keyless && act 0 crypt look "$C" nodir || return 1
	stage unlocked && act 0 crypt unlock "$C" && begin 0 1 2 && authority 0 1 2 && all_well && halt || return 1
	stage backup && act 0 crypt send "$C" && carry && act 2 crypt wrong "$C" && act 2 crypt restore "$C"
}
# carry: the backup, node 0's configuration and the key kept offline, each on its own way to n2.
carry() {
	echo "== $(stamp) the raw backup and the key go to n2" >>"$D/steps.log"
	{
		in_guest 0 600 crypt stream "$C" >"$PRIV/backup" && FENCE_CALL=600 on 2 "zfs receive -u hfsdata0/sec-${FRUN#security-suite-}/restored" <"$PRIV/backup" &&
			in_guest 0 60 crypt key "$C" >"$PRIV/crypt.key" && on 2 "umask 077; cat >$ROOT/run/offline.key" <"$PRIV/crypt.key" &&
			on 2 "mkdir -p $ROOT/restored/conf" </dev/null && tar -cf - -C "$PRIV/conf/node0" . | on 2 "tar -xof - -C $ROOT/restored/conf"
	} >"$D/last.out" 2>"$D/last.err"
	answer $? 'the way of the backup'
}

part_replay() {
	local old
	all guard on && fresh "$FRAMES" && stage first && begin 0 1 2 && authority 0 1 2 && all_well && halt && act 1 snap && old=$INC_B || return 1
	stage second && begin 0 1 2 && authority 0 1 2 && all_well || return 1
	stage between && native 1 end -name daemon && tap 1 control 10.78.0.2 10.78.0.1 1 "$INC_B" && act 1 rollback || return 1
	stage replayed && tap 1 old-lifetime 10.78.0.2 10.78.0.1 1 "$old" && nap "$TOLD" || return 1
	stage restarted && native 1 start -part "$C" -name daemon -no && nap "$HOLD" && halt || return 1
	stage again && begin 0 1 2 && authority 0 1 2 && all_well && halt
}

part_family_six() {
	all guard on && all family 6 && each end -name echo && each start -name echo && all_reach || return 1
	fresh "$FRAMES" && begin 0 1 && authority 0 1 && awaits 0 owes-2 && act 0 listen "$C" && stage outside || return 1
	tap 2 other-family 10.78.0.3 10.78.0.1 2 && tap 2 twin fd78::3 fd78::1 1 "$INC_B" || return 1
	out mesh-peer fd78::9 fd78::1 2 && out borrowed-address fd78::3 fd78::1 2 && nap "$TOLD" || return 1
	stage inside && begin 2 && authority 2 && all_well && halt || return 1
	# The control comes last: n0 keeps to the first lifetime of n2 that it sees.
	stage control && begin 0 1 && authority 0 1 && awaits 1 ready && tap 2 control fd78::3 fd78::1 2 && halt
}

after_part() {
	local n p
	for n in 0 1 2; do
		for p in daemon observe; do in_guest "$n" 150 tool end -name "$p"; done
		case $C in mesh) ;; *) in_guest "$n" 300 tool inspect -part "$C" ;; esac
		case $C in family-six | interface-key | stateful-six) in_guest "$n" 60 family 4 ;; esac
	done >>"$D/after.log" 2>&1
	for n in 0 1 2; do
		fetch "$n" "$C" || say "NOTE n$n: no record of part $C"
		fetch "$n" services || say "NOTE n$n: no record of its services"
	done 2>>"$D/after.log"
}

on_end() {
	local rc=$? n
	trap '' INT TERM HUP
	for n in 0 1 2; do
		in_guest "$n" 300 undo >"$E/undo-$n.txt" 2>&1 || { say "NOTE n$n: the undo failed: $(tail -n 1 "$E/undo-$n.txt")"; [ "$rc" != 0 ] || rc=3; }
	done
	exit "$rc"
}

suite() {
	local c rc
	mkdir -p "$E/parts"
	"$TOOL" make -tunnel -run "$FRUN" -out "$PRIV/conf" -homelabfs "$PRIV/homelabfs" || exit 2
	cp "$PRIV/conf/topology.json" "$E/"
	git -C "$TOP" rev-parse HEAD >"$E/commit"
	trap on_end EXIT
	trap 'exit 130' INT TERM HUP
	STOPPED_AT=$(now)
	for c in "${CASES[@]}"; do
		run_case "$c" || break
		# A part that stopped half way leaves its network behind, and without the mesh nothing means anything.
		if [[ " $BROKEN " == *" $c "* ]] && { [ "$OUTCOME" != complete ] || [ "$c" = mesh ]; }; then say "STOP: no further part after $c"; break; fi
	done
	verdict
	rc=$?
	say "== verdicts of $FRUN, on VMs, not on the lab"
	say "$(cat "$E/verdict.txt")"
	say "evidence: $E"
	exit "$rc"
}
suite
