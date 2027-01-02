#!/bin/bash
# power-cut-window.sh (task o55): the workstation driver of the power-cut test
# of the storage core. docs/lab/Power-cut.md binds; read it first.
#
#   power-cut-window.sh plan   --run RUN --bin LINUX --guest-bin FREEBSD [--daemon-bin FREEBSD] [--bound-bin FREEBSD]
#   power-cut-window.sh facts  --run RUN [the window's options but --apply] [--no-target REASON] (read-only; --no-target: fence-window.sh)
#   power-cut-window.sh window --run RUN [--trim] [--undo] [--first N] [--last N] [--only-cuts | --short]
#                             [--trimmed] [--daemon] [--bound] [--clean OLDRUN]... [--apply]
#                             (--only-cuts: cuts and left; --short: flush as well; --clean: remove the
#                             dataset of that older, finished run from the guest first; plan and facts take it too)
#   power-cut-window.sh finish --run RUN [--apply]        (repeatable)
#   power-cut-window.sh finish --run RUN --close-by-hand REASON [--apply] (a debt that finish cannot end; Rocky runs)
#   power-cut-window.sh owed                              (which run may have left Rocky down; read-only)
#   power-cut-window.sh judge  [--trim] [--undo] [--trimmed] [--daemon] EVIDENCE... (offline)
#
# --trimmed and --daemon (homelabfs of --daemon-bin) are the later window of
# docs/lab/Power-cut-trim-window.md. --bound (the test binary of --bound-bin) is no part of
# it: it cuts nothing, and power-cut-vm.sh runs it without a wait for Rocky.
#
# RUN is power-cut-YYYYMMDD-rN. --evidence DIR and --private DIR replace
# docs/lab/results/YYYYMMDD-power-cut-rN and $HOME/hfs-RUN (the binaries).
# Log, Rocky's stop and start, the guest's start and stop and `finish` are
# fence-window.sh's, the lock and what a run owes fence-owed.sh's, both sourced
# unchanged. So are the exit codes: 0 passed, 1 STOP, 2 refused, 3 a dry run.
# judge has its own: 0 PASS, 1 FAIL, 4 INCONCLUSIVE.
# The only VM this ever powers off hard is hfs-test0, by power-cut-host.sh.
# shellcheck disable=SC2034 # fence-window.sh and nfs7-window.sh use them.
# shellcheck source=tools/lab/fence-window.sh
source "$(dirname "${BASH_SOURCE[0]}")/fence-window.sh"

FENCE_TOOLS=(tools/lab/power-cut-window.sh tools/lab/power-cut-host.sh tools/lab/power-cut-guest.sh
	tools/lab/fence-window.sh tools/lab/fence-owed.sh tools/lab/fence-host.sh tools/lab/nfs7-window.sh tools/lab/nfs7-rocky.sh
	tools/lab/vms.sh tools/lab/rocky-iormesh-check.sh docs/lab/f3-known_hosts docs/lab/rocky-known_hosts)
LIMIT=${HFS_POWERCUT_LIMIT:-5400} # no new case later than this after Rocky's stop
MEASURE=${HFS_POWERCUT_MEASURE:-3600} # no new measurement (j0, bench) later than this: "full" still has to begin
READY=${HFS_POWERCUT_READY:-1200} # the recorder has its own, shorter bounds: 15 and 3 min
STEP_MAX=${HFS_POWERCUT_STEP:-900} # one step in the guest
FILL_MAX=${HFS_POWERCUT_FILL:-1800} # one step of "full", which writes about 200 MB
TRACE=${HFS_POWERCUT_TRACE:-60}     # one trace of "flush"; its appends begin within 3/4 of it
GONE=${HFS_POWERCUT_GONE:-60}      # from the call of the cut until the guest is gone
ASK=${HFS_POWERCUT_ASK:-300}       # how long a question without an answer is repeated
APPENDS=200
# What a run may write on f3, in sixteenths of a GiB (room_wanted).
ROUND=8 TRIMMED=8 UNDONE=8 MEASURED=176 FLOORED=5 SERVED=5
CLEAN=()   # the older runs whose datasets are removed before setup
LEFTOUT='' # what a slow disk left no time for
LASTCUT='' LOST=0 # the last round whose cut was logged; 1 once a loss was judged
GBIN='' DBIN='' BBIN='' BOUND=0 OPT=() FIRST=1 LAST=12 ONLYCUTS=0 SHORT=0 WITHOUT='' RECORDER='' ROOT='' TOOL='' GPID='' GSTART=''

