#!/usr/bin/env bash
# nfs7-rehearse.sh (task a55 phase 3): the off-lab rehearsal of the NFS7
# window's W6-W8 (docs/lab/NFS7-window-plan.md section 4, "Off-lab
# rehearsal (n45 rule)"; docs/Test-automation.md, "Off-lab rehearsal of
# every new lab step (n45)" and "Local NFS runs (task 665)").
#
#   sudo tools/lab/nfs7-rehearse.sh             the rehearsal (root, Linux)
#   tools/lab/nfs7-rehearse.sh --dry-run        settings and steps only
#
# What is the window's own code: the script sources nfs7-window.sh unchanged
# and calls its W6-W8 step functions (w6_refusal, w6_fail_drill,
# w6_jukebox_drill, w6_refuse_all_drill, w6_basic, w7_body, w8_sub,
# w8_summary) and through them its hard-mount watchdog (watch, watch_tick,
# watch_act, wd_fail): the same workloads, mutation counts, order, caps and
# budgets. Every workload runs through the real nfs7-client.py. Only the
# remote layer is replaced: `serve` (nfs7-serve.sh on f3) and `client`
# (nfs7-client.sh on Rocky) become the local functions below, and
# pin_state, mark_pinned, stage_rocky and plan_get their local equivalents.
#
# What differs from the window, on purpose:
# - SOFT mounts only: the window's HARD options (read from nfs7-client.sh)
#   with "hard,timeo=600,retrans=2" replaced by "soft,timeo=30,retrans=2",
#   plus the same profile options (P2 actimeo=1,lookupcache=positive; P3
#   noac; mnt-b nosharecache). A hard mount is never used here.
# - The server is `homelabfs nfs-serve` on 172.31.254.1 in a veth pair, the
#   client end 172.31.254.2 in a network namespace (as nfs5-daemon.sh does;
#   nfs7-client.py accepts only mounts from 172.31.254.1). nfs_logical_bytes
#   is nfs7-serve.sh's LOGICAL.
# - The run is guarded by nfs-guard.sh (task 665): a private mount namespace
#   (the namespace stands in for the window's holder), a run directory under
#   HFS_NFS_RUN_BASE (/var/tmp or /run only), and the guard's soft-mount
#   watchdog as a backstop behind the window's own watchdog. During the
#   JUKEBOX hold the backstop cannot act (each JUKEBOX reply adds to
#   bytes_recv, which the guard counts as progress): only the window
#   watchdog's fail, at worst watch's own limit (CAP + WD + 4 x GRACE +
#   2 x POLL), and the overall deadline end a drill that goes wrong.
# - An overall wall-clock deadline (HFS_NFS7R_DEADLINE): when it expires a
#   timer sends SIGUSR1 (fail for good) to this run's current run lifetime,
#   so a blocked workload gets EIO; every later step is skipped and the run
#   reports FAIL deadline, then cleans up.
# - Mount state is read from /proc/self/mountinfo only (as nfs7-client.sh's
#   ns_mounts): outside the workload nothing stats, lists or resolves a
#   path on or below a mount point.
# - No dead-man and no G8 refuse-all timer (f3 only); phase C reads the
#   daemon's own RSS and swap (VmRSS, VmSwap), not f3's swap.
#
# Extra checks besides the window's: fail-for-good (the write that got EIO
# after SIGUSR1 waited at most 5 s, +1 s for the writer's interval).
# The JUKEBOX drill is the window's w6_jukebox_drill: the hold (SIGUSR2),
# then its watchdog must not count the JUKEBOX replies, must run fail after
# HFS_NFS_WATCHDOG (a short value such as 20 is allowed here) and the
# blocked write must get EIO.
#
# Output: one PASS or FAIL line per step, then RESULT ALL STEPS PASS, RESULT
# FAIL or RESULT INCOMPLETE; $RDIR/summary.json. Exit 0 all passed, 1 a step
# or the setup failed, 2 usage. Never a forced or lazy umount, never a hard
# mount. Cleanup removes only what the run created: after a pass the
# volumes and the built binary (the run directory with its logs, evidence
# and summary.json stays); after a failure nothing in the run directory,
# and a mount that did not unmount normally stays.
#
# Environment:
#   HFS_NFS_WATCHDOG        the window watchdog's seconds (default 120)
#   HFS_NFS_WATCHDOG_GRACE  seconds after fail before hung (default 10)
#   HFS_NFS7_POLL           watchdog poll seconds (default 5)
#   HFS_NFS_RUN_BASE        run base (default /var/tmp; /var/tmp or /run)
#   HFS_NFS7R_BIN           prebuilt homelabfs (default: go build)
#   HFS_NFS7R_PORT          TCP port (default 32049, the window's)
#   HFS_NFS7R_DEADLINE      seconds for the whole run (default 5400, 90 min)
set -uo pipefail

REPO=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
# shellcheck source=nfs-guard.sh
. "$REPO/tools/lab/nfs-guard.sh"
# shellcheck source=nfs7-window.sh
. "$REPO/tools/lab/nfs7-window.sh" # W6-W8 and the watchdog; main runs only as a command
LAB=$REPO/tools/lab

