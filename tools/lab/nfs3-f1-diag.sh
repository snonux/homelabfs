#!/usr/bin/env bash
# NFS3 (task 655): diagnostics for finding NFS1-F1.
#
# NFS1-F1: a Linux NFSv3 mount that lives across a restart of hfs-nfs1-dev
# serves reads afterwards, but its first umount fails with EBUSY.
#
# This script reproduces the NFS1 sequence on loopback (mount, write,
# fsync, read back, restart the server, read back) and then collects:
#   - the server's call and reply log (hfs-nfs1-dev serve --trace), with a
#     summary of calls that got no reply and of refused connections;
#   - /proc/self/mountstats for the mount and /proc/fs/nfsfs, at each phase;
#   - the caller's own processes holding the mount (fd, cwd, root, maps);
#   - umount retries for 30 s, one per second, with time, exit and message.
# Opt-in, with sudo beyond mount and umount:
#   HFS_NFS3_DIAG_KERNEL=1  rpcdebug (rpc, nfs) and sunrpc and nfs
#       tracepoints in a private trace instance, debugfs RPC task lists,
#       and a root scan of every process holding the mount. All of it is
#       switched off again on exit. No reboot, no module change.
#   HFS_NFS3_DIAG_KNFSD=1  the same sequence against the stock kernel NFS
#       server (knfsd), restarted with "rpc.nfsd 0" and "rpc.nfsd 8", on a
#       run-owned loopback export. Refused if nfs-server is already active
#       or anything is exported or configured in /etc/exports.
#
# Other settings:
#   HFS_NFS3_DIAG_REPEAT=N   run the hfs sequence N times (each its own run
#       directory) and print how often F1 appeared and each umount wait;
#       refused with HFS_NFS3_DIAG_KERNEL=1, whose tracing hides F1
#   HFS_NFS3_DIAG_SOCKETS=1  capture "ss -tanpi" and /proc/net/tcp{,6} rows
#       for the port after the restart and at the first failed umount
#   HFS_NFS3_DIAG_WAIT=N     seconds to wait before the first umount (0)
#   HFS_NFS3_DIAG_UMOUNT=helper|internal  umount through umount.nfs (the
#       default; it sends MOUNT UMNT first) or with "umount -i" (no helper,
#       no UMNT): tells a client-side reference from the UMNT path
#   HFS_NFS3_DIAG_STOP=clean|killed  how the restart stops the server.
#       clean (default): SIGTERM, the server's clean shutdown (in-flight
#       replies, FIN, then the listener). killed: SIGKILL to the script's
#       own disposable server only, by its PID (checked against
#       /proc/PID/cmdline naming this run's volume), never by name; no
#       clean shutdown runs. Works with REPEAT and with the hard mode.
#   HFS_NFS1_REMOUNT_BEFORE_RESTART=1  variant B of nfs1-gonogo.sh (control)
#   HFS_NFS1_PORT, HFS_NFS1_BIN  as in nfs1-gonogo.sh
#   HFS_NFS3_DIAG_MOUNT=soft|hard  soft (default) is for the laptop. "hard"
#       is FOR rocky.lan ONLY: the script refuses it on any other host.
#
# Task 665 (tools/lab/nfs-guard.sh): after the preflight the script re-runs
# itself in a private mount namespace (sudo -n unshare, back to the caller's
# uid); the run directory and mount point are under HFS_NFS_RUN_BASE
# (default /var/tmp; only /var/tmp or /run), never under /home or TMPDIR. A
# watchdog stops this run's server (SIGTERM, then SIGQUIT for a goroutine
# dump) after HFS_NFS_WATCHDOG seconds without progress, so a hung mount
# fails instead of blocking the host. docs/Test-automation.md, Local NFS runs.
#
# Every run proves its I/O reached the server: the file path is absolute and
# on the NFS mount (stat -f type nfs, findmnt -T), and the mount's WRITE and
# READ counts in /proc/self/mountstats grow. After the umount it mounts
# again and compares the data (no loss in a run that showed EBUSY).
# Gate G8: after a clean stop, the umount must work at the first try; only
# after a killed server may a plain umount be retried for up to 15 s. Each
# wait is printed with that classification.
#
# Mount options: soft,timeo=30,retrans=2 on loopback, so a dead server
# cannot leave a stuck mount. Every command that touches the mount has a
# timeout. It mounts and unmounts only the mountpoint it created; it refuses
# if the port is taken or anything is mounted in its run directory. The run
# directory is always kept: it is the evidence. Exit: 0 F1 not reproduced,
# 2 F1 reproduced (an umount failed at least once), 1 the run did not get
# that far or lost data, 3 cleanup left the mount or a debug setting behind.
set -uo pipefail

