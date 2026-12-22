#!/bin/sh
# HomelabFS fence host helper (task s15), the f3 side of
# internal/fencebroker/sshexec. Installed root-owned at $ROOT/bin/hfs-fence-host
# and reached only as an SSH forced command (docs/lab/Fence-exercise.md).
#
# Four fixed verbs, for hfs-test0, hfs-test1 and hfs-test2 only:
#   inspect TOKEN NAME                    read-only enrolment facts
#   arm     TOKEN NAME VM CONF BOOT PID START LAUNCH
#                                         supervise the exact live launch
#   stop    TOKEN <same seven> REQUEST ATTEMPT
#                                         graceful ACPI stop of that launch
#   observe TOKEN <same seven>            what the supervisor and host show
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

# processes NAME: pids of bhyve, loader or vm-bhyve processes of that VM. A
# bhyve started from a descriptor is titled "N: NAME", so a bare two-word
# title that ends in the name counts too.
processes() {
	table=$(ps -ax -ww -o pid= -o args=) || refuse 'ps failed'
	printf '%s\n' "$table" | awk -v n="$1" '
		{
			line = $0; gsub(/:/, " ", line); k = split(line, w, /[ \t]+/)
			first = (w[1] == "") ? 2 : 1; name = 0; tool = (k - first == 2)
			for (i = first + 1; i <= k; i++) {
				if (w[i] == n) name = 1
				t = w[i]; sub(/.*\//, "", t)
				if (t == "bhyve" || t == "bhyveload" || t == "grub-bhyve" || t == "vm" || t == "vm-run") tool = 1
			}
			if (name && tool) print w[first]
		}'
}

# has_context NAME: a kernel vmm context of that VM exists.
has_context() {
	[ -e "$VMM" ] || return 1
	contexts=$(ls "$VMM") || refuse "cannot list $VMM"
	printf '%s\n' "$contexts" | grep -Fqx -- "$1"
}

start_of() { ps -ww -p "$1" -o lstart= | awk 'NF { $1 = $1; gsub(/ /, "_"); print }'; }

config_facts() {
	conf=$LAB/$name/$name.conf
	for d in "$LAB" "$LAB/$name"; do
		[ -d "$d" ] && [ ! -L "$d" ] || refuse "$d is not a real directory"
	done
	[ -f "$conf" ] && [ ! -L "$conf" ] || refuse "$conf is not a regular file"
	[ "$(stat -f '%u' "$conf")" = 0 ] || refuse "$conf is not root-owned"
	conf_sha=$(sha256 -q "$conf")
	conf_uuid=$(sysrc -f "$conf" -n uuid)
}

# live: refuse unless the enrolled launch is exactly what runs now.
live() {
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
	read -r name vmid conf_want boot pid start launch <"$dir/identity"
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

inspect() {
	config_facts
	row=$(vm_row "$name")
	set -- $row
	echo "datastore=$1"
	echo "autostart=$2"
	echo "state=$3"
	if [ "$3" != Stopped ] && [ "$3" != other ]; then
		began=$(start_of "$3")
		echo "start=$began"
	fi
	row=$(vm_row rocky)
	echo "rocky=${row##* }"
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
	# No launch path of vm-bhyve calls the broker's guard yet.
	echo 'launch_guard=none'
}

arm() {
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
	# One signal per counted attempt: a repeated delivery is refused.
	(set -C; echo "$request $attempt" >"$dir/stop.$request.$attempt") 2>/dev/null || refuse 'attempt already used'
	sync
	timeout 5 vm stop "$name" >/dev/null || refuse 'vm stop failed'
	echo 'signalled=yes'
}

observe() {
	own_launch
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
	case $(vm_row "$name") in *" Stopped") ;; *) no_replacement=no ;; esac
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
	# The one SSH argument is the client's whole command line.
	[ $# = 1 ] || refuse 'one command line expected'
	match "$1" '[A-Za-z0-9_: -]{1,512}' && [ "$(printf '%s' "$1" | wc -l | tr -d ' ')" = 0 ] || refuse 'command characters'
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
case $verb:$# in inspect:3 | arm:9 | observe:9 | stop:11) ;; *) refuse 'argument count' ;; esac
if [ "$verb" != inspect ]; then
	vmid=$4 conf_want=$5 boot=$6 pid=$7 start=$8 launch=$9
	match "$vmid" '[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}' || refuse 'VM UUID'
	match "$conf_want" '[0-9a-f]{64}' || refuse 'config digest'
	match "$boot" '[0-9a-f]{32}' || refuse 'boot id'
	match "$pid" '[1-9][0-9]{1,9}' || refuse 'pid'
	match "$start" '[A-Za-z0-9_:]{10,40}' || refuse 'start'
	match "$launch" '[0-9a-f]{32}' || refuse 'launch'
	dir=$ROOT/launch/$launch
	identity="$name $vmid $conf_want $boot $pid $start $launch"
fi
if [ "$verb" = stop ]; then
	shift 9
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