NET=172.31.254 SERVER=172.31.254.1 CLIENT=172.31.254.2
PORT=${HFS_NFS7R_PORT:-32049}
LOGICAL=$(sed -n 's/^LOGICAL=\([0-9]*\)$/\1/p' "$LAB/nfs7-serve.sh")
HARD=$(sed -n 's/^HARD=//p' "$LAB/nfs7-client.sh")
PROBE=$(sed -n 's/^PROBE=//p' "$LAB/nfs7-client.sh")
SOFT=${HARD//32049/$PORT}
SOFT=${SOFT/,hard,timeo=600,retrans=2/,soft,timeo=30,retrans=2}
PROBE=${PROBE//32049/$PORT}
DEADLINE=${HFS_NFS7R_DEADLINE:-5400}
MOUNTINFO=/proc/self/mountinfo # tests point it at a fake
DRY=0 DEADLINE_PID='' DEADLINE_SEEN=0 RDIR='' NS='' HOSTIF='' STAGE=setup FAILED=0 ABORT='' W6_BROKEN=''
STARTED=$(date +%s)

say() {
	printf '%s\n' "$*"
	nfs_guard_progress
}
r_pass() { say "PASS $1"; }
r_fail() { say "FAIL $1${2:+: $2}"; FAILED=1; }
r_die() { r_fail "$1" "${2:-}"; exit 1; }
r_usage() {
	sed -n '7,8p' "${BASH_SOURCE[0]}" >&2
	exit 2
}

# --- settings -------------------------------------------------------------------

# r_settings: every value the rehearsal derives or takes from the
# environment; prints each problem.
r_settings() {
	local bad=0 v
	[[ $LOGICAL =~ ^[0-9]+$ ]] || { say "FAIL settings: no LOGICAL in nfs7-serve.sh"; bad=1; }
	case $SOFT in *,soft,timeo=30,retrans=2* ) ;; *) say "FAIL settings: cannot derive the soft options from nfs7-client.sh's HARD ($HARD)"; bad=1 ;; esac
	case "$SOFT,$PROBE" in *hard*) say "FAIL settings: 'hard' in the mount options"; bad=1 ;; esac
	[[ $PROBE == *noresvport* ]] || { say "FAIL settings: no PROBE in nfs7-client.sh"; bad=1; }
	[[ $PORT =~ ^[0-9]+$ ]] && [ "$PORT" -ge 1024 ] && [ "$PORT" -le 65535 ] && [ "$PORT" != 2049 ] ||
		{ say "FAIL settings: HFS_NFS7R_PORT must be 1024-65535 and not 2049"; bad=1; }
	for v in WATCHDOG GRACE POLL DEADLINE; do
		[[ ${!v} =~ ^[1-9][0-9]*$ ]] || { say "FAIL settings: $v (${!v}) must be a positive whole number of seconds"; bad=1; }
	done
	return "$bad"
}

# r_mount_opts a|b PROFILE: the soft options of one mount (nfs7-client.sh's
# mount_opts with SOFT in place of HARD).
r_mount_opts() {
	local opts=$SOFT
	case $2 in p1) ;; p2) opts+=,actimeo=1,lookupcache=positive ;; p3) opts+=,noac ;; *) return 2 ;; esac
	[ "$1" = a ] || opts+=,nosharecache
	printf '%s\n' "$opts"
}

# r_guard_wd: the guard's backstop, behind the window watchdog (W8-d uses
# 300 s) and its grace, so it never acts first.
r_guard_wd() {
	local wd=$WATCHDOG
	[ "$wd" -ge 300 ] || wd=300
	echo $((wd + 4 * GRACE + 2 * POLL + 60))
}

r_dry_run() {
	local base p m
	base=$(nfs_guard_run_base 2>&1) || { say "FAIL run-base: $base"; return 1; }
	say "DRY-RUN run base $base (run directory hfs-nfs7r.XXXXXX)"
	say "DRY-RUN network veth $SERVER/30 (host) <- $CLIENT/30 (network namespace), port $PORT"
	say "DRY-RUN nfs_logical_bytes $LOGICAL (nfs7-serve.sh)"
	for p in p1 p2 p3; do
		for m in a b; do say "DRY-RUN mount $m $p: mount -t nfs -o $(r_mount_opts "$m" "$p") $SERVER:/ mnt-$m"; done
	done
	say "DRY-RUN refusal probe: $PROBE"
	say "DRY-RUN watchdog $WATCHDOG s, grace $GRACE s, poll $POLL s; guard backstop $(r_guard_wd) s; deadline $DEADLINE s"
	say "DRY-RUN steps: $(r_step_names | paste -sd ' ')"
	say "RESULT DRY-RUN (nothing started, nothing mounted)"
}

r_step_names() {
	local p s
	printf '%s\n' W6.1-refusal W6.2-fail-drill fail-for-good-eio-5s W6.3-jukebox-drill W6.4-refuse-all W6.5-basic W7-restart
	for p in p1 p2 p3; do for s in a b c d e f; do printf 'W8-%s-%s\n' "$p" "$s"; done; done
	echo W8-summary
}

