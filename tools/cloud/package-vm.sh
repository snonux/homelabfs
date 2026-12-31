#!/bin/bash
# package-vm.sh (task tr3): the FreeBSD package in real VMs: install, refusals, start, stop,
# upgrade, reboot, power cut, removal. The export's client is Rocky's own kernel. Only for the
# throwaway VMs of vm.sh; it knows no lab host and needs no KVM (then allow 30 minutes).
#
#   HFS_PKG=/path/to/pkg package-vm.sh build DIR   three packages of this commit, each newer than
#                                   the one before it, and the lab's test programs; clean checkout
#   package-vm.sh run FREEBSD ROCKY DIR [STEP...]  two new VMs that run; one run for each pair.
#                                   With STEPs only these: by hand, after a run that stopped
#
# The site's part, which the package leaves to the site, is made here for the test: the program
# homelabfs-boot-check, a claim store with an rc script, a disposable volume. No step is judged by
# its time. Every line is "PASS what" or "FAIL what"; the first FAIL ends the run and leaves
# everything as it is. The volume is on the pool hfsdata0, its log on the system's disk.
set -euo pipefail
cd "$(dirname "$0")/../.."
readonly LAB=/hfsdata0/lab PORT=32049 NAME=homelabfs-lab MNT=/mnt/hfs
readonly VERSIONS=(one two three)
export CGO_ENABLED=0

die() { echo "package-vm.sh: $*" >&2; exit 2; }
pass() { echo "PASS $*"; }
fail() { echo "FAIL $*"; exit 1; }

