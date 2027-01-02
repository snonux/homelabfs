#!/bin/bash
# vm.sh: throwaway test VMs under QEMU, without root: FreeBSD 15.1 on ZFS (like the storage
# hosts) and Rocky 9 (like the Kubernetes workers). For the cloud environment and any other
# machine that is not the lab; it knows no lab host and reaches none.
#
#   vm.sh make freebsd|rocky NAME PORT   download the vendor's image, check its checksum, make the VM
#   vm.sh start NAME                     start it and wait until ssh answers
#   vm.sh ssh NAME [COMMAND...]          root on the VM
#   vm.sh tunnel NAME PORT...            its 127.0.0.1:PORT is this machine's, until this command ends
#   vm.sh stop NAME                      a clean shutdown; nothing is forced
#   vm.sh cut NAME                       power off without warning (SIGKILL of QEMU), for crash tests
#   vm.sh address NAME                   its address on the private wire
#   vm.sh list                           all VMs and whether they run
#
# HFS_VM_ARGS: more arguments for QEMU at a start, such as another disk. MEM and TB, both in MB: the
# memory of the VM, and of QEMU's translated code, which else grows to 1 GB for each emulated VM.
# SSH_PATIENCE: how many seconds a login may take (5); a VM with no free processor time needs more.
#
# Files: HFS_VMS (default ~/hfs-vms)/NAME. ssh listens on 127.0.0.1:PORT only. Every VM has a
# second disk, data.img, 8 GB (DATA=16G for another size): FreeBSD's gets the pool `hfsdata0`, as the lab guests have. All VMs
# share a private wire (multicast on the loopback), on it a VM has the address
# 10.77.0.(PORT modulo 200 + 10). Without /dev/kvm they are emulated: they work, but a
# result that depends on time does not count (docs/lab/Canary-rehearsal.md, "The two VMs").
set -euo pipefail
VMS=${HFS_VMS:-$HOME/hfs-vms}
readonly FBSD=https://download.freebsd.org/releases/VM-IMAGES/15.1-RELEASE/amd64/Latest
readonly FBSD_FILE=FreeBSD-15.1-RELEASE-amd64-BASIC-CLOUDINIT-zfs.qcow2.xz
readonly ROCKY=https://dl.rockylinux.org/pub/rocky/9/images/x86_64
readonly ROCKY_FILE=Rocky-9-GenericCloud-Base.latest.x86_64.qcow2

die() { echo "vm.sh: $*" >&2; exit 2; }

# fetch URL FILE SUMS TOOL: FILE into the shared folder, only with the vendor's checksum
fetch() {
	local dir=$VMS/images want got
	mkdir -p "$dir"
	[ ! -e "$dir/$2" ] || return 0
	curl -fsSL --retry 3 -o "$dir/$2.part" "$1/$2"
	want=$(curl -fsSL --retry 3 "$1/$3" | grep -F "($2)" | awk '{print $NF}')
	got=$("$4" "$dir/$2.part" | cut -d' ' -f1)
	[ -n "$want" ] && [ "$want" = "$got" ] || die "the checksum of $2 is wrong: want ${want:-none}, got $got"
	mv "$dir/$2.part" "$dir/$2"
}

base_image() { # KIND: prints the path of an image that is never written again
	case $1 in
	freebsd)
		fetch "$FBSD" "$FBSD_FILE" CHECKSUM.SHA512 sha512sum
		[ -e "$VMS/images/freebsd.qcow2" ] || { xz -dc -T0 "$VMS/images/$FBSD_FILE" >"$VMS/images/f.part" &&
			mv "$VMS/images/f.part" "$VMS/images/freebsd.qcow2"; }
		echo "$VMS/images/freebsd.qcow2"
		;;
	rocky)
		fetch "$ROCKY" "$ROCKY_FILE" "$ROCKY_FILE.CHECKSUM" sha256sum
		echo "$VMS/images/$ROCKY_FILE"
		;;
	*) die "freebsd or rocky, not $1" ;;
	esac
}

