#!/bin/bash
# power-cut-window.sh (task o55): the workstation driver of the power-cut test
# of the storage core. docs/lab/Power-cut.md binds; read it first.
#
#   power-cut-window.sh plan   --run RUN --bin LINUX --guest-bin FREEBSD
#   power-cut-window.sh facts  --run RUN                  (read-only)
#   power-cut-window.sh window --run RUN [--trim] [--undo] [--first N] [--last N] [--only-cuts] [--apply]
#   power-cut-window.sh finish --run RUN [--apply]        (repeatable)
#   power-cut-window.sh finish --run RUN --close-by-hand REASON [--apply] (a debt that finish cannot end; Rocky runs)
#   power-cut-window.sh owed                              (which run may have left Rocky down; read-only)
#   power-cut-window.sh judge  [--trim] [--undo] EVIDENCE... (offline)
#
# RUN is power-cut-YYYYMMDD-rN. --evidence DIR and --private DIR replace
# docs/lab/results/YYYYMMDD-power-cut-rN and $HOME/hfs-RUN (the two binaries).
# Lock, log, Rocky's stop and start, the guest's start and stop, `finish` and
# what a run owes are fence-window.sh's, sourced unchanged; so are the exit
# codes: 0 passed, 1 STOP, 2 refused, 3 a dry run. judge has its own: 0 PASS, 1 FAIL, 4
# INCONCLUSIVE.
# The only VM this ever powers off hard is hfs-test0, by power-cut-host.sh.
# shellcheck disable=SC2034 # fence-window.sh and nfs7-window.sh use them.
# shellcheck source=tools/lab/fence-window.sh
source "$(dirname "${BASH_SOURCE[0]}")/fence-window.sh"

FENCE_TOOLS=(tools/lab/power-cut-window.sh tools/lab/power-cut-host.sh tools/lab/power-cut-guest.sh
	tools/lab/fence-window.sh tools/lab/fence-host.sh tools/lab/nfs7-window.sh tools/lab/nfs7-rocky.sh
	tools/lab/vms.sh tools/lab/rocky-iormesh-check.sh docs/lab/f3-known_hosts docs/lab/rocky-known_hosts)
LIMIT=${HFS_POWERCUT_LIMIT:-5400} # no new case later than this after Rocky's stop
READY=${HFS_POWERCUT_READY:-420}  # the recorder has its own, shorter bounds
STEP_MAX=${HFS_POWERCUT_STEP:-900} # one step in the guest
GONE=${HFS_POWERCUT_GONE:-60}      # from the call of the cut until the guest is gone
APPENDS=200
LASTCUT='' LOST=0 # the last round whose cut was logged; 1 once a loss was judged
GBIN='' OPT=() FIRST=1 LAST=12 ONLYCUTS=0 RECORDER='' ROOT='' TOOL='' GPID='' GSTART=''
OWES=$HOME/.hfs-power-cut-owes # "RUN DIR" of each window of this driver that began

# --- which runs owe a finish: fence-window.sh's functions, taught this driver's runs

