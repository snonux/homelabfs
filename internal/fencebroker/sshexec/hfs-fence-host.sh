#!/bin/sh
# HomelabFS fence host helper (task s15), the f3 side of
# internal/fencebroker/sshexec. Installed root-owned at $ROOT/bin/hfs-fence-host
# and reached as an SSH forced command (docs/lab/Fence-exercise.md), or by root
# on f3 itself: the broker (local.go) and, with --locked, the launch guard.
#
# Four fixed verbs, for hfs-test0, hfs-test1 and hfs-test2 only:
#   inspect TOKEN NAME                    read-only enrolment facts
#   arm     TOKEN NAME VM CONF BOOT PID START LAUNCH GUARD
#                                         supervise the exact live launch
#   stop    TOKEN <same eight> REQUEST ATTEMPT
#                                         one graceful "vm stop" of that launch
#   observe TOKEN <same eight>            what the supervisor and host show
# There is no start, reset, poweroff or destroy, and no other target. Anything
# unexpected exits non-zero without the closing "end TOKEN" line, which the
# client treats as no answer. It reports facts; it never declares a fence.
set -eu
umask 077
LC_ALL=C TZ=UTC
export LC_ALL TZ
PATH=/sbin:/bin:/usr/sbin:/usr/bin:/usr/local/sbin:/usr/local/bin
export PATH
ROOT=/var/db/homelabfs-fence
LAB=/zroot/bhyve/homelabfs-lab
VMM=/dev/vmm
SELF=$ROOT/bin/hfs-fence-host
DATASET=zroot/bhyve/homelabfs-lab
# The guard on every launch path of the guests: its digest, or none. No
# vm-bhyve launch path calls the broker's guard yet.
GUARD=none

refuse() {
	echo "refused: $*" >&2
	exit 4
}

# match VALUE ERE: the whole value matches (values never hold a newline).
match() { printf '%s\n' "$1" | grep -Eqx -- "$2"; }

secure_root() {
	for d in / /var /var/db "$ROOT" "$ROOT/bin" "$ROOT/launch"; do
		[ -d "$d" ] && [ ! -L "$d" ] || refuse "$d is not a real directory"
		[ "$(stat -f '%u' "$d")" = 0 ] || refuse "$d is not root-owned"
	done
	[ "$(stat -f '%u:%Op' "$ROOT")" = 0:40700 ] || refuse "$ROOT mode"
	for f in "$SELF" "$ROOT/lock"; do
		[ -f "$f" ] && [ ! -L "$f" ] || refuse "$f is not a regular file"
		[ "$(stat -f '%u' "$f")" = 0 ] || refuse "$f is not root-owned"
	done
}

# boot_id: the kernel's random boot identity; never derived from a clock.
boot_id() {
	b=$(sysctl -b kern.boot_id | od -An -tx1 | tr -d ' \n')
	match "$b" '[0-9a-f]{32}' || refuse 'no kern.boot_id'
	[ "$b" != 00000000000000000000000000000000 ] || refuse 'zero kern.boot_id'
	printf '%s' "$b"
}

# vm_row NAME: "DATASTORE AUTOSTART STATE", STATE Stopped or the bhyve pid.
# Every other vm-bhyve state (Locked, Bootloader, Suspended) is "other".
vm_row() {
	rows=$(timeout 3 vm list) || refuse 'vm list failed'
	printf '%s\n' "$rows" | awk -v n="$1" '
		$1 == n {
			c++; auto = ($0 ~ / Yes( |$)/) ? "yes" : "no"; state = "other"
			if ($NF == "Stopped") state = "Stopped"
			else if ($(NF-1) == "Running" && $NF ~ /^\([0-9]+\)$/) {
				state = $NF; gsub(/[()]/, "", state)
			}
			row = $2 " " auto " " state
		}
		END { if (c != 1) exit 1; print row }' || refuse "no single vm list row for $1"
}

# processes NAME [prefix]: pids of every process with that exact word (or a
# word with that prefix) in its command line or title. FreeBSD shows bhyve as
# "bhyve: NAME (bhyve)", or "N: NAME (N)" when started from a descriptor. No
# form is singled out: an unrelated process that names the VM only delays an
# answer. The helper's own command lines are the one exception.
processes() {
	table=$(ps -ax -ww -o pid= -o args=) || refuse 'ps failed'
	printf '%s\n' "$table" | awk -v n="$1" -v prefix="${2-}" -v self="$SELF" '
		{
			line = $0; sub(/^[ \t]+/, "", line)
			k = split(line, w, /[ \t:]+/); found = 0; own = 0
			for (i = 2; i <= k; i++) {
				if (w[i] == n || (prefix != "" && index(w[i], n) == 1)) found = 1
				if (w[i] == self) own = 1
			}
			if (found && !own) print w[1]
		}'
}

