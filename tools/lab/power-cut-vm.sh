#!/bin/bash
# power-cut-vm.sh (task o55): the power cuts of docs/lab/Power-cut.md in a FreeBSD VM
# under qemu on a workstation. NOT the lab: it says nothing about f3, bhyve or its disk,
# and `judge` refuses its evidence beside a lab run's. It needs no root and makes no VM.
#
#   power-cut-vm.sh --vm DIR --bin DIR --run RUN --evidence DIR [--trim] [--undo] [--trimmed] [--daemon] [--last N] [--files N] CASE...
#
# CASE  cuts     rounds 1 to N (12) and the last left volume
#       full     the five attempts
#       bound    the bounds of a start, measurements 1 and 2 of plan 6 (docs/Performance.md)
#       start-1 to start-5   the start cases of docs/lab/Power-cut-starts.md, N rounds each
#       start-counter        their counter-test: sync=disabled has to lose acknowledged bytes
#       starts   all six, the most important first
#       (--files N: their volumes begin with N files. Without KVM take 300: the replay of those lasts
#       longer there than that of the 3500 of the plan on a real processor.)
#       zfsfull  TestZFSFull of the journal, N power-offs at "undone" and N at "failed"
# --vm  has run.sh (starts the VM; may stay in the foreground), vssh (runs its one argument
#       in the guest as root, with stdin) and vm.pid (the pid of qemu, written by run.sh).
#       The guest has a pool hfsdata0 with 11 GiB free. Nothing in it is ever removed.
# --bin has hfs-powercut (Linux), hfs-powercut.freebsd and, for zfsfull, segment.test (FreeBSD);
#       for --daemon and the start cases homelabfs.freebsd, for bound storagecrash.test.freebsd.
# RUN   is power-cut-YYYYMMDD-rN, never used before in this VM. --evidence must be new.
# Exit: 0 every case ran (the verdict is in verdict.txt), 1 STOP, 2 refused.
set -u
LAB=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
VM='' BIN='' RUN='' E='' LAST=12 OPT=() EXTRA=() CASES=() START=() FILES_N=0 JUDGED='' RECORDER=''
# The longest wait for a boot or a full dataset, and for a round the longest time without a
# new acknowledgement (until_cut).
WAIT=${HFS_POWERCUT_VM_WAIT:-900}

