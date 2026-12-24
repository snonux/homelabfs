#!/bin/sh
# canary-dataset-vm.sh (task qk5, CN2): canary-dataset.sh on real ZFS, in a
# FreeBSD VM that may be thrown away. NEVER on a lab host: it refuses a
# machine that is no VM guest or that has bhyve loaded. It uses only a pool
# on a 1 GiB file that it makes below /var/tmp, a jail "hfsct" and one epair.
# docs/design/Canary-plan.md, "The dataset tool": how to call it and what it
# must print.
#
#     sh tools/lab/canary-dataset-vm.sh [--homelabfs /path/to/homelabfs]
#
# Dataset part: the default 4 GiB quota is refused on the small pool; a dry
# run makes nothing; create and verify pass; a snapshot, a foreign property,
# a file and an open file are each refused; a local write over the quota fails.
# NFS part (only with --homelabfs, needs python3): nfs-serve runs in the jail
# on a volume in the dataset; canary-quota-client.py writes until the server
# refuses (it must be NFS3ERR_NOSPC), then the daemon is stopped, started
# again, and the acknowledged bytes are read back.
# At the end destroy removes the dataset and the parent, then the pool goes.
# After a failure everything is kept and named. Exit status: 0 pass, 1 fail,
# 2 refused.
set -eu

HERE=$(cd "$(dirname "$0")" && pwd)
TOOL=$HERE/canary-dataset.sh
CLIENT_PY=$HERE/canary-quota-client.py
RUN=canary-$(date -u +%Y%m%d)-r1
MNT=/var/tmp/hfs-nfs7-$RUN
QUOTA=100663296 # 96 MiB: below the 128 MiB that one volume may hold, so the quota comes first
JAIL=hfsct
SERVER=172.31.254.1 CLIENT=172.31.254.2 PORT=32049
BIN='' N=0 UP='' PID=''

refuse() {
	echo "REFUSED $*" >&2
	exit 2
}
ok() {
	N=$((N + 1))
	echo "ok $N $*"
}
stop() {
	echo "FAIL $*"
	[ -z "$PID" ] || kill -TERM "$PID" 2>/dev/null || true
	[ ! -f "$W/tool.out" ] || sed 's/^/    /' "$W/tool.out"
	echo "RESULT FAIL canary-dataset-vm; kept for a person: $W, pool $POOL${UP:+, jail $JAIL and its epair}"
	exit 1
}
# tool ACTION [ARGS]: the tool's output goes to $W/tool.out, its status to RC.
tool() {
	a=$1
	shift
	RC=0
	sh "$TOOL" "$a" --run "$RUN" --pool "$POOL" "$@" >"$W/tool.out" 2>&1 || RC=$?
}
says() { grep -q "$1" "$W/tool.out"; }
# want STATUS 'TEXT' MESSAGE: the last tool call ended so and said so.
want() {
	[ "$RC" = "$1" ] || stop "$3"
	[ -z "$2" ] || says "$2" || stop "$3"
}

guards() {
	[ "$(uname -s)" = FreeBSD ] || refuse "this runs in a FreeBSD VM"
	[ "$(id -u)" = 0 ] || refuse "this needs root in the VM"
	[ "$(sysctl -n kern.vm_guest)" != none ] || refuse "this machine is no VM guest; the script never runs on a lab host"
	! kldstat -q -m vmm || refuse "bhyve is loaded: this is a VM host, not a test VM"
	! zpool list -H -o name | grep -q '^hfsct' || refuse "a pool hfsct... of an earlier run exists; a person removes it first"
	! jls -j "$JAIL" jid >/dev/null 2>&1 || refuse "jail $JAIL exists"
	[ ! -e "$MNT" ] && [ ! -e "/var/tmp/hfs-nfs7-keep/$RUN" ] || refuse "$MNT or this run's journal exists (one run per day and VM)"
	[ -z "$BIN" ] || [ -x "$BIN" ] || refuse "$BIN is no program"
	[ -z "$BIN" ] || command -v python3 >/dev/null || refuse "the NFS part needs python3"
}

