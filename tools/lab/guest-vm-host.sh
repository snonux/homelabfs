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
#   state RUN                hfs-test1's state in vm list
# Changing, dry run unless the last argument is "apply":
#   setup RUN                the run's folder, owned by the daemon's user
#   install RUN SHA SHA      check the two uploaded binaries, make them runnable
#   prepare RUN | claim RUN  new keys and volume; the operator's first claim
#   start RUN ROLE K         etcd or serve, detached, its K-th run
#   stop RUN ROLE            SIGTERM to exactly that process; it may be gone
#   kill RUN                 SIGKILL to exactly the canary's daemon
#   forget RUN               delete f3's ARP entry of hfs-test0's address
#   start-lab RUN            start hfs-test1 beside hfs-test0, Rocky being off
#   stop-lab RUN             vm stop hfs-test1 (graceful)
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

# --- facts --------------------------------------------------------------------

port_free() { # another process than the canary's has it
	others=$(sockstat -4l -p "$1" | awk -v u="$DUSER" 'NR > 1 && $1 != u') || { bad "sockstat for port $1"; return 0; }
	if [ -z "$others" ]; then ok "port $1 is free"; else bad "port $1: $others"; fi
}
facts() {
	missing=
	for c in arp awk chown chroot daemon id ifconfig pfctl ping pkill ps sha256 sockstat swapinfo sysctl sysrc tar timeout vm; do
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
	if [ -e "$DIR/run" ]; then echo "NOTE $DIR is there already"; fi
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
	ok "$1 runs, pid $(process "$1")"
}
stop() {
	role_ok "$1"
	if [ ! -e "$DIR" ]; then ok "no $1: no folder of this run"; return 0; fi
	ours
	pid=$(process "$1") || { ok "$1 does not run"; return 0; }
	cmd kill -TERM "$pid"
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
	cmd kill -KILL "$pid"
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

# admit_second: vms.sh's rules for one more 2 GiB guest: hfs-test0 and nothing
# else runs, no other vmm context, swap 0, 6 GiB available.
admit_second() {
	for other in rocky freebsd hfs-test2; do stopped "$other" || refuse "$other is not stopped"; done
	match "$(state_of hfs-test0)" '\([0-9]+\)' || refuse 'hfs-test0 does not run'
	stopped hfs-test1 || refuse 'hfs-test1 is not stopped'
	vm list | awk 'NR > 1 && $1 != "hfs-test0" && $NF != "Stopped" {exit 1}' || refuse 'another VM runs'
	contexts=$(ls "$P/dev/vmm") || refuse 'no list of vmm contexts'
	[ "$contexts" = hfs-test0 ] || refuse "vmm contexts: $contexts"
	[ "$(swapinfo -k | awk 'NR > 1 {used += $3} END {print used + 0}')" = 0 ] || refuse 'swap is in use'
	[ "$(sysrc -f "$LAB/hfs-test1/hfs-test1.conf" -n memory)" = 2G ] || refuse 'hfs-test1: memory is not 2G'
	free=$(($(sysctl -n vm.stats.vm.v_free_count) * $(sysctl -n hw.pagesize)))
	[ "$free" -ge 6442450944 ] || refuse "free memory $free bytes, want 6 GiB"
	ok "admitted: $free bytes free"
}
start_second() {
	if [ "$APPLY" = 0 ]; then echo '+ admission as in vms.sh start-guest0, then vm start hfs-test1'; return 0; fi
	admit_second
	vm start hfs-test1
}
stop_second() {
	if stopped hfs-test1; then ok 'hfs-test1 is Stopped'; return 0; fi
	cmd vm stop hfs-test1
}

# --- end ---------------------------------------------------------------------------------

remove() {
	if [ ! -e "$DIR" ] && [ ! -L "$DIR" ]; then ok "$DIR is absent"; return 0; fi
	ours
	for r in serve etcd; do ! process "$r" >/dev/null || refuse "$r still runs"; done
	left=$(ps -ax -o uid= -o pid= | awk -v u="$DUSER" '$1 == u {print $2}')
	[ -z "$left" ] || refuse "processes of uid $DUSER: $left"
	cmd rm -r "$DIR"
}

main() {
	action=${1-} RUN=${2-}
	match "$RUN" 'guest-vm-[0-9]{8}-r[0-9]{1,2}' || refuse "action and run: $action $RUN"
	shift 2
	DIR=$P/var/tmp/hfs-$RUN
	case $action in
	facts | guest-files | table | state) want=0 ;;
	role | log) want=1 ;;
	client | watch) want=3 ;;
	setup | prepare | claim | kill | forget | start-lab | stop-lab | remove) want=0 APPLY=ask ;;
	stop) want=1 APPLY=ask ;;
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
	state) state_of hfs-test1 ;;
	prepare | claim) one_shot "$action" ;;
	kill) kill_serve ;;
	forget) cmd arp -d "$(address_of 0)" ;;
	start-lab) start_second ;;
	stop-lab) stop_second ;;
	*) "$action" "$@" ;;
	esac
	exit "$BAD"
}
main "$@"
