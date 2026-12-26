#!/bin/sh
# old-workspaces-pair.sh (task fl5, D6): the FreeBSD side of the window on a local
# pair of VMs. docs/lab/Old-workspaces-pair.md binds; read it first. Runs as root in the
# VM, on stdin, called by old-workspaces-pair-drive.py:
#
#     ssh ... 'exec /bin/sh -s -- ACTION RUN [ARGS]' < tools/lab/old-workspaces-pair.sh
#
#   facts RUN POOL          read-only: what the run needs; exit 1 on any BAD
#   setup RUN POOL QUOTA    the run's folder and the new dataset POOL/hfs-RUN
#   install RUN SHA SHA     check the uploaded homelabfs and hfs-lab, make them runnable
#   begin RUN               jail, volume, claim store, supervisor: the first start
#   guest-files RUN         the client's files as a tar, a key among them
#   load RUN                read-only: the VM's load now
#   full RUN                the space after Rocky's last write; changes nothing
#   clean-1 to clean-4 RUN  SIGHUP to the supervisor: a clean stop and a start
#   kill RUN                SIGKILL to the daemon, then SIGHUP: a start
#   snapshot RUN            a ZFS snapshot, then as clean
#   held RUN                SIGHUP once more while the snapshot holds the space: the sheet expects a refusal
#   freed RUN               destroy that snapshot, then SIGHUP: a start
#   first-kill RUN          as kill, with room for one more workspace
#   second-kill RUN         as kill, right after it: no room, and only evidence there. If the start is
#                           refused for want of space, that is written down and it is asked for once more
#   room RUN                a larger quota for the dataset: a full volume takes no write
#   writes RUN              while Rocky writes, for longer than the index waits for its commit: SIGKILL to
#                           the daemon. The export then answers I/O errors, which ends Rocky's writes
#   written RUN             SIGHUP: the start after that
#   clean-5 RUN             as the others; the workspace that was killed in the middle of writes goes
#   end RUN                 a clean stop of all; the dataset and the folder stay
#   log RUN NAME            state, supervise or etcd: a whole log
#   config RUN              the daemon's configuration
#
# NEVER on a lab host: every action refuses a machine that is no VM guest or does not say so,
# that has bhyve loaded, or that has not the wire's address (facts only says so). It makes only
# what has the run's name, and removes nothing but its own snapshot in freed, and at a clean end
# the jail and the jail's /dev.
#
# begin to end are the steps. Each writes $DIR/evidence/STEP.txt, prints it, and ends with
# "RESULT OK STEP" or "RESULT STOP STEP: why". A step runs once. Its lines:
#   READ name value     a reading         BEFORE/AFTER ...   one workspace (KILLED: after the kill; LEFT: after a refused start)
#   STATE {json}        the supervisor's  LOG ...            its log, the daemon's too
#   STATUS {json}       nfs-status
#   CPU t pid P age A time T ticks U N S I D free F   each second: the daemon's age and CPU time by ps,
#                       kern.cp_time of the VM (user nice sys interrupt idle), the dataset's free bytes
#   DISK ...            zpool iostat -y -H -p -l -T u POOL 1: a line with the time, one with the values
# This side judges nothing: old_workspaces_judge.py does.
# Exit: 0 done, 1 a check failed or STOP, 2 refused.
set -eu
umask 077
LC_ALL=C TZ=UTC
export LC_ALL TZ
P=
[ -n "$P" ] || PATH=/sbin:/bin:/usr/sbin:/usr/bin:/usr/local/sbin:/usr/local/bin
export PATH
JAIL=hfsoldpair
SERVER=10.99.0.1 CLIENT=10.99.0.2
PORT=32049 APIPORT=32051 ETCDPORT=32379 PEERPORT=32380
SNAP=pair
WAIT_S=150  # for a start; over nfs-supervise's own two minutes, so that its verdict is seen
LOOK_S=60   # for the daemon's look at the old workspaces
QUIET_S=8   # so long the free space must stay the same: more than a transaction group's 5 s
SETTLE_S=90 # but no longer than this
WRITES_S=80 # so long Rocky has written before the kill: the index is committed once a minute, and the clocks of the VMs differ
MORE=402653184 # by so much room makes the quota larger, 384 MiB
BAD=0 TICKED='' IOSTAT=''

