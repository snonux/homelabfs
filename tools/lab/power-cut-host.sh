#!/bin/sh
# power-cut-host.sh (task o55): the f3 side of the power-cut test
# (docs/lab/Power-cut.md). Runs as root, always on stdin:
#     ssh f3 'doas -n /bin/sh -s -- ACTION ARGS' < tools/lab/power-cut-host.sh
# No argument may be a VM name: fence-host.sh counts every process with the
# guest's name as a word as the guest.
#
#   facts [GIB]                read-only: what the test needs on f3, with GIB free
#                              for the guest's disk (the window works that out from
#                              its cases), and how the disk is attached; exit 1 on
#                              any BAD
#   disktype OLD NEW [apply]   give the guest's data disk (disk1) the type NEW,
#                              nvme or virtio-blk, only if it has OLD and the
#                              guest is stopped. Swap the two for the way back.
#                              Dry run unless the last argument is "apply"
#   space GIB                  read-only: exit 1 if the guest's disk has less
#                              room to grow on f3 (its quota counts too)
#   cut PID START [apply]      power hfs-test0 off without a word to it, only if
#                              PID is its exact bhyve of that start. Dry run
#                              unless the last argument is "apply"
#   syncs PID START SECONDS    read-only: trace that bhyve's system calls for
#                              SECONDS and print its syncs, "FD N" of disk1.img,
#                              "COUNT NAME N" for each call and "CALLS N", all
# It touches no other VM, no disk image and no dataset. The one file it changes is
# hfs-test0.conf, by disktype, and in it one line.
# Exit: 0 done, 1 a check failed, 2 refused.
set -eu
umask 077
LC_ALL=C TZ=UTC
export LC_ALL TZ
PATH=/sbin:/bin:/usr/sbin:/usr/bin:/usr/local/sbin:/usr/local/bin
export PATH
P=
GUEST=hfs-test0
LAB=$P/zroot/bhyve/homelabfs-lab
CONF=$LAB/$GUEST/$GUEST.conf
MINFREE=35 # GiB for the guest's disk, if facts is called by hand without a number
BAD=0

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

# room GIB: what is free for the guest's disk, with the quota above it.
room() {
	ds=$(zfs list -H -o name "$LAB/$GUEST/disk1.img") || refuse "no dataset for the guest's disk"
	free=$(zfs get -Hp -o value available "$ds")
	match "$free" '[0-9]{1,18}' || refuse "free space: $free"
	if [ "$free" -ge $(($1 * 1073741824)) ]; then ok "$free bytes free"; else bad "$free bytes free, want $1 GiB"; fi
}
space() {
	match "$1" '[1-9][0-9]?' || refuse 'GiB'
	room "$1"
}

# value_of KEY: what vm-bhyve 1.7.5 reads for KEY (config::load, config::get): the
# first line that begins with it, up to a "#", without quotes.
value_of() {
	awk -F'#' -v k="$1=" 'index($1, k) == 1 {s = substr($1, length(k) + 1); gsub(/"/, "", s); sub(/ *$/, "", s); print s; exit}' "$CONF"
}
# flushes TYPE: bhyve of FreeBSD 15.1 announces a write cache for it. Without that
# the guest never sends a flush (pci_nvme.c leaves out the bit "present").
flushes() { case $1 in virtio-blk | ahci-hd) ;; *) return 1 ;; esac; }

facts() {
	want=${1:-$MINFREE}
	match "$want" '[1-9][0-9]{0,2}' || refuse 'GiB'
	missing=
	for c in awk bhyve grep kdump ktrace mktemp procstat ps rm sleep timeout vm zfs; do
		command -v "$c" >/dev/null || missing="$missing $c"
	done
	if [ -z "$missing" ]; then ok 'commands'; else bad "commands missing:$missing"; fi
	room "$want"
	echo "disk1.img is on $ds, sync $(zfs get -H -o value sync "$ds"), recordsize $(zfs get -H -o value recordsize "$ds")"
	# disk1_opts such as "nocache", "direct" or "sync" change what a flush does.
	grep -E '^disk[01]_' "$CONF" | sed 's/^/config: /'
	type=$(value_of disk1_type)
	if flushes "$type"; then
		ok "disk1_type $type: bhyve announces a write cache, so the guest sends its flushes"
	else
		bad "disk1_type '$type': bhyve announces no write cache for it, so the guest never sends a flush and the case flush has to fail (disktype, docs/lab/Power-cut.md 5)"
	fi
}