refuse() { echo "REFUSED $*" >&2; exit 2; }
# stop: a run of start cases is judged once more, so that verdict.txt says nothing of a round before
# the one that stopped it.
stop() {
	if [ ${#START[@]} -gt 0 ] && [ -z "$JUDGED" ]; then judge_all || true; fi
	echo "STOP: $*" >&2
	exit 1
}
mark() { echo "$(date +%s) $*" >>"$E/state"; }
# until_ok CMD: repeat it until it works, at most WAIT seconds.
until_ok() {
	local end=$(($(date +%s) + WAIT))
	until "$@"; do [ "$(date +%s)" -lt "$end" ] || return 1; sleep 0.05; done
}

pid_of() { cat "$VM/vm.pid" 2>/dev/null; }
# is_qemu: a killed qemu stands in the process table as "Z ... qemu" until its parent has
# reaped it. That one does not run: taken for alive, start_vm would never start the next.
is_qemu() { [[ $(pid_of) =~ ^[0-9]+$ ]] && [[ $(ps -o stat=,comm= -p "$(pid_of)") =~ ^[^Z[:space:]]+[[:space:]]+qemu ]]; }
boot_of() { echo "$(pid_of) $(ps -o lstart= -p "$(pid_of)" | tr -s ' ' _)"; } # like the lab's: pid and start time
answers() { is_qemu && timeout 10 "$VM/vssh" true </dev/null >/dev/null 2>&1; }
start_vm() {
	if ! is_qemu; then (cd "$VM" && exec nohup ./run.sh) </dev/null >>"$E/vm.log" 2>&1 & fi
	until_ok answers || stop 'the VM does not answer; its disk stays as it is'
}
# cut_vm: qemu dies, and with it the guest's memory. What qemu wrote is in the page cache
# of the workstation and survives, as in the lab what bhyve wrote.
cut_vm() {
	local pid
	is_qemu || stop 'vm.pid is no running qemu'
	pid=$(pid_of)
	kill -KILL "$pid" && until_ok dead "$pid" || stop 'the VM was not cut'
}
dead() { [[ $(ps -o stat= -p "$1") == '' || $(ps -o stat= -p "$1") == Z* ]]; }

guest() { timeout 1800 "$VM/vssh" "/bin/sh -s -- $1 $RUN ${*:2}" <"$LAB/power-cut-guest.sh"; }
put() { "$VM/vssh" "cat >$ROOT/$2 && sync" <"$1"; }
ms() { date +%s%3N; }

asked() { [ -f "$D/cut.request" ] || ! kill -0 "$RECORDER" 2>/dev/null; }
# until_cut: the wait for the round's cut follows progress. Before its cut a round syncs
# some thousand commands, and how long that takes is the disk's matter: the trimmed rounds
# took 7 s on ext4 and 73 s on btrfs on the same machine, and a fixed time stopped a healthy
# round there. So the time starts anew with every acknowledgement that the recorder logs,
# and only a round that stands still for WAIT seconds is stopped. The whole is still
# bounded: the recorder ends a round that is not ready in its own time (DefaultTimes).
until_cut() {
	local end=$(($(date +%s) + WAIT)) size='' now
	until asked; do
		now=$(wc -c 2>/dev/null <"$D/acks.log")
		if [ "$now" != "$size" ]; then size=$now end=$(($(date +%s) + WAIT)); fi
		[ "$(date +%s)" -lt "$end" ] || return 1
		sleep 0.05
	done
}
cut_round() { # NN
	local n=$1 before=0 last
	D=$E/cut-$n
	last=$(printf '%s/cut-%02d' "$E" $((10#$n - 1)))
	mkdir "$D"
	if [ -f "$last/acks.json" ]; then before=$("$TOOL" logged -round "$last/round.json" -acks "$last/acks.json") || stop "round $n: logged"; fi
	"$TOOL" plan -run "$RUN" -root "$ROOT" -number $((10#$n)) -logged "$before" "${OPT[@]}" >"$D/round.json" || stop "round $n: plan"
	run_round "$n" round verify "$n"
}
# start_round C NN: a round of start case C. It goes on from what the round before found.
start_round() {
	local c=$1 n=$2 from=()
	D=$E/start-$c/cut-$n
	mkdir -p "$E/start-$c" && mkdir "$D" || stop "round $n of start case $c: its folder"
	[ "$n" = 01 ] || from=(-before "$(printf '%s/start-%d/cut-%02d' "$E" "$c" $((10#$n - 1)))")
	"$TOOL" plan-start -run "$RUN" -root "$ROOT" -case "$c" -number $((10#$n)) -files "$FILES_N" "${from[@]}" >"$D/round.json" || stop "round $n of start case $c: plan"
	run_round "s$c-$n" start startverify "$c" "$n"
}
# run_round NAME MAKE VERIFY ARGS: the planned round in $D. MAKE and VERIFY are actions of the guest.
run_round() {
	local n=$1 make=$2 verify=$3 boot at gone
	shift 3
	put "$D/round.json" "r$n.json" && guest "$make" "$@" || stop "round $n: its volumes"
	boot=$(boot_of)
	"$TOOL" record -round "$D/round.json" -out "$D" -- "$VM/vssh" "$ROOT/bin/hfs-powercut write -round $ROOT/r$n.json" >"$D/record.txt" 2>"$D/writer.err" &
	RECORDER=$!
	until_cut && [ -f "$D/cut.request" ] || stop "round $n never came to its cut: $(tail -n 1 "$D/record.txt")"
	at=$(ms)
	cut_vm
	gone=$(ms)
	touch "$D/cut.done"
	wait "$RECORDER"
	RECORDER=''
	start_vm
	printf '{"pid": %d, "start": "%s", "asked_ms": %d, "gone_ms": %d, "boot_before": "%s", "boot_after": "%s"}\n' \
		"${boot%% *}" "${boot#* }" "$at" "$gone" "$boot" "$(boot_of)" >"$D/cut.json"
	put "$D/acks.json" "acks-$n.json" && guest "$verify" "$@" >"$D/verify.new" || stop "round $n: verify"
	mv "$D/verify.new" "$D/verify.json"
}
cuts() {
	local n
	for n in $(seq -f %02g "$LAST"); do cut_round "$n"; judged; done
	guest left "$n" >"$E/left.new" && mv "$E/left.new" "$E/cut-$n/left.json" || stop 'the last left volume'
}

# start_case C: its rounds, each judged. The counter-test has one.
start_case() {
	local n last=$LAST
	[ "$1" != 6 ] || last=1
	for n in $(seq -f %02g "$last"); do start_round "$1" "$n"; judged; done
}

bound() {
	mkdir "$E/bound"
	guest bound redo >"$E/bound/redo.txt" && guest bound history >"$E/bound/history.txt" || stop 'a bound does not hold, or its test did not run'
	# Go says "no tests to run" and exits 0.
	grep -qE 'k=[ 0-9]+:' "$E/bound/redo.txt" && grep -qE 'N=[ 0-9]+:' "$E/bound/history.txt" || stop 'a test of bound ran without its numbers'
}

full() {
	local k size
	mkdir "$E/full"
	for k in 1 2 3 4 5; do
		size=128K
		[ "$k" -lt 4 ] || size=16K # as in power-cut-window.sh
		guest fill "$k" "$size" >"$E/full/fill-$k.json" && guest refill "$k" >"$E/full/attempt-$k.json" || stop "full, attempt $k"
	done
}

# zfsfull: each line of rounds.txt has both boots and the acknowledged count, without which
# the second run proves nothing. At "failed" a start that half a frame refuses is the known
# gap (task 9c5), if every acknowledged record is in front of it. Any other error is a FAIL.
zfsfull() {
	local k at name dir log acked boot rc gap
	mkdir "$E/zfsfull"
	put "$BIN/segment.test" bin/segment.test && "$VM/vssh" "chmod 0500 $ROOT/bin/segment.test" || stop 'segment.test'
	for k in $(seq "$LAST"); do
		for at in undone failed; do
			name=$at-$k dir=$ROOT/zfsfull-$at-$k log=$E/zfsfull/$at-$k
			"$VM/vssh" "zfs create -o quota=48M hfsdata0/pc-$RUN/zfsfull-$name && sync && zpool sync hfsdata0" </dev/null || stop "$name: its dataset"
			boot=$(boot_of)
			segment_test "HFS_ZFS_FULL_STOP=$at" >"$log.before" 2>&1 &
			RECORDER=$!
			until_ok off_now "$log.before" && acked=$(sed -n 's/^POWER OFF NOW .*HFS_ZFS_FULL_ACKED=\([0-9][0-9]*\)$/\1/p' "$log.before") && [ -n "$acked" ] ||
				stop "$name never asked for its power-off ($log.before)"
			cut_vm
			wait "$RECORDER"
			RECORDER='' rc=0
			start_vm
			segment_test "HFS_ZFS_FULL_ACKED=$acked" >"$log.after" 2>&1 || rc=$?
			grep -q '^=== RUN  *TestZFSFull$' "$log.after" || stop "$name: the second run gave no answer"
			gap=''
			if [ "$at$rc" = failed1 ] && in_front; then gap=' half a frame, every acknowledged record in front of it'; fi
			echo "$name acknowledged $acked boot_before $boot boot_after $(boot_of) exit $rc$gap" | tee -a "$E/zfsfull/rounds.txt"
			[ "$rc" = 0 ] || [ -n "$gap" ] || stop "$name: FAIL ($log.after)"
		done
	done
}
# in_front: the second run says only that half a frame refused it, and not how many records
# are in front. So the same test counts them in a copy that is cut there; the volume stays.
in_front() {
	local tail file from size dir=$dir
	tail=$(sed -n 's/^ *[a-z_]*_test\.go:[0-9]*: \(.*\)$/\1/p' "$log.after")
	[[ $tail =~ ^incomplete\ journal\ tail\ (segments/[A-Za-z0-9/._-]+)\ at\ ([0-9]+)\ of\ ([0-9]+)$ ]] || return 1
	file=${BASH_REMATCH[1]} from=${BASH_REMATCH[2]} size=${BASH_REMATCH[3]}
	[ "$from" -lt "$size" ] || return 1
	"$VM/vssh" "mkdir $dir-front && cp -Rp $dir/segments $dir-front/ && truncate -s $from $dir-front/$file" </dev/null || stop "$name: the copy without its half frame"
	dir=$dir-front
	segment_test "HFS_ZFS_FULL_ACKED=$acked" >"$log.front" 2>&1 && grep -q 'the journal opens with [0-9]* records$' "$log.front"
}
segment_test() { timeout 3600 "$VM/vssh" "cd $dir && env HFS_ZFS_FULL=$dir $1 $ROOT/bin/segment.test -test.run '^TestZFSFull\$' -test.v" </dev/null; }
off_now() { grep -q '^POWER OFF NOW' "$1" || ! kill -0 "$RECORDER" 2>/dev/null; }

# judged: a loss ends the run, so that nothing runs over it.
judged() {
	local rc=0
	judge_all || rc=$?
	case $rc in 0 | 4) ;; *) JUDGED=1 && stop "FAIL, or no verdict: $E/verdict.txt" ;; esac
}
# judge_all: the start cases answer for themselves, for what else was not run is no matter of
# theirs. All that were asked for are named, also those that have not begun.
judge_all() {
	local all=(judge "${OPT[@]}")
	if [ ${#START[@]} -gt 0 ]; then all=(judge-start -cases "$(IFS=, && echo "${START[*]}")"); fi
	(cd "$E" && "$TOOL" "${all[@]}" .) >"$E/verdict.txt" 2>&1
}
ended() {
	local rc=$?
	[ -z "$RECORDER" ] || kill "$RECORDER" 2>/dev/null
	if [ "$rc" = 0 ]; then mark window passed; else mark window failed; fi
}

while [ $# -gt 0 ]; do
	case $1 in
	--vm | --bin | --run | --evidence | --last | --files)
		[ $# -ge 2 ] || refuse "$1 wants a value"
		case $1 in --vm) VM=$2 ;; --bin) BIN=$2 ;; --run) RUN=$2 ;; --evidence) E=$2 ;; --last) LAST=$2 ;; --files) FILES_N=$2 ;; esac
		shift ;;
	--trim | --undo | --trimmed) OPT+=("$1") ;;
	--daemon) OPT+=("$1") EXTRA+=(homelabfs) ;;
	bound) CASES+=("$1") EXTRA+=(storagecrash.test) ;;
	cuts | full | zfsfull) CASES+=("$1") ;;
	start-[1-5]) START+=("${1#start-}") ;;
	start-counter) START+=(6) ;;
	starts) START+=(6 2 1 3 4 5) ;;
	*) refuse "$1: see the head of this file" ;;
	esac
	shift