# seed DIR KIND NAME ADDRESS: the cloud-init disk: root's key, the private address, the pool
seed() {
	local key
	key=$(cat "$1/key.pub")
	mkdir -p "$1/seed"
	printf 'instance-id: %s\nlocal-hostname: %s\n' "$3" "$3" >"$1/seed/meta-data"
	if [ "$2" = freebsd ]; then
		# Without the two files the image first updates the whole system: minutes, and each VM another version.
		# dad_count=0: the wire gives each VM its own packets back too, and FreeBSD took that for
		# another machine with its IPv6 address, asked again for ever and never finished its start.
		cat >"$1/seed/user-data" <<-S
			#cloud-config
			ssh_authorized_keys:
			  - $key
			write_files:
			  - path: /etc/rc.conf.d/firstboot_pkg_upgrade
			    content: |
			      firstboot_pkg_upgrade_enable=NO
			  - path: /etc/rc.conf.d/firstboot_freebsd_update
			    content: |
			      firstboot_freebsd_update_enable=NO
			runcmd:
			  - mkdir -p /root/.ssh
			  - printf '%s\n' '$key' >> /root/.ssh/authorized_keys
			  - printf 'PermitRootLogin prohibit-password\n' >> /etc/ssh/sshd_config
			  - sysrc sshd_enable=YES zfs_enable=YES ifconfig_vtnet1="inet $4/24"
			  - echo net.inet6.ip6.dad_count=0 >> /etc/sysctl.conf
			  - zpool create -O atime=off hfsdata0 /dev/vtbd1
			  - service sshd restart
			  - touch /root/seeded
		S
	else
		cat >"$1/seed/user-data" <<-S
			#cloud-config
			disable_root: false
			ssh_pwauth: false
			users:
			  - name: root
			    lock_passwd: true
			    ssh_authorized_keys: ["$key"]
			runcmd:
			  - nmcli con add type ethernet ifname eth1 con-name hfs-wire ipv4.method manual ipv4.addresses $4/24 ipv6.method disabled
			  - touch /root/seeded
		S
	fi
	genisoimage -quiet -o "$1/seed.iso" -V cidata -J -r "$1/seed/user-data" "$1/seed/meta-data"
}

address() { echo "10.77.0.$(($1 % 200 + 10))"; } # PORT

make_vm() {
	local kind=$1 name=$2 port=$3 dir=$VMS/$2 base
	[[ $name =~ ^[a-z][a-z0-9-]{0,20}$ ]] || die "NAME: a letter, then letters, digits and -"
	[[ $port =~ ^[0-9]{4,5}$ ]] && [ "$port" -gt 1024 ] || die "PORT: 1025 to 65535"
	[ ! -e "$dir" ] || die "$dir is there already"
	# A missing tool half way would leave a folder that stands in the way of the next try.
	local tool
	for tool in curl xz qemu-img genisoimage ssh-keygen; do
		command -v "$tool" >/dev/null || die "$tool is missing; tools/cloud/setup.sh installs it"
	done
	base=$(base_image "$kind")
	mkdir -p "$dir"
	ssh-keygen -q -t ed25519 -N '' -C "$name" -f "$dir/key"
	qemu-img create -q -f qcow2 -b "$base" -F qcow2 "$dir/root.qcow2" 20G
	truncate -s "${DATA:-8G}" "$dir/data.img"
	seed "$dir" "$kind" "$name" "$(address "$port")"
	echo "$port" >"$dir/port" # last: without it no command takes the folder for a VM
	echo "made $dir; next: vm.sh start $name"
}

runs() {
	local pid
	pid=$(cat "$VMS/$1/vm.pid" 2>/dev/null) && [[ $pid =~ ^[0-9]+$ ]] &&
		tr '\0' '\n' 2>/dev/null <"/proc/$pid/cmdline" | grep -qxF "$VMS/$1/vm.pid"
}

on_vm() { # NAME [COMMAND...]
	ssh_to "$1"
	shift
	ssh "${SSH[@]}" "$@"
}

ssh_to() { # NAME: sets SSH, the arguments of ssh for this VM
	local dir=$VMS/$1
	SSH=(-i "$dir/key" -o IdentitiesOnly=yes -o IdentityAgent=none -p "$(cat "$dir/port")" -o BatchMode=yes -o ConnectTimeout="${SSH_PATIENCE:-5}" -o LogLevel=ERROR \
		-o StrictHostKeyChecking=accept-new -o UserKnownHostsFile="$dir/known_hosts" root@127.0.0.1)
}