fence_usage() {
	sed -n '5,14p' "${BASH_SOURCE[0]}" >&2
	owing >&2
	exit 2
}
fence_parse() {
	ACTION=${1-}
	[ $# -gt 0 ] && shift
	while [ $# -gt 0 ]; do
		case $1 in
		--apply) APPLY=1 AF=(--apply) ;;
		--trim | --undo | --trimmed | --daemon) OPT+=("$1") ;;
		--bound) BOUND=1 ;;
		--only-cuts) ONLYCUTS=1 ;;
		--short) SHORT=1 ;;
		--run | --bin | --guest-bin | --daemon-bin | --bound-bin | --evidence | --private | --first | --last | --clean | --close-by-hand)
			[ $# -ge 2 ] || fence_usage
			case $1 in
			--run) FRUN=$2 ;; --bin) BIN=$2 ;; --guest-bin) GBIN=$2 ;; --evidence) E=$2 ;;
			--daemon-bin) DBIN=$2 ;; --bound-bin) BBIN=$2 ;;
			--private) PRIV=$2 ;; --first) FIRST=$2 ;; --last) LAST=$2 ;; --clean) CLEAN+=("$2") ;;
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
	[ "${#CLEAN[@]}" = 0 ] || [ "$ACTION" != finish ] || fence_usage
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
	# is last: its FAIL would end the window before the measurements.
	mapfile -t CASES < <(seq -f 'cut-%02g' "$FIRST" "$LAST")
	CASES+=(left)
	[ "$ONLYCUTS" = 1 ] || CASES=(flush "${CASES[@]}")
	[ "$BOUND" = 0 ] || CASES+=(bound)
	[ "$ONLYCUTS$SHORT" != 00 ] || CASES+=(j0 bench full)
	[ "$ONLYCUTS$SHORT" != 11 ] || fence_usage # which of the two was meant?
	[ "$ONLYCUTS" = 0 ] || WITHOUT=' --only-cuts: without flush, j0, bench and full'
	[ "$SHORT" = 0 ] || WITHOUT=' --short: without j0, bench and full'
}
# say: a window that left cases out says so in its last line, which fence-window.sh
# prints. Nobody may read it as a whole window's.
eval "base_$(declare -f say)"
say() { if [ "$*" = 'RESULT PASS window' ]; then base_say "$*$WITHOUT${LEFTOUT:+; left out for want of time: $LEFTOUT}"; else base_say "$@"; fi; }
# left_out WHAT WHY: the window goes on without it. What it had to show is missing in
# the evidence, and the judge counts.
left_out() {
	say "NOTE $1 is left out: $2"
	LEFTOUT="${LEFTOUT:+$LEFTOUT, }$1"
}
late() { [ $(($(now) - STOPPED_AT)) -ge "$1" ]; } # late SECONDS after Rocky's stop