# --- local stand-ins for the window's remote layer ---------------------------------

in_ns() { nsenter --net="/run/netns/$NS" "$@"; }
# r_mounted DIR: DIR is an NFS mount from $SERVER in this namespace, from
# mountinfo alone: no syscall on the mount point (findmnt -M would
# readlink it).
r_mounted() {
	awk -v p="$1" -v src="$SERVER:" '{
		for (i = 1; i <= NF; i++) if ($i == "-") break
		if ($5 == p && $(i + 1) ~ /^nfs4?$/ && index($(i + 2), src) == 1) found = 1
	} END { exit !found }' "$MOUNTINFO"
}
pin_state() { if r_mounted "$RDIR/mnt-a" || r_mounted "$RDIR/mnt-b"; then echo held; else echo clear; fi; }
mark_pinned() { say "a mount from $SERVER is left: kept for inspection (never forced or lazy)"; }
stage_rocky() { return 0; }
plan_get() { echo rehearsal; }
port_in_use() { [ -n "$(ss -Hltn "sport = :$PORT" 2>/dev/null)" ]; }

# client ACTION [--mnt a|b] [--other b] [--profile P] [--apply] [-- ARGS]:
# nfs7-client.sh's actions, local and soft. ns-up and ns-down do nothing:
# the guard's private mount namespace is the holder.
client() {
	local action=$1 mnt='' other='' profile=p1
	local -a extra=()
	shift
	while [ $# -gt 0 ]; do
		case $1 in
		--mnt) mnt=$2; shift ;;
		--other) other=$2; shift ;;
		--profile) profile=$2; shift ;;
		--py-sha | --run) shift ;;
		--apply) ;;
		--) shift; extra=("$@"); break ;;
		*) printf 'REFUSED client: unknown argument %s\n' "$1" >&2; return 2 ;;
		esac
		shift
	done
	case $action in
	ns-up | ns-down) return 0 ;;
	mount) c_mount "$mnt" "$profile" ;;
	umount) c_umount "$mnt" ;;
	refusal-probe) c_probe ;;
	workload) c_workload "$mnt" "$other" "${extra[@]}" ;;
	mountstats) awk -v d="$RDIR/" '$1 == "device" { keep = (index($5 "/", d) == 1) } keep' /proc/self/mountstats ;;
	*) printf 'REFUSED client: unknown action %s\n' "$action" >&2; return 2 ;;
	esac
}

c_mount() {
	local m=$RDIR/mnt-$1 opts
	opts=$(r_mount_opts "$1" "$2") || return 2
	case $opts in *hard*) printf 'REFUSED a hard mount\n' >&2; return 2 ;; esac
	r_mounted "$m" && { printf 'REFUSED %s is already mounted\n' "$m" >&2; return 2; }
	in_ns timeout 60 mount -t nfs -o "$opts" "$SERVER:/" "$m" || { printf 'error: mount %s failed\n' "$m"; return 1; }
	r_mounted "$m" || { printf 'error: %s is not an NFS mount from %s\n' "$m" "$SERVER"; return 1; }
	printf 'mounted %s (%s)\n' "$m" "$opts"
}

# c_umount a|b: one normal umount; never forced or lazy. A mount that stays
# is kept (exit 3, as nfs7-client.sh).
c_umount() {
	local m=$RDIR/mnt-$1
	r_mounted "$m" || return 0
	timeout 60 umount "$m" 2>>"$RDIR/umount.err"
	if r_mounted "$m"; then
		printf 'error: umount %s: still mounted; kept (never forced or lazy)\n' "$m"
		return 3
	fi
	printf 'unmounted %s (first try)\n' "$m"
}

# r_table IFNAME: W5c's own nftables table (nft_file of nfs7-rocky.sh), so
# that every rehearsed mount and the refusal pass the filter Rocky will have.
r_table() (
	# shellcheck disable=SC2034,SC2178 # read by nft_file; F3 is an array only outside
	TABLE=hfsnfs7 F3=$SERVER
	eval "$(sed -n '/^nft_file() {/,/^}/p' "$LAB/nfs7-rocky.sh")"
	nft_file "$1"
)
r_out_drops() { in_ns nft list chain inet hfsnfs7 out | awk '/counter/ && /drop/ {for (i = 1; i <= NF; i++) if ($i == "packets") print $(i+1)}' | tail -n 1; }

c_probe() {
	local m=$RDIR/mnt-a before after
	before=$(r_out_drops)
	r_mounted "$m" && { printf 'REFUSED %s is mounted\n' "$m" >&2; return 2; }
	if in_ns timeout 40 mount -t nfs -o "$PROBE" "$SERVER:/" "$m" 2>>"$RDIR/probe.err"; then
		c_umount a
		printf 'error: the noresvport mount succeeded; it must be refused\n'
		return 1
	fi
	after=$(r_out_drops)
	[ "${after:-0}" -gt "${before:-0}" ] || { printf 'error: the out drop counter did not rise (%s -> %s)\n' "$before" "$after"; return 1; }
	printf 'refusal-probe: the mount was refused, out drops %s -> %s\n' "$before" "$after"
}