# noted DIR: the run whose window began with this evidence folder. The note lies
# outside the checkout, so it outlives the folder.
noted() {
	local run d
	[ -f "$OWES" ] || return 1
	while read -r run d; do
		if [ "$d" = "$1" ] || [ "$d" -ef "$1" ]; then
			echo "$run"
			return 0
		fi
	done <"$OWES"
	return 1
}
# forget: this run owes nothing any more, so its note goes. Kept, it would name
# a debt as soon as a branch switch takes the folder away.
forget() {
	local run d
	[ -f "$OWES" ] || return 0
	while read -r run d; do
		if [ -n "$d" ] && [ "$d" != "$E" ] && ! [ "$d" -ef "$E" ]; then echo "$run $d"; fi
	done <"$OWES" >"$OWES.new" && sync "$OWES.new" && mv "$OWES.new" "$OWES" || say "NOTE $OWES still names this run"
}
eval "base_$(declare -f run_of)"
run_of() {
	local run=''
	[ ! -f "$1/run" ] || IFS= read -r run <"$1/run"
	if [[ $run =~ ^power-cut-[0-9]{8}-r[0-9]{1,2}$ ]]; then
		echo "$run"
	elif [[ ${1##*/} =~ ^([0-9]{8})-power-cut-(r[0-9]{1,2})$ ]]; then
		echo "power-cut-${BASH_REMATCH[1]}-${BASH_REMATCH[2]}"
	else
		noted "$1" || base_run_of "$1"
	fi
}
eval "base_$(declare -f known_runs)"
known_runs() {
	local d
	{
		base_known_runs
		for d in "$REPO"/docs/lab/results/*-power-cut-r* "$REPO"/docs/lab/results/*-fence-r*; do [ ! -d "$d" ] || echo "$d"; done
		[ ! -f "$OWES" ] || sed -n 's/^[^ ]* \(\/.*\)$/\1/p' "$OWES"
	} | sort -u
}
# debt_of: a noted window began, whatever is left of its folder. fence-window.sh
# calls a folder that is gone unread; one without a state is no better.
eval "base_$(declare -f debt_of)"
debt_of() {
	local debt
	debt=$(base_debt_of "$1")
	[ "$debt" != none ] || ! noted "$1" >/dev/null || debt=unread
	echo "$debt"
}
eval "base_$(declare -f finish_command)"
finish_command() {
	local top=${1%/docs/lab/results/*} priv
	case $2 in fence-*) base_finish_command "$@"; return ;; esac
	[ -d "$1" ] || printf 'its folder is gone: bring %q back first (a branch switch or a stash took it?), then ' "$1"
	if [ "$1" = "$top/docs/lab/results/${2:10:8}-power-cut-${2:19}" ]; then
		printf 'cd %q && tools/lab/power-cut-window.sh finish --run %s' "$top" "$2"
	else
		printf 'cd %q && tools/lab/power-cut-window.sh finish --run %s --evidence %q' "$REPO" "$2" "$1"
	fi
	priv=$(sed -n '$s/^[0-9a-f]*  \(\/.*\)\/hfs-powercut\.freebsd$/\1/p' "$1/plan.sha256sums" 2>/dev/null)
	[ -z "$priv" ] || [ "$priv" = "$HOME/hfs-$2" ] || printf ' --private %q' "$priv"
	echo ' --apply'
}

fence_usage() {
	sed -n '5,11p' "${BASH_SOURCE[0]}" >&2
	owing >&2
	exit 2
}
fence_parse() {
	ACTION=${1-}
	[ $# -gt 0 ] && shift
	while [ $# -gt 0 ]; do
		case $1 in
		--apply) APPLY=1 AF=(--apply) ;;
		--trim | --undo) OPT+=("$1") ;;
		--only-cuts) ONLYCUTS=1 ;;
		--run | --bin | --guest-bin | --evidence | --private | --first | --last | --close-by-hand)
			[ $# -ge 2 ] || fence_usage
			case $1 in
			--run) FRUN=$2 ;; --bin) BIN=$2 ;; --guest-bin) GBIN=$2 ;; --evidence) E=$2 ;;
			--private) PRIV=$2 ;; --first) FIRST=$2 ;; --last) LAST=$2 ;;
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
	[[ $FRUN =~ ^power-cut-([0-9]{8})-r([0-9]{1,2})$ ]] || fence_usage
	E=${E:-$REPO/docs/lab/results/${BASH_REMATCH[1]}-power-cut-r${BASH_REMATCH[2]}}
	PRIV=${PRIV:-$HOME/hfs-$FRUN}
	# The reused nfs7 tools want their own form of run name; they only read.
	RUN=nfs7-${BASH_REMATCH[1]}-r$((800 + 10#${BASH_REMATCH[2]}))
	[[ $E == /* && $PRIV =~ ^/[A-Za-z0-9._/-]+$ ]] || die '--evidence and --private must be plain absolute paths'
	[[ $FIRST =~ ^[1-9][0-9]?$ && $LAST =~ ^[1-9][0-9]?$ ]] && [ "$FIRST" -le "$LAST" ] || die '--first and --last are round numbers from 1 to 99'
	SELF=$E ROOT=/pc-$FRUN
	TOOL=$PRIV/hfs-powercut
	# The cuts come before what only measures: the time may run out. "full"
	# is last: it fails on a build without task gc5, and a FAIL ends the window.
	mapfile -t CASES < <(seq -f 'cut-%02g' "$FIRST" "$LAST")
	CASES+=(left)
	[ "$ONLYCUTS" = 1 ] || CASES=(flush "${CASES[@]}" j0 bench full)
}

# check_step: no step but finish while another run owes one. A window whose cut
# points this build does not have is refused here, while Rocky runs.
eval "base_$(declare -f check_step)"
check_step() {
	[ "$ACTION" != facts ] || [ -z "$(owing)" ] || die 'another run owes its finish: that comes first'
	base_check_step
	[ "$ACTION" != window ] || "$TOOL" plan -run "$FRUN" -root "$ROOT" -number "$FIRST" "${OPT[@]}" >/dev/null ||
		die 'the reviewed hfs-powercut cannot plan this window'
}
eval "base_$(declare -f fence_close)"
fence_close() {
	base_fence_close || return 1
	[ "$APPLY" = 0 ] || forget
	say '(This driver put no key and no helper on f3.)'
}
eval "base_$(declare -f fence_finish)"
fence_finish() {
	base_fence_finish || return 1
	[ "$APPLY" = 0 ] || forget
}

fence_plan() {
	local c
	for c in ssh python3 sha256sum flock timeout tail sync; do type -P "$c" >/dev/null || die "this workstation has no $c"; done
	[ -f "$BIN" ] && [ -f "$GBIN" ] || die 'plan needs --bin and --guest-bin (hfs-powercut for this workstation and for FreeBSD)'
	[[ $(head -c 8 "$GBIN" | od -An -tu1) =~ ^\ *127\ +69\ +76\ +70\ +2\ +1\ +1\ +9$ ]] || die '--guest-bin is no FreeBSD binary'
	[ ! -e "$E/plan.sha256sums" ] || die "$E is used: a run number and its folder are never reused"
	mkdir -p "$E"
	(umask 077 && mkdir "$PRIV") || die "cannot make $PRIV"
	cp "$BIN" "$TOOL" && cp "$GBIN" "$TOOL.freebsd" || die "cannot copy to $PRIV"
	echo "$FRUN" >"$E/run"
	git -C "$REPO" rev-parse HEAD >"$E/commit" 2>/dev/null || echo unknown >"$E/commit"
	(cd "$REPO" && sha256sum "${FENCE_TOOLS[@]}" "$TOOL" "$TOOL.freebsd") >"$E/plan.sha256sums"
	say "plan $E/plan.sha256sums sha256 $(sha_of "$E/plan.sha256sums")"
}

# --- facts ------------------------------------------------------------------------

pc_host() { f3_tool power-cut-host.sh "$@"; }
host_facts() {
	pc_host facts >"$E/facts/power-cut.txt" 2>&1 || { grep -E '^(BAD|REFUSED)' "$E/facts/power-cut.txt"; return 1; }
	grep -E '^(disk1|config)' "$E/facts/power-cut.txt"
}
eval "base_$(declare -f fence_facts)"
fence_facts() {
	base_fence_facts || return 1
	FAILS=0
	need 'what the test needs on f3 (facts/power-cut.txt)' host_facts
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

# --- the guest --------------------------------------------------------------------------

# in_guest SECONDS ACTION ARGS: power-cut-guest.sh for this run.
in_guest() {
	local max=$1 action=$2 args
	shift 2
	args=$(safe_args "$action" "$FRUN" "$@") || exit 2
	FENCE_CALL=$max ssh "${GUEST[@]:1}" "/bin/sh -s -- $args" <"$LAB/power-cut-guest.sh"
}
put() { "${GUEST[@]}" "cat >$ROOT/$2 && sync" <"$1"; }
up() { # the guest runs, with the run's dataset and tool
	if [ -z "$GPID" ] || ! [ "$(host guest 2>/dev/null)" = "$GPID $GSTART" ]; then start_guest || return 1; fi
	[ ! -f "$E/guest-ready" ] || return 0
	# The guest's own disk has UFS: a clean point before the first cut.
	in_guest 120 setup >"$E/guest-setup.txt" 2>&1 || { tail -n 3 "$E/guest-setup.txt"; return 1; }
	FENCE_CALL=600 put "$TOOL.freebsd" bin/hfs-powercut.new || return 1
	in_guest 120 tool "$(sha_of "$TOOL.freebsd")" || return 1
	touch "$E/guest-ready"
}

# --- the cases ----------------------------------------------------------------------------

# traced NAME [-nosync]: APPENDS appends in the guest while f3 traces its bhyve.
traced() {
	local name=$1 tracer t0 rc=0
	shift
	pc_host syncs "$GPID" "$GSTART" 20 >"$D/$name.txt" 2>&1 &
	tracer=$!
	t0=$(now)
	until grep -q '^READY' "$D/$name.txt"; do
		kill -0 "$tracer" 2>/dev/null && [ $(($(now) - t0)) -lt 30 ] || { tail -n 1 "$D/$name.txt"; return 1; }
		sleep 0.2
	done
	guest_ssh "timeout 15 $ROOT/bin/hfs-powercut appends -dir $ROOT/append-$name -n $APPENDS $*" >"$D/$name.done" || rc=1
	wait "$tracer" || rc=1
	return "$rc"
}
case_flush() {
	local fd
	traced synced && traced control -nosync || return 1
	fd=$(awk '$1 == "FD" {print $2}' "$D/synced.txt")
	[[ $fd =~ ^[0-9]+$ ]] && [ "$fd" = "$(awk '$1 == "FD" {print $2}' "$D/control.txt")" ] || { say 'FAIL no single descriptor of disk1.img'; return 1; }
	"$TOOL" flush-count -fd "$fd" -n "$APPENDS" -synced "$D/synced.txt" -control "$D/control.txt" \
		-synced-done "$(cat "$D/synced.done")" -control-done "$(cat "$D/control.done")" >"$D/flush.json"
}

case_full() {
	local k size
	for k in 1 2 3 4 5; do
		size=128K
		[ "$k" -le 3 ] || size=16K
		in_guest "$STEP_MAX" fill "$k" "$size" >"$D/fill-$k.json" || return 1
		in_guest "$STEP_MAX" refill "$k" >"$D/attempt-$k.json" || return 1
	done
}

case_j0() {
	in_guest "$STEP_MAX" j0 64 >"$D/64.json" && in_guest "$STEP_MAX" j0 1024 >"$D/1024.json"
}

# Each repeat goes through the sizes in the other direction.
case_bench() {
	local rep size kind sizes
	for rep in 1 2; do
		sizes='4K 16K 128K'
		[ "$rep" = 1 ] || sizes='128K 16K 4K'
		for size in $sizes; do
			for kind in payload index; do
				in_guest "$STEP_MAX" bench "$size" "$kind" "$rep" >>"$D/bench.txt" || return 1
			done
		done
	done
	grep '^RESULT' "$D/bench.txt"
}

# case_left: the last round's left volume lost its power like the others, and no
# later round starts it.
case_left() {
	local d=$E/cut-$LASTCUT
	[ -n "$LASTCUT" ] || { say 'FAIL no round was cut'; return 1; }
	in_guest "$STEP_MAX" left "$LASTCUT" >"$d/left.new" && mv "$d/left.new" "$d/left.json"
}

# asked: the recorder wants the cut. It ends by itself if it does not.
asked() {
	local t0
	t0=$(now)
	until [ -f "$D/cut.request" ]; do
		kill -0 "$RECORDER" 2>/dev/null && [ $(($(now) - t0)) -lt "$READY" ] || return 1
		sleep 0.1
	done
}
ms() { date +%s%3N; }
end_recorder() {
	[ -n "$RECORDER" ] || return 0
	kill "$RECORDER" 2>/dev/null
	wait "$RECORDER"
	RECORDER=''
}
# end_runner is what fence-window.sh calls before every finish.
end_runner() { end_recorder; }

# case_cut NN: one round. The writer runs in the guest under the recorder here;
# the guest loses its power when the recorder asks for it.
case_cut() {
	local n=$1 before after=0 pid=$GPID start=$GSTART asked gone last
	last=$(printf '%s/cut-%02d' "$E" $((10#$n - 1)))
	before=0
	if [ -f "$last/verify.json" ]; then before=$("$TOOL" logged -round "$last/round.json" -acks "$last/acks.json") || return 1; fi
	"$TOOL" plan -run "$FRUN" -root "$ROOT" -number $((10#$n)) -logged "$before" "${OPT[@]}" >"$D/round.json" || return 1
	put "$D/round.json" "r$n.json" && in_guest 300 round "$n" || return 1
	journal "intent cut $n of pid $pid"
	"$TOOL" record -round "$D/round.json" -out "$D" -- "${GUEST[@]}" "$ROOT/bin/hfs-powercut write -round $ROOT/r$n.json" \
		>"$D/record.txt" 2>"$D/writer.err" 8>&- 9>&- &
	RECORDER=$!
	if ! asked; then
		end_recorder
		say "FAIL the round never came to its cut: $(tail -n 1 "$D/record.txt")"
		return 1
	fi
	asked=$(ms)
	# The answer can be lost after the cut: what counts is the guest.
	pc_host cut "$pid" "$start" apply || say 'the call of the cut failed: looking whether the guest is gone'
	guests_gone "$GONE" || { end_recorder; say 'FAIL the guest was not cut'; return 1; }
	gone=$(ms)
	touch "$D/cut.done"
	wait "$RECORDER"
	RECORDER='' GPID='' GSTART=''
	journal "result cut $n"
	cat "$D/record.txt"
	start_guest || { say 'STOP: the guest does not come back after the cut. Its disks stay as they are'; return 1; }
	after="$GPID $GSTART"
	printf '{"pid": %d, "start": "%s", "asked_ms": %d, "gone_ms": %d, "boot_before": "%s", "boot_after": "%s"}\n' \
		"$pid" "$start" "$asked" "$gone" "$pid $start" "$after" >"$D/cut.json"
	put "$D/acks.json" "acks-$n.json" || return 1
	LASTCUT=$n
	in_guest "$STEP_MAX" verify "$n" >"$D/verify.new" || return 1
	mv "$D/verify.new" "$D/verify.json"
}

# sofar: a loss ends the window at once, so that nothing runs over it.
sofar() {
	local rc=0
	"$TOOL" judge "${OPT[@]}" "$E" >"$E/verdict.txt" 2>&1 || rc=$?
	case $rc in
	0 | 4) return 0 ;;
	1) LOST=1; say "FAIL the evidence so far (verdict.txt): $(grep -A 1 '^FAIL' "$E/verdict.txt" | sed -n 2p)" ;;
	*) say "FAIL the evidence cannot be judged: $(tail -n 1 "$E/verdict.txt")" ;;
	esac
	return 1
}

# room_for CASE: what the case may write, in GiB, still fits f3. A disk that runs
# full there gives the guest errors that look like losses.
room_for() {
	local gib=5
	[ "$1" != j0 ] || gib=15
	pc_host space "$gib"
}
one_case() {
	# The last left volume is part of the round before it: it has no limit.
	[ "$C" = left ] || [ $(($(now) - STOPPED_AT)) -lt "$LIMIT" ] || { say "STOP: $LIMIT s since Rocky stopped; no new case"; return 1; }
	room_for "$C" || { say "STOP: no room on f3 for case $C"; return 1; }
	mkdir "$D" && up || return 1
	case $C in
	cut-*) case_cut "${C#cut-}" ;;
	*) "case_$C" ;;
	esac || { say "FAIL case $C"; return 1; }
	sofar
}
# early_left: the window ends before its case left. If the guest still runs, the
# last left volume is opened all the same, except over the evidence of a loss.
early_left() {
	[ -n "$LASTCUT" ] && [ "$LOST" = 0 ] && [ "$C" != left ] && [ ! -e "$E/cut-$LASTCUT/left.json" ] || return 0
	if [ -z "$GPID" ] || ! [ "$(host guest 2>/dev/null)" = "$GPID $GSTART" ]; then
		say "NOTE the guest does not run: the volume that round $LASTCUT left was cut and stays unopened"
		return 0
	fi
	say "== the volume that round $LASTCUT left"
	case_left && sofar || say "FAIL the volume that round $LASTCUT left was not verified"
}
run_case() {
	C=$1 D=$E/$1
	say "== case $C"
	if [ "$APPLY" = 0 ]; then
		start_guest
		case $C in
		cut-*) say '+ make the volumes, write under the recorder; f3: power-cut-host.sh cut PID START apply; start hfs-test0 again; verify' ;;
		left) say '+ open and compare the volume that the last round left for a next one' ;;
		*) say "+ $C, as in docs/lab/Power-cut.md" ;;
		esac
		return 0
	fi
	if ! one_case; then
		early_left
		return 1
	fi
	mark "$C" passed
	say "PASS case $C"
}

# --- the window ---------------------------------------------------------------------------------

eval "base_$(declare -f fence_window)"
fence_window() {
	local rc=0
	if [ "$APPLY" = 1 ]; then
		# A torn last line must not swallow this one.
		{ [ -z "$(tail -c 1 "$OWES" 2>/dev/null)" ] || echo; echo "$FRUN $E"; } >>"$OWES" && sync "$OWES" "$HOME" || die "cannot write $OWES"
	fi
	base_fence_window || rc=1
	# "Passed" is that every case ran and Rocky is back. What the evidence
	# says is the judge's.
	[ "$APPLY" = 0 ] || [ ! -f "$E/verdict.txt" ] || say "$(tail -n 20 "$E/verdict.txt")"
	return "$rc"
}

if [ "${BASH_SOURCE[0]}" = "$0" ]; then
	if [ "${1-}" = judge ]; then
		shift
		dir=$(mktemp -d) && trap 'rm -r "$dir"' EXIT
		# Not `go run`: it would turn every exit status into 1.
		go -C "$REPO" build -o "$dir/hfs-powercut" ./cmd/hfs-powercut || exit 2
		"$dir/hfs-powercut" judge "$@"
		exit
	fi
	fence_main "$@"
fi
