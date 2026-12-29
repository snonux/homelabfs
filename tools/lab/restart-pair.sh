#!/bin/sh
# restart-pair.sh (tasks mc5, 8m5): the FreeBSD side of the steps M1 to M8 and K2 on a local pair of VMs.
# docs/lab/Restart-pair.md binds; read it first. Runs as root in the VM, on stdin,
# called by restart-pair-drive.py:
#
#     ssh ... 'exec /bin/sh -s -- ACTION RUN [ARGS]' < tools/lab/restart-pair.sh
#
#   facts RUN POOL         read-only: what the run needs; exit 1 on any BAD
#   setup RUN POOL         the run's folder; the new dataset POOL/hfs-RUN is the jail's root
#   install RUN SHA SHA    check the uploaded homelabfs and hfs-lab, make them runnable
#   begin RUN              the jail, two volumes a and b, a claim store for each
#   guest-files RUN V      the client's files of volume V as a tar, a key among them
#   config RUN V           the daemon's configuration
#   clock RUN              what time it is here, and the load; FreeBSD does not count stolen CPU time
#   log RUN NAME           a whole log: state-V, supervise-V, alone-V
#   dropped RUN LABEL      how many packets of that capture were lost: tcpdump's own count
#   capture RUN LABEL      what tcpdump kept from the part "arm" with that label on, for the driver's eyes only:
#                          it has the machines' names and hardware addresses
#   rescue RUN V           BY HAND ONLY, if nobody answers and Rocky has a mount: IO for all calls
#   rescue-end RUN V       SIGTERM to that
#   do RUN LABEL WHAT [ARGS]   one part of a step; writes $DIR/evidence/LABEL.txt, once. Only the end and a
#                    person's own parts (LABEL x-...) may be asked for again; each gets a file of its own:
#     alone V        nfs-serve without a supervisor       alone-end V   SIGTERM to it
#     gap V SECONDS  stop it; nobody listens for so long; start it; when the first call comes
#     up V           nfs-supervise with its daemon        down V        SIGTERM to it: an accepted stop
#     kill V         SIGKILL to the daemon, until it serves again or is refused
#     look V         what that left: daemons, killed.json, the alarm, the log
#     hup V          SIGHUP to the supervisor: a daemon serves, and the restart is allowed again
#     fence V        SIGKILL to the daemon, then SIGUSR1 to the supervisor while it is starting;
#                    the new daemon is held with SIGSTOP until then, so that it cannot serve before
#     hold V         SIGKILL to the daemon, then SIGSTOP to the new one: nobody answers
#     arm V          tcpdump begins, then hup: so each connection is in the capture from its first packet on
#     strike V BYTES as kill, as soon as the capture has so many bytes: in the middle of Rocky's calls
#     wire V         tcpdump ends; then what look says
#     release V      SIGCONT to it: it serves             expire V      wait for IO instead
#     end -          claim stores and jail go, also what a begin that stopped has left; the dataset
#                    and the folder stay
#
# NEVER on a lab host: every action refuses a machine that is no VM guest, that has bhyve
# loaded or VMs of its own, or that has a name of the lab. It makes only what has the run's name,
# and ends only processes in the run's own jail. Only the daemon ever gets SIGKILL.
# A part prints lines "READ name value", "STATE {json}", "LOG ...", "KILLED {json}|none", and ends
# with "RESULT OK LABEL" or "RESULT STOP LABEL: why". It judges nothing: restart_pair_judge.py does.
# Exit: 0 done, 1 a check failed or STOP, 2 refused.
# shellcheck disable=SC2329 # some functions are called by until_true and at_once only
set -eu
umask 077
LC_ALL=C TZ=UTC
export LC_ALL TZ
P=
[ -n "$P" ] || PATH=/sbin:/bin:/usr/sbin:/usr/bin
export PATH
JAIL=hfsmc5pair
SERVER=10.99.0.1 CLIENT=10.99.0.2
WAIT_S=260 # for any end of a restart: 120 s to serve, 70 s to be ended, and some more
CALL_S=90  # for the first call after a gap; the limit of M1 is 60 s
BAD=0