# check_step: no step but finish while another run owes one. A window whose cut
# points this build does not have is refused here, while Rocky runs.
eval "base_$(declare -f check_step)"
check_step() {
	[ "$ACTION" != facts ] || [ -z "$(owing)" ] || die 'another run owes its finish: that comes first'
	base_check_step
	check_clean
	[ "$ACTION" != window ] || planned_extras
	[ "$ACTION" != window ] || "$TOOL" plan -run "$FRUN" -root "$ROOT" -number "$FIRST" "${OPT[@]}" >/dev/null ||
		die 'the reviewed hfs-powercut cannot plan this window'
	[ "$ACTION" != window ] || facts_cover
}
# with OPTION: this window was asked for with it.
with() { [[ " ${OPT[*]} " == *" $1 "* ]]; }
# extras: the binaries besides the tool that this window needs in the guest.
extras() {
	if with --daemon; then echo homelabfs; fi
	if [ "$BOUND" = 1 ]; then echo storagecrash.test; fi
}
planned_extras() {
	local x
	for x in $(extras); do
		grep -q "/$x\.freebsd\$" "$E/plan.sha256sums" 2>/dev/null || die "this window needs $x in the guest: plan did not get it (--daemon-bin, --bound-bin)"
	done
}
# facts_cover: facts asked f3 for the room of these cases, or of more. A dry run
# without facts has nothing to compare.
facts_cover() {
	local want had
	want=$(room_wanted)
	had=$(cat "$E/facts/room-wanted" 2>/dev/null)
	[ -n "$had" ] || [ "$APPLY" = 1 ] || return 0
	[[ $had =~ ^[0-9]+$ ]] && [ "$want" -le "$had" ] ||
		die "this window wants $want GiB on f3, facts asked for ${had:-an unknown number}: run facts again with the options of this window"
}

# age_of RUN: its date and number as one number, to compare; nothing for another name.
age_of() { if [[ $1 =~ ^power-cut-([0-9]{8})-r([0-9]{1,2})$ ]]; then printf '%s%02d\n' "${BASH_REMATCH[1]}" "$((10#${BASH_REMATCH[2]}))"; fi; }
# folder_of RUN: its evidence, beside this run's.
folder_of() { echo "$(dirname "$E")/${1:10:8}-power-cut-${1##*-}"; }
# check_clean: each run of --clean is an older one, and its evidence says that its
# finish passed. All of them are checked before anything is done.
check_clean() {
	local old age dir seen=' '
	for old in "${CLEAN[@]}"; do
		age=$(age_of "$old")
		[ -n "$age" ] || die "--clean wants the exact name of a run, power-cut-YYYYMMDD-rN, not '$old'"
		[ "$old" != "$FRUN" ] || die "--clean $old: that is this run"
		[ "$age" -lt "$(age_of "$FRUN")" ] || die "--clean $old: not older than this run"
		[[ $seen != *" $old "* ]] || die "--clean $old: named twice"
		seen="$seen$old "
		dir=$(folder_of "$old")
		[ -d "$dir" ] || die "--clean $old: its evidence $dir is not there"
		[ "$(cat "$dir/run" 2>/dev/null)" = "$old" ] || die "--clean $old: $dir is not the evidence of that run"
		[ "$(debt_of "$dir")" = 'done' ] || die "--clean $old: $dir/state does not say 'finish passed'"
	done
}
# clean_look: what the evidence says of each run that --clean will destroy. It refuses
# nothing: the operator decides, before Rocky stops.
clean_look() {
	local old dir d out all state unread
	for old in "${CLEAN[@]}"; do
		dir=$(folder_of "$old")
		state=$(awk '$2 == "window" {s = $3} END {print s ? "window " s : "no window in its state"}' "$dir/state")
		all=$(grep -E '^[A-Z]+ all\b' "$dir/verdict.txt" 2>/dev/null | tail -n 1)
		say "--clean $old: $state; its verdict.txt: ${all:-has no verdict on the whole}"
		out=$("$TOOL" judge "$dir" 2>&1)
		all=$(grep -E '^[A-Z]+ all$' <<<"$out") || all="no verdict ($(tail -n 1 <<<"$out"))"
		unread=$(sed -n 's/^ *\([0-9]*\) rebuilds are not explained$/\1/p' <<<"$out")
		[ "${all#no verdict}" = "$all" ] || unread='an unknown number of'
		say "  judged now, alone: $all; ${unread:-0} rebuilds are not explained"
		unread=''
		for d in "$dir"/cut-[0-9][0-9]; do
			[ ! -e "$d/round.json" ] || [ -s "$d/verify.json" ] || unread="$unread ${d##*/}"
		done
		[ -z "$unread" ] || say "  never verified, so nobody has read these volumes:$unread"
	done
}
clean_plan() {
	local old
	clean_look
	for old in "${CLEAN[@]}"; do say "+ once hfs-test0 runs, before setup: list hfsdata0/pc-$old into clean/, check it, destroy it with its snapshots"; done
}
eval "base_$(declare -f fence_close)"
fence_close() {
	base_fence_close || return 1
	say '(This driver put no key and no helper on f3.)'
}