REPO=$(cd "$(dirname "$0")/../.." && pwd)
# shellcheck source=nfs-guard.sh
. "$REPO/tools/lab/nfs-guard.sh" # private mount namespace, /var/tmp, watchdog (task 665)
SELF=$(cd "$(dirname "$0")" && pwd)/$(basename "$0")
SUDO=sudo
[ "$(id -u)" = 0 ] && SUDO=
RUN= MNT= SERVER_PID= KMNT= KEXPORT= KNFSD_STARTED=0
TRACE_INST= RPCDEBUG_SET=0 CLEANUP_FAILED=0 RESULT_CODE=1
MODE=${HFS_NFS3_DIAG_MOUNT:-soft}
KERNEL=${HFS_NFS3_DIAG_KERNEL:-0}
KNFSD=${HFS_NFS3_DIAG_KNFSD:-0}
WAIT=${HFS_NFS3_DIAG_WAIT:-0}
UMOUNT_KIND=${HFS_NFS3_DIAG_UMOUNT:-helper}
REPEAT=${HFS_NFS3_DIAG_REPEAT:-1}
SOCKETS=${HFS_NFS3_DIAG_SOCKETS:-0}
STOP=${HFS_NFS3_DIAG_STOP:-clean}
G8_ALLOWANCE=15

say() {
	printf '%s %s\n' "$(date +%T.%N | cut -c1-12)" "$*"
	nfs_guard_progress
}
die() { say "FAIL $1${2:+: $2}"; exit 1; }

port_taken() {
	if command -v ss >/dev/null; then
		[ -n "$(ss -Htln "( sport = :$1 )" 2>/dev/null)" ] && return 0
	fi
	(exec 3<>"/dev/tcp/127.0.0.1/$1") 2>/dev/null && return 0
	return 1
}

# mounted_from DIR SOURCE succeeds only if DIR is mounted from SOURCE.
mounted_from() {
	[ -n "$1" ] || return 1
	findmnt -n -M "$1" -o SOURCE 2>/dev/null | grep -qxF "$2"
}

# --- evidence -----------------------------------------------------------------

# snapshot PHASE DIR: mountstats and nfsfs state of the mount at DIR.
snapshot() {
	# Every variable is local: bash locals are dynamically scoped, and an
	# unscoped loop variable here once overwrote sequence's file path.
	local out=$RUN/snap-$1 f
	mkdir -p "$out"
	awk -v m="$2" '$1 == "device" { keep = ($5 == m) } keep' /proc/self/mountstats >"$out/mountstats" 2>&1
	for f in servers volumes; do cat "/proc/fs/nfsfs/$f" >"$out/nfsfs-$f" 2>&1; done
	findmnt -n -M "$2" -o TARGET,SOURCE,FSTYPE,OPTIONS >"$out/findmnt" 2>&1
	grep -F " $2 " /proc/self/mountinfo >"$out/mountinfo" 2>&1
	if [ "$KERNEL" = 1 ]; then
		$SUDO sh -c 'for f in /sys/kernel/debug/sunrpc/rpc_clnt/*/tasks; do echo "== $f"; cat "$f"; done' >"$out/rpc-tasks" 2>&1
		$SUDO sh -c 'for f in /sys/kernel/debug/sunrpc/rpc_xprt/*/info; do echo "== $f"; cat "$f"; done' >"$out/rpc-xprt" 2>&1
	fi
	[ "$SOCKETS" = 1 ] && sockets "$out"
	say "snapshot $1 -> $out"
}

# sockets OUT: TCP state of every socket on the server port.
sockets() {
	local out=$1 hex
	hex=$(printf ':%04X ' "$PORT")
	ss -tanpi "( sport = :$PORT or dport = :$PORT )" >"$out/ss-tanpi" 2>&1
	{ head -n 1 /proc/net/tcp; grep -F "$hex" /proc/net/tcp; grep -hF "$hex" /proc/net/tcp6 2>/dev/null; } >"$out/proc-net-tcp" 2>&1
}

# op_count DIR OP: the mount's count of NFS operation OP (mountstats).
op_count() {
	awk -v m="$1" -v op="$2:" '$1 == "device" { keep = ($5 == m) } keep && $1 == op { print $2; exit }' /proc/self/mountstats
}