refuse() {
	echo "REFUSED $*" >&2
	exit 2
}
stop() {
	echo "RESULT STOP $LABEL: $*"
	exit 1
}
ok() { echo "OK $*"; }
bad() {
	echo "BAD $*"
	BAD=1
}
match() { printf '%s\n' "$1" | grep -Eqx -- "$2"; }
now() { date -u +%s; }
fine() { date -u +%s.%3N; } # with milliseconds, for a reading
millis() { date -u +%s%3N; } # the same as one whole number, to count with
lines() { wc -l <"$1" | tr -d ' '; }

# --- what must be so before anything is made ------------------------------------------

guards() {
	[ "$(uname -s)" = FreeBSD ] || refuse 'this runs in a FreeBSD VM'
	[ "$(id -u)" = 0 ] || refuse 'this needs root in the VM'
	[ "$(sysctl -n kern.vm_guest)" != none ] || refuse 'this machine is no VM guest; the script never runs on a lab host'
	! kldstat -q -m vmm || refuse 'bhyve is loaded: this is a VM host, not a test VM'
	[ -z "$(ls "$P/dev/vmm" 2>/dev/null)" ] || refuse 'VMs run here: this is a VM host, not a test VM'
	case $(hostname) in
	f[0-3] | f[0-3].* | hfs-test[0-9]*) refuse 'this machine has the name of a lab host' ;;
	esac
}
# volume V: its ports, and where it is in the jail and outside.
volume() {
	case $1 in
	a) PORT=32049 APIPORT=32051 ETCDPORT=32379 PEERPORT=32380 ;;
	b) PORT=32149 APIPORT=32151 ETCDPORT=32479 PEERPORT=32480 ;;
	*) refuse "volume $1" ;;
	esac
	V=$1 LAB=/lab-$1
	STATES=$DIR/log/state-$V.log LOGS=$DIR/log/supervise-$V.log ALONE=$DIR/log/alone-$V.log
	CONFIG=$LAB/config.json KILLEDJSON=$ROOT$LAB/csi/killed.json
}
listening() { sockstat -4l -p "$1" | awk 'NR > 1 {found = 1} END {exit !found}'; }
interface() { ifconfig | awk -v a="$SERVER" '/^[a-z]/ {i = $1; sub(":", "", i)} $1 == "inet" && $2 == a {print i; exit}'; }
facts() {
	match "$1" '[A-Za-z][A-Za-z0-9_.-]*' || refuse 'the name of the pool'
	missing=
	for c in awk daemon date hostname ifconfig jail jexec jls mount pgrep ps sed sha256 sockstat sysctl tail tar tcpdump umount zfs zpool; do
		command -v "$c" >/dev/null || missing="$missing $c"
	done
	[ -x "$P/rescue/zpool" ] || missing="$missing /rescue/zpool"
	if [ -z "$missing" ]; then ok 'commands'; else bad "commands missing:$missing"; fi
	ok "release $(uname -r)"
	echo "CLOCK $(fine)"
	if [ -n "$(interface)" ]; then ok "$SERVER is here"; else bad "$SERVER is not here"; fi
	for p in 32049 32051 32379 32380 32149 32151 32479 32480; do
		if listening "$p"; then bad "port $p is taken"; fi
	done
	if jls -j "$JAIL" jid >/dev/null 2>&1; then bad "jail $JAIL exists: an earlier run is not cleared away"; else ok "no jail $JAIL"; fi
	# Two jails cannot share an address: jail(8) refuses the second one.
	if jls ip4.addr 2>/dev/null | tr ',' '\n' | grep -Fqx "$SERVER"; then bad "another jail has $SERVER"; fi
	if [ -e "$DIR" ] || [ -L "$DIR" ]; then bad "$DIR exists: a run name is never used twice"; else ok 'the run name is new'; fi
	if zfs list -H -o name "$1/hfs-$RUN" >/dev/null 2>&1; then bad "dataset $1/hfs-$RUN exists"; else ok 'the dataset is new'; fi
	free=$(zfs get -Hp -o value available "$1" 2>/dev/null) || free=
	if match "$free" '[0-9]{1,18}' && [ "$free" -ge 6442450944 ]; then ok "$free bytes free in the pool"; else bad "free in the pool: '$free', want 6 GiB"; fi
	# Never changed for this run: with another value every restart is rightly refused.
	mode=$(zpool get -H -o value failmode "$1" 2>/dev/null) || mode=
	if [ "$mode" = wait ]; then ok 'failmode is wait'; else bad "failmode is '$mode', not wait"; fi
}

# --- setup ----------------------------------------------------------------------------

