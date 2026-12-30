#!/usr/bin/env bash
# NFS6 (task 955): measure the Linux mount profile off the lab, against the
# real single-node daemon (homelabfs nfs-serve), with one and two clients.
#
#   tools/lab/nfs6-profile.sh             the measurement
#   tools/lab/nfs6-profile.sh --dry-run   settings and mount options only
#
# Profiles (the NFS7 window's W8 uses the same): p1 kernel defaults, p2
# actimeo=1,lookupcache=positive, p3 noac. "Two clients" are two mounts of
# one export on this machine, the second with nosharecache: two separate
# inode, page and name caches in one kernel, not two hosts (the daemon
# admits one client address). The script checks that they are separate.
#
# Steps per profile, each on a fresh volume and daemon:
#   fsync       64 x 4 KiB with fsync; kill -9 of the daemon while mounted,
#               restart, O_DIRECT read through the second client
#   mmap        4 MiB MAP_SHARED, MS_SYNC, 8 rounds, checked by the second
#   locks       flock and POSIX conflicts in one mount, then between the two
#   sqlite      WAL, synchronous=FULL; clean daemon restart; integrity_check
#   rename      delay until the second client sees each rename
#   views       staleness per kind of look (nfs6-client.py)
#   late-dirty  unflushed old data against the other client's newer write
#
# Mounts are SOFT (soft,timeo=30,retrans=2): a hard mount is never used on a
# workstation (nfs-guard.sh). hard changes what happens while the server is
# away, not the caching; the hard mount itself is the NFS7 window's W6-W8.
#
# Safety: nfs-guard.sh's private mount namespace, run directory under
# HFS_NFS_RUN_BASE (/var/tmp or /run only) and no-progress watchdog; an
# overall deadline stops the daemon, which ends every blocked soft call.
# Never a forced or lazy unmount. After a clean stop a umount must work at
# the first try; only after the kill -9 may it be retried for 15 s (G8).
#
# Output: PASS/FAIL lines, a Markdown table, RESULT. The run directory keeps
# evidence/ (client output, mount options, mountstats, table.md); volumes
# are removed after a pass, everything is kept after a failure. Exit 0 all
# passed, 1 otherwise, 2 usage. About 5 minutes, most of it waiting for
# p1's attribute cache.
#
# Run as root, or as a normal user with passwordless sudo (used for unshare,
# ip, nsenter, mount and umount only). Needs iproute2, util-linux, nfs-utils
# (mount.nfs), python3 with sqlite3.
# Environment:
#   HFS_NFS6_BIN       prebuilt homelabfs (default: go build from this repo)
#   HFS_NFS6_PORT      TCP port (default: a free-range port in 20000-29999)
#   HFS_NFS6_NET       first three octets of the private /30 (192.168.251)
#   HFS_NFS6_PROFILES  subset of "p1 p2 p3" (default: all)
#   HFS_NFS6_DEADLINE  seconds for the whole run (default 1800)
#   HFS_NFS6_TIMEO     soft timeout, tenths of a second (default 30); raise it
#                      on a slow disk if a step ends in EIO
#   HFS_NFS_WATCHDOG   seconds without progress (default 180)
set -uo pipefail

REPO=$(cd "$(dirname "$0")/../.." && pwd)
# shellcheck source=nfs-guard.sh
. "$REPO/tools/lab/nfs-guard.sh" # private mount namespace, /var/tmp, watchdog (task 665)
SUDO=sudo
[ "$(id -u)" = 0 ] && SUDO=
NET=${HFS_NFS6_NET:-192.168.251}
SERVER=$NET.1 CLIENT=$NET.2
PORT=${HFS_NFS6_PORT:-$((20000 + RANDOM % 10000))}
PROFILES=${HFS_NFS6_PROFILES:-p1 p2 p3}
DEADLINE=${HFS_NFS6_DEADLINE:-1800}
TIMEO=${HFS_NFS6_TIMEO:-30}
RUN='' E='' VOL='' SERVER_PID='' DEADLINE_PID='' NS='' HOSTIF='' FAILED=0 STAGE=setup

