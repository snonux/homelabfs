# shellcheck shell=sh disable=SC2154
# guestgate-f3.sh (task tb5): `kill -9` of the run's daemon on f3, for the
# guest gate's G3, G8 killed and G9 killed (docs/lab/Guest-gate.md), and what the
# gate must know of a daemon that ended by itself.
#
# Not a script of its own: guestgate.sh sends the unchanged nfs7-serve.sh
# without its last line (main "$@"), then this file, to `sh -s` on f3 (as root
# through doas, always on stdin). So the lifetime files, the check of PID and
# command line, the volume lock and the journal are nfs7-serve.sh's own.
#
#   kill9 --run RUN --name VOLUME [--apply]
#   start, stop ...    nfs7-serve.sh's own, but a new lifetime has 100 s to get
#                      ready, not 15: an exhausted volume (G4) replays its
#                      whole journal. Below the dead-man's 120 s on purpose:
#                      the heartbeat is written before the launch.
#
#   stop ...           of a volume whose directory is gone (a passed attempt's), with
#                      nothing that must answer after it: done, not a failure.
#
#                      Before every stop, and when kill9 finds no daemon: one line for each
#                      run lifetime since the last `start` that is dead although no tool
#                      ended it (review of the fill, F1). nfs7-serve.sh's stop says only
#                      "no live lifetime" then, and 0. The evaluator judges the line, so
#                      the exit status stays stop's own.
#
#   logs ...           read-only: what the volume's daemons, their wrapper and the dead-man
#                      wrote, the last 1 MiB of each file; "LOGS END" is the last line.
#
#   init-small ...     nfs7-serve.sh's own volume-init with JOURNAL_LOGICAL in place
#                      of its LOGICAL: G4 journal only. The daemon keeps the whole
#                      journal, 4 x the logical bytes, in memory, about 4.4 bytes
#                      for each byte. 256 MiB cannot be filled below the watchdog's
#                      512 MiB; 64 MiB take about 250 MiB.
#
# kill9 kills only the daemon that nfs7-serve.sh recorded for this volume, and only
# after alive() checked its PID and command line and nfs7-serve.sh's `send` proved,
# in one ps call right before, that the PID is this run's daemon at that moment (its
# start since boot, its jail, its user, its command line; review vk5, Y1): REFUSED
# otherwise, exit 2, and nothing is killed. The window's tools never use
# SIGKILL and do not get to. It then removes the dead daemon's admin socket: the
# next start refuses to replace one (finding NFS6-F1), and a person may remove it
# once no daemon owns it. Here the wrapper has reaped that daemon, and the
# process list shows no other for the volume. Then guestgate.sh calls
# nfs7-serve.sh start. If that never comes, the dead-man starts refuse-all 120 s
# after the last heartbeat.
#
# Output: "KILLED pid=P life=N status=S"; 137 is death by SIGKILL.
# "ENDED BY ITSELF life=N status=S ready=yes|no": S is server.exit, or unknown; ready
# is whether that lifetime ever wrote its ready line.
# With KILL_LATEST set (by a line before this text; canary-failsteps.sh), kill9 refuses later
# than that second of f3's clock. It is read after the volume's lock and the proof (wk5, W1).
# Exit status: 0 done, 1 failed, 2 refused.

JOURNAL_LOGICAL=16777216

# others: a process that serves this volume's config, by the process list.
# A process list that fails or is empty is no reading, and never "no other"
# (review vk5, Z1): 1, and nothing is printed.
others() {
	# shellcheck disable=SC2009 # pgrep has no fixed-string match
	ol=$(ps -ax -ww -o command=) && [ -n "$ol" ] || return 1
	printf '%s\n' "$ol" | grep -F -- "nfs-serve --config $JCONFIG" | grep -v grep || true
}

# meant N: a tool ended lifetime N, or was about to: nfs7-serve.sh and kill9 write
# that into the journal before they send a signal.
meant() { grep -Eq "^[^ ]+ $NAME intent (stop|hung|kill9) life-$1( |\$)" "$JOURNAL" 2>/dev/null; }

# ended_by_itself: under the volume lock, before this action's own intent. A lifetime
# that was found once is named again at every later stop, because the first answer may
# have been lost. The volume lives on in G8: `start` begins a new account (gate-since).
ended_by_itself() {
	[ "$APPLY" = 1 ] && [ -d "$VOL" ] || return 0
	k=$(cat "$VOL/gate-since" 2>/dev/null || echo 1)
	last=$(current)
	while [ "$k" -le "${last:-0}" ]; do
		D=$VOL/life-$k
		if [ "$(mode_of "$D")" = run ] && gone "$D"; then
			found=$(sed -n "s/^[^ ]* $NAME found life-$k ended by itself status=\([^ ]*\)\$/\1/p" "$JOURNAL" 2>/dev/null | tail -n 1)
			if [ -z "$found" ] && ! meant "$k"; then
				i=0
				while [ ! -s "$D/server.exit" ] && [ "$i" -lt $((EXIT_S * 10)) ]; do sleep 0.1; i=$((i + 1)); done
				found=$(cat "$D/server.exit" 2>/dev/null) && [ -n "$found" ] || found=unknown
				journal "found life-$k ended by itself status=$found"
			fi
			[ -z "$found" ] || say "ENDED BY ITSELF life=$k status=$found ready=$([ -n "$(ready_line "$D")" ] && echo yes || echo no)"
		fi
		k=$((k + 1))
	done
}