# contexts: the kernel's vmm contexts; /dev/vmm exists only while one does.
contexts() {
	[ -e "$VMM" ] || return 0
	ls "$VMM" || refuse "cannot list $VMM"
}

# has_context NAME: a kernel vmm context of that VM exists.
has_context() {
	names=$(contexts) || exit 4
	printf '%s\n' "$names" | grep -Fqx -- "$1"
}

# rocky_state: Stopped only if nothing on the host shows Rocky or a direct
# hfs-zq3-* launch, which boots Rocky's disk while vm list says Stopped.
rocky_state() {
	row=$(vm_row rocky)
	pids=$(processes rocky)
	zq3=$(processes hfs-zq3- prefix)
	names=$(contexts)
	if [ -n "$pids$zq3" ] || has_context rocky || printf '%s\n' "$names" | grep -q '^hfs-zq3-'; then
		echo running
		return
	fi
	echo "${row##* }"
}

# closed: only the launch guard can start this guest (docs/spec/Fence-store.md,
# "Closing the open paths"). bhyve ends at once without the guard's permit file,
# and vm-bhyve does not run it again after a reboot from inside or a fault. The
# lines must stand exactly so: vm-bhyve does not read the file as sysrc does.
closed() {
	[ "$(grep -c on_restart "$conf")" = 1 ] && grep -Fqx 'on_restart="shutdown"' "$conf" &&
		[ "$(grep -c bhyve_options "$conf")" = 1 ] && grep -Fqx "bhyve_options=\"-k $ROOT/permits/permit-$name\"" "$conf" &&
		[ "$(grep -c on_fault "$conf")" = 0 ]
}

# has_permit: the guard's permit file, or anything in its place, exists. With it
# anyone can start the guest. The guard makes and removes it under this lock, in a
# file system in memory, so that none outlives a power cut.
has_permit() { [ -e "$ROOT/permits/permit-$name" ] || [ -L "$ROOT/permits/permit-$name" ]; }

start_of() { ps -ww -p "$1" -o lstart= | awk 'NF { $1 = $1; gsub(/ /, "_"); print }'; }

config_facts() {
	conf=$LAB/$name/$name.conf
	for d in /zroot /zroot/bhyve "$LAB" "$LAB/$name"; do
		[ -d "$d" ] && [ ! -L "$d" ] || refuse "$d is not a real directory"
		[ "$(stat -f '%u' "$d")" = 0 ] || refuse "$d is not root-owned"
	done
	[ -f "$conf" ] && [ ! -L "$conf" ] || refuse "$conf is not a regular file"
	[ "$(stat -f '%u' "$conf")" = 0 ] || refuse "$conf is not root-owned"
	conf_sha=$(sha256 -q "$conf")
	conf_uuid=$(sysrc -f "$conf" -n uuid)
}

# live: refuse unless the enrolled launch is exactly what runs now.
live() {
	rocky=$(rocky_state)
	[ "$rocky" = Stopped ] || refuse 'Rocky is not stopped'
	config_facts
	[ "$conf_sha" = "$conf_want" ] || refuse 'config changed'
	[ "$conf_uuid" = "$vmid" ] || refuse 'VM UUID differs'
	row=$(vm_row "$name")
	case $row in "hfslab "*" $pid") ;; *) refuse "vm list shows '$row'" ;; esac
	[ "$(start_of "$pid")" = "$start" ] || refuse 'process start differs'
	[ "$(procstat -b "$pid" | awk 'NR == 2 { print $NF }')" = /usr/sbin/bhyve ] || refuse 'pid is not bhyve'
	pids=$(processes "$name")
	printf '%s\n' "$pids" | grep -Fqx -- "$pid" || refuse 'pid does not run this VM'
	has_context "$name" || refuse 'no vmm context'
}

# supervised: the exact waiter recorded by --watch is still waiting.
supervised() {
	[ -f "$dir/armed" ] && [ ! -e "$dir/exit" ] || return 1
	waiter=$(cat "$dir/armed")
	match "$waiter" '[0-9]+' || return 1
	[ "$(ps -ww -p "$waiter" -o args=)" = "pwait -v $pid" ]
}