say() {
	printf '%s\n' "$*"
	nfs_guard_progress
}
pass() { say "PASS $1"; }
fail() { say "FAIL $1${2:+: $2}"; FAILED=1; }
die() { fail "$1" "${2:-}"; exit 1; }
in_ns() { $SUDO nsenter --net="/run/netns/$NS" "$@"; }

# mount_opts PROFILE a|b
mount_opts() {
	local opts="vers=3,proto=tcp,port=$PORT,mountport=$PORT,mountproto=tcp,nolock,soft,timeo=$TIMEO,retrans=2"
	case $1 in p2) opts+=,actimeo=1,lookupcache=positive ;; p3) opts+=,noac ;; esac
	[ "$2" = a ] || opts+=,nosharecache
	printf '%s\n' "$opts"
}
# bound PROFILE: the longest attribute cache time, in seconds.
bound() { case $1 in p1) echo 60 ;; p2) echo 1 ;; *) echo 0 ;; esac; }

settings() {
	local p
	case "$NET" in 10.* | 192.168.* | 172.1[6-9].* | 172.2[0-9].* | 172.3[01].*) ;; *) die settings "HFS_NFS6_NET must be a private IPv4 prefix" ;; esac
	[[ $PORT =~ ^[0-9]{4,5}$ ]] && [ "$PORT" -ge 1024 ] && [ "$PORT" -le 65535 ] && [ "$PORT" != 2049 ] || die settings "port $PORT is not 1024-65535 or is 2049"
	[[ $DEADLINE =~ ^[1-9][0-9]*$ ]] || die settings "HFS_NFS6_DEADLINE must be a positive whole number"
	[[ $TIMEO =~ ^[1-9][0-9]*$ ]] || die settings "HFS_NFS6_TIMEO must be a positive whole number"
	[ -n "$PROFILES" ] || die settings "HFS_NFS6_PROFILES is empty"
	for p in $PROFILES; do [[ $p =~ ^p[123]$ ]] || die settings "HFS_NFS6_PROFILES: unknown profile $p"; done
}

# mount_dev DIR: the device number of our NFS mount at DIR, from mountinfo
# only (nothing here touches a mount point that may hang); fails if none.
mount_dev() {
	awk -v p="$1" -v src="$SERVER:/" '{
		for (i = 1; i <= NF; i++) if ($i == "-") break
		if ($5 == p && $(i + 1) == "nfs" && $(i + 2) == src) { print $3; found = 1 }
	} END { exit !found }' /proc/self/mountinfo
}

do_mount() { # do_mount PROFILE a|b
	local m=$RUN/mnt-$2 opts
	opts=$(mount_opts "$1" "$2")
	in_ns timeout 30 mount -t nfs -o "$opts" "$SERVER:/" "$m" 2>"$RUN/mount.err" || { fail "$STEP-mount-$2" "$(tr '\n' ' ' <"$RUN/mount.err")"; return 1; }
	mount_dev "$m" >/dev/null || { fail "$STEP-mount-$2" "$m is not an NFS mount from $SERVER"; return 1; }
	grep -F " $m nfs " /proc/self/mounts >>"$E/$P/mounts.txt"
}

# do_umount a|b [SECONDS]: a normal umount, retried only within SECONDS.
do_umount() {
	local m=$RUN/mnt-$1 allow=${2:-0} t0=$SECONDS
	while mount_dev "$m" >/dev/null; do
		$SUDO timeout 20 umount "$m" 2>>"$RUN/umount.err" && continue
		[ $((SECONDS - t0)) -lt "$allow" ] || { fail "${STEP:-end}-umount-$1" "$(tail -n 1 "$RUN/umount.err")"; return 1; }
		sleep 0.5
	done
	[ "$allow" = 0 ] || say "umount-$1 after the kill took $((SECONDS - t0)) s (G8 allows 15)"
}

