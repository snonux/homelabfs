#!/bin/bash
# power-cut-window.sh (task o55): the workstation driver of the power-cut test
# of the storage core. docs/lab/Power-cut.md binds; read it first.
#
#   power-cut-window.sh plan   --run RUN --bin LINUX --guest-bin FREEBSD
#   power-cut-window.sh facts  --run RUN                  (read-only)
#   power-cut-window.sh window --run RUN [--trim] [--first N] [--last N] [--only-cuts] [--apply]
#   power-cut-window.sh finish --run RUN [--apply]        (repeatable)
#   power-cut-window.sh judge  [--trim] EVIDENCE...       (offline)
#
# RUN is power-cut-YYYYMMDD-rN. --evidence DIR and --private DIR replace
# docs/lab/results/YYYYMMDD-power-cut-rN and $HOME/hfs-RUN (the two binaries).
# Lock, log, Rocky's stop and start, the guest's start and stop and `finish`
# are fence-window.sh's, sourced unchanged; so are the exit codes: 0 passed,
# 1 STOP, 2 refused, 3 a dry run. judge has its own: 0 PASS, 1 FAIL, 4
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
APPENDS=200
GBIN='' TRIM=() FIRST=1 LAST=12 ONLYCUTS=0 RECORDER='' ROOT='' TOOL='' GPID='' GSTART=''
OWES=$HOME/.hfs-power-cut-owes # runs of this driver that owe a finish