own_launch() {
	[ -d "$dir" ] && [ ! -L "$dir" ] || refuse 'launch not armed'
	[ "$(cat "$dir/identity")" = "$identity" ] || refuse 'armed identity differs'
}

# watch LAUNCH: runs detached. pwait(1) gets the kernel's exit event for the
# bhyve process; the identity is checked again once it is really waiting, so
# an exit record can only be about the enrolled process.
watch() {
	dir=$ROOT/launch/$1
	read -r name vmid conf_want boot pid start launch guard <"$dir/identity"
	pwait -v "$pid" >"$dir/pwait.out" 2>"$dir/pwait.err" &
	waiter=$!
	n=0
	until [ "$(ps -p "$waiter" -o wchan= | tr -d ' ')" = kqread ]; do
		n=$((n + 1))
		[ "$n" -le 30 ] || refuse 'pwait did not start waiting'
		sleep 0.1
	done
	live
	echo "$waiter" >"$dir/armed.new"
	mv "$dir/armed.new" "$dir/armed"
	wait "$waiter"
	now=$(date +%s)
	status=$(sed -n "s/^$pid: exited with status \([0-9][0-9]*\)\.\$/\1/p" "$dir/pwait.out")
	match "$status" '[0-9]+' || refuse 'no exit status'
	echo "$now $status" >"$dir/exit.new"
	sync
	mv "$dir/exit.new" "$dir/exit"
	sync
}

# inspect: as in observe, what lets a guest start comes before the processes. The
# broker relies on it before it calls a launch of an earlier boot over.
inspect() {
	if has_permit; then echo 'permit=yes'; else echo 'permit=no'; fi
	config_facts
	if closed; then
		echo 'closed=yes'
		echo "launch_guard=$GUARD"
	else
		echo 'closed=no'
		echo 'launch_guard=none'
	fi
	row=$(vm_row "$name")
	set -- $row
	echo "datastore=$1"
	echo "autostart=$2"
	echo "state=$3"
	if [ "$3" != Stopped ] && [ "$3" != other ]; then
		began=$(start_of "$3")
		echo "start=$began"
	fi
	rocky=$(rocky_state)
	echo "rocky=$rocky"
	# What the launch guard asks before it starts the guest: vm list says Stopped
	# from "vm start" on until bhyveload runs.
	pids=$(processes "$name")
	for p in $pids; do echo "process=$p"; done
	if has_context "$name"; then echo 'context=yes'; else echo 'context=no'; fi
	echo "vm=$conf_uuid"
	echo "config=$conf_sha"
	memory=$(sysrc -f "$conf" -n memory)
	echo "memory=$memory"
	guids=$(zfs list -H -p -r -t filesystem,volume -o guid "$DATASET/$name") || refuse 'zfs list failed'
	for g in $guids; do echo "dataset=$g"; done
	for f in "$LAB/$name"/disk[0-9].img; do
		[ -f "$f" ] && [ ! -L "$f" ] || refuse "$f is not a regular file"
		inode=$(stat -f '%i' "$f")
		echo "disk=${f##*/}:$inode"
	done
}

