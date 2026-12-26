#!/bin/bash
# canary-pair-vm.sh (task yk5): one VM of the pair for the canary's rehearsal, by
# QEMU without root. docs/lab/Canary-rehearsal.md, "The two VMs".
#
#   canary-pair-vm.sh DIR/NAME on      starts it; only where there is the loopback alone (canary-pair-net.sh)
#   canary-pair-vm.sh DIR/NAME off     the power button, then waits; nothing is ever forced
#   canary-pair-vm.sh DIR/NAME state   "running" or "shut off"
#   canary-pair-vm.sh DIR/NAME save    the snapshot `canary` of its disk; once, and only of a VM that is off
#   canary-pair-vm.sh DIR/NAME back    the disk as it was at `save`: all since then is LOST; only of a VM that is off
#
# Its files: NAME.qcow2, the disk; NAME.args, QEMU's other arguments, one on each
# line (# begins a comment line). It makes NAME.pid and NAME.mon beside them.
#
# Exit status: 0; 1 it did not go up or down; 2 refused, nothing was changed.
set -uo pipefail
OFF_S=${PAIR_OFF_S:-110} # canary_rehearse.py waits 120 s for ROCKY_STOP

refuse() { echo "REFUSED $*" >&2; exit 2; }

# runs: the pid file may be old, and its number another program's by now.
runs() {
	local pid
	pid=$(cat "$VM.pid" 2>/dev/null) && [[ $pid =~ ^[0-9]+$ ]] &&
		tr '\0' '\n' 2>/dev/null <"/proc/$pid/cmdline" | grep -qxF "$VM.pid"
}

on() {
	local line args=()
	! runs || refuse "$VM runs already"
	[ -f "$VM.args" ] || refuse "$VM.args is not there"
	# The kernel takes no longer path for a socket (108 bytes with its end), and QEMU says so only after it began.
	[ "$(printf %s "$VM.mon" | wc -c)" -le 107 ] || refuse "the path $VM.mon has over 107 bytes, too many for QEMU's monitor: a shorter folder"
	[ "$(ip -o link show | awk '{print $2}')" = lo: ] || refuse "there is more than the loopback here: start it in canary-pair-net.sh"
	while IFS= read -r line || [ -n "$line" ]; do
		case $line in '' | '#'*) ;; *) args+=("$line") ;; esac
	done <"$VM.args"
	qemu-system-x86_64 -name "$(basename "$VM")" -drive "file=$VM.qcow2,format=qcow2,if=virtio" "${args[@]}" \
		-display none -daemonize -pidfile "$VM.pid" -monitor "unix:$VM.mon,server=on,wait=off" </dev/null || return 1
	runs
}

off() {
	local t0=$SECONDS
	runs || return 0
	python3 -c '
import socket, sys
s = socket.socket(socket.AF_UNIX)
s.settimeout(10)
s.connect(sys.argv[1])
s.recv(4096)
s.sendall(b"system_powerdown\n")
s.recv(4096)' "$VM.mon" || return 1
	while runs; do
		[ $((SECONDS - t0)) -lt "$OFF_S" ] || { echo "$VM still runs after $OFF_S s; nothing is forced" >&2; return 1; }
		sleep 0.5
	done
}

saved() { qemu-img snapshot -l "$VM.qcow2" | awk '$2 == "canary" {found = 1} END {exit !found}'; }

main() {
	[ $# = 2 ] || { sed -n '5,9p' "$0" >&2; exit 2; }
	[ -f "$1.qcow2" ] || refuse "$1.qcow2 is not there"
	VM=$(realpath "$1.qcow2") && VM=${VM%.qcow2}
	case $2 in
	on | off) "$2" ;;
	state) if runs; then echo running; else echo 'shut off'; fi ;;
	save | back)
		! runs || refuse "$VM runs: off first"
		if [ "$2" = save ]; then
			! saved || refuse "$VM has its snapshot already: qemu-img snapshot -d canary $VM.qcow2 takes it away"
			qemu-img snapshot -c canary "$VM.qcow2"
		else
			saved || refuse "$VM has no snapshot: save makes it"
			qemu-img snapshot -a canary "$VM.qcow2"
		fi
		;;
	*) sed -n '5,9p' "$0" >&2; exit 2 ;;
	esac
}
main "$@"
