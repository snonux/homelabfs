#!/bin/bash
# nfs7-client.sh (task a55 phase 2): the hard-mount client on Rocky.
# docs/lab/NFS7-window-plan.md sections 4, 5 and 5a, steps W6-W8.
#
# Runs as root on Rocky, on stdin (never named on a command line there):
#     ssh -o HostKeyAlias=rocky ... root@rocky.lan 'bash -s -- ACTION --run RUN [...]' < tools/lab/nfs7-client.sh
# nfs7-client.py is staged by the driver as
# /var/tmp/hfs-nfs7-RUN/bin/nfs7-client.py; ns-up checks its SHA-256.
#
# The run's private mount namespace (section 5.1) lives as long as its
# holder: `unshare --mount --propagation private` running `systemd-inhibit
# --what=shutdown --mode=block --who=hfs-nfs7 ... sleep infinity` in its own
# session (PID in holder.pid). Every later action enters it with nsenter.
# The holder also blocks a clean shutdown or reboot while it lives. ns-down
# ends it only when no mount from 172.31.254.1 is left in it, so the
# namespace never dies with a mount inside (that would detach the mount
# lazily and hide its retrying RPCs).
#
# Actions (a dry run unless --apply; changing commands are printed with their
# inputs, read-only checks run):
#   ns-up --py-sha S            run directory (nfs-guard.sh's run-base rule:
#                               /var/tmp or /run after realpath), holder
#   mount --mnt a|b [--profile p1|p2|p3]
#                               HARD plus the profile's options (mnt-b adds
#                               nosharecache); `timeout 60 mount`
#   refusal-probe               W6.1: a soft noresvport mount that must fail
#   workload --mnt a [--other b] -- NAME ARGS
#                               nfs7-client.py NAME in the namespace; its
#                               PROGRESS lines are the watchdog's progress
#   umount --mnt a|b            one normal umount; never forced or lazy. If
#                               it fails the mount stays (pinned, section 5a)
#   mountstats                  /proc/HOLDER/mountstats for the run's mounts
#   ns-down                     refused (exit 3) while a mount is left
#   status                      holder, mounts, journal
#
# Journal /var/tmp/hfs-nfs7-RUN/client.journal ("intent", then "result").
# Exit status: 0 done, 1 failed (STOP), 2 refused or usage, 3 pinned.
set -euo pipefail

ROOT=
PROC=$ROOT/proc
BASE=$ROOT/var/tmp
F3=172.31.254.1
HARD=vers=3,proto=tcp,port=32049,mountport=32049,mountproto=tcp,nolock,hard,timeo=600,retrans=2
PROBE=vers=3,proto=tcp,port=32049,mountport=32049,mountproto=tcp,nolock,soft,retry=0,timeo=30,retrans=2,noresvport

APPLY=0 RUN='' MNT='' OTHER='' PROFILE=p1 PY_SHA='' ACTION=''
EXTRA=()

# usage: a window's line as it always was; the canary's form (task rk5: a run
# named canary-YYYYMMDD-rN, with the same paths and rules) only for a name that
# begins like one.
usage() {
	local form=nfs7-YYYYMMDD-rN
	[[ $RUN != canary* ]] || form=canary-YYYYMMDD-rN
	echo "Usage: nfs7-client.sh {ns-up|mount|refusal-probe|workload|umount|mountstats|ns-down|status} --run $form [--apply] [--py-sha S] [--mnt a|b] [--other b] [--profile p1|p2|p3] [-- WORKLOAD ARGS]" >&2
	exit 2
}
say() { printf '%s\n' "$*"; }
refuse() {
	printf 'REFUSED %s\n' "$*" >&2
	exit 2
}
fail() {
	printf 'FAIL %s\n' "$*" >&2
	exit 1
}
journal() {
	[ "$APPLY" = 1 ] || return 0
	printf '%s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*" >>"$RUNDIR/client.journal"
}
cmd() {
	say "+ $*"
	[ "$APPLY" = 1 ] || return 0
	"$@"
}