for_freebsd() { [[ $(head -c 8 "$2" | od -An -tu1) =~ ^\ *127\ +69\ +76\ +70\ +2\ +1\ +1\ +9$ ]] || die "$1 is no FreeBSD binary"; }
fence_plan() {
	local c
	for c in ssh python3 sha256sum flock timeout tail sync; do type -P "$c" >/dev/null || die "this workstation has no $c"; done
	[ -f "$BIN" ] && [ -f "$GBIN" ] || die 'plan needs --bin and --guest-bin (hfs-powercut for this workstation and for FreeBSD)'
	for_freebsd --guest-bin "$GBIN"
	[ -z "$DBIN" ] || for_freebsd --daemon-bin "$DBIN"
	[ -z "$BBIN" ] || for_freebsd --bound-bin "$BBIN"
	[ ! -e "$E/plan.sha256sums" ] || die "$E is used: a run number and its folder are never reused"
	check_clean
	mkdir -p "$E"
	(umask 077 && mkdir "$PRIV") || die "cannot make $PRIV"
	cp "$BIN" "$TOOL" && cp "$GBIN" "$TOOL.freebsd" || die "cannot copy to $PRIV"
	[ -z "$DBIN" ] || cp "$DBIN" "$PRIV/homelabfs.freebsd" || die "cannot copy to $PRIV"
	[ -z "$BBIN" ] || cp "$BBIN" "$PRIV/storagecrash.test.freebsd" || die "cannot copy to $PRIV"
	echo "$FRUN" >"$E/run"
	git -C "$REPO" rev-parse HEAD >"$E/commit" 2>/dev/null || echo unknown >"$E/commit"
	(cd "$REPO" && sha256sum "${FENCE_TOOLS[@]}") >"$E/plan.sha256sums"
	for c in "$TOOL" "$PRIV"/*.freebsd; do echo "$(sha_of "$c")  ${c/#"$HOME/"/"$TILDE"}" >>"$E/plan.sha256sums"; done
	note_plan
	say "plan $E/plan.sha256sums sha256 $(sha_of "$E/plan.sha256sums")"
	clean_plan
}

# --- facts ------------------------------------------------------------------------

pc_host() { f3_tool power-cut-host.sh "$@"; }
# room_wanted: GiB that must be free on f3 for the guest's disk: what the planned rounds
# and cases need, a margin, and the 5 GiB that every case wants free before it begins.
# Each number below is in sixteenths of a GiB and has its margin in it. Measured on f3 as
# bytes free before each case (docs/lab/Power-cut-room.md has the table):
#   ROUND     a plain round: 0.33 GiB in the r4 of 2026-12-24, 0.45 the worst; 0.5 wanted
#   MEASURED  j0 and bench: 4.2 GiB; and full, which ends after the last reading:
#             5 volumes of about 200 MB; twice that is wanted
#   TRIMMED   what --trim adds: a round of r5 took 0.40 GiB, 0.63 the worst; 1.0 wanted
# Not measured on f3:
#   UNDONE    what --undo adds: one volume that fills a journal dataset of 96 MiB, as in
#             full, where that is about 200 MB, so one more plain round
#   FLOORED   what --trimmed adds, and
#   SERVED    what --daemon adds. A round with both needs 0.75 GiB: the commands that r92
#             counted in the VM at the price that r4 and r5 paid for theirs give 0.48 GiB,
#             and 0.75 with the most frames and the worst error of that sum. Half of the
#             need is the margin, so 1.125 GiB are wanted for a round, never less
# flush and bound (12 MB) write next to nothing. The 15 GiB before j0 are below MEASURED + 5.
room_wanted() {
	local each=$ROUND parts
	! with --trim || each=$((each + TRIMMED))
	! with --undo || each=$((each + UNDONE))
	! with --trimmed || each=$((each + FLOORED))
	! with --daemon || each=$((each + SERVED))
	parts=$(((LAST - FIRST + 1) * each))
	[ "$ONLYCUTS$SHORT" != 00 ] || parts=$((parts + MEASURED))
	echo $(((parts + 15) / 16 + 5))
}
host_facts() {
	room_wanted >"$E/facts/room-wanted" || return 1
	pc_host facts "$(cat "$E/facts/room-wanted")" >"$E/facts/power-cut.txt" 2>&1 || { grep -E '^(BAD|REFUSED)' "$E/facts/power-cut.txt"; return 1; }
	grep -E '^(disk1|config|OK disk1)' "$E/facts/power-cut.txt"
}
eval "base_$(declare -f fence_facts)"
fence_facts() {
	base_fence_facts || return 1
	FAILS=0
	need "what the test needs on f3, $(room_wanted) GiB for these cases among it (facts/power-cut.txt)" host_facts
	guest_room
	# Nothing is installed on f3. The shared window asks for that step, so
	# the facts stand for it.
	if [ "$FAILS" = 0 ]; then
		echo "$(now) install passed" >>"$E/state"
	else
		mark facts failed
		return 1
	fi
}

# guest_room: whether setup will find its room in the guest's pool. The guest is off, so
# the newest evidence with a number answers, and a NOTE is all that this can be.
guest_room() {
	local quota at from='' have
	quota=$(sed -n 's/^QUOTA=\([0-9]*\) .*/\1/p' "$LAB/power-cut-guest.sh")
	at=$(dirname "$E")
	from=$(find "$at" -mindepth 2 -maxdepth 2 -path '*-power-cut-r*/guest-free.txt' | sort -V | tail -n 1)
	[ -n "$from" ] || { say "NOTE no evidence says what is free in the guest's pool; setup wants $quota GiB and refuses after Rocky's stop. Each run keeps its dataset: --clean OLDRUN"; return 0; }
	# The last record of the file counts: "WHEN available N", then "WHEN used DATASET N".
	have=$(awk -v clean=" ${CLEAN[*]/#/hfsdata0/pc-} " '$2 == "available" {n = $3} $2 == "used" && index(clean, " " $3 " ") {n += $4} END {printf "%.0f\n", n}' "$from")
	[ "$have" -lt $((quota * 1073741824)) ] || return 0
	say "NOTE setup wants $quota GiB in the guest's pool and would find about $((have / 1048576)) MiB${CLEAN[*]:+ after --clean ${CLEAN[*]}} (${from#"$at"/}): name more with --clean"
}