new_volume() { # new_volume NAME
	local node
	VOL=$RUN/vols/$1
	mkdir -m 0700 "$VOL" || return 1
	node=$("$BIN" node-init --control "$VOL/control" | python3 -c 'import json,sys; print(json.load(sys.stdin)["node_id"])') || return 1
	(umask 077 && cat >"$VOL/config.json" <<EOF
{"format_version":1,"node_id":"$node","volume_id":"$(python3 -c 'import uuid; print(uuid.uuid4())')","control_dir":"$VOL/control","volume_dir":"$VOL/volume","mountpoint":"$VOL/fuse-unused",
 "nfs_listen":"$SERVER:$PORT","nfs_client":"$CLIENT","nfs_logical_bytes":67108864}
EOF
	) || return 1
	"$BIN" volume-init --config "$VOL/config.json" --disposable-validation >"$VOL/init.log" 2>&1
}

start_server() {
	local i
	[ ! -e "$RUN/deadline" ] || return 1
	: >"$VOL/server.out" || return 1 # here, not only in the new process: the look below may come first and see the last start's line
	"$BIN" nfs-serve --config "$VOL/config.json" --disposable-validation >"$VOL/server.out" 2>>"$VOL/server.err" &
	SERVER_PID=$!
	nfs_guard_server "$SERVER_PID"
	for ((i = 0; i < 150; i++)); do
		grep -q '"listen"' "$VOL/server.out" && return 0
		kill -0 "$SERVER_PID" 2>/dev/null || break
		sleep 0.1
	done
	say "the daemon is not ready: $(tail -n 1 "$VOL/server.err")"
	return 1
}

# clear_socket: after a kill -9 the daemon refuses to start while its old
# admin socket exists (docs/spec/Administration.md: a person confirms that
# the daemon is gone, then removes it). Here it is this run's own daemon,
# reaped by stop_server, on this run's own volume.
clear_socket() {
	local s
	s=$(echo "$VOL"/control/admin-*.sock)
	[ -z "$SERVER_PID" ] && [ -S "$s" ] && rm -- "$s"
}

# stop_server TERM|KILL: our own child only. TERM must end with status 0.
stop_server() {
	local code pid=$SERVER_PID
	[ -n "$pid" ] || return 0
	kill "-$1" "$pid" 2>/dev/null
	if ! _nfs_guard_gone "$pid" 15; then
		say "daemon PID $pid did not stop within 15 s of SIG$1"
		kill -KILL "$pid" 2>/dev/null
	fi
	wait "$pid" 2>/dev/null
	code=$?
	SERVER_PID=
	nfs_guard_server ""
	if [ "$1" = KILL ]; then [ "$code" = 137 ]; else [ "$code" = 0 ]; fi
}

# client NAME WORKLOAD ARGS...: one workload; its output is the evidence.
client() {
	local out=$E/$P/$1.out
	shift
	timeout -k 10 600 python3 -B "$REPO/tools/lab/nfs6-client.py" "$1" --source "$SERVER" --dir "$RUN/mnt-a" "${@:2}" >"$out" 2>&1 && return 0
	say "$(basename "$out"): $(tail -n 1 "$out")"
	return 1
}

two_caches() {
	local a b
	a=$(mount_dev "$RUN/mnt-a") && b=$(mount_dev "$RUN/mnt-b") && [ "$a" != "$b" ] && return 0
	say "the two mounts share one cache (devices $a, $b): not two clients"
	return 1
}

# The bodies: the first client is mounted; both are unmounted afterwards.
OTHER() { printf '%s\n' "$RUN/mnt-b"; }
body_fsync() {
	local sum
	client fsync put --file fsync.bin --count 64 || return 1
	sum=$(sed -n 's/^RESULT .*"sha256": "\([0-9a-f]*\)".*/\1/p' "$E/$P/fsync.out")
	stop_server KILL || return 1
	KILLED=15
	clear_socket && start_server && do_mount "$P" b && two_caches || return 1
	client fsync-verify verify --dir "$(OTHER)" --file fsync.bin --direct --sha256 "$sum"
}
body_mmap() { do_mount "$P" b && two_caches && client mmap mmap --other "$(OTHER)"; }
body_locks() { client locks locks && do_mount "$P" b && two_caches && client locks-two locks-two --other "$(OTHER)"; }
body_sqlite() { client sqlite sqlite && stop_server TERM && start_server && client sqlite-check sqlite --check; }
body_rename() { do_mount "$P" b && two_caches && client rename rename --other "$(OTHER)"; }
body_views() {
	local count=10 warm=3
	# p1 needs 90 s to stretch its timeouts to 60 s (30 + 60 for a
	# directory, 3 + 6 + 12 + 24 + 48 for a file); the change then comes
	# right after a refresh: the worst case.
	[ "$P" != p1 ] || count=2 warm=95
	do_mount "$P" b && two_caches && client views views --other "$(OTHER)" --count "$count" --warm "$warm" --bound "$(bound "$P")"
}
body_late-dirty() { do_mount "$P" b && two_caches && client late-dirty late-dirty --other "$(OTHER)"; }