# assert_on_mount DIR FILE: FILE is absolute and its directory is the NFS
# mount at DIR, so a write cannot land anywhere else.
assert_on_mount() {
	local d=$1 f=$2 fstype target
	case "$f" in /*) ;; *) die on-mount "$f is not an absolute path" ;; esac
	fstype=$(stat -f -c %T "$(dirname "$f")" 2>/dev/null)
	target=$(findmnt -n -o TARGET -T "$(dirname "$f")" 2>/dev/null)
	[ "$fstype" = nfs ] && [ "$target" = "$d" ] || die on-mount "$f is not on the NFS mount $d (type ${fstype:-?}, mount ${target:-?})"
}

# assert_grew DIR OP BEFORE LABEL: OP's count on DIR grew since BEFORE.
assert_grew() {
	local now
	now=$(op_count "$1" "$2")
	[ -n "$now" ] && [ "$now" -gt "${3:-0}" ] || die "$4" "mountstats $2 count ${3:-?} -> ${now:-?}: the I/O did not reach the server"
	say "PASS $4 ($2 count ${3:-0} -> $now)"
}

# holders DIR OUT: processes holding DIR, own processes always, all with
# HFS_NFS3_DIAG_KERNEL=1. Answers question (a): does the test hold it?
holders() {
	local d=$1 out=$2
	{
		echo "== own processes: fd, cwd, root, exe under $d"
		find /proc/[0-9]*/fd /proc/[0-9]*/cwd /proc/[0-9]*/root /proc/[0-9]*/exe -maxdepth 1 -lname "$d*" -printf '%p -> %l\n' 2>/dev/null
		echo "== own processes: memory maps under $d"
		grep -lF "$d" /proc/[0-9]*/maps 2>/dev/null
		echo "== fuser -vm"
		fuser -vm "$d" 2>&1
	} >"$out" 2>&1
	if [ "$KERNEL" = 1 ]; then
		{
			echo "== root: fd, cwd, root, exe under $d"
			$SUDO find /proc/[0-9]*/fd /proc/[0-9]*/cwd /proc/[0-9]*/root /proc/[0-9]*/exe -maxdepth 1 -lname "$d*" -printf '%p -> %l\n' 2>/dev/null
			echo "== root: memory maps under $d"
			$SUDO sh -c 'grep -lF "$1" /proc/[0-9]*/maps' sh "$d" 2>/dev/null
			echo "== root: fuser -vm"
			$SUDO fuser -vm "$d" 2>&1
		} >>"$out" 2>&1
	fi
}

kernel_debug_on() {
	[ "$KERNEL" = 1 ] || return 0
	if command -v rpcdebug >/dev/null; then
		$SUDO rpcdebug -m rpc -s call xprt trans >/dev/null 2>&1 && $SUDO rpcdebug -m nfs -s mount client vfs >/dev/null 2>&1 && RPCDEBUG_SET=1
		say "rpcdebug: $([ "$RPCDEBUG_SET" = 1 ] && echo on || echo 'not available')"
	else
		say "rpcdebug: not installed"
	fi
	local t=/sys/kernel/tracing
	$SUDO test -d $t/instances || t=/sys/kernel/debug/tracing
	if $SUDO test -d $t/instances; then
		TRACE_INST=$t/instances/hfs-nfs3-diag-$$
		if $SUDO mkdir "$TRACE_INST" 2>/dev/null; then
			$SUDO sh -c 'echo 8192 >"$1/buffer_size_kb"; for e in sunrpc nfs; do [ -e "$1/events/$e/enable" ] && echo 1 >"$1/events/$e/enable"; done; echo 1 >"$1/tracing_on"' sh "$TRACE_INST" 2>/dev/null
			say "tracepoints: sunrpc and nfs in private instance $TRACE_INST"
		else
			TRACE_INST=
			say "tracepoints: not available"
		fi
	fi
	date +%s >"$RUN/kernel-debug-start"
}

kernel_debug_collect() {
	[ "$KERNEL" = 1 ] || return 0
	if [ -n "$TRACE_INST" ]; then
		$SUDO cat "$TRACE_INST/trace" >"$RUN/tracepoints.txt" 2>&1
	fi
	if command -v journalctl >/dev/null; then
		$SUDO journalctl -k --no-pager --since "@$(cat "$RUN/kernel-debug-start")" >"$RUN/kernel-log.txt" 2>&1
	else
		$SUDO dmesg >"$RUN/kernel-log.txt" 2>&1
	fi
}