refuse() {
	echo "REFUSED $*" >&2
	exit 2
}
stop() {
	[ -z "$IOSTAT" ] || disk_ends
	echo "RESULT STOP $STEP: $*"
	exit 1
}
ok() { echo "OK $*"; }
bad() {
	echo "BAD $*"
	BAD=1
}
match() { printf '%s\n' "$1" | grep -Eqx -- "$2"; }
now() { date +%s; }
get() { zfs get -Hp -o value "$1" "$DS"; }

# --- what must be so before anything is made ------------------------------------------

guards() {
	[ "$(uname -s)" = FreeBSD ] || refuse 'this runs in a FreeBSD VM'
	[ "$(id -u)" = 0 ] || refuse 'this needs root in the VM'
	guest=$(sysctl -n kern.vm_guest) || guest=
	[ -n "$guest" ] || refuse 'kern.vm_guest has no answer, so it is not known whether this is a VM guest'
	[ "$guest" != none ] || refuse 'this machine is no VM guest; the script never runs on a lab host'
	! kldstat -q -m vmm || refuse 'bhyve is loaded: this is a VM host, not a test VM'
}
here() { ifconfig | grep -q "inet $SERVER "; }
port_free() {
	others=$(sockstat -4l -p "$1" | awk 'NR > 1') || { bad "sockstat for port $1"; return 0; }
	if [ -z "$others" ]; then ok "port $1 is free"; else bad "port $1 is taken"; fi
}
facts() {
	match "$1" '[A-Za-z][A-Za-z0-9_.-]*' || refuse 'the name of the pool'
	missing=
	for c in awk daemon date dd find ifconfig jail jexec jls mount ps sha256 sockstat sysctl tail tar umount zfs zpool; do
		command -v "$c" >/dev/null || missing="$missing $c"
	done
	if [ -z "$missing" ]; then ok 'commands'; else bad "commands missing:$missing"; fi
	release=$(uname -r)
	case $release in 15.1-*) ok "release $release" ;; *) bad "release $release, want 15.1" ;; esac
	echo "READ clock $(now)"
	if here; then ok "$SERVER is here"; else bad "$SERVER is not here"; fi
	for p in "$PORT" "$APIPORT" "$ETCDPORT" "$PEERPORT"; do port_free "$p"; done
	if jls -j "$JAIL" jid >/dev/null 2>&1; then bad "jail $JAIL exists: an earlier run is not cleared away"; else ok "no jail $JAIL"; fi
	if [ -e "$DIR" ] || [ -L "$DIR" ]; then bad "$DIR exists: a run name is never used twice"; else ok 'the run name is new'; fi
	free=$(zfs get -Hp -o value available "$1" 2>/dev/null) || free=
	if match "$free" '[0-9]{1,18}' && [ "$free" -ge 1073741824 ]; then ok "$free bytes free in the pool"; else bad "free in the pool: '$free', want 1 GiB"; fi
	if zfs list -H -o name "$1/hfs-$RUN" >/dev/null 2>&1; then bad "dataset $1/hfs-$RUN exists"; else ok 'the dataset is new'; fi
	if [ "$BAD" = 0 ]; then echo 'RESULT OK facts'; else echo 'RESULT STOP facts: see BAD'; fi
}

# --- setup ----------------------------------------------------------------------------