dataset_part() {
	tool create --apply
	want 2 'less than 20%' "the default 4 GiB quota was not refused on a 1 GiB pool"
	ok "the default quota is refused: the pool has too little room"
	tool create --quota "$QUOTA"
	want 0 '' "the dry run failed"
	! zfs list "$POOL/hfs-canary" >/dev/null 2>&1 || stop "the dry run made something"
	ok "a dry run shows the commands and makes nothing"
	tool create --quota "$QUOTA" --apply
	want 0 'PASS create' "create"
	zfs get -H -o property,value,source all "$DS" >"$W/properties.txt"
	tool verify
	want 0 '' "verify after create"
	mount | grep -q " on $MNT (zfs" || stop "$MNT is no ZFS mount"
	ok "create makes $DS with quota $QUOTA, mounted at $MNT; verify passes"
	zfs snapshot "$DS@foreign"
	tool verify
	want 1 'snapshots or bookmarks' "a snapshot was not seen by verify"
	tool destroy --dataset "$DS" --apply
	want 2 '' "destroy did not refuse a dataset with a snapshot"
	zfs list "$DS@foreign" >/dev/null || stop "the snapshot is gone"
	zfs destroy "$DS@foreign"
	zfs set org.example:foreign=1 "$DS"
	tool verify
	want 1 'was not set by create' "a foreign property was not seen by verify"
	zfs inherit org.example:foreign "$DS"
	tool verify
	[ "$RC" = 0 ] || stop "verify does not pass again after the snapshot and the property are gone"
	ok "a snapshot and a foreign property are each refused, and verify passes again without them"
}

local_fill() {
	if dd if=/dev/random of="$MNT/fill" bs=1m count=200 2>"$W/dd.err"; then stop "200 MiB fitted below a quota of $QUOTA bytes"; fi
	grep -qi 'quota exceeded' "$W/dd.err" || stop "the write did not end with EDQUOT: $(tail -n 1 "$W/dd.err")"
	ok "a local write over the quota fails: $(grep -i 'quota exceeded' "$W/dd.err" | head -n 1)"
	tool destroy --dataset "$DS" --apply
	want 2 'is not empty' "destroy did not refuse a dataset with a file"
	rm -f "$MNT/fill"
	i=0 # ZFS gives the room back with its next transaction group
	while [ "$i" -lt 30 ] && [ "$(zfs get -Hp -o value used "$DS")" -gt 1048576 ]; do
		sleep 1
		i=$((i + 1))
	done
	(cd "$MNT" && exec sleep 300) &
	holder=$!
	sleep 1
	tool destroy --dataset "$DS" --apply
	kill "$holder" 2>/dev/null || true
	wait "$holder" 2>/dev/null || true
	want 2 'files are open' "destroy did not refuse a dataset that a process has open"
	ok "destroy refuses a dataset with a file in it and one that a process holds"
}

# serve N: the daemon in the jail; ready within 30 s or not at all.
serve() {
	jexec "$JAIL" "$BIN" nfs-serve --config "$V/config.json" --disposable-validation >"$W/server$1.out" 2>"$W/server$1.err" &
	PID=$!
	i=0
	while [ "$i" -lt 300 ] && ! grep -q '^{"profile"' "$W/server$1.out" && kill -0 "$PID" 2>/dev/null; do
		sleep 0.1
		i=$((i + 1))
	done
	grep -q '^{"profile"' "$W/server$1.out"
}
unserve() {
	kill -TERM "$PID" 2>/dev/null || true
	wait "$PID" 2>/dev/null || true
	PID=''
}