# c_workload MNT OTHER NAME ARGS...: the real nfs7-client.py.
c_workload() {
	local mnt=$1 other=$2
	local -a args=(python3 "$LAB/nfs7-client.py" "$3" --dir "$RDIR/mnt-$mnt")
	shift 3
	[ -z "$other" ] || args+=(--other "$RDIR/mnt-$other")
	args+=("$@")
	"${args[@]}"
}

# serve ACTION --name VOL [...]: nfs7-serve.sh's actions for local lifetimes
# of volume VOL under $RDIR/vols. Exit 0 done, 1 failed, 2 refused, 3 a
# daemon that survived SIGQUIT.
serve() {
	local action=$1 name='' refuse=0 pin='' after='' verdict='' VOL
	shift
	while [ $# -gt 0 ]; do
		case $1 in
		--name) name=$2; shift ;;
		--pin) pin=$2; shift ;;
		--bin-sha | --run) shift ;;
		--refuse-all) refuse=1 ;;
		--restart | --g8 | --then-refuse-all) after=${1#--} ;;
		--passed | --failed) verdict=${1#--} ;;
		--apply) ;;
		*) printf 'REFUSED serve: unknown argument %s\n' "$1" >&2; return 2 ;;
		esac
		shift
	done
	[[ $name =~ ^[a-z0-9-]+$ ]] || { printf 'REFUSED serve: bad volume name %s\n' "$name" >&2; return 2; }
	VOL=$RDIR/vols/$name
	case $action in
	volume-init) s_volume_init ;;
	start) s_start "$refuse" ;;
	status) s_status ;;
	fail) s_signal USR1 fail_for_good ;;
	hold) s_signal USR2 drill_hold ;;
	hung) s_hung ;;
	stop) s_stop "$pin" "$after" ;;
	heartbeat) return 0 ;;
	release) rm -f "$VOL/g8" ;;
	mark) printf '%s\n' "$verdict" >"$VOL/verdict" ;;
	*) printf 'REFUSED serve: unknown action %s\n' "$action" >&2; return 2 ;;
	esac
}

s_current() { cat "$VOL/current" 2>/dev/null || true; }
s_life() { printf '%s/life-%s\n' "$VOL" "$(s_current)"; }
s_mode() { cat "$1/mode" 2>/dev/null || true; }
s_ready() { grep -h '^{"profile"' "$1/server.out" 2>/dev/null | head -n 1; }
s_declares() { grep -q "\"$2\":true" <<<"$(s_ready "$1")"; }

# s_alive DIR: the lifetime's PID runs and is this volume's nfs-serve.
s_alive() {
	local pid
	pid=$(cat "$1/server.pid" 2>/dev/null) || return 1
	[[ $pid =~ ^[0-9]+$ ]] || return 1
	_nfs_guard_running "$pid" || return 1
	grep -qF -- "nfs-serve --config $VOL/config.json" <<<"$(tr '\0' ' ' <"/proc/$pid/cmdline" 2>/dev/null)"
}
s_live() { [ -n "$(s_current)" ] && s_alive "$(s_life)"; }

s_volume_init() {
	local node
	[ ! -e "$VOL" ] || { printf 'REFUSED volume %s exists\n' "$VOL" >&2; return 2; }
	mkdir -m 0700 "$VOL" || return 1
	node=$("$BIN" node-init --control "$VOL/control" | python3 -c 'import json,sys; print(json.load(sys.stdin)["node_id"])') || return 1
	(umask 077 && cat >"$VOL/config.json" <<EOF
{"format_version":1,"node_id":"$node","volume_id":"$(python3 -c 'import uuid; print(uuid.uuid4())')","control_dir":"$VOL/control","volume_dir":"$VOL/volume","mountpoint":"$VOL/fuse-unused",
 "nfs_listen":"$SERVER:$PORT","nfs_client":"$CLIENT","nfs_logical_bytes":$LOGICAL}
EOF
	) || return 1
	"$BIN" volume-init --config "$VOL/config.json" --disposable-validation >"$VOL/init.log" 2>&1
}

s_start() {
	[ -f "$VOL/config.json" ] || { printf 'error: no volume %s\n' "$VOL"; return 1; }
	s_live && { printf 'REFUSED lifetime %s still runs\n' "$(s_current)" >&2; return 2; }
	port_in_use && { printf 'error: port %s is already in use\n' "$PORT"; return 1; }
	if [ "$1" = 1 ]; then s_launch refuse-all; else s_launch run; fi
}

