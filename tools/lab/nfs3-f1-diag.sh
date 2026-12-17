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
#   HFS_NFS3_DIAG_WAIT=N     seconds to wait before the first umount (0)
#   HFS_NFS3_DIAG_UMOUNT=helper|internal  umount through umount.nfs (the
#       default; it sends MOUNT UMNT first) or with "umount -i" (no helper,
#       no UMNT): tells a client-side reference from the UMNT path
#   HFS_NFS1_REMOUNT_BEFORE_RESTART=1  variant B of nfs1-gonogo.sh (control)
#   HFS_NFS1_PORT, HFS_NFS1_BIN  as in nfs1-gonogo.sh
#   HFS_NFS3_DIAG_MOUNT=soft|hard  soft (default) is for the laptop. "hard"
#       is FOR rocky.lan ONLY: the script refuses it on any other host.
#
# Mount options: soft,timeo=30,retrans=2 on loopback, so a dead server
# cannot leave a stuck mount. Every command that touches the mount has a
# timeout. It mounts and unmounts only the mountpoint it created; it refuses
# if the port is taken or anything is mounted in its run directory. The run
# directory is always kept: it is the evidence. Exit: 0 F1 not reproduced,
# 2 F1 reproduced (an umount failed at least once), 1 the run did not get
# that far, 3 cleanup left the mount or a debug setting behind.
set -uo pipefail

REPO=$(cd "$(dirname "$0")/../.." && pwd)
SUDO=sudo
[ "$(id -u)" = 0 ] && SUDO=
RUN= MNT= SERVER_PID= KMNT= KEXPORT= KNFSD_STARTED=0
TRACE_INST= RPCDEBUG_SET=0 CLEANUP_FAILED=0 RESULT_CODE=1
MODE=${HFS_NFS3_DIAG_MOUNT:-soft}
KERNEL=${HFS_NFS3_DIAG_KERNEL:-0}
KNFSD=${HFS_NFS3_DIAG_KNFSD:-0}
WAIT=${HFS_NFS3_DIAG_WAIT:-0}
UMOUNT_KIND=${HFS_NFS3_DIAG_UMOUNT:-helper}

say() { printf '%s %s\n' "$(date +%T.%N | cut -c1-12)" "$*"; }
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
	local out=$RUN/snap-$1
	mkdir -p "$out"
	awk -v m="$2" '$1 == "device" { keep = ($5 == m) } keep' /proc/self/mountstats >"$out/mountstats" 2>&1
	for f in servers volumes; do cat "/proc/fs/nfsfs/$f" >"$out/nfsfs-$f" 2>&1; done
	findmnt -n -M "$2" -o TARGET,SOURCE,FSTYPE,OPTIONS >"$out/findmnt" 2>&1
	grep -F " $2 " /proc/self/mountinfo >"$out/mountinfo" 2>&1
	if [ "$KERNEL" = 1 ]; then
		$SUDO sh -c 'for f in /sys/kernel/debug/sunrpc/rpc_clnt/*/tasks; do echo "== $f"; cat "$f"; done' >"$out/rpc-tasks" 2>&1
		$SUDO sh -c 'for f in /sys/kernel/debug/sunrpc/rpc_xprt/*/info; do echo "== $f"; cat "$f"; done' >"$out/rpc-xprt" 2>&1
	fi
	say "snapshot $1 -> $out"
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
}

# unmount_once DIR: one plain umount, never forced.
unmount_once() {
	if [ "$UMOUNT_KIND" = internal ]; then
		$SUDO timeout -k 5 20 umount -i "$1"
	else
		$SUDO timeout -k 5 20 umount "$1"
	fi
}

# umount_retries DIR SOURCE LABEL: plain umount once per second for 30 s.
# Returns 0 if the first attempt worked, 2 if a later one did, 1 if none.
umount_retries() {
	local d=$1 src=$2 label=$3 start now n=0 first_fail=
	start=$(date +%s.%N)
	while :; do
		n=$((n + 1))
		if unmount_once "$d" 2>"$RUN/$label-umount-$n.err"; then
			now=$(date +%s.%N)
			say "$label: umount attempt $n succeeded after $(awk -v a="$start" -v b="$now" 'BEGIN{printf "%.1f", b-a}') s"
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
	holders "$d" "$RUN/$label-holders-after-30s.txt"
	snapshot "$label-after-30s" "$d"
	return 1
}

