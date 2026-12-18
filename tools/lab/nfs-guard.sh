# shellcheck shell=bash
# nfs-guard.sh (task 665): keeps lab NFS test mounts from hanging the host.
#
# Sourced by every tools/lab/nfs*.sh script that mounts NFS. On 2026-12-17 a
# hung soft loopback mount under /home/paul/tmp froze the orchestrator and the
# file manager in state D for 47 minutes. Three rules follow:
#
# 1. Private mount namespace. nfs_guard_enter re-runs the script under
#    "unshare --mount --propagation private" (through sudo -n for a normal
#    user, then back to the caller's uid and the user's configured groups
#    with setpriv --init-groups). The test mount exists only in that
#    namespace: no file manager, indexer or shell of the host sees it, and
#    the kernel detaches it when the run ends. Only an allowlist of
#    variables crosses (HFS_*, PATH, HOME, locale, TMPDIR, Go build paths),
#    through a mode-0600 file, never on a command line.
# 2. Mount point under /var/tmp or /run only. nfs_guard_mktemp makes the
#    run directory (and with it the mount point) under HFS_NFS_RUN_BASE,
#    default /var/tmp, after realpath: a symlink is followed, and the base
#    is accepted only if its target is under /var/tmp or /run. Anywhere
#    else (for example /home, or a TMPDIR under /home) is refused. TMPDIR is
#    not used for run directories (nfs3's repeat summary log still uses it).
# 3. Watchdog. nfs_guard_watchdog_start starts a background loop. Progress
#    is a line the script prints (say calls nfs_guard_progress) or a reply
#    from the server: bytes_recv of the per-op lines for this run's NFS
#    mounts in /proc/self/mountstats grew (so a slow step that still gets
#    answers, such as a 900 s rm -rf, is not stopped). bytes_sent does not
#    count: a soft-mount RPC that timed out without a reply adds to it.
#    After HFS_NFS_WATCHDOG seconds without progress it stops this run's
#    own server (the PID recorded with nfs_guard_server, checked against
#    /proc/PID/cmdline): SIGTERM (with
#    SIGCONT, so a stopped server gets it), then after
#    HFS_NFS_WATCHDOG_GRACE seconds SIGQUIT (the Go runtime prints every
#    goroutine to the server's stderr and exits), then SIGKILL as a last
#    resort. With the server gone the soft mount answers errors, the
#    blocked step fails, and the script's cleanup unmounts normally (the
#    normal unmount is still the first try). Without a recorded server
#    (knfsd runs) the watchdog only reports.
#
# Hard mounts (task 865; docs/lab/NFS7-window-plan.md section 5): stopping
# the server is right only for the soft mounts this guard serves. A hard
# mount retries a stopped server, and every JUKEBOX answer, without end, so
# a watchdog for a hard mount must FAIL the server, not stop it: SIGUSR1 to
# "homelabfs nfs-serve" (it declares "fail_for_good":true in its ready line)
# blocks the volume for good while the listener stays up, and every volume
# call then answers NFS3ERR_IO, also while the drill hold (SIGUSR2) has the
# authority revoked. If the daemon is hung or gone, it is replaced on the
# same address by "nfs-serve --refuse-all", which opens no volume and
# answers every volume call NFS3ERR_IO. The hard mount then gets an error
# reply and unmounts normally. This guard's SIGTERM path is not used for a
# hard mount; hard mounts are never used on the laptop.
#
# Environment:
#   HFS_NFS_RUN_BASE        base of run directories (default /var/tmp); must
#                           resolve under /var/tmp or /run
#   HFS_NFS_WATCHDOG        seconds without progress (default: the script's)
#   HFS_NFS_WATCHDOG_GRACE  seconds between the signals (default 10)
#   HFS_NFS_GUARD_HOST_NS, HFS_NFS_GUARD_PID  set by the guard inside the
#                           namespace; a caller's values are dropped
#
# The checks guard against mistakes, not against a hostile caller.