kernel_debug_off() {
	if [ "$RPCDEBUG_SET" = 1 ]; then
		$SUDO rpcdebug -m rpc -c all >/dev/null 2>&1 && $SUDO rpcdebug -m nfs -c all >/dev/null 2>&1 || { say "FAIL cleanup: rpcdebug flags not cleared"; CLEANUP_FAILED=1; }
		RPCDEBUG_SET=0
	fi
	if [ -n "$TRACE_INST" ]; then
		$SUDO sh -c 'echo 0 >"$1/tracing_on"; for e in sunrpc nfs; do [ -e "$1/events/$e/enable" ] && echo 0 >"$1/events/$e/enable"; done' sh "$TRACE_INST" 2>/dev/null
		$SUDO rmdir "$TRACE_INST" 2>/dev/null || { say "FAIL cleanup: trace instance $TRACE_INST not removed"; CLEANUP_FAILED=1; }
		TRACE_INST=
	fi
}

# trace_summary: calls without a reply, refused connections, per connection.
trace_summary() {
	[ -s "$RUN/trace.jsonl" ] || { say "trace: empty"; return 0; }
	command -v python3 >/dev/null || { say "trace: python3 missing, see $RUN/trace.jsonl"; return 0; }
	python3 -I - "$RUN/trace.jsonl" >"$RUN/trace-summary.txt" 2>&1 <<'PY'
import json, sys
calls, answered, events = {}, set(), {}
for line in open(sys.argv[1]):
    e = json.loads(line)
    ev = e["ev"]
    events[ev] = events.get(ev, 0) + 1
    if ev == "call":
        calls[(e["conn"], e.get("xid", 0))] = e
    elif ev in ("reply", "noreply"):
        answered.add((e["conn"], e.get("xid", 0)))
    if ev in ("refused", "open", "close", "noreply"):
        print(e["t"], ev, "conn", e["conn"], e.get("peer", ""), e.get("err", ""))
missing = [c for k, c in calls.items() if k not in answered]
print("events:", events)
print("calls without a reply line:", len(missing))
for c in missing:
    print("  ", c["t"], "conn", c["conn"], "xid", c.get("xid"), "prog", c.get("prog"), "proc", c.get("proc"))
PY
	say "trace summary -> $RUN/trace-summary.txt"
	sed 's/^/    /' "$RUN/trace-summary.txt" | tail -n 25
}

# --- server and mount -----------------------------------------------------------

start_server() {
	"$BIN" serve --dir "$RUN/volume" --listen "127.0.0.1:$PORT" --disposable-validation --trace "$RUN/trace.jsonl" >"$RUN/server-$1.out" 2>"$RUN/server-$1.err" &
	SERVER_PID=$!
	nfs_guard_server "$SERVER_PID"
	for _ in $(seq 1 100); do
		grep -q '"listen"' "$RUN/server-$1.out" 2>/dev/null && return 0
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
		kill -0 "$SERVER_PID" 2>/dev/null && { kill -KILL "$SERVER_PID" 2>/dev/null; say "note: server killed after 10 s"; }
	fi
	wait "$SERVER_PID" 2>/dev/null
	SERVER_PID=
	nfs_guard_server ""
}

# unmount_once DIR: one plain umount, never forced.
unmount_once() {
	if [ "$UMOUNT_KIND" = internal ]; then
		$SUDO timeout -k 5 20 umount -i "$1"
	else
		$SUDO timeout -k 5 20 umount "$1"
	fi
}

# umount_retries DIR SOURCE LABEL: plain umount once per second for 30 s,
# never forced. Returns 0 if the first attempt worked, 2 if a later one
# did, 1 if none. UMOUNT_WAIT is the wait in seconds ("none" on failure);
# gate G8 allows up to G8_ALLOWANCE seconds.
umount_retries() {
	local d=$1 src=$2 label=$3 start now n=0 first_fail=
	start=$(date +%s.%N)
	UMOUNT_WAIT=none
	while :; do
		n=$((n + 1))
		if unmount_once "$d" 2>"$RUN/$label-umount-$n.err"; then
			now=$(date +%s.%N)
			UMOUNT_WAIT=$(awk -v a="$start" -v b="$now" 'BEGIN{printf "%.1f", b-a}')
			say "$label: umount attempt $n succeeded after $UMOUNT_WAIT s ($(g8_class "$UMOUNT_WAIT" "$n"))"
			[ "$n" = 1 ] && return 0
			return 2
		fi
		say "$label: umount attempt $n failed: $(tr '\n' ' ' <"$RUN/$label-umount-$n.err")"
		if [ -z "$first_fail" ]; then
			first_fail=1
			holders "$d" "$RUN/$label-holders-at-first-failure.txt"
			snapshot "$label-first-umount-failure" "$d"
		fi
		mounted_from "$d" "$src" || { say "$label: no longer mounted"; return 2; }
		now=$(date +%s)
		[ "$(awk -v a="$start" -v b="$now" 'BEGIN{print (b-a >= 30)}')" = 1 ] && break
		sleep 1
	done
	say "$label: umount still failing after 30 s (G8: FAIL, over $G8_ALLOWANCE s)"
	holders "$d" "$RUN/$label-holders-after-30s.txt"
	snapshot "$label-after-30s" "$d"
	return 1
}