# No key is ever put on f3 by this driver.
key_off() { :; }

# --- the guest --------------------------------------------------------------------------

# in_guest SECONDS ACTION ARGS: power-cut-guest.sh for this run. The guest itself ends
# it after SECONDS, with status 124, so that nothing of it goes on there.
in_guest() {
	local max=$1 action=$2 args
	shift 2
	args=$(safe_args "$action" "$FRUN" "$@") || exit 2
	FENCE_CALL=$((max + 30)) ssh "${GUEST[@]:1}" "timeout -k 10 $max /bin/sh -s -- $args" <"$LAB/power-cut-guest.sh"
}
put() { "${GUEST[@]}" "cat >$ROOT/$2 && sync" <"$1"; }
# clean_old: the datasets of --clean go, before setup asks for its room. Every one is
# looked at, and its list is on the disk here, before the first is destroyed.
clean_old() {
	local old
	[ "${#CLEAN[@]}" != 0 ] || return 0
	mkdir -p "$E/clean" || return 1
	for old in "${CLEAN[@]}"; do
		in_guest 120 look "$old" >"$E/clean/$old.before" 2>&1 && sync "$E/clean/$old.before" "$E/clean" || {
			tail -n 3 "$E/clean/$old.before"
			say "STOP: $old cannot be cleaned (clean/$old.before); nothing was destroyed"
			return 1
		}
	done
	for old in "${CLEAN[@]}"; do
		journal "intent clean $old" || return 1
		in_guest "$STEP_MAX" clean "$old" >"$E/clean/$old.after" 2>&1 || {
			tail -n 3 "$E/clean/$old.after"
			say "STOP: $old is not cleaned, or gave no answer (clean/$old.after)"
			return 1
		}
		grep -E '^(OK|NOTE)' "$E/clean/$old.after"
	done
	note_free after-clean
}
# note_free WHEN: what is free in the guest's pool, for the facts of a next run. It
# ends nothing.
note_free() {
	local out
	if out=$(in_guest 40 free 2>/dev/null) && [[ $out =~ ^available\ [0-9]+ ]]; then
		sed "s/^/$1 /" <<<"$out" >>"$E/guest-free.txt"
	else
		say "NOTE the guest did not say what is free in its pool ($1)"
	fi
}
up() { # the guest runs, with the run's dataset and tool
	local x
	if [ -z "$GPID" ] || ! [ "$(host guest 2>/dev/null)" = "$GPID $GSTART" ]; then start_guest || return 1; fi
	[ ! -f "$E/guest-ready" ] || return 0
	clean_old || return 1
	# The guest's own disk has UFS: a clean point before the first cut.
	in_guest 300 setup >"$E/guest-setup.txt" 2>&1 || { tail -n 3 "$E/guest-setup.txt"; return 1; }
	FENCE_CALL=600 put "$TOOL.freebsd" bin/hfs-powercut.new || return 1
	in_guest 300 tool "$(sha_of "$TOOL.freebsd")" || return 1
	for x in $(extras); do
		FENCE_CALL=600 put "$PRIV/$x.freebsd" "bin/$x.new" && in_guest 300 extra "$x" "$(sha_of "$PRIV/$x.freebsd")" || return 1
	done
	touch "$E/guest-ready"
}

