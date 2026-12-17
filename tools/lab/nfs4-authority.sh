#!/usr/bin/env bash
# NFS4 (task 755): serving authority with a real Linux kernel NFSv3 client.
#
# It starts cmd/hfs-nfs1-dev --authority-signals on 127.0.0.1 on a high port
# with a new disposable volume and mounts it in a run-owned temporary
# directory. It writes and reads back, then revokes the server's authority
# (SIGUSR1) and checks that the mount stays in place, and that a write and a
# read neither succeed while revoked (the server answers NFS3ERR_JUKEBOX; the
# client retries until the command's timeout). It then grants a new epoch
# (SIGUSR2) and checks that the file reads back and that new writes work.
# It never touches any other mount: it mounts and unmounts only the
# mountpoint it created itself.
#
# After the grant, a block of the file may hold the data of the write that was
# refused while revoked: the client may retry it under the new authority. The
# Cache domain rule in docs/NFS-guest-path.md allows that (it is accepted only
# under current authority). Every block must equal either the old or that
# refused data; the script reports which.
#
# Exit status: 0 every step passed (RESULT ALL STEPS PASS), 1 a step failed
# (RESULT FAIL) or setup failed (RESULT INCOMPLETE). The run directory is
# removed only on exit 0.
#
# Task 665 (tools/lab/nfs-guard.sh): after the preflight the script re-runs
# itself in a private mount namespace (sudo -n unshare, back to the caller's
# uid); the run directory and mount point are under HFS_NFS_RUN_BASE
# (default /var/tmp; only /var/tmp or /run), never under /home or TMPDIR. A
# watchdog stops this run's server (SIGTERM, then SIGQUIT for a goroutine
# dump) after HFS_NFS_WATCHDOG seconds without progress, so a hung mount
# fails instead of blocking the host. docs/Test-automation.md, Local NFS runs.
#
# The test mount is bounded: soft,timeo=30,retrans=2 and a timeout on every
# command that touches it. Run as a normal user with passwordless sudo
# (sudo -n; used only for mount and umount), or as root. Linux only.
# Environment:
#   HFS_NFS4_PORT  TCP port (default: a free port in 20000-29999)
#   HFS_NFS4_BIN   prebuilt hfs-nfs1-dev (default: go build from this repo)
#   HFS_NFS4_WAIT  seconds each command may wait while revoked (default 15)
set -uo pipefail

REPO=$(cd "$(dirname "$0")/../.." && pwd)
# shellcheck source=nfs-guard.sh
. "$REPO/tools/lab/nfs-guard.sh" # private mount namespace, /var/tmp, watchdog (task 665)
SUDO=sudo
[ "$(id -u)" = 0 ] && SUDO=
RUN= MNT= SERVER_PID= FAILED=0 STAGE=setup
WAIT=${HFS_NFS4_WAIT:-15}

say() {
	printf '%s\n' "$*"
	nfs_guard_progress
}
pass() { say "PASS $1"; }
fail() { say "FAIL $1${2:+: $2}"; FAILED=1; }
die() { fail "$1" "${2:-}"; exit 1; }

port_taken() {
	if command -v ss >/dev/null; then
		[ -n "$(ss -Htln "( sport = :$1 )" 2>/dev/null)" ] && return 0
	fi
	(exec 3<>"/dev/tcp/127.0.0.1/$1") 2>/dev/null && return 0
	return 1
}

is_our_mount() {
	[ -n "$MNT" ] || return 1
	findmnt -n -M "$MNT" -o SOURCE 2>/dev/null | grep -qx '127.0.0.1:/'
}

# wait_line PATTERN SECONDS waits for a server stdout line matching PATTERN.
wait_line() {
	for _ in $(seq 1 $(($2 * 10))); do
		grep -q "$1" "$RUN/server.out" 2>/dev/null && return 0
		kill -0 "$SERVER_PID" 2>/dev/null || return 1
		sleep 0.1
	done
	return 1
}

stop_server() {
	[ -n "$SERVER_PID" ] || return 0
	if kill -0 "$SERVER_PID" 2>/dev/null; then
		kill -TERM "$SERVER_PID" 2>/dev/null
		for _ in $(seq 1 100); do
			kill -0 "$SERVER_PID" 2>/dev/null || break
			sleep 0.1
		done
		if kill -0 "$SERVER_PID" 2>/dev/null; then
			kill -KILL "$SERVER_PID" 2>/dev/null
			fail server-stop "did not stop within 10 s; killed"
		fi
	fi
	wait "$SERVER_PID" 2>/dev/null
	SERVER_PID=
	nfs_guard_server ""
}