# Emulated without AVX: with it FreeBSD 15.1's ZFS panicked at each start under QEMU 8.2.2, in its AVX2 checksum code.
# boot NAME [QEMU ARGUMENT...]: start QEMU and wait until ssh answers
boot() {
	local dir=$VMS/$1 name=$1 port i accel=(-accel "tcg${TB:+,tb-size=$TB}" -cpu "max,-avx,-avx2") tries=300
	shift
	port=$(cat "$dir/port")
	if [ -w /dev/kvm ]; then accel=(-accel kvm -cpu host) tries=60; else echo "no KVM: emulated, slow"; fi
	# shellcheck disable=SC2086 # HFS_VM_ARGS is a list of arguments without spaces in them
	qemu-system-x86_64 -name "$name" "${accel[@]}" -smp "${CPUS:-2}" -m "${MEM:-2048}" -display none \
		-serial "file:$dir/console.log" -pidfile "$dir/vm.pid" -daemonize \
		-drive "file=$dir/root.qcow2,if=virtio,format=qcow2" \
		-drive "file=$dir/data.img,if=virtio,format=raw,cache=writeback" -cdrom "$dir/seed.iso" \
		-netdev "user,id=n0,hostfwd=tcp:127.0.0.1:$port-:22" -device "virtio-net-pci,netdev=n0,mac=$(mac 1 "$port")" "$@" ${HFS_VM_ARGS:-}
	for ((i = 0; i < tries; i++)); do
		on_vm "$name" 'test -e /root/seeded' 2>/dev/null && return 0
		sleep 3
	done
	die "$name does not answer; see $dir/console.log"
}

mac() { printf '52:54:00:%02x:%02x:%02x' "$1" $(($2 / 256)) $(($2 % 256)); }

# start: the first time without the private wire. Both systems ask for an address on every
# card they do not know yet, nobody answers there, and that held up the first start for minutes.
start() {
	local dir=$VMS/$1
	[ -e "$dir/root.qcow2" ] || die "no VM $1"
	! runs "$1" || die "$1 runs already"
	if [ ! -e "$dir/seeded" ]; then
		boot "$1"
		stop "$1"
		touch "$dir/seeded"
	fi
	boot "$1" -netdev "socket,id=n1,mcast=230.77.0.1:7700,localaddr=127.0.0.1" \
		-device "virtio-net-pci,netdev=n1,mac=$(mac 2 "$(cat "$dir/port")")"
	echo "$1 is up"
}

stop() {
	local i
	runs "$1" || { echo "$1 is off"; return 0; }
	on_vm "$1" 'shutdown -p now 2>/dev/null || poweroff' || true
	for ((i = 0; i < 60; i++)); do
		runs "$1" || { echo "$1 is off"; return 0; }
		sleep 2
	done
	die "$1 still runs after two minutes; nothing is forced"
}

list() {
	local d
	for d in "$VMS"/*/port; do
		[ -e "$d" ] || continue
		d=$(basename "$(dirname "$d")")
		echo "$d port $(cat "$VMS/$d/port") $(runs "$d" && echo running || echo off)"
	done
}

[ $# -gt 0 ] || { sed -n '2,/^set /p' "$0" | grep '^#'; exit 2; }
case $1 in
make) [ $# = 4 ] || die "make freebsd|rocky NAME PORT"; make_vm "$2" "$3" "$4" ;;
start | stop) [ $# = 2 ] || die "$1 NAME"; "$1" "$2" ;;
ssh) [ $# -ge 2 ] || die "ssh NAME [COMMAND...]"; ssh_to "$2"; shift 2; exec ssh "${SSH[@]}" "$@" ;; # exec: who kills this ends the ssh
tunnel)
	[ $# -ge 3 ] || die "tunnel NAME PORT..."
	ssh_to "$2"
	way=()
	for port in "${@:3}"; do way+=(-R "127.0.0.1:$port:127.0.0.1:$port"); done
	exec ssh -o ExitOnForwardFailure=yes -N "${way[@]}" "${SSH[@]}"
	;;
cut)
	{ [ $# = 2 ] && runs "$2"; } || die "${2:-NAME} does not run"
	kill -9 "$(cat "$VMS/$2/vm.pid")"
	;;
address)
	{ [ $# = 2 ] && [ -e "$VMS/$2/port" ]; } || die "no VM ${2:-NAME}"
	address "$(cat "$VMS/$2/port")"
	;;
list) list ;;
*) die "unknown command $1" ;;
esac
