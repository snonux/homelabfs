#!/usr/bin/env bash
# NFS11 (task e55) volume budget check with a real Linux kernel NFSv3 client.
#
# It starts cmd/hfs-nfs1-dev on 127.0.0.1 on a high port with a new
# disposable volume and the explicit default NFS budget (--logical-bytes
# 67108864, 64 MiB), mounts it in a run-owned temporary directory and checks
# (the budget criterion):
#   first-byte      one byte stored first (D45-1: this alone used to make the
#                   next 4 MiB file fail on the 4 MiB budget)
#   write-4mib      a 4 MiB file (the G5 size) written with fsync
#   fill-63mib      a sparse file brings the logical total to about 63 MiB
#   over-budget     extending past 64 MiB fails with ENOSPC (EIO or a timeout
#                   is a failure: a soft timeout must not pass it)
#   restart         the server restarts and replays the volume
#   read-back       the 4 MiB file reads back identical after the restart
# The criterion mount uses soft,timeo=600,retrans=2 (60 s per try): the
# server is slow today (write cost grows with stored data and history, tasks
# f55, g55, i55; finding NFS11-F2), and with timeo=30 the client gives up
# before the budget can be tested.
#
# Extra step (not in the criterion):
#   mmap-ms-sync    python3 maps the 4 MiB file, rewrites it and msyncs it
#                   (MS_SYNC); prints the time it took. Skipped without python3.
#
# Separate check, KNOWN FAILURE until storage step S4 (finding NFS11-F2):
#   soft-default    a fresh volume and server, mounted with the original
#                   soft,timeo=30,retrans=2, write a 4 MiB file with fsync.
#                   It fails if dd fails or the kernel log shows "server ...
#                   not responding". On 2026-12-17 (Fedora 45, 7.3.4) dd got
#                   EIO and the kernel logged "nfs: server 127.0.0.1 not
#                   responding, timed out". Since storage step S4
#                   (2781a8f6) it passes and is part of the criterion by
#                   default; HFS_NFS11_SOFT_REQUIRED=0 restores the old
#                   report-only mode (FAIL KNOWN / PASS UNEXPECTED).
#
# There is no server-side reply trace in hfs-nfs1-dev; every step prints its
# wall time and the script prints the longest one.
#
# It never touches any other mount: it mounts and unmounts only the
# mountpoints it created itself. Every command that touches a mount has a
# timeout. The kernel log is read with dmesg, or journalctl -k if dmesg is
# restricted; neither needs sudo. If neither is readable, soft-default fails.
#
# Exit status: 0 every criterion step passed; 1 a criterion step or setup
# failed; 2 the criterion passed but an extra step failed. The run
# directory is removed only on exit 0.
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
#   HFS_NFS11_PORT  TCP port (default: a free port in 20000-29999)
#   HFS_NFS11_BIN   prebuilt hfs-nfs1-dev (default: go build from this repo)
#   HFS_NFS11_SOFT_REQUIRED=0  soft-default is reported only (default 1: required)
set -uo pipefail

REPO=$(cd "$(dirname "$0")/../.." && pwd)
# shellcheck source=nfs-guard.sh
. "$REPO/tools/lab/nfs-guard.sh" # private mount namespace, /var/tmp, watchdog (task 665)
SUDO=sudo
[ "$(id -u)" = 0 ] && SUDO=
RUN= MNT= SERVER_PID= FAILED=0 EXTRA_FAILED=0 DONE=0 STAGE=criterion
BUDGET=67108864
LONGEST=0 LONGEST_STEP=none
SOFT_REQUIRED=${HFS_NFS11_SOFT_REQUIRED:-1}

say() {
	printf '%s\n' "$*"
	nfs_guard_progress
}
pass() { say "PASS $1"; }
fail() { say "FAIL $1${2:+: $2}"; FAILED=1; }
die() { fail "$1" "${2:-}"; exit 1; }
extra_fail() { say "FAIL EXTRA $1${2:+: $2}"; EXTRA_FAILED=1; }

