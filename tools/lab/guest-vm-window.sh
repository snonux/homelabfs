#!/bin/bash
# guest-vm-window.sh (task qc5): the workstation driver that measures the open
# conditions for guestVMReleased. docs/lab/Guest-vm-window.md binds; read it first.
#
#   guest-vm-window.sh plan      --run RUN --bin DIR          (DIR: the three test binaries)
#   guest-vm-window.sh facts     --run RUN [--no-target REASON] (read-only; --no-target: fence-window.sh)
#   guest-vm-window.sh install   --run RUN [--apply]          (the canary; Rocky runs on)
#   guest-vm-window.sh window    --run RUN [--apply]
#   guest-vm-window.sh finish    --run RUN [--apply]          (repeatable)
#   guest-vm-window.sh finish    --run RUN --close-by-hand REASON [--apply] (a debt that finish cannot end; Rocky runs)
#   guest-vm-window.sh uninstall --run RUN [--reviewed] [--apply]
#   guest-vm-window.sh owed                                   (which run may have left Rocky down; read-only)
#
# RUN is guest-vm-YYYYMMDD-rN. --evidence DIR and --private DIR replace
# docs/lab/results/YYYYMMDD-guest-vm-rN and $HOME/hfs-RUN (the binaries).
# Log, lock, Rocky's stop and start, hfs-test0's start and stop, `finish` and
# the exit codes are fence-window.sh's, sourced unchanged: 0 passed, 1 STOP, 2
# refused, 3 a dry run. Never all three guests, never a guest beside Rocky.
# shellcheck disable=SC2034 # fence-window.sh and nfs7-window.sh use them.
# shellcheck source=tools/lab/fence-window.sh
source "$(dirname "${BASH_SOURCE[0]}")/fence-window.sh"

FENCE_TOOLS=(tools/lab/guest-vm-window.sh tools/lab/guest-vm-host.sh tools/lab/guest-vm-rocky.sh
	tools/lab/fence-window.sh tools/lab/fence-owed.sh tools/lab/fence-host.sh tools/lab/nfs7-window.sh tools/lab/nfs7-rocky.sh
	tools/lab/vms.sh tools/lab/rocky-iormesh-check.sh docs/lab/f3-known_hosts docs/lab/rocky-known_hosts)
BINARIES=(hfs-lab.linux hfs-lab.freebsd hfs-vmproc.freebsd)
# guest-end needs no guest: it is Rocky's own stop. What needs both guests comes
# next, and hfs-test0's ends last.
CASES=(guest-end two-guests duplicate end-reboot end-shutdown end-stop)
END_WAIT=${HFS_GUESTVM_END:-240} # one end of hfs-test0, watched
ALIAS=90                         # seconds after which the duplicate address goes by itself
GUEST1=("${GUEST[@]/%172.31.253.11/172.31.253.12}")
# Bytes that AFTER-STOP must show before Rocky is stopped: 13 GiB and 0.29e9 for
# what a window takes (20261224-power-cut-r4). Rocky's start itself needs 13 GiB.
ROOM=14250000000
CANARY=0 WATCH=''

