#!/usr/bin/env bash
# NFS1 (task 455) go/no-go with a real Linux kernel NFSv3 client.
#
# It starts cmd/hfs-nfs1-dev on 127.0.0.1 on a high port with a new
# disposable volume, mounts it in a run-owned temporary directory, then
# writes, fsyncs, reads back, restarts the server and reads back again.
# Every step prints PASS or FAIL. It never touches any other mount: it
# mounts and unmounts only the mountpoint it created itself.
#
# The go criterion (task 455) is: mount, write, fsync, read back, restart the
# server, read back again. remount-read-back is an extra step, and so is a
# clean final unmount. Exit status:
#   0  every step passed                           RESULT ALL STEPS PASS
#   1  a go-criterion step failed                  RESULT NO-GO
#      or setup failed before the go steps ran     RESULT INCOMPLETE
#   2  go criterion passed, an extra step failed   RESULT GO-CRITERION PASS
#      (for example the EBUSY umount of NFS1-F1, or a forced lazy unmount)
#   3  go criterion passed, then cleanup failed    RESULT GO-CRITERION PASS
#      (mount left behind, server killed, or        RESULT CLEANUP FAILED
#      interrupted after the go steps)
# The run directory is removed only on exit 0.
#
# Every write must provably reach the server: the file path is absolute and
# on the NFS mount (stat -f type nfs, findmnt -T), and the mount's WRITE and
# READ counts in /proc/self/mountstats grow (task 655). The extra step's
# umount may be retried for up to 15 s after the restart (gate G8); the wait
# is printed.
#
# The test mount is bounded and cannot hang: soft,timeo=30,retrans=2 and a
# timeout on every command that touches it. The plan's "hard" mount option is
# for the Rocky guest (NFS8), not for this test.
#
# Task 665 (tools/lab/nfs-guard.sh): after the preflight the script re-runs
# itself in a private mount namespace (sudo -n unshare, back to the caller's
# uid); the run directory and mount point are under HFS_NFS_RUN_BASE
# (default /var/tmp; only /var/tmp or /run), never under /home or TMPDIR. A
# watchdog stops this run's server (SIGTERM, then SIGQUIT for a goroutine
# dump) after HFS_NFS_WATCHDOG seconds without progress, so a hung mount
# fails instead of blocking the host. docs/Test-automation.md, Local NFS runs.
#
# Run as a normal user with passwordless sudo (sudo -n; used only for mount
# and umount), or as root. Linux only. Environment:
#   HFS_NFS1_PORT  TCP port (default: a free port in 20000-29999)
#   HFS_NFS1_BIN   prebuilt hfs-nfs1-dev (default: go build from this repo)
#   HFS_NFS1_REMOUNT_BEFORE_RESTART=1  unmount and remount before the server
#                  restart (variant B). The default (variant A) keeps the
#                  mount across the restart; on Fedora 45 its umount then
#                  may fail with EBUSY for about 3 s (finding NFS1-F1; gate
#                  G8 allows 15 s of plain umount retries, NFS3-result.md).
set -uo pipefail

REPO=$(cd "$(dirname "$0")/../.." && pwd)
# shellcheck source=nfs-guard.sh
. "$REPO/tools/lab/nfs-guard.sh" # private mount namespace, /var/tmp, watchdog (task 665)
SUDO=sudo
[ "$(id -u)" = 0 ] && SUDO=
RUN= MNT= SERVER_PID= FAILED=0 EXTRA_FAILED=0 GO_DONE=0
# STAGE is "setup" before the go-criterion steps and "go" during them.
STAGE=setup

say() {
	printf '%s\n' "$*"
	nfs_guard_progress
}
pass() { say "PASS $1"; }
fail() { say "FAIL $1${2:+: $2}"; FAILED=1; }
die() { fail "$1" "${2:-}"; exit 1; }
# extra_fail records a failed step outside the go criterion.
extra_fail() { say "FAIL EXTRA $1${2:+: $2}"; EXTRA_FAILED=1; }