# g8_class SECONDS ATTEMPT: the G8 verdict for a successful umount. The
# first attempt always passes. After a clean stop a retry fails G8 (a clean
# stop must unmount at the first try); after a killed server it is within
# or over the G8_ALLOWANCE.
g8_class() {
	if [ "$2" = 1 ]; then
		printf 'G8: first try'
	elif [ "$STOP" = clean ]; then
		printf 'G8: FAIL, a clean stop must unmount at the first try'
	else
		awk -v w="$1" -v a="$G8_ALLOWANCE" 'BEGIN{ if (w <= a) printf "G8: within the %d s allowance (killed server)", a; else printf "G8: FAIL, over %d s", a }'
	fi
}

cleanup() {
	local rc=$?
	trap - EXIT INT TERM
	local pair
	for pair in "$MNT|127.0.0.1:/" "$KMNT|127.0.0.1:$KEXPORT"; do
		local d=${pair%%|*} src=${pair#*|}
		mounted_from "$d" "$src" || continue
		# A hard mount drains only against a running server.
		[ "$d" = "$MNT" ] && [ "$MODE" = hard ] && [ -z "$SERVER_PID" ] && start_server cleanup
		if ! unmount_once "$d"; then
			say "cleanup: normal umount of $d failed; forced lazy unmount"
			$SUDO timeout -k 5 20 umount -f -l "$d"
		fi
		mounted_from "$d" "$src" && { say "FAIL cleanup: $d is still mounted"; CLEANUP_FAILED=1; }
	done
	stop_server
	if [ -n "$KEXPORT" ]; then
		$SUDO exportfs -u "127.0.0.1:$KEXPORT" 2>/dev/null
		if [ "$KNFSD_STARTED" = 1 ]; then
			$SUDO systemctl stop nfs-server || { say "FAIL cleanup: nfs-server not stopped"; CLEANUP_FAILED=1; }
		fi
	fi
	kernel_debug_off
	[ -n "$RUN" ] && say "evidence kept in $RUN"
	if [ "$CLEANUP_FAILED" = 1 ]; then
		say "RESULT CLEANUP FAILED (exit 3)"
		nfs_guard_watchdog_stop
		exit 3
	fi
	if [ "$rc" != 0 ]; then
		if [ "$RESULT_CODE" = 1 ]; then
			say "RESULT INCOMPLETE: the run stopped before the umount step"
		else
			say "note: the knfsd comparison did not complete (see FAIL above)"
		fi
	fi
	nfs_guard_watchdog_stop
	exit "$RESULT_CODE"
}
trap cleanup EXIT
trap 'say "FAIL interrupted"; exit 1' INT TERM

# --- repeat mode -----------------------------------------------------------------
case "$REPEAT" in '' | *[!0-9]* | 0) die preflight "HFS_NFS3_DIAG_REPEAT must be a positive whole number" ;; esac
case "$SOCKETS" in 0 | 1) ;; *) die preflight "HFS_NFS3_DIAG_SOCKETS must be 0 or 1" ;; esac
case "$STOP" in clean | killed) ;; *) die preflight "HFS_NFS3_DIAG_STOP must be clean or killed" ;; esac
if [ "$REPEAT" -gt 1 ]; then
	trap - EXIT
	[ "$KERNEL" = 1 ] && { say "FAIL preflight: HFS_NFS3_DIAG_REPEAT is refused with HFS_NFS3_DIAG_KERNEL=1 (the tracing hides F1)"; exit 1; }
	[ "$KNFSD" = 1 ] && { say "FAIL preflight: HFS_NFS3_DIAG_REPEAT is refused with HFS_NFS3_DIAG_KNFSD=1"; exit 1; }
	LOG=$(mktemp "${TMPDIR:-/tmp}/hfs-nfs3-repeat.XXXXXX") || exit 1
	n0=0 n2=0 n1=0 n3=0 over=0 waits=
	for i in $(seq 1 "$REPEAT"); do
		say "=== run $i of $REPEAT"
		HFS_NFS3_DIAG_REPEAT=1 bash "$SELF" 2>&1 | tee "$LOG.$i" | sed "s/^/[$i] /"
		code=${PIPESTATUS[0]}
		w=$(sed -n 's/.*hfs: umount attempt [0-9]* succeeded after \([0-9.]*\) s.*/\1/p' "$LOG.$i" | head -n 1)
		grep -q 'G8: FAIL' "$LOG.$i" && over=$((over + 1))
		waits="$waits ${w:-none}"
		case "$code" in 0) n0=$((n0 + 1)) ;; 2) n2=$((n2 + 1)) ;; 3) n3=$((n3 + 1)) ;; *) n1=$((n1 + 1)) ;; esac
		rm -f "$LOG.$i"
	done
	rm -f "$LOG"
	say "REPEAT SUMMARY: $REPEAT runs: F1 not reproduced $n0, F1 reproduced $n2, incomplete or data lost $n1, cleanup failed $n3"
	say "REPEAT SUMMARY: server stop: $STOP; umount waits (s):$waits; G8 failures: $over"
	[ $((n1 + n3)) -gt 0 ] && exit 1
	[ "$n2" -gt 0 ] && exit 2
	exit 0
