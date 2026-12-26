#!/bin/sh
# guest-vm-host.sh (task qc5): the f3 side of the guest_vm window
# (docs/lab/Guest-vm-window.md). Runs as root, always on stdin:
#     ssh f3 'doas -n /bin/sh -s -- ACTION RUN ARGS' < tools/lab/guest-vm-host.sh
# No argument may be a VM name: fence-host.sh counts every process with such a
# word as that VM. N is 0 for hfs-test0, 1 for hfs-test1, 2 for rocky.
#
# Read-only for f3, its VMs and its network:
#   facts RUN                what the window needs; exit 1 on any BAD
#   role RUN ROLE            records, of the canary (prints one LAB line)
#   guest-files RUN          the canary's client files as a tar, a key among them
#   log RUN NAME             a log of the canary
#   table RUN                TestRealTable as root and as the daemon's user
#   client RUN N ADDRESS-OF WANT   ping, then TestRealClient as the daemon's
#                            user: VM N with the address of VM ADDRESS-OF.
#                            WANT is right, wrong or any
#   watch RUN N END SECONDS  TestRealEnd: VM N until its end; END again or gone
#   state RUN                hfs-test1's state in vm list; "Locked" if f3 crashed
#                            with it and nothing of it is left
#   reboots RUN              again or gone: what a reboot inside hfs-test0 makes
#                            of it. Gone once only the launch guard can start it
# Changing, dry run unless the last argument is "apply":
#   setup RUN                the run's folder, owned by the daemon's user
#   install RUN SHA SHA      check the two uploaded binaries, make them runnable
#   prepare RUN | claim RUN  new keys and volume; the operator's first claim
#   start RUN ROLE K         etcd or serve, detached, its K-th run
#   stop RUN ROLE            SIGTERM to exactly that process; it may be gone
#   kill RUN                 SIGKILL to exactly the canary's daemon
#   forget RUN               delete f3's ARP entry of hfs-test0's address
#   start-lab RUN            start hfs-test1 beside hfs-test0, Rocky being off
#   stop-lab RUN N           vm stop hfs-test0 or hfs-test1, and no other (graceful)
#   remove RUN               the run's folder, with the keys and the volume
# The names start-lab and stop-lab let fence-host.sh see a call of them that was
# cut on the workstation and still runs here. No VM is ever forced off.
# Exit: 0 done, 1 a check failed, 2 refused.
set -eu
umask 077
LC_ALL=C TZ=UTC
export LC_ALL TZ
PATH=/sbin:/bin:/usr/sbin:/usr/bin:/usr/local/sbin:/usr/local/bin
export PATH
P=
DUSER=8750      # nobody's uid on f3 (facts); the canary alone runs with it
LIFE=14400      # seconds after which a canary process ends by itself
F3IP=10.20.0.133 # f3 on vm-public, the bridge of Rocky's segment
PORT=32050 APIPORT=32051 ETCDPORT=32379 PEERPORT=32380
LAB=$P/zroot/bhyve/homelabfs-lab
BAD=0 APPLY=0

refuse() {
	echo "REFUSED $*" >&2
	exit 2
}
ok() { echo "OK $*"; }
bad() {
	echo "BAD $*"
	BAD=1
}
match() { printf '%s\n' "$1" | grep -Eqx -- "$2"; }
cmd() {
	echo "+ $*"
	[ "$APPLY" = 0 ] || "$@"
}
name_of() { case $1 in 0) echo hfs-test0 ;; 1) echo hfs-test1 ;; 2) echo rocky ;; *) refuse "VM number $1" ;; esac; }
address_of() { case $1 in 0) echo 172.31.253.11 ;; 1) echo 172.31.253.12 ;; 2) echo 10.20.0.123 ;; *) refuse "VM number $1" ;; esac; }
state_of() { vm list | awk -v n="$1" '$1 == n {print $NF}'; }
stopped() { [ "$(state_of "$1")" = Stopped ]; }
of_daemon() { ps -ax -o uid= -o pid= | awk -v u="$DUSER" '$1 == u {printf "%s%s", s, $2; s = " "}'; }

