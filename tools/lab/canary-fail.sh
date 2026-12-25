#!/bin/sh
# canary-fail.sh (task wk5, CN8 of docs/design/Canary-plan.md): what the planned
# failures F1 to F3 need on f3 beside the other tools: the records with f3's
# clock, and the cut of the run's own link with its way back.
# docs/design/Canary-plan/07-failures.md.
#
# Runs on f3 as root, on stdin like the other tools, and once, for `guard`, from
# the copy that `prepare` staged in the run's bin/ (as the dead-man does):
#     ssh f3 "doas -n /bin/sh -s -- ACTION --run RUN [...]" < tools/lab/canary-fail.sh
#
# Actions (began, record, arm, cut, disarm, up: a dry run unless --apply):
#   now                       f3's clock: "NOW SECONDS"
#   began --fail Fn           failures/Fn.began, once: "BEGAN SECONDS"
#   record --fail Fn --ok true|false --ended SECONDS --facts K=V,...
#                             failures/Fn.json, once, in the form of part 5
#   arm --sha S               F2's way back: the guard, detached (daemon(8)) from the
#                             staged copy with SHA-256 S. It outlives ssh and the driver
#   cut --not-after SECONDS   asks the guard to set the host end of the run's pair down.
#                             Refused without a guard that runs, or later than SECONDS
#                             by f3's clock
#   disarm                    no cut is made any more; the guard ends by itself
#   up                        the host end goes up, by hand
#   link                      read-only: the link, the guard, the times
#   guard                     (only from the staged copy) see below
#
# The link. Only hfsnfs7h is ever set down or up: f3's end of the epair that
# nfs7-jail.sh made for this run. Before each change all of this must be true:
# the jail hfsnfs7 has this run's directory as its path, this run's jail journal
# names its apply, and hfsnfs7h is a member of the bridge vm-hfsnfs.
#
# The way back. Cut and guard share one directory, failures/link/turn: mkdir is
# atomic, so exactly one of them makes it.
# - `cut` makes it and waits. The guard sees it and does both itself, one after the
#   other: the link down, and up CUT_S seconds later. It tries until it reads the
#   flag UP and looks for SETTLE_S more. A cut that is held up holds up its own way
#   back with it, and never comes after it (W7 of the review of wk5).
# - If no cut came within ARM_S seconds, the guard makes it itself and ends: from
#   then on no cut can begin. So there is no moment with a cut and no guard.
# The guard counts its own seconds: a clock that is set does not make the cut longer.
#
# It sends no signal, removes nothing but its own FILE.new.PID, and touches no other interface, no pf rule and no setting.
# Exit status: 0 done, 1 failed, 2 refused or usage (then nothing was changed).
set -u

ROOT=
JAIL=hfsnfs7
HEND=hfsnfs7h
BRIDGE=vm-hfsnfs
ARM_S=60
CUT_S=60
SETTLE_S=30
ASKED_S=30 # how long `cut` waits for the guard's answer
GIVE_UP_S=1800

ACTION='' RUN='' APPLY=0 FAIL='' OK='' ENDED='' FACTS='' SHA='' LATEST=''

usage() {
	echo 'Usage: canary-fail.sh {now|began|record|arm|cut|disarm|up|link} --run canary-YYYYMMDD-rN [--fail F1|F2|F3] [--ok true|false] [--ended S] [--facts K=V,...] [--sha S] [--not-after S] [--apply]' >&2
	exit 2
}
say() { printf '%s\n' "$*"; }
refuse() { say "REFUSED $*"; exit 2; }
fail() { say "FAIL $*"; exit 1; }
now() { date +%s; }
# iso SECONDS: FreeBSD's date has -r, GNU's (the tests) has -d.
iso() { date -u -r "$1" +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -d "@$1" +%Y-%m-%dT%H:%M:%SZ; }
number() { case $1 in '' | *[!0-9]*) return 1 ;; esac; [ "${#1}" -le 11 ]; }
note() { say "$(iso "$(now)") $*" >>"$LINK/guard.log" || true; }

# put FILE TEXT: FILE with this one line, once: whole or not at all.
put() {
	made=0
	say "$2" >"$1.new.$$" && ln "$1.new.$$" "$1" 2>/dev/null || made=1
	unlink "$1.new.$$" 2>/dev/null || true
	return "$made"
}

