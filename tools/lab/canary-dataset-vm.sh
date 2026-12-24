#!/bin/sh
# canary-dataset-vm.sh (task qk5, CN2): canary-dataset.sh on real ZFS, in a
# FreeBSD VM that may be thrown away. NEVER on a lab host: it refuses a
# machine that is no VM guest or that has bhyve loaded. It uses only pools on
# files that it makes below /var/tmp, a jail "hfsct" and one epair.
# docs/design/Canary-plan.md, "The dataset tool": how to call it and what it
# must print.
#
#     sh tools/lab/canary-dataset-vm.sh [--homelabfs /path/to/homelabfs]
#
# Dataset part: the default 4 GiB quota is refused on the small pool; a dry
# run makes nothing; create and verify pass; a snapshot, a foreign property,
# a file and an open file are each refused; a local write over the quota fails.
# Measurements of review qk5: M1 (covered and moved mounts), M9 (read-only by
# mount -u), M11 (how fast "used" follows), M8, M4, M7, M6, M5, M2, M3 on plain
# ZFS. M10 (a reset of the VM) is not in it: it needs a hand outside the VM.
# NFS part (only with --homelabfs, needs python3): nfs-serve runs in the jail
# on a volume in the dataset; canary-quota-client.py writes until the server
# refuses (it should be NFS3ERR_NOSPC), then the daemon is stopped and started
# again and the acknowledged bytes are read back. If the daemon does not do
# that (its fault el5), the way out is taken: the quota is raised, the daemon
# started, and every acknowledged byte read back. Only bytes that are lost
# or changed then are a FAIL.
# At the end destroy removes the dataset and the parent, then the pools go.
#
# Lines: "ok N ..." a step that must be so; "measured Mx ..." what real ZFS
# does, no verdict; "FINDING ..." something is not as it should be and the
# script went on. After a FAIL everything is kept and named.
# Exit status: 0 pass, 1 fail, 2 refused, 3 passed with findings.
set -eu

HERE=$(cd "$(dirname "$0")" && pwd)
TOOL=$HERE/canary-dataset.sh
CLIENT_PY=$HERE/canary-quota-client.py
QUOTA=100663296  # 96 MiB: below the 128 MiB that one volume may hold, so the quota comes first
RAISED=167772160 # 160 MiB: the way out of a full quota
SMALL=8388608    # the tool's USED_MAX
JAIL=hfsct
SERVER=172.31.254.1 CLIENT=172.31.254.2 PORT=32049
BIN='' N=0 F=0 UP='' PID='' EL5='' RUN='' MNT=''

refuse() {
	echo "REFUSED $*" >&2
	exit 2
}
ok() {
	N=$((N + 1))
	echo "ok $N $*"
}
finding() {
	F=$((F + 1))
	echo "FINDING $*"
}
measured() { echo "measured $*"; }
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
# plain COMMAND...: a command of the script itself; status to RC, output to OUT (one line).
plain() {
	RC=0
	OUT=$("$@" 2>&1) || RC=$?
	OUT=$(printf '%s' "$OUT" | tr '\n' ' ')
}
there() { if zfs list -H -o name "$1" >/dev/null 2>&1; then echo yes; else echo no; fi; }
used() { zfs get -Hp -o value used "$DS"; }
# settle: ZFS gives room back with a later transaction group; prints the seconds until "used" is small.
settle() {
	i=0
	while [ "$i" -lt 60 ] && [ "$(used)" -gt "$SMALL" ]; do
		sleep 1
		i=$((i + 1))
	done
	echo "$i"
}