port_taken() {
	if command -v ss >/dev/null; then
		[ -n "$(ss -Htln "( sport = :$1 )" 2>/dev/null)" ] && return 0
	fi
	(exec 3<>"/dev/tcp/127.0.0.1/$1") 2>/dev/null && return 0
	return 1
}

# is_our_mount succeeds only if MNT is mounted from this server.
is_our_mount() {
	[ -n "$MNT" ] || return 1
	findmnt -n -M "$MNT" -o SOURCE 2>/dev/null | grep -qx '127.0.0.1:/'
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
			fail "server-stop" "did not stop within 10 s; killed"
		fi
	fi
	wait "$SERVER_PID" 2>/dev/null
	local rc=$?
	SERVER_PID=
	nfs_guard_server ""
	return $rc
}

cleanup() {
	local rc=$?
	trap - EXIT INT TERM
	if is_our_mount; then
		if $SUDO timeout 20 umount "$MNT"; then
			pass "unmount"
		else
			# Never leave a stuck mount behind, even after a hung server. A
			# forced lazy unmount is never a clean pass.
			if $SUDO timeout 20 umount -f -l "$MNT"; then
				extra_fail unmount "normal umount failed; forced lazy unmount used"
			else
				extra_fail unmount "normal and forced lazy umount failed"
			fi
			is_our_mount && fail unmount "$MNT is still mounted"
		fi
	fi
	stop_server
	local code=1
	# GO_DONE is checked first: once the go criterion has passed, a FAIL
	# recorded later (in cleanup or by an interrupt) is not a no-go.
	if [ "$GO_DONE" = 1 ] && [ "$FAILED" = 1 ]; then
		say "RESULT GO-CRITERION PASS (mount, write, fsync, read-back, restart, read-back)"
		say "RESULT CLEANUP FAILED: a step after the go criterion failed (see FAIL lines above; exit 3)"
		code=3
	elif [ "$GO_DONE" = 1 ]; then
		say "RESULT GO-CRITERION PASS (mount, write, fsync, read-back, restart, read-back)"
		code=0
		if [ "$EXTRA_FAILED" = 1 ] || [ "$rc" != 0 ]; then
			say "RESULT EXTRA STEPS FAILED: see FAIL EXTRA lines above (exit 2)"
			code=2
		else
			say "RESULT ALL STEPS PASS"
		fi
	elif [ "$STAGE" = go ]; then
		say "RESULT NO-GO: a go-criterion step failed (see FAIL lines above)"
	else
		say "RESULT INCOMPLETE: setup failed before the go-criterion steps ran"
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

# op_count DIR OP: the mount's count of NFS operation OP (mountstats).
op_count() {
	awk -v m="$1" -v op="$2:" '$1 == "device" { keep = ($5 == m) } keep && $1 == op { print $2; exit }' /proc/self/mountstats
}

# on_mount FILE: FILE is absolute and its directory is the NFS mount MNT.
on_mount() {
	local fstype target
	case "$1" in /*) ;; *) return 1 ;; esac
	fstype=$(stat -f -c %T "$(dirname "$1")" 2>/dev/null)
	target=$(findmnt -n -o TARGET -T "$(dirname "$1")" 2>/dev/null)
	[ "$fstype" = nfs ] && [ "$target" = "$MNT" ]
}

# grew OP BEFORE: OP's count on MNT grew since BEFORE.
grew() {
	local now
	now=$(op_count "$MNT" "$1")
	[ -n "$now" ] && [ "$now" -gt "${2:-0}" ]
}

# umount_g8: plain umount, retried once per second for up to 15 s (G8).
umount_g8() {
	local start=$SECONDS
	while ! $SUDO timeout 20 umount "$MNT" 2>>"$RUN/umount-g8.err"; do
		[ $((SECONDS - start)) -ge 15 ] && return 1
		sleep 1
	done
	UMOUNT_WAIT=$((SECONDS - start))
}

start_server() {
	"$BIN" serve --dir "$RUN/volume" --listen "127.0.0.1:$PORT" --disposable-validation >"$RUN/server-$1.out" 2>"$RUN/server-$1.err" &
	SERVER_PID=$!
	nfs_guard_server "$SERVER_PID"
	for _ in $(seq 1 100); do
		grep -q '"listen"' "$RUN/server-$1.out" 2>/dev/null && return 0
		kill -0 "$SERVER_PID" 2>/dev/null || return 1
		sleep 0.1
	done
	return 1
}

# --- preflight --------------------------------------------------------------
[ "$(uname -s)" = Linux ] || die preflight "Linux only"
command -v mount.nfs >/dev/null || [ -x /sbin/mount.nfs ] || [ -x /usr/sbin/mount.nfs ] || die preflight "mount.nfs missing (install nfs-common or nfs-utils)"
for t in findmnt timeout cmp dd sync stat awk; do command -v "$t" >/dev/null || die preflight "$t missing"; done
if [ -n "$SUDO" ]; then
	$SUDO -n true || die preflight "passwordless sudo (sudo -n) is needed for mount and umount"
fi
case "${HFS_NFS1_REMOUNT_BEFORE_RESTART:-0}" in 0 | 1) ;; *) die preflight "HFS_NFS1_REMOUNT_BEFORE_RESTART must be 0 or 1" ;; esac
PORT=${HFS_NFS1_PORT:-}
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
RUN=$(nfs_guard_mktemp hfs-nfs1 2>&1) || { r=$RUN; RUN=; die preflight "run directory: $r"; }
cd "$RUN" || die preflight "cd $RUN" # a stray relative path stays in the run directory
MNT=$RUN/mnt
mkdir "$MNT" || die preflight "mkdir $MNT"
if findmnt -n -M "$MNT" >/dev/null 2>&1 || findmnt -rn -o TARGET | grep -q "^$RUN"; then
	MNT=
	die preflight "something is already mounted in $RUN; refusing"
fi
pass "preflight (port $PORT, run directory $RUN)"

# --- build and start --------------------------------------------------------
BIN=${HFS_NFS1_BIN:-}
if [ -z "$BIN" ]; then
	BIN=$RUN/hfs-nfs1-dev
	(cd "$REPO" && go build -o "$BIN" ./cmd/hfs-nfs1-dev) >"$RUN/build.log" 2>&1 || die build "see $RUN/build.log (under sudo, go may be missing from PATH: build first and set HFS_NFS1_BIN)"
fi
[ -x "$BIN" ] || die build "$BIN is not executable"
pass build
nfs_guard_watchdog_start "$RUN" "--dir $RUN/" 120 2>"$RUN/watchdog.err" || die preflight "$(cat "$RUN/watchdog.err")"
"$BIN" init --dir "$RUN/volume" --root-mode 0755 >"$RUN/init.log" 2>&1 || die volume-init "see $RUN/init.log"
pass volume-init
start_server 1 || die server-start "see $RUN/server-1.err"
pass server-start

# The synthetic payload is made locally before the go-criterion steps.
dd if=/dev/urandom of="$RUN/payload" bs=64k count=4 status=none || die payload

# --- mount (go criterion from here) -------------------------------------------
STAGE=go
OPTS="vers=3,proto=tcp,port=$PORT,mountport=$PORT,mountproto=tcp,nolock,soft,timeo=30,retrans=2"
if $SUDO timeout 30 mount -t nfs -o "$OPTS" 127.0.0.1:/ "$MNT" 2>"$RUN/mount.err"; then
	is_our_mount || die mount "mountpoint does not show 127.0.0.1:/"
	pass "mount ($OPTS)"
else
	die mount "$(tr '\n' ' ' <"$RUN/mount.err")"
fi

# --- write, fsync, read back -------------------------------------------------
# The caller's own uid writes: the volume root is owned by it (0755).
F=$MNT/nfs1-gonogo.bin
on_mount "$F" || die write "$F is not on the NFS mount $MNT (type $(stat -f -c %T "$MNT" 2>/dev/null))"
WRITES=$(op_count "$MNT" WRITE) READS=$(op_count "$MNT" READ)
if timeout 60 dd if="$RUN/payload" of="$F" bs=64k status=none 2>"$RUN/write.err"; then pass write; else die write "$(cat "$RUN/write.err")"; fi
if timeout 60 sync "$F" 2>"$RUN/fsync.err"; then pass fsync; else die fsync "$(cat "$RUN/fsync.err")"; fi
grew WRITE "$WRITES" || die write-reached-server "mountstats WRITE count ${WRITES:-?} -> $(op_count "$MNT" WRITE): the write did not reach the server"
pass "write-reached-server (WRITE count $WRITES -> $(op_count "$MNT" WRITE))"
# O_DIRECT reads bypass the client page cache, so the server answers them.
if timeout 60 dd if="$F" of="$RUN/back-1" bs=64k iflag=direct status=none 2>"$RUN/read1.err" && cmp -s "$RUN/payload" "$RUN/back-1"; then
	grew READ "$READS" || die read-back "mountstats READ count did not grow: the read did not reach the server"
	pass read-back
else
	die read-back "data differs or read failed: $(cat "$RUN/read1.err")"
fi

# --- optional variant B: a fresh mount before the restart -------------------
VARIANT=A
case "${HFS_NFS1_REMOUNT_BEFORE_RESTART:-0}" in
1)
	VARIANT=B
	if $SUDO timeout 20 umount "$MNT" && $SUDO timeout 30 mount -t nfs -o "$OPTS" 127.0.0.1:/ "$MNT" && is_our_mount; then
		pass remount-before-restart
	else
		STAGE=setup # the variant's own step, not part of the go criterion
		die remount-before-restart "umount or mount failed"
	fi
	;;
*) ;;
esac
say "variant $VARIANT (A: mount kept across the restart; B: remounted before it)"

# --- restart the server and read back again ---------------------------------
stop_server || say "note: server exit status $? (see $RUN/server-1.err)"
port_taken "$PORT" && die restart "port $PORT still busy after stop"
start_server 2 || die restart "see $RUN/server-2.err"
pass restart
READS=$(op_count "$MNT" READ)
if timeout 60 dd if="$F" of="$RUN/back-2" bs=64k iflag=direct status=none 2>"$RUN/read2.err" && cmp -s "$RUN/payload" "$RUN/back-2" && grew READ "$READS"; then
	pass read-back-after-restart
else
	die read-back-after-restart "data differs or read failed: $(cat "$RUN/read2.err")"
fi
GO_DONE=1

# --- extra step: a fresh mount after the restart reads the same bytes --------
UMOUNT_WAIT=
if umount_g8 && $SUDO timeout 30 mount -t nfs -o "$OPTS" 127.0.0.1:/ "$MNT" && on_mount "$F" && READS=$(op_count "$MNT" READ) &&
	timeout 60 dd if="$F" of="$RUN/back-3" bs=64k iflag=direct status=none && cmp -s "$RUN/payload" "$RUN/back-3" && grew READ "$READS"; then
	pass "remount-read-back (umount after $UMOUNT_WAIT s; G8 allows 15 s)"
else
	note=
	[ "$VARIANT" = A ] && note=" (variant A: EBUSY here is finding NFS1-F1)"
	[ -z "$UMOUNT_WAIT" ] && note="$note; plain umount still failing after 15 s (over the G8 allowance)"
	extra_fail remount-read-back "remount or compare failed$note"
fi
exit 0