fi

# --- preflight ------------------------------------------------------------------
[ "$(uname -s)" = Linux ] || die preflight "Linux only"
case "$MODE" in
soft) ;;
hard)
	# The hard-mount run belongs to rocky.lan (NFS8 guest); never the laptop.
	[ "$(uname -n)" = rocky.lan ] || die preflight "HFS_NFS3_DIAG_MOUNT=hard runs on rocky.lan only, not on $(uname -n)"
	;;
*) die preflight "HFS_NFS3_DIAG_MOUNT must be soft or hard" ;;
esac
case "$UMOUNT_KIND" in helper | internal) ;; *) die preflight "HFS_NFS3_DIAG_UMOUNT must be helper or internal" ;; esac
case "$WAIT" in '' | *[!0-9]*) die preflight "HFS_NFS3_DIAG_WAIT must be whole seconds" ;; esac
for v in "$KERNEL" "$KNFSD" "${HFS_NFS1_REMOUNT_BEFORE_RESTART:-0}"; do
	case "$v" in 0 | 1) ;; *) die preflight "HFS_NFS3_DIAG_KERNEL, HFS_NFS3_DIAG_KNFSD and HFS_NFS1_REMOUNT_BEFORE_RESTART must be 0 or 1" ;; esac
done
command -v mount.nfs >/dev/null || [ -x /sbin/mount.nfs ] || [ -x /usr/sbin/mount.nfs ] || die preflight "mount.nfs missing (install nfs-utils)"
for t in findmnt timeout cmp dd sync awk fuser stat; do command -v "$t" >/dev/null || die preflight "$t missing"; done
if [ -n "$SUDO" ]; then
	$SUDO -n true || die preflight "passwordless sudo (sudo -n) is needed"
fi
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
if [ "$KNFSD" = 1 ]; then
	command -v exportfs >/dev/null && command -v rpc.nfsd >/dev/null || die preflight "knfsd comparison needs exportfs and rpc.nfsd"
	systemctl is-active --quiet nfs-server && die preflight "nfs-server is already active; refusing to touch it"
	[ -n "$($SUDO exportfs -s 2>/dev/null)" ] && die preflight "something is exported; refusing"
	grep -qv '^[[:space:]]*\(#\|$\)' /etc/exports 2>/dev/null && die preflight "/etc/exports is not empty; refusing"
	compgen -G '/etc/exports.d/*.exports' >/dev/null && die preflight "/etc/exports.d has exports; refusing"
	port_taken 2049 && die preflight "port 2049 is in use; refusing"
fi
nfs_guard_enter "$0" "$@" # from here on in a private mount namespace
RUN=$(nfs_guard_mktemp hfs-nfs3-diag 2>&1) || { r=$RUN; RUN=; die preflight "run directory: $r"; }
cd "$RUN" || die preflight "cd $RUN" # a stray relative path stays in the run directory
MNT=$RUN/mnt
mkdir "$MNT" || die preflight "mkdir $MNT"
findmnt -rn -o TARGET | grep -q "^$RUN" && { MNT=; die preflight "something is already mounted in $RUN; refusing"; }
{
	uname -a
	cat /etc/os-release 2>/dev/null | grep -E '^(NAME|VERSION)='
	rpm -q nfs-utils 2>/dev/null || dpkg -s nfs-common 2>/dev/null | grep -E '^Version'
	echo "mode=$MODE umount=$UMOUNT_KIND wait=$WAIT kernel=$KERNEL knfsd=$KNFSD variant_b=${HFS_NFS1_REMOUNT_BEFORE_RESTART:-0} port=$PORT"
	git -C "$REPO" rev-parse HEAD 2>/dev/null
} >"$RUN/environment.txt" 2>&1
say "PASS preflight (port $PORT, run directory $RUN, mount $MODE, server stop: $STOP)"