# stopped: nothing on f3 shows the guest, and no call that starts it is on its way.
stopped() {
	rows=$(vm list) || refuse 'vm list failed'
	state=$(printf '%s\n' "$rows" | awk -v n="$GUEST" '$1 == n {print $NF}')
	[ "$state" = Stopped ] || refuse "$GUEST is '$state', not Stopped"
	[ ! -e "$P/dev/vmm/$GUEST" ] || refuse "$GUEST has a vmm context"
	table=$(ps -ax -ww -o pid= -o args=) || refuse 'ps failed'
	users=$(printf '%s\n' "$table" | awk -v n="$GUEST" '{for (i = 2; i <= NF; i++) if ($i == n) {print; next}}
		/-- .?start-(guest0|lab)/')
	[ -z "$users" ] || refuse "processes of $GUEST: $users"
}
# other_lines FILE: all but the line of the type.
other_lines() { grep -v '^disk1_type=' "$1"; }
one_file() { # the file is the lab's own, not a link to another one
	for d in "$P/zroot" "$P/zroot/bhyve" "$LAB" "$LAB/$GUEST"; do [ -d "$d" ] && [ ! -L "$d" ] || refuse "$d is no real folder"; done
	[ "$(stat -f '%HT %u' "$CONF")" = 'Regular File 0' ] || refuse "$CONF is no file of root"
}
changed() { # changed OLD-COPY NEW MODE: only the one line is new
	other_lines "$1" >"$dir/others"
	other_lines "$CONF" | cmp -s - "$dir/others" && [ "$(grep -c '^' "$CONF")" = "$(grep -c '^' "$1")" ] &&
		[ "$(grep '^disk1_type=' "$CONF")" = "disk1_type=\"$2\"" ] && [ "$(value_of disk1_type)" = "$2" ] &&
		[ "$(stat -f '%p %u %g' "$CONF")" = "$3" ]
}
disktype() {
	for t in "$1" "$2"; do case $t in nvme | virtio-blk) ;; *) refuse "type '$t'" ;; esac; done
	[ "$1" != "$2" ] || refuse 'twice the same type'
	one_file
	stopped
	[ "$(value_of disk1_name)" = disk1.img ] || refuse "disk1 is '$(value_of disk1_name)', not disk1.img"
	[ "$(grep -c 'disk1_type' "$CONF")" = 1 ] || refuse 'disk1_type is not in exactly one line'
	if [ "$(value_of disk1_type)" = "$2" ]; then
		ok "disk1_type is $2 already: nothing to do"
		return 0
	fi
	grep -qx "disk1_type=\"$1\"" "$CONF" || refuse "disk1_type is not \"$1\": $(grep '^disk1_type' "$CONF" || true)"
	# vm-bhyve hands the word to bhyve as it is.
	known=$(bhyve -s help) || refuse 'bhyve -s help failed'
	printf '%s\n' "$known" | grep -qx "$2" || refuse "this bhyve has no device $2"
	echo "sha256 $(sha256 -q "$CONF") before"
	echo "+ sysrc -f $CONF disk1_type=$2"
	[ "$APPLY" = 1 ] || return 0
	dir=$(mktemp -d "$P/var/tmp/hfs-power-cut-conf.XXXXXX") || refuse mktemp
	cp "$CONF" "$dir/old"
	mode=$(stat -f '%p %u %g' "$CONF")
	sysrc -f "$CONF" "disk1_type=$2" || bad 'sysrc failed'
	if [ "$BAD" = 1 ] || ! changed "$dir/old" "$2" "$mode"; then
		cp "$dir/old" "$CONF"
		cmp -s "$dir/old" "$CONF" || refuse "$CONF is damaged: its old content is in $dir/old"
		bad "more or less than the one line changed: the old content is back, a copy is in $dir/old"
		return 0
	fi
	rm "$dir/old" "$dir/others"
	rmdir "$dir"
	sync
	echo "sha256 $(sha256 -q "$CONF") after"
	ok "disk1_type is $2, every other line is as before"
	stopped # started meanwhile it may have either type
}

start_of() { ps -ww -p "$1" -o lstart= | awk 'NF {$1 = $1; gsub(/ /, "_"); print}'; }
# the_guest PID START: PID is hfs-test0's bhyve of that start, nothing else.
the_guest() {
	match "$1" '[1-9][0-9]{1,9}' || refuse 'pid'
	args=$(ps -ww -p "$1" -o args=) || refuse "no process $1"
	[ "$args" = "bhyve: $GUEST (bhyve)" ] || refuse "process $1 is '$args'"
	[ "$(start_of "$1")" = "$2" ] || refuse "process $1 has another start"
	[ "$(procstat -b "$1" | awk 'NR == 2 {print $NF}')" = /usr/sbin/bhyve ] || refuse "process $1 is not bhyve"
}

cut() {
	the_guest "$1" "$2"
	echo "+ vm poweroff -f $GUEST"
	[ "$APPLY" = 1 ] || return 0
	timeout 20 vm poweroff -f "$GUEST"
	ok 'power is off'
}

syncs() {
	the_guest "$1" "$2"
	match "$3" '[1-9][0-9]?' || refuse 'seconds'
	fd=$(procstat -f "$1" | awk '$NF ~ /\/disk1\.img$/ {print $3}')
	match "$fd" '[0-9]+' || refuse "descriptor of disk1.img: '$fd'"
	dir=$(mktemp -d "$P/var/tmp/hfs-power-cut.XXXXXX") || refuse mktemp
	# The trace ends whatever ends this script.
	trap 'ktrace -c -p "$1" 2>/dev/null || true; rm -f "$dir/trace"; rmdir "$dir"' EXIT
	trap 'exit 1' HUP INT TERM
	ktrace -t c -f "$dir/trace" -p "$1"
	echo READY
	sleep "$3"
	ktrace -c -p "$1"
	echo "FD $fd"
	kdump -f "$dir/trace" | awk '
		/ CALL / {
			calls++
			if (!shown || / CALL +(fsync|fdatasync)\(/) { print; shown = 1 }
			name = $0; sub(/^.* CALL +/, "", name); sub(/\(.*/, "", name); gsub(/[^A-Za-z0-9_]/, "", name)
			count[name == "" ? "unknown" : name]++
		}
		END { for (name in count) print "COUNT " name, count[name]; print "CALLS " calls + 0 }'
}

main() {
	APPLY=0
	action=${1-}
	[ $# = 0 ] || shift
	case "$action $#" in
	'facts 0' | 'facts 1' | 'space 1' | 'cut 2' | 'disktype 2' | 'syncs 3') ;;
	'cut 3' | 'disktype 3')
		[ "$3" = apply ] || refuse "last argument: $3"
		APPLY=1
		;;
	*) refuse "action or argument count: $action $#" ;;
	esac
	"$action" "$@"
	exit "$BAD"
}
main "$@"
