# shellcheck shell=bash
# canary-watchsteps.sh (task tk5, CN5 with CN7 of docs/design/Canary-plan.md):
# the driver's steps around the daemon and its watcher: watch, look, unwatch,
# driver.log and taken.list. Sourced by canary-window.sh after canary-steps.sh.
# The rules: docs/design/Canary-plan/04-driver.md, "The daemon and its watcher".
#
# The driver sends no signal: a daemon is ended by nfs7-serve.sh fail or stop,
# whose own proof decides. No daemon is left without its watcher: if the
# watcher does not start, the daemon is stopped at once.

# The watcher's files that go into the evidence under watcher/ (part 6).
WATCH_FILES=(minutes.jsonl ended not-ended watcher.log state swap-warning read-only)
LATE_S=120 # a heartbeat this old is the dead-man's time (canary-watch.sh)
# The pause between two readings of look. Its own name: LOOK_S is guestgate.sh's
# time limit of status, heartbeat and fail, and this file is read after it
# (review 7 of tk5, V1: the pause of 5 s had become that limit).
READ_PAUSE_S=${CANARY_LOOK_S:-5}
JUMP_S=5 # a heartbeat this far in the future is a clock set back (canary-watch.sh)
PS_UNREAD='^(WATCHER not known|DEADMAN not read|GUARD not known)' # the watcher's status: a ps gave no answer
CALLS_S=$READ_PAUSE_S # between two looks for a call that still runs (nothing_runs)
STATUS_S=${CANARY_STATUS_S:-30} # for the daemon's first status with its program's hash

watcher() { f3_tool canary-watch.sh "$1" --run "$RUN" --name "$CVOL" "${@:2}"; }
utc() { date -u +%Y-%m-%dT%H:%M:%SZ; }

# aside NAME CMD...: CMD inside a step, its answer in $STEPS/NAME.txt and its stderr
# in NAME.err, then both for the step's own two files. Returns CMD's status.
aside() {
	local f=$STEPS/$1 rc=0
	shift
	"$@" >"$f.txt" 2>"$f.err" || rc=$?
	cat "$f.txt"
	cat "$f.err" >&2
	return "$rc"
}

# dlog_on: from here on what the driver says goes into driver.log too (say, in
# canary-steps.sh). Only an action with --apply calls it, after its refusals:
# the last line of a run that ended well is cleanup's RESULT PASS.
dlog_on() {
	DLOG=$E/driver.log
	printf '== %s %s %s\n' "$(utc)" "$ACTION" "$RUN" >>"$DLOG" || say "$DLOG does not take a line: the evidence will say that it is cut"
}

# put_ev NAME FILE LISTED: FILE becomes NAME in the evidence, once. LISTED 1:
# it names neither its run nor its time, so taken.list gets its line (D44).
# The same bytes again: nothing. Other bytes: the first stays, the later ones
# lie beside it under a name that no list has, and the evidence says so.
put_ev() {
	local name=$1 src=$2 sha
	sha=$(sha_of "$src") || { say "not taken: $src cannot be read"; return 1; }
	if [ -e "$E/$name" ]; then
		if [ "$(sha_of "$E/$name")" != "$sha" ]; then
			cp "$src" "$E/$name.later-$(date -u +%Y%m%dT%H%M%SZ)" || return 1
			say "TAKEN TWICE $name: the first stays, the later bytes are beside it (.later-TIME); the evidence is not whole with them"
			return 0
		fi
	else
		mkdir -p "$(dirname "$E/$name")" && cp "$src" "$E/$name.new" && mv "$E/$name.new" "$E/$name" || { say "not taken: $E/$name cannot be written"; return 1; }
	fi
	[ "$3" = 1 ] || return 0
	awk -v n="$name" '$4 == n {f = 1} END {exit !f}' "$E/taken.list" 2>/dev/null ||
		printf '%s %s %s  %s\n' "$(utc)" "$RUN" "$sha" "$name" >>"$E/taken.list" || { say "not taken: $E/taken.list does not take a line"; return 1; }
}

