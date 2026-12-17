#!/usr/bin/env bash
# NFS5 (task 855): the daemon's nfs-serve command with a real Linux kernel
# NFSv3 client, off the lab, on one Linux machine.
#
# The daemon refuses loopback and the wildcard address outside tests, so the
# script builds a private host-only link: a veth pair with 192.168.251.1/30
# on the host side and 192.168.251.2/30 in a new network namespace. The
# daemon listens on .1 and admits only .2. The kernel client mounts from
# that namespace (nsenter --net only: the mount lands in the caller's mount
# namespace, the client's transport uses the namespace's address).
#
# Steps: a mount from the host namespace (source .1, not the allowed
# client) and a mount from the namespace with noresvport (unreserved source
# port) are both refused and counted; a normal mount writes 256 KiB with
# fsync, reads it back with O_DIRECT, and sees the explicit 64 MiB budget in
# statfs; nfs-status reports serving, the client and the counters; a normal
# umount then works at the first try. A second mount stays mounted while the
# daemon gets SIGTERM: the daemon must exit 0 (clean close, domain closed),
# the port must be closed, and a normal umount must work at the first try
# (G8's rule after a clean stop). It never forces or lazily unmounts and
# never touches any mount, address or namespace it did not create.
#
# Task 665 (tools/lab/nfs-guard.sh): after the first preflight checks the
# script re-runs itself in a private mount namespace (sudo -n unshare, back
# to the caller's uid), so the test mounts and the network namespace's
# /run/netns entry exist only there; the run directory and the mount point
# are under HFS_NFS_RUN_BASE (default /var/tmp; only /var/tmp or /run),
# never under /home or TMPDIR. A watchdog stops this run's daemon (SIGTERM,
# then SIGQUIT for a goroutine dump) after HFS_NFS_WATCHDOG seconds without
# progress (default 120), so a hung mount fails instead of blocking the
# host. docs/Test-automation.md, Local NFS runs.
#
# Exit status: 0 every step passed (RESULT ALL STEPS PASS), 1 a step failed
# (RESULT FAIL) or setup failed (RESULT INCOMPLETE). The run directory is
# removed only on exit 0; on failure it is kept, and so is a mount that did
# not unmount normally.
#
# The test mounts are bounded: soft,timeo=30,retrans=2 and a timeout on every
# command that touches them. Run as a normal user with passwordless sudo
# (sudo -n; used for ip, nsenter, mount and umount only; the daemon and the
# file I/O run as the caller), or as root. Linux only; needs iproute2,
# nsenter (util-linux) and mount.nfs.
# Environment:
#   HFS_NFS5_PORT  TCP port of the daemon (default: a free port in 20000-29999)
#   HFS_NFS5_BIN   prebuilt homelabfs (default: go build from this repo)
#   HFS_NFS5_NET   first three octets of the private /30 (default 192.168.251)
set -uo pipefail

REPO=$(cd "$(dirname "$0")/../.." && pwd)
# shellcheck source=nfs-guard.sh
. "$REPO/tools/lab/nfs-guard.sh" # private mount namespace, /var/tmp, watchdog (task 665)
SUDO=sudo
[ "$(id -u)" = 0 ] && SUDO=
RUN= MNT= SERVER_PID= NS= HOSTIF= FAILED=0 STAGE=setup
NET=${HFS_NFS5_NET:-192.168.251}
SERVER=$NET.1 CLIENT=$NET.2

say() {
	printf '%s\n' "$*"
	nfs_guard_progress
}
pass() { say "PASS $1"; }
fail() { say "FAIL $1${2:+: $2}"; FAILED=1; }
die() { fail "$1" "${2:-}"; exit 1; }

is_our_mount() {
	[ -n "$MNT" ] || return 1
	findmnt -n -M "$MNT" -o SOURCE 2>/dev/null | grep -qx "$SERVER:/"
}

in_ns() { $SUDO nsenter --net="/run/netns/$NS" "$@"; }