guards() {
	[ "$(uname -s)" = FreeBSD ] || refuse "this runs in a FreeBSD VM"
	[ "$(id -u)" = 0 ] || refuse "this needs root in the VM"
	[ "$(sysctl -n kern.vm_guest)" != none ] || refuse "this machine is no VM guest; the script never runs on a lab host"
	! kldstat -q -m vmm || refuse "bhyve is loaded: this is a VM host, not a test VM"
	! zpool list -H -o name | grep -q '^hfsct' || refuse "a pool hfsct... of an earlier run exists; a person removes it first"
	! jls -j "$JAIL" jid >/dev/null 2>&1 || refuse "jail $JAIL exists"
	[ -z "$BIN" ] || [ -x "$BIN" ] || refuse "$BIN is no program"
	[ -z "$BIN" ] || command -v python3 >/dev/null || refuse "the NFS part needs python3"
	n=1 # the first run name of today that an earlier call did not use
	while [ -e "/var/tmp/hfs-nfs7-canary-$(date -u +%Y%m%d)-r$n" ] || [ -e "/var/tmp/hfs-nfs7-keep/canary-$(date -u +%Y%m%d)-r$n" ]; do
		n=$((n + 1))
		[ "$n" -le 99 ] || refuse "99 runs of today exist in this VM"
	done
	RUN=canary-$(date -u +%Y%m%d)-r$n
	MNT=/var/tmp/hfs-nfs7-$RUN
}

dataset_part() {
	tool create --apply
	want 2 'less than 20%' "the default 4 GiB quota was not refused on a 1 GiB pool"
	ok "the default quota is refused: the pool has too little room"
	tool create --quota "$QUOTA"
	want 0 '' "the dry run failed"
	[ "$(there "$POOL/hfs-canary")" = no ] || stop "the dry run made something"
	ok "a dry run shows the commands and makes nothing"
	tool create --quota "$QUOTA" --apply
	want 0 'PASS create' "create"
	zfs get -H -o property,value,source all "$DS" >"$W/properties.txt"
	mount >"$W/mount.txt"
	tool verify
	want 0 '' "verify after create"
	ok "create makes $DS with quota $QUOTA, mounted at $MNT; verify passes"
	measured "M11 a new, empty dataset: used $(used), referenced $(zfs get -Hp -o value referenced "$DS")"
	zfs snapshot "$DS@foreign"
	tool verify
	want 1 'snapshots or bookmarks' "a snapshot was not seen by verify"
	tool destroy --dataset "$DS" --apply
	want 2 '' "destroy did not refuse a dataset with a snapshot"
	[ "$(there "$DS@foreign")" = yes ] || stop "the snapshot is gone"
	zfs destroy "$DS@foreign"
	zfs set org.example:foreign=1 "$DS"
	tool verify
	want 1 'was not set by create' "a foreign property was not seen by verify"
	zfs inherit org.example:foreign "$DS"
	tool verify
	want 0 '' "verify does not pass again after the snapshot and the property are gone"
	ok "a snapshot and a foreign property are each refused, and verify passes again without them"
}

# both_refuse WHAT: verify fails and destroy refuses, and the dataset stays.
both_refuse() {
	tool verify
	want 1 'mount table' "M1: verify passed with the dataset $1"
	tool destroy --dataset "$DS" --apply
	want 2 'mount table' "M1: destroy did not refuse the dataset $1"
	[ "$(there "$DS")" = yes ] || stop "M1: the dataset is gone"
}

# M1: the directory that the tool looks into must be the dataset.
m1_mounts() {
	echo kept >"$MNT/m1-file"
	mount -t tmpfs tmpfs "$MNT"
	both_refuse "covered by a tmpfs"
	umount "$MNT"
	zfs unmount "$DS"
	mkdir "$W/elsewhere"
	plain mount -t zfs "$DS" "$W/elsewhere"
	if [ "$RC" = 0 ]; then
		both_refuse "mounted elsewhere by hand"
		umount "$W/elsewhere"
		ok "M1 a dataset covered by another mount, and one mounted elsewhere by hand, are refused by verify and destroy"
	else
		measured "M1 mount -t zfs of a dataset with a mount point is refused here: $OUT"
		both_refuse "not mounted"
		ok "M1 a dataset covered by another mount, and one that is not mounted, are refused by verify and destroy"
	fi
	zfs mount "$DS"
	[ "$(cat "$MNT/m1-file")" = kept ] || stop "M1: the file in the dataset is not there after the mounts"
	rm -f "$MNT/m1-file"
	tool verify
	want 0 '' "M1: verify does not pass again with the dataset back at its place"
}

