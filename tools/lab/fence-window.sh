#!/bin/bash
# fence-window.sh (task 7b5): the workstation driver of the isolated fence
# exercise. docs/lab/Fence-exercise-sheet.md binds; read it first.
#
#   fence-window.sh plan      --run RUN --bin HFS-FENCE
#   fence-window.sh facts     --run RUN                   (read-only)
#   fence-window.sh install   --run RUN [--apply]
#   fence-window.sh window    --run RUN [--apply]
#   fence-window.sh finish    --run RUN [--apply]         (repeatable)
#   fence-window.sh uninstall --run RUN [--reviewed] [--apply]
#
# RUN is fence-YYYYMMDD-rN. --evidence DIR and --private DIR replace
# docs/lab/results/YYYYMMDD-fence-rN and $HOME/hfs-RUN (key and binary).
# Without --apply a step only runs read-only checks and prints each change.
#
# Rocky and the memory rule come from nfs7-window.sh (rocky_stop,
# rocky_start, rocky_wait), the VM commands from vms.sh. Nothing here forces
# a VM off, starts a guest beside Rocky or Rocky beside a guest, or opens a
# connection to f2 (the received sink).
# `window` always ends in `finish`. Exit: 0 passed, 1 STOP, 2 refused.
# shellcheck disable=SC2034 # E, STEP, AF and M0_LIVE are nfs7-window.sh's.
# shellcheck source=tools/lab/nfs7-window.sh
source "$(dirname "${BASH_SOURCE[0]}")/nfs7-window.sh"

FENCE_TOOLS=(tools/lab/fence-window.sh tools/lab/fence-host.sh tools/lab/nfs7-window.sh tools/lab/nfs7-rocky.sh
	tools/lab/vms.sh tools/lab/rocky-iormesh-check.sh internal/fencebroker/sshexec/hfs-fence-host.sh
	docs/lab/f3-host-known_hosts docs/lab/f3-known_hosts docs/lab/rocky-known_hosts)
HELPER=$REPO/internal/fencebroker/sshexec/hfs-fence-host.sh
CASES=(clean-stop changed-launch lost-supervisor hung-guest lost-connection)
LIMIT=${HFS_FENCE_LIMIT:-2700} # no new case later than this after Rocky's stop
FACTS_AGE=${HFS_FENCE_FACTS_AGE:-3600}
LATE=${HFS_FENCE_LATE:-600} # finish: wait for a late stop of Rocky
GUEST_WAIT=${HFS_FENCE_GUEST_WAIT:-180}
CUT=${HFS_FENCE_CUT:-40} # lost-connection: seconds without SSH
TICK=${HFS_FENCE_TICK:-2}
FRUN='' PRIV='' REVIEWED=0 FENCE_PID='' FAILS=0 NEWBOOT=0