# --- the cases ----------------------------------------------------------------------------

# traced NAME [-nosync]: APPENDS appends in the guest while f3 traces its bhyve. A
# guest too slow for them says how many it did; if it had not answered when the trace
# can have ended, NAME.late says so. Both are for the judge and end nothing.
traced() {
	local name=$1 tracer t0 rc=0
	shift
	t0=$(now) # before the trace begins: it does not end before t0 + TRACE
	: >"$D/$name.txt" # it exists before grep looks, whose complaint would name a local path in the log
	pc_host syncs "$GPID" "$GSTART" "$TRACE" >"$D/$name.txt" 2>&1 8>&- {LOCK_FD}>&- &
	tracer=$!
	until grep -q '^READY' "$D/$name.txt"; do
		kill -0 "$tracer" 2>/dev/null && [ $(($(now) - t0)) -lt 30 ] || { tail -n 1 "$D/$name.txt"; return 1; }
		sleep 0.2
	done
	guest_ssh "timeout $((TRACE * 11 / 12)) $ROOT/bin/hfs-powercut appends -dir $ROOT/append-$name -n $APPENDS -within $((TRACE * 3 / 4))s $*" >"$D/$name.done" || rc=$?
	[ $(($(now) - t0)) -lt $((TRACE - 1)) ] || touch "$D/$name.late"
	case $rc in
	124) # one append hangs
		say "NOTE $name: the appends did not end within the trace"
		echo 0 >"$D/$name.done"
		rc=0
		;;
	esac
	wait "$tracer" || rc=1
	return "$rc"
}
case_flush() {
	local fd args=()
	traced synced && traced control -nosync || return 1
	fd=$(awk '$1 == "FD" {print $2}' "$D/synced.txt")
	[[ $fd =~ ^[0-9]+$ ]] && [ "$fd" = "$(awk '$1 == "FD" {print $2}' "$D/control.txt")" ] || { say 'FAIL no single descriptor of disk1.img'; return 1; }
	[ ! -e "$D/synced.late" ] || args+=(-synced-late)
	[ ! -e "$D/control.late" ] || args+=(-control-late)
	"$TOOL" flush-count "${args[@]}" -fd "$fd" -n "$APPENDS" -synced "$D/synced.txt" -control "$D/control.txt" \
		-synced-done "$(cat "$D/synced.done")" -control-done "$(cat "$D/control.done")" >"$D/flush.json"
}