arm() {
	# observe would deny the proof later, with the guest already down for nothing.
	! has_permit || refuse 'a permit file of this guest exists'
	if [ -e "$dir" ]; then
		# A lost reply: the same launch, still supervised, is armed already.
		own_launch
		supervised || refuse 'supervision of this launch was lost'
		live
		echo 'armed=yes'
		return
	fi
	live
	for other in "$ROOT"/launch/*/identity; do
		[ -e "$other" ] || continue
		case "$(cat "$other") " in *" $boot $pid $start "*) refuse 'process already has a launch identity' ;; esac
	done
	mkdir "$dir"
	echo "$identity" >"$dir/identity"
	sync
	daemon -f /bin/sh "$SELF" --watch "$launch"
	n=0
	until supervised; do
		n=$((n + 1))
		[ "$n" -le 40 ] || refuse 'supervisor did not arm'
		sleep 0.1
	done
	echo 'armed=yes'
}

stop() {
	own_launch
	supervised || refuse 'launch is not supervised'
	live
	! has_permit || refuse 'a permit file of this guest exists'
	# One signal per counted attempt: a repeated delivery is refused.
	(set -C; echo "$request $attempt" >"$dir/stop.$request.$attempt") 2>/dev/null || refuse 'attempt already used'
	sync
	timeout 5 vm stop "$name" >/dev/null || refuse 'vm stop failed'
	echo 'signalled=yes'
}

# observe: what lets a guest start comes first, the processes after it. With no
# permit and a closed configuration at the first look, no later start succeeds; an
# earlier one names the guest in the process table that is read next. In the other
# order a start between the two looks is in neither. A second look at the permit
# would add nothing: only root by hand could have made it since then, and could
# as well make it just after the answer.
observe() {
	own_launch
	openings=no
	if has_permit; then openings=yes; fi
	config_facts
	if [ "$conf_sha" != "$conf_want" ]; then openings=yes; fi
	# Without a guard (the exercise) the configuration need not be closed.
	if [ "$guard" != none ] && ! closed; then openings=yes; fi
	exited=no continuous=no status=- stopped=0 no_domain=yes no_replacement=yes
	if [ -f "$dir/exit" ]; then
		read -r stopped status <"$dir/exit"
		exited=yes continuous=yes
	elif supervised; then
		continuous=yes
	fi
	pids=$(processes "$name")
	if [ -n "$pids" ]; then no_domain=no no_replacement=no; fi
	if has_context "$name"; then no_domain=no; fi
	row=$(vm_row "$name")
	case $row in *" Stopped") ;; *) no_replacement=no ;; esac
	if [ "$openings" = yes ]; then no_replacement=no; fi
	echo "exited=$exited"
	echo "continuous=$continuous"
	echo "status=$status"
	echo "stopped=$stopped"
	echo "no_domain=$no_domain"
	echo "no_replacement=$no_replacement"
}

case ${1-} in
--watch)
	[ $# = 2 ] && match "$2" '[0-9a-f]{32}' || exit 2
	secure_root
	watch "$2"
	exit 0
	;;
--locked) shift ;;
*)
	# The one argument, over SSH and locally, is the client's whole command line.
	[ $# = 1 ] || refuse 'one command line expected'
	# Not one ERE: FreeBSD's regex allows at most 255 repetitions.
	case $1 in '' | *[!A-Za-z0-9_:\ -]*) refuse 'command characters' ;; esac
	[ "${#1}" -le 512 ] || refuse 'command length'
	set -f
	set -- $1
	set +f
	case ${1-} in inspect | arm | stop | observe) ;; *) refuse 'unknown verb' ;; esac
	secure_root
	exec lockf -kn -t 2 "$ROOT/lock" /bin/sh "$SELF" --locked "$@"
	;;
esac

verb=$1 token=${2-} name=${3-}
match "$token" '[0-9a-f]{32}' || refuse 'token'
case $name in hfs-test0 | hfs-test1 | hfs-test2) ;; *) refuse 'target is not a lab guest' ;; esac
case $verb:$# in inspect:3 | arm:10 | observe:10 | stop:12) ;; *) refuse 'argument count' ;; esac
if [ "$verb" != inspect ]; then
	vmid=$4 conf_want=$5 boot=$6 pid=$7 start=$8 launch=$9 guard=${10}
	match "$vmid" '[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}' || refuse 'VM UUID'
	match "$conf_want" '[0-9a-f]{64}' || refuse 'config digest'
	match "$boot" '[0-9a-f]{32}' || refuse 'boot id'
	match "$pid" '[1-9][0-9]{1,9}' || refuse 'pid'
	match "$start" '[A-Za-z0-9_:]{10,40}' || refuse 'start'
	match "$launch" '[0-9a-f]{32}' || refuse 'launch'
	match "$guard" 'none|[0-9a-f]{64}' || refuse 'guard'
	[ "$guard" = "$GUARD" ] || refuse 'launch guard differs from the enrolled one'
	dir=$ROOT/launch/$launch
	identity="$name $vmid $conf_want $boot $pid $start $launch $guard"
fi
if [ "$verb" = stop ]; then
	shift 10
	request=$1 attempt=$2
	match "$request" '[0-9a-f]{64}' || refuse 'request'
	match "$attempt" '[123]' || refuse 'attempt'
fi
secure_root
now_boot=$(boot_id)
[ "$verb" = inspect ] || [ "$now_boot" = "$boot" ] || refuse 'host booted since enrolment'
echo "hfs-fence/1 $verb $token $(sha256 -q "$SELF")"
echo "boot=$now_boot"
echo "name=$name"
"$verb"
echo "end $token"