ours() {
	[ ! -L "$DIR" ] && [ "$(cat "$DIR/run" 2>/dev/null)" = "$RUN" ] || refuse "$DIR is not this run's"
	DS=$(cat "$DIR/dataset") || refuse 'setup did not end'
}
setup() {
	match "$1" '[A-Za-z][A-Za-z0-9_.-]*' || refuse 'the name of the pool'
	[ ! -e "$DIR" ] && [ ! -L "$DIR" ] || refuse "$DIR exists: a run name is never used twice"
	DS=$1/hfs-$RUN
	! zfs list -H -o name "$DS" >/dev/null 2>&1 || refuse "dataset $DS exists"
	mkdir "$DIR" "$DIR/evidence" "$DIR/log" "$ROOT"
	echo "$RUN" >"$DIR/run"
	# The whole root is on it: the restart needs failmode=wait under every part of a volume.
	zfs create -o quota=6G -o compression=off -o atime=off -o mountpoint="$ROOT" "$DS"
	mkdir "$ROOT/bin" "$ROOT/sbin" "$ROOT/dev" "$ROOT/vol" "$ROOT/metrics"
	# The supervisor asks zpool(8) for the failmode, inside the jail. This one needs no library.
	cp "$P/rescue/zpool" "$ROOT/sbin/zpool"
	echo "$DS" >"$DIR/dataset"
	ok "dataset $DS"
}
install() {
	ours
	match "$1$2" '[0-9a-f]{128}' || refuse 'sha256'
	[ "$(sha256 -q "$ROOT/bin/homelabfs")" = "$1" ] && [ "$(sha256 -q "$ROOT/bin/hfs-lab")" = "$2" ] || refuse 'an uploaded binary differs'
	chmod 0500 "$ROOT/bin/homelabfs" "$ROOT/bin/hfs-lab"
	ok 'the binaries are those of the plan'
}
lab_env() {
	HOMELABFS_LAB_ROLE=$1 HOMELABFS_LAB_DIR=$LAB HOMELABFS_LAB_VOLUME=/vol/$V
	HOMELABFS_LAB_LISTEN=$SERVER HOMELABFS_LAB_CLIENT=$CLIENT
	HOMELABFS_LAB_PORT=$PORT HOMELABFS_LAB_API_PORT=$APIPORT HOMELABFS_LAB_ETCD_PORT=$ETCDPORT HOMELABFS_LAB_PEER_PORT=$PEERPORT
	export HOMELABFS_LAB_ROLE HOMELABFS_LAB_DIR HOMELABFS_LAB_VOLUME HOMELABFS_LAB_LISTEN HOMELABFS_LAB_CLIENT \
		HOMELABFS_LAB_PORT HOMELABFS_LAB_API_PORT HOMELABFS_LAB_ETCD_PORT HOMELABFS_LAB_PEER_PORT
}
role() {
	lab_env "$1"
	jexec "$JAIL" /bin/hfs-lab '-test.run=^TestGuestVMLab$' -test.v -test.timeout=100s
}
begin() {
	mount -t devfs -o ruleset=4 devfs "$ROOT/dev"
	# The VM's own stack: no address is added or taken. Every other setting is jail(8)'s default.
	jail -c name="$JAIL" path="$ROOT" host.hostname="$JAIL" ip4.addr="$SERVER,127.0.0.1" persist
	# Without it the pool is unknown in the jail, and each restart is refused for that.
	zfs jail "$JAIL" "$DS"
	mode=$(jexec "$JAIL" /sbin/zpool get -H -o value failmode "${DS%%/*}") || mode=unknown
	echo "READ failmode_in_jail $mode"
	[ "$mode" = wait ] || stop "in the jail failmode is '$mode', not wait: every restart would be refused"
	for v in a b; do
		volume "$v"
		role prepare-restart
		grep -q '"nfs_restart_after_kill": true' "$ROOT$CONFIG" || stop 'the key is not in the configuration'
		: >"$STATES"
		: >"$LOGS"
		: >"$ALONE"
		lab_env etcd
		daemon -f -p "$DIR/etcd-$V.pid" -o "$DIR/log/etcd-$V.log" jexec "$JAIL" /bin/hfs-lab '-test.run=^TestGuestVMLab$' -test.v -test.timeout=0
		until_true 90 grep -q '^LAB ' "$DIR/log/etcd-$V.log" || stop 'the claim store is not ready'
	done
}