# --- facts --------------------------------------------------------------------

port_free() { # another process than the canary's has it
	others=$(sockstat -4l -p "$1" | awk -v u="$DUSER" 'NR > 1 && $1 != u') || { bad "sockstat for port $1"; return 0; }
	if [ -z "$others" ]; then ok "port $1 is free"; else bad "port $1: $others"; fi
}
facts() {
	missing=
	for c in arp awk chown chroot daemon hostname id ifconfig kill pfctl ping ps sha256 sockstat swapinfo sysctl sysrc tar timeout vm; do
		command -v "$c" >/dev/null || missing="$missing $c"
	done
	if [ -z "$missing" ]; then ok 'commands'; else bad "commands missing:$missing"; fi
	if [ "$(sysctl -n security.jail.jailed)" = 0 ]; then ok 'not in a jail'; else bad 'in a jail'; fi
	if getent passwd "$DUSER" >/dev/null || getent group "$DUSER" >/dev/null; then bad "uid or gid $DUSER has a name"; else ok "uid $DUSER is nobody's"; fi
	got=$(as_daemon id -u; as_daemon id -G) || got=failed
	if [ "$got" = "$DUSER
$DUSER" ]; then ok "chroot gives uid $DUSER and no other group"; else bad "chroot gives $got"; fi
	if ifconfig vm-public | grep -q "inet $F3IP "; then ok "$F3IP is on vm-public"; else bad "$F3IP is not on vm-public"; fi
	if pfctl -t trusted_lan -T test 10.20.0.123 >/dev/null 2>&1; then ok 'pf: the guest is in trusted_lan'; else bad 'pf: the guest is not in trusted_lan'; fi
	if pfctl -sr | grep -q '^pass in quick on vm-public from <trusted_lan> to (vm-public) '; then ok 'pf passes it to vm-public'; else bad 'pf: no rule passes it to vm-public'; fi
	for p in "$PORT" "$APIPORT" "$ETCDPORT" "$PEERPORT"; do port_free "$p"; done
	if [ "$(sysrc -f "$LAB/hfs-test1/hfs-test1.conf" -n memory)" = 2G ]; then ok 'hfs-test1 has 2G'; else bad 'hfs-test1: memory is not 2G'; fi
	free=$(df -k "$P/var/tmp" | awk 'NR == 2 {print $4}')
	if match "$free" '[0-9]{1,15}' && [ "$free" -ge 4194304 ]; then ok "$free KiB free in /var/tmp"; else bad "free in /var/tmp: $free KiB, want 4 GiB"; fi
	if [ -e "$DIR/run" ]; then
		echo "NOTE $DIR is there already"
	else
		# Later such processes are this run's canary.
		left=$(of_daemon)
		if [ -z "$left" ]; then ok "uid $DUSER has no process"; else bad "uid $DUSER has processes: $left"; fi
	fi
}

# --- the canary ------------------------------------------------------------------

# as_daemon CMD...: with the daemon's uid and only its group. / is no jail.
as_daemon() { chroot -G "$DUSER" -g "$DUSER" -u "$DUSER" / "$@"; }
ours() { [ ! -L "$DIR" ] && [ "$(cat "$DIR/run" 2>/dev/null)" = "$RUN" ] || refuse "$DIR is not this run's"; }
# lab ROLE CMD...: with what the test binary wants to know, in the environment.
lab() {
	HOMELABFS_LAB_ROLE=$1
	shift
	HOMELABFS_LAB_DIR=$DIR/home/lab HOMELABFS_LAB_LISTEN=$F3IP HOMELABFS_LAB_CLIENT=$(address_of 2) HOMELABFS_LAB_VM=$(name_of 2)
	HOMELABFS_LAB_PORT=$PORT HOMELABFS_LAB_API_PORT=$APIPORT HOMELABFS_LAB_ETCD_PORT=$ETCDPORT HOMELABFS_LAB_PEER_PORT=$PEERPORT
	export HOMELABFS_LAB_ROLE HOMELABFS_LAB_DIR HOMELABFS_LAB_LISTEN HOMELABFS_LAB_CLIENT HOMELABFS_LAB_VM \
		HOMELABFS_LAB_PORT HOMELABFS_LAB_API_PORT HOMELABFS_LAB_ETCD_PORT HOMELABFS_LAB_PEER_PORT
	cd "$DIR/home"
	"$@"
}
once() { lab "$1" as_daemon timeout 100 "$DIR/bin/hfs-lab" '-test.run=^TestGuestVMLab$' -test.v; }

setup() {
	[ ! -e "$DIR" ] && [ ! -L "$DIR" ] || refuse "$DIR exists: a run number is never reused"
	cmd mkdir -m 0700 "$DIR"
	cmd mkdir -m 0700 "$DIR/bin" "$DIR/log" "$DIR/home"
	[ "$APPLY" = 1 ] || return 0
	echo "$RUN" >"$DIR/run"
	# Only home is the daemon's user's: it cannot change what root runs (table).
	chown "0:$DUSER" "$DIR" "$DIR/bin"
	chmod 0750 "$DIR" "$DIR/bin"
	chown "$DUSER:$DUSER" "$DIR/home"
}
install() {
	match "$1$2" '[0-9a-f]{128}' || refuse 'sha256'
	if [ "$APPLY" = 0 ]; then echo "+ check hfs-lab $1 and hfs-vmproc $2 in $DIR/bin"; return 0; fi
	ours
	[ "$(sha256 -q "$DIR/bin/hfs-lab")" = "$1" ] && [ "$(sha256 -q "$DIR/bin/hfs-vmproc")" = "$2" ] || refuse 'an uploaded binary differs'
	chown "0:$DUSER" "$DIR/bin/hfs-lab" "$DIR/bin/hfs-vmproc"
	chmod 0550 "$DIR/bin/hfs-lab" "$DIR/bin/hfs-vmproc"
	ok 'the binaries are the reviewed ones'
}
one_shot() {
	if [ "$APPLY" = 0 ]; then echo "+ role $1 as uid $DUSER"; return 0; fi
	ours
	once "$1"
}

# process ROLE: its pid if it runs. The pid file alone is no proof: the pid must
# be the canary's binary under the canary's uid. Any other is never signalled.
process() {
	ours
	pid=$(cat "$DIR/home/$1.pid" 2>/dev/null) || return 1
	match "$pid" '[1-9][0-9]{0,9}' || return 1
	now=$(ps -ww -p "$pid" -o uid= -o args=) || return 1
	printf '%s\n' "$now" | awk -v u="$DUSER" -v b="$DIR/bin/hfs-lab" '{exit !($1 == u && $2 == b)}' || return 1
	echo "$pid"
}
role_ok() { match "$1" 'etcd|serve' || refuse "role $1"; }
start() {
	role_ok "$1"
	match "$2" '[1-9]' || refuse 'number of the start'
	if [ "$APPLY" = 0 ]; then echo "+ start $1 as uid $DUSER, for at most $LIFE s"; return 0; fi
	ours
	! process "$1" >/dev/null || refuse "$1 runs already"
	log=$DIR/log/$1-$2.log
	[ ! -e "$log" ] || refuse "$log exists"
	HOMELABFS_LAB_AFTER_KILL=
	[ ! -e "$DIR/log/killed" ] || [ "$1" != serve ] || HOMELABFS_LAB_AFTER_KILL=1
	export HOMELABFS_LAB_AFTER_KILL
	# The shell notes its pid and becomes the role. timeout is the end of it if
	# nobody comes back.
	# shellcheck disable=SC2016 # expanded by the inner shell
	lab "$1" daemon -f -o "$log" timeout -k 10 "$LIFE" chroot -G "$DUSER" -g "$DUSER" -u "$DUSER" / /bin/sh -c \
		'echo $$ >"$1"; exec "$2" "-test.run=^TestGuestVMLab\$" -test.v -test.timeout=0' sh "$DIR/home/$1.pid" "$DIR/bin/hfs-lab"
	n=0
	until grep -q '^LAB ' "$log" 2>/dev/null; do
		n=$((n + 1))
		[ "$n" -le 60 ] || { tail -n 5 "$log"; bad "$1 is not ready after 60 s"; return 0; }
		sleep 1
	done
	[ "$1" != serve ] || rm -f "$DIR/log/killed"
	# Without it nothing here could stop or kill it later.
	pid=$(process "$1") || { bad "$1 runs, and ps does not show its pid as uid $DUSER and $DIR/bin/hfs-lab"; return 0; }
	ok "$1 runs, pid $pid"
}
# signal NAME PID: as the daemon's user, so that a pid which ended since the look and
# is somebody else's now cannot be hit. Whether it worked is looked at afterwards.
signal() { cmd as_daemon kill "-$1" "$2" || :; }
# not_seen ROLE: says why there is nothing to stop. A living pid that is not known
# may be the canary all the same: then it is no "does not run".
not_seen() {
	pid=$(cat "$DIR/home/$1.pid" 2>/dev/null) || pid=
	if match "$pid" '[1-9][0-9]{0,9}' && ps -ww -p "$pid" -o uid= -o args= >/dev/null; then
		echo "NOTE $1 does not run as the canary: pid $pid is another process, or ps shows it in an unknown form. It is not signalled; a canary ends by itself after $LIFE s"
	else
		ok "$1 does not run"
	fi
}
stop() {
	role_ok "$1"
	if [ ! -e "$DIR" ]; then ok "no $1: no folder of this run"; return 0; fi
	ours
	pid=$(process "$1") || { not_seen "$1"; return 0; }
	signal TERM "$pid"
	[ "$APPLY" = 1 ] || return 0
	n=0
	while process "$1" >/dev/null; do
		n=$((n + 1))
		[ "$n" -le 40 ] || { bad "$1 (pid $pid) does not end; it is not killed"; return 0; }
		sleep 1
	done
	ok "$1 ended"
}
kill_serve() {
	pid=$(process serve) || refuse 'the daemon does not run'
	[ "$APPLY" = 0 ] || touch "$DIR/log/killed"
	signal KILL "$pid"
	[ "$APPLY" = 0 ] || sleep 1
	if [ "$APPLY" = 0 ] || ! process serve >/dev/null; then ok "killed $pid"; else bad "$pid survives"; fi
}

# --- the proofs ---------------------------------------------------------------------

proof() { # proof TEST CMD...: with the test binary of internal/vmproc
	test=$1
	shift
	(cd / && "$@" "$DIR/bin/hfs-vmproc" -test.v -test.timeout=20m "-test.run=^$test\$" 2>&1)
}
table() {
	ours
	HOMELABFS_VMPROC_LAB=1
	export HOMELABFS_VMPROC_LAB
	for who in root "uid $DUSER"; do
		as=as_daemon
		[ "$who" != root ] || as=
		# A run that skips also exits with 0.
		# shellcheck disable=SC2086 # empty for root
		if out=$(proof TestRealTable $as) && printf '%s\n' "$out" | grep -q '^--- PASS: TestRealTable'; then ok "TestRealTable as $who"; else bad "TestRealTable as $who: $out"; fi
	done
}
guest_env() { # guest_env N ADDRESS-OF
	HOMELABFS_GUEST_VM=$(name_of "$1")
	HOMELABFS_GUEST_CLIENT=$(address_of "$2")
	export HOMELABFS_GUEST_VM HOMELABFS_GUEST_CLIENT
}
client() {
	ours
	match "$3" 'right|wrong|any' || refuse "want $3"
	guest_env "$1" "$2"
	[ "$3" != wrong ] || { HOMELABFS_GUEST_WRONG=1; export HOMELABFS_GUEST_WRONG; }
	# The frame that the proof needs, at most 10 s old.
	ping -c 1 -t 3 "$HOMELABFS_GUEST_CLIENT" >/dev/null || { bad "no answer from $HOMELABFS_GUEST_CLIENT"; return 0; }
	passed=1
	out=$(proof TestRealClient as_daemon) || passed=0
	printf '%s\n' "$out"
	# As in table: a run without the test also exits with 0.
	printf '%s\n' "$out" | grep -q '^--- PASS: TestRealClient' || passed=0
	case $3 in
	any)
		if [ "$passed" = 1 ]; then echo 'SAYS proved'; elif printf '%s\n' "$out" | grep -q 'not proved to be the NFS client'; then echo 'SAYS refused'; else bad 'no answer'; fi
		return 0
		;;
	# The refusal must be the one that this is about, not a missing table entry.
	wrong) printf '%s\n' "$out" | grep -Eq ' is behind [^ ]+, which PID [0-9]+ opened; ' || passed=0 ;;
	esac
	if [ "$passed" = 1 ]; then ok "VM $1 with the address of VM $2: $3"; else bad "VM $1 with the address of VM $2: want $3"; fi
}
watch() {
	ours
	match "$2" 'again|gone' && match "$3" '[1-9][0-9]{1,2}' || refuse 'end or seconds'
	guest_env "$1" "$1"
	HOMELABFS_GUEST_END=$2 HOMELABFS_GUEST_WAIT=$3
	export HOMELABFS_GUEST_END HOMELABFS_GUEST_WAIT
	proof TestRealEnd as_daemon
}