cleanup() {
	trap - EXIT INT TERM
	if is_our_mount; then
		# A revoked server makes the client wait: grant before unmounting.
		[ -n "$SERVER_PID" ] && kill -USR2 "$SERVER_PID" 2>/dev/null && sleep 1
		if $SUDO timeout 20 umount "$MNT"; then
			pass unmount
		elif $SUDO timeout 20 umount -f -l "$MNT"; then
			fail unmount "normal umount failed; forced lazy unmount used"
		else
			fail unmount "normal and forced lazy umount failed"
		fi
		is_our_mount && fail unmount "$MNT is still mounted"
	fi
	stop_server
	local code=1
	if [ "$STAGE" = done ] && [ "$FAILED" = 0 ]; then
		say "RESULT ALL STEPS PASS"
		code=0
	elif [ "$STAGE" = setup ]; then
		say "RESULT INCOMPLETE: setup failed before the authority steps ran"
	else
		say "RESULT FAIL (see FAIL lines above)"
	fi
	if [ -n "$RUN" ]; then
		if [ "$code" = 0 ] && ! is_our_mount; then
			rm -rf -- "$RUN"
		else
			say "run directory kept for inspection: $RUN"
		fi
	fi
	nfs_guard_watchdog_stop
	exit "$code"
}
trap cleanup EXIT
trap 'fail interrupted; exit 1' INT TERM

# blocks_from FILE A B: every 64 KiB block of FILE equals the same block of
# A or of B. It prints how many blocks came from B.
blocks_from() {
	local n=0 i
	for i in 0 1 2 3; do
		dd if="$1" of="$RUN/blk" bs=64k skip=$i count=1 status=none || return 1
		dd if="$2" of="$RUN/blk-a" bs=64k skip=$i count=1 status=none || return 1
		dd if="$3" of="$RUN/blk-b" bs=64k skip=$i count=1 status=none || return 1
		if cmp -s "$RUN/blk" "$RUN/blk-a"; then
			:
		elif cmp -s "$RUN/blk" "$RUN/blk-b"; then
			n=$((n + 1))
		else
			return 1
		fi
	done
	[ "$(stat -c %s "$1")" = "$(stat -c %s "$2")" ] || return 1
	echo "$n"
}

# --- preflight --------------------------------------------------------------
[ "$(uname -s)" = Linux ] || die preflight "Linux only"
command -v mount.nfs >/dev/null || [ -x /sbin/mount.nfs ] || [ -x /usr/sbin/mount.nfs ] || die preflight "mount.nfs missing (install nfs-common or nfs-utils)"
for t in findmnt timeout cmp dd sync stat; do command -v "$t" >/dev/null || die preflight "$t missing"; done
if [ -n "$SUDO" ]; then
	$SUDO -n true || die preflight "passwordless sudo (sudo -n) is needed for mount and umount"
fi
case "$WAIT" in '' | *[!0-9]*) die preflight "HFS_NFS4_WAIT must be a number of seconds" ;; esac
{ [ "$WAIT" -ge 5 ] && [ "$WAIT" -le 120 ]; } || die preflight "HFS_NFS4_WAIT must be 5-120"
PORT=${HFS_NFS4_PORT:-}
if [ -z "$PORT" ]; then
	for _ in $(seq 1 50); do
		p=$((20000 + RANDOM % 10000))
		port_taken "$p" || { PORT=$p; break; }
	done
fi
case "$PORT" in '' | *[!0-9]*) die preflight "no usable port" ;; esac
{ [ "$PORT" -ge 1024 ] && [ "$PORT" -le 65535 ]; } || die preflight "port $PORT is not a high port"
port_taken "$PORT" && die preflight "port $PORT is already in use; refusing"
nfs_guard_enter "$0" "$@" # from here on in a private mount namespace
RUN=$(nfs_guard_mktemp hfs-nfs4 2>&1) || { r=$RUN; RUN=; die preflight "run directory: $r"; }
MNT=$RUN/mnt
mkdir "$MNT" || die preflight "mkdir $MNT"
if findmnt -n -M "$MNT" >/dev/null 2>&1 || findmnt -rn -o TARGET | grep -q "^$RUN"; then
	MNT=
	die preflight "something is already mounted in $RUN; refusing"
fi
pass "preflight (port $PORT, run directory $RUN)"

# --- build and start --------------------------------------------------------
BIN=${HFS_NFS4_BIN:-}
if [ -z "$BIN" ]; then
	BIN=$RUN/hfs-nfs1-dev
	(cd "$REPO" && go build -o "$BIN" ./cmd/hfs-nfs1-dev) >"$RUN/build.log" 2>&1 || die build "see $RUN/build.log (under sudo, go may be missing from PATH: build first and set HFS_NFS4_BIN)"
