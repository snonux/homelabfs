#!/bin/sh
# fence-host.sh (task 7b5): the f3 side of the isolated fence exercise
# (docs/lab/Fence-exercise-sheet.md). Runs as root, always on stdin:
#     ssh f3 'doas -n /bin/sh -s -- ACTION ARGS' < tools/lab/fence-host.sh
# No argument may be a VM name: the installed helper counts every process
# with the guest's name as a word as the guest, and "rocky" as Rocky.
#
# Read-only:
#   facts                 every fact Fence-exercise.md lists first; one "OK",
#                         "NOTE" or "BAD" line each; exit 1 on any BAD. Its
#                         probes are own processes of about 3 s, longer only on
#                         a busy host (a minute at most), and one shared file
#                         (/COPYRIGHT) that is locked but never written
#   before-stop           with Rocky running: whatever would bar its restart, and
#                         "AFTER-STOP BYTES", the memory left once it is down
#   timing                vm list, five times
#   rocky-down            exit 0 only if nothing on f3 shows Rocky or hfs-zq3-*
#   guests-down           the same for hfs-test0..2
#   guest                 "PID START" of the running hfs-test0, or exit 1
#   launch-dump           the helper's launch records (text, no secrets)
# Changing, dry run unless the last argument is "apply":
#   install-dirs RUN      /var/db/homelabfs-fence with bin, launch and lock
#   install-finish RUN SHA256 KEYBLOB   check the uploaded helper, enable the key
#   key-off RUN KEYBLOB   remove exactly that key line
#   remove RUN            remove exactly what install-* and the helper made
#   suspend|resume PID START   SIGSTOP or SIGCONT for hfs-test0's exact bhyve
#   drop-waiter PID       SIGKILL for the helper's `pwait -v PID`
# It starts and stops no VM and never signals another VM's process.
# Exit: 0 done, 1 a check failed, 2 refused.
set -eu
umask 077
LC_ALL=C TZ=UTC
export LC_ALL TZ
# The helper's own PATH, so a command found here is found there.
PATH=/sbin:/bin:/usr/sbin:/usr/bin:/usr/local/sbin:/usr/local/bin
export PATH
P=
ROOT=$P/var/db/homelabfs-fence
LAB=$P/zroot/bhyve/homelabfs-lab
VMM=$P/dev/vmm
HELPER=$ROOT/bin/hfs-fence-host
GUEST=hfs-test0
MAXLIST=1.5
BAD=0

refuse() {
	echo "REFUSED $*" >&2
	exit 2
}
ok() { echo "OK $*"; }
note() { echo "NOTE $*"; }
bad() {
	echo "BAD $*"
	BAD=1
}
check() { # check NAME WANT GOT
	if [ "$2" = "$3" ]; then ok "$1: $3"; else bad "$1: '$3', want '$2'"; fi
}
match() { printf '%s\n' "$1" | grep -Eqx -- "$2"; }
cmd() {
	echo "+ $*"
	[ "$APPLY" = 0 ] || "$@"
}

# --- what runs ----------------------------------------------------------------

vm_state() {
	rows=$(vm list) || refuse 'vm list failed'
	printf '%s\n' "$rows" | awk -v n="$1" '$1 == n {c++; s = $NF} END {if (c != 1) exit 1; print s}' || refuse "no single vm list row for $1"
}