BIN=${HFS_NFS1_BIN:-}
if [ -z "$BIN" ]; then
	BIN=$RUN/hfs-nfs1-dev
	(cd "$REPO" && go build -o "$BIN" ./cmd/hfs-nfs1-dev) >"$RUN/build.log" 2>&1 || die build "see $RUN/build.log (build first and set HFS_NFS1_BIN)"
fi
[ -x "$BIN" ] || die build "$BIN is not executable"
case "$("$BIN" serve --help 2>&1)" in *-trace*) ;; *) die build "$BIN has no --trace flag; rebuild from this branch" ;; esac
nfs_guard_watchdog_start "$RUN" "--dir $RUN/" 120 2>"$RUN/watchdog.err" || die preflight "$(cat "$RUN/watchdog.err")"
"$BIN" init --dir "$RUN/volume" --root-mode 0755 >"$RUN/init.log" 2>&1 || die volume-init "see $RUN/init.log"
dd if=/dev/urandom of="$RUN/payload" bs=64k count=4 status=none || die payload
kernel_debug_on

# --- the NFS1 sequence against hfs-nfs1-dev ---------------------------------------
# sequence LABEL MOUNTPOINT SOURCE OPTS RESTART_FUNCTION
sequence() {
	local label=$1 d=$2 src=$3 opts=$4 restart=$5 f rc writes reads
	f=$d/f1-diag.bin
	$SUDO timeout -k 5 30 mount -t nfs -o "$opts" "$src" "$d" 2>"$RUN/$label-mount.err" || die "$label-mount" "$(cat "$RUN/$label-mount.err")"
	mounted_from "$d" "$src" || die "$label-mount" "$d does not show $src"
	say "PASS $label mount ($opts)"
	snapshot "$label-1-mounted" "$d"
	assert_on_mount "$d" "$f"
	writes=$(op_count "$d" WRITE) reads=$(op_count "$d" READ)
	timeout -k 5 60 dd if="$RUN/payload" of="$f" bs=64k status=none || die "$label-write"
	timeout -k 5 60 sync "$f" || die "$label-fsync"
	assert_grew "$d" WRITE "$writes" "$label-write-reached-server"
	timeout -k 5 60 dd if="$f" of="$RUN/$label-back-1" bs=64k iflag=direct status=none && cmp -s "$RUN/payload" "$RUN/$label-back-1" || die "$label-read-back"
	assert_grew "$d" READ "$reads" "$label-read-reached-server"
	say "PASS $label write, fsync, read-back"
	if [ "${HFS_NFS1_REMOUNT_BEFORE_RESTART:-0}" = 1 ]; then
		unmount_once "$d" && $SUDO timeout -k 5 30 mount -t nfs -o "$opts" "$src" "$d" || die "$label-remount-before-restart"
		say "PASS $label remount before the restart (variant B)"
	fi
	snapshot "$label-2-before-restart" "$d"
	$restart || die "$label-restart"
	say "PASS $label restart"
	snapshot "$label-3-after-restart" "$d"
	assert_on_mount "$d" "$f"
	reads=$(op_count "$d" READ)
	timeout -k 5 60 dd if="$f" of="$RUN/$label-back-2" bs=64k iflag=direct status=none && cmp -s "$RUN/payload" "$RUN/$label-back-2" || die "$label-read-back-after-restart"
	assert_grew "$d" READ "$reads" "$label-read-after-restart-reached-server"
	say "PASS $label read-back-after-restart"
	snapshot "$label-4-after-read" "$d"
	holders "$d" "$RUN/$label-holders-before-umount.txt"
	if [ "$WAIT" -gt 0 ]; then
		say "$label: waiting $WAIT s before the first umount"
		sleep "$WAIT"
		snapshot "$label-5-after-wait" "$d"
	fi
	umount_retries "$d" "$src" "$label"
	rc=$?
	[ "$rc" = 1 ] && return 1
	verify_fresh_mount "$label" "$d" "$src" "$opts" "$f"
	return "$rc"
}