# --- the processes --------------------------------------------------------------------

# Each look starts some programs. For 3 s until_true looks ten times a second, then once: in a slow VM with one CPU the
# looks took three quarters of it from the daemon that they waited for (task 8m5, K3). at_once goes on looking ten times
# a second: for a moment that is itself measured, or that decides when the kill comes.
until_true() { look_every 1 "$@"; }
at_once() { look_every 0.1 "$@"; }
look_every() { # PAUSE SECONDS COMMAND...
	pause=$1 end=$(($(now) + $2)) often=$(($(now) + 3))
	shift 2
	until "$@" 2>/dev/null; do
		[ "$(now)" -lt "$end" ] || return 1
		if [ "$(now)" -lt "$often" ]; then sleep 0.1; else sleep "$pause"; fi
	done
}
# our_jail: the jail with that name is this run's, not one of an earlier run.
our_jail() { [ "$(jls -j "$JAIL" path 2>/dev/null)" = "$ROOT" ]; }
# is_ours PID PARENT WORD...: right now PID is a process of root in the run's jail, its
# parent is PARENT (- for any), and its command line has the words, one after the other.
# No signal goes out without this look.
is_ours() {
	match "$1" '[1-9][0-9]{0,9}' && [ "$1" != 1 ] || return 1
	our_jail && jid=$(jls -j "$JAIL" jid 2>/dev/null) || return 1
	who=$1 parent=$2
	shift 2
	ps -ww -o pid= -o ppid= -o jid= -o uid= -o args= -p "$who" 2>/dev/null |
		awk -v p="$who" -v pp="$parent" -v j="$jid" -v w="$*" '
			$1 == p && (pp == "-" || $2 == pp) && $3 == j && $4 == 0 {
				line = $5
				for (i = 6; i <= NF; i++) line = line " " $i
				if (index(line " ", w " ")) found = 1
			}
			END {exit !found}'
}
not_ours() { ! is_ours "$@"; }
supervisor() {
	SUP=$(cat "$DIR/supervise-$V.pid" 2>/dev/null) && is_ours "$SUP" - homelabfs nfs-supervise --config "$CONFIG"
}
# daemon_pid STATE: DAEMON, of the supervisor's last word with a PID, and proved to be its child.
daemon_pid() {
	DAEMON=$(sed -n "s/^{\"supervisor\":\"$1\",.*\"pid\":\([0-9]*\).*/\1/p" "$STATES" | tail -n 1)
	is_ours "$DAEMON" "$SUP" homelabfs nfs-serve --config "$CONFIG"
}
# count_daemons: every daemon of this volume, whoever started it.
count_daemons() { pgrep -j "$JAIL" -f "nfs-serve --config $CONFIG" | wc -l | tr -d ' '; }
both() {
	supervisor || stop 'the supervisor is not there'
	daemon_pid serving || stop 'the daemon is not there'
	echo "READ supervisor $SUP"
	echo "READ old_pid $DAEMON"
}

# --- what the supervisor says ----------------------------------------------------------