cleanup() {
	local rc=$?
	trap - EXIT INT TERM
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
		exit 3
	fi
	if [ "$rc" != 0 ]; then
		if [ "$RESULT_CODE" = 1 ]; then
			say "RESULT INCOMPLETE: the run stopped before the umount step"
		else
			say "note: the knfsd comparison did not complete (see FAIL above)"
		fi
	fi
	exit "$RESULT_CODE"
}
trap cleanup EXIT
trap 'say "FAIL interrupted"; exit 1' INT TERM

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
for t in findmnt timeout cmp dd sync awk fuser; do command -v "$t" >/dev/null || die preflight "$t missing"; done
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
RUN=$(mktemp -d "${TMPDIR:-/tmp}/hfs-nfs3-diag.XXXXXX") || die preflight "mktemp"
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
say "PASS preflight (port $PORT, run directory $RUN)"

BIN=${HFS_NFS1_BIN:-}
if [ -z "$BIN" ]; then
	BIN=$RUN/hfs-nfs1-dev
	(cd "$REPO" && go build -o "$BIN" ./cmd/hfs-nfs1-dev) >"$RUN/build.log" 2>&1 || die build "see $RUN/build.log (build first and set HFS_NFS1_BIN)"
fi
[ -x "$BIN" ] || die build "$BIN is not executable"
case "$("$BIN" serve --help 2>&1)" in *-trace*) ;; *) die build "$BIN has no --trace flag; rebuild from this branch" ;; esac
"$BIN" init --dir "$RUN/volume" --root-mode 0755 >"$RUN/init.log" 2>&1 || die volume-init "see $RUN/init.log"
dd if=/dev/urandom of="$RUN/payload" bs=64k count=4 status=none || die payload
kernel_debug_on

# --- the NFS1 sequence against hfs-nfs1-dev ---------------------------------------
# sequence LABEL MOUNTPOINT SOURCE OPTS RESTART_FUNCTION
sequence() {
	local label=$1 d=$2 src=$3 opts=$4 restart=$5 f
	f=$d/f1-diag.bin
	$SUDO timeout -k 5 30 mount -t nfs -o "$opts" "$src" "$d" 2>"$RUN/$label-mount.err" || die "$label-mount" "$(cat "$RUN/$label-mount.err")"
	mounted_from "$d" "$src" || die "$label-mount" "$d does not show $src"
	say "PASS $label mount ($opts)"
	snapshot "$label-1-mounted" "$d"
	timeout -k 5 60 dd if="$RUN/payload" of="$f" bs=64k status=none || die "$label-write"
	timeout -k 5 60 sync "$f" || die "$label-fsync"
	timeout -k 5 60 dd if="$f" of="$RUN/$label-back-1" bs=64k iflag=direct status=none && cmp -s "$RUN/payload" "$RUN/$label-back-1" || die "$label-read-back"
	say "PASS $label write, fsync, read-back"
	if [ "${HFS_NFS1_REMOUNT_BEFORE_RESTART:-0}" = 1 ]; then
		unmount_once "$d" && $SUDO timeout -k 5 30 mount -t nfs -o "$opts" "$src" "$d" || die "$label-remount-before-restart"
		say "PASS $label remount before the restart (variant B)"
	fi
	snapshot "$label-2-before-restart" "$d"
	$restart || die "$label-restart"
	say "PASS $label restart"
	snapshot "$label-3-after-restart" "$d"
	timeout -k 5 60 dd if="$f" of="$RUN/$label-back-2" bs=64k iflag=direct status=none && cmp -s "$RUN/payload" "$RUN/$label-back-2" || die "$label-read-back-after-restart"
	say "PASS $label read-back-after-restart"
	snapshot "$label-4-after-read" "$d"
	holders "$d" "$RUN/$label-holders-before-umount.txt"
	if [ "$WAIT" -gt 0 ]; then
		say "$label: waiting $WAIT s before the first umount"
		sleep "$WAIT"
		snapshot "$label-5-after-wait" "$d"
	fi
	umount_retries "$d" "$src" "$label"
}

restart_hfs() {
	stop_server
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
0) say "RESULT hfs: F1 NOT REPRODUCED (first umount succeeded)"; RESULT_CODE=0 ;;
2) say "RESULT hfs: F1 REPRODUCED, CLEARS (umount failed first, then succeeded; see the hfs: lines)"; RESULT_CODE=2 ;;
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
