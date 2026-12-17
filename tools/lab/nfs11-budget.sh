#!/usr/bin/env bash
# NFS11 (task e55) volume budget check with a real Linux kernel NFSv3 client.
#
# It starts cmd/hfs-nfs1-dev on 127.0.0.1 on a high port with a new
# disposable volume and the explicit default NFS budget (--logical-bytes
# 67108864, 64 MiB), mounts it in a run-owned temporary directory and checks:
#   first-byte      one byte stored first (D45-1: this alone used to make the
#                   next 4 MiB file fail on the 4 MiB budget)
#   write-4mib      a 4 MiB file (the G5 size) written with fsync
#   fill-63mib      a sparse file brings the logical total to about 63 MiB
#   over-budget     extending past 64 MiB fails (ENOSPC or EIO; never success)
#   restart         the server restarts and replays the volume
#   read-back       the 4 MiB file reads back identical after the restart
# Extra step (not in the result criterion):
#   mmap-ms-sync    python3 maps the 4 MiB file, rewrites it and msyncs it
#                   (MS_SYNC); prints the time it took. Skipped without python3.
#
# It never touches any other mount: it mounts and unmounts only the
# mountpoint it created itself. The mount is bounded (soft,timeo=30,retrans=2)
# and every command that touches it has a timeout. Writes are slow today
# (write cost grows with stored data and history: tasks f55, g55, i55), so
# the write timeouts are generous.
#
# Exit status: 0 every step passed; 1 a criterion step or setup failed;
# 2 the criterion passed but an extra step failed. The run directory is
# removed only on exit 0.
#
# Run as a normal user with passwordless sudo (sudo -n; used only for mount
# and umount), or as root. Linux only. Environment:
#   HFS_NFS11_PORT  TCP port (default: a free port in 20000-29999)
#   HFS_NFS11_BIN   prebuilt hfs-nfs1-dev (default: go build from this repo)
set -uo pipefail

REPO=$(cd "$(dirname "$0")/../.." && pwd)
SUDO=sudo
[ "$(id -u)" = 0 ] && SUDO=
RUN= MNT= SERVER_PID= FAILED=0 EXTRA_FAILED=0 DONE=0
BUDGET=67108864

say() { printf '%s\n' "$*"; }
pass() { say "PASS $1"; }
fail() { say "FAIL $1${2:+: $2}"; FAILED=1; }
die() { fail "$1" "${2:-}"; exit 1; }
extra_fail() { say "FAIL EXTRA $1${2:+: $2}"; EXTRA_FAILED=1; }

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
	return $rc
}

cleanup() {
	local rc=$?
	trap - EXIT INT TERM
	if is_our_mount; then
		if $SUDO timeout 20 umount "$MNT"; then
			pass "unmount"
		else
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
	exit "$code"
}
trap cleanup EXIT
trap 'fail interrupted; exit 1' INT TERM

start_server() {
	"$BIN" serve --dir "$RUN/volume" --listen "127.0.0.1:$PORT" --disposable-validation --logical-bytes "$BUDGET" >"$RUN/server-$1.out" 2>"$RUN/server-$1.err" &
	SERVER_PID=$!
	for _ in $(seq 1 300); do
		grep -q '"listen"' "$RUN/server-$1.out" 2>/dev/null && return 0
		kill -0 "$SERVER_PID" 2>/dev/null || return 1
		sleep 0.1
	done
	return 1
}

# --- preflight --------------------------------------------------------------
[ "$(uname -s)" = Linux ] || die preflight "Linux only"
command -v mount.nfs >/dev/null || [ -x /sbin/mount.nfs ] || [ -x /usr/sbin/mount.nfs ] || die preflight "mount.nfs missing (install nfs-common or nfs-utils)"
for t in findmnt timeout cmp dd sync; do command -v "$t" >/dev/null || die preflight "$t missing"; done
if [ -n "$SUDO" ]; then
	$SUDO -n true || die preflight "passwordless sudo (sudo -n) is needed for mount and umount"
fi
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
RUN=$(mktemp -d "${TMPDIR:-/tmp}/hfs-nfs11.XXXXXX") || die preflight "mktemp"
MNT=$RUN/mnt
mkdir "$MNT" || die preflight "mkdir $MNT"
if findmnt -n -M "$MNT" >/dev/null 2>&1 || findmnt -rn -o TARGET | grep -q "^$RUN"; then
	MNT=
	die preflight "something is already mounted in $RUN; refusing"