# s_launch MODE: a new lifetime directory; a wrapper records the PID and the
# exit status (as nfs7-serve.sh's daemon(8) wrapper does).
s_launch() {
	local n L
	n=$(s_current)
	n=$((${n:-0} + 1))
	L=$VOL/life-$n
	mkdir -m 0700 "$L" || return 1
	printf '%s\n' "$1" >"$L/mode"
	printf '%s\n' "$n" >"$VOL/current"
	local -a cmd=("$BIN" nfs-serve --config "$VOL/config.json" --disposable-validation)
	[ "$1" = run ] || cmd+=(--refuse-all)
	# The single quotes are deliberate: $1 and $@ belong to the inner shell.
	# shellcheck disable=SC2016
	bash -c 'cd "$1" || exit 1; shift; "$@" >server.out 2>>server.err & echo $! >server.pid; wait $!; echo $? >server.exit' \
		nfs7r-life "$L" "${cmd[@]}" </dev/null >/dev/null 2>&1 &
	s_wait_ready "$L" "$1"
}

s_wait_ready() {
	local i
	for ((i = 0; i < 150; i++)); do
		if [ -n "$(s_ready "$1")" ] && s_alive "$1"; then
			nfs_guard_server "$(cat "$1/server.pid")"
			printf 'ready: %s\n' "$(s_ready "$1")"
			s_declares "$1" fail_for_good || { printf 'error: %s did not declare fail_for_good\n' "$1"; return 1; }
			[ "$2" = run ] || s_declares "$1" refuse_all || { printf 'error: %s did not declare refuse_all\n' "$1"; return 1; }
			return 0
		fi
		sleep 0.1
	done
	printf 'error: lifetime %s not ready within 15 s (see its server.err)\n' "$1"
	return 1
}

# s_status: nfs7-serve.sh status's lines. RSS and SWAP are the daemon's own
# VmRSS and VmSwap (KiB): the workstation's swap is not f3's.
s_status() {
	local L pid
	L=$(s_life)
	printf 'VOLUME %s\nLIFETIME %s MODE %s\n' "$VOL" "${L##*/}" "$(s_mode "$L")"
	if s_alive "$L"; then
		pid=$(cat "$L/server.pid")
		printf 'ALIVE yes PID %s\n' "$pid"
		printf 'RSS %s\nSWAP %s\n' "$(awk '$1 == "VmRSS:" {print $2}' "/proc/$pid/status" 2>/dev/null)" \
			"$(awk '$1 == "VmSwap:" {print $2}' "/proc/$pid/status" 2>/dev/null)"
	else
		printf 'ALIVE no\nRSS -\nSWAP -\n'
	fi
	printf 'READY %s\n' "$(s_ready "$L")"
	if s_alive "$L" && [ "$(s_mode "$L")" = run ]; then
		printf 'NFSSTATUS %s\n' "$("$BIN" nfs-status --config "$VOL/config.json" 2>/dev/null | tr -d '\n')"
	fi
	return 0
}

# s_signal SIG KEY: SIGUSR1 (fail) or SIGUSR2 (hold) to the live run
# lifetime, only if its ready line declared KEY.
s_signal() {
	local L pid
	L=$(s_life)
	s_live || { printf 'REFUSED no live nfs-serve of %s\n' "$VOL" >&2; return 2; }
	[ "$(s_mode "$L")" = run ] || { printf 'REFUSED lifetime %s is refuse-all\n' "$(s_current)" >&2; return 2; }
	s_declares "$L" "$2" || { printf 'REFUSED lifetime %s did not declare "%s":true\n' "$(s_current)" "$2" >&2; return 2; }
	pid=$(cat "$L/server.pid")
	printf '%s SIG%s to nfs-serve PID %s (%s)\n' "$(stamp)" "$1" "$pid" "${L#"$RDIR"/}" >>"$RDIR/signals.log"
	kill "-$1" "$pid"
}

# s_gone DIR SECONDS: the lifetime's daemon has exited.
s_gone() {
	local i
	for ((i = 0; i < $2 * 10; i++)); do
		s_alive "$1" || return 0
		sleep 0.1
	done
	! s_alive "$1"
}

# s_hung: SIGQUIT to a run lifetime that did not answer (goroutine dump),
# then refuse-all; none at all: refuse-all at once. No SIGKILL.
s_hung() {
	local L pid
	L=$(s_life)
	if s_live; then
		[ "$(s_mode "$L")" = run ] || return 0
		pid=$(cat "$L/server.pid")
		printf '%s SIGQUIT to nfs-serve PID %s (hung)\n' "$(stamp)" "$pid" >>"$RDIR/signals.log"
		kill -QUIT "$pid"
		s_gone "$L" "$GRACE" || { printf 'error: PID %s survived SIGQUIT\n' "$pid"; return 3; }
	fi
	nfs_guard_server ""
	s_launch refuse-all
}

# s_stop PIN AFTER: SIGTERM and a clean exit (status 0 for a run lifetime);
# with the pin held only when a server follows (restart, refuse-all, g8).
s_stop() {
	local L rc=0
	[ -n "$1" ] || { printf 'REFUSED stop needs --pin clear|held\n' >&2; return 2; }
	L=$(s_life)
	if [ "$1" != clear ]; then
		[ -n "$2" ] || { printf 'REFUSED pin holds: stop only with --then-refuse-all, --restart or --g8\n' >&2; return 2; }
		[ "$(s_mode "$L")" != refuse-all ] || { printf 'REFUSED pin holds: refuse-all is the last answer\n' >&2; return 2; }
	fi
	s_stop_one "$L" || rc=$?
	port_in_use && { printf 'error: port %s still in use\n' "$PORT"; rc=1; }
	case $2 in
	then-refuse-all) s_launch refuse-all || rc=1 ;;
	restart) s_launch run || { s_launch refuse-all; return 1; } ;;
	g8) : >"$VOL/g8" ;;
	esac
	return "$rc"
}