wait_line() {
	local i
	for i in $(seq 1 $(($2 * 10))); do
		grep -q "$1" "$RUN/server.out" 2>/dev/null && return 0
		kill -0 "$SERVER_PID" 2>/dev/null || return 1
		sleep 0.1
	done
	return 1
}

# stop_server SIGNAL: stop the daemon and return its exit status (124 if it
# did not stop within 15 s; it is then killed and the step fails).
stop_server() {
	local i code
	[ -n "$SERVER_PID" ] || return 0
	kill "-$1" "$SERVER_PID" 2>/dev/null
	for i in $(seq 1 150); do
		kill -0 "$SERVER_PID" 2>/dev/null || break
		sleep 0.1
	done
	if kill -0 "$SERVER_PID" 2>/dev/null; then
		kill -KILL "$SERVER_PID" 2>/dev/null
		wait "$SERVER_PID" 2>/dev/null
		SERVER_PID=
		nfs_guard_server ""
		return 124
	fi
	wait "$SERVER_PID"
	code=$?
	SERVER_PID=
	nfs_guard_server ""
	return "$code"
}

# umount_first_try: one normal umount; never forced or lazy.
umount_first_try() {
	if $SUDO timeout 20 umount "$MNT" 2>"$RUN/umount.err" && ! is_our_mount; then
		return 0
	fi
	return 1
}

cleanup() {
	trap - EXIT INT TERM
	if is_our_mount; then
		if umount_first_try; then
			pass unmount
		else
			fail unmount "normal umount failed; $MNT left mounted for inspection (never forced)"
		fi
	fi
	[ -n "$SERVER_PID" ] && { stop_server TERM || fail server-stop "exit status $?"; }
	[ -n "$HOSTIF" ] && $SUDO ip link del "$HOSTIF" 2>/dev/null
	[ -n "$NS" ] && $SUDO ip netns del "$NS" 2>/dev/null
	local code=1
	if [ "$STAGE" = done ] && [ "$FAILED" = 0 ]; then
		say "RESULT ALL STEPS PASS"
		code=0
	elif [ "$STAGE" = setup ]; then
		say "RESULT INCOMPLETE: setup failed before the NFS steps ran"
	else
		say "RESULT FAIL (see FAIL lines above)"
	fi
	if [ -n "$RUN" ]; then
		if [ "$code" = 0 ] && ! is_our_mount; then
			rm -rf --one-file-system -- "$RUN"
		else
			say "run directory kept for inspection: $RUN"
		fi
	fi
	nfs_guard_watchdog_stop
	exit "$code"
}
trap cleanup EXIT
trap 'fail interrupted; exit 1' INT TERM

status_field() { # status_field NAME: one field of nfs-status
	"$BIN" nfs-status --config "$RUN/config.json" 2>/dev/null | python3 -c 'import json,sys; print(json.load(sys.stdin)[sys.argv[1]])' "$1"
}

# refused_mount NAME OPTS [ns]: a mount that must fail within the timeout and
# leave nothing mounted.
refused_mount() {
	local before after
	before=$(status_field refused_connections)
	if [ "${3:-}" = ns ]; then
		in_ns timeout 20 mount -t nfs -o "$2" "$SERVER:/" "$MNT" >"$RUN/$1.out" 2>&1
	else
		$SUDO timeout 20 mount -t nfs -o "$2" "$SERVER:/" "$MNT" >"$RUN/$1.out" 2>&1
	fi
	if is_our_mount; then
		fail "$1" "mounted although it must be refused"
		umount_first_try || fail "$1-umount" "left mounted"
		return
	fi
	after=$(status_field refused_connections)
	if [ -n "$before" ] && [ -n "$after" ] && [ "$after" -gt "$before" ]; then
		pass "$1 (refused connections $before -> $after)"
	else
		fail "$1" "the refusal was not counted ($before -> $after)"
	fi
}