mark() { STATES_AT=$(lines "$STATES") LOG_AT=$(lines "$LOGS"); }
said() { tail -n "+$((STATES_AT + 1))" "$STATES" | grep -Eq "$1"; }
since() {
	tail -n "+$((STATES_AT + 1))" "$STATES" | sed 's/^/STATE /'
	tail -n "+$((LOG_AT + 1))" "$LOGS" | sed 's/^/LOG /'
}
fails() {
	since
	stop "$@"
}
# verdict: how a restart ended, and what is left of it.
verdict() {
	until_true "$WAIT_S" said '"supervisor":"(serving|refusing|unanswered)"' || fails "nothing serves or refuses after $WAIT_S s"
	echo "READ settled $(fine)"
	if daemon_pid serving; then echo "READ pid $DAEMON"; fi
}
left() {
	echo "READ daemons $(count_daemons)"
	if [ -e "$KILLEDJSON" ]; then echo "KILLED $(tr -d '\n' <"$KILLEDJSON")"; else echo 'KILLED none'; fi
	# The alarm's file follows the state. What it says when the time is over is the reading, right or wrong.
	if [ -e "$KILLEDJSON" ]; then want=1; else want=0; fi
	until_true 15 alarm_is "$want" || true
	echo "READ spent $(alarm)"
	since
}
alarm() { sed -n 's/^homelabfs_supervisor_restart_spent{.*} \([0-9]*\)$/\1/p' "$ROOT"/metrics/*"$(id_of)"*; }
alarm_is() { [ "$(alarm)" = "$1" ]; }
id_of() { sed -n 's/.*"volume_id": "\([0-9a-f-]*\)".*/\1/p' "$ROOT$CONFIG"; }
# kill_daemon [COMMAND...]: what the kill waits for comes after the longer looks, so that little is written meanwhile.
kill_daemon() {
	both
	mark
	[ $# = 0 ] || "$@"
	daemon_pid serving || stop 'the daemon is not there'
	echo "READ killed $(fine)"
	kill -KILL "$DAEMON"
	OLD=$DAEMON
}
# child_of_supervisor: DAEMON, if the supervisor has a daemon that is not the killed one.
child_of_supervisor() {
	DAEMON=$(pgrep -j "$JAIL" -P "$SUP" -f "nfs-serve --config $CONFIG" | grep -vx "$OLD" | head -n 1)
	[ -n "$DAEMON" ] && is_ours "$DAEMON" "$SUP" homelabfs nfs-serve --config "$CONFIG"
}
# stop_new_daemon: SIGSTOP to the one that the supervisor starts now, before it can serve. It is
# looked for without a pause: with a small volume on a fast machine it serves after some tenths of a second.
stop_new_daemon() {
	end=$(($(now) + 60))
	until child_of_supervisor; do
		[ "$(now)" -lt "$end" ] || fails 'no daemon was started'
	done
	kill -STOP "$DAEMON"
	echo "READ new_pid $DAEMON"
	echo "READ stopped $(fine)"
	until_true 60 said "\"supervisor\":\"starting\",.*\"pid\":${DAEMON}[,}]" || fails 'the supervisor does not say that it starts it'
	sleep 3
	! said '"supervisor":"(serving|refusing)"' || fails 'too late: it had served, or was ended'
}

# --- the parts of the steps -----------------------------------------------------------

boot() { echo "READ boot $(sysctl -n kern.boottime | sed -n 's/^{ sec = \([0-9]*\),.*/\1/p')"; }
# claimed: the volume has a claim, without which nobody can stage it. Whatever step comes first makes it.
claimed() {
	[ -e "$DIR/claimed-$V" ] || role claim
	: >"$DIR/claimed-$V"
}
start_alone() {
	READY_AT=$(lines "$ALONE")
	# shellcheck disable=SC2016 # expanded by the inner shell
	daemon -f -p "$DIR/alone-$V.pid" /bin/sh -c 'exec jexec "$1" /bin/homelabfs nfs-serve --config "$2" --disposable-validation >>"$3" 2>&1' \
		sh "$JAIL" "$CONFIG" "$ALONE"
}
is_ready() { tail -n "+$((READY_AT + 1))" "$ALONE" | grep -q '^{.*"listen"'; }
alone_pid() { ONE=$(cat "$DIR/alone-$V.pid" 2>/dev/null) && is_ours "$ONE" - homelabfs nfs-serve --config "$CONFIG"; }
alone() {
	start_alone
	until_true 150 is_ready || stop 'the daemon is not ready'
	alone_pid || stop 'the daemon is not there'
	echo "READ pid $ONE"
	claimed
}
stop_alone() {
	alone_pid || stop 'the daemon is not there'
	kill -TERM "$ONE"
	until_true 60 not_ours "$ONE" - homelabfs nfs-serve || stop 'the daemon does not end'
	! listening "$PORT" || stop 'somebody still listens'
	echo "READ gone $(fine)"
}
# gap SECONDS: while nobody listens a client can send no data, so the first segment with
# data is its first call.
# It lasts at least SECONDS, as the judge asks: counted in milliseconds, because whole seconds
# ended it up to a second early (run restart-pair-20261226-r1, nine of the twelve gaps of M1).
gap() {
	match "$1" '[0-9]{1,3}' || refuse "gap $1"
	stop_alone
	over=$(($(millis) + $1 * 1000))
	first=$DIR/evidence/$LABEL.call
	tcpdump -i "$(interface)" -n -tt -l -c 1 "src host $CLIENT and dst port $PORT and tcp[13] & 8 != 0" >"$first" 2>/dev/null </dev/null &
	dump=$!
	# However this part ends: tcpdump would else wait for one more packet, perhaps for ever.
	trap 'kill "$dump" 2>/dev/null || true' EXIT
	while [ "$(millis)" -lt "$over" ]; do sleep 0.2; done
	echo "READ started $(fine)"
	start_alone
	at_once 150 listening "$PORT" || stop 'nobody listens'
	echo "READ listens $(fine)"
	at_once "$CALL_S" test -s "$first" || true
	echo "READ call $(sed -n '1s/^\([0-9.]*\) .*/\1/p' "$first")"
	until_true 150 is_ready || stop 'the daemon is not ready'
	echo "READ ready $(fine)"
}
up() {
	mark
	# As deploy/nfs-supervise/homelabfs_supervise starts it: a session of its own, and no
	# reader behind its output. exec and jexec keep the PID that daemon(8) wrote down.
	# shellcheck disable=SC2016 # expanded by the inner shell
	daemon -f -p "$DIR/supervise-$V.pid" /bin/sh -c 'exec jexec "$1" /bin/homelabfs nfs-supervise --config "$2" --disposable-validation --textfile /metrics >>"$3" 2>>"$4"' \
		sh "$JAIL" "$CONFIG" "$STATES" "$LOGS"
	until_true "$WAIT_S" said '"supervisor":"(serving|refusing|unanswered|waiting)"' || fails 'the supervisor says nothing'
	both
	claimed
	left
}
hup() {
	supervisor || stop 'the supervisor is not there'
	mark
	echo "READ asked $(fine)"
	kill -HUP "$SUP"
	until_true "$WAIT_S" said '"supervisor":"serving"' || fails 'the daemon does not serve'
	echo "READ settled $(fine)"
	# It is asked every 10 s, and only then the next restart is allowed.
	until_true 45 test ! -e "$KILLEDJSON" || fails 'killed.json stays'
	echo "READ allowed $(fine)"
	both
	left
}
fence() {
	kill_daemon
	stop_new_daemon
	kill -USR1 "$SUP"
	echo "READ signal_supervisor USR1"
	sleep 1 # the supervisor has asked it to end by now, which it hears once it goes on
	is_ours "$DAEMON" "$SUP" homelabfs nfs-serve --config "$CONFIG" || fails 'the held daemon is not there'
	kill -CONT "$DAEMON"
	verdict
	left
}
hold() {
	kill_daemon
	stop_new_daemon
	echo "$STATES_AT $LOG_AT $DAEMON" >"$DIR/held-$V"
}
held() {
	supervisor || stop 'the supervisor is not there'
	read -r STATES_AT LOG_AT HELD <"$DIR/held-$V" || stop 'nothing is held'
	rm "$DIR/held-$V"
}
release() {
	held
	is_ours "$HELD" "$SUP" homelabfs nfs-serve --config "$CONFIG" || fails 'the held daemon is not there'
	echo "READ released $(fine)"
	kill -CONT "$HELD"
	verdict
	left
}
expire() {
	held
	verdict
	left
}
# again: it ends at once, so that Rocky can unmount directly after the restart.
again() {
	kill_daemon "$@"
	echo "$STATES_AT $LOG_AT" >"$DIR/killed-$V"
	verdict
	since
}
look() {
	supervisor || stop 'the supervisor is not there'
	read -r STATES_AT LOG_AT <"$DIR/killed-$V" || stop 'nothing was killed'
	[ "$WHAT" = wire ] || sleep 5 # a third daemon would be here by then
	left
}
# is_dump: tcpdump of this run runs. It is outside the jail, so the file that it writes to says whose it is.
is_dump() {
	DUMP=$(cat "$DIR/dump.pid" 2>/dev/null) && match "$DUMP" '[1-9][0-9]{1,9}' &&
		ps -ww -o args= -p "$DUMP" 2>/dev/null | grep -Fq "tcpdump -i $(interface) -n -s 0 -U --immediate-mode -w $DIR/log/"
}
no_dump() { ! is_dump; }
# dropped [LABEL]: how many packets the kernel did not give to tcpdump, of the last capture or of this arm's.
dropped() {
	sed -n 's/^\([0-9]*\) packets\{0,1\} dropped by kernel$/\1/p' "$DIR/log/${1:-$(cat "$DIR/dump")}.dump" | grep .
}
counted() { dropped >/dev/null; }
end_dump() {
	is_dump || return 0
	kill -INT "$DUMP"
	until_true 30 no_dump || stop 'tcpdump does not end'
	# Its last words come through daemon(8), so they can be later than its end.
	until_true 30 counted || stop 'tcpdump does not say what was dropped'
}
arm() {
	no_dump || stop 'an earlier capture still runs'
	echo "$LABEL" >"$DIR/dump"
	daemon -f -p "$DIR/dump.pid" -o "$DIR/log/$LABEL.dump" tcpdump -i "$(interface)" -n -s 0 -U --immediate-mode \
		-w "$DIR/log/$LABEL.pcap" "tcp port $PORT and host $CLIENT"
	until_true 30 grep -q 'listening on' "$DIR/log/$LABEL.dump" || stop 'tcpdump does not listen'
	hup
}
captured() { [ "$(stat -f %z "$DIR/log/$(cat "$DIR/dump").pcap")" -ge "$1" ]; }
calls_come() { at_once 120 captured "$1" || stop 'Rocky sends nothing'; }
strike() {
	match "$1" '[1-9][0-9]{3,6}' || refuse "bytes $1"
	is_dump || stop 'nothing captures'
	again calls_come "$1"
}
wire() {
	is_dump || stop 'nothing captures'
	end_dump
	echo "READ dropped $(dropped)"
	look
}
# refuses: the last that the supervisor said is that it answers every call with IO. It has no daemon then.
refuses() { tail -n 1 "$STATES" | grep -q '^{"supervisor":"refusing"'; }
# down: only a supervisor without a stage accepts it, also one that refuses. Nothing is killed.
down() {
	supervisor || stop 'the supervisor is not there'
	refuses || both
	mark
	kill -TERM "$SUP"
	until_true 120 not_ours "$SUP" - homelabfs nfs-supervise || fails 'the supervisor does not end: is a stage recorded?'
	echo "READ daemons $(count_daemons)"
	since
}
# finish: what is not there needs no end. So it also clears a begin that stopped half way, and
# may be asked again after an end that stopped.
# nothing_left [WHAT]: no process, or none that pgrep finds by WHAT, is in the run's jail.
nothing_left() {
	pgrep -j "$JAIL" "$@" >/dev/null || return 0
	ps -ww -o pid= -o args= -J "$JAIL" | sed 's/^/LEFT /'
	stop 'something is left in the jail'
}
# A claim store that ends too early leaves a stage that nobody can give back, and then no supervisor that
# accepts its stop: so it stays as long as one of them runs.
finish() {
	end_dump
	if our_jail; then
		nothing_left -f '^/bin/homelabfs nfs-'
		for v in a b; do
			volume "$v"
			etcd=$(cat "$DIR/etcd-$V.pid" 2>/dev/null) || continue
			is_ours "$etcd" - hfs-lab || continue
			kill -TERM "$etcd"
			until_true 60 not_ours "$etcd" - hfs-lab || stop 'the claim store does not end'
		done
		nothing_left
		jail -r "$JAIL"
	elif jls -j "$JAIL" jid >/dev/null 2>&1; then
		stop "the jail is not this run's"
	fi
	if mount -p | awk -v d="$ROOT/dev" '$2 == d {found = 1} END {exit !found}'; then umount "$ROOT/dev"; fi
}
# rescue: not part of a run. Hard mounts get IO, and can then be unmounted.
rescue() {
	! listening "$PORT" || refuse "somebody listens on port $PORT already"
	jexec "$JAIL" /bin/homelabfs nfs-serve --refuse-all --config "$CONFIG" --disposable-validation
}
# rescue_end: to end the ssh of "rescue" does not end the program in the VM.
rescue_end() {
	pid=$(pgrep -j "$JAIL" -f "nfs-serve --refuse-all --config $CONFIG" | head -n 1)
	is_ours "$pid" - homelabfs nfs-serve --refuse-all --config "$CONFIG" || stop 'no rescue runs'
	kill -TERM "$pid"
	until_true 60 not_ours "$pid" - homelabfs nfs-serve --refuse-all || stop 'the rescue does not end'
	echo "RESULT OK rescue-end $V"
}

part() {
	echo "READ run $RUN"
	echo "READ at $(fine)"
	boot
	case $WHAT in
	begin) begin ;;
	alone) alone ;;
	gap) gap "$1" ;;
	alone-end) stop_alone ;;
	up) up ;;
	kill) again ;;
	look) look ;;
	hup) hup ;;
	fence) fence ;;
	hold) hold ;;
	arm) arm ;;
	strike) strike "$1" ;;
	wire) wire ;;
	release) release ;;
	expire) expire ;;
	down) down ;;
	end) finish ;;
	esac
	echo "RESULT OK $LABEL"
}
# once: in a shell of its own with set -e, so that any command that fails ends it.
once() {
	match "$LABEL" '[a-z][a-z0-9-]{0,30}' || refuse "label $LABEL"
	file=$DIR/evidence/$LABEL.txt
	case $LABEL in
	end | x-*)
		n=1
		# Two commands: FreeBSD's sh gives "file" the old n if both stand in one.
		while [ -e "$file" ]; do
			n=$((n + 1))
			file=$DIR/evidence/$LABEL-$n.txt
		done
		;;
	esac
	[ ! -e "$file" ] || refuse "$LABEL ran already: nothing is repeated"
	set +e
	(set -e; part "$@") >"$file" 2>&1
	rc=$?
	set -e
	[ "$rc" = 0 ] || tail -n 1 "$file" | grep -q '^RESULT STOP ' || echo "RESULT STOP $LABEL: a command failed with $rc; the line before is its message" >>"$file"
	cat "$file" || rc=1 # the driver is gone: this turn is the last
	[ "$rc" = 0 ] && return
	end_dump # nobody else ends it once the run has stopped
	exit 1
}
steps() {
	[ $# -ge 3 ] || refuse 'do RUN LABEL WHAT V'
	LABEL=$1 WHAT=$2 v=$3
	if [ "$WHAT" = end ]; then
		[ -e "$DIR/evidence/begin.txt" ] || refuse 'begin did not run: there is nothing to end'
	else
		[ "$(tail -n 1 "$DIR/evidence/begin.txt" 2>/dev/null)" = 'RESULT OK begin' ] || refuse 'begin did not end well'
	fi
	shift 3
	case $WHAT in
	end) [ "$v" = - ] || refuse 'end takes no volume' ;;
	alone | alone-end | up | kill | look | hup | fence | hold | release | arm | strike | wire | expire | down | gap) volume "$v" ;;
	*) refuse "what: $WHAT" ;;
	esac
	case $WHAT in gap | strike) want=1 ;; *) want=0 ;; esac
	[ $# = "$want" ] || refuse "argument count: $WHAT $#"
	once "$@"
}