# Variables that cross into the namespace: an allowlist, fail closed
# (review 665). Everything else, tokens and keys included, stays outside.
# HFS_NFS_GUARD_* are set by the guard itself, never taken from the caller.
_nfs_guard_allowed() {
	[[ $1 =~ ^[A-Za-z_][A-Za-z0-9_]*$ ]] || return 1
	case "$1" in
	HFS_NFS_GUARD_*) return 1 ;;
	HFS_* | PATH | HOME | USER | LOGNAME | LANG | LANGUAGE | LC_* | TERM | TZ | TMPDIR) return 0 ;;
	GOCACHE | GOPATH | GOMODCACHE | GOFLAGS | GOTOOLCHAIN | GOROOT) return 0 ;;
	esac
	return 1
}

_NFS_GUARD_LOADER='source "$1" && _nfs_guard_load "$@"'

# nfs_guard_enter SCRIPT ARGS...: return if this shell already runs in the
# private mount namespace nfs_guard_enter made; otherwise exec SCRIPT there.
#
# No environment value goes on a command line (ps, /proc/PID/cmdline and
# sudo's log would show it): the allowlisted variables are written, NUL
# separated, to a mode-0600 file in a private mktemp directory. The command
# line carries only that file's path; _nfs_guard_load reads it back after
# the privilege drop, removes it, and starts SCRIPT with exactly those
# variables.
nfs_guard_enter() {
	local self=$1 mine guard dir file kv
	shift
	mine=$(readlink /proc/self/ns/mnt 2>/dev/null)
	[ -n "$mine" ] || { printf 'FAIL preflight: cannot read /proc/self/ns/mnt\n'; exit 1; }
	nfs_guard_in_private_ns && return 0
	command -v unshare >/dev/null || { printf 'FAIL preflight: unshare missing (util-linux)\n'; exit 1; }
	guard=$(realpath -e -- "${BASH_SOURCE[0]}") || { printf 'FAIL preflight: cannot find nfs-guard.sh\n'; exit 1; }
	dir=$(umask 077 && mktemp -d) || { printf 'FAIL preflight: mktemp for the environment hand-over\n'; exit 1; }
	file=$dir/env
	(
		umask 077
		{
			while IFS= read -r -d '' kv; do
				_nfs_guard_allowed "${kv%%=*}" && printf '%s\0' "$kv"
			done < <(env -0)
			printf 'HFS_NFS_GUARD_HOST_NS=%s\0' "$mine"
		} >"$file"
	) || { rm -rf -- "$dir"; printf 'FAIL preflight: cannot write the environment hand-over\n'; exit 1; }
	if [ "$(id -u)" = 0 ]; then
		exec unshare --mount --propagation private -- bash -c "$_NFS_GUARD_LOADER" nfs-guard "$guard" "$file" "$self" "$@"
	fi
	command -v setpriv >/dev/null || { rm -rf -- "$dir"; printf 'FAIL preflight: setpriv missing (util-linux)\n'; exit 1; }
	sudo -n true 2>/dev/null || { rm -rf -- "$dir"; printf 'FAIL preflight: passwordless sudo (sudo -n) is needed for the private mount namespace\n'; exit 1; }
	# setpriv --init-groups gives the user's configured groups (/etc/group),
	# not groups added to the login session later (newgrp).
	exec sudo -n -- unshare --mount --propagation private -- \
		setpriv --reuid "$(id -u)" --regid "$(id -g)" --init-groups -- \
		bash -c "$_NFS_GUARD_LOADER" nfs-guard "$guard" "$file" "$self" "$@"
}

# _nfs_guard_load GUARD FILE SCRIPT ARGS...: inside the namespace, after the
# privilege drop. FILE must be a mode-0600 regular file of this uid.
_nfs_guard_load() {
	local file=$2 self=$3 kv v
	shift 3
	local -a keep=()
	if [ ! -f "$file" ] || [ -L "$file" ] || [ "$(stat -c '%u %a' -- "$file")" != "$(id -u) 600" ]; then
		printf 'FAIL preflight: environment hand-over %s is not a private file of this user\n' "$file"
		exit 1
	fi
	while IFS= read -r -d '' kv; do keep+=("$kv"); done <"$file"
	rm -f -- "$file"
	rmdir -- "${file%/*}" 2>/dev/null
	for v in $(compgen -e); do unset "$v" 2>/dev/null; done
	for kv in "${keep[@]}"; do
		v=${kv%%=*}
		[ "$v" = HFS_NFS_GUARD_HOST_NS ] || _nfs_guard_allowed "$v" || continue
		export "$kv"
	done
	# exec keeps the PID: the script's $$ equals HFS_NFS_GUARD_PID, which a
	# stale or preset variable from anywhere else cannot match.
	export HFS_NFS_GUARD_PID=$$
	exec bash "$self" "$@"
}