case_full() {
	local k size
	for k in 1 2 3 4 5; do
		if [ "$k" -gt 1 ] && late "$LIMIT"; then
			left_out "full from attempt $k on" "$LIMIT s since Rocky stopped"
			return 0
		fi
		size=128K # the default, for the frames a client sends
		[ "$k" -lt 4 ] || size=16K # with pads (firstPadded in full.go): only there can a write fail inside a frame
		in_guest "$FILL_MAX" fill "$k" "$size" >"$D/fill-$k.json" || return 1
		in_guest "$FILL_MAX" refill "$k" >"$D/attempt-$k.json" || return 1
	done
}

# measured FILE ACTION ARGS: one measurement, added to FILE. It has no verdict, so one
# that a slow disk does not end in time is left out. 1 if it failed.
measured() {
	local file=$1 rc=0
	shift
	if late "$MEASURE"; then
		left_out "$*" "$MEASURE s since Rocky stopped"
		return 0
	fi
	in_guest "$STEP_MAX" "$@" >"$D/step.out" || rc=$?
	case $rc in
	0) cat "$D/step.out" >>"$file" ;;
	124) left_out "$*" "not done after $STEP_MAX s" ;;
	*) cat "$D/step.out"; return 1 ;;
	esac
	rm "$D/step.out"
}
case_j0() {
	measured "$D/64.json" j0 64 || return 1
	if [ -e "$D/64.json" ]; then
		measured "$D/1024.json" j0 1024
	else
		left_out 'j0 1024' 'it writes as much as j0 64'
	fi
}

# case_bound: measurements 1 and 2 of plan 6 on ZFS. A bound that does not hold fails its
# test, and that ends the window; the times are only noted. So does a test without its
# numbers: Go says "no tests to run" and exits 0. What was left out for want of time is
# named by measured, and then the case is no PASS either (run_case).
case_bound() {
	measured "$D/redo.txt" bound redo && measured "$D/history.txt" bound history || return 1
	[ ! -e "$D/redo.txt" ] || grep -E 'k=[ 0-9]+:' "$D/redo.txt" || { say 'STOP: bound redo ran without its numbers'; return 1; }
	[ ! -e "$D/history.txt" ] || grep -E 'N=[ 0-9]+:' "$D/history.txt" || { say 'STOP: bound history ran without its numbers'; return 1; }
}