s_stop_one() {
	local L=$1 i
	s_alive "$L" || return 0
	kill -TERM "$(cat "$L/server.pid")"
	s_gone "$L" 15 || { printf 'error: %s did not exit within 15 s of SIGTERM\n' "$L"; return 1; }
	nfs_guard_server ""
	[ "$(s_mode "$L")" = run ] || return 0
	for ((i = 0; i < 50; i++)); do [ -s "$L/server.exit" ] && break; sleep 0.1; done
	printf 'exit status %s\n' "$(cat "$L/server.exit" 2>/dev/null || echo unknown)"
	[ "$(cat "$L/server.exit" 2>/dev/null)" = 0 ]
}

# --- steps ------------------------------------------------------------------------------

# r_step NAME WINDOW-STEP FUNCTION ARGS...: one rehearsal step (one PASS or
# FAIL line); evidence in $E/WINDOW-STEP as the window writes it.
r_step() {
	local name=$1 t0 rc
	STEP=$2
	shift 2
	r_deadline_check
	if [ -n "$ABORT" ]; then
		r_fail "$name" "not run: $ABORT"
		r_record "$name" FAIL 0
		return 1
	fi
	mkdir -p "$E/$STEP"
	say "== $name $(stamp)"
	t0=$(now)
	"$@"
	rc=$?
	if [ "$rc" = 0 ]; then r_pass "$name"; else r_fail "$name" "exit $rc"; r_settle; fi
	r_deadline_check
	r_record "$name" "$([ "$rc" = 0 ] && echo PASS || echo FAIL)" $(($(now) - t0))
	return "$rc"
}

r_record() { printf '%s\t%s\t%s\n' "$1" "$2" "$3" >>"$RDIR/steps.tsv"; }