# M9: read-only by "mount -u" is not the property's own value.
m9_readonly() {
	mount -u -o ro "$MNT"
	measured "M9 after mount -u -o ro, readonly (value, source): $(zfs get -H -o value,source readonly "$DS" | tr '\t' ' ')"
	tool verify
	if [ "$RC" = 1 ] && says 'readonly'; then ok "M9 verify refuses a dataset that was made read-only by mount -u"; else finding "M9 verify does not see a dataset that mount -u made read-only (status $RC)"; fi
	mount -u -o rw "$MNT"
	tool verify
	if [ "$RC" != 0 ]; then
		measured "M9 after mount -u -o rw verify still fails; readonly: $(zfs get -H -o value,source readonly "$DS" | tr '\t' ' '); the dataset is mounted anew"
		zfs unmount "$DS"
		zfs mount "$DS"
		tool verify
	fi
	want 0 '' "M9: verify does not pass again after the dataset is writable"
}

local_fill() {
	if dd if=/dev/random of="$MNT/fill" bs=1m count=200 2>"$W/dd.err"; then stop "200 MiB fitted below a quota of $QUOTA bytes"; fi
	grep -qi 'quota exceeded' "$W/dd.err" || stop "the write did not end with EDQUOT: $(tail -n 1 "$W/dd.err")"
	ok "a local write over the quota fails: $(grep -i 'quota exceeded' "$W/dd.err" | head -n 1)"
	tool destroy --dataset "$DS" --apply
	want 2 'is not empty' "destroy did not refuse a dataset with a file"
	rm -f "$MNT/fill"
	at_once=$(used)
	tool destroy --dataset "$DS" # a dry run: the same checks, and the dataset stays
	measured "M11 directly after the file was removed: used $at_once; a dry run of destroy then ends with status $RC ($(grep -c 'looks empty' "$W/tool.out") line 'looks empty'); below $SMALL after $(settle) s; then used $(used), referenced $(zfs get -Hp -o value referenced "$DS")"
	(cd "$MNT" && exec sleep 300) &
	holder=$!
	sleep 1
	tool destroy --dataset "$DS" --apply
	kill "$holder" 2>/dev/null || true
	wait "$holder" 2>/dev/null || true
	want 2 'files are open' "destroy did not refuse a dataset that a process has open"
	ok "destroy refuses a dataset with a file in it and one that a process holds"
}

# M8 and M4: what "zfs list" says for nothing, and for what is not there.
m8_m4_texts() {
	plain zfs list -H -o name -d 1 -t snapshot "$POOL/hfs-canary"
	if [ "$RC" = 0 ] && [ -z "$OUT" ]; then ok "M8 a list of snapshots without a snapshot prints nothing and ends with 0"; else finding "M8 a list without a match: status $RC, output '$OUT'"; fi
	plain zfs list -H -o name "$POOL/absent"
	measured "M4 an absent dataset: status $RC, '$OUT'"
	case "$RC $OUT" in "1 "*"dataset does not exist"*) ok "M4 an absent dataset is told with status 1 and 'dataset does not exist'" ;; *) finding "M4 the tool knows an absent dataset by the text 'dataset does not exist'; ZFS says: status $RC, '$OUT'" ;; esac
	plain zfs list -H -o name hfsctnopool/x
	measured "M4 an absent pool: status $RC, '$OUT'"
	truncate -s 128m "$W/pool2.img"
	zpool create -m none "${POOL}x" "$W/pool2.img"
	zpool export "${POOL}x"
	plain zfs list -H -o name "${POOL}x"
	measured "M4 an exported pool: status $RC, '$OUT'"
	RC=0
	sh "$TOOL" destroy --run "$RUN" --pool "${POOL}x" --dataset "${POOL}x/hfs-canary/$RUN" --apply >"$W/tool.out" 2>&1 || RC=$?
	if [ "$RC" != 0 ]; then ok "M4 destroy on an exported pool does not end with 0 and 'absent' (status $RC)"; else finding "M4 destroy on an exported pool ends with 0: $(tail -n 1 "$W/tool.out")"; fi
	zpool import -d "$W" "${POOL}x"
	zpool destroy "${POOL}x"
}