parse() {
	ACTION=${1-}
	[ $# -gt 0 ] && shift
	while [ $# -gt 0 ]; do
		case $1 in
		--apply) APPLY=1 ;;
		--run | --fail | --ok | --ended | --facts | --sha | --not-after)
			[ $# -ge 2 ] || usage
			case $1 in --run) RUN=$2 ;; --fail) FAIL=$2 ;; --ok) OK=$2 ;; --ended) ENDED=$2 ;; --facts) FACTS=$2 ;; --sha) SHA=$2 ;; --not-after) LATEST=$2 ;; esac
			shift
			;;
		*) usage ;;
		esac
		shift
	done
	# One line, and of the form: a name with a line end would pass grep (R4 of rk5).
	case $RUN in canary-*) ;; *) usage ;; esac
	case ${RUN#canary-} in *[!0-9r-]*) usage ;; esac
	say "$RUN" | grep -Eqx 'canary-[0-9]{8}-r[0-9]{1,3}' || usage
	RUNDIR=$ROOT/var/tmp/hfs-nfs7-$RUN
	OUT=$RUNDIR/failures
	LINK=$OUT/link
	STAGED=$RUNDIR/bin/canary-fail.sh
}

need_fail() { case $FAIL in F1 | F2 | F3) ;; *) usage ;; esac; }
folder() { [ -d "$RUNDIR/bin" ] && (umask 077 && mkdir -p "$OUT") || fail "$OUT cannot be made"; }

# --- the records -------------------------------------------------------------------------------

do_began() {
	need_fail
	[ "$APPLY" = 1 ] || { say "+ $OUT/$FAIL.began: f3's clock, once"; return 0; }
	on_time
	folder
	t=$(now)
	put "$OUT/$FAIL.began" "$t" || refuse "$OUT/$FAIL.began is there already, or cannot be written: a planned failure is made once"
	say "BEGAN $t"
}

# on_time: not later than --not-after, by f3's clock (D45): a call that ssh held up changes nothing.
on_time() {
	[ -n "$LATEST" ] || return 0
	number "$LATEST" || usage
	[ "$(now)" -le "$LATEST" ] || refuse "f3's clock is past $LATEST: a round is due, and this call came too late (D45). Nothing was changed"
}

# facts_json: K=V,K=V as JSON. A value is a whole number, true or false; anything else is refused.
facts_json() {
	say "$FACTS" | tr ',' '\n' | awk -F= '
		$0 == "" { next }
		NF != 2 || $1 !~ /^[a-z_]+$/ || $2 !~ /^([0-9]+|true|false)$/ || seen[$1]++ { bad = 1 }
		{ out = out (out == "" ? "" : ", ") "\"" $1 "\": " $2 }
		END { if (bad) exit 1; print "{" out "}" }'
}

do_record() {
	need_fail
	case $OK in true | false) ;; *) usage ;; esac
	number "$ENDED" || usage
	facts=$(facts_json) || usage
	[ "$APPLY" = 1 ] || { say "+ $OUT/$FAIL.json: ok $OK, facts $facts"; return 0; }
	b=$(cat "$OUT/$FAIL.began" 2>/dev/null) && number "$b" || fail "$OUT/$FAIL.began is not there: when $FAIL began is not known, so no record is written"
	[ "$ENDED" -ge "$b" ] && [ "$ENDED" -le "$(now)" ] || fail "the end $ENDED is before the begin $b, or in the future: no record is written"
	put "$OUT/$FAIL.json" "{\"began\": \"$(iso "$b")\", \"ended\": \"$(iso "$ENDED")\", \"facts\": $facts, \"failure\": \"$FAIL\", \"ok\": $OK, \"run\": \"$RUN\"}" ||
		refuse "$OUT/$FAIL.json is there already, or cannot be written: a record is written once"
	say "RECORD $FAIL ok=$OK"
}

# --- the link ----------------------------------------------------------------------------------

# state: UP, DOWN, ABSENT (ifconfig does not know the name) or UNREAD.
state() {
	i=$(ifconfig "$HEND" 2>&1) || { case $i in *'does not exist'*) say ABSENT ;; *) say UNREAD ;; esac; return 0; }
	case $i in
	"$HEND: flags="*'<UP,'* | "$HEND: flags="*'<UP>'*) say UP ;;
	"$HEND: flags="*'<'*'>'*) say DOWN ;;
	*) say UNREAD ;;
	esac
}