# --- preflight --------------------------------------------------------------
[ "$(uname -s)" = Linux ] || die preflight "Linux only"
command -v mount.nfs >/dev/null || [ -x /sbin/mount.nfs ] || [ -x /usr/sbin/mount.nfs ] || die preflight "mount.nfs missing (install nfs-common or nfs-utils)"
for t in findmnt timeout cmp dd stat python3; do command -v "$t" >/dev/null || die preflight "$t missing"; done
if [ -n "$SUDO" ]; then
	$SUDO -n true || die preflight "passwordless sudo (sudo -n) is needed for unshare, ip, nsenter, mount and umount"
fi
case "$NET" in 10.* | 192.168.* | 172.1[6-9].* | 172.2[0-9].* | 172.3[01].*) ;; *) die preflight "HFS_NFS5_NET must be a private IPv4 prefix" ;; esac
PORT=${HFS_NFS5_PORT:-$((20000 + RANDOM % 10000))}
case "$PORT" in '' | *[!0-9]*) die preflight "no usable port" ;; esac
{ [ "$PORT" -ge 1024 ] && [ "$PORT" -le 65535 ] && [ "$PORT" != 2049 ]; } || die preflight "port $PORT is not 1024-65535 or is 2049"
nfs_guard_enter "$0" "$@" # from here on in a private mount namespace
RUN=$(nfs_guard_mktemp hfs-nfs5 2>&1) || { r=$RUN; RUN=; die preflight "run directory: $r"; }
chmod 0700 "$RUN"
MNT=$RUN/mnt
mkdir "$MNT" || die preflight "mkdir $MNT"
for t in ip nsenter; do command -v "$t" >/dev/null || die preflight "$t missing"; done
ip -o addr show | grep -qE "inet ($SERVER|$CLIENT)/" && die preflight "$SERVER or $CLIENT is already assigned on this host; set HFS_NFS5_NET"
pass "preflight (port $PORT, $SERVER <- $CLIENT, run directory $RUN)"

# --- private host-only link --------------------------------------------------
NS=hfs5-$$ HOSTIF=hfs5h$$
$SUDO ip netns add "$NS" || { NS=; die network "ip netns add"; }
$SUDO ip link add "$HOSTIF" type veth peer name hfs5c$$ || { HOSTIF=; die network "ip link add veth"; }
$SUDO ip link set "hfs5c$$" netns "$NS" || die network "move the client end"
$SUDO ip addr add "$SERVER/30" dev "$HOSTIF" && $SUDO ip link set "$HOSTIF" up || die network "host address"
$SUDO ip -n "$NS" addr add "$CLIENT/30" dev "hfs5c$$" && $SUDO ip -n "$NS" link set "hfs5c$$" up && $SUDO ip -n "$NS" link set lo up || die network "client address"
pass "network ($HOSTIF $SERVER/30, namespace $NS $CLIENT/30)"

# --- build, configure, start --------------------------------------------------
BIN=${HFS_NFS5_BIN:-}
if [ -z "$BIN" ]; then
	BIN=$RUN/homelabfs
	(cd "$REPO" && go build -o "$BIN" ./cmd/homelabfs) >"$RUN/build.log" 2>&1 || die build "see $RUN/build.log (under sudo, go may be missing from PATH: build first and set HFS_NFS5_BIN)"
fi
[ -x "$BIN" ] || die build "$BIN is not executable"
pass build
nfs_guard_watchdog_start "$RUN" "--config $RUN/" 120 2>"$RUN/watchdog.err" || die preflight "$(cat "$RUN/watchdog.err")"
NODE=$("$BIN" node-init --control "$RUN/control" | python3 -c 'import json,sys; print(json.load(sys.stdin)["node_id"])') || die node-init
VOLUME=$(python3 -c 'import uuid; print(uuid.uuid4())')
(umask 077 && cat >"$RUN/config.json" <<EOF
{"format_version":1,"node_id":"$NODE","volume_id":"$VOLUME","control_dir":"$RUN/control","volume_dir":"$RUN/volume","mountpoint":"$RUN/fuse-unused",
 "nfs_listen":"$SERVER:$PORT","nfs_client":"$CLIENT","nfs_logical_bytes":67108864}
EOF
) || die config
"$BIN" volume-init --config "$RUN/config.json" --disposable-validation >"$RUN/init.log" 2>&1 || die volume-init "see $RUN/init.log"
pass volume-init
start_server() {
	"$BIN" nfs-serve --config "$RUN/config.json" --disposable-validation >"$RUN/server.out" 2>>"$RUN/server.err" &
	SERVER_PID=$!
	nfs_guard_server "$SERVER_PID"
	wait_line '"listen"' 15
}
start_server || die server-start "see $RUN/server.err"
pass "server-start ($(head -1 "$RUN/server.out"))"