main() {
	action=${1-} RUN=${2-}
	match "$RUN" 'restart-pair-[0-9]{8}-r[0-9]{1,2}' || refuse "action and run: $action $RUN"
	shift 2
	DIR=$P/var/tmp/hfs-$RUN
	ROOT=$DIR/root
	case $action in
	facts | setup | guest-files | config | log | capture | dropped | rescue | rescue-end) want=1 ;;
	install) want=2 ;;
	begin | clock) want=0 ;;
	do) want=$# ;;
	*) refuse "action: $action" ;;
	esac
	[ $# = "$want" ] || refuse "argument count: $action $#"
	guards
	case $action in
	facts) facts "$1" ;;
	setup) setup "$1" ;;
	install) install "$1" "$2" ;;
	begin) ours; LABEL=begin WHAT=begin; once ;;
	guest-files) ours; volume "$1"; tar -c -f - -C "$ROOT$LAB" guest ;;
	clock)
		echo "LOAD $(sysctl -n vm.loadavg | awk '{print $2}')"
		echo "CLOCK $(fine)"
		;;
	config) ours; volume "$1"; cat "$ROOT$CONFIG" ;;
	log) match "$1" '(state|supervise|alone)-[ab]' || refuse "log $1"; ours; cat "$DIR/log/$1.log" ;;
	capture) match "$1" 'k2-[0-9]{3}-arm' || refuse "capture $1"; ours; cat "$DIR/log/$1.pcap" ;;
	dropped) match "$1" 'k2-[0-9]{3}-arm' || refuse "dropped $1"; ours; dropped "$1" ;;
	rescue) ours; volume "$1"; rescue ;;
	rescue-end) ours; volume "$1"; LABEL=rescue-end; rescue_end ;;
	do) ours; steps "$@" ;;
	esac
	exit "$BAD"
}
main "$@"
