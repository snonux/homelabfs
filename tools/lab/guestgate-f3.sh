# shellcheck shell=sh disable=SC2154
# guestgate-f3.sh (task tb5): `kill -9` of the run's daemon on f3, for the
# guest gate's G3, G8 killed and G9 killed (docs/lab/Guest-gate.md).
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
#   init-small ...     nfs7-serve.sh's own volume-init with JOURNAL_LOGICAL in place
#                      of its LOGICAL: G4 journal only. The daemon keeps the whole
#                      journal, 4 x the logical bytes, in memory, about 4.4 bytes
#                      for each byte. 256 MiB cannot be filled below the watchdog's
#                      512 MiB; 64 MiB take about 250 MiB.
#
# kill9 kills only the daemon that nfs7-serve.sh recorded for this volume, and only
# after alive() checked its PID and command line; the window's tools never use
# SIGKILL and do not get to. It then removes the dead daemon's admin socket: the
# next start refuses to replace one (finding NFS6-F1), and a person may remove it
# once no daemon owns it. Here the wrapper has reaped that daemon, and the
# process list shows no other for the volume. Then guestgate.sh calls
# nfs7-serve.sh start. If that never comes, the dead-man starts refuse-all 120 s
# after the last heartbeat.
#
# Output: "KILLED pid=P life=N status=S"; 137 is death by SIGKILL.
# Exit status: 0 done, 1 failed, 2 refused.

JOURNAL_LOGICAL=16777216

# others: a process that serves this volume's config, by the process list.
# shellcheck disable=SC2009 # pgrep has no fixed-string match
others() { ps -ax -ww -o command= | grep -F -- "nfs-serve --config $JCONFIG" | grep -v grep; }

kill9() {
	[ -n "$NAME" ] || usage
	L=$(life)
	if ! live; then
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
	journal "intent kill9 life-$(current) pid=$pid"
	cmd kill -KILL "$pid"
	[ "$APPLY" = 1 ] || { say "+ remove $VOL/control/admin-$id.sock"; return 0; }
	wait_exit "$L" 10 || { journal "result kill9 rc=1"; fail "PID $pid still runs 10 s after SIGKILL"; }
	i=0
	while [ ! -s "$L/server.exit" ] && [ "$i" -lt 50 ]; do
		sleep 0.1
		i=$((i + 1))
	done
	[ -z "$(others)" ] || { journal "result kill9 rc=1"; fail "another nfs-serve of $VOL runs; its admin socket stays"; }
	sock=$VOL/control/admin-$id.sock
	[ ! -S "$sock" ] || rm "$sock"
	journal "result kill9 rc=0"
	say "KILLED pid=$pid life=$(current) status=$(cat "$L/server.exit" 2>/dev/null || echo unknown)"
}

gate_main() {
	parse "$@"
	# shellcheck disable=SC2034 # nfs7-serve.sh reads it
	READY_S=100
	[ "$APPLY" = 1 ] || say "DRY RUN: nothing is changed (add --apply)"
	case $ACTION in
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
		start
		;;
	stop)
		# nfs7-serve.sh's cleanup removed it, and does so only after its last
		# lifetime ended.
		[ -e "$VOL" ] || [ -n "$AFTER" ] || { say "no $VOL: nothing to stop"; return 0; }
		lock
		stop
		;;
	*) usage ;;
	esac
}

gate_main "$@"