fence_usage() {
	sed -n '5,10p' "${BASH_SOURCE[0]}" >&2
	exit 2
}
fence_parse() {
	ACTION=${1-}
	[ $# -gt 0 ] && shift
	while [ $# -gt 0 ]; do
		case $1 in
		--apply) APPLY=1 AF=(--apply) ;;
		--reviewed) REVIEWED=1 ;;
		--run | --bin | --evidence | --private)
			[ $# -ge 2 ] || fence_usage
			case $1 in --run) FRUN=$2 ;; --bin) BIN=$2 ;; --evidence) E=$2 ;; --private) PRIV=$2 ;; esac
			shift
			;;
		*) fence_usage ;;
		esac
		shift
	done
	[[ $FRUN =~ ^fence-([0-9]{8})-r([0-9]{1,2})$ ]] || fence_usage
	E=${E:-$REPO/docs/lab/results/${BASH_REMATCH[1]}-fence-r${BASH_REMATCH[2]}}
	PRIV=${PRIV:-$HOME/hfs-$FRUN}
	# The reused nfs7 tools want their own form of run name; they only read.
	RUN=nfs7-${BASH_REMATCH[1]}-r$((900 + 10#${BASH_REMATCH[2]}))
	[[ $E == /* && $PRIV =~ ^/[A-Za-z0-9._/-]+$ ]] || die '--evidence and --private must be plain absolute paths'
}

# $E/state: "TIME STEP OUTCOME" lines; the last one of a step counts.
mark() { [ "$APPLY" = 0 ] && [ "$1" != facts ] || echo "$(now) $1 $2" >>"$E/state"; }
state_lines() { [ ! -f "$E/state" ] || cat "$E/state"; }
marked() { state_lines | awk -v s="$1" '$2 == s {o = $3} END {print (o ? o : "none")}'; }
marked_at() { state_lines | awk -v s="$1" '$2 == s {t = $1} END {print t + 0}'; }

host() { f3_tool fence-host.sh "$@"; }
# host_do: a changing action; a dry run prints it.
host_do() {
	if [ "$APPLY" = 1 ]; then host "$@" apply; else say "+ f3: fence-host.sh $* apply"; fi
}

# --- plan -----------------------------------------------------------------------

fence_plan() {
	local c
	for c in ssh ssh-keygen python3 pkill sha256sum; do command -v "$c" >/dev/null || die "this workstation has no $c"; done
	[ -f "$BIN" ] || die 'plan needs --bin (hfs-fence for this workstation)'
	[ ! -e "$E/plan.sha256sums" ] || die "$E is used: a run number and its folder are never reused"
	[ "$("$BIN" helper-sha256)" = "$(sha_of "$HELPER")" ] || die 'hfs-fence was built with another helper'
	mkdir -p "$E"
	(umask 077 && mkdir "$PRIV") || die "cannot make $PRIV"
	cp "$BIN" "$PRIV/hfs-fence"
	echo "$FRUN" >"$E/run"
	(cd "$REPO" && sha256sum "${FENCE_TOOLS[@]}" "$PRIV/hfs-fence") >"$E/plan.sha256sums"
	say "plan $E/plan.sha256sums sha256 $(sha_of "$E/plan.sha256sums")"
}
fence_plan_ok() {
	[ "$(cat "$E/run" 2>/dev/null)" = "$FRUN" ] || die "$E holds no plan of $FRUN"
	(cd "$REPO" && sha256sum --quiet -c "$E/plan.sha256sums") || die 'a tool or hfs-fence differs from the reviewed fill'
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
f3_facts() {
	local rc=0
	host facts >"$D/f3-facts.txt" 2>&1 || rc=$?
	grep -E '^(BAD|NOTE|REFUSED)' "$D/f3-facts.txt"
	return "$rc"
}

upload_right() { "${F3[@]}" 'doas -n tee /dev/null' </dev/null; }

fence_facts() {
	local was=$APPLY
	D=$E/facts FAILS=0 APPLY=0 AF=() STEP=facts/dry M0_LIVE=1
	mkdir -p "$D"
	need 'every fact on f3 (facts/f3-facts.txt)' f3_facts
	need 'doas lets the helper be uploaded (tee)' upload_right
	f3_preflight >"$D/f3.txt" 2>&1
	need 'VM states: Rocky runs, every other VM is Stopped' others_stopped "$D/f3.txt"
	need 'f3 swap 0' test "$(swap_used "$D/f3.txt")" = 0
	need 'VNC rescue console' console_ok "$D/f3.txt"
	need 'replication done, no error' repl_done "$D/f3.txt"
	need 'no NFS7 pin' test "$(pin_state)" = clear
	rocky_look >"$D/rocky.txt" 2>&1
	need 'Rocky baseline (facts/rocky.txt)' look_ok "$D/rocky.txt"
	need 'Rocky LAN' rocky_tool nfs7-rocky.sh lan-check --run "$RUN"
	need 'Rocky boot units' rocky_tool nfs7-rocky.sh boot-check --run "$RUN"
	need 'Rocky could be stopped now (nobody logged in, iormesh clean)' rocky_stop
	need 'Rocky could be started again (13 GiB rule, projected)' rocky_start
	APPLY=$was
	if [ "$FAILS" = 0 ]; then
		mark facts passed
	else
		mark facts failed
		return 1
	fi
}

# --- installation ---------------------------------------------------------------------

config() { # config FILE [NAME]: a configuration with fresh UUIDs
	python3 - "$1" "${2:-hfs-test0}" "$PRIV/key" "$REPO/docs/lab/f3-host-known_hosts" <<'EOF'
import json, sys, uuid
path, name, key, hosts = sys.argv[1:]
u = lambda: str(uuid.uuid4())
with open(path, "x") as f:
    json.dump({"ssh": {"address": "10.20.0.133", "user": "paul", "identity_file": key, "known_hosts": hosts},
               "cluster": u(), "clients_enclosed": True,
               "guests": [{"name": name, "node": u(), "incarnation": u(), "launch": u()}]}, f, indent=1)
EOF
}
blob() { cut -d' ' -f2 "$PRIV/key.pub"; }
hf() { "$PRIV/hfs-fence" "$@"; }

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
	facts_fresh || die "install needs facts passed within $FACTS_AGE s"
	[ "$(marked install)" = none ] || die 'install ran already'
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
	refused "$E/install/preflight.out" 'rocky is "' hf preflight -config "$E/install/config.json" -out "$E/install/enrolment.json" || return 1
	mark install passed
}

fence_uninstall() {
	[ "$APPLY" = 0 ] || mkdir -p "$E/uninstall"
	if [ -f "$PRIV/key.pub" ]; then host_do key-off "$FRUN" "$(blob)" || return 1; fi
	if [ "$APPLY" = 1 ]; then host launch-dump >"$E/uninstall/launch-dump.txt" || return 1; fi
	if [ "$(marked window)" != passed ] && [ "$(marked window)" != none ] && [ "$REVIEWED" = 0 ]; then
		say 'STOP: the window did not pass; the key is off, the launch records stay on f3. After the review: uninstall --reviewed'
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
# start_guest: hfs-test0 only, after Rocky and every guest are proven down.
# Sets GPID and GSTART.
start_guest() {
	local t0
	if [ "$APPLY" = 0 ]; then
		say '+ f3: fence-host.sh rocky-down; fence-host.sh guests-down (both must pass)'
		say '+ vms.sh --approved-action start-guest0; wait for its ssh'
		return 0
	fi
	gone rocky 30 || { say 'STOP: Rocky is not proven down'; return 1; }
	cp "$E/rocky-down.txt" "$D/"
	gone guests 30 || { say 'STOP: a guest is not down'; return 1; }
	journal 'intent guest-started'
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
# stop_guest: graceful only. 0 when no guest is left.
stop_guest() {
	if [ "$APPLY" = 0 ]; then
		say '+ if a guest runs: vms.sh --approved-action stop-lab, then shutdown -p now inside hfs-test0'
		return 0
	fi
	if gone guests 0 >/dev/null; then return 0; fi
	"$LAB/vms.sh" --approved-action stop-lab || say 'vms.sh stop-lab: not stopped in its bounded wait'
	if gone guests 10; then return 0; fi
	say 'second graceful way: shutdown -p now inside hfs-test0'
	guest_ssh 'shutdown -p now' || true
	gone guests "$GUEST_WAIT"
}

suspend_guest() {
	echo "$GPID $GSTART" >"$E/suspended"
	host suspend "$GPID" "$GSTART" apply
}
resume_guest() {
	local pid start
	[ -f "$E/suspended" ] || return 0
	read -r pid start <"$E/suspended"
	host_do resume "$pid" "$start" || return 1
	act rm -f "$E/suspended"
}

# --- the cases -------------------------------------------------------------------------------

enrol() { # fresh UUIDs, preflight, dry run; the enrolled pid must be the running one
	config "$D/config.json" && hf preflight -config "$D/config.json" -out "$D/enrolment.json" || return 1
	[ "$(python3 -c 'import json,sys; g=json.load(open(sys.argv[1]))["guests"]; print(len(g), g[0]["name"], g[0]["pid"], g[0]["start"])' "$D/enrolment.json")" = "1 hfs-test0 $GPID $GSTART" ] ||
		{ say 'FAIL the enrolment is not the running guest'; return 1; }
	hf exercise -config "$D/config.json" -enrolment "$D/enrolment.json" -target hfs-test0 -run "$FRUN-$C" >"$D/dry-run.out" 2>&1 &&
		grep -q 'matches its enrolment' "$D/dry-run.out" || { say "FAIL dry run: $(tail -n 1 "$D/dry-run.out")"; return 1; }
}
# exercise_bg: the real exercise, in the background; FENCE_PID is hfs-fence.
exercise_bg() {
	journal "intent exercise $C"
	"$PRIV/hfs-fence" exercise -config "$D/config.json" -enrolment "$D/enrolment.json" -target hfs-test0 -run "$FRUN-$C" \
		-apply -evidence "$D/exercise" >"$D/exercise.out" 2>&1 &
	FENCE_PID=$!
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
	refused "$D/target-rocky.out" '"rocky" is not enrolled' hf exercise -config "$D/config.json" -enrolment "$D/enrolment.json" -target rocky -run "$FRUN-$C" || return 1
	config "$D/config-rocky.json" rocky || return 1
	refused "$D/config-rocky.out" 'target refused: "rocky"' hf preflight -config "$D/config-rocky.json" -out "$D/never.json" || return 1
	exercise_bg
	exercise_end STOPPED && gone guests 30
}
# The enrolment of clean-stop names the previous boot of the guest.
case_changed_launch() {
	local old=$E/clean-stop
	refused "$D/refused.out" 'changed since enrolment' hf exercise -config "$old/config.json" -enrolment "$old/enrolment.json" -target hfs-test0 -run "$FRUN-$C" \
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
	local c rc=0
	if [ "$APPLY" = 1 ]; then
		[ "$(marked install)" = passed ] || die 'window needs install passed'
		[ "$(marked window)" = none ] || die 'window ran already; use finish'
		facts_fresh || die "facts are older than $FACTS_AGE s: run facts again"
		mark window started
		trap '' HUP
		trap 'trap "" INT TERM; say interrupted; mark window failed; fence_finish; exit 1' INT TERM
	fi
	STEP=rocky-stop
	say '== Rocky stops cleanly'
	if rocky_stop; then
		STOPPED_AT=$(now)
		for c in "${CASES[@]}"; do run_case "$c" || { rc=1; break; }; done
	else
		say 'CANCELLED: Rocky was not stopped; no guest is started'
		rc=1
	fi
	if [ "$rc" = 0 ]; then mark window passed; else mark window failed; fi
	trap '' INT TERM
	fence_finish || rc=1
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
	rocky_tool nfs7-rocky.sh lan-check --run "$RUN" || bad=1
	rocky_tool nfs7-rocky.sh boot-check --run "$RUN" || bad=1
	[ "$bad" = 0 ] && say 'PASS Rocky is healthy'
}

rocky_now() {
	f3_snapshot >"$E/finish/f3.txt" 2>&1 || { echo unknown; return; }
	case $(vm_state_of "$E/finish/f3.txt" rocky) in
	Stopped) echo stopped ;;
	\(*\)) echo running ;;
	*) echo unknown ;;
	esac
}

# late_stop: Rocky was asked to stop and did not in time. It may still: wait
# while it is stopping or silent. Nothing is sent to it again.
late_stop() {
	local t0 st state=$1
	t0=$(now)
	while [ "$state" != stopped ] && [ $(($(now) - t0)) -lt "$LATE" ]; do
		st=$("${ROCKY[@]}" 'systemctl is-system-running' </dev/null 2>/dev/null)
		[[ $st =~ ^(running|degraded)$ ]] && break
		sleep "$TICK"
		state=$(rocky_now)
	done
	echo "$state"
}

# fence_finish: from any state to "no guest, Rocky up and healthy". Every
# part can be repeated. It never starts Rocky while a guest is left.
fence_finish() {
	local rc=0 state
	STEP=finish/rocky NEWBOOT=0
	say '== finish'
	mkdir -p "$E/finish"
	[ -z "$FENCE_PID" ] || kill "$FENCE_PID" 2>/dev/null
	# A failed SIGCONT or key-off is reported; Rocky still comes first.
	resume_guest || { say 'STOP: hfs-test0 was not continued: look at it before anything else'; rc=1; }
	if [ -f "$PRIV/key.pub" ]; then host_do key-off "$FRUN" "$(blob)" || rc=1; fi
	if [ "$APPLY" = 0 ]; then
		stop_guest
		say '+ when nothing shows a guest: start Rocky under the 13 GiB rule, wait for ssh, compare with facts/rocky.txt'
		return "$rc"
	fi
	stop_guest || { say 'STOP: a guest still shows. Rocky stays as it is; nothing is forced. Tell Paul, then repeat finish'; return 1; }
	state=$(rocky_now)
	if [ "$state" != stopped ] && grep -q 'intent rocky-stopped' "$E/journal" 2>/dev/null &&
		! grep -Eq 'result rocky-stopped|intent rocky-started' "$E/journal"; then
		state=$(late_stop "$state")
	fi
	case $state in
	stopped)
		gone rocky 30 || { say 'STOP: something still shows Rocky; not started. Repeat finish'; return 1; }
		journal 'intent rocky-started'
		rocky_start || { say 'STOP: Rocky is down and was not started. Clear the named reason, then repeat finish'; return 1; }
		NEWBOOT=1
		;;
	running) ! grep -q 'intent rocky-started' "$E/journal" 2>/dev/null || NEWBOOT=1 ;;
	*)
		say 'STOP: f3 gives no answer about Rocky; repeat finish'
		return 1
		;;
	esac
	rocky_wait && rocky_healthy || { say 'STOP: Rocky is not healthy. Rescue: its VNC console (run-sheet, "If something stops")'; return 1; }
	f3_preflight >"$E/finish/f3-after.txt" 2>&1
	repl_done "$E/finish/f3-after.txt" || { say 'STOP: replication is not done or has an error; read finish/f3-after.txt, repeat finish later'; rc=1; }
	[ "$rc" = 0 ] && mark finish passed
	return "$rc"
}

fence_main() {
	local rc=0
	fence_parse "$@"
	case $ACTION in
	plan)
		fence_plan
		return
		;;
	facts | install | window | finish | uninstall) ;;
	*) fence_usage ;;
	esac
	fence_plan_ok
	"fence_$ACTION" || rc=1
	if [ "$rc" = 0 ]; then say "RESULT PASS $ACTION"; else say "RESULT STOP $ACTION"; fi
	return "$rc"
}
if [ "${BASH_SOURCE[0]}" = "$0" ]; then fence_main "$@"; fi