# ours: 0 the pair is this run's; 1 it is not (WHY); 2 it could not be read.
ours() {
	p=$(jls -j "$JAIL" path 2>/dev/null) || { WHY="the jail $JAIL is not there, or was not read"; return 2; }
	[ "$p" = "$RUNDIR" ] || { WHY="the jail $JAIL has the path $p, not this run's"; return 1; }
	grep -q ' intent jail-apply' "$ROOT/var/tmp/hfs-nfs7-keep/$RUN/jail.journal" 2>/dev/null || { WHY="this run's jail journal does not name its apply"; return 1; }
	m=$(ifconfig "$BRIDGE" 2>/dev/null) || { WHY="the bridge $BRIDGE was not read"; return 2; }
	say "$m" | awk -v e="$HEND" '$1 == "member:" && $2 == e {f = 1} END {exit !f}' || { WHY="$HEND is no member of $BRIDGE"; return 1; }
}

# guard_runs: the recorded process is this run's guard at this moment.
guard_runs() {
	GPID=$(cat "$LINK/guard.pid" 2>/dev/null) && number "$GPID" || return 1
	case $(ps -ww -o args= -p "$GPID" 2>/dev/null) in *"/bin/canary-fail.sh guard --run $RUN "*) return 0 ;; esac
	return 1
}

link() {
	say "LINK $(state)"
	if guard_runs; then say "GUARD runs PID $GPID"; else say "GUARD no"; fi
	say "TURN $(if [ -d "$LINK/turn" ]; then cut -d" " -f1 "$LINK/turn/owner" 2>/dev/null || say taken; else say none; fi)"
	for f in down up; do say "$f $(cat "$LINK/$f" 2>/dev/null || say -)"; done | tr '[:lower:]' '[:upper:]'
	say "NOW $(now)"
	say '== end'
}

do_arm() {
	[ -n "$SHA" ] || usage
	ours || refuse "$WHY: no link of this run"
	[ "$(state)" = UP ] || refuse "$HEND is $(state), not UP: nothing is armed"
	[ "$( (sha256 -q "$STAGED" 2>/dev/null || sha256sum "$STAGED") | cut -c1-64)" = "$SHA" ] || refuse "$STAGED is not the reviewed file"
	[ "$APPLY" = 1 ] || { say "+ daemon -f /bin/sh $STAGED guard --run $RUN --apply: the link goes up $CUT_S s after a cut"; return 0; }
	folder
	if [ -d "$LINK" ]; then
		! guard_runs || refuse "a guard of this run runs already (PID $GPID)"
		[ ! -e "$LINK/down" ] && [ ! -e "$OUT/F2.began" ] || refuse "this run cut its link before: F2 is made once"
		mv "$LINK" "$LINK.$(now)" || fail "$LINK cannot be moved away"
	fi
	mkdir -m 0700 "$LINK" || fail "$LINK cannot be made"
	daemon -f /bin/sh "$STAGED" guard --run "$RUN" --apply || fail "daemon(8) did not start the guard"
	n=0
	until guard_runs; do
		[ "$n" -lt 10 ] || fail "no guard is seen after 10 s: the link is not cut"
		sleep 1
		n=$((n + 1))
	done
	say "PASS arm PID $GPID"
}

# take WHO: the turn, by one caller only.
# Its owner's line comes whole, after the directory: by a rename.
take() { mkdir "$LINK/turn" 2>/dev/null && say "$1" >"$LINK/turn/new" && mv "$LINK/turn/new" "$LINK/turn/owner"; }

do_cut() {
	number "$LATEST" || usage
	ours || refuse "$WHY: no link of this run"
	[ "$(state)" = UP ] || refuse "$HEND is $(state), not UP"
	[ "$APPLY" = 1 ] || { say "+ ifconfig $HEND down (the guard puts it up $CUT_S s later)"; return 0; }
	guard_runs || refuse "no guard runs: the link is not cut without its way back"
	on_time
	take "cut $LATEST" || refuse "the guard's time to wait for a cut is over, or a cut was made: nothing is cut"
	n=0
	until [ -e "$LINK/answer" ]; do
		[ "$n" -lt "$ASKED_S" ] || fail "the guard did not say within $ASKED_S s that the link is down; it sets it up again itself, whenever it was"
		sleep 1
		n=$((n + 1))
	done
	a=$(cat "$LINK/answer")
	[ "$a" = cut ] || fail "the guard did not cut: $a"
	say "BEGAN $(cat "$OUT/F2.began")"
	say 'PASS cut'
}