# build DIR: the version of a package is the time of its commit, so empty commits in a clone of
# its own make the newer ones. The daemon is the same in all three but for its revision.
build() {
	local dir=$1 src v
	[ ! -e "$dir" ] || die "$dir is there already"
	[ -z "$(git status --porcelain)" ] || die "build from a clean checkout"
	mkdir -p "$dir"
	dir=$(realpath "$dir")
	src=$dir/src
	git clone -q --no-hardlinks . "$src"
	for v in "${VERSIONS[@]}"; do
		git -C "$src" -c user.name=Test -c user.email=test@example.invalid -c commit.gpgsign=false commit -q --allow-empty -m "$v"
		rm -rf "${src:?}/bin"
		(cd "$src" && python3 -B deploy/freebsd/build.py)
		mv "$src"/bin/freebsd-amd64/*.pkg "$dir/$v.pkg"
		sleep 1.1 # the next commit needs a later second
	done
	GOOS=freebsd GOARCH=amd64 go test -c -o "$dir/hfs-lab" ./internal/daemoncli
	GOOS=linux GOARCH=amd64 go test -c -o "$dir/hfs-lab-linux" ./internal/daemoncli
}

# --- the two VMs -----------------------------------------------------------------------

on() { tools/cloud/vm.sh ssh "$@"; }
bsd() { on "$F" "$@"; }
rocky() { on "$R" "$@"; }
put() { on "$1" "cat >$2 && chmod $3 $2"; }
address() { echo "10.77.0.$(($(cat "${HFS_VMS:-$HOME/hfs-vms}/$1/port") % 200 + 10))"; }

# yes WHAT COMMAND / no WHAT COMMAND: the FreeBSD VM's command succeeds, or fails by its own
# exit status: a lost connection (255) is neither.
yes() { bsd "$2" >"$OUT" 2>&1 || { cat "$OUT"; fail "$1"; }; pass "$1"; }
no() {
	local code=0
	bsd "$2" >"$OUT" 2>&1 || code=$?
	case $code in 0 | 255) cat "$OUT"; fail "$1 (exit $code)" ;; esac
	pass "$1"
}
said() { grep -q -- "$1" "$OUT" || { cat "$OUT"; fail "it says: $1"; }; }
until_yes() { # WHAT SECONDS COMMAND
	local end=$((SECONDS + $2))
	until bsd "$3" >"$OUT" 2>&1; do
		[ "$SECONDS" -lt "$end" ] || { cat "$OUT"; fail "$1"; }
		sleep 2
	done
	pass "$1"
}

readonly RUNS="pgrep -f 'homelabfs nfs-supervise'" # the supervisor
readonly DAEMON="pgrep -f 'homelabfs nfs-serve'"
readonly LISTENS="sockstat -4l -p $PORT | grep -q $PORT"
readonly NOTHING="! $RUNS && ! $DAEMON && ! $LISTENS"
# INSTALLED: the daemon that serves runs the program that is on the disk now.
readonly INSTALLED="/usr/local/bin/homelabfs nfs-status --config $LAB/node/config.json | grep -q \$(sha256 -q /usr/local/bin/homelabfs)"
readonly STATE='grep "^{.supervisor" /var/log/homelabfs-supervise.log | tail -n 1'

lab_env() { # ROLE DIR
	echo "HOMELABFS_LAB_ROLE=$1 HOMELABFS_LAB_DIR=$2 HOMELABFS_LAB_VOLUME=$LAB/volume HOMELABFS_LAB_LISTEN=$SERVER" \
		"HOMELABFS_LAB_CLIENT=$CLIENT HOMELABFS_LAB_PORT=$PORT HOMELABFS_LAB_API_PORT=32051 HOMELABFS_LAB_ETCD_PORT=32379 HOMELABFS_LAB_PEER_PORT=32380"
}
role() { # bsd|rocky ROLE
	local bin=/root/hfs-lab dir=$LAB/node
	[ "$1" = bsd ] || dir=/root/node
	"$1" "env $(lab_env "$2" "$dir") $bin '-test.run=^TestGuestVMLab\$' -test.v -test.timeout=300s" >"$OUT" 2>&1 ||
		{ cat "$OUT"; fail "$1: $2"; }
}

# --- the site's part --------------------------------------------------------------------

boot_check() {
	put "$F" /usr/local/libexec/homelabfs-boot-check 0555 <<-S
		#!/bin/sh
		# The site's checks, for one disposable volume in a test VM. /root/refuse names a step to refuse.
		echo "\$1" >>/var/log/boot-check.log
		[ "\$1" != "\$(cat /root/refuse 2>/dev/null)" ] || exit 1
		case \$1 in
		zfs-unlocked) [ "\$(zpool list -H -o health hfsdata0)" = ONLINE ] && [ "\$(zfs get -H -o value mounted hfsdata0/lab)" = yes ] ;;
		identity-policy) [ -r $LAB/node/config.json ] && [ -d $LAB/node/control ] ;;
		authority) sockstat -4l -p 32379 | grep -q 32379 ;;
		mount-session-volume)
			# The service calls this one second after it started the supervisor: the daemon may need longer.
			i=0
			# "serving" in the answer is true only with a stage, so it is no condition of a start.
			until /usr/local/bin/homelabfs nfs-status --config $LAB/node/config.json 2>/dev/null | grep -q '"enabled":true,"listen":"$SERVER:$PORT","client":"$CLIENT"'; do
				i=\$((i + 1))
				[ \$i -lt 150 ] || exit 1
				sleep 2
			done ;;
		*) exit 1 ;;
		esac
	S
}
# claim_store: its rc script; and a stand-in for vm-bhyve's service, which writes down what it found.
claim_store() {
	put "$F" /usr/local/etc/rc.d/labclaims 0555 <<-S
		#!/bin/sh
		# PROVIDE: labclaims
		# REQUIRE: FILESYSTEMS NETWORKING
		# BEFORE: homelabfs
		$(lab_env etcd "$LAB/node" | tr ' ' '\n' | sed 's/^/export /')
		case \$1 in
		*start)
			/usr/sbin/daemon -f -o /var/log/labclaims.log /root/hfs-lab '-test.run=^TestGuestVMLab\$' -test.v -test.timeout=0
			i=0
			until sockstat -4l -p 32379 | grep -q 32379; do i=\$((i + 1)); [ \$i -lt 60 ] || exit 1; sleep 1; done ;;
		esac
	S
	put "$F" /usr/local/etc/rc.d/vm 0555 <<-S
		#!/bin/sh
		# PROVIDE: vm
		# REQUIRE: NETWORKING
		case \$1 in
		*start) if $LISTENS; then echo served; else echo 'not served'; fi >>/var/log/vm-start.log ;;
		esac
	S
}
step_prepare() {
	bsd "zfs create hfsdata0/lab && mkdir -p /root/repo /usr/local/etc/pkg/repos"
	put "$F" /root/hfs-lab 0500 <"$DIR/hfs-lab"
	put "$R" /root/hfs-lab 0500 <"$DIR/hfs-lab-linux"
	role bsd prepare-restart
	# That role switches one key on; here every key is as it is by default.
	bsd "sed -i '' -e '/nfs_restart_after_kill/d' -e 's/\\(\"nfs_csi\": .*\\),\$/\\1/' $LAB/node/config.json && ! grep -q after_kill $LAB/node/config.json"
	bsd "tar -C $LAB/node -cf - guest" | rocky "mkdir -p /root/node $MNT && tar -C /root/node -xf -"
	claim_store
	bsd "service labclaims onestart" >/dev/null
	bsd "sysrc homelabfs_supervise_config=$LAB/node/config.json rcshutdown_timeout=210 && sysctl kern.init_shutdown_timeout=240 &&
		echo kern.init_shutdown_timeout=240 >>/etc/sysctl.conf" >/dev/null
	bsd "printf 'FreeBSD-ports: { enabled: no }\nFreeBSD-ports-kmods: { enabled: no }\n' >/usr/local/etc/pkg/repos/FreeBSD.conf &&
		printf 'hfslab: { url: \"file:///root/repo\", enabled: yes }\n' >/usr/local/etc/pkg/repos/hfslab.conf"
	pass "prepared"
}

# --- the steps -------------------------------------------------------------------------

# offer VERSION: the package repository has exactly this one now.
offer() {
	bsd "rm -rf /root/repo/*"
	put "$F" "/root/repo/$1.pkg" 0444 <"$DIR/$1.pkg"
	bsd "pkg repo /root/repo && pkg update -f" >/dev/null
	bsd "sha256 -q /root/repo/$1.pkg" >"$OUT"
	[ "$(cat "$OUT")" = "$(sha256sum <"$DIR/$1.pkg" | cut -d' ' -f1)" ] || fail "the VM's copy of $1.pkg"
}
version_of() { bsd "pkg query %v $NAME"; }

mount_export() {
	role rocky stage
	rocky "mount -t nfs -o vers=3,proto=tcp,port=$PORT,mountport=$PORT,mountproto=tcp,nolock,hard,timeo=600,retrans=2 $SERVER:/ $MNT" ||
		fail "Rocky mounts the export"
	pass "Rocky stages and mounts the export"
}
umount_export() {
	rocky "timeout 300 umount $MNT" || fail "Rocky unmounts at the first try"
	role rocky unstage
	pass "Rocky unmounts at the first try and unstages"
}
# write_file NAME / read_files: 4 MiB with fsync; its sum stays on Rocky's own disk.
write_file() {
	rocky "dd if=/dev/urandom of=$MNT/$1 bs=64k count=64 conv=fsync 2>/dev/null && (cd $MNT && sha256sum $1) >>/root/sums" || fail "Rocky writes $1"
	pass "Rocky writes $1 with fsync"
}
read_files() {
	rocky "echo 3 >/proc/sys/vm/drop_caches; cd $MNT && timeout 600 sha256sum -c --quiet /root/sums && [ \$(ls | wc -l) = \$(wc -l </root/sums) ]" ||
		fail "every file written before is there and right"
	pass "every file written before is there and right"
}

step_install() {
	offer one
	yes "pkg install from a repository" "pkg install -y $NAME && pkg check -s $NAME"
	yes "every file has the manifest's owner and mode" \
		"cd /usr/local && [ \"\$(stat -f '%Su:%Sg %Lp' bin/homelabfs etc/rc.d/homelabfs etc/rc.d/homelabfs_launch libexec/homelabfs_supervise | sort -u)\" = 'root:wheel 555' ] &&
		[ \"\$(stat -f '%Su:%Sg %Lp' share/doc/homelabfs/* | sort -u)\" = 'root:wheel 444' ]"
	yes "nothing runs after the installation" "$NOTHING"
	yes "the disabled service does not start" "service homelabfs start; $NOTHING"
	no "without the site's boot check the start is refused" "service homelabfs onestart"
	said 'refused at zfs-unlocked'
	yes "and nothing runs" "$NOTHING"
	boot_check
}
step_refusals() {
	local s
	for s in zfs-unlocked identity-policy authority; do
		no "a failed check of $s refuses the start" "echo $s >/root/refuse; service homelabfs onestart"
		said "refused at $s"
		yes "and nothing runs" "$NOTHING"
	done
	bsd 'rm /root/refuse'
}
step_start() {
	yes "the service starts and the export serves" "service homelabfs onestart && $STATE | grep '\"supervisor\":\"serving\"' && $LISTENS"
	yes "status says so" "service homelabfs onestatus"
	no "a second start is refused" "service homelabfs onestart"
	no "a restart is refused" "service homelabfs onerestart"
	yes "the export still serves" "$LISTENS"
	bsd "[ -e /root/claimed ]" || { role bsd claim && bsd "touch /root/claimed"; }
}
step_mounted_stop() { # [NAME of the file to write]
	mount_export
	write_file "${1:-first}"
	no "a stop is refused while Rocky has the volume" "service homelabfs onestop"
	yes "the export still serves" "$LISTENS"
	read_files
	umount_export
}
step_stop() {
	yes "'stop' of the service that rc.conf does not enable stops it" "service homelabfs stop; $NOTHING"
	yes "a stop of what does not run is no failure" "service homelabfs stop"
}
step_upgrade_stopped() {
	local before
	before=$(version_of)
	offer two
	yes "pkg upgrade while the service is stopped" "pkg upgrade -y $NAME && pkg check -s $NAME && $NOTHING"
	[ "$(version_of)" != "$before" ] || fail "the version is a new one"
	yes "the site's check and the configuration are still there" \
		"[ -x /usr/local/libexec/homelabfs-boot-check ] && [ -r $LAB/node/config.json ] && sysrc -n homelabfs_supervise_config"
}
step_upgraded() {
	step_start
	mount_export
	read_files
	umount_export
	step_stop
}
# With a mount, the package is replaced below the running service: nothing may change for Rocky.
# "reload" of the supervisor's own script then starts the new daemon; the supervisor stays the old one.
step_upgrade_running() {
	step_start
	mount_export
	local supervisor daemon
	supervisor=$(bsd "$RUNS") daemon=$(bsd "$DAEMON")
	offer three
	yes "pkg upgrade while Rocky has the volume" "pkg upgrade -y $NAME && pkg check -s $NAME"
	yes "the same two processes run, and the daemon is not the installed program" \
		"[ \"\$($RUNS) \$($DAEMON)\" = '$supervisor $daemon' ] && ! $INSTALLED"
	write_file during-upgrade
	bsd /usr/local/libexec/homelabfs_supervise onereload >/dev/null || fail "reload"
	until_yes "reload starts a daemon of the installed program" 400 "$INSTALLED"
	yes "with the same supervisor" "[ \"\$($RUNS)\" = $supervisor ] && [ \"\$($DAEMON)\" != $daemon ]"
	read_files
	write_file after-upgrade
	umount_export
}
# reboot: a clean one. Every process is another one after it, so the uptime is the proof.
reboot() {
	local boot
	boot=$(bsd 'sysctl -n kern.boottime')
	bsd 'shutdown -r now' >/dev/null 2>&1 || true
	until_yes "the VM is up again" 900 "[ \"\$(sysctl -n kern.boottime)\" != '$boot' ] && [ -e /var/run/sshd.pid ] && ! pgrep -f '/etc/rc autoboot'"
}
step_shutdown_disabled() {
	yes "the running service is not enabled" "$RUNS && ! service homelabfs enabled"
	reboot
	# Without the service's own stop init ends all processes at once, supervisor and daemon together.
	grep -q 'Stopped homelabfs_supervise' "${HFS_VMS:-$HOME/hfs-vms}/$F/console.log" || fail "the shutdown stops it in order"
	pass "the shutdown stops it in order"
	yes "nothing runs after the reboot" "$NOTHING"
}
step_boot_enabled() {
	bsd "sysrc homelabfs_enable=YES && : >/var/log/vm-start.log && echo authority >/root/refuse" >/dev/null
	reboot
	yes "a check that fails at the boot: nothing runs, and the boot goes on" "$NOTHING"
	bsd "rm /root/refuse && : >/var/log/vm-start.log"
	reboot
	yes "the service started by itself" "service homelabfs status"
	yes "before the service vm" "[ \"\$(cat /var/log/vm-start.log)\" = served ]"
	step_mounted_stop after-reboot
}
step_power_cut() {
	mount_export
	write_file before-cut
	tools/cloud/vm.sh cut "$F"
	pass "power off without warning"
	tools/cloud/vm.sh start "$F" >/dev/null
	until_yes "the service started by itself after the power cut" 900 "service homelabfs status"
	read_files
	write_file after-cut
	umount_export
}
step_remove() {
	yes "pkg delete does not stop what runs" "pkg delete -y $NAME && $RUNS && $LISTENS"
	yes "nothing of the package is left, all of the site is" \
		"! ls -d /usr/local/bin/homelabfs /usr/local/etc/rc.d/homelabfs /usr/local/etc/rc.d/homelabfs_launch /usr/local/libexec/homelabfs_supervise /usr/local/share/doc/homelabfs 2>/dev/null &&
		[ -x /usr/local/libexec/homelabfs-boot-check ] && [ -d $LAB/volume ]"
	yes "the same version comes back while it runs" "pkg install -y $NAME && service homelabfs status"
	yes "and stops it" "service homelabfs stop && $NOTHING"
	yes "then pkg delete leaves nothing that runs" "pkg delete -y $NAME && $NOTHING"
}

run() {
	F=$1 R=$2 DIR=$3
	SERVER=$(address "$F") CLIENT=$(address "$R") OUT=$(mktemp)
	readonly F R DIR SERVER CLIENT OUT
	[ "$(bsd 'uname -s') $(rocky 'uname -s')" = 'FreeBSD Linux' ] || die "FREEBSD and ROCKY, in this order"
	if [ $# -gt 3 ]; then
		local step
		for step in "${@:4}"; do "step_$step"; done
		echo "RESULT ONLY THESE STEPS PASS: ${*:4}"
		return
	fi
	bsd '! zfs list hfsdata0/lab 2>/dev/null' || die "$F has had a run: make a new VM"
	step_prepare
	step_install
	step_refusals
	step_start
	step_mounted_stop first
	step_stop
	step_upgrade_stopped
	step_upgraded
	step_upgrade_running
	step_shutdown_disabled
	step_boot_enabled
	step_power_cut
	step_remove
	rm -f "$OUT"
	echo "RESULT ALL STEPS PASS"
}

case ${1:-} in
build) [ $# = 2 ] || die "build DIR"; build "$2" ;;
run) [ $# -ge 4 ] || die "run FREEBSD ROCKY DIR [STEP...]"; shift; run "$@" ;;
*) sed -n '2,/^set /p' "$0" | grep '^#'; exit 2 ;;
esac
