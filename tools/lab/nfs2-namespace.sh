#!/usr/bin/env bash
# NFS2 (task 555): namespace and attribute operations with a real Linux
# kernel NFSv3 client, on loopback only.
#
# It starts cmd/hfs-nfs1-dev on 127.0.0.1 on a high port with a new
# disposable volume, mounts it in a run-owned temporary directory, and runs
# mkdir, create, O_EXCL create, hard link, symlink, readlink, rename,
# remove, rmdir, a listing and rm -rf of a larger directory, chmod, utimes,
# truncate, statfs and NAME_MAX. Every step prints PASS or FAIL. It never
# touches any other mount: it mounts and unmounts only the mountpoint it
# created itself, and refuses to start if the port is taken or anything is
# mounted in its run directory.
#
# Every step must reach the server (task 655): the mount must be an NFS
# mount at the run's own mountpoint (stat -f and findmnt -T), all paths are
# absolute, the script works from its run directory, the mount's
# mountstats WRITE count must grow after the file write and fsync, and at
# the end each of MKDIR, CREATE, LINK, SYMLINK, RENAME, REMOVE, RMDIR and
# SETATTR must have grown. A step that ran anywhere else fails the run.
#
# Exit status: 0 every step passed (RESULT ALL STEPS PASS), 1 a step failed
# (RESULT FAIL) or setup failed (RESULT INCOMPLETE). The run directory is
# removed only on exit 0.
#
# The test mount is bounded and cannot hang: soft,timeo=30,retrans=2 and a
# timeout on every command that touches it.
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
# and umount). As root, the permission-error step is skipped (root bypasses
# it). Linux only. Environment:
#   HFS_NFS2_PORT     TCP port (default: a free port in 20000-29999)
#   HFS_NFS1_BIN      prebuilt hfs-nfs1-dev (default: go build from this repo)
#   HFS_NFS2_ENTRIES  files in the large directory (default 100; the 4 MiB
#                     dev budget answered NOSPC near 290 in the Go tests)
set -uo pipefail

REPO=$(cd "$(dirname "$0")/../.." && pwd)
# shellcheck source=nfs-guard.sh
. "$REPO/tools/lab/nfs-guard.sh" # private mount namespace, /var/tmp, watchdog (task 665)
SUDO=sudo
[ "$(id -u)" = 0 ] && SUDO=
RUN= MNT= SERVER_PID= FAILED=0 STAGE=setup

say() {
	printf '%s\n' "$*"
	nfs_guard_progress
}
pass() { say "PASS $1"; }
fail() { say "FAIL $1${2:+: $2}"; FAILED=1; }
die() { fail "$1" "${2:-}"; exit 1; }
# check NAME CMD...: one step; a failure is recorded and the run goes on.
check() {
	local name=$1
	shift
	if "$@" >>"$RUN/steps.log" 2>&1; then pass "$name"; else fail "$name" "see $RUN/steps.log"; fi
}
t() { timeout 60 "$@"; }

port_taken() {
	if command -v ss >/dev/null; then
		[ -n "$(ss -Htln "( sport = :$1 )" 2>/dev/null)" ] && return 0
	fi
	(exec 3<>"/dev/tcp/127.0.0.1/$1") 2>/dev/null && return 0
	return 1
}

# op_count OP: the mount's count of NFS operation OP (mountstats).
op_count() {
	awk -v m="$MNT" -v op="$1:" '$1 == "device" { keep = ($5 == m) } keep && $1 == op { print $2; exit }' /proc/self/mountstats
}