# Step timing: t0 starts a step, took prints its seconds and keeps the longest.
t0() { STEP_START=$(date +%s.%N); }
took() {
	local s
	s=$(awk -v a="$STEP_START" -v b="$(date +%s.%N)" 'BEGIN { printf "%.1f", b - a }')
	if awk -v s="$s" -v l="$LONGEST" 'BEGIN { exit !(s > l) }'; then
		LONGEST=$s LONGEST_STEP=$1
	fi
	printf '%s s' "$s"
}

# Kernel log: klog prints it (dmesg, else journalctl -k); klog_mark records
# its length, klog_new prints what was logged since the mark.
klog() { dmesg 2>/dev/null || journalctl -k -q --no-pager 2>/dev/null; }
klog_readable() { [ -n "$(klog | head -n 1)" ]; }
klog_mark() { KLOG_MARK=$(klog | wc -l); }
klog_new() { klog | tail -n +"$((KLOG_MARK + 1))"; }
not_responding() { klog_new | grep -E 'nfs: server 127\.0\.0\.1 not responding'; }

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

# unmount_ours unmounts MNT if it is ours. A forced lazy unmount is never a
# clean pass; after the known soft-default failure it is reported as known.
unmount_ours() {
	is_our_mount || return 0
	if $SUDO timeout 20 umount "$MNT"; then
		pass "unmount ($MNT)"
		return 0
	fi
	local how="normal and forced lazy umount failed"
	$SUDO timeout 20 umount -f -l "$MNT" && how="normal umount failed; forced lazy unmount used"
	if [ "$STAGE" = soft ] && [ "$SOFT_REQUIRED" != 1 ]; then
		say "FAIL KNOWN unmount: $how (after soft-default)"
	else
		extra_fail unmount "$how"
	fi
	is_our_mount && fail unmount "$MNT is still mounted"
	return 0
}

cleanup() {
	local rc=$?
	trap - EXIT INT TERM
	unmount_ours
	stop_server
	say "longest step: $LONGEST_STEP ($LONGEST s; no server reply trace exists, see above)"
	local code=1
	if [ "$DONE" = 1 ] && [ "$FAILED" = 0 ]; then
		say "RESULT BUDGET PASS (4 MiB beside data, refusal past 64 MiB, restart, read-back)"
		code=0
		if [ "$EXTRA_FAILED" = 1 ] || [ "$rc" != 0 ]; then
			say "RESULT EXTRA STEPS FAILED: see FAIL EXTRA lines above (exit 2)"
			code=2
		else
			say "RESULT ALL STEPS PASS"
		fi
	else
		say "RESULT FAIL: see FAIL lines above"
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

# start_server TAG VOLUME
start_server() {
	"$BIN" serve --dir "$2" --listen "127.0.0.1:$PORT" --disposable-validation --logical-bytes "$BUDGET" >"$RUN/server-$1.out" 2>"$RUN/server-$1.err" &
	SERVER_PID=$!
	nfs_guard_server "$SERVER_PID"
	for _ in $(seq 1 300); do
		grep -q '"listen"' "$RUN/server-$1.out" 2>/dev/null && return 0
		kill -0 "$SERVER_PID" 2>/dev/null || return 1
		sleep 0.1
	done
	return 1
}

# mount_ours OPTIONS
mount_ours() {
	$SUDO timeout 30 mount -t nfs -o "$1" 127.0.0.1:/ "$MNT" 2>"$RUN/mount.err" && is_our_mount
}

# --- preflight --------------------------------------------------------------
[ "$(uname -s)" = Linux ] || die preflight "Linux only"
command -v mount.nfs >/dev/null || [ -x /sbin/mount.nfs ] || [ -x /usr/sbin/mount.nfs ] || die preflight "mount.nfs missing (install nfs-common or nfs-utils)"
for t in findmnt timeout cmp dd sync awk; do command -v "$t" >/dev/null || die preflight "$t missing"; done
case "$SOFT_REQUIRED" in 0 | 1) ;; *) die preflight "HFS_NFS11_SOFT_REQUIRED must be 0 or 1" ;; esac
if [ -n "$SUDO" ]; then
	$SUDO -n true || die preflight "passwordless sudo (sudo -n) is needed for mount and umount"