ours() {
	[ ! -L "$DIR" ] && [ "$(cat "$DIR/run" 2>/dev/null)" = "$RUN" ] || refuse "$DIR is not this run's"
	DS=$(cat "$DIR/dataset") || refuse 'setup did not end'
}
setup() {
	match "$1" '[A-Za-z][A-Za-z0-9_.-]*' || refuse 'the name of the pool'
	# 128 to 384 MiB: over that the volume's budget of 128 MiB could be full first.
	match "$2" '[0-9]{9}' && [ "$2" -ge 134217728 ] && [ "$2" -le 402653184 ] || refuse "quota $2"
	[ ! -e "$DIR" ] && [ ! -L "$DIR" ] || refuse "$DIR exists: a run name is never used twice"
	DS=$1/hfs-$RUN
	! zfs list -H -o name "$DS" >/dev/null 2>&1 || refuse "dataset $DS exists"
	mkdir "$DIR" "$DIR/evidence" "$DIR/log" "$ROOT" "$ROOT/bin" "$ROOT/dev" "$ROOT/vol"
	echo "$RUN" >"$DIR/run"
	# compression=off: what is written is what is taken, as in the measurements of el5.
	zfs create -o quota="$2" -o compression=off -o atime=off -o mountpoint="$ROOT/vol" "$DS"
	chmod 0700 "$ROOT/vol"
	echo "$DS" >"$DIR/dataset"
	ok "dataset $DS, quota $2"
}
install() {
	ours
	match "$1$2" '[0-9a-f]{128}' || refuse 'sha256'
	[ "$(sha256 -q "$ROOT/bin/homelabfs")" = "$1" ] && [ "$(sha256 -q "$ROOT/bin/hfs-lab")" = "$2" ] || refuse 'an uploaded binary differs'
	chmod 0500 "$ROOT/bin/homelabfs" "$ROOT/bin/hfs-lab"
	ok 'the binaries are those of the plan'
}

# --- the processes --------------------------------------------------------------------