# --- hfs-test1 -------------------------------------------------------------------------

# memory_left: "FREE ALL" in bytes. FREE is the free pages; ALL adds the ARC above
# its floor, as vms.sh counts for hfs-test0: after much writing the ARC holds 10 GB
# of f3 and few pages are free (20261224-power-cut-r5). Not the inactive pages: whose they are is not known.
memory_left() {
	page=$(sysctl -n hw.pagesize) free=$(sysctl -n vm.stats.vm.v_free_count) || return 1
	arc=$(sysctl -n kstat.zfs.misc.arcstats.size) floor=$(sysctl -n kstat.zfs.misc.arcstats.c_min) || return 1
	for value in "$page" "$free" "$arc" "$floor"; do match "$value" '[0-9]{1,15}' || return 1; done
	above=$((arc - floor))
	[ "$above" -gt 0 ] || above=0
	echo "$((free * page)) $((free * page + above))"
}
# vm_processes as vms.sh has it, byte for byte (a test compares them).
# vm_processes: "NAME PID" of every process on stdin (ps -o pid=,args=) that is a
# VM or makes one: `vm start|_run|restart|install NAME`, also with vm-bhyve's own
# options before the verb; a loader or bhyve of NAME; the launch guard that waits
# for NAME (Go takes -name N, -name=N and both with two dashes).
# `bhyve: system.pwd` and the like are bhyve's own helpers beside each guest, the
# names of helperName in internal/vmproc: no VM (Y1).
vm_processes() {
    awk '
        function say(name) {if (name!="") print name, $1}
        {for (i=2; i<=NF; i++) {
            word=$i; sub(/^.*\//, "", word)
            if (word=="vm") {
                v=i+1; while (v<=NF && $v ~ /^-/) v++
                if ($v=="startall") {say("startall"); next}
                if ($v ~ /^(start|_run|restart|install)$/) {
                    for (k=v+1; k<=NF; k++) if ($k !~ /^-/) say($k)
                    next
                }
            }
            if (word=="hfs-fence" && $(i+1)=="launch") {
                for (k=i+2; k<=NF; k++) {
                    if ($k ~ /^--?name$/) say($(k+1))
                    if ($k ~ /^--?name=/) {name=$k; sub(/^[^=]*=/, "", name); say(name)}
                }
                next
            }
            if (word=="bhyve:") {if ($(i+1) !~ /^(system\..*|zygote|casper)$/) say($(i+1)); next}
            if (word ~ /^bhyve(load)?$/ && (i==2 || $i ~ /^\/usr\/sbin\//)) {say($NF); next}
        }}'
}
# beside_first: refuses beside any VM but hfs-test0, by the three readings of
# find_beside in vms.sh (Y2 of the review of wk5): the inventory, also a VM that is
# not the lab's and starts by itself; the kernel's contexts; the processes, for vm
# list says Stopped until the loader runs. A reading that fails refuses.
beside_first() {
	inventory=$(vm list) || refuse 'vm list failed'
	contexts=$(ls "$P/dev/vmm") || refuse 'no list of vmm contexts'
	table=$(ps -ax -ww -o pid= -o args=) || refuse 'ps failed'
	beside=$(printf '%s\n' "$inventory" | awk '
		NR == 1 {if ($1 != "NAME") printf "(vm list has no header) "; next}
		!NF || $1 == "hfs-test0" {next}
		$NF != "Stopped" {printf "%s ", $1; next}
		$1 !~ /^(rocky|hfs-test[012])$/ {for (i = 2; i < NF; i++) if ($i == "Yes") {printf "%s (starts by itself) ", $1; next}}')
	[ -z "$beside" ] || refuse "another VM runs or will: $beside"
	[ "$contexts" = hfs-test0 ] || refuse "vmm contexts: $contexts"
	beside=$(printf '%s\n' "$table" | vm_processes | awk '$1 != "hfs-test0" {printf "%s (process %s) ", $1, $2}')
	[ -z "$beside" ] || refuse "another VM runs or starts: $beside"
}
# admit_second: vms.sh's rules for one more 2 GiB guest: hfs-test0 and nothing
# else runs, no other vmm context, swap 0, 6 GiB available. Its own 2 GiB must be
# free pages: ZFS may give memory back too late, and swap in use keeps Rocky down.
admit_second() {
	for other in rocky freebsd hfs-test2; do stopped "$other" || refuse "$other is not stopped"; done
	match "$(state_of hfs-test0)" '\([0-9]+\)' || refuse 'hfs-test0 does not run'
	stopped hfs-test1 || refuse 'hfs-test1 is not stopped'
	beside_first
	[ "$(swapinfo -k | awk 'NR > 1 {used += $3} END {print used + 0}')" = 0 ] || refuse 'swap is in use'
	[ "$(sysrc -f "$LAB/hfs-test1/hfs-test1.conf" -n memory)" = 2G ] || refuse 'hfs-test1: memory is not 2G'
	left=$(memory_left) || refuse 'memory was not read'
	free=${left% *} left=${left#* }
	[ "$left" -ge 6442450944 ] || refuse "available memory $left bytes, want 6 GiB"
	[ "$free" -ge 2147483648 ] || refuse "free pages $free bytes, want 2 GiB for hfs-test1 itself"
	ok "admitted: $left bytes available, $free of them free pages"
}
# Launch guard of the lab guests (docs/spec/Fence-store.md, "Launch guard"): off,
# or on. Every script that starts one has these lines, and paths_test.go in
# internal/fencebroker/launchguard compares them and finds other launches.
launch_guard=off
start_guest() {
case $launch_guard in
off) vm start "$1" ;;
on) /var/db/homelabfs-fence/bin/hfs-fence launch -store /var/db/homelabfs-fence -copy /var/db/homelabfs-fence-copy -name "$1" ;;
*) echo "launch guard: $launch_guard" >&2; exit 1 ;;
esac
}
start_second() {
	if [ "$APPLY" = 0 ]; then echo '+ admission as in vms.sh start-guest0, then vm start hfs-test1'; return 0; fi
	admit_second
	beside_first # again, last: the admission took its time
	start_guest hfs-test1
}
# stop_one N: vms.sh stop-lab would stop all three, also a guest that somebody else
# started a moment ago.
stop_one() {
	match "$1" '[01]' || refuse "VM number $1"
	if stopped "$(name_of "$1")"; then ok "$(name_of "$1") is Stopped"; return 0; fi
	cmd vm stop "$(name_of "$1")"
}
# state_second: after a crash of f3 vm-bhyve says "Locked (THIS HOST)" for the
# run.lock that hfs-test1 left. As in fence-host.sh that is down, but only without a
# vmm context and a process of it.
state_second() {
	state=$(state_of hfs-test1)
	if [ "$state" = "($(hostname))" ]; then
		contexts=
		[ ! -e "$P/dev/vmm" ] || contexts=$(ls "$P/dev/vmm") || refuse 'no list of vmm contexts'
		table=$(ps -ax -ww -o pid= -o args=) || refuse 'ps failed'
		printf '%s\n' "$contexts" | grep -Fqx hfs-test1 || printf '%s\n' "$table" | grep -Eq '[[:space:]:]hfs-test1([[:space:]:]|$)' || state=Locked
	fi
	echo "$state"
}

# reboots: vm-bhyve starts bhyve again by itself unless on_restart says otherwise
# (docs/spec/Fence-store.md, "Closing the open paths").
reboots() {
	conf=$LAB/hfs-test0/hfs-test0.conf
	[ -f "$conf" ] || refuse "no $conf"
	if grep -Fqx 'on_restart="shutdown"' "$conf"; then echo gone; else echo again; fi
}

# --- end ---------------------------------------------------------------------------------

remove() {
	if [ ! -e "$DIR" ] && [ ! -L "$DIR" ]; then ok "$DIR is absent"; return 0; fi
	ours
	for r in serve etcd; do ! process "$r" >/dev/null || refuse "$r still runs"; done
	left=$(of_daemon)
	[ -z "$left" ] || refuse "processes of uid $DUSER: $left"
	cmd rm -r "$DIR"
}

main() {
	action=${1-} RUN=${2-}
	match "$RUN" 'guest-vm-[0-9]{8}-r[0-9]{1,2}' || refuse "action and run: $action $RUN"
	shift 2
	DIR=$P/var/tmp/hfs-$RUN
	case $action in
	facts | guest-files | table | state | reboots) want=0 ;;
	role | log) want=1 ;;
	client | watch) want=3 ;;
	setup | prepare | claim | kill | forget | start-lab | remove) want=0 APPLY=ask ;;
	stop | stop-lab) want=1 APPLY=ask ;;
	install | start) want=2 APPLY=ask ;;
	*) refuse "action: $action" ;;
	esac
	if [ "$APPLY" = ask ]; then
		APPLY=0 last=
		if [ $# = $((want + 1)) ]; then
			eval "last=\${$#}"
			[ "$last" = apply ] || refuse "last argument: $last"
			APPLY=1 want=$((want + 1))
		fi
	fi
	[ $# = "$want" ] || refuse "argument count: $action $#"
	case $action in
	role) match "$1" records || refuse "role $1"; ours; once "$1" ;;
	guest-files) ours; tar -c -f - -C "$DIR/home/lab" guest ;;
	log) match "$1" '(etcd|serve)-[1-9]' || refuse "log $1"; ours; cat "$DIR/log/$1.log" ;;
	state) state_second ;;
	prepare | claim) one_shot "$action" ;;
	kill) kill_serve ;;
	forget) cmd arp -d "$(address_of 0)" ;;
	start-lab) start_second ;;
	stop-lab) stop_one "$1" ;;
	*) "$action" "$@" ;;
	esac
	exit "$BAD"
}
main "$@"