# take_said: what the dead-man said (watchdog.log of the run). A file that is
# not on f3 is an empty one here, for it is made with the first line; that it is absent was read, not guessed.
take_said() {
	local host=f3 f=hfs-nfs7-$RUN/watchdog.log
	FETCH_ODD=1 fetch "$host" "$f" || return 1
	if grep -qxF "== absent $f" "$RD"; then
		: >"$STEPS/watchdog-none"
		put_ev watchdog.log "$STEPS/watchdog-none" 1
	elif grep -qF "== file $f " "$RD"; then
		put_ev watchdog.log "$E/home/$host/$f" 1
	else
		say "not taken: watchdog.log is no plain file on $host"
		return 1
	fi
}

# take_all: the watcher's files, the metrics and the volume's logs come home
# and into the evidence. Before nfs7-serve.sh cleanup, and it changes nothing.
take_all() {
	local w=hfs-nfs7-$RUN/watcher n rc=0 names=() prom
	for n in "${WATCH_FILES[@]}"; do names+=("$w/$n"); done
	# The watcher's metrics are a directory with the one file homelabfs-NODE.prom.
	FETCH_ODD=1 fetch f3 "${names[@]}" "$w/metrics/*.prom" || return 1
	for n in "${WATCH_FILES[@]}"; do
		[ ! -f "$E/home/f3/$w/$n" ] || put_ev "watcher/$n" "$E/home/f3/$w/$n" 0 || rc=1
	done
	prom=("$E/home/f3/$w"/metrics/*.prom)
	if [ "${#prom[@]}" = 1 ] && [ -f "${prom[0]}" ]; then
		put_ev metrics.prom "${prom[0]}" 1 || rc=1
	elif [ "${#prom[@]}" -gt 1 ]; then
		say "not taken: more than one metrics file came home ($E/home/f3/$w/metrics)"
		rc=1
	fi
	if again serve logs --name "$CVOL" >"$E/home/f3/daemon.log" && [ "$(tail -n 1 "$E/home/f3/daemon.log")" = 'LOGS END' ]; then
		put_ev daemon.log "$E/home/f3/daemon.log" 1 || rc=1
	else
		say "the volume's logs were not fetched"
		rc=1
	fi
	take_said || rc=1
	[ "$rc" = 0 ] && echo "TAKEN ok"
	return "$rc"
}

# --- watch ---------------------------------------------------------------------------------

# daemon_up: nfs7-serve.sh start, then its status must show the daemon. The
# NFSSTATUS line becomes the run's nfs-status.json, once: so only a line that
# serves and has the plan's hash is taken (review 5, F3). The daemon hashes
# its program after its ready line: the line is asked for until STATUS_S.
daemon_up() {
	serve start --name "$CVOL" --apply || return
	serves_now || return 1
	printf '%s\n' "$SERVES" >"$STEPS/nfs-status.json"
	put_ev nfs-status.json "$STEPS/nfs-status.json" 1 || return 1
	echo "DAEMON ok"
}

# serves_now: the daemon serves the plan's program; its
# NFSSTATUS line is SERVES. 4: its status was not read.
SERVES=''
serves_now() {
	local want says t0
	want=$(plan_field binary_sha256)
	t0=$(date +%s)
	while :; do
		rd daemon-status '^HEARTBEAT ' serve status --name "$CVOL" || { echo "$RD_WHY"; return 4; }
		if grep -q '^ALIVE unknown' "$RD"; then # a ps gave no answer, as while the watcher asks it: again
			[ $(($(date +%s) - t0)) -lt "$STATUS_S" ] || { echo "whether the daemon lives was not read within $STATUS_S s ($RD)"; return 4; }
			sleep 2
			continue
		fi
		grep -q '^ALIVE yes PID [0-9][0-9]*$' "$RD" || { echo "the daemon is not alive after its start ($RD)"; return 1; }
		SERVES=$(sed -n 's/^NFSSTATUS //p' "$RD")
		says=$(nfs_says "$SERVES")
		case $says in
		"serves $want") break ;;
		closed) echo "the daemon does not serve after its start ($RD)"; return 1 ;;
		'serves -' | '') ;;
		*) echo "the daemon runs another program than the plan's: ${says#serves } and not $want ($RD)"; return 1 ;;
		esac
		[ $(($(date +%s) - t0)) -lt "$STATUS_S" ] || { echo "no NFSSTATUS line that serves and has the program's hash within $STATUS_S s ($RD)"; return 1; }
		sleep 2
	done
}

# watcher_up [END]: the heartbeat that the watcher's start wants fresh, the
# watcher, and its own word that it guards with the dead-man behind it. Without
# END (F3) the end time of the first start stays (part 6).
watcher_up() {
	serve heartbeat --name "$CVOL" --apply || return
	local rc=0
	# Its status goes on to cstep: a cut start is not known, not failed (review 5, F11).
	aside watcher-start watcher start --dataset "$DS_PARENT/$RUN" ${1:+--end "$1"} --apply || rc=$?
	[ "$rc" = 0 ] || return "$rc"
	[[ $(tail -n 1 "$STEPS/watcher-start.txt") =~ ^PASS\ watcher\ [0-9]+\ of\ $RUN\ runs$ ]] || return 90
	rd watcher-status '^LAST ' watcher status || { echo "$RD_WHY"; return 1; }
	grep -qx 'GUARD the watcher' "$RD" || { echo "the watcher does not say that it guards with the dead-man behind it ($RD)"; return 1; }
	# The daemon once more: a dead-man that fired after a slow start has failed
	# the volume for good meanwhile (review of 3m5, V2).
	serves_now || return 1
	echo "WATCHER ok"
}

# watch_steps: the daemon, then at once its watcher. If the watcher does not
# come, the daemon is stopped by its own tool; if that is cut too, the dead-man
# ends the volume by itself, 120 s after start's heartbeat.
watch_steps() {
	local end rc=0
	end=$(($(date +%s) + (HOURS + 1) * 3600))
	cstep daemon '^DAEMON ok$' daemon_up || rc=$?
	[ "$rc" != 0 ] || cstep watcher '^WATCHER ok$' watcher_up "$end" || rc=$?
	if [ "$rc" = 0 ]; then
		jline "watching end=$end" || return 1
		return 0
	fi
	say "no daemon stays without its watcher: stopping the daemon"
	cstep daemon-stop '' serve stop --name "$CVOL" --pin clear --apply || not_stopped
	return "$rc"
}

# not_stopped: the stop did not come through. Before anything is said about
# the dead-man, the host is read: a start whose answer was lost may have left
# a daemon with none (review 5, F4).
not_stopped() {
	local look="$(cmd_of look --apply)"
	if ! rd guard-after-stop '^LAST ' watcher status; then
		say "the daemon was NOT stopped by the driver, and f3 was not read ($RD_WHY): whether the dead-man ends the volume is not known. As soon as f3 answers: $look"
	elif grep -q '^DEADMAN runs PID [0-9]' "$RD"; then
		say "the daemon was NOT stopped by the driver. Its dead-man runs ($(grep '^DEADMAN ' "$RD")): the dead-man ends the volume $LATE_S s after the last heartbeat. Look with: $look"
	else
		say "the daemon was NOT stopped by the driver, and NO dead-man is seen ($(grep '^DEADMAN ' "$RD")): if a daemon runs, nobody ends it. AT ONCE: $look"
	fi
}

watch_dry() {
	say "+ nfs7-serve.sh start --name $CVOL --apply, then status: ALIVE yes; nfs-status.json is taken"
	say "+ nfs7-serve.sh heartbeat --apply; canary-watch.sh start --dataset $DS_PARENT/$RUN --end NOW+$((HOURS + 1))h --apply; its status: GUARD the watcher"
	say "+ if the watcher does not come: nfs7-serve.sh stop --pin clear --apply, at once"
	say "RESULT DRY RUN watch: nothing was changed"
	return 3
}

# still_true: prepare may be long ago. Both hosts are read again, and B9 (only
# Rocky runs, iormesh is clean) and B10 (swap 0, a young bhyve, room) must be
# true before a daemon starts (review 5, F10).
still_true() {
	local b why bad=0 l
	reads_dir watch-check
	read_hosts
	for b in B9 B10; do
		if why=$("point_$b" 2>&1) && [ -z "$why" ]; then continue; fi
		bad=1
		say "$b NOT TRUE"
		while IFS= read -r l; do say "  $b: $l"; done <<<"${why:-no reason was given: it counts as not true}"
	done
	return "$bad"
}

plan_field() { python3 -c 'import json, sys; print(json.load(open(sys.argv[1]))[sys.argv[2]])' "$E/plan.json" "$1" 2>/dev/null; }

canary_watch() {
	local rc=0
	grep -q '^[^ ]* settled ' "$E/journal" 2>/dev/null || die "watch needs a prepare of this run that passed (its journal has no line 'settled')"
	! named daemon || die "this run's daemon was started before: watch runs once. Go on with look, unwatch, or: $(way_out)"
	! grep -q '^[^ ]* intent undo-' "$E/journal" || die "this run's cleanup has begun: no daemon is started. Go on with: $(way_out)"
	HOURS=$(plan_field watch_hours) && [[ $HOURS =~ ^[0-9]+$ ]] || die "plan.json has no watch_hours: this plan is older than the watcher's steps; a new run is planned"
	smoke_passed || ! named smoke-daemon || die "this run's smoke did not pass: no watching begins. Go on with: $(way_out)"
	smoke_passed || say "NOTE this run has no smoke: load will refuse, and its verdict cannot be PASS"
	[ "$APPLY" = 1 ] || { watch_dry; return; }
	STEPS=$E/watch
	dlog_on
	canary_lock
	if ! still_true; then
		canary_end
		say "RESULT STOP watch: a point is not true (above); no daemon was started. When it is true: watch again, or: $(way_out)"
		return 1
	fi
	ev_begin watch || { canary_end; return 1; } # its result is load's: the first round
	watch_steps || rc=$?
	canary_end
	[ "$rc" != 0 ] || ! smoke_passed || say "NEXT, within $(load_limit) s of $(sed -n 's/ intent watch$//p' "$E/steps.journal"): $(cmd_of load --apply)"
	case $rc in
	0) say "RESULT PASS watch $RUN (the daemon serves and its watcher guards it). Look with: $(cmd_of look)" ;;
	4) say "RESULT NOT KNOWN watch at $NOT_KNOWN: whether a daemon runs is not known; what guards it is said above. The one command: $(way_out)" ;;
	*) say "RESULT STOP watch: no canary serves. The one command: $(way_out)"; rc=1 ;;
	esac
	return "$rc"
}

# --- look ----------------------------------------------------------------------------------

# nfs_says LINE: `serves HASH` (serving true and the domain open; HASH is its
# binary_sha256, or -), `closed`, or nothing for a line that does not say both.
nfs_says() {
	python3 -c 'import json, sys
try:
    s = json.loads(sys.argv[1])
    a, b = s["serving"], s["domain_closed"]
except Exception:
    sys.exit(0)
if a is True and b is False:
    h = s.get("binary_sha256")
    print("serves", h if isinstance(h, str) and h else "-")
elif isinstance(a, bool) and isinstance(b, bool):
    print("closed")' "$1"
}

# look_judge: one reading of both status texts. It sets VERDICT (good, end,
# ended, dead, unknown), WHY and KIND, by the first row of part 4's table that
# holds. KIND firm: the reading decides. soft: something is missing, which one
# reading does not prove. unread: a ps or the daemon gave no answer. DM_RUNS:
# the dead-man was read as running. BY_WATCHER: the watcher wrote the end.
look_judge() {
	local w d hb
	VERDICT=unknown WHY='' KIND=firm DM_RUNS='' BY_WATCHER='' MISS='' READ_ONLY=''
	rd watcher-status '^LAST ' watcher status || { WHY=$RD_WHY; return 0; }
	w=$RD
	rd daemon-status '^HEARTBEAT ' serve status --name "$CVOL" || { WHY=$RD_WHY; return 0; }
	d=$RD
	grep -E '^(WATCHER|ENDED|NOTENDED|READONLY|SWAPWARNING|DEADMAN|LOCK|HEARTBEAT|GUARD) ' "$w"
	grep -E '^(ALIVE|RSS|LIFETIME|NFSSTATUS) ' "$d"
	for hb in WATCHER ENDED NOTENDED GUARD HEARTBEAT DEADMAN; do
		[ "$(grep -c "^$hb " "$w")" = 1 ] || { WHY="the watcher's status has no line $hb, or two ($w)"; return 0; }
	done
	[ "$(grep -c '^ALIVE ' "$d")" = 1 ] || { WHY="the daemon's status has no line ALIVE, or two ($d)"; return 0; }
	! grep -q '^DEADMAN runs PID [0-9]' "$w" || DM_RUNS=1
	grep -qx 'READONLY no' "$w" || READ_ONLY=1
	[ -z "$READ_ONLY" ] || say "READ ONLY: the history is at 80%: the workload must only read from now on ($(grep '^READONLY ' "$w"))"
	grep -qx 'SWAPWARNING no' "$w" || say "SWAP WARNING on f3 ($(grep '^SWAPWARNING ' "$w"))"
	# ALIVE no is also what the tool says when its own ps gave no answer (S3):
	# it needs a second reading, and beside a watcher's status that says in
	# writing that ps gave no answer it is not believed at all (U1).
	# ALIVE unknown is the tool's word for a ps that gave no answer (review
	# vk5, A5): nothing was read, so it is read again, as every silence.
	if grep -q '^ALIVE unknown' "$d"; then
		KIND=unread WHY="whether the daemon lives was not read on f3 ($(grep '^ALIVE ' "$d")): read again"
		return 0
	fi
	if grep -qx 'ALIVE no' "$d"; then
		if grep -Eq "$PS_UNREAD" "$w"; then
			KIND=unread WHY="a ps on f3 gave no answer ($(grep -E "$PS_UNREAD" "$w" | paste -sd';' -)): its ALIVE no is not believed"
		else
			VERDICT=dead KIND=soft MISS=dead WHY="no daemon of the volume lives (ALIVE no)"
		fi
		return 0
	fi
	grep -Eq '^ALIVE yes PID [0-9]+$' "$d" && [ "$(grep -Ec '^LIFETIME [^ ]+ MODE [a-z-]+$' "$d")" = 1 ] ||
		{ WHY="the daemon's status does not say a live daemon and its mode ($d)"; return 0; }
	if grep -q '^LIFETIME [^ ]* MODE refuse-all$' "$d"; then # the dead-man's, after the canary's daemon died (S1)
		VERDICT=ended WHY="the canary's daemon is gone, a refuse-all server stands in its place ($(grep '^LIFETIME ' "$d"))"
		return 0
	fi
	grep -q '^LIFETIME [^ ]* MODE run$' "$d" || { WHY="the daemon's mode is neither run nor refuse-all ($d)"; return 0; }
	look_rules "$w" "$(nfs_says "$(sed -n 's/^NFSSTATUS //p' "$d")")" "$d"
}

# look_rules W SAYS D: the rows of the table for a daemon that lives in mode run.
look_rules() {
	local w=$1 says=${2%% *}
	VERDICT=end
	if ! grep -qx 'NOTENDED no' "$w"; then WHY="the watcher could not end the volume ($(grep '^NOTENDED ' "$w"))"
	elif [ "$says" = closed ]; then
		VERDICT=ended WHY=$(sed -n 's/^ENDED //p' "$w") BY_WATCHER=1
		[ "$WHY" != no ] || BY_WATCHER='' WHY="the daemon lives and does not serve (its NFSSTATUS), and the watcher wrote no end"
	elif [ "$says" = serves ] && ! grep -qx 'ENDED no' "$w"; then WHY="the watcher wrote its end, but the daemon serves ($(grep '^ENDED ' "$w"))"
	elif grep -Eq "$PS_UNREAD" "$w"; then
		VERDICT=unknown KIND=unread WHY="a ps on f3 gave no answer ($(grep -E '^(WATCHER not known|DEADMAN not read)' "$w" | paste -sd';' -))"
	elif grep -q '^GUARD nobody' "$w"; then KIND=soft MISS='nobody watcher deadman' WHY="nobody guards ($(grep '^GUARD ' "$w"))" # also a daemon that hangs (S2)
	elif [ -z "$says" ] && ! grep -qx 'ENDED no' "$w" && ! grep -q '^WATCHER runs PID [0-9]' "$w" && grep -q '^DEADMAN not seen' "$w"; then
		# The watcher wrote its end before its first try and is gone, with the dead-man; the daemon hangs (U3).
		KIND=soft MISS=unguarded WHY="the watcher wrote its end, but the daemon gives no answer and nobody is left ($(grep -E '^(WATCHER|DEADMAN) ' "$w" | paste -sd';' -))"
	elif [ -z "$says" ]; then VERDICT=unknown KIND=unread WHY="the daemon gave no NFSSTATUS line that says serving and domain_closed ($3)"
	elif ! grep -q '^WATCHER runs PID [0-9]' "$w" && ! named watcher-stop; then KIND=soft MISS=watcher WHY="the watcher does not run ($(grep '^WATCHER ' "$w"))"
	elif ! heartbeat_ok "$w"; then :
	elif grep -q '^GUARD .*NO dead-man' "$w"; then KIND=soft MISS=deadman WHY="no dead-man ($(grep '^GUARD ' "$w"))"
	else VERDICT=good; fi
}

# heartbeat_ok W: 1 with WHY and KIND for a heartbeat that is LATE_S old (firm),
# not readable, or more than JUMP_S in the future (soft). Up to JUMP_S in the
# future is a clock that was set back, as the watcher takes it (S5).
heartbeat_ok() {
	local hb
	hb=$(sed -n 's/^HEARTBEAT \(-\{0,1\}[0-9][0-9]*\) s old.*/\1/p' "$1")
	if [ -z "$hb" ] || [ "$hb" -lt "-$JUMP_S" ]; then KIND=soft MISS=heartbeat; elif [ "$hb" -lt "$LATE_S" ]; then return 0; fi
	WHY="no heartbeat ($(grep '^HEARTBEAT ' "$1"))"
	return 1
}

# look_settled: look never acts on one unclear reading. A firm reading
# decides; a soft one when a second reading misses the same thing (MISS; U2:
# two different things, each missing once, do not add up); an unread one is
# read again. Three readings that do not settle are not known (S3, S6).
look_settled() {
	local n=0 k twice
	local -A seen=()
	while :; do
		n=$((n + 1))
		look_judge
		[ "$KIND" != firm ] || return 0
		if [ "$KIND" = soft ]; then
			twice=''
			for k in $MISS; do
				seen[$k]=$((${seen[$k]:-0} + 1))
				[ "${seen[$k]}" -lt 2 ] || twice=1
			done
			[ -z "$twice" ] || return 0
		fi
		[ "$n" -lt 3 ] || break
		say "reading again in $READ_PAUSE_S s: $WHY"
		sleep "$READ_PAUSE_S"
	done
	[ "$VERDICT" = unknown ] || WHY="three readings did not agree; the last: $WHY"
	VERDICT=unknown
}

# look_free: look --apply takes the lab's lock before its first reading and
# holds it to its end: what it judges cannot change by a driver meanwhile
# (S7). 1, with BUSY: a watch, unwatch or fail of this run holds it, and look only
# reads: between the daemon's start and the watcher's it would end the canary
# that just begins (F9). Another holder does not stop it: nobody else ends
# this volume.
look_free() {
	local holder
	BUSY=''
	{ exec {LOOK_FD}<"$LOCK"; } 2>/dev/null || return 0
	flock -n "$LOOK_FD" && return 0
	holder=$(head -n 1 "$LOCK" 2>/dev/null)
	# The line stays after its driver ended: it counts while that process is there.
	if [[ $holder =~ ^pid\ ([0-9]+),\ $RUN\ (watch|unwatch|fail|smoke|load|unload)\  ]] && ps -p "${BASH_REMATCH[1]}" >/dev/null 2>&1; then
		BUSY="${BASH_REMATCH[2]} of this run is under way (${holder%%,*})"
		return 1
	fi
	say "another driver holds $LOCK ($holder): look acts without it"
}

# end_volume: nfs7-serve.sh fail, whose proof decides who gets the signal. A
# fail that finds no live daemon proves no end (S4), and one that says that it
# is not known whether the daemon lives (its ps gave no answer) even less; both
# sent no signal. The status is read once more: only ALIVE no there is "no
# daemon lives"; else 3: ask again at once.
end_volume() {
	local rc=0
	aside fail serve fail --name "$CVOL" --apply || rc=$?
	if [ "$rc" = 0 ]; then echo "VOLUME ended"; return 0; fi
	grep -q -e '^REFUSED no live nfs-serve' -e '^REFUSED whether lifetime .* lives is not known at this moment' <<<"$(told "$STEPS/fail.txt")" || return "$rc"
	rd status-after-fail '^HEARTBEAT ' serve status --name "$CVOL" || { echo "$RD_WHY"; return 3; }
	grep '^ALIVE ' "$RD"
	[ "$(grep -c '^ALIVE ' "$RD")" = 1 ] && grep -qx 'ALIVE no' "$RD" || return 3
	# One silence of ps covers fail and this status: the watcher's status says whether ps answers (U1).
	rd watcher-after-fail '^LAST ' watcher status || { echo "$RD_WHY"; return 3; }
	! grep -E "$PS_UNREAD" "$RD" || return 3
	echo "VOLUME dead"
}

look_end() { # the last line for a verdict, and the status
	case $VERDICT in
	good) say "RESULT GOOD look: the daemon serves, the watcher guards, the dead-man is behind it"; return 0 ;;
	unknown)
		if [ -n "$DM_RUNS" ]; then
			say "RESULT NOT KNOWN look: $WHY. Nothing was changed; look again. The dead-man needs no reader: it acts by itself"
		else
			say "RESULT NOT KNOWN look: $WHY. Nothing was changed, and no dead-man was read as running: look again now"
		fi
		return 4
		;;
	dead) say "RESULT DEAD look: $WHY: nothing serves, and there is nothing to end. The one command: $(way_out)"; return 1 ;;
	ended)
		case $WHY in
		*host:*) say "RESULT ENDED look: $WHY. cleanup AT ONCE: only it frees the daemon's memory on f3. The one command: $(way_out)" ;;
		*) say "RESULT ENDED look: $WHY. The one command: $(way_out)" ;;
		esac
		return 1
		;;
	esac
	return 1
}