# in_jail CMD...: the jail sees $ROOT as /. jexec(8) keeps the PID.
in_jail() { jexec "$JAIL" "$@"; }
lab_env() {
	HOMELABFS_LAB_ROLE=$1 HOMELABFS_LAB_DIR=/lab HOMELABFS_LAB_VOLUME=/vol/volume
	HOMELABFS_LAB_LISTEN=$SERVER HOMELABFS_LAB_CLIENT=$CLIENT
	HOMELABFS_LAB_PORT=$PORT HOMELABFS_LAB_API_PORT=$APIPORT HOMELABFS_LAB_ETCD_PORT=$ETCDPORT HOMELABFS_LAB_PEER_PORT=$PEERPORT
	export HOMELABFS_LAB_ROLE HOMELABFS_LAB_DIR HOMELABFS_LAB_VOLUME HOMELABFS_LAB_LISTEN HOMELABFS_LAB_CLIENT \
		HOMELABFS_LAB_PORT HOMELABFS_LAB_API_PORT HOMELABFS_LAB_ETCD_PORT HOMELABFS_LAB_PEER_PORT
}
role() {
	lab_env "$1"
	in_jail /bin/hfs-lab '-test.run=^TestGuestVMLab$' -test.v -test.timeout=100s
}
# is_ours PID PARENT WORD...: right now PID is a process of root in the run's jail, its
# parent is PARENT (- for any), and its command line has the words, one after the other.
# No signal goes out without this look.
is_ours() {
	match "$1" '[1-9][0-9]{0,9}' && [ "$1" != 1 ] || return 1
	jid=$(jls -j "$JAIL" jid 2>/dev/null) || return 1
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
supervisor() {
	pid=$(cat "$DIR/supervise.pid" 2>/dev/null) || return 1
	is_ours "$pid" - homelabfs nfs-supervise --config /lab/config.json || return 1
	echo "$pid"
}
# daemon_pid: of the supervisor's last word on it, and proved to be its child.
daemon_pid() {
	pid=$(sed -n 's/^{"supervisor":"serving",.*"pid":\([0-9]*\).*/\1/p' "$STATES" | tail -n 1)
	is_ours "$pid" "$1" homelabfs nfs-serve --config /lab/config.json || return 1
	echo "$pid"
}
nfs_status() { in_jail /bin/homelabfs nfs-status --config /lab/config.json 2>/dev/null; }

# --- readings ------------------------------------------------------------------------

# workspaces WHEN (BEFORE, KILLED, LEFT or AFTER): one line for each: its name, its marker or markers, whether the empty
# "progress" is there, its files and their bytes.
workspaces() {
	for w in "$ROOT"/vol/volume/workspaces/*/; do
		[ -d "$w" ] || continue
		marks=
		for m in STARTING WORKSPACE STOPPED REMOVING; do [ ! -e "$w$m" ] || marks="$marks${marks:+,}$m"; done
		progress=no
		[ ! -d "${w}progress" ] || progress=yes
		size=$(find "$w" -type f -ls | awk '{n++; b += $7} END {print n + 0, b + 0}')
		name=${w%/}
		echo "$1 ${name##*/} marker ${marks:--} progress $progress files ${size% *} bytes ${size#* }"
	done
	echo "READ last_$1 $(sed -n 's/.*"workspace_id":"\([^"]*\)".*/\1/p' "$ROOT/vol/volume/workspaces/LAST" 2>/dev/null)"
}
space() {
	echo "READ free_$1 $(get available)"
	echo "READ used_$1 $(get used)"
	echo "READ held_by_snapshots_$1 $(get usedbysnapshots)"
}
# --- the load, so that a slow start can be told from a slow VM -------------------------

# looks: the daemon's age and CPU time by ps(1), or nothing. It only reads; a signal needs is_ours.
looks() {
	who=$(sed -n 's/^{"supervisor":"[a-z]*",.*"pid":\([0-9]*\).*/\1/p' "$STATES" | tail -n 1)
	[ -n "$who" ] || return 0
	ps -ww -o etimes= -o time= -o args= -p "$who" 2>/dev/null | awk -v p="$who" '/ nfs-serve --config / {print "pid", p, "age", $1, "time", $2}'
}
# tick: one CPU line in each second. Every loop that waits calls it, so nothing runs beside the step.
tick() {
	t=$(now)
	[ "$t" != "$TICKED" ] || return 0
	TICKED=$t
	seen=$(looks)
	echo "CPU $t ${seen:-pid - age - time -} ticks $(sysctl -n kern.cp_time) free $(get available)"
}
# disk and disk_ends: zpool iostat, which is a child of this step and ends with it.
disk() {
	zpool iostat -y -H -p -l -T u "${DS%%/*}" 1 >"$DIR/evidence/$STEP.disk" 2>&1 &
	IOSTAT=$!
	trap 'command kill "$IOSTAT" 2>/dev/null || :' EXIT
}
disk_ends() {
	command kill "$IOSTAT" 2>/dev/null || :
	wait "$IOSTAT" 2>/dev/null || :
	trap - EXIT
	sed 's/^/DISK /' "$DIR/evidence/$STEP.disk"
}
# speed: what this VM's CPU does with a known work, to compare it with another machine's.
speed() {
	echo "READ ncpu $(sysctl -n hw.ncpu)"
	(dd if=/dev/zero bs=1048576 count=256 2>/dev/null | sha256 >/dev/null; times) | tail -n 1 | sed 's/^/READ cpu_of_sha256_256mib /'
}

# settle NAME: ZFS gives space back some seconds after a removal.
settle() {
	from=$(now) since=$(now) last=$(get available)
	while [ $(($(now) - since)) -lt "$QUIET_S" ] && [ $(($(now) - from)) -lt "$SETTLE_S" ]; do
		sleep 1
		tick
		free=$(get available)
		[ "$free" = "$last" ] || since=$(now) last=$free
	done
	echo "READ settle_seconds_$1 $(($(now) - from))"
}
# since: what the supervisor said, and its log with the daemon's, from where mark was.
mark() {
	STATES_AT=$(wc -l <"$STATES" | tr -d ' ')
	LOG_AT=$(wc -l <"$LOGS" | tr -d ' ')
	SAID_AT=$STATES_AT
}
said() { tail -n "+$((SAID_AT + 1))" "$STATES"; }
since() {
	tail -n "+$((STATES_AT + 1))" "$STATES" | sed 's/^/STATE /'
	tail -n "+$((LOG_AT + 1))" "$LOGS" | sed 's/^/LOG /'
}

# until_said SECONDS PATTERN: until the supervisor says it after SAID_AT.
until_said() {
	end=$(($(now) + $1))
	until said | grep -Eq "$2"; do
		tick
		[ "$(now)" -lt "$end" ] || return 1
		sleep 0.1
	done
}
# watch_answer: a start that was asked for, until the supervisor serves or refuses.
watch_answer() {
	launched='"supervisor":"starting",.*"pid":'
	until_said "$WAIT_S" "$launched|\"supervisor\":\"(refusing|unanswered|waiting)\"" || { since; stop 'no daemon was launched'; }
	at=$(now)
	said | grep -Eq "$launched" || { since; stop 'the supervisor starts no daemon'; }
	until_said "$WAIT_S" '"supervisor":"(serving|refusing|unanswered|hung)"' || { since; stop "the daemon does not serve after $WAIT_S s"; }
	served=$(now) seen=$(looks)
}
# times_of ASKED [SUFFIX]: what watch_answer saw of the start that was asked for at ASKED. The age is
# ps's: a VM that stalls sees the launch late, but not that.
times_of() {
	echo "READ asked${2-} $1"
	echo "READ launched${2-} $at"
	echo "READ served${2-} $served"
	echo "READ daemon_served${2-} $seen"
}
# came_up ASKED: the start that was watched must serve. A daemon that does not come up ends with
# refuse-all, or with no word at all.
came_up() {
	times_of "$1"
	space served
	said | grep -q '"supervisor":"serving"' || { since; stop 'the start failed: the export answers IO'; }
	SUP=$(supervisor) || { since; stop 'the supervisor is not there'; }
	pid=$(daemon_pid "$SUP") || { since; stop 'the daemon is not there'; }
	echo "READ supervisor $SUP"
	echo "READ pid $pid"
}
# looked: until the daemon has looked at the old workspaces, and knows its own program.
looked() {
	end=$(($(now) + LOOK_S))
	until status=$(nfs_status) && printf '%s\n' "$status" | grep '"old_workspaces_kept":' | grep -q '"binary_sha256":'; do
		[ "$(now)" -lt "$end" ] || { since; stop "after $LOOK_S s nfs-status does not say what stays"; }
		tick
		sleep 0.2
	done
	echo "READ looked $(now)"
}
after_start() {
	watch_answer
	came_up "$1"
	came_after
}
came_after() {
	looked
	settle settled
	space settled
	echo "STATUS $(nfs_status)"
	workspaces AFTER
	since
}

# --- the steps ------------------------------------------------------------------------

boot() { echo "READ boot $(sysctl -n kern.boottime | sed -n 's/^{ sec = \([0-9]*\),.*/\1/p')"; }
begin() {
	speed
	mount -t devfs -o ruleset=4 devfs "$ROOT/dev"
	# The VM's own stack: no address is added or taken. Every other setting is jail(8)'s default.
	jail -c name="$JAIL" path="$ROOT" host.hostname="$JAIL" ip4.addr="$SERVER,127.0.0.1" persist
	role prepare-pair
	grep -q '"remove_old_workspaces": true' "$ROOT/lab/config.json" || stop 'the key is not in the configuration'
	lab_env etcd
	daemon -f -p "$DIR/etcd.pid" -o "$DIR/log/etcd.log" jexec "$JAIL" /bin/hfs-lab '-test.run=^TestGuestVMLab$' -test.v -test.timeout=0
	end=$(($(now) + 60))
	until grep -q '^LAB ' "$DIR/log/etcd.log" 2>/dev/null; do
		[ "$(now)" -lt "$end" ] || stop 'the claim store is not ready'
		sleep 0.2
	done
	: >"$STATES"
	: >"$LOGS"
	mark
	asked=$(now)
	# As deploy/nfs-supervise/homelabfs_supervise starts it: a session of its own, and no
	# reader behind its output. exec and jexec keep the PID that daemon(8) wrote down.
	# shellcheck disable=SC2016 # expanded by the inner shell
	daemon -f -p "$DIR/supervise.pid" /bin/sh -c 'exec jexec "$1" /bin/homelabfs nfs-supervise --config /lab/config.json --disposable-validation >>"$2" 2>>"$3"' \
		sh "$JAIL" "$STATES" "$LOGS"
	after_start "$asked"
	role claim
}
full() {
	settle settled
	space settled
	echo "READ quota $(get quota)"
	echo "STATUS $(nfs_status)"
	workspaces AFTER
}
# hup [SUFFIX]: the signal that asks for a daemon; the supervisor's own, and proved.
hup() {
	supervisor >/dev/null || stop 'the supervisor is not there'
	asked=$(now)
	kill -HUP "$SUP"
	echo "READ signal_supervisor${1-} HUP"
}
find_both() {
	SUP=$(supervisor) || stop 'the supervisor is not there'
	OLD=$(daemon_pid "$SUP") || stop 'the daemon is not there'
	echo "READ old_pid $OLD"
	space before
	workspaces BEFORE
	mark
}
restart() {
	find_both
	hup
	after_start "$asked"
}
# dies: the daemon gets SIGKILL, and the supervisor answers for it.
dies() {
	find_both
	killed
}
killed() {
	daemon_pid "$SUP" >/dev/null || stop 'the daemon is not there'
	echo "READ killed $(now)"
	kill -KILL "$OLD"
	echo "READ signal_daemon KILL"
	until_said 60 '"supervisor":"refusing"' || { since; stop 'the supervisor does not refuse after the kill'; }
	workspaces KILLED
	said_so_far
}
said_so_far() { SAID_AT=$(wc -l <"$STATES" | tr -d ' '); }
kill_daemon() {
	dies
	hup
	after_start "$asked"
}
# second_kill: with room for no workspace and nothing free to go, the start waits 7 s before it takes the older
# evidence, and has 3 s for its space. If that comes too late the start is refused, and the next one gets it.
second_kill() {
	dies
	hup
	watch_answer
	if said | grep -q '"supervisor":"refusing"'; then
		times_of "$asked" _refused
		settle refused
		space refused
		workspaces LEFT
		said_so_far
		hup _refused
		watch_answer
	fi
	came_up "$asked"
	came_after
}
snapshots() { zfs list -H -o name -t snapshot -r "$DS" | tr '\n' ' ' | sed 's/ $//'; }
snapshot() {
	zfs snapshot "$DS@$SNAP"
	restart
	echo "READ snapshots $(snapshots)"
}
# held: whatever the start comes to, it is written down; the judge says what it should have been.
held() {
	find_both
	hup
	watch_answer
	times_of "$asked"
	echo "READ outcome $(said | sed -n 's/^{"supervisor":"\([a-z]*\)".*/\1/p' | tail -n 1)"
	settle settled
	space settled
	workspaces AFTER
	echo "READ snapshots $(snapshots)"
	since
}
# nobody: for a start after refuse-all.
nobody() {
	SUP=$(supervisor) || stop 'the supervisor is not there'
	old=$(daemon_pid "$SUP") || old=none
	echo "READ old_pid $old"
	workspaces BEFORE
	mark
}
# freed: only the run's own snapshot goes, and only if there is no other.
freed() {
	nobody
	[ "$(snapshots)" = "$DS@$SNAP" ] || stop "the dataset does not have just the run's snapshot"
	zfs destroy "$DS@$SNAP"
	settle destroyed
	space destroyed
	hup
	after_start "$asked"
	echo "READ snapshots $(snapshots)"
}
room() {
	quota=$(get quota)
	zfs set quota="$((quota + MORE))" "$DS"
	full
}
# writes: Rocky's writes are seen by the space that they take, which ZFS counts every 5 s.
writes() {
	find_both
	from=$(get used)
	end=$(($(now) + 60))
	while [ $(($(get used) - from)) -lt 65536 ]; do
		[ "$(now)" -lt "$end" ] || stop 'Rocky writes nothing'
		tick
		sleep 1
	done
	first=$(now) # not "seen", which tick has
	echo "READ writes_seen $first"
	while [ $(($(now) - first)) -lt "$WRITES_S" ]; do
		tick
		sleep 1
	done
	from=$(get used)
	end=$(($(now) + 20))
	while [ "$(get used)" = "$from" ]; do
		[ "$(now)" -lt "$end" ] || stop 'the writes ended before the kill'
		tick
		sleep 0.2
	done
	killed
	since
}
written() {
	nobody
	hup
	after_start "$asked"
}
# finish: only a supervisor without a stage accepts it. Nothing is killed.
finish() {
	find_both
	kill -TERM "$SUP"
	echo "READ signal_supervisor TERM"
	end=$(($(now) + 120))
	while supervisor >/dev/null; do
		if tail -n "+$((LOG_AT + 1))" "$LOGS" | grep -q '"msg":"stop refused'; then since; stop 'the supervisor refuses the stop'; fi
		[ "$(now)" -lt "$end" ] || { since; stop 'the supervisor does not end'; }
		sleep 0.2
	done
	workspaces AFTER
	since
	etcd=$(cat "$DIR/etcd.pid")
	is_ours "$etcd" - hfs-lab || stop 'the claim store is not there'
	kill -TERM "$etcd"
	end=$(($(now) + 60))
	while is_ours "$etcd" - hfs-lab; do
		[ "$(now)" -lt "$end" ] || stop 'the claim store does not end'
		sleep 0.2
	done
	jail -r "$JAIL"
	umount "$ROOT/dev"
}

step_body() {
	echo "READ run $RUN"
	echo "READ dataset $DS"
	echo "READ step_began $(now)"
	boot
	disk
	case $STEP in
	begin) begin ;;
	full) full ;;
	snapshot) snapshot ;;
	held) held ;;
	freed) freed ;;
	clean-[1-5]) restart ;;
	kill | first-kill) kill_daemon ;;
	second-kill) second_kill ;;
	room) room ;;
	writes) writes ;;
	written) written ;;
	end) finish ;;
	esac
	disk_ends
	echo "READ step_ended $(now)"
	echo "RESULT OK $STEP"
}
# step: in a shell of its own with set -e, so that any command that fails ends it.
step() {
	ours
	file=$DIR/evidence/$STEP.txt
	[ ! -e "$file" ] || refuse "$STEP ran already: no step is repeated"
	rc=0
	set +e
	(set -e; step_body) >"$file" 2>&1
	rc=$?
	set -e
	[ "$rc" = 0 ] || tail -n 1 "$file" | grep -q '^RESULT STOP ' || echo "RESULT STOP $STEP: a command failed with $rc; the line before is its message" >>"$file"
	cat "$file"
	[ "$rc" = 0 ] || exit 1
}