# on_mount PATH: PATH is absolute and lies on the NFS mount MNT.
on_mount() {
	local fstype target
	case "$1" in /*) ;; *) return 1 ;; esac
	fstype=$(stat -f -c %T "$1" 2>/dev/null)
	target=$(findmnt -n -o TARGET -T "$1" 2>/dev/null)
	[ "$fstype" = nfs ] && [ "$target" = "$MNT" ]
}

# grew OP BEFORE: OP's count on MNT grew since BEFORE.
grew() {
	local now
	now=$(op_count "$1")
	[ -n "$now" ] && [ "$now" -gt "${2:-0}" ]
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
			fail server-stop "did not stop within 10 s; killed"
		fi
	fi
	wait "$SERVER_PID" 2>/dev/null
	SERVER_PID=
	nfs_guard_server ""
}

cleanup() {
	local rc=$?
	trap - EXIT INT TERM
	if is_our_mount; then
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
	if [ "$STAGE" = done ] && [ "$FAILED" = 0 ] && [ "$rc" = 0 ]; then
		say "RESULT ALL STEPS PASS"
		code=0
	elif [ "$STAGE" = setup ]; then
		say "RESULT INCOMPLETE: setup failed before the namespace steps ran"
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

# --- preflight --------------------------------------------------------------
[ "$(uname -s)" = Linux ] || die preflight "Linux only"
command -v mount.nfs >/dev/null || [ -x /sbin/mount.nfs ] || [ -x /usr/sbin/mount.nfs ] || die preflight "mount.nfs missing (install nfs-common or nfs-utils)"
for c in findmnt timeout stat readlink truncate getconf awk; do command -v "$c" >/dev/null || die preflight "$c missing"; done
if [ -n "$SUDO" ]; then
	$SUDO -n true || die preflight "passwordless sudo (sudo -n) is needed for mount and umount"
fi
ENTRIES=${HFS_NFS2_ENTRIES:-100}
case "$ENTRIES" in '' | *[!0-9]*) die preflight "HFS_NFS2_ENTRIES must be a number" ;; esac
PORT=${HFS_NFS2_PORT:-}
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
RUN=$(nfs_guard_mktemp hfs-nfs2 2>&1) || { r=$RUN; RUN=; die preflight "run directory: $r"; }
MNT=$RUN/mnt
cd "$RUN" || die preflight "cd $RUN"
mkdir "$MNT" || die preflight "mkdir $MNT"
if findmnt -n -M "$MNT" >/dev/null 2>&1 || findmnt -rn -o TARGET | grep -q "^$RUN"; then
	MNT=
	die preflight "something is already mounted in $RUN; refusing"
fi
pass "preflight (port $PORT, run directory $RUN)"

BIN=${HFS_NFS1_BIN:-}
if [ -z "$BIN" ]; then
	BIN=$RUN/hfs-nfs1-dev
	(cd "$REPO" && go build -o "$BIN" ./cmd/hfs-nfs1-dev) >"$RUN/build.log" 2>&1 || die build "see $RUN/build.log"
fi
[ -x "$BIN" ] || die build "$BIN is not executable"
pass build
nfs_guard_watchdog_start "$RUN" "--dir $RUN/" 120 2>"$RUN/watchdog.err" || die preflight "$(cat "$RUN/watchdog.err")"
"$BIN" init --dir "$RUN/volume" --root-mode 0755 >"$RUN/init.log" 2>&1 || die volume-init "see $RUN/init.log"
"$BIN" serve --dir "$RUN/volume" --listen "127.0.0.1:$PORT" --disposable-validation >"$RUN/server.out" 2>"$RUN/server.err" &
SERVER_PID=$!
nfs_guard_server "$SERVER_PID"
for _ in $(seq 1 100); do
	grep -q '"listen"' "$RUN/server.out" 2>/dev/null && break
	kill -0 "$SERVER_PID" 2>/dev/null || die server-start "see $RUN/server.err"
	sleep 0.1
done
grep -q '"listen"' "$RUN/server.out" || die server-start "not listening after 10 s"
pass server-start
OPTS="vers=3,proto=tcp,port=$PORT,mountport=$PORT,mountproto=tcp,nolock,soft,timeo=30,retrans=2"
$SUDO timeout 30 mount -t nfs -o "$OPTS" 127.0.0.1:/ "$MNT" 2>"$RUN/mount.err" || die mount "$(tr '\n' ' ' <"$RUN/mount.err")"
is_our_mount || die mount "mountpoint does not show 127.0.0.1:/"
pass "mount ($OPTS)"
on_mount "$MNT" || die on-mount "$MNT is not on the NFS mount (stat -f: $(stat -f -c %T "$MNT" 2>/dev/null))"
pass on-mount
OPS="MKDIR CREATE LINK SYMLINK RENAME REMOVE RMDIR SETATTR"
declare -A BEFORE
for op in $OPS; do BEFORE[$op]=$(op_count "$op"); done
STAGE=steps

# --- namespace ----------------------------------------------------------------
M=$MNT
check mkdir t mkdir -p "$M/a/b/c"
WRITES=$(op_count WRITE)
check create-write t sh -c "printf hello >'$M/a/f' && sync '$M/a/f' && [ \"\$(cat '$M/a/f')\" = hello ]"
if grew WRITE "$WRITES"; then
	pass "write-reached-server (WRITE count $WRITES -> $(op_count WRITE))"
else
	fail write-reached-server "mountstats WRITE count ${WRITES:-?} -> $(op_count WRITE): the write did not reach the server"
fi
check exclusive-create t sh -c "set -C; : >'$M/a/x' && ! true >'$M/a/x'"
check hard-link t sh -c "ln '$M/a/f' '$M/a/b/g' && [ \"\$(stat -c %h '$M/a/f')\" = 2 ] && [ \"\$(stat -c %i '$M/a/f')\" = \"\$(stat -c %i '$M/a/b/g')\" ]"
check symlink-readlink t sh -c "ln -s '../f two' '$M/a/b/l' && [ \"\$(readlink '$M/a/b/l')\" = '../f two' ]"
check rename-across t sh -c "mv '$M/a/f' '$M/a/b/c/f2' && [ ! -e '$M/a/f' ] && [ \"\$(cat '$M/a/b/c/f2')\" = hello ]"
check rename-replace t sh -c "printf new >'$M/a/y' && mv '$M/a/y' '$M/a/b/c/f2' && [ \"\$(cat '$M/a/b/c/f2')\" = new ]"
check rmdir-nonempty-refused t sh -c "! rmdir '$M/a/b' 2>/dev/null && [ -d '$M/a/b' ]"
check remove t sh -c "rm '$M/a/b/g' '$M/a/b/l' && [ ! -e '$M/a/b/g' ] && [ ! -L '$M/a/b/l' ]"
check rmdir t sh -c "rm '$M/a/b/c/f2' && rmdir '$M/a/b/c' && [ ! -e '$M/a/b/c' ]"

# --- a larger directory: list, then rm -rf (READDIR resumes after removals) --
check large-dir-create timeout 900 sh -c "mkdir '$M/big' && i=0; while [ \$i -lt $ENTRIES ]; do : >\"$M/big/entry-\$i-with-a-longer-name\" || exit 1; i=\$((i+1)); done"
check large-dir-list timeout 120 sh -c "[ \"\$(ls -f '$M/big' | grep -c '^entry-')\" = $ENTRIES ] && [ \"\$(find '$M/big' -type f | wc -l)\" = $ENTRIES ]"
check large-dir-rm-rf timeout 900 sh -c "rm -rf '$M/big' && [ ! -e '$M/big' ]"

# --- attributes ----------------------------------------------------------------
F=$M/a/attr
check chmod t sh -c ": >'$F' && chmod 0640 '$F' && [ \"\$(stat -c %a '$F')\" = 640 ]"
check utimes t sh -c "touch -m -d '2001-02-03 04:05:06 UTC' '$F' && [ \"\$(stat -c %Y '$F')\" = 981173106 ]"
check truncate t sh -c "printf 0123456789 >'$F' && truncate -s 3 '$F' && [ \"\$(cat '$F')\" = 012 ] && truncate -s 8 '$F' && [ \"\$(stat -c %s '$F')\" = 8 ]"
check statfs t sh -c "[ \"\$(stat -f -c %l '$M')\" = 255 ] && [ \"\$(stat -f -c %b '$M')\" -gt 0 ]"
check name-max t sh -c "[ \"\$(getconf NAME_MAX '$M')\" = 255 ] && ! true >\"$M/\$(printf 'n%.0s' \$(seq 256))\" 2>/dev/null"
if [ "$(id -u)" = 0 ]; then
	say "SKIP permission-error (running as root)"
else
	check permission-error t sh -c "mkdir '$M/ro' && chmod 0555 '$M/ro' && ! true >'$M/ro/denied' 2>/dev/null && chmod 0755 '$M/ro'"
fi
# --- every namespace and attribute call reached the server --------------------
missing=
for op in $OPS; do grew "$op" "${BEFORE[$op]}" || missing="$missing $op(${BEFORE[$op]:-?}->$(op_count "$op"))"; done
if [ -z "$missing" ]; then pass ops-reached-server; else fail ops-reached-server "mountstats counts did not grow:$missing"; fi
STAGE=done
exit 0