# verify_fresh_mount LABEL DIR SOURCE OPTS FILE: after the umount, a fresh
# mount reads the same bytes from the server (no data lost to the EBUSY).
verify_fresh_mount() {
	local label=$1 d=$2 src=$3 opts=$4 f=$5 reads
	$SUDO timeout -k 5 30 mount -t nfs -o "$opts" "$src" "$d" 2>"$RUN/$label-remount.err" || die "$label-fresh-mount" "$(cat "$RUN/$label-remount.err")"
	assert_on_mount "$d" "$f"
	reads=$(op_count "$d" READ)
	timeout -k 5 60 dd if="$f" of="$RUN/$label-back-3" bs=64k iflag=direct status=none && cmp -s "$RUN/payload" "$RUN/$label-back-3" || die "$label-data-after-fresh-mount" "DATA DIFFERS OR UNREADABLE after umount and a fresh mount"
	assert_grew "$d" READ "$reads" "$label-fresh-read-reached-server"
	say "PASS $label data intact after umount and a fresh mount"
	unmount_once "$d" 2>"$RUN/$label-final-umount.err" || say "note: $label final umount failed: $(tr '\n' ' ' <"$RUN/$label-final-umount.err") (cleanup retries)"
}

# kill_server: SIGKILL to this run's own server, by PID, after checking
# that the PID still is that server (its command line names this run's
# volume). No clean shutdown runs. Never by name.
kill_server() {
	[ -n "$SERVER_PID" ] || return 1
	tr '\0' ' ' <"/proc/$SERVER_PID/cmdline" 2>/dev/null | grep -qF -- "--dir $RUN/volume " || { say "FAIL kill: PID $SERVER_PID is not this run's server"; return 1; }
	kill -KILL "$SERVER_PID" || return 1
	wait "$SERVER_PID" 2>/dev/null
	SERVER_PID=
	nfs_guard_server ""
	say "server killed with SIGKILL (no clean shutdown)"
}

restart_hfs() {
	if [ "$STOP" = killed ]; then kill_server || return 1; else stop_server; fi
	port_taken "$PORT" && return 1
	start_server 2
}

restart_knfsd() {
	$SUDO rpc.nfsd 0 && sleep 1 && $SUDO rpc.nfsd 8
}

OPTS="vers=3,proto=tcp,port=$PORT,mountport=$PORT,mountproto=tcp,nolock,$MODE,timeo=30,retrans=2"
[ "$MODE" = hard ] && OPTS="vers=3,proto=tcp,port=$PORT,mountport=$PORT,mountproto=tcp,nolock,hard,timeo=30"
start_server 1 || die server-start "see $RUN/server-1.err"
say "PASS server-start (trace: $RUN/trace.jsonl)"
sequence hfs "$MNT" 127.0.0.1:/ "$OPTS" restart_hfs
HFS_RC=$?
kernel_debug_collect
trace_summary
case "$HFS_RC" in
0) say "RESULT hfs: F1 NOT REPRODUCED (first umount succeeded; server stop: $STOP; data intact after a fresh mount)"; RESULT_CODE=0 ;;
2) say "RESULT hfs: F1 REPRODUCED, CLEARS after $UMOUNT_WAIT s ($(g8_class "$UMOUNT_WAIT" 2); server stop: $STOP; data intact after a fresh mount)"; RESULT_CODE=2 ;;
*) say "RESULT hfs: F1 REPRODUCED, PERSISTS (umount still failing after 30 s)"; RESULT_CODE=2 ;;
esac

# --- optional: the same sequence against knfsd -------------------------------------
if [ "$KNFSD" = 1 ]; then
	KEXPORT=$RUN/knfsd-export
	KMNT=$RUN/kmnt
	mkdir -p "$KEXPORT" "$KMNT" && chmod 777 "$KEXPORT"
	$SUDO systemctl start nfs-server && KNFSD_STARTED=1 || die knfsd-start
	$SUDO exportfs -o rw,sync,no_subtree_check,insecure,no_root_squash "127.0.0.1:$KEXPORT" || die knfsd-export
	sequence knfsd "$KMNT" "127.0.0.1:$KEXPORT" "vers=3,proto=tcp,nolock,soft,timeo=30,retrans=2" restart_knfsd
	case $? in
	0) say "RESULT knfsd: first umount after an nfsd restart succeeded (EBUSY is specific to hfs-nfs1-dev)" ;;
	2) say "RESULT knfsd: umount failed first, then succeeded (the client shows F1 with knfsd too)" ;;
	*) say "RESULT knfsd: umount still failing after 30 s (the client shows F1 with knfsd too)" ;;
	esac
fi
exit "$RESULT_CODE"