main() {
	action=${1-} RUN=${2-}
	match "$RUN" 'old-pair-[0-9]{8}-r[0-9]{1,2}' || refuse "action and run: $action $RUN"
	shift 2
	DIR=$P/var/tmp/hfs-$RUN
	ROOT=$DIR/root STATES=$DIR/log/state.log LOGS=$DIR/log/supervise.log
	case $action in
	facts | log) want=1 ;;
	setup | install) want=2 ;;
	guest-files | config | load | begin | full | clean-[1-5] | kill | snapshot | held | freed | first-kill | second-kill | room | writes | written | end) want=0 ;;
	*) refuse "action: $action" ;;
	esac
	[ $# = "$want" ] || refuse "argument count: $action $#"
	guards
	[ "$action" = facts ] || here || refuse "$SERVER is not here: this is not the pair's FreeBSD VM"
	case $action in
	facts) facts "$1" ;;
	setup) setup "$1" "$2" ;;
	install) install "$1" "$2" ;;
	guest-files) ours; tar -c -f - -C "$ROOT/lab" guest ;;
	load) echo "READ load $(sysctl -n vm.loadavg | awk '{print $2}')" ;;
	config) ours; cat "$ROOT/lab/config.json" ;;
	log) match "$1" 'state|supervise|etcd' || refuse "log $1"; ours; cat "$DIR/log/$1.log" ;;
	*) STEP=$action; step ;;
	esac
	exit "$BAD"
}
main "$@"