# Each repeat goes through the sizes in the other direction.
case_bench() {
	local rep size kind sizes
	for rep in 1 2; do
		sizes='4K 16K 128K'
		[ "$rep" = 1 ] || sizes='128K 16K 4K'
		for size in $sizes; do
			for kind in payload index; do
				measured "$D/bench.txt" bench "$size" "$kind" "$rep" || return 1
			done
		done
	done
	[ ! -e "$D/bench.txt" ] || grep '^RESULT' "$D/bench.txt"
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
# The recorder writes acks.json when it is told to end: what the writer said until
# then, a refused start for one, is judged also if no cut came.
end_recorder() {
	[ -n "$RECORDER" ] || return 0
	kill "$RECORDER" 2>/dev/null
	wait "$RECORDER"
	RECORDER=''
}
# end_runner is what fence-window.sh calls before every finish: the last moment in
# which the guest can be asked. A repeated finish does not ask again.
end_runner() {
	end_recorder
	[ "$APPLY" = 1 ] && journaled guest-started || return 0
	grep -q '^end ' "$E/guest-free.txt" 2>/dev/null || note_free end
}

# case_cut NN: one round. The writer runs in the guest under the recorder here;
# the guest loses its power when the recorder asks for it.
case_cut() {
	local n=$1 before after=0 pid=$GPID start=$GSTART asked gone last
	last=$(printf '%s/cut-%02d' "$E" $((10#$n - 1)))
	before=0
	if [ -f "$last/verify.json" ]; then before=$("$TOOL" logged -round "$last/round.json" -acks "$last/acks.json") || return 1; fi
	"$TOOL" plan -run "$FRUN" -root "$ROOT" -number $((10#$n)) -logged "$before" "${OPT[@]}" >"$D/round.json" || return 1
	put "$D/round.json" "r$n.json" && in_guest "$STEP_MAX" round "$n" || return 1
	journal "intent cut $n of pid $pid"
	"$TOOL" record -round "$D/round.json" -out "$D" -- "${GUEST[@]}" "$ROOT/bin/hfs-powercut write -round $ROOT/r$n.json" \
		>"$D/record.txt" 2>"$D/writer.err" 8>&- {LOCK_FD}>&- &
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
	(cd "$E" && "$TOOL" judge "${OPT[@]}" .) >"$E/verdict.txt" 2>&1 || rc=$? # no local path in the evidence
	case $rc in
	0 | 4) return 0 ;;
	1) LOST=1; say "FAIL the evidence so far (verdict.txt): $(grep -A 1 '^FAIL' "$E/verdict.txt" | sed -n 2p)" ;;
	*) say "FAIL the evidence cannot be judged: $(tail -n 1 "$E/verdict.txt")" ;;
	esac
	return 1
}

# ask CMD: a question that changes nothing. ssh's 255 and timeout's 124 are no
# answer: it is asked again for ASK seconds. Every other status is the answer.
ask() {
	local t0 rc
	t0=$(now)
	while :; do
		rc=0
		"$@" || rc=$?
		case $rc in 124 | 255) ;; *) return "$rc" ;; esac
		[ $(($(now) - t0)) -lt "$ASK" ] || return "$rc"
		sleep "$TICK"
	done
}
# The pid and start of the guest are read once after each start: one lost call
# must not end the window there either.
eval "base_$(declare -f host)"
host() { if [ "$*" = guest ]; then ask base_host guest; else base_host "$@"; fi; }

# room_for CASE: what the case may write, in GiB, still fits f3. A disk that runs
# full there gives the guest errors that look like losses.
room_for() {
	local gib=5 rc=0 out
	[ "$1" != j0 ] || gib=15
	out=$(ask pc_host space "$gib") || rc=$?
	say "$out"
	case $rc$out in
	0*) return 0 ;;
	1BAD*) say "STOP: no room on f3 for case $1" ;;
	124* | 255*) say "STOP: no answer from f3 about its room for case $1, asked for $ASK s" ;;
	*) say "STOP: f3 cannot say whether it has room for case $1 (status $rc)" ;;
	esac
	return 1
}
one_case() {
	room_for "$C" || return 1
	mkdir "$D" && up || return 1
	case $C in
	cut-*) case_cut "${C#cut-}" ;;
	*) "case_$C" ;;
	esac || {
		say "FAIL case $C"
		# A round that ended early may still have had a start refused.
		[ ! -f "$D/acks.json" ] || sofar
		return 1
	}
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
	local limit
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
	# The last left volume is part of the round before it: it has no limit.
	limit=$LIMIT
	case $C in j0 | bench | bound) limit=$MEASURE ;; esac
	if [ "$C" != left ] && late "$limit"; then
		left_out "$C" "$limit s since Rocky stopped; no new case"
		return 0
	fi
	if ! one_case; then
		early_left
		return 1
	fi
	if [ "$C" = bound ] && { [ ! -e "$D/redo.txt" ] || [ ! -e "$D/history.txt" ]; }; then
		say 'NOTE case bound is no PASS: it has not the numbers of both tests'
		return 0
	fi
	mark "$C" passed
	say "PASS case $C"
}

# --- the window ---------------------------------------------------------------------------------

eval "base_$(declare -f fence_window)"
fence_window() {
	local rc=0
	if [ "$APPLY" = 1 ]; then clean_look; else clean_plan; fi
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