# A closed run stays closed (review 5, F5; D1 of the second review): no call,
# no line behind `undone` or behind the last line of driver.log.
not_closed() {
	[ "$(tail -n 1 "$E/journal" 2>/dev/null | cut -d' ' -f2-)" != undone ] ||
		die "this run is closed: its journal ends with 'undone'. $ACTION does nothing more, and makes no call"
}

canary_look() {
	local rc=0
	not_closed
	named daemon || die "this run's journal names no daemon: there is nothing to look at"
	reads_dir look
	STEPS=$D
	BUSY=''
	[ "$APPLY" != 1 ] || look_free || true # BUSY says why not
	look_settled
	[ "$VERDICT" != good ] || load_only_reads
	if [ "$VERDICT" != end ]; then
		[ -z "$BY_WATCHER" ] || [ "$APPLY" != 1 ] || grep -q '^[^ ]* ended-by-watcher ' "$E/journal" || jline "ended-by-watcher ${WHY:0:200}" || true
		look_end
		return
	fi
	if [ "$APPLY" != 1 ]; then
		say "RESULT END IT look: $WHY. With --apply: nfs7-serve.sh fail --apply, then: $(way_out)"
		return 1
	fi
	if [ -n "$BUSY" ]; then
		say "RESULT END IT look: $WHY. Nothing was done: a $BUSY. Look again when it has ended"
		return 1
	fi
	dlog_on
	say "END IT: $WHY"
	cstep end-volume '^VOLUME (ended|dead)$' end_volume || rc=$?
	if [ "$rc" = 0 ] && grep -qx 'VOLUME dead' "$STEPS"/*-end-volume.txt; then
		say "RESULT END IT look: $WHY. No signal was needed: no daemon of the volume lives any more (fail found none, and the status says ALIVE no). The one command: $(way_out)"
	elif [ "$rc" = 0 ]; then
		say "RESULT END IT look: $WHY. The volume was ended. The one command: $(way_out)"
	elif [ "$rc" = 3 ]; then
		say "RESULT NOT ENDED look: $WHY, and nfs7-serve.sh fail found no live daemon or had no answer about it, and the status does not say that none lives: no signal was sent ($STEPS). At once again: $(cmd_of look --apply)"
	elif [ "$rc" = 4 ]; then
		say "RESULT NOT KNOWN look: $WHY, and whether nfs7-serve.sh fail ended the volume is not known: its answer was lost. Look again"
		return 4
	else
		say "RESULT NOT ENDED look: $WHY, and nfs7-serve.sh fail did not end the volume (status $rc; $STEPS). The driver sends nothing itself: a person looks at f3 now. Then: $(way_out)"
	fi
	return 1
}

# --- unwatch -------------------------------------------------------------------------------

finish_once() { # a second finish is refused for its end line: that is done
	local rc=0
	aside finish watcher finish --apply || rc=$?
	[ "$rc" = 0 ] || ! grep -q 'has its end line' <<<"$(told "$STEPS/finish.txt")" || rc=0
	[ "$rc" != 0 ] || echo "FINISHED ok"
	return "$rc"
}

unwatch_steps() {
	cstep watcher-stop "^PASS no watcher of $RUN runs\$" watcher stop --apply || return
	cstep daemon-stop '' serve stop --name "$CVOL" --pin clear --apply || return
	cstep watcher-finish '^FINISHED ok$' finish_once || return
	cstep take '^TAKEN ok$' take_all
}

canary_unwatch() {
	local rc=0
	not_closed
	named watcher || die "this run's journal names no watcher: there is nothing to end. Go on with: $(way_out)"
	if [ "$APPLY" != 1 ]; then
		say "+ nfs7-rocky.sh pin-check: NOT PINNED, else nothing is begun"
		say "+ canary-watch.sh stop --apply; nfs7-serve.sh stop --pin clear --apply; canary-watch.sh finish --apply; the watcher's files, metrics.prom, daemon.log and watchdog.log are taken"
		say "RESULT DRY RUN unwatch: nothing was changed"
		return 3
	fi
	STEPS=$E/unwatch
	dlog_on
	canary_lock
	if ! rd pin-check '^RESULT NOT PINNED$' pins pin-check; then
		canary_end
		say "$RD_WHY"
		say "RESULT PINNED unwatch: a mount from the server is left on Rocky, or could not be ruled out. Nothing was changed: the watcher goes on"
		return 3
	fi
	unwatch_steps || rc=$?
	canary_end
	# What the take said went into its step's file and driver.log: a person sees it here too.
	grep -h '^TAKEN TWICE ' "$STEPS"/*-take.txt 2>/dev/null | sort -u || true
	case $rc in
	0) say "RESULT PASS unwatch $RUN (watcher and daemon ended cleanly, their files are taken). The one command: $(way_out)" ;;
	4) say "RESULT NOT KNOWN unwatch at $NOT_KNOWN. Without a heartbeat the dead-man ends the volume after $LATE_S s. Again: $(cmd_of unwatch --apply)" ;;
	*) say "RESULT STOP unwatch (above). Again: $(cmd_of unwatch --apply), or: $(way_out)"; rc=1 ;;
	esac
	return "$rc"
}

# undo_watcher: cleanup's part: the watcher ends first (no heartbeat from then
# on), the files are taken as far as they come; undo_volume stops the daemon.
undo_watcher() { cstep undo-watcher "^(PASS no watcher of $RUN runs|NO WATCHER ever)\$" stop_once; }
# A watcher whose start was refused made no directory, and its stop refuses
# for that: there is none to stop.
stop_once() {
	local rc=0
	aside watcher-stop watcher stop --apply || rc=$?
	[ "$rc" = 0 ] || ! grep -q 'no watcher directory' <<<"$(told "$STEPS/watcher-stop.txt")" || { echo "NO WATCHER ever"; rc=0; }
	return "$rc"
}