fi
[ -x "$BIN" ] || die build "$BIN is not executable"
pass build
nfs_guard_watchdog_start "$RUN" "--dir $RUN/" 120 2>"$RUN/watchdog.err" || die preflight "$(cat "$RUN/watchdog.err")"
"$BIN" init --dir "$RUN/volume" --root-mode 0755 >"$RUN/init.log" 2>&1 || die volume-init "see $RUN/init.log"
pass volume-init
"$BIN" serve --dir "$RUN/volume" --listen "127.0.0.1:$PORT" --disposable-validation --authority-signals >"$RUN/server.out" 2>"$RUN/server.err" &
SERVER_PID=$!
nfs_guard_server "$SERVER_PID"
wait_line '"listen"' 10 || die server-start "see $RUN/server.err (an hfs-nfs1-dev without --authority-signals refuses to start)"
pass server-start
dd if=/dev/urandom of="$RUN/payload-a" bs=64k count=4 status=none || die payload
dd if=/dev/urandom of="$RUN/payload-b" bs=64k count=4 status=none || die payload
dd if=/dev/urandom of="$RUN/payload-c" bs=64k count=4 status=none || die payload

# --- mount, write, read back under epoch 1 ------------------------------------
STAGE=run
OPTS="vers=3,proto=tcp,port=$PORT,mountport=$PORT,mountproto=tcp,nolock,soft,timeo=30,retrans=2"
if $SUDO timeout 30 mount -t nfs -o "$OPTS" 127.0.0.1:/ "$MNT" 2>"$RUN/mount.err" && is_our_mount; then
	pass "mount ($OPTS)"
else
	die mount "$(tr '\n' ' ' <"$RUN/mount.err" 2>/dev/null)"
fi
F=$MNT/nfs4-authority.bin
if timeout 60 dd if="$RUN/payload-a" of="$F" bs=64k conv=fsync status=none 2>"$RUN/write-a.err"; then pass write-fsync; else die write-fsync "$(cat "$RUN/write-a.err")"; fi
if timeout 60 dd if="$F" of="$RUN/back-a" bs=64k iflag=direct status=none 2>"$RUN/read-a.err" && cmp -s "$RUN/payload-a" "$RUN/back-a"; then
	pass read-back
else
	die read-back "data differs or read failed: $(cat "$RUN/read-a.err")"
fi

# --- revoke -------------------------------------------------------------------
kill -USR1 "$SERVER_PID" || die revoke "signal failed"
wait_line '"authority":"revoked"' 40 || die revoke "no revocation line in $RUN/server.out"
grep '"authority":"revoked"' "$RUN/server.out" | grep -q '"closed":true' || die revoke "domain not closed: $(grep revoked "$RUN/server.out")"
pass "revoke (domain closed)"
if is_our_mount; then pass mount-kept-while-revoked; else fail mount-kept-while-revoked "the mount is gone; the directory below is exposed"; fi

# The client retries JUKEBOX until the timeout ends the command: neither the
# write nor the read may succeed while revoked.
timeout -k 5 "$WAIT" dd if="$RUN/payload-b" of="$F" bs=64k oflag=direct conv=notrunc,fsync status=none 2>"$RUN/write-b.err"
rc=$?
if [ "$rc" = 0 ]; then fail no-write-while-revoked "the write succeeded"; else pass "no-write-while-revoked (exit $rc)"; fi
timeout -k 5 "$WAIT" dd if="$F" of="$RUN/back-revoked" bs=64k iflag=direct status=none 2>"$RUN/read-revoked.err"
rc=$?
if [ "$rc" = 0 ]; then fail no-read-while-revoked "the read succeeded"; else pass "no-read-while-revoked (exit $rc)"; fi

# --- grant epoch 2 ------------------------------------------------------------
kill -USR2 "$SERVER_PID" || die grant "signal failed"
wait_line '"authority":"serving"' 20 || die grant "no grant line in $RUN/server.out"
pass "grant (epoch 2)"
sleep 6 # one client JUKEBOX retry interval (5 s), so a pending retry lands first
if timeout 60 dd if="$F" of="$RUN/back-2" bs=64k iflag=direct status=none 2>"$RUN/read-2.err" && n=$(blocks_from "$RUN/back-2" "$RUN/payload-a" "$RUN/payload-b"); then
	pass "read-back-after-grant ($n of 4 blocks hold the write refused while revoked, retried under epoch 2)"
else
	fail read-back-after-grant "a block matches neither the old nor the refused data, or the read failed: $(cat "$RUN/read-2.err")"
fi
if timeout 60 dd if="$RUN/payload-c" of="$F" bs=64k conv=fsync status=none 2>"$RUN/write-c.err" && timeout 60 dd if="$F" of="$RUN/back-c" bs=64k iflag=direct status=none 2>>"$RUN/write-c.err" && cmp -s "$RUN/payload-c" "$RUN/back-c"; then
	pass write-read-after-grant
else
	fail write-read-after-grant "$(cat "$RUN/write-c.err")"
fi
STAGE=done
exit 0
