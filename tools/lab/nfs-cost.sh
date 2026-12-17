#!/usr/bin/env bash
# User-visible write and read cost over a real Linux kernel NFSv3 mount
# (task 065; method and results in docs/Performance.md, "Write cost must not
# grow with stored data").
#
# It serves fresh disposable volumes with cmd/hfs-nfs1-dev on 127.0.0.1 (a
# free high port, --logical-bytes 128 MiB so about 60 MiB fit), mounts each
# soft (timeo=600,retrans=2, as nfs11-budget.sh) and prints wall times:
#   write SIZE      per volume: a file of 64 KiB, 1 MiB or 4 MiB written with
#                   fsync, then N (default 20) times one 4 KiB pwrite plus
#                   fsync at a page-aligned offset inside it; mean, median
#                   and max ms per write plus commit (task 455's unit)
#   read STORED     64 reads of 64 KiB (O_DIRECT, after a remount, so no
#                   client cache) of a 4 MiB file, the shape of the e55
#                   review (10.2 s and 28.8 s before S2), with only that file
#                   stored and again after 14 more 4 MiB files (60 MiB
#                   stored); then the 4 MiB rewrite with fsync and the 4 KiB
#                   write plus commit at both points
# Reads and writes are timed separately.
#
# Task 665 (tools/lab/nfs-guard.sh), wired as in nfs11-budget.sh: after the
# preflight the script re-runs itself in a private mount namespace (sudo -n
# unshare, back to the caller's uid); the run directory and mount point are
# under HFS_NFS_RUN_BASE (default /var/tmp; only /var/tmp or /run). A
# watchdog stops this run's server (SIGTERM, then SIGQUIT for a goroutine
# dump) after HFS_NFS_WATCHDOG seconds (default 300) without progress, so a
# hung mount fails instead of blocking the host. docs/Test-automation.md,
# Local NFS runs.
#
# Only mountpoints it created are mounted and unmounted, with a plain umount
# (never forced: a failed umount stops the run and keeps the mount and the
# run directory for inspection). sudo -n is used only for the namespace,
# mount and umount. Linux only.
# Environment:
#   HFS_COST_BIN   prebuilt hfs-nfs1-dev (default: go build from this repo
#                  inside the namespace; build first under a memory cap and
#                  set this instead)
#   HFS_COST_N     4 KiB write plus commit operations per point (default 20)
# Exit status 0 when every step ran; the run directory is then removed.
set -uo pipefail

REPO=$(cd "$(dirname "$0")/../.." && pwd)
# shellcheck source=nfs-guard.sh
. "$REPO/tools/lab/nfs-guard.sh" # private mount namespace, /var/tmp, watchdog (task 665)
SUDO=sudo
[ "$(id -u)" = 0 ] && SUDO=
N=${HFS_COST_N:-20}
BUDGET=$((128 << 20))
RUN= MNT= SERVER_PID= FAILED=0

say() {
	printf '%s\n' "$*"
	nfs_guard_progress
}
die() { say "FAIL $*"; FAILED=1; exit 1; }
now() { date +%s.%N; }
secs() { awk -v a="$1" -v b="$(now)" 'BEGIN { printf "%.2f", b - a }'; }
load() { say "load: $(cut -d' ' -f1-3 /proc/loadavg)"; }

port_taken() { [ -n "$(ss -Htln "( sport = :$1 )" 2>/dev/null)" ]; }
is_our_mount() { [ -n "$MNT" ] && findmnt -n -M "$MNT" -o SOURCE 2>/dev/null | grep -qx '127.0.0.1:/'; }

# unmount_ours: plain umount only. On failure the run stops and keeps the
# mount and the run directory for inspection.
unmount_ours() {
	is_our_mount || return 0
	${SUDO:+$SUDO -n} timeout 60 umount "$MNT" && return 0
	MNT= # never touch it again; it stays for inspection
	die "umount failed; left mounted for inspection"
}

stop_server() {
	[ -n "$SERVER_PID" ] || return 0
	kill -TERM "$SERVER_PID" 2>/dev/null
	for _ in $(seq 1 100); do
		kill -0 "$SERVER_PID" 2>/dev/null || break
		sleep 0.1
	done
	kill -0 "$SERVER_PID" 2>/dev/null && kill -KILL "$SERVER_PID" 2>/dev/null && say "note: server killed after 10 s"
	wait "$SERVER_PID" 2>/dev/null
	SERVER_PID=
	nfs_guard_server ""
}

cleanup() {
	trap - EXIT INT TERM
	unmount_ours
	stop_server
	nfs_guard_watchdog_stop
	NFS_GUARD_DIR= # no progress file once the run directory goes
	if [ "$FAILED" = 0 ] && [ -n "$RUN" ] && ! is_our_mount; then
		rm -rf -- "$RUN"
		say "RESULT ALL STEPS RAN"
		exit 0
	fi
	say "RESULT FAIL; run directory kept: ${RUN:-none}"
	exit 1
}
trap cleanup EXIT
trap 'die interrupted' INT TERM

# serve_and_mount TAG: a fresh volume, its server and a soft mount.
serve_and_mount() {
	"$BIN" init --dir "$RUN/vol-$1" --root-mode 0755 >"$RUN/init-$1.log" 2>&1 || die "init $1"
	"$BIN" serve --dir "$RUN/vol-$1" --listen "127.0.0.1:$PORT" --disposable-validation --logical-bytes "$BUDGET" >"$RUN/server-$1.out" 2>"$RUN/server-$1.err" &
	SERVER_PID=$!
	nfs_guard_server "$SERVER_PID"
	for _ in $(seq 1 300); do
		grep -q '"listen"' "$RUN/server-$1.out" 2>/dev/null && break
		kill -0 "$SERVER_PID" 2>/dev/null || break
		sleep 0.1
	done
	grep -q '"listen"' "$RUN/server-$1.out" || die "server $1 did not start (see $RUN/server-$1.err)"
	mount_ours
}

