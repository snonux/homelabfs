#!/bin/sh
# native-suite-host.sh (task 205): what the native suite needs on f3
# (docs/lab/Native-suite.md), read-only. Runs as root, always on stdin:
#     ssh f3 'doas -n /bin/sh -s -- facts' < tools/lab/native-suite-host.sh
# `facts rows` asks for more room, for a window with the parts row-*; `room` looks at
# the room alone, before each of these parts.
# fence-host.sh looks at Rocky, the processes and hfs-test0; this adds the
# other two guests, room on the disk, and the memory for three guests, which
# vms.sh start-lab asks for only when Rocky is down already.
# One "OK" or "BAD" line each. Exit: 0 all OK, 1 any BAD, 2 refused.
set -eu
LC_ALL=C TZ=UTC
export LC_ALL TZ
PATH=/sbin:/bin:/usr/sbin:/usr/bin:/usr/local/sbin:/usr/local/bin
export PATH
P=
LAB=$P/zroot/bhyve/homelabfs-lab
MINFREE=8  # GiB: three runs of 2 GiB at most, and what the guests log
NEED=10240 # MiB: vms.sh start-lab wants 10 GiB free and inactive
BAD=0

ok() { echo "OK $*"; }
bad() {
	echo "BAD $*"
	BAD=1
}
match() { printf '%s\n' "$1" | grep -Eqx -- "$2"; }
number() {
	n=$("$@" 2>/dev/null | tr -d ' ') || n=
	if match "$n" '[0-9]{1,18}'; then echo "$n"; else echo unread; fi
}

guests() {
	rows=$(vm list) || rows=
	for n in 0 1 2; do
		g=hfs-test$n
		state=$(printf '%s\n' "$rows" | awk -v g="$g" '$1 == g {print $NF}')
		if [ "$state" = Stopped ]; then ok "$g is Stopped"; else bad "$g is '$state', want Stopped"; fi
		memory=$(sysrc -f "$LAB/$g/$g.conf" -n memory 2>/dev/null) || memory=unread
		if [ "$memory" = 2G ]; then ok "$g has 2G"; else bad "$g has memory '$memory', want 2G"; fi
		for d in disk0.img disk1.img; do
			if [ -f "$LAB/$g/$d" ]; then ok "$g has $d"; else bad "$g has no $d"; fi
		done
	done
}

room() {
	ds=$(zfs list -H -o name "$LAB") || ds=
	free=$(number zfs get -Hp -o value available "$ds")
	if [ "$free" != unread ] && [ "$free" -ge $((MINFREE * 1073741824)) ]; then ok "$free bytes free"; else bad "$free bytes free, want $MINFREE GiB"; fi
}

# memory: as start-lab counts it, free and inactive pages, plus what Rocky's
# bhyve gives back. Some of the inactive pages may be Rocky's: they are left out.
memory() {
	pid=$(vm list | awk '$1 == "rocky" {gsub(/[()]/, "", $NF); print $NF}')
	match "$pid" '[1-9][0-9]{1,9}' || { bad "Rocky has no pid: '$pid'"; return 0; }
	rss=$(number ps -p "$pid" -o rss=)
	page=$(number sysctl -n hw.pagesize)
	free=$(number sysctl -n vm.stats.vm.v_free_count)
	case " $rss $page $free " in *unread*) bad 'memory was not read'; return 0 ;; esac
	mib=$(((rss * 1024 + free * page) / 1048576))
	if [ "$mib" -ge "$NEED" ]; then ok "$mib MiB for three guests once Rocky is down"; else bad "$mib MiB once Rocky is down, start-lab wants $NEED"; fi
}

case $* in
facts) ;;
'facts rows' | room) MINFREE=20 ;; # the file of one part can grow to 4 GiB in each guest, and it stays
*) echo "REFUSED action: $*" >&2; exit 2 ;;
esac
if [ "$*" = room ]; then
	room
	exit "$BAD"
fi
guests
room
memory
exit "$BAD"