logs() {
	for f in "$VOL"/life-*/server.err "$VOL"/life-*/server.exit "$VOL"/life-*/server.out "$VOL"/life-*/server.log "$VOL/init.log"; do
		[ -f "$f" ] || continue
		say "== ${f#"$VOL"/} $(wc -c <"$f" | tr -d ' ') bytes"
		tail -c 1048576 "$f"
		say ''
	done
	for f in serve.journal watchdog.log; do
		say "== $f, lines of $NAME"
		[ ! -f "$RUNDIR/$f" ] || grep -F " $NAME " "$RUNDIR/$f" || true
	done
	say 'LOGS END'
}

kill9() {
	[ -n "$NAME" ] || usage
	L=$(life)
	if ! live; then
		# "No reading" is not "no daemon" (review vk5, Z1).
		[ "$ALIVE" = gone ] || [ "$APPLY" = 0 ] || not_known "nothing is killed"
		ended_by_itself
		[ "$APPLY" = 0 ] || refuse "no live nfs-serve of $VOL to kill"
		dry_check "the daemon of $VOL runs"
		say "+ kill -KILL its PID; remove $VOL/control/admin-VOLUME.sock"
		return 0
	fi
	[ "$(mode_of "$L")" = run ] || refuse "lifetime $(current) is refuse-all: the mount's last answer is never killed"
	pid=$(cat "$L/server.pid")
	id=$(sed -n 's/.*"volume_id":"\([0-9a-f-]*\)".*/\1/p' "$CONFIG")
	[ -n "$id" ] || fail "no volume_id in $CONFIG; nothing was killed"
	# From here on this ends by itself, also when the ssh session is lost.
	trap '' HUP PIPE
	# No SIGKILL to a process that is not proved to be this run's daemon at
	# this moment (review vk5, Y1; nfs7-serve.sh, "The proof before a signal"):
	# asked before the journal's line, and again right before the signal.
	need_proof KILL "$pid" "$L/server.since"
	[ -z "${KILL_LATEST-}" ] || [ "$(date +%s)" -le "$KILL_LATEST" ] || refuse "too late: f3's clock is past $KILL_LATEST; nothing was killed"
	journal "intent kill9 life-$(current) pid=$pid"
	send KILL "$pid" "$L/server.since"
	[ "$APPLY" = 1 ] || { say "+ remove $VOL/control/admin-$id.sock"; return 0; }
	wait_exit "$L" 10 || { journal "result kill9 rc=1"; fail "PID $pid still runs 10 s after SIGKILL"; }
	i=0
	while [ ! -s "$L/server.exit" ] && [ "$i" -lt 50 ]; do
		sleep 0.1
		i=$((i + 1))
	done
	o=$(others) || { journal "result kill9 rc=1"; fail "the process list gave no answer: whether another nfs-serve of $VOL runs is not known; its admin socket stays"; }
	[ -z "$o" ] || { journal "result kill9 rc=1"; fail "another nfs-serve of $VOL runs; its admin socket stays"; }
	sock=$VOL/control/admin-$id.sock
	[ ! -S "$sock" ] || rm "$sock"
	journal "result kill9 rc=0"
	say "KILLED pid=$pid life=$(current) status=$(cat "$L/server.exit" 2>/dev/null || echo unknown)"
}

gate_main() {
	parse "$@"
	# shellcheck disable=SC2034 # nfs7-serve.sh reads it
	READY_S=100
	[ "$APPLY" = 1 ] || [ "$ACTION" = logs ] || say "DRY RUN: nothing is changed (add --apply)"
	case $ACTION in
	logs) logs ;;
	init-small)
		# shellcheck disable=SC2034 # nfs7-serve.sh's volume_init reads it
		LOGICAL=$JOURNAL_LOGICAL
		volume_init
		;;
	kill9)
		lock
		kill9
		;;
	start)
		lock
		[ "$APPLY" = 0 ] || [ ! -d "$VOL" ] || {
			n=$(current)
			echo $((${n:-0} + 1)) >"$VOL/gate-since"
		}
		start
		;;
	stop)
		# nfs7-serve.sh's cleanup removed it, and does so only after its last
		# lifetime ended.
		[ -e "$VOL" ] || [ -n "$AFTER" ] || { say "no $VOL: nothing to stop"; return 0; }
		lock
		ended_by_itself
		stop
		;;
	*) usage ;;
	esac
}

gate_main "$@"