# M7, M6, M5: a mount over a file, a bookmark, and the directory after a destroy.
m7_m6_m5_plain() {
	mkdir "$W/m7"
	echo hidden >"$W/m7/file"
	plain zfs create -o mountpoint="$W/m7" "$POOL/m7"
	measured "M7 zfs create with a file in the mount point's directory: status $RC, dataset made $(there "$POOL/m7"), the file is $([ -e "$W/m7/file" ] && echo visible || echo hidden) $OUT"
	[ "$(there "$POOL/m7")" = yes ] || return 0
	zfs snapshot "$POOL/m7@s"
	zfs bookmark "$POOL/m7@s" "$POOL/m7#b"
	zfs destroy "$POOL/m7@s"
	plain zfs destroy "$POOL/m7"
	measured "M6 zfs destroy of a dataset with a bookmark: status $RC, dataset there $(there "$POOL/m7") $OUT"
	if [ "$(there "$POOL/m7")" = yes ]; then
		zfs destroy "$POOL/m7#b"
		zfs destroy "$POOL/m7"
	fi
	measured "M5 after zfs destroy the mount point's directory is $([ -d "$W/m7" ] && echo left || echo gone); the file in it is $([ -e "$W/m7/file" ] && echo there || echo gone)"
}

# M2: what stops a plain "zfs destroy", with no tool in between.
m2_busy() {
	zfs create -o mountpoint="$W/m2" "$POOL/m2"
	(cd "$W/m2" && exec sleep 300) &
	holder=$!
	sleep 1
	plain zfs destroy "$POOL/m2"
	state="status $RC, dataset there $(there "$POOL/m2"), mounted $(zfs get -H -o value mounted "$POOL/m2" 2>/dev/null || echo -)"
	kill "$holder" 2>/dev/null || true
	wait "$holder" 2>/dev/null || true
	case $state in "status 0"* | *"there no"* | *"mounted no") finding "M2 zfs destroy with a process inside: $state $OUT" ;; *) ok "M2 zfs destroy with a process inside fails and leaves the dataset mounted ($OUT)" ;; esac
	[ "$(there "$POOL/m2")" = yes ] || return 0
	[ "$(zfs get -H -o value mounted "$POOL/m2")" = yes ] || zfs mount "$POOL/m2"
	mkdir "$W/null"
	mount -t nullfs "$W/m2" "$W/null"
	plain zfs destroy "$POOL/m2"
	state="status $RC, dataset there $(there "$POOL/m2"), mounted $(zfs get -H -o value mounted "$POOL/m2" 2>/dev/null || echo -)"
	case $state in "status 0"* | *"there no"* | *"mounted no") finding "M2 zfs destroy with a nullfs mount of the directory elsewhere, which fstat and jls do not show: $state $OUT" ;; *) ok "M2 zfs destroy with a nullfs mount of the directory elsewhere fails and leaves the dataset mounted ($OUT)" ;; esac
	umount "$W/null"
	[ "$(there "$POOL/m2")" = no ] || zfs destroy "$POOL/m2"
}

# M3: zfs create that makes the dataset and cannot mount it.
m3_half_create() {
	: >"$W/m3"
	plain zfs create -o mountpoint="$W/m3" "$POOL/m3"
	made=$(there "$POOL/m3")
	measured "M3 zfs create with a file at the mount point: status $RC, dataset made $made, mounted $(zfs get -H -o value mounted "$POOL/m3" 2>/dev/null || echo -) $OUT"
	[ "$made" = no ] || zfs destroy "$POOL/m3"
	echo "not measured M10: a power cut after zfs create and zfs destroy needs a reset of the VM from outside"
}