fi
pass "preflight (port $PORT, run directory $RUN)"

# --- build, init, start, mount ------------------------------------------------
BIN=${HFS_NFS11_BIN:-}
if [ -z "$BIN" ]; then
	BIN=$RUN/hfs-nfs1-dev
	(cd "$REPO" && go build -o "$BIN" ./cmd/hfs-nfs1-dev) >"$RUN/build.log" 2>&1 || die build "see $RUN/build.log (under sudo, go may be missing from PATH: build first and set HFS_NFS11_BIN)"
fi
[ -x "$BIN" ] || die build "$BIN is not executable"
pass build
"$BIN" init --dir "$RUN/volume" --root-mode 0755 >"$RUN/init.log" 2>&1 || die volume-init "see $RUN/init.log"
pass volume-init
start_server 1 || die server-start "see $RUN/server-1.err"
pass "server-start (--logical-bytes $BUDGET)"
dd if=/dev/urandom of="$RUN/payload" bs=64k count=64 status=none || die payload
OPTS="vers=3,proto=tcp,port=$PORT,mountport=$PORT,mountproto=tcp,nolock,soft,timeo=30,retrans=2"
if $SUDO timeout 30 mount -t nfs -o "$OPTS" 127.0.0.1:/ "$MNT" 2>"$RUN/mount.err"; then
	is_our_mount || die mount "mountpoint does not show 127.0.0.1:/"
	pass "mount ($OPTS)"
else
	die mount "$(tr '\n' ' ' <"$RUN/mount.err")"
fi

# --- budget steps -------------------------------------------------------------
if printf x | timeout 60 dd of="$MNT/first" conv=fsync status=none 2>"$RUN/first.err"; then pass first-byte; else die first-byte "$(cat "$RUN/first.err")"; fi
F=$MNT/g5-4mib.bin
start=$(date +%s)
if timeout 600 dd if="$RUN/payload" of="$F" bs=64k conv=fsync status=none 2>"$RUN/write.err"; then
	pass "write-4mib ($(($(date +%s) - start)) s)"
else
	die write-4mib "$(cat "$RUN/write.err")"
fi
# One byte at the end of a sparse file: 59 MiB logical, one WRITE.
if timeout 120 dd if=/dev/zero of="$MNT/fill" bs=1 count=1 seek=$((59 * 1024 * 1024 - 1)) conv=fsync status=none 2>"$RUN/fill.err"; then
	pass fill-63mib
else
	die fill-63mib "$(cat "$RUN/fill.err")"
fi
if timeout 120 dd if=/dev/zero of="$MNT/over" bs=1 count=1 seek=$((2 * 1024 * 1024)) conv=fsync status=none 2>"$RUN/over.err"; then
	fail over-budget "a write past the 64 MiB budget succeeded"
else
	pass "over-budget (refused: $(tr '\n' ' ' <"$RUN/over.err"))"
fi

# --- restart and read back ------------------------------------------------------
stop_server || say "note: server exit status $? (see $RUN/server-1.err)"
port_taken "$PORT" && die restart "port $PORT still busy after stop"
start_server 2 || die restart "see $RUN/server-2.err"
pass restart
if timeout 120 dd if="$F" of="$RUN/back" bs=64k iflag=direct status=none 2>"$RUN/read.err" && cmp -s "$RUN/payload" "$RUN/back"; then
	pass read-back
else
	die read-back "data differs or read failed: $(cat "$RUN/read.err")"
fi
DONE=1

# --- extra: mmap MS_SYNC on the 4 MiB file (G5 shape) ---------------------------
if command -v python3 >/dev/null; then
	start=$(date +%s)
	if timeout 600 python3 -I -c '
import mmap, os, sys
fd = os.open(sys.argv[1], os.O_RDWR)
m = mmap.mmap(fd, 4 << 20)
m[:] = bytes(reversed(m[:]))
m.flush()  # msync(MS_SYNC)
m.close(); os.close(fd)
' "$F" 2>"$RUN/mmap.err"; then
		pass "mmap-ms-sync ($(($(date +%s) - start)) s)"
	else
		extra_fail mmap-ms-sync "$(tr '\n' ' ' <"$RUN/mmap.err")"
	fi
else
	say "SKIP mmap-ms-sync (no python3)"
fi
exit 0