# named NAME [prefix]: processes with that word, split as the helper does.
named() {
	table=$(ps -ax -ww -o pid= -o args=) || refuse 'ps failed'
	printf '%s\n' "$table" | awk -v n="$1" -v prefix="${2-}" -v self="$HELPER" '{
		line = $0; sub(/^[ \t]+/, "", line)
		k = split(line, w, /[ \t:]+/); found = 0
		for (i = 2; i <= k; i++) {
			if (w[i] == n || (prefix != "" && index(w[i], n) == 1)) found = 1
			if (w[i] == self) next
		}
		if (found) print line }'
}
contexts() {
	[ -e "$VMM" ] || return 0
	ls "$VMM" || refuse "cannot list $VMM"
}
# down NAME: no vm-bhyve state, vmm context or process shows it. A guest that
# ran when f3 crashed is down too: vm-bhyve then says "Locked (HOST)" for the
# run.lock it left. Rocky must be "Stopped": vms.sh starts it from nothing else.
down() {
	state=$(vm_state "$1")
	if [ "$1" != rocky ] && [ "$state" = "($(hostname))" ]; then
		note "vm list $1: Locked $state, a run.lock left by a crash of this host"
	else
		check "vm list $1" Stopped "$state"
	fi
	ctx=$(contexts)
	if printf '%s\n' "$ctx" | grep -Fqx -- "$1"; then bad "vmm context $1"; else ok "no vmm context $1"; fi
	procs=$(named "$1")
	if [ -n "$procs" ]; then bad "processes name $1: $procs"; else ok "no process names $1"; fi
}
# in_flight WHOM: a vms.sh call cut on the workstation may still go on here, and
# then start or stop a VM after this check.
in_flight() {
	table=$(ps -ax -ww -o pid= -o args=) || refuse 'ps failed'
	calls=$(printf '%s\n' "$table" | grep -E -- "-- '?(start|stop)-($1)'?( |\$)" || true)
	if [ -n "$calls" ]; then bad "lifecycle call still runs: $calls"; else ok 'no lifecycle call runs'; fi
}
no_zq3() {
	ctx=$(contexts)
	zq3=$(printf '%s\n' "$ctx" | grep '^hfs-zq3-' || true)$(named hfs-zq3- prefix)
	if [ -n "$zq3" ]; then bad "direct launch: $zq3"; else ok 'no hfs-zq3 launch'; fi
}
rocky_down() {
	in_flight rocky
	down rocky
	no_zq3
}
guests_down() {
	in_flight 'lab|guest0'
	for g in hfs-test0 hfs-test1 hfs-test2; do down "$g"; done
}

# after_stop: the memory f3 has once Rocky is down: free pages, the ARC above
# its floor and what Rocky's bhyve really holds. That is its RSS or, if larger,
# the resident pages of its largest memory object, the guest's memory: the RSS
# leaves out the pages that bhyve has no mapping for just now, half of them on
# 2026-12-23. One object only (PRES of procstat -v, the same number in each of
# its mappings), so no page counts twice. Inactive pages in general are left
# out: they may be Rocky's. Rocky's part is read first, so a page that it takes
# meanwhile counts too little, not twice.
number() { # number CMD...: its output if that is one number, else "unread"
	n=$("$@" 2>/dev/null | tr -d ' ') || n=
	if match "$n" '[0-9]{1,15}'; then echo "$n"; else echo unread; fi
}
# guest_pages PID: the resident pages of the largest anonymous ("sw") object
# that PID maps. Columns: PID START END PRT RES PRES REF SHD FLAG TP.
guest_pages() {
	procstat -v "$1" | awk '$1 ~ /^[0-9]+$/ && $10 == "sw" && $6 ~ /^[0-9]+$/ && $6 + 0 > max {max = $6 + 0} END {if (max) printf "%d\n", max}'
}
after_stop() {
	pid=$(vm_state rocky | tr -d '()')
	match "$pid" '[1-9][0-9]{1,9}' || { bad "memory was not read: Rocky has no pid: $pid"; return 0; }
	rss=$(number ps -p "$pid" -o rss=)
	object=$(number guest_pages "$pid")
	page=$(number sysctl -n hw.pagesize)
	free=$(number sysctl -n vm.stats.vm.v_free_count)
	arc=$(number sysctl -n kstat.zfs.misc.arcstats.size)
	floor=$(number sysctl -n kstat.zfs.misc.arcstats.c_min)
	echo "memory: RSS of Rocky's bhyve $rss KiB, its largest object $object pages, $free free pages of $page, ARC $arc, its floor $floor"
	case " $rss $object $page $free $arc $floor " in
	*unread* | ' 0 '*) bad 'memory was not read'; return 0 ;;
	esac
	above=$((arc - floor))
	[ "$above" -gt 0 ] || above=0
	held=$((rss * 1024))
	[ "$((object * page))" -le "$held" ] || held=$((object * page))
	echo "AFTER-STOP $((held + free * page + above))"
}
# before_stop: the checks of rocky-down and guests-down that Rocky's own
# running bhyve does not answer. What they find would keep Rocky down.
before_stop() {
	in_flight rocky
	guests_down
	no_zq3
	# Two steps, not one pipe: the filter's own command line names rocky, and in
	# a pipe it may already run when named reads the processes.
	others=$(named rocky)
	others=$(printf '%s\n' "$others" | grep -Ev '^([0-9]+ (bhyve: rocky \(bhyve\)|.*/vm _run rocky *))?$' || true)
	if [ -n "$others" ]; then bad "close these sessions, they name rocky: $others"; else ok 'only bhyve and vm-bhyve name rocky'; fi
	after_stop
}