# serve N: the daemon in the jail; ready within 60 s or not at all.
serve() {
	jexec "$JAIL" "$BIN" nfs-serve --config "$V/config.json" --disposable-validation >"$W/server$1.out" 2>"$W/server$1.err" &
	PID=$!
	i=0
	while [ "$i" -lt 600 ] && ! grep -q '^{"profile"' "$W/server$1.out" && kill -0 "$PID" 2>/dev/null; do
		sleep 0.1
		i=$((i + 1))
	done
	grep -q '^{"profile"' "$W/server$1.out"
}
unserve() {
	[ -z "$PID" ] || kill -TERM "$PID" 2>/dev/null || true
	[ -z "$PID" ] || wait "$PID" 2>/dev/null || true
	PID=''
}
# read_back: the client's RESULT line for the bytes that fill had acknowledged.
read_back() {
	python3 "$CLIENT_PY" check --server "$SERVER" --port "$PORT" --source "$CLIENT" --name fill --bytes "$BYTES" --sha256 "$SUM" || true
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

# way_out: the daemon did not live through the full quota (el5). With more
# room the volume must open and hold every acknowledged byte; else data is lost.
way_out() {
	zfs set quota="$RAISED" "$DS"
	serve 3 || stop "DATA NOT REACHED: with the quota raised to $RAISED the volume still does not open: $(tail -n 1 "$W/server3.err")"
	back=$(read_back)
	unserve
	case $back in
	*'sha256 same') ok "the way out: with the quota raised to $RAISED the volume opens after $((i / 10)) s and gives every acknowledged byte back: $back" ;;
	*) stop "DATA LOST OR CHANGED after the full quota, also with the quota raised: $back" ;;
	esac
	EL5=1
}

nfs_part() {
	nfs_setup
	serve 1 || stop "the daemon was not ready: $(tail -n 1 "$W/server1.err")"
	filled=$(python3 "$CLIENT_PY" fill --server "$SERVER" --port "$PORT" --source "$CLIENT" --name fill) || true
	echo "$filled" >"$W/fill.out"
	zfs get -Hp -o property,value used,available,quota "$DS" >"$W/space-full.txt"
	unserve
	BYTES=$(printf '%s\n' "$filled" | sed -n 's/.*bytes=\([0-9]*\).*/\1/p')
	SUM=$(printf '%s\n' "$filled" | sed -n 's/.*sha256=\([0-9a-f]*\).*/\1/p')
	[ -n "$BYTES" ] && [ -n "$SUM" ] || stop "the client wrote nothing that can be read back: $filled"
	bad=''
	case $filled in
	*'status=28 (NFS3ERR_NOSPC)'*) ok "a full quota gives ENOSPC to the client: $filled" ;;
	*) bad=1 && finding "el5: a full quota did not give ENOSPC to the client: $filled; the daemon said: $(tail -n 1 "$W/server1.err")" ;;
	esac
	if serve 2; then
		back=$(read_back)
		case $back in
		*'sha256 same') ok "the volume opens again on the full dataset and gives every acknowledged byte back: $back" ;;
		*) bad=1 && finding "el5: the volume opened on the full dataset, but: $back" ;;
		esac
	else
		bad=1 && finding "el5: the volume does not open again on the full dataset: $(tail -n 1 "$W/server2.err")"
	fi
	unserve
	[ -z "$bad" ] || way_out
	jail -r "$JAIL"
	ifconfig "$UP" destroy
	UP=''
	rm -rf -- "$MNT/vol"
	settle >/dev/null
	zfs set quota="$QUOTA" "$DS"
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
	rm -f "$W/pool.img" "$W/pool2.img"
	part="with the NFS part"
	[ -n "$BIN" ] || part="dataset part only: no --homelabfs, the NFS part did not run"
	if [ "$F" = 0 ]; then
		echo "RESULT PASS canary-dataset-vm, $N steps, 0 findings, $part; logs in $W"
		return 0
	fi
	echo "RESULT FINDINGS canary-dataset-vm, $N steps, $F findings (the FINDING lines)${EL5:+; the daemon has el5 and no data was lost}; the tool's own steps passed; $part; logs in $W"
	return 3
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
	m1_mounts
	m9_readonly
	local_fill
	m8_m4_texts
	m7_m6_m5_plain
	m2_busy
	m3_half_create
	[ -z "$BIN" ] || nfs_part
	finish
}

main "$@"