done
if [ ${#START[@]} -gt 0 ]; then
	# Two judges, one verdict.txt: a run is of one kind.
	[ ${#CASES[@]} = 0 ] && [ ${#OPT[@]} = 0 ] || refuse 'the start cases need a run of their own, without --trim and the like'
	[ "$(printf '%s\n' "${START[@]}" | sort -u | wc -l)" = ${#START[@]} ] || refuse 'a start case is named twice'
	EXTRA+=(homelabfs)
fi
[[ $RUN =~ ^power-cut-[0-9]{8}-r[0-9]{1,2}$ && $LAST =~ ^[1-9][0-9]?$ && $FILES_N =~ ^(0|[1-9][0-9]{1,3})$ && $VM == /* && $BIN == /* && $E == /* && $((${#CASES[@]} + ${#START[@]})) -gt 0 ]] ||
	refuse 'wants --vm, --bin and --evidence as absolute paths, --run and a case: see the head of this file'
[ -x "$VM/run.sh" ] && [ -x "$VM/vssh" ] || refuse "$VM has no run.sh or vssh"
TOOL=$BIN/hfs-powercut ROOT=/pc-$RUN FILES=(hfs-powercut hfs-powercut.freebsd "${EXTRA[@]/%/.freebsd}")
[[ " ${CASES[*]} " != *' zfsfull '* ]] || FILES+=(segment.test)
for f in "${FILES[@]}"; do [ -f "$BIN/$f" ] || refuse "$BIN has no $f"; done
mkdir "$E" || refuse "$E must be new"
echo "$RUN" >"$E/run"
# The name of this script in the list is what tells `judge` that this is no lab run.
(cd "$LAB/../.." && sha256sum tools/lab/power-cut-vm.sh tools/lab/power-cut-guest.sh && cd "$BIN" && sha256sum "${FILES[@]}") >"$E/plan.sha256sums"
mark window started
trap ended EXIT
trap 'exit 1' INT TERM HUP
start_vm
guest setup >"$E/guest-setup.txt" 2>&1 || stop "setup: $(tail -n 1 "$E/guest-setup.txt")"
put "$BIN/hfs-powercut.freebsd" bin/hfs-powercut.new && guest tool "$(sha256sum <"$BIN/hfs-powercut.freebsd" | cut -d ' ' -f 1)" || stop 'the tool in the guest'
for f in "${EXTRA[@]}"; do
	put "$BIN/$f.freebsd" "bin/$f.new" && guest extra "$f" "$(sha256sum <"$BIN/$f.freebsd" | cut -d ' ' -f 1)" || stop "$f in the guest"
done
for c in "${CASES[@]}"; do echo "== $c"; "$c"; judged; done
for c in "${START[@]}"; do echo "== start case $c, $(date +%T)"; start_case "$c"; done
echo "Every case ran. A VM, NOT the lab:"
if [ ${#START[@]} -gt 0 ]; then cat "$E/verdict.txt"; else tail -n 12 "$E/verdict.txt"; fi