fence_usage() {
	sed -n '5,12p' "${BASH_SOURCE[0]}" >&2
	owing >&2
	exit 2
}
# fence_parse: the fence exercise's, which knows only its own form of run name.
eval "base_$(declare -f fence_parse)"
fence_parse() {
	local args=() a day n
	for a; do
		[[ ! $a =~ ^fence-[0-9] ]] || fence_usage
		args+=("${a/#guest-vm-2/fence-2}")
	done
	base_fence_parse "${args[@]}"
	[ "$ACTION" != owed ] || return 0
	[[ $FRUN =~ ^fence-([0-9]{8})-r([0-9]+)$ ]] || fence_usage
	day=${BASH_REMATCH[1]} n=${BASH_REMATCH[2]}
	[ "$E" != "$REPO/docs/lab/results/$day-fence-r$n" ] || E=$REPO/docs/lab/results/$day-guest-vm-r$n
	[ "$PRIV" != "$HOME/hfs-$FRUN" ] || PRIV=$HOME/hfs-guest-vm-$day-r$n
	FRUN=guest-vm-$day-r$n SELF=$E
	RUN=nfs7-$day-r$((700 + 10#$n))
}

fence_plan() {
	local c b
	for c in ssh python3 sha256sum flock timeout tail sync; do type -P "$c" >/dev/null || die "this workstation has no $c"; done
	for b in "${BINARIES[@]}"; do [ -f "$BIN/$b" ] || die "plan needs --bin DIR with ${BINARIES[*]}"; done
	for b in "${BINARIES[@]:1}"; do
		[[ $(head -c 8 "$BIN/$b" | od -An -tu1) =~ ^\ *127\ +69\ +76\ +70\ +2\ +1\ +1\ +9$ ]] || die "$b is no FreeBSD binary"
	done
	[ ! -e "$E/plan.sha256sums" ] || die "$E is used: a run number and its folder are never reused"
	mkdir -p "$E"
	(umask 077 && mkdir "$PRIV") || die "cannot make $PRIV"
	echo "$FRUN" >"$E/run"
	git -C "$REPO" rev-parse HEAD >"$E/commit" 2>/dev/null || echo unknown >"$E/commit"
	(cd "$REPO" && sha256sum "${FENCE_TOOLS[@]}") >"$E/plan.sha256sums"
	for b in "${BINARIES[@]}"; do
		cp "$BIN/$b" "$PRIV/$b" || die "cannot copy to $PRIV"
		echo "$(sha_of "$PRIV/$b")  ${PRIV/#"$HOME/"/"$TILDE"}/$b" >>"$E/plan.sha256sums"
	done
	note_plan
	say "plan $E/plan.sha256sums sha256 $(sha_of "$E/plan.sha256sums")"
}
eval "base_$(declare -f fence_close)"
fence_close() {
	base_fence_close || return 1
	say '(This driver put no key and no helper on f3; its canary ends by itself.)'
}
# No key is ever enabled on f3 by this driver.
key_off() { :; }

# --- the two sides ------------------------------------------------------------------

# public: the evidence goes to a public repository. MAC addresses, f3's own UUID
# and its boot ID are of no use to a reader.
# Unbuffered: watched waits for the first line of a call that still runs.
public() { sed -u -E -e 's/([0-9a-f]{2}:){5}[0-9a-f]{2}/MAC/g' -e 's/(bhyve\/1 [^ ]+) [0-9a-f-]{36} [0-9a-f]{32}/\1 HOST BOOT/g'; }
gv() {
	local action=$1
	shift
	f3_tool guest-vm-host.sh "$action" "$FRUN" "$@" 2>&1 | public
}
gv_do() { if [ "$APPLY" = 1 ]; then gv "$@" apply; else say "+ f3: guest-vm-host.sh $1 $FRUN ${*:2} apply"; fi; }
on_rocky() { rocky_tool guest-vm-rocky.sh "$1" "$FRUN" "${@:2}" 2>&1; }

# said FILE KEY: that key of the last LAB line, "none" without it.
said() {
	python3 - "$@" <<'EOF'
import json, sys
lines = [l[4:] for l in open(sys.argv[1]) if l.startswith('LAB ')]
v = json.loads(lines[-1]) if lines else {}
for k in sys.argv[2].split('.'):
    v = v.get(k) if isinstance(v, dict) else None
print('none' if v is None else v)
EOF
}
# wants FILE KEY=VALUE...: silent if all hold; else WHY says what does not.
wants() {
	local f=$1 w got
	shift
	WHY=''
	for w; do
		got=$(said "$f" "${w%%=*}")
		[[ $got =~ ^(${w#*=})$ ]] || WHY="$WHY ${w%%=*} is $got, want ${w#*=};"
	done
	[ -z "$WHY" ]
}
holds() { # holds WHAT FILE KEY=VALUE...
	local what=$1
	shift
	if wants "$@"; then say "PASS $what"; else say "FAIL $what:$WHY"; return 1; fi
}
# records FILE KEY=VALUE...: one look at the canary's records and claim.
records() {
	local f=$1
	shift
	gv role records >"$f" && wants "$f" "$@"
}
# probe WHAT STATUS: Rocky asks the export. 0 served, 5 IO, 10008 JUKEBOX.
probe() {
	local f
	f=$D/probe-$((++PROBES)).txt
	on_rocky probe >"$f" || { say "FAIL $1: $(tail -n 1 "$f")"; return 1; }
	holds "$1" "$f" "nfs=$2"
}
PROBES=0

# --- facts and the canary, while Rocky runs --------------------------------------------

gv_facts() { gv facts >"$E/facts/guest-vm.txt" || { grep -E '^(BAD|REFUSED)' "$E/facts/guest-vm.txt"; return 1; }; }
eval "base_$(declare -f fence_facts)"
fence_facts() {
	base_fence_facts || return 1
	FAILS=0
	need 'what the canary and hfs-test1 need on f3 (facts/guest-vm.txt)' gv_facts
	need 'room on Rocky' on_rocky facts
	[ "$FAILS" = 0 ] || { mark facts failed; return 1; }
}

# canary_stop: the daemon first, then its claim store. Without an answer of f3
# both end by themselves (LIFE in guest-vm-host.sh).
canary_stop() {
	local r rc=0
	for r in serve etcd; do again $((RETRY / 10)) gv_do stop "$r" || rc=1; done
	[ "$rc" = 0 ] || { say 'NOTE the canary was not seen to end on f3; it ends by itself after 4 h'; return 1; }
	CANARY=0
}
canary_start() { # canary_start K
	CANARY=1
	gv_do start etcd "$1" && gv_do start serve "$1"
}
put_f3() { FENCE_CALL=600 "${F3[@]}" "doas -n tee /var/tmp/hfs-$FRUN/bin/$2" <"$PRIV/$1" >/dev/null; }
put_rocky() {
	on_rocky setup || return 1
	FENCE_CALL=600 "${ROCKY[@]}" "cat >/var/tmp/hfs-$FRUN/hfs-lab" <"$PRIV/hfs-lab.linux" || return 1
	# The client's key passes through here and is written nowhere.
	f3_tool guest-vm-host.sh guest-files "$FRUN" | "${ROCKY[@]}" "tar -x -f - -C /var/tmp/hfs-$FRUN" || return 1
	on_rocky ready "$(sha_of "$PRIV/hfs-lab.linux")"
}
proves() { # proves VM ADDRESS-OF WANT
	if gv client "$@" >"$D/vm$1-address$2.txt"; then
		say "PASS VM $1 with the address of VM $2: $3"
	else
		say "FAIL VM $1 with the address of VM $2, want $3: $(grep -E '^(BAD|REFUSED)' "$D/vm$1-address$2.txt" | cut -c1-300)"
		return 1
	fi
}
canary_new() {
	gv setup apply && put_f3 hfs-lab.freebsd hfs-lab && put_f3 hfs-vmproc.freebsd hfs-vmproc || return 1
	gv install "$(sha_of "$PRIV/hfs-lab.freebsd")" "$(sha_of "$PRIV/hfs-vmproc.freebsd")" apply || return 1
	gv table >"$D/table.txt" || { say "FAIL TestRealTable: $(grep '^BAD' "$D/table.txt" | cut -c1-300)"; return 1; }
	say 'PASS TestRealTable as root and as the daemon'"'"'s user'
	proves 2 2 right || return 1
	gv prepare apply >"$D/prepare.txt" && canary_start 1 && gv claim apply >"$D/claim.txt" || return 1
	put_rocky
}
canary_staged() {
	probe 'before a stage the export answers IO' 5 || return 1
	on_rocky stage >"$D/stage.txt" || { say "FAIL no stage: $(said "$D/stage.txt" error)"; return 1; }
	probe 'the staged export serves Rocky' 0 || return 1
	gv role records >"$D/records.txt" && holds 'the claim names the stage' "$D/records.txt" state=staged \
		"boot=$(said "$D/stage.txt" boot)" "claim.stage=$(said "$D/stage.txt" stage)" claim.unproven=0
}
fence_install() {
	D=$E/install
	if [ "$APPLY" = 0 ]; then
		gv setup || return 1
		say '+ upload the two FreeBSD binaries; TestRealTable as root and as the daemon'"'"'s user; TestRealClient for Rocky'
		say '+ new keys and a new, empty volume; etcd and the daemon on f3 (vm-public, no jail); the first claim'
		say '+ Rocky: a folder in /var/tmp with the Linux binary; IO before a stage, one stage, then an answer. No mount'
		return 0
	fi
	mkdir -p "$D"
	mark install started
	if canary_new && canary_staged; then
		CANARY=0 # it runs on until the window
		mark install passed
		return 0
	fi
	canary_stop
	say 'STOP: the canary is not ready. Nothing was done to Rocky or a guest. uninstall removes the folders'
	return 1
}
# on_exit: whatever ends the driver early, no canary is left behind.
eval "base_$(declare -f on_exit)"
on_exit() {
	local rc=$?
	if [ "$CANARY" = 1 ] && [ "$OWED" = 0 ]; then canary_stop >>"$E/driver.log" 2>&1; fi
	(exit "$rc")
	base_on_exit
}
# end_runner is what fence-window.sh calls before every finish: Rocky comes back
# to an f3 without a canary.
end_runner() {
	[ -z "$WATCH" ] || kill "$WATCH" 2>/dev/null
	WATCH=''
	canary_stop || true
}

# --- hfs-test1 beside hfs-test0 -----------------------------------------------------------

guest1_ssh() { "${GUEST1[@]}" "$@" </dev/null; }
second_is() { [ "$(gv state)" = "$1" ]; }
# second_down: Stopped, or what a crash of f3 left of it (state in guest-vm-host.sh).
# Any other answer, and none, is not down.
second_down() { [[ $(gv state) =~ ^(Stopped|Locked)$ ]]; }
start_second() {
	if [ "$APPLY" = 0 ]; then gv_do start-lab; return; fi
	journal 'intent guest2-started' || { say 'STOP: the start of hfs-test1 could not be noted: not started'; return 1; }
	gv start-lab apply || return 1
	again "$GUEST_WAIT" guest1_ssh true 2>/dev/null || { say "STOP: hfs-test1 gives no ssh after $GUEST_WAIT s"; return 1; }
	say 'hfs-test1 runs beside hfs-test0'
}
# stop_second: graceful only, and only the hfs-test1 that this run started.
stop_second() {
	if [ "$APPLY" = 0 ]; then say '+ if this run'"'"'s hfs-test1 runs: shutdown -p now inside it, then vm stop'; return 0; fi
	journaled guest2-started || return 0
	# A start that was cut on the workstation may still go on and start it later;
	# fence-host.sh's guests-down, which every start of Rocky needs, sees that.
	! second_down || return 0
	guest1_ssh 'shutdown -p now' || true
	if again "$GUEST_WAIT" second_down; then return 0; fi
	gv stop-lab 1 apply
	again "$GUEST_WAIT" second_down || { say 'STOP: hfs-test1 does not stop; it is not forced'; return 1; }
}
# Without this the shared stop_guest would take hfs-test1 for somebody else's.
eval "base_$(declare -f stop_guest)"
stop_guest() { stop_second && base_stop_guest; }

zero_up() { [ -n "${GPID-}" ] && [ "$(host guest 2>/dev/null)" = "$GPID $GSTART" ]; }
both_up() {
	zero_up || start_guest || return 1
	! second_is Stopped || start_second
}

# --- the cases -------------------------------------------------------------------------------

# canary_waits: directly before Rocky's stop the claim store goes away. The
# daemon then sees Rocky's process end, writes that down, and cannot finish it.
canary_waits() {
	D=$E/before-end
	if [ "$APPLY" = 0 ]; then
		say '+ the canary must still serve Rocky; then its claim store stops'
		return 0
	fi
	mkdir -p "$D"
	records "$D/records.txt" state=staged claim.unproven=0 || { say "FAIL the canary is not staged:$WHY"; return 1; }
	probe 'the canary still serves Rocky' 0 || return 1
	# The dry run of the later kill: without a pid of the daemon the window is for nothing.
	gv kill >"$D/kill.txt" || { say "FAIL the daemon could not be killed later: $(tail -n 1 "$D/kill.txt")"; return 1; }
	gv stop etcd apply | tee "$D/stop.txt"
	grep -q '^OK etcd ended' "$D/stop.txt" || { say 'FAIL the claim store was not seen to end'; return 1; }
}
eval "base_$(declare -f could_return)"
could_return() { canary_waits && base_could_return; }
# Asked in facts and directly before Rocky's stop, never by a start of Rocky.
eval "base_$(declare -f could_start)"
could_start() {
	local left
	base_could_start "$@" || return 1
	left=$(awk '$1 == "AFTER-STOP" {print $2}' "$1")
	[ "$left" -ge "$ROOM" ] || { say "AFTER-STOP $left, and this window wants $ROOM: Rocky might not start again"; return 1; }
}

# case_guest_end: Rocky's process has ended. The kill falls between the recorded
# end and the claim's release, and the next daemon must finish that end.
case_guest_end() {
	again 120 records "$D/ending.txt" state=releasing end=rebooted "boot=$(said "$E/install/stage.txt" boot)" ||
		{ say "FAIL the daemon did not record the end of Rocky's process:$WHY"; return 1; }
	say 'the end is decided and not complete: the daemon is killed now'
	gv kill apply && canary_start 2 || return 1
	again 60 records "$D/ended.txt" state=none claim.stage=0 claim.unproven=1 ||
		{ say "FAIL the next daemon did not finish the end:$WHY"; return 1; }
	say 'PASS the next daemon finished the end: no stage, one unproven stage in the claim'
	gv log serve-1 >"$D/serve-1.log" && gv log serve-2 >"$D/serve-2.log" && canary_stop
}
case_two_guests() {
	local rc=0
	both_up || return 1
	proves 0 0 right || rc=1
	proves 1 1 right || rc=1
	proves 0 1 wrong || rc=1
	proves 1 0 wrong || rc=1
	return "$rc"
}

# duplicate_on: hfs-test1 also takes hfs-test0's address. It goes by itself.
duplicate_on() {
	"${GUEST1[@]}" "/bin/sh -s -- $ALIAS" <<'EOF'
set -eu
i=$(ifconfig | awk '/^[a-z]/ {sub(/:.*/, ""); n = $1} $1 == "inet" && $2 == "172.31.253.12" {print n; exit}')
[ -n "$i" ]
daemon -f sh -c "sleep $1; ifconfig $i inet 172.31.253.11 -alias"
ifconfig "$i" inet 172.31.253.11/32 alias
echo "alias on $i"
EOF
}
duplicate_off() {
	"${GUEST1[@]}" '/bin/sh -s' <<'EOF'
i=$(ifconfig | awk '/^[a-z]/ {sub(/:.*/, ""); n = $1} $1 == "inet" && $2 == "172.31.253.12" {print n; exit}')
ifconfig "$i" inet 172.31.253.11 -alias 2>/dev/null
! ifconfig | grep -q 'inet 172.31.253.11 '
EOF
}
right_again() { gv forget apply >/dev/null; proves 0 0 right && proves 1 0 wrong; }
# case_duplicate only observes: with one address on two VMs the proof is right
# about who answers and wrong about who mounts. No ssh to hfs-test0 meanwhile.
case_duplicate() {
	local n round seen=0 f
	both_up && duplicate_on || return 1
	for round in 1 2 3; do
		# With the entry gone both guests answer anew, and either may win: three
		# looks at one kept entry would say the same three times.
		[ "$round" = 1 ] || gv forget apply >/dev/null || say "NOTE round $round: f3 did not delete its ARP entry; this may be the last look again"
		for n in 0 1; do
			f=$D/round$round-vm$n.txt
			gv client "$n" 0 any >"$f" || say "NOTE round $round, VM $n: $(grep -E '^(BAD|REFUSED)' "$f")"
			say "round $round: VM $n with the doubled address: $(sed -n 's/^SAYS //p' "$f")"
			if [ "$n" = 1 ] && grep -q '^SAYS proved' "$f"; then seen=1; fi
		done
	done
	again 30 duplicate_off || { say 'FAIL the doubled address does not go'; return 1; }
	if [ "$seen" = 1 ]; then
		say 'the wrong proof was seen: hfs-test1 passed for the client with the address of hfs-test0'
	else
		say 'NOTE hfs-test1 was never proved: condition 3 has no picture of a wrong proof yet'
	fi
	again 60 right_again
}

# watched END CMD...: TestRealEnd looks at hfs-test0 while CMD ends it.
watched() {
	local end=$1 t0 rc=0
	shift
	FENCE_CALL=$((END_WAIT + 60)) gv watch 0 "$end" "$END_WAIT" >"$D/watch.txt" 8>&- {LOCK_FD}>&- &
	WATCH=$!
	t0=$(now)
	until grep -q 'ended=false' "$D/watch.txt" 2>/dev/null; do
		kill -0 "$WATCH" 2>/dev/null && [ $(($(now) - t0)) -lt 30 ] || { say "FAIL the watch does not begin: $(grep -E '^ +watch' "$D/watch.txt" | tail -n 1)"; return 1; }
		sleep 0.2
	done
	"$@" >"$D/ends.txt" 2>&1 || true # the answer of a guest that goes down gets lost
	wait "$WATCH" || rc=1
	WATCH=''
	grep -E 'ended=|WRONG' "$D/watch.txt"
	[ "$rc" = 0 ] || { say "FAIL the end was not seen as it must be: $(grep -E '^ +watch' "$D/watch.txt" | tail -n 1)"; return 1; }
	say "PASS the end of the process was seen, $end"
}
case_end_reboot() {
	local old end
	stop_second || return 1
	zero_up || start_guest || return 1
	old=$GPID
	end=$(gv reboots)
	[[ $end =~ ^(again|gone)$ ]] || { say "FAIL f3 does not say what a reboot of hfs-test0 does: $end"; return 1; }
	watched "$end" guest_ssh 'shutdown -r now' || return 1
	# Gone: only the launch guard may start it again, through vms.sh.
	if [ "$end" = gone ]; then guests_gone 60 && start_guest || return 1; fi
	again "$GUEST_WAIT" guest_ssh true 2>/dev/null || { say 'FAIL hfs-test0 does not come back'; return 1; }
	read -r GPID GSTART <<<"$(host guest)"
	[[ ${GPID-} =~ ^[0-9]+$ ]] && [ "$GPID" != "$old" ] || { say "FAIL pid $old, then ${GPID-none}"; return 1; }
}
case_end_shutdown() {
	zero_up || start_guest || return 1
	watched gone guest_ssh 'shutdown -p now' && guests_gone 60
}
case_end_stop() {
	start_guest || return 1
	watched gone gv stop-lab 0 apply && guests_gone 60
}

run_case() {
	C=$1 D=$E/$1
	say "== case $C"
	if [ "$APPLY" = 0 ]; then
		case $C in
		guest-end) say '+ wait for the recorded end; kill the daemon; start its claim store and the daemon again' ;;
		two-guests | duplicate) start_guest && start_second ;;
		*) start_guest ;;
		esac
		say "+ $C, as in docs/lab/Guest-vm-window.md"
		return 0
	fi
	[ $(($(now) - STOPPED_AT)) -lt "$LIMIT" ] || { say "STOP: $LIMIT s since Rocky stopped; no new case"; return 1; }
	mkdir "$D" || return 1
	"case_${C//-/_}" || { say "FAIL case $C"; return 1; }
	mark "$C" passed
	say "PASS case $C"
}

# --- the window ---------------------------------------------------------------------------------

# canary_after: Rocky is back with a new boot. The old stage is over, so the
# export refuses until the new boot has its own.
canary_after() {
	D=$E/after
	mkdir -p "$D"
	say '== Rocky'"'"'s new boot asks the canary'
	canary_start 3 && probe 'the new boot gets IO or JUKEBOX before its own stage' '5|10008' || return 1
	on_rocky stage >"$D/stage.txt" || { say "FAIL no stage: $(said "$D/stage.txt" error)"; return 1; }
	probe 'the new boot'"'"'s stage serves' 0 && gv role records >"$D/records.txt" || return 1
	holds 'one stage of the new boot, one unproven stage' "$D/records.txt" state=staged "boot=$(said "$D/stage.txt" boot)" \
		"claim.stage=$(said "$D/stage.txt" stage)" claim.unproven=1 || return 1
	[ "$(said "$D/stage.txt" boot)" != "$(said "$E/install/stage.txt" boot)" ] &&
		[ "$(said "$D/stage.txt" stage)" -gt "$(said "$E/install/stage.txt" stage)" ] || { say 'FAIL it is not a new boot with a later stage'; return 1; }
	gv log serve-3 >"$D/serve-3.log"
}
eval "base_$(declare -f fence_window)"
fence_window() {
	local rc=0
	base_fence_window || return 1
	if [ "$APPLY" = 0 ]; then
		say '+ with Rocky back: start the canary again; IO or JUKEBOX, a stage of the new boot, an answer; stop the canary'
		return 0
	fi
	canary_after || rc=1
	canary_stop || rc=1
	if [ "$rc" = 0 ]; then mark after passed; else mark after failed; fi
	return "$rc"
}

fence_uninstall() {
	canary_stop || return 1
	if [ "$(marked window)" != none ] && [ "$(marked after)" != passed ] && [ "$REVIEWED" = 0 ]; then
		say 'STOP: the window did not pass: its folders stay on f3 and Rocky. After the review: uninstall --reviewed --apply'
		return 1
	fi
	gv_do remove || return 1
	if [ "$APPLY" = 1 ]; then on_rocky remove || return 1; else say "+ Rocky: guest-vm-rocky.sh remove $FRUN"; fi
	mark uninstall passed
}

if [ "${BASH_SOURCE[0]}" = "$0" ]; then fence_main "$@"; fi