# r_settle: after a failed step, unmount normally and stop the lifetimes, so
# the next independent step starts clean; a mount that stays ends the run.
r_settle() {
	local m v
	for m in a b; do client umount --mnt "$m" || ABORT="a mount is left after a failed step (kept)"; done
	[ -z "$ABORT" ] || return 0
	for v in "$RDIR"/vols/*/; do
		[ -d "$v" ] || continue
		serve stop --name "$(basename "$v")" --pin clear >>"$RDIR/settle.log" 2>&1 || true
	done
}

# r_w6 NAME FUNCTION: a W6 sub-step; W6 is one chain in the window, so after
# a failed sub-step the rest of W6 does not run.
r_w6() {
	if [ -n "$W6_BROKEN" ]; then
		r_fail "$1" "not run: $W6_BROKEN failed"
		r_record "$1" FAIL 0
		return 1
	fi
	r_step "$1" W6 "${@:2}" || W6_BROKEN=$1
}

r_steps() {
	local p s
	r_w6 W6.1-refusal w6_refusal
	r_w6 W6.2-fail-drill w6_fail_drill
	r_w6 fail-for-good-eio-5s expect_eio 2-writer 5
	r_w6 W6.3-jukebox-drill w6_jukebox_drill
	r_w6 W6.4-refuse-all w6_refuse_all_drill
	r_w6 W6.5-basic w6_basic
	r_step W7-restart W7 w7_body
	for p in p1 p2 p3; do
		for s in a b c d e f; do r_step "W8-$p-$s" W8 w8_sub "$p" "$s"; done
	done
	r_step W8-summary W8 w8_summary
}

# --- setup and cleanup ----------------------------------------------------------------------

r_host_checks() {
	local t
	[ "$(uname -s)" = Linux ] || r_die preflight "Linux only"
	[ "$(id -u)" = 0 ] || r_die preflight "run as root (sudo): the rehearsal mounts, and nfs7-client.py runs as root as on Rocky"
	command -v mount.nfs >/dev/null || [ -x /sbin/mount.nfs ] || [ -x /usr/sbin/mount.nfs ] || r_die preflight "mount.nfs missing (nfs-utils)"
	for t in timeout ip nft nsenter unshare ss python3; do command -v "$t" >/dev/null || r_die preflight "$t missing"; done
	python3 -c 'import sqlite3' 2>/dev/null || r_die preflight "python3 has no sqlite3 module (W8-d)"
	t=$(nfs_guard_run_base 2>&1) || r_die preflight "$t"
	grep -qE "inet ${NET//./\\.}\.[0-9]+/" <<<"$(ip -o addr show)" && r_die preflight "$NET.0/24 is already in use on this host"
	port_in_use && r_die preflight "port $PORT is already in use"
	return 0
}

r_network() {
	# NS and HOSTIF are set only once created: cleanup removes only those.
	ip netns add "hfs7r-$$" || r_die network "ip netns add"
	NS=hfs7r-$$
	ip link add "hfs7rh$$" type veth peer name "hfs7rc$$" || r_die network "ip link add veth"
	HOSTIF=hfs7rh$$
	ip link set "hfs7rc$$" netns "$NS" || r_die network "move the client end"
	ip addr add "$SERVER/30" dev "$HOSTIF" || r_die network "host address"
	ip link set "$HOSTIF" up || r_die network "host link"
	ip -n "$NS" addr add "$CLIENT/30" dev "hfs7rc$$" || r_die network "client address"
	ip -n "$NS" link set "hfs7rc$$" up || r_die network "client link"
	ip -n "$NS" link set lo up || r_die network "client loopback"
	r_table "hfs7rc$$" | in_ns nft -f - || r_die network "W5c's nftables table"
	r_pass "network ($HOSTIF $SERVER/30, namespace $NS $CLIENT/30)"
}

r_setup() {
	local r
	RDIR=$(nfs_guard_mktemp hfs-nfs7r 2>&1) || { r=$RDIR; RDIR=; r_die preflight "run directory: $r"; }
	chmod 0700 "$RDIR"
	E=$RDIR/evidence APPLY=1 RUN=rehearsal
	AF=(--apply)
	mkdir -p "$E" "$RDIR/vols"
	mkdir -m 0700 "$RDIR/mnt-a" "$RDIR/mnt-b" # mount points, made once before any mount
	r_deadline_start
	r_pass "preflight (mount namespace $(readlink /proc/self/ns/mnt), run directory $RDIR, port $PORT)"
	r_network
	BIN=${HFS_NFS7R_BIN:-}
	if [ -z "$BIN" ]; then
		BIN=$RDIR/homelabfs
		(cd "$REPO" && go build -o "$BIN" ./cmd/homelabfs) >"$RDIR/build.log" 2>&1 || r_die build "see $RDIR/build.log (under sudo go may be missing: build first and set HFS_NFS7R_BIN)"
	fi
	[ -x "$BIN" ] || r_die build "$BIN is not executable"
	r_pass build
	HFS_NFS_WATCHDOG=$(r_guard_wd) nfs_guard_watchdog_start "$RDIR" "--config $RDIR/" "$(r_guard_wd)" 2>"$RDIR/watchdog.err" ||
		r_die preflight "$(cat "$RDIR/watchdog.err")"
	serve volume-init --name w6 >"$RDIR/w6-init.out" 2>&1 || r_die volume-init "see $RDIR/vols/w6/init.log"
	r_pass "volume-init w6 (nfs_logical_bytes $LOGICAL)"
}

# r_stop_all: every live lifetime ends: SIGTERM, then SIGQUIT (dump), then
# SIGKILL as the guard's last resort; anything past SIGTERM is a FAIL.
r_stop_all() {
	local v L pid
	for v in "$RDIR"/vols/*/; do
		[ -d "$v" ] || continue
		VOL=${v%/}
		L=$(s_life)
		s_alive "$L" || continue
		pid=$(cat "$L/server.pid")
		kill -TERM "$pid"
		s_gone "$L" 15 && continue
		kill -QUIT "$pid"
		s_gone "$L" "$GRACE" && { r_fail server-stop "PID $pid needed SIGQUIT"; continue; }
		kill -KILL "$pid"
		r_fail server-stop "PID $pid needed SIGKILL"
	done
	nfs_guard_server ""
}

# r_unmount_end: cleanup's normal umounts, never forced or lazy: one try
# before the daemons stop, one more after r_stop_all (a workload blocked on
# the old daemon gets its error once the daemon is gone, which frees the
# mount).
r_unmount_end() {
	local m
	for m in a b; do
		r_mounted "$RDIR/mnt-$m" && c_umount "$m" >/dev/null && r_pass "unmount mnt-$m"
	done
	r_stop_all
	for m in a b; do
		r_mounted "$RDIR/mnt-$m" || continue
		if c_umount "$m" >/dev/null; then
			r_pass "unmount mnt-$m (second try, after the daemons stopped)"
		else
			r_fail unmount "$RDIR/mnt-$m left mounted for inspection (never forced)"
		fi
	done
}

# --- the overall deadline (HFS_NFS7R_DEADLINE) ------------------------------------------

r_deadline_start() {
	_r_deadline "$$" &
	DEADLINE_PID=$!
}

r_deadline_stop() {
	[ -n "$DEADLINE_PID" ] || return 0
	kill -TERM "$DEADLINE_PID" 2>/dev/null
	wait "$DEADLINE_PID" 2>/dev/null
	DEADLINE_PID=
}

# r_deadline_check: once the timer has expired, report FAIL deadline once
# and set ABORT, so every later step is skipped.
r_deadline_check() {
	[ -e "$RDIR/deadline" ] && [ "$DEADLINE_SEEN" = 0 ] || return 0
	DEADLINE_SEEN=1
	ABORT="deadline expired"
	r_fail deadline "HFS_NFS7R_DEADLINE $DEADLINE s expired at $(cat "$RDIR/deadline"); remaining steps skipped"
}