# step NAME: fresh volume and daemon, first client, the body, evidence,
# normal unmounts, clean stop. A mount that stays ends the run.
step() {
	local ok=1 m t0=$SECONDS
	STEP=$P-$1 KILLED=0
	if [ -e "$RUN/deadline" ]; then fail "$STEP" "not run: deadline"; return 1; fi
	if new_volume "$STEP" && start_server && do_mount "$P" a; then "body_$1" || ok=0; else ok=0; fi
	awk -v d="$RUN/mnt-" '$1 == "device" { keep = index($5, d) == 1 } keep' /proc/self/mountstats >"$E/$P/$1.mountstats"
	for m in b a; do do_umount "$m" "$KILLED" || die "$STEP" "mount kept for inspection"; done
	stop_server TERM || { ok=0; say "$STEP: the daemon did not stop cleanly (see $VOL/server.err)"; }
	if [ "$ok" = 1 ]; then pass "$STEP ($((SECONDS - t0)) s)"; else fail "$STEP" "see $E/$P and $VOL"; fi
}

# _deadline OWNER: at the deadline, stop the daemon the guard records, if it
# is this run's; every blocked soft call then ends with an error.
_deadline() {
	local owner=$1 end=$((SECONDS + DEADLINE)) pid
	trap - EXIT INT
	trap 'exit 0' TERM
	while [ "$SECONDS" -lt "$end" ]; do
		_nfs_guard_running "$owner" || exit 0
		sleep 1
	done
	: >"$RUN/deadline"
	pid=$(cat "$RUN/server.pid" 2>/dev/null)
	if [ -n "$pid" ] && _nfs_guard_alive "$pid" "--config $RUN/"; then kill -TERM "$pid"; fi
}

cleanup() {
	local code=1 m left=0
	trap - EXIT INT TERM
	[ -z "$DEADLINE_PID" ] || { kill "$DEADLINE_PID" 2>/dev/null; wait "$DEADLINE_PID" 2>/dev/null; }
	if [ -n "$RUN" ]; then
		for m in b a; do do_umount "$m" 15 >/dev/null || left=1; done
		stop_server TERM || fail server-stop
		[ ! -e "$RUN/deadline" ] || fail deadline "$DEADLINE s expired"
	fi
	[ -z "$HOSTIF" ] || $SUDO ip link del "$HOSTIF" 2>/dev/null
	[ -z "$NS" ] || $SUDO ip netns del "$NS" 2>/dev/null
	if [ "$STAGE" = setup ]; then
		say "RESULT INCOMPLETE: setup failed before the NFS steps ran"
	else
		python3 -B "$REPO/tools/lab/nfs6-client.py" report "$E" | tee "$E/table.md"
		if [ "$STAGE" = finished ] && [ "$FAILED" = 0 ] && [ "$left" = 0 ]; then
			say "RESULT ALL STEPS PASS"
			code=0
			rm -rf --one-file-system -- "$RUN/vols"
			[ -n "${HFS_NFS6_BIN:-}" ] || rm -f -- "$RUN/homelabfs"
		else
			say "RESULT FAIL (see FAIL lines above)"
		fi
	fi
	[ -z "$RUN" ] || say "run directory: $RUN"
	nfs_guard_watchdog_stop
	exit "$code"
}