fi
KLOG=yes
klog_readable || KLOG=no
PORT=${HFS_NFS11_PORT:-}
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
RUN=$(nfs_guard_mktemp hfs-nfs11 2>&1) || { r=$RUN; RUN=; die preflight "run directory: $r"; }
MNT=$RUN/mnt
mkdir "$MNT" || die preflight "mkdir $MNT"
if findmnt -n -M "$MNT" >/dev/null 2>&1 || findmnt -rn -o TARGET | grep -q "^$RUN"; then
	MNT=
	die preflight "something is already mounted in $RUN; refusing"
fi
pass "preflight (port $PORT, run directory $RUN, kernel log readable: $KLOG)"

# --- build, init, start, mount ------------------------------------------------
BIN=${HFS_NFS11_BIN:-}
if [ -z "$BIN" ]; then
	BIN=$RUN/hfs-nfs1-dev
	(cd "$REPO" && go build -o "$BIN" ./cmd/hfs-nfs1-dev) >"$RUN/build.log" 2>&1 || die build "see $RUN/build.log (under sudo, go may be missing from PATH: build first and set HFS_NFS11_BIN)"
fi
[ -x "$BIN" ] || die build "$BIN is not executable"
pass build
nfs_guard_watchdog_start "$RUN" "--dir $RUN/" 300 2>"$RUN/watchdog.err" || die preflight "$(cat "$RUN/watchdog.err")"
"$BIN" init --dir "$RUN/volume" --root-mode 0755 >"$RUN/init.log" 2>&1 || die volume-init "see $RUN/init.log"
pass volume-init
start_server 1 "$RUN/volume" || die server-start "see $RUN/server-1.err"
pass "server-start (--logical-bytes $BUDGET)"
dd if=/dev/urandom of="$RUN/payload" bs=64k count=64 status=none || die payload
OPTS="vers=3,proto=tcp,port=$PORT,mountport=$PORT,mountproto=tcp,nolock,soft,timeo=600,retrans=2"
mount_ours "$OPTS" || die mount "$(tr '\n' ' ' <"$RUN/mount.err")"
pass "mount ($OPTS)"
[ "$KLOG" = yes ] && klog_mark

# --- budget steps -------------------------------------------------------------
t0
if printf x | timeout 120 dd of="$MNT/first" conv=fsync status=none 2>"$RUN/first.err"; then pass "first-byte ($(took first-byte))"; else die first-byte "$(cat "$RUN/first.err")"; fi
F=$MNT/g5-4mib.bin
t0
if timeout 900 dd if="$RUN/payload" of="$F" bs=64k conv=fsync status=none 2>"$RUN/write.err"; then
	pass "write-4mib ($(took write-4mib))"
else
	die write-4mib "after $(took write-4mib): $(cat "$RUN/write.err")"
fi
# One byte at the end of a sparse file: 59 MiB logical, one WRITE.
t0
if timeout 300 dd if=/dev/zero of="$MNT/fill" bs=1 count=1 seek=$((59 * 1024 * 1024 - 1)) conv=fsync status=none 2>"$RUN/fill.err"; then
	pass "fill-63mib ($(took fill-63mib))"
else
	die fill-63mib "$(cat "$RUN/fill.err")"
fi
t0
if timeout 300 dd if=/dev/zero of="$MNT/over" bs=1 count=1 seek=$((2 * 1024 * 1024)) conv=fsync status=none 2>"$RUN/over.err"; then
	fail over-budget "a write past the 64 MiB budget succeeded"
elif grep -q 'No space left on device' "$RUN/over.err"; then
	pass "over-budget (ENOSPC after $(took over-budget))"
else
	# EIO or a timeout is not a budget refusal (a soft timeout gives EIO).
	fail over-budget "refused, but not with ENOSPC: $(tr '\n' ' ' <"$RUN/over.err")"
fi
if [ "$KLOG" = yes ] && not_responding >"$RUN/klog-criterion.txt"; then
	say "NOTE the kernel logged 'not responding' even with timeo=600 (see $RUN/klog-criterion.txt)"