nfs_setup() {
	a=$(ifconfig epair create)
	b=${a%a}b
	UP=$a
	jail -c name="$JAIL" path=/ host.hostname="$JAIL" vnet persist vnet.interface="$b"
	ifconfig "$a" inet "$CLIENT/24" up
	jexec "$JAIL" ifconfig "$b" inet "$SERVER/24" up
	V=$MNT/vol
	mkdir -m 0700 "$V"
	node=$("$BIN" node-init --control "$V/control" | sed -n 's/.*"node_id": *"\([^"]*\)".*/\1/p')
	[ -n "$node" ] || stop "node-init gave no node_id"
	printf '{"format_version":1,"node_id":"%s","volume_id":"%s","control_dir":"%s/control","volume_dir":"%s/volume","mountpoint":"%s/fuse-unused",\n "nfs_listen":"%s:%s","nfs_client":"%s","nfs_logical_bytes":134217728}\n' \
		"$node" "$(uuidgen | tr 'A-F' 'a-f')" "$V" "$V" "$V" "$SERVER" "$PORT" "$CLIENT" >"$V/config.json"
	"$BIN" volume-init --config "$V/config.json" --disposable-validation >"$W/init.log" 2>&1 || stop "volume-init: $(tail -n 1 "$W/init.log")"
}

nfs_part() {
	nfs_setup
	serve 1 || stop "the daemon was not ready: $(tail -n 1 "$W/server1.err")"
	filled=$(python3 "$CLIENT_PY" fill --server "$SERVER" --port "$PORT" --source "$CLIENT" --name fill) || true
	echo "$filled" >"$W/fill.out"
	zfs get -Hp -o property,value used,available,quota "$DS" >"$W/space-full.txt"
	unserve
	case $filled in
	*'status=28 (NFS3ERR_NOSPC)'*) ok "a full quota gives ENOSPC to the client: $filled" ;;
	*) stop "a full quota did not give ENOSPC to the client: $filled; the daemon said: $(tail -n 1 "$W/server1.err")" ;;
	esac
	serve 2 || stop "the volume does not open again on the full dataset: $(tail -n 1 "$W/server2.err")"
	bytes=$(printf '%s\n' "$filled" | sed -n 's/.*bytes=\([0-9]*\).*/\1/p')
	sum=$(printf '%s\n' "$filled" | sed -n 's/.*sha256=\([0-9a-f]*\).*/\1/p')
	read_back=$(python3 "$CLIENT_PY" check --server "$SERVER" --port "$PORT" --source "$CLIENT" --name fill --bytes "$bytes" --sha256 "$sum") || true
	unserve
	case $read_back in
	*'sha256 same') ok "the volume opens again and gives every acknowledged byte back: $read_back" ;;
	*) stop "the volume opened again, but: $read_back" ;;
	esac
	jail -r "$JAIL"
	ifconfig "$UP" destroy
	UP=''
	rm -rf -- "$MNT/vol"
}

finish() {
	tool destroy --dataset "$DS" --apply
	want 0 'PASS destroy' "destroy of the run's own, empty dataset"
	[ ! -e "$MNT" ] || stop "$MNT is left"
	tool destroy --dataset "$POOL/hfs-canary" --apply
	want 0 '' "destroy of the parent"
	[ "$(zfs list -H -o name -r -t all "$POOL")" = "$POOL" ] || stop "something is left in $POOL"
	ok "destroy removes exactly the dataset, then the parent; the pool is as before"
	zpool destroy "$POOL"
	rm -f "$W/pool.img"
	part="with the NFS part"
	[ -n "$BIN" ] || part="dataset part only: no --homelabfs, the NFS part did not run"
	echo "RESULT PASS canary-dataset-vm, $N steps, $part; logs in $W"
}

main() {
	case $# in
	0) ;;
	2) [ "$1" = --homelabfs ] || refuse "usage: canary-dataset-vm.sh [--homelabfs PROGRAM]"; BIN=$2 ;;
	*) refuse "usage: canary-dataset-vm.sh [--homelabfs PROGRAM]" ;;
	esac
	guards
	umask 077
	W=$(mktemp -d /var/tmp/hfsct.XXXXXX)
	POOL=hfsct$$
	DS=$POOL/hfs-canary/$RUN
	truncate -s 1g "$W/pool.img"
	zpool create -m none -O compression=off "$POOL" "$W/pool.img"
	dataset_part
	local_fill
	[ -z "$BIN" ] || nfs_part
	finish
}

main "$@"