case "${1-}" in
'') ;;
--dry-run)
	settings
	for P in $PROFILES; do for m in a b; do say "DRY-RUN $P client $m: $(mount_opts "$P" "$m")"; done; done
	say "DRY-RUN server $SERVER:$PORT, client $CLIENT, deadline $DEADLINE s (nothing started, nothing mounted)"
	exit 0
	;;
*)
	sed -n '5,6p' "$0" >&2
	exit 2
	;;
esac

# --- preflight --------------------------------------------------------------
trap cleanup EXIT
trap 'fail interrupted; exit 1' INT TERM
settings
[ "$(uname -s)" = Linux ] || die preflight "Linux only"
command -v mount.nfs >/dev/null || [ -x /sbin/mount.nfs ] || [ -x /usr/sbin/mount.nfs ] || die preflight "mount.nfs missing (install nfs-common or nfs-utils)"
for t in timeout awk python3; do command -v "$t" >/dev/null || die preflight "$t missing"; done
python3 -c 'import sqlite3' 2>/dev/null || die preflight "python3 has no sqlite3 module"
[ -z "$SUDO" ] || $SUDO -n true || die preflight "passwordless sudo (sudo -n) is needed for unshare, ip, nsenter, mount and umount"
nfs_guard_enter "$0" "$@" # from here on in a private mount namespace
RUN=$(nfs_guard_mktemp hfs-nfs6 2>&1) || { r=$RUN; RUN=; die preflight "run directory: $r"; }
chmod 0700 "$RUN"
E=$RUN/evidence
mkdir -m 0700 "$E" "$RUN/vols" "$RUN/mnt-a" "$RUN/mnt-b" || die preflight "mkdir in $RUN"
for t in ip nsenter; do command -v "$t" >/dev/null || die preflight "$t missing"; done
ip -o addr show | grep -qE "inet ${NET//./\\.}\.[0-9]+/" && die preflight "$NET.0/24 is already in use on this host; set HFS_NFS6_NET"
pass "preflight (kernel $(uname -r), port $PORT, $SERVER <- $CLIENT)"

# --- private host-only link, build ---------------------------------------------
$SUDO ip netns add "hfs6-$$" || die network "ip netns add"
NS=hfs6-$$
$SUDO ip link add "hfs6h$$" type veth peer name "hfs6c$$" || die network "ip link add veth"
HOSTIF=hfs6h$$
$SUDO ip link set "hfs6c$$" netns "$NS" || die network "move the client end"
{ $SUDO ip addr add "$SERVER/30" dev "$HOSTIF" && $SUDO ip link set "$HOSTIF" up; } || die network "host address"
{ $SUDO ip -n "$NS" addr add "$CLIENT/30" dev "hfs6c$$" && $SUDO ip -n "$NS" link set "hfs6c$$" up && $SUDO ip -n "$NS" link set lo up; } || die network "client address"
BIN=${HFS_NFS6_BIN:-}
if [ -z "$BIN" ]; then
	BIN=$RUN/homelabfs
	(cd "$REPO" && go build -o "$BIN" ./cmd/homelabfs) >"$RUN/build.log" 2>&1 || die build "see $RUN/build.log (under sudo, go may be missing from PATH: build first and set HFS_NFS6_BIN)"
fi
[ -x "$BIN" ] || die build "$BIN is not executable"
nfs_guard_watchdog_start "$RUN" "--config $RUN/" 180 2>"$RUN/watchdog.err" || die preflight "$(cat "$RUN/watchdog.err")"
_deadline "$$" &
DEADLINE_PID=$!
{ uname -srm; mount.nfs -V 2>&1; git -C "$REPO" rev-parse HEAD 2>/dev/null; sha256sum "$BIN"; echo "profiles: $PROFILES"; } >"$E/host.txt"
pass "setup (run directory $RUN)"

# --- the measurement -------------------------------------------------------------
STAGE=run
for P in $PROFILES; do
	mkdir -m 0700 "$E/$P"
	for s in fsync mmap locks sqlite rename views late-dirty; do step "$s"; done
done
STAGE=finished