fi

# --- restart and read back ------------------------------------------------------
stop_server || say "note: server exit status $? (see $RUN/server-1.err)"
port_taken "$PORT" && die restart "port $PORT still busy after stop"
t0
start_server 2 "$RUN/volume" || die restart "see $RUN/server-2.err"
pass "restart ($(took restart))"
t0
if timeout 300 dd if="$F" of="$RUN/back" bs=64k iflag=direct status=none 2>"$RUN/read.err" && cmp -s "$RUN/payload" "$RUN/back"; then
	pass "read-back ($(took read-back))"
else
	die read-back "data differs or read failed: $(cat "$RUN/read.err")"
fi
DONE=1

# --- extra: mmap MS_SYNC on the 4 MiB file (G5 shape) ---------------------------
if command -v python3 >/dev/null; then
	t0
	if timeout 900 python3 -I -c '
import mmap, os, sys
fd = os.open(sys.argv[1], os.O_RDWR)
m = mmap.mmap(fd, 4 << 20)
m[:] = bytes(reversed(m[:]))
m.flush()  # msync(MS_SYNC)
m.close(); os.close(fd)
' "$F" 2>"$RUN/mmap.err"; then
		pass "mmap-ms-sync ($(took mmap-ms-sync))"
	else
		extra_fail mmap-ms-sync "$(tr '\n' ' ' <"$RUN/mmap.err")"
	fi
else
	say "SKIP mmap-ms-sync (no python3)"
fi

# --- separate check: the original soft mount (known failure until S4) -----------
unmount_ours
stop_server || say "note: server exit status $? (see $RUN/server-2.err)"
STAGE=soft
soft_result() { # soft_result pass|fail DETAIL
	if [ "$1" = pass ]; then
		if [ "$SOFT_REQUIRED" = 1 ]; then pass "soft-default ($2)"; else say "PASS UNEXPECTED soft-default ($2): the known failure did not reproduce (report-only mode, HFS_NFS11_SOFT_REQUIRED=0)"; fi
	elif [ "$SOFT_REQUIRED" = 1 ]; then
		fail soft-default "$2"
	else
		say "FAIL KNOWN soft-default (finding NFS11-F2, report-only mode): $2"
	fi
}
SOFT_OPTS="vers=3,proto=tcp,port=$PORT,mountport=$PORT,mountproto=tcp,nolock,soft,timeo=30,retrans=2"
if port_taken "$PORT"; then
	soft_result fail "port $PORT still busy; not run"
elif ! "$BIN" init --dir "$RUN/volume-soft" --root-mode 0755 >"$RUN/init-soft.log" 2>&1 || ! start_server soft "$RUN/volume-soft"; then
	soft_result fail "volume or server start failed (see $RUN/init-soft.log, $RUN/server-soft.err)"
elif ! mount_ours "$SOFT_OPTS"; then
	soft_result fail "mount failed: $(tr '\n' ' ' <"$RUN/mount.err")"
else
	say "soft-default mount ($SOFT_OPTS)"
	[ "$KLOG" = yes ] && klog_mark
	t0
	if timeout 900 dd if="$RUN/payload" of="$MNT/soft-4mib.bin" bs=64k conv=fsync status=none 2>"$RUN/soft.err"; then
		ok=yes
	else
		ok=no
	fi
	secs=$(took soft-default)
	if [ "$KLOG" != yes ]; then
		soft_result fail "kernel log not readable, cannot rule out 'not responding' (dd ok: $ok, $secs)"
	elif not_responding >"$RUN/klog-soft.txt"; then
		soft_result fail "kernel logged $(wc -l <"$RUN/klog-soft.txt") 'not responding' line(s) (dd ok: $ok, $secs; $RUN/klog-soft.txt)"
	elif [ "$ok" = no ]; then
		soft_result fail "dd failed after $secs: $(tr '\n' ' ' <"$RUN/soft.err")"
	else
		soft_result pass "4 MiB with fsync in $secs, no 'not responding'"
	fi
fi
exit 0