parse() {
	ACTION=${1-}
	[ $# -gt 0 ] && shift
	while [ $# -gt 0 ]; do
		case $1 in
		--apply) APPLY=1 ;;
		--)
			shift
			EXTRA=("$@")
			break
			;;
		--run | --mnt | --other | --profile | --py-sha)
			[ $# -ge 2 ] || usage
			case $1 in --run) RUN=$2 ;; --mnt) MNT=$2 ;; --other) OTHER=$2 ;; --profile) PROFILE=$2 ;; --py-sha) PY_SHA=$2 ;; esac
			shift
			;;
		*) usage ;;
		esac
		shift
	done
	[[ $RUN =~ ^(nfs7|canary)-[0-9]{8}-r[0-9]{1,3}$ ]] || usage
	[[ $MNT =~ ^[ab]?$ && $OTHER =~ ^[ab]?$ && $PROFILE =~ ^p[123]$ ]] || usage
	RUNDIR=$BASE/hfs-nfs7-$RUN
	PY=$RUNDIR/bin/nfs7-client.py
}

# run_base_ok: nfs-guard.sh's run-base rule (symlinks resolved; only
# /var/tmp or /run), and a private 0700 run directory.
run_base_ok() {
	local real
	real=$(realpath -e -- "$RUNDIR" 2>/dev/null) || fail "$RUNDIR does not exist (stage nfs7-client.py first)"
	case "$real/" in /var/tmp/* | /run/*) ;; *) fail "$RUNDIR resolves to $real, not under /var/tmp or /run" ;; esac
	[ "$(stat -c %a "$real")" = 700 ] || fail "$RUNDIR is not mode 0700"
}

holder_pid() { cat "$RUNDIR/holder.pid" 2>/dev/null; }

# holder_ok: the recorded holder runs, is ours (systemd-inhibit --who=hfs-nfs7)
# and sits in a mount namespace other than this shell's.
holder_ok() {
	local pid
	pid=$(holder_pid) || return 1
	[[ $pid =~ ^[0-9]+$ ]] || return 1
	[ -r "$PROC/$pid/cmdline" ] || return 1
	grep -q -- '--who=hfs-nfs7' <<<"$(tr '\0' ' ' <"$PROC/$pid/cmdline")" || return 1
	[ "$(readlink "$PROC/$pid/ns/mnt")" != "$(readlink "$PROC/self/ns/mnt")" ]
}

# need_holder: the holder runs. A dry run without one (ns-up --apply starts
# it; fill r3) prints the check and returns 1, so the caller skips what reads
# the namespace; --apply fails.
need_holder() {
	holder_ok && return 0
	[ "$APPLY" = 0 ] || fail "no live holder (ns-up first)"
	say "+ check: the holder runs (ns-up --apply starts it; made with --apply, checked then)"
	return 1
}

in_ns() { nsenter --target "$(holder_pid)" --mount -- "$@"; }

# ns_mounts: mount points of NFS mounts from F3 in the holder's namespace.
ns_mounts() {
	awk -v src="$F3:" '{
		for (i = 1; i <= NF; i++) if ($i == "-") break
		if ($(i+1) ~ /^nfs4?$/ && index($(i+2), src) == 1) print $5
	}' "$PROC/$(holder_pid)/mountinfo"
}
mounted() { grep -qx -- "$1" <<<"$(ns_mounts)"; }

ns_up() {
	local i
	[ -n "$PY_SHA" ] || refuse "--py-sha (the reviewed nfs7-client.py SHA-256) is required"
	if [ "$APPLY" = 1 ]; then
		run_base_ok
		[ "$(sha256sum "$PY" | cut -d' ' -f1)" = "$PY_SHA" ] || fail "$PY does not match --py-sha"
	else
		say "+ check: $RUNDIR under /var/tmp or /run, mode 0700; $PY has SHA-256 $PY_SHA (staged with --apply; checked then)"
	fi
	if holder_ok; then
		say "holder $(holder_pid) already holds the namespace"
		return 0
	fi
	[ ! -e "$RUNDIR/holder.pid" ] || fail "holder.pid names no live holder; inspect before a new namespace"
	journal "intent ns-up"
	say "+ setsid unshare --mount --propagation private -- systemd-inhibit --what=shutdown --mode=block --who=hfs-nfs7 --why=\"NFS7 hard mount pinned\" sleep infinity &"
	[ "$APPLY" = 1 ] || return 0
	setsid unshare --mount --propagation private -- systemd-inhibit --what=shutdown --mode=block \
		--who=hfs-nfs7 --why="NFS7 hard mount pinned" sleep infinity </dev/null >>"$RUNDIR/holder.log" 2>&1 &
	echo "$!" >"$RUNDIR/holder.pid"
	for ((i = 0; i < 50; i++)); do
		holder_ok && break
		sleep 0.1
	done
	holder_ok || fail "holder $(holder_pid) is not in a private namespace (see holder.log)"
	journal "result ns-up rc=0 pid=$(holder_pid)"
	say "PASS ns-up (holder $(holder_pid))"
}

mount_opts() {
	local opts=$HARD
	case $PROFILE in p2) opts+=,actimeo=1,lookupcache=positive ;; p3) opts+=,noac ;; esac
	[ "$MNT" = a ] || opts+=,nosharecache
	printf '%s\n' "$opts"
}

do_mount() {
	local mnt=$RUNDIR/mnt-$MNT opts
	[ -n "$MNT" ] || usage
	if need_holder; then mounted "$mnt" && refuse "$mnt is already mounted"; fi
	opts=$(mount_opts)
	journal "intent mount-$MNT $opts"
	cmd in_ns mkdir -p -m 0700 "$mnt"
	cmd in_ns timeout 60 mount -t nfs -o "$opts" "$F3:/" "$mnt" || {
		journal "result mount-$MNT rc=1"
		fail "mount $mnt"
	}
	[ "$APPLY" = 1 ] || return 0
	mounted "$mnt" || fail "$mnt is not an NFS mount from $F3 after mount"
	journal "result mount-$MNT rc=0"
	say "PASS mount $mnt ($opts)"
}

# out_drops: packets W5c's table (nfs7-rocky.sh) dropped on output.
out_drops() { nft list chain inet hfsnfs7 out | awk '/counter/ && /drop/ {for (i = 1; i <= NF; i++) if ($i == "packets") print $(i+1)}' | tail -n 1; }

# The mount must fail because Rocky's own table drops a connection from an
# unreserved port: its counter rises, and nothing reaches f3 (w6_refusal).
# f3's own refusal of such a port is proven off the lab (nfs5-daemon.sh).
refusal_probe() {
	local mnt=$RUNDIR/mnt-a before='' after
	if need_holder; then mounted "$mnt" && refuse "$mnt is mounted"; fi
	cmd in_ns mkdir -p -m 0700 "$mnt"
	if [ "$APPLY" = 1 ]; then
		before=$(out_drops) || before=''
		[ -n "$before" ] || fail "no out drop counter: W5c's table is not loaded"
	fi
	journal "intent refusal-probe"
	if cmd in_ns timeout 40 mount -t nfs -o "$PROBE" "$F3:/" "$mnt" && [ "$APPLY" = 1 ]; then
		journal "result refusal-probe rc=1 mounted"
		in_ns timeout 60 umount "$mnt" || true
		fail "the noresvport mount succeeded; it must be refused"
	fi
	[ "$APPLY" = 1 ] || return 0
	after=$(out_drops) || after=''
	if [ "${after:-0}" -le "$before" ]; then
		journal "result refusal-probe rc=1 not-dropped"
		fail "the mount failed, but the out drop counter did not rise ($before -> $after)"
	fi
	journal "result refusal-probe rc=0"
	say "PASS refusal-probe (mount refused, out drops $before -> $after)"
}

do_umount() {
	local mnt=$RUNDIR/mnt-$MNT
	[ -n "$MNT" ] || usage
	if need_holder && ! mounted "$mnt"; then
		say "$mnt is not mounted"
		return 0
	fi
	journal "intent umount-$MNT"
	cmd in_ns timeout 60 umount "$mnt" || true
	[ "$APPLY" = 1 ] || return 0
	if mounted "$mnt"; then
		journal "result umount-$MNT rc=1"
		say "FAIL umount $mnt: still mounted; kept and PINNED (section 5a); never forced or lazy" >&2
		exit 3
	fi
	journal "result umount-$MNT rc=0"
	say "PASS umount $mnt (first try)"
}

workload() {
	local args
	[ -n "$MNT" ] && [ ${#EXTRA[@]} -ge 1 ] || usage
	need_holder || true
	args=(python3 "$PY" "${EXTRA[0]}" --dir "$RUNDIR/mnt-$MNT")
	[ -z "$OTHER" ] || args+=(--other "$RUNDIR/mnt-$OTHER")
	args+=("${EXTRA[@]:1}")
	say "+ in_ns ${args[*]}"
	[ "$APPLY" = 1 ] || return 0
	journal "intent workload ${EXTRA[0]} mnt-$MNT"
	in_ns "${args[@]}" 2>&1 | tee -a "$RUNDIR/client.log"
}

mountstats() {
	holder_ok || fail "no live holder"
	awk -v d="$RUNDIR/" '$1 == "device" { keep = (index($5 "/", d) == 1) } keep' "$PROC/$(holder_pid)/mountstats"
}

ns_down() {
	local pid mounts i
	holder_ok || {
		say "no live holder"
		return 0
	}
	pid=$(holder_pid)
	mounts=$(ns_mounts)
	if [ -n "$mounts" ]; then
		say "PINNED: the namespace still holds $(tr '\n' ' ' <<<"$mounts"); holder $pid kept" >&2
		exit 3
	fi
	journal "intent ns-down pid=$pid"
	cmd kill -TERM -- "-$pid"
	[ "$APPLY" = 1 ] || return 0
	for ((i = 0; i < 50; i++)); do
		kill -0 "$pid" 2>/dev/null || break
		sleep 0.1
	done
	kill -0 "$pid" 2>/dev/null && fail "holder $pid still runs after SIGTERM"
	rm -f "$RUNDIR/holder.pid"
	journal "result ns-down rc=0"
	say "PASS ns-down"
}

status() {
	if holder_ok; then
		say "HOLDER $(holder_pid)"
		ns_mounts | sed 's/^/MOUNT /'
	else
		say "HOLDER none"
	fi
	[ -f "$RUNDIR/client.journal" ] && sed 's/^/journal: /' "$RUNDIR/client.journal"
	return 0
}

main() {
	parse "$@"
	[ "$APPLY" = 1 ] || [ "$ACTION" = status ] || [ "$ACTION" = mountstats ] || say "DRY RUN: nothing is changed (add --apply)"
	case $ACTION in
	ns-up) ns_up ;;
	mount) do_mount ;;
	refusal-probe) refusal_probe ;;
	workload) workload ;;
	umount) do_umount ;;
	mountstats) mountstats ;;
	ns-down) ns_down ;;
	status) status ;;
	*) usage ;;
	esac
	dry_run_end $?
}

# dry_run_end RC (task bc5): a dry run that passed ends with its own line,
# never the PASS line of an apply; status and mountstats only read. Returns RC.
dry_run_end() {
	case $ACTION in status | mountstats) return "$1" ;; esac
	[ "$1" != 0 ] || [ "$APPLY" = 1 ] || say "RESULT DRY RUN $ACTION: nothing was done"
	return "$1"
}

main "$@"