# lower: the guard's cut. 1: nothing was set down, or it is up again by the caller's guard_up. WHY says which.
lower() {
	ours || return 1
	[ "$(state)" = UP ] || { WHY="$HEND is not UP"; return 1; }
	l=$(sed -n 's/^cut \([0-9][0-9]*\)$/\1/p' "$LINK/turn/owner")
	number "$l" && [ "$(now)" -le "$l" ] || { WHY="f3's clock is past ${l:-an unknown time}: a round is due (D45)"; return 1; }
	put "$OUT/F2.began" "$(now)" || { WHY="$OUT/F2.began is there already, or cannot be written"; return 1; }
	ifconfig "$HEND" down || { WHY="ifconfig $HEND down failed"; return 1; }
	put "$LINK/down" "$(now)" || true
	[ "$(state)" = DOWN ] || { WHY="$HEND does not read as down after the cut"; return 1; }
}

do_disarm() {
	[ "$APPLY" = 1 ] || { say '+ the turn is taken: no cut can begin'; return 0; }
	take disarm || refuse 'the turn is taken already'
	say 'PASS disarm'
}

# raise: one try. 0 it reads UP. 1 it does not yet. 3 it is not this run's, or gone: end.
raise() {
	s=$(state)
	[ "$s" != ABSENT ] || return 3
	ours
	case $? in 1) return 3 ;; 2) return 1 ;; esac
	[ "$s" = UP ] || ifconfig "$HEND" up
	[ "$(state)" = UP ] || return 1
	[ -e "$LINK/up" ] || put "$LINK/up" "$(now)" || true
}

do_up() {
	ours || refuse "$WHY: no link of this run"
	[ "$APPLY" = 1 ] || { say "+ ifconfig $HEND up"; return 0; }
	raise || fail "$HEND does not read as up"
	say 'PASS up'
}

guard() {
	[ "$APPLY" = 1 ] && [ -d "$LINK" ] || usage
	trap '' HUP PIPE
	put "$LINK/guard.pid" "$$" || exit 1
	n=0
	until [ -d "$LINK/turn" ]; do
		if [ "$n" -ge "$ARM_S" ] && take guard; then
			note "no cut within $ARM_S s: none can begin any more; ended"
			return 0
		fi
		sleep 1
		n=$((n + 1))
	done
	n=0
	until [ -e "$LINK/turn/owner" ] || [ "$n" -ge 5 ]; do sleep 1; n=$((n + 1)); done
	case $(cat "$LINK/turn/owner" 2>/dev/null) in
	disarm) note 'disarmed; ended'; return 0 ;;
	'cut '*) ;;
	*) note 'whoever took the turn did not say what for: nothing is cut; ended'; return 0 ;;
	esac
	if lower; then
		put "$LINK/answer" cut || true
		note 'the link is down'
		sleep "$CUT_S"
	else
		put "$LINK/answer" "$WHY" || true
		note "not cut: $WHY"
	fi
	guard_up || return
	n=0
	while [ "$n" -lt "$SETTLE_S" ]; do
		sleep 1
		n=$((n + 1))
		[ "$(state)" = UP ] || { note 'the link was down again'; guard_up || return; }
	done
	note 'the link stayed up; ended'
}

guard_up() {
	k=0
	while :; do
		rc=0
		raise || rc=$?
		case $rc in
		0) note 'the link is up'; return 0 ;;
		3) note "the pair is gone, or not this run's (${WHY-}): nothing to set up; ended"; return 1 ;;
		esac
		[ "$k" -lt "$GIVE_UP_S" ] || { note "NOT UP after $GIVE_UP_S s: a person sets it up, or rolls the jail back"; return 1; }
		[ $((k % 30)) != 0 ] || note 'the link does not read as up; tried again each second'
		sleep 1
		k=$((k + 1))
	done
}

# An action is do_ACTION: a function named cut would hide the command cut.
main() {
	WHY=''
	parse "$@"
	case $ACTION in
	now) say "NOW $(now)" ;;
	link) link ;;
	began | record | arm | cut | disarm | up)
		[ "$APPLY" = 1 ] || say 'DRY RUN: nothing is changed (add --apply)'
		"do_$ACTION" || exit
		[ "$APPLY" = 1 ] || say "RESULT DRY RUN $ACTION: nothing was done"
		;;
	guard) guard ;;
	*) usage ;;
	esac
}

main "$@"