# owing: every run whose window began and whose finish has not passed: ROCKY MAY
# BE DOWN for each. It looks at the usual folders and at the ones noted here.
owing() {
	local d
	{
		ls -d "$REPO"/docs/lab/results/*-fence-r* "$REPO"/docs/lab/results/*-power-cut-r* 2>/dev/null
		cat "$OWES" 2>/dev/null
	} | sort -u | while read -r d; do
		[ -f "$d/state" ] || continue
		awk '$2 == "window" {w = 1} $2 == "finish" {f = $3} END {exit !(w && f != "passed")}' "$d/state" || continue
		echo "OWES FINISH $(cat "$d/run" 2>/dev/null || echo unknown) ($d)"
	done
}
# die: a refusal names the runs that owe a finish, whatever run it is about.
die() {
	printf 'REFUSED %s\n' "$*" >&2
	owing >&2
	exit 2
}

fence_usage() {
	sed -n '5,9p' "${BASH_SOURCE[0]}" >&2
	owing >&2
	exit 2
}
fence_parse() {
	ACTION=${1-}
	[ $# -gt 0 ] && shift
	while [ $# -gt 0 ]; do
		case $1 in
		--apply) APPLY=1 AF=(--apply) ;;
		--trim) TRIM=(-trim) ;;
		--only-cuts) ONLYCUTS=1 ;;
		--run | --bin | --guest-bin | --evidence | --private | --first | --last)
			[ $# -ge 2 ] || fence_usage
			case $1 in
			--run) FRUN=$2 ;; --bin) BIN=$2 ;; --guest-bin) GBIN=$2 ;; --evidence) E=$2 ;;
			--private) PRIV=$2 ;; --first) FIRST=$2 ;; --last) LAST=$2 ;;
			esac
			shift
			;;
		*) fence_usage ;;
		esac
		shift
	done
	case $ACTION in plan | facts | window | finish) ;; *) fence_usage ;; esac
	[[ $FRUN =~ ^power-cut-([0-9]{8})-r([0-9]{1,2})$ ]] || fence_usage
	E=${E:-$REPO/docs/lab/results/${BASH_REMATCH[1]}-power-cut-r${BASH_REMATCH[2]}}
	PRIV=${PRIV:-$HOME/hfs-$FRUN}
	# The reused nfs7 tools want their own form of run name; they only read.
	RUN=nfs7-${BASH_REMATCH[1]}-r$((800 + 10#${BASH_REMATCH[2]}))
	[[ $E == /* && $PRIV =~ ^/[A-Za-z0-9._/-]+$ ]] || die '--evidence and --private must be plain absolute paths'
	[[ $FIRST =~ ^[1-9][0-9]?$ && $LAST =~ ^[1-9][0-9]?$ ]] && [ "$FIRST" -le "$LAST" ] || die '--first and --last are round numbers from 1 to 99'
	ROOT=/pc-$FRUN
	TOOL=$PRIV/hfs-powercut
	# The cuts come before what only measures: the time may run out. "full"
	# is last: it fails on a build without task gc5, and a FAIL ends the window.
	mapfile -t CASES < <(seq -f 'cut-%02g' "$FIRST" "$LAST")
	[ "$ONLYCUTS" = 1 ] || CASES=(flush "${CASES[@]}" j0 bench full)
}

# take_lock: the holder's line is written only once the plan is known to be
# good (fence_plan_ok): a refused call never hides who held the lock last.
take_lock() {
	exec 9<>"$LOCK" || die "cannot open $LOCK"
	flock -n 9 || die "another driver holds $LOCK: $(cat "$LOCK"). Look at it first (ps -p PID; tail -F its driver.log)"
}
eval "base_$(declare -f fence_plan_ok)"
fence_plan_ok() {
	local others
	base_fence_plan_ok
	others=$(owing | grep -Fv "OWES FINISH $FRUN (" || true)
	if [ -n "$others" ] && [ "$ACTION" != finish ]; then die 'another run owes its finish: that comes first'; fi
	echo "pid $$, $FRUN $ACTION since $(stamp), log $E/driver.log" >"$LOCK"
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

# journal: start_guest does not look at the answer, so a guest that could not
# be noted would run without finish knowing whose it is.
eval "base_$(declare -f journal)"
journal() {
	base_journal "$@" && return 0
	[ "$*" != 'intent guest-started' ] || { WHY='the start of the guest could not be noted'; exit 1; }
	return 1
}
# could_return is the last step before Rocky's stop. The window's start must be
# on the disk by then, or no later finish would act.
eval "base_$(declare -f could_return)"
could_return() {
	[ "$APPLY" = 0 ] || [ "$(marked window)" = started ] || { say 'FAIL the start of the window was not noted'; return 1; }
	base_could_return
}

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
	"$TOOL" plan -run "$FRUN" -root "$ROOT" -number $((10#$n)) -logged "$before" "${TRIM[@]}" >"$D/round.json" || return 1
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
	pc_host cut "$pid" "$start" apply || { end_recorder; say 'FAIL the guest was not cut'; return 1; }
	guests_gone 60 || { end_recorder; say 'FAIL the guest is not gone'; return 1; }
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
	in_guest "$STEP_MAX" verify "$n" >"$D/verify.new" || return 1
	mv "$D/verify.new" "$D/verify.json"
}

# sofar: a loss ends the window at once, so that nothing runs over it.
sofar() {
	local rc=0
	"$TOOL" judge "${TRIM[@]}" "$E" >"$E/verdict.txt" 2>&1 || rc=$?
	case $rc in
	0 | 4) return 0 ;;
	1) say "FAIL the evidence so far (verdict.txt): $(grep -A 1 '^FAIL' "$E/verdict.txt" | sed -n 2p)" ;;
	*) say "FAIL the evidence cannot be judged: $(tail -n 1 "$E/verdict.txt")" ;;
	esac
	return 1
}

run_case() {
	local name=$1
	C=$1 D=$E/$1
	say "== case $C"
	if [ "$APPLY" = 0 ]; then
		start_guest
		case $C in
		cut-*) say '+ make the volumes, write under the recorder; f3: power-cut-host.sh cut PID START apply; start hfs-test0 again; verify' ;;
		*) say "+ $C, as in docs/lab/Power-cut.md" ;;
		esac
		return 0
	fi
	[ $(($(now) - STOPPED_AT)) -lt "$LIMIT" ] || { say "STOP: $LIMIT s since Rocky stopped; no new case"; return 1; }
	mkdir "$D" && up || return 1
	case $C in
	cut-*) case_cut "${C#cut-}" ;;
	*) "case_$C" ;;
	esac || { say "FAIL case $name"; return 1; }
	sofar || return 1
	mark "$name" passed
	say "PASS case $name"
}

# --- the window ---------------------------------------------------------------------------------

eval "base_$(declare -f fence_window)"
fence_window() {
	local rc=0
	if [ "$APPLY" = 1 ] && [ "$(marked window)" = none ]; then
		echo "$E" >>"$OWES" && sync "$OWES" || die "cannot write $OWES"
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
		"$dir/hfs-powercut" judge "${@/#--trim/-trim}"
		exit
	fi
	fence_main "$@"
fi