mount_ours() {
	${SUDO:+$SUDO -n} timeout 30 mount -t nfs -o "$OPTS" 127.0.0.1:/ "$MNT" 2>"$RUN/mount.err" && is_our_mount || die "mount: $(tr '\n' ' ' <"$RUN/mount.err")"
}

# write_commits FILE SIZE: N times 4 KiB pwrite plus fsync; leaves mean,
# median and max ms per operation in $WC. Its die stops the whole run (the
# python3 child runs in $(...), the die does not).
write_commits() {
	WC=$(
		timeout 900 python3 -I -c '
import os, statistics, sys, time
path, size, n = sys.argv[1], int(sys.argv[2]), int(sys.argv[3])
fd = os.open(path, os.O_WRONLY)
page, ms = bytearray(4096), []
for i in range(n):
    page[0] = i & 255
    t = time.monotonic()
    os.pwrite(fd, page, (i * 4096) % size)
    os.fsync(fd)
    ms.append((time.monotonic() - t) * 1000)
os.close(fd)
print("mean %.1f ms, median %.1f ms, max %.1f ms over %d" % (statistics.mean(ms), statistics.median(ms), max(ms), n))
' "$1" "$2" "$N"
	) || die "write+commit on $1"
}

fill() { # fill FILE BYTES: written in 64 KiB pieces with fsync
	timeout 900 dd if=/dev/urandom of="$1" bs=64k count=$(($2 / 65536)) conv=fsync status=none || die "fill $1"
}

read_point() { # read_point LABEL: remount, then 64 x 64 KiB O_DIRECT reads
	unmount_ours
	mount_ours
	load
	local t
	t=$(now)
	timeout 900 dd if="$MNT/target" of=/dev/null bs=64k count=64 iflag=direct status=none || die "read $1"
	say "read $1: 64 x 64 KiB in $(secs "$t") s"
	t=$(now)
	fill "$MNT/target" $((4 << 20))
	say "rewrite $1: 4 MiB with fsync in $(secs "$t") s"
	write_commits "$MNT/target" $((4 << 20))
	say "write+commit $1: $WC"
	load
}

# --- preflight ---------------------------------------------------------------
[ "$(uname -s)" = Linux ] || die "Linux only"
command -v mount.nfs >/dev/null || [ -x /sbin/mount.nfs ] || [ -x /usr/sbin/mount.nfs ] || die "mount.nfs missing"
for t in findmnt timeout dd awk ss python3; do command -v "$t" >/dev/null || die "$t missing"; done
case "$N" in '' | *[!0-9]* | 0) die "HFS_COST_N must be a positive whole number" ;; esac
[ -n "$SUDO" ] && { $SUDO -n true || die "sudo -n is needed for the namespace, mount and umount"; }
for _ in $(seq 1 50); do
	p=$((20000 + RANDOM % 10000))
	port_taken "$p" || { PORT=$p; break; }
done
[ -n "${PORT:-}" ] || die "no free port"
nfs_guard_enter "$0" "$@" # from here on in a private mount namespace
RUN=$(nfs_guard_mktemp hfs-065-nfs 2>&1) || { r=$RUN; RUN=; die "run directory: $r"; }
MNT=$RUN/mnt
mkdir "$MNT" || die "mkdir $MNT"
if findmnt -rn -o TARGET | grep -q "^$RUN"; then
	MNT=
	die "something is already mounted in $RUN; refusing"
fi
OPTS="vers=3,proto=tcp,port=$PORT,mountport=$PORT,mountproto=tcp,nolock,soft,timeo=600,retrans=2"
BIN=${HFS_COST_BIN:-}
if [ -z "$BIN" ]; then
	BIN=$RUN/hfs-nfs1-dev
	(cd "$REPO" && go build -o "$BIN" ./cmd/hfs-nfs1-dev) >"$RUN/build.log" 2>&1 || die "build (see $RUN/build.log; or build first and set HFS_COST_BIN)"
fi
[ -x "$BIN" ] || die "$BIN is not executable"
nfs_guard_watchdog_start "$RUN" "--dir $RUN/" 300 2>"$RUN/watchdog.err" || die "watchdog: $(cat "$RUN/watchdog.err")"
say "run $RUN, port $PORT, mount $OPTS"

# --- writes: one fresh volume per file size ------------------------------------
for size in $((64 << 10)) $((1 << 20)) $((4 << 20)); do
	serve_and_mount "w$size"
	load
	t=$(now)
	fill "$MNT/target" "$size"
	took=$(secs "$t")
	write_commits "$MNT/target" "$size"
	say "write $((size >> 10)) KiB: file written in $took s; 4 KiB write+commit: $WC"
	load
	unmount_ours
	stop_server
done

# --- reads: 4 MiB stored, then 60 MiB stored ------------------------------------
serve_and_mount read
fill "$MNT/target" $((4 << 20))
read_point "4 MiB stored"
t=$(now)
for i in $(seq 1 14); do fill "$MNT/other$i" $((4 << 20)); done
say "fill: 14 x 4 MiB more with fsync in $(secs "$t") s"
read_point "60 MiB stored"