start_of() { ps -ww -p "$1" -o lstart= | awk 'NF {$1 = $1; gsub(/ /, "_"); print}'; }
guest() {
	pid=$(vm_state "$GUEST" | tr -d '()')
	match "$pid" '[1-9][0-9]{1,9}' || refuse "$GUEST is not running: $pid"
	echo "$pid $(start_of "$pid")"
}
# the_guest PID START: PID is hfs-test0's bhyve of that start, nothing else.
the_guest() {
	match "$1" '[1-9][0-9]{1,9}' || refuse 'pid'
	args=$(ps -ww -p "$1" -o args=) || refuse "no process $1"
	[ "$args" = "bhyve: $GUEST (bhyve)" ] || refuse "process $1 is '$args'"
	[ "$(start_of "$1")" = "$2" ] || refuse "process $1 has another start"
	[ "$(procstat -b "$1" | awk 'NR == 2 {print $NF}')" = /usr/sbin/bhyve ] || refuse "process $1 is not bhyve"
}
suspend() {
	the_guest "$1" "$2"
	cmd kill -STOP "$1"
	[ "$APPLY" = 1 ] || return 0
	sleep 1
	state=$(ps -p "$1" -o state=)
	case $state in T*) ok "suspended $1" ;; *) bad "state $state after SIGSTOP" ;; esac
}
resume() {
	# Gone already: nothing is left to continue.
	if ! ps -p "$1" -o pid= >/dev/null; then ok "process $1 is gone"; return 0; fi
	the_guest "$1" "$2"
	cmd kill -CONT "$1"
	ok "continued $1"
}
drop_waiter() {
	match "$1" '[1-9][0-9]{1,9}' || refuse 'pid'
	n=$(pgrep -fx "pwait -v $1" | wc -l | tr -d ' ')
	[ "$n" = 1 ] || refuse "$n waiters for $1, want 1"
	cmd pkill -KILL -fx "pwait -v $1"
}

# --- facts --------------------------------------------------------------------

timing() {
	max=0
	for i in 1 2 3 4 5; do
		t=$({ time -p vm list >/dev/null; } 2>&1 | awk '$1 == "real" {print $2}')
		match "$t" '[0-9]+\.[0-9]+' || { bad "vm list run $i: no time"; return 0; }
		echo "vm list run $i: $t s"
		max=$(printf '%s %s\n' "$max" "$t" | awk '{print ($2 > $1) ? $2 : $1}')
	done
	if printf '%s\n' "$max" | awk -v m="$MAXLIST" '{exit !($1 <= m)}'; then
		ok "slowest vm list $max s (limit $MAXLIST; arm fails at about 2)"
	else
		bad "slowest vm list $max s, limit $MAXLIST"
	fi
}
real_dir() { check "$1 type and owner" 'Directory 0' "$(stat -f '%HT %u' "$1" 2>&1)"; }

# The child ends when pwait has been looked at, not after a fixed time: on a busy host it was
# gone before the second ps, which then showed nothing. It also ends when this script is gone
# (a lost ssh), and after a minute at the latest: `remove` refuses while a pwait -v runs.
probe_pwait() {
	d=$(mktemp -d) || refuse mktemp
	(i=0; while [ ! -e "$d/seen" ] && kill -0 $$ 2>/dev/null && [ "$i" -lt 60 ]; do sleep 1; i=$((i + 1)); done; exit 1) </dev/null &
	child=$!
	pwait -v "$child" </dev/null >"$d/out" 2>&1 &
	waiter=$!
	i=0
	until w=$(ps -p "$waiter" -o wchan= | tr -d ' '); [ "$w" = kqread ] || [ "$i" -ge 10 ]; do
		sleep 1
		i=$((i + 1))
	done
	check 'pwait wchan' kqread "$w"
	check 'pwait command line' "pwait -v $child" "$(ps -ww -p "$waiter" -o args=)"
	: >"$d/seen"
	wait "$waiter" || true
	check 'pwait -v output' "$child: exited with status 1." "$(cat "$d/out")"
	wait "$child" || true
	rm -f "$d/out" "$d/seen"
	rmdir "$d"
}
# The detached child must not hold the lock once lockf has returned.
probe_lockf() {
	f=$P/COPYRIGHT
	if ! lockf -kn -t 2 "$f" daemon -f sleep 3 </dev/null; then bad 'lockf -kn with daemon -f failed'; return 0; fi
	if lockf -kn -t 0 "$f" true </dev/null; then ok 'lockf: a detached child does not hold the lock'; else bad 'lockf: the lock is still held'; fi
}