# --- admission -----------------------------------------------------------------
STAGE=run
BASE="vers=3,proto=tcp,port=$PORT,mountport=$PORT,mountproto=tcp,nolock,soft,timeo=30,retrans=2"
refused_mount refused-other-address "$BASE"
refused_mount refused-unreserved-port "$BASE,noresvport" ns

# --- mount, write, read back -----------------------------------------------------
if in_ns timeout 30 mount -t nfs -o "$BASE" "$SERVER:/" "$MNT" 2>"$RUN/mount.err" && is_our_mount; then
	pass "mount ($BASE, from $CLIENT)"
else
	die mount "$(tr '\n' ' ' <"$RUN/mount.err" 2>/dev/null)"
fi
[ "$(stat -f -c %T "$MNT")" = nfs ] && [ "$(findmnt -n -o TARGET -T "$MNT")" = "$MNT" ] || die mount "$MNT is not the NFS mount"
dd if=/dev/urandom of="$RUN/payload" bs=64k count=4 status=none || die payload
F=$MNT/nfs5-daemon.bin
if timeout 60 dd if="$RUN/payload" of="$F" bs=64k conv=fsync status=none 2>"$RUN/write.err"; then pass write-fsync; else die write-fsync "$(cat "$RUN/write.err")"; fi
if timeout 60 dd if="$F" of="$RUN/back" bs=64k iflag=direct status=none 2>"$RUN/read.err" && cmp -s "$RUN/payload" "$RUN/back"; then
	pass read-back
else
	fail read-back "data differs or read failed: $(cat "$RUN/read.err")"
fi
total=$(( $(stat -f -c '%b' "$MNT") * $(stat -f -c '%S' "$MNT") ))
if [ "$total" = 67108864 ]; then pass "statfs total $total bytes (the explicit budget)"; else fail statfs "total $total bytes, want 67108864"; fi
if [ "$(status_field serving)" = True ] && [ "$(status_field client)" = "$CLIENT" ] && [ "$(status_field domain_closed)" = False ] && [ "$(status_field calls)" -gt 0 ]; then
	pass "nfs-status ($("$BIN" nfs-status --config "$RUN/config.json"))"
else
	fail nfs-status "$("$BIN" nfs-status --config "$RUN/config.json" 2>&1)"
fi
if umount_first_try; then pass "umount (first try)"; else fail umount "$(cat "$RUN/umount.err")"; fi

# --- clean stop while mounted --------------------------------------------------------
if in_ns timeout 30 mount -t nfs -o "$BASE" "$SERVER:/" "$MNT" 2>"$RUN/mount2.err" && is_our_mount; then
	pass remount
else
	die remount "$(tr '\n' ' ' <"$RUN/mount2.err" 2>/dev/null)"
fi
timeout 30 cmp -s "$RUN/payload" "$F" && pass "read after remount" || fail "read after remount"
stop_server TERM
code=$?
if [ "$code" = 0 ]; then pass "daemon clean stop (exit 0)"; else fail daemon-stop "exit status $code; see $RUN/server.err"; fi
if in_ns timeout 5 bash -c "exec 3<>/dev/tcp/$SERVER/$PORT" 2>/dev/null; then fail port-closed "port $PORT still accepts"; else pass port-closed; fi
if umount_first_try; then pass "umount after a clean stop (first try)"; else fail umount-after-stop "$(cat "$RUN/umount.err")"; fi
STAGE=done