# nfs_guard_in_private_ns: true inside the namespace nfs_guard_enter made.
nfs_guard_in_private_ns() {
	local mine
	mine=$(readlink /proc/self/ns/mnt 2>/dev/null)
	[ -n "$mine" ] && [ -n "${HFS_NFS_GUARD_HOST_NS:-}" ] && [ "$HFS_NFS_GUARD_HOST_NS" != "$mine" ] &&
		[ "${HFS_NFS_GUARD_PID:-}" = "$$" ]
}

# nfs_guard_run_base: print the resolved run base, or fail with a reason.
nfs_guard_run_base() {
	local base=${HFS_NFS_RUN_BASE:-/var/tmp} real
	real=$(realpath -e -- "$base" 2>/dev/null) || { printf 'HFS_NFS_RUN_BASE %s does not exist\n' "$base" >&2; return 1; }
	[ -d "$real" ] || { printf 'HFS_NFS_RUN_BASE %s is not a directory\n' "$base" >&2; return 1; }
	case "$real/" in
	/var/tmp/* | /run/*) ;;
	*)
		printf 'HFS_NFS_RUN_BASE %s resolves to %s, not under /var/tmp or /run\n' "$base" "$real" >&2
		return 1
		;;
	esac
	printf '%s\n' "$real"
}

# nfs_guard_mktemp NAME: make and print a run directory NAME.XXXXXX under the
# run base. Inside the private namespace only.
nfs_guard_mktemp() {
	local base
	nfs_guard_in_private_ns || { printf 'not in the private mount namespace (call nfs_guard_enter first)\n' >&2; return 1; }
	base=$(nfs_guard_run_base) || return 1
	mktemp -d "$base/$1.XXXXXX"
}

# nfs_guard_progress: record progress for the watchdog (no fork).
nfs_guard_progress() {
	[ -n "${NFS_GUARD_DIR:-}" ] || return 0
	printf '%(%s)T\n' -1 >"$NFS_GUARD_DIR/progress" 2>/dev/null
	return 0
}

# nfs_guard_server PID: the run's current server (empty: none).
nfs_guard_server() {
	[ -n "${NFS_GUARD_DIR:-}" ] || return 0
	if [ -n "$1" ]; then
		printf '%s\n' "$1" >"$NFS_GUARD_DIR/server.pid"
	else
		rm -f "$NFS_GUARD_DIR/server.pid"
	fi
	nfs_guard_progress
}

# nfs_guard_watchdog_start DIR MATCH DEFAULT_SECONDS: start the watchdog.
# DIR holds its state and watchdog.log; MATCH must appear in the server's
# /proc/PID/cmdline (spaces for NULs) before any signal is sent.
nfs_guard_watchdog_start() {
	NFS_GUARD_DIR=$1
	local match=$2 limit=${HFS_NFS_WATCHDOG:-$3} grace=${HFS_NFS_WATCHDOG_GRACE:-10}
	case "$limit" in '' | *[!0-9]* | 0) printf 'HFS_NFS_WATCHDOG must be a positive whole number of seconds\n' >&2; return 1 ;; esac
	case "$grace" in '' | *[!0-9]* | 0) printf 'HFS_NFS_WATCHDOG_GRACE must be a positive whole number of seconds\n' >&2; return 1 ;; esac
	nfs_guard_progress
	_nfs_guard_watch "$$" "$match" "$limit" "$grace" &
	NFS_GUARD_WD_PID=$!
}

# nfs_guard_watchdog_stop: stop the watchdog (cleanup calls it first).
nfs_guard_watchdog_stop() {
	[ -n "${NFS_GUARD_WD_PID:-}" ] || return 0
	kill -TERM "$NFS_GUARD_WD_PID" 2>/dev/null
	wait "$NFS_GUARD_WD_PID" 2>/dev/null
	NFS_GUARD_WD_PID=
	return 0
}

_nfs_guard_log() {
	printf 'WATCHDOG %s\n' "$*"
	printf '%(%F %T)T %s\n' -1 "$*" >>"$NFS_GUARD_DIR/watchdog.log"
}

# _nfs_guard_alive PID MATCH: PID is alive and is this run's server.
_nfs_guard_alive() {
	kill -0 "$1" 2>/dev/null || return 1
	tr '\0' ' ' <"/proc/$1/cmdline" 2>/dev/null | grep -qF -- "$2"
}

# _nfs_guard_gone PID SECONDS: wait up to SECONDS for PID to exit.
_nfs_guard_gone() {
	local i
	for ((i = 0; i < $2 * 10; i++)); do
		_nfs_guard_running "$1" || return 0
		sleep 0.1
	done
	! _nfs_guard_running "$1"
}

# _nfs_guard_rx DIR [MOUNTSTATS]: bytes received in replies on the NFS
# mounts under DIR. Per-op lines are "OP: ops ntrans timeouts bytes_sent
# bytes_recv queue rtt execute [errors]"; $6 is bytes_recv. bytes_sent ($5)
# also grows for a soft-mount RPC that timed out without a reply, so it is
# not progress.
_nfs_guard_rx() {
	awk -v d="$1/" '
		$1 == "device" { keep = (index($5 "/", d) == 1) && ($8 ~ /^nfs/); next }
		keep && $1 ~ /^[A-Z_0-9]+:$/ && NF >= 9 { s += $6 }
		END { printf "%d\n", s }' "${2:-/proc/self/mountstats}" 2>/dev/null
}

# _nfs_guard_running PID: PID exists and is not a zombie (a script that has
# exited but is not yet reaped must not keep its watchdog alive).
_nfs_guard_running() {
	local stat
	stat=$(cat "/proc/$1/stat" 2>/dev/null) || return 1
	stat=${stat##*) }
	[ "${stat%% *}" != Z ]
}

_nfs_guard_watch() {
	local owner=$1 match=$2 limit=$3 grace=$4 now last pid rx prev_rx=
	trap - EXIT INT
	trap 'exit 0' TERM
	while _nfs_guard_running "$owner"; do
		sleep 1
		printf -v now '%(%s)T' -1
		rx=$(_nfs_guard_rx "$NFS_GUARD_DIR" "${NFS_GUARD_MOUNTSTATS:-/proc/self/mountstats}")
		if [ -n "$rx" ] && [ "$rx" != "$prev_rx" ]; then
			[ -n "$prev_rx" ] && printf '%s\n' "$now" >"$NFS_GUARD_DIR/progress"
			prev_rx=$rx
		fi
		last=$(cat "$NFS_GUARD_DIR/progress" 2>/dev/null)
		case "$last" in '' | *[!0-9]*) last=$now ;; esac
		[ $((now - last)) -lt "$limit" ] && continue
		pid=$(cat "$NFS_GUARD_DIR/server.pid" 2>/dev/null)
		if [ -z "$pid" ]; then
			_nfs_guard_log "no progress for $((now - last)) s; no hfs server of this run to stop"
		elif ! _nfs_guard_alive "$pid" "$match"; then
			_nfs_guard_log "no progress for $((now - last)) s; PID $pid is not this run's live server; not signalled"
		else
			_nfs_guard_log "no progress for $((now - last)) s; SIGTERM to server PID $pid"
			kill -TERM "$pid" 2>/dev/null
			kill -CONT "$pid" 2>/dev/null
			if ! _nfs_guard_gone "$pid" "$grace"; then
				_nfs_guard_log "server PID $pid still running after $grace s; SIGQUIT (goroutine dump to its stderr)"
				kill -QUIT "$pid" 2>/dev/null
				if ! _nfs_guard_gone "$pid" "$grace"; then
					_nfs_guard_log "server PID $pid still running after SIGQUIT; SIGKILL"
					kill -KILL "$pid" 2>/dev/null
				fi
			fi
			_nfs_guard_log "server PID $pid stopped; the mount now answers errors and can be unmounted normally"
		fi
		# Count the stop as progress: fire again only after a new quiet period.
		printf '%s\n' "$now" >"$NFS_GUARD_DIR/progress"
	done
}