facts() {
	echo "== $(date -u +%Y-%m-%dT%H:%M:%SZ) $(uname -r)"
	check 'uid' 0 "$(id -u)"
	check 'kern.boot_id bytes' 16 "$(sysctl -b kern.boot_id | wc -c | tr -d ' ')"
	missing=
	for c in awk cat chmod chown cmp cp cut daemon date find getent grep hostname id kill lockf ls mkdir mktemp mv od pgrep pkill procstat ps pwait rm rmdir sed sha256 sleep stat sync sysctl sysrc tail tee time timeout touch tr vm wc zfs; do
		command -v "$c" >/dev/null || missing="$missing $c"
	done
	check 'commands missing in the helper PATH' '' "$missing"
	probe_pwait
	probe_lockf
	for d in /var /var/db /zroot /zroot/bhyve; do real_dir "$P$d"; done
	real_dir "$LAB"
	real_dir "$LAB/$GUEST"
	conf=$LAB/$GUEST/$GUEST.conf
	check 'guest config type and owner' 'Regular File 0' "$(stat -f '%HT %u' "$conf" 2>&1)"
	check 'guest memory' 2G "$(sysrc -f "$conf" -n memory)"
	if match "$(sysrc -f "$conf" -n uuid)" '[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}'; then ok 'guest uuid is lower-case and complete'; else bad 'guest uuid'; fi
	for f in disk0.img disk1.img; do check "guest $f" 'Regular File' "$(stat -f '%HT' "$LAB/$GUEST/$f" 2>&1)"; done
	rows=$(vm list)
	check 'guest vm list row' "$GUEST hfslab No Stopped" "$(printf '%s\n' "$rows" | awk -v n="$GUEST" '$1 == n {print $1, $2, $(NF-1), $NF}')"
	timing
	# bhyve's exit status after the guest's last clean stop.
	last=$(awk '/bhyve exited with status/ {s = $NF} / stopped$/ {l = s} END {print l}' "$LAB/$GUEST/vm-bhyve.log" 2>/dev/null || true)
	if [ -n "$last" ]; then check 'exit status of the last guest stop' 1 "$last"; else note 'no earlier guest stop in vm-bhyve.log: only the clean case shows the exit status'; fi
	# Rocky's running bhyve stands in for the guest's: same tools, same title form.
	pid=$(vm_state rocky | tr -d '()')
	if match "$pid" '[1-9][0-9]{1,9}'; then
		check 'bhyve title' 'bhyve: rocky (bhyve)' "$(ps -ww -p "$pid" -o args=)"
		check 'procstat -b' /usr/sbin/bhyve "$(procstat -b "$pid" | awk 'NR == 2 {print $NF}')"
		if match "$(start_of "$pid")" '[A-Za-z0-9_:]{10,40}'; then ok "ps lstart: $(start_of "$pid")"; else bad "ps lstart: $(start_of "$pid")"; fi
		contexts | grep -Fqx rocky || bad 'running Rocky has no vmm context'
	else
		bad "Rocky is not running: $pid"
	fi
	before_stop
	if [ -e "$ROOT" ] || [ -L "$ROOT" ]; then bad "$ROOT exists: an earlier install or a broker store"; else ok "$ROOT is absent"; fi
	key_file
	check 'authorized_keys type and owner' "Regular File $KEY_USER" "$(stat -f '%HT %Su' "$KEYS" 2>&1)"
	echo "authorized_keys: $(wc -l <"$KEYS" | tr -d ' ') lines, sha256 $(sha256 -q "$KEYS")"
	# A "Match User NAME" block of one other, plainly named user is not about
	# this key. Any other Match (a list, a pattern, a group) still counts, and
	# so does a spelling that sshd takes and this does not (quotes, "=").
	other=$(awk -v user="$KEY_USER" 'tolower($1) ~ /^"?match/ {foreign = tolower($1) == "match" && NF == 3 && tolower($2) == "user" && $3 ~ /^[a-z0-9_-]+$/ && $3 != user}
		!foreign && tolower($1) ~ /^"?authorizedkeysfile/ && !(tolower($1) == "authorizedkeysfile" && NF == 2 && $2 == ".ssh/authorized_keys")' "$P/etc/ssh/sshd_config")
	check 'other AuthorizedKeysFile' '' "$other"
	grep -Ei '^[[:space:]]*(match|allowusers|allowgroups|denyusers|denygroups|forcecommand|pubkeyauthentication)' "$P/etc/ssh/sshd_config" | sed 's/^/sshd_config: /' || true
	ds=$(zfs list -H -o name "$P/var/db") || ds=unknown
	echo "/var/db is on $ds, sync $(zfs get -H -o value sync "$ds" 2>&1)"
}

# --- installation ---------------------------------------------------------------

KEY_USER=paul
key_file() {
	home=$(getent passwd "$KEY_USER" | cut -d: -f6)
	[ -n "$home" ] || refuse "no home for $KEY_USER"
	KEYS=$P$home/.ssh/authorized_keys
	[ -f "$KEYS" ] && [ ! -L "$KEYS" ] || refuse "$KEYS is not a regular file"
}
key_line() {
	match "$2" 'AAAAC3NzaC1lZDI1NTE5[A-Za-z0-9+/]+=*' || refuse 'public key blob'
	# shellcheck disable=SC2016 # sshd's variable, expanded by the login shell.
	LINE=$(printf 'restrict,command="doas -n /bin/sh %s \\"$SSH_ORIGINAL_COMMAND\\"" ssh-ed25519 %s s15-%s' /var/db/homelabfs-fence/bin/hfs-fence-host "$2" "$1")
}
ours() { [ "$(cat "$ROOT/exercise-run" 2>/dev/null)" = "$1" ] || refuse "$ROOT was not installed by $1"; }
# The key file is replaced whole, by a copy made with cp -p (owner and mode).
# The copy goes on every exit, also one that a killed call left.
new_keys() {
	trap 'rm -f "$KEYS.s15"' EXIT
	rm -f "$KEYS.s15"
	cp -p "$KEYS" "$KEYS.s15"
}
swap_keys() { mv "$KEYS.s15" "$KEYS"; }
no_final_newline() { [ -n "$(tail -c 1 "$1")" ]; }

install_dirs() {
	[ ! -e "$ROOT" ] && [ ! -L "$ROOT" ] || refuse "$ROOT exists"
	cmd mkdir -m 0700 "$ROOT"
	[ "$APPLY" = 0 ] || echo "$1" >"$ROOT/exercise-run"
	cmd mkdir -m 0700 "$ROOT/bin" "$ROOT/launch"
	cmd touch "$ROOT/lock"
}
install_finish() {
	match "$2" '[0-9a-f]{64}' || refuse 'sha256'
	key_file
	key_line "$1" "$3"
	if [ "$APPLY" = 0 ]; then
		echo "+ check $HELPER.new is $2, install it root:wheel 0500"
		echo "+ append to $KEYS: $LINE"
		return 0
	fi
	ours "$1"
	[ "$(sha256 -q "$HELPER.new")" = "$2" ] || refuse 'uploaded helper differs'
	! grep -Fqx -- "$LINE" "$KEYS" || refuse 'key line is there already'
	cmd chown root:wheel "$HELPER.new"
	cmd chmod 0500 "$HELPER.new"
	cmd mv "$HELPER.new" "$HELPER"
	cp -p "$KEYS" "$ROOT/authorized_keys.before"
	new_keys
	{ cat "$KEYS"; ! no_final_newline "$KEYS" || echo; printf '%s\n' "$LINE"; } >"$KEYS.s15"
	swap_keys
	ok "installed; key line enabled"
}
key_off() {
	key_file
	key_line "$1" "$2"
	if ! grep -Fqx -- "$LINE" "$KEYS"; then
		[ "$APPLY" = 0 ] || rm -f "$KEYS.s15"
		ok 'key line is not there'
		return 0
	fi
	if [ "$APPLY" = 0 ]; then echo "+ remove from $KEYS: $LINE"; return 0; fi
	new_keys
	grep -Fvx -- "$LINE" "$KEYS" >"$KEYS.s15" || [ $? = 1 ]
	[ "$(wc -l <"$KEYS.s15")" -eq $(($(wc -l <"$KEYS") - 1)) ] || refuse 'more than one line would go'
	# The install added a final newline if there was none: take it back too.
	before=$ROOT/authorized_keys.before
	if [ -s "$before" ] && no_final_newline "$before" && { cat "$before"; echo; } | cmp -s - "$KEYS.s15"; then cat "$before" >"$KEYS.s15"; fi
	swap_keys
	if cmp -s "$KEYS" "$ROOT/authorized_keys.before"; then ok 'authorized_keys is byte-identical to before'; else note 'authorized_keys differs from before the install: read the difference'; fi
}
launch_dump() {
	for f in "$ROOT"/launch/*/*; do
		[ -f "$f" ] || continue
		echo "== ${f#"$ROOT"/launch/}"
		cat "$f"
	done
}
# remove takes only the names the install and the helper make. A broker's
# store in the same place is never removed.
remove() {
	ours "$1"
	for n in ops guard attest audit key allowlist.bin ordinal; do [ ! -e "$ROOT/$n" ] || refuse "$ROOT/$n belongs to a broker store"; done
	left=$(ps -ax -ww -o pid= -o args= | grep -F -e "$HELPER --watch" -e 'pwait -v ' | grep -v grep || true)
	[ -z "$left" ] || refuse "a supervisor still runs: $left"
	guests_down
	[ "$BAD" = 0 ] || refuse 'a guest is not down'
	key_file
	! grep -Fq 'homelabfs-fence/bin/hfs-fence-host' "$KEYS" || refuse 'the key line is still enabled (key-off first)'
	other=$(cd "$ROOT" && find . -mindepth 1 | grep -Evx -e '\./(lock|exercise-run|authorized_keys\.before|bin|bin/hfs-fence-host(\.new)?|launch)' \
		-e '\./launch/[0-9a-f]{32}(/(identity|armed|exit|armed\.new|exit\.new|pwait\.out|pwait\.err|stop\.[0-9a-f]{64}\.[123]))?' || true)
	[ -z "$other" ] || refuse "files this exercise did not make: $other"
	for d in "$ROOT"/launch/*; do
		[ -d "$d" ] || continue
		cmd rm -f "$d"/*
		cmd rmdir "$d"
	done
	cmd rm -f "$HELPER" "$HELPER.new" "$ROOT/lock" "$ROOT/authorized_keys.before"
	cmd rmdir "$ROOT/launch" "$ROOT/bin"
	cmd rm -f "$ROOT/exercise-run"
	cmd rmdir "$ROOT"
	[ "$APPLY" = 0 ] || ok "$ROOT removed"
}

main() {
	APPLY=0
	action=${1-}
	[ $# = 0 ] || shift
	case $action in
	facts | before-stop | timing | rocky-down | guests-down | guest | launch-dump) want=0 ;;
	install-dirs | remove | drop-waiter) want=1 ;;
	key-off | suspend | resume) want=2 ;;
	install-finish) want=3 ;;
	*) refuse "action: $action" ;;
	esac
	if [ $# = $((want + 1)) ] && [ "$want" != 0 ]; then
		eval "last=\${$#}"
		[ "$last" = apply ] || refuse "last argument: $last"
		APPLY=1
	elif [ $# != "$want" ]; then
		refuse "argument count: $action $#"
	fi
	case $action in
	install-* | key-off | remove) match "$1" 'fence-[0-9]{8}-r[0-9]{1,3}' || refuse 'run name' ;;
	esac
	case $action in
	before-stop) before_stop ;;
	rocky-down) rocky_down ;;
	guests-down) guests_down ;;
	launch-dump) launch_dump ;;
	install-dirs) install_dirs "$1" ;;
	install-finish) install_finish "$1" "$2" "$3" ;;
	key-off) key_off "$1" "$2" ;;
	drop-waiter) drop_waiter "$1" ;;
	*) "$action" "$@" ;;
	esac
	exit "$BAD"
}
main "$@"