# _r_deadline OWNER: the timer. Ends with its script; at the deadline it
# writes $RDIR/deadline and fails the current run lifetime (r_deadline_fail).
_r_deadline() {
	local owner=$1 end
	trap - EXIT INT
	trap 'exit 0' TERM
	end=$(($(now) + DEADLINE))
	while [ "$(now)" -lt "$end" ]; do
		_nfs_guard_running "$owner" || exit 0
		sleep 1
	done
	stamp >"$RDIR/deadline"
	r_deadline_fail
}

# r_deadline_fail: SIGUSR1 to the server the guard records, only if it is a
# live run lifetime of this run that declared fail_for_good (checked by its
# lifetime directory and command line, as s_signal does).
r_deadline_fail() {
	local pid L VOL
	pid=$(cat "$RDIR/server.pid" 2>/dev/null)
	[[ $pid =~ ^[0-9]+$ ]] || return 0
	L=$(grep -lx -- "$pid" "$RDIR"/vols/*/life-*/server.pid 2>/dev/null | head -n 1)
	[ -n "$L" ] || return 0
	L=${L%/server.pid} VOL=${L%/life-*}
	s_alive "$L" && [ "$(s_mode "$L")" = run ] && s_declares "$L" fail_for_good || return 0
	printf '%s SIGUSR1 to nfs-serve PID %s (deadline)\n' "$(stamp)" "$pid" >>"$RDIR/signals.log"
	kill -USR1 "$pid"
}

r_summary() {
	python3 - "$RDIR" "$1" "$STARTED" "$WATCHDOG" "$GRACE" "$POLL" "$PORT" "$LOGICAL" "$SOFT" "$DEADLINE" <<'PY'
import json, os, sys, time
d, result, started, wd, grace, poll, port, logical, soft, deadline = sys.argv[1:]
steps = []
if os.path.exists(os.path.join(d, 'steps.tsv')):
    for line in open(os.path.join(d, 'steps.tsv')):
        name, res, secs = line.rstrip('\n').split('\t')
        steps.append({'step': name, 'result': res, 'seconds': int(secs)})
out = {'tool': 'nfs7-rehearse.sh', 'result': result, 'host': os.uname().nodename, 'kernel': os.uname().release,
       'started': int(started), 'ended': int(time.time()), 'run_dir': d, 'mount': soft,
       'nfs_logical_bytes': int(logical), 'port': int(port),
       'deadline_s': int(deadline), 'deadline_expired': os.path.exists(os.path.join(d, 'deadline')), 'watchdog_s': int(wd), 'grace_s': int(grace), 'poll_s': int(poll), 'steps': steps}
with open(os.path.join(d, 'summary.json'), 'w') as f:
    json.dump(out, f, indent=1, sort_keys=True)
    f.write('\n')
PY
}

r_cleanup() {
	local code=1 result=FAIL m
	trap - EXIT INT TERM
	if [ -n "$RDIR" ]; then
		r_deadline_stop
		r_deadline_check
		r_unmount_end
	fi
	[ -z "$HOSTIF" ] || ip link del "$HOSTIF" 2>/dev/null
	[ -z "$NS" ] || ip netns del "$NS" 2>/dev/null
	nfs_guard_watchdog_stop
	if [ "$STAGE" = finished ] && [ "$FAILED" = 0 ]; then
		code=0 result=PASS
		say "RESULT ALL STEPS PASS"
	elif [ "$STAGE" = setup ]; then
		result=INCOMPLETE
		say "RESULT INCOMPLETE: setup failed before the steps ran"
	else
		say "RESULT FAIL (see FAIL lines above)"
	fi
	[ -z "$RDIR" ] || r_keep "$code" "$result"
	exit "$code"
}

# r_keep CODE RESULT: summary.json; after a pass remove the volumes and the
# built binary only; a failed run's directory is kept whole.
r_keep() {
	r_summary "$2" || say "FAIL summary: summary.json not written"
	if [ "$1" = 0 ] && [ "$(pin_state)" = clear ]; then
		rm -rf --one-file-system -- "$RDIR/vols"
		[ -n "${HFS_NFS7R_BIN:-}" ] || rm -f -- "$RDIR/homelabfs"
		say "run directory (logs, evidence, summary.json): $RDIR"
	else
		say "run directory kept for inspection: $RDIR"
	fi
}

r_main() {
	case "${1-}" in
	--dry-run) DRY=1 ;;
	'') ;;
	*) r_usage ;;
	esac
	[ $# -le 1 ] || r_usage
	if [ "$DRY" = 1 ]; then
		r_settings || { say "RESULT FAIL (settings)"; exit 1; }
		r_dry_run
		exit $?
	fi
	trap r_cleanup EXIT
	trap 'r_fail interrupted; exit 1' INT TERM
	r_settings || r_die preflight "settings (see above)"
	r_host_checks
	nfs_guard_enter "$0" "$@" # from here on in a private mount namespace
	r_setup
	STAGE=run
	r_steps
	STAGE=finished
}

if [ "${BASH_SOURCE[0]}" = "$0" ]; then r_main "$@"; fi
