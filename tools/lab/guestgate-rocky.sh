# shellcheck shell=bash disable=SC2154
# guestgate-rocky.sh (task tb5): what the guest gate needs on Rocky beyond
# nfs7-client.sh (docs/lab/Guest-gate.md, docs/lab/Guest-gate-run.md).
#
# Not a script of its own: guestgate.sh sends the unchanged nfs7-client.sh
# without its last line (main "$@"), then this file, to `bash -s` on Rocky. So
# the private namespace, its holder, the mount options, the argument check, the
# journal and `workload` are nfs7-client.sh's own. This file's own arguments
# come after `--`.
#
#   staged -- GATE_SHA MOUNT_SHA    the staged gate client and mount tool match
#   workload --mnt a [--other b] -- NAME ARGS    in the namespace; the script
#                                   that has the workload NAME
#   workload-root -- NAME ARGS      the same on nodemount's mount (root ns)
#   mount-context --mnt a           HARD, p2 and an SELinux context (G7)
#   pods --mnt a -- IMAGE           G7's two pods, in the namespace
#   nm -- ARGS                      guestgate-mount in Rocky's root namespaces
#   nm-record -- STAGE              nodemount's durable record of that stage
#   superblock -- SECONDS           waits until the kernel dropped the export
#   below --mnt a -- before|after   the directory under the mount point
#   facts | kernlog -- EPOCH | avc -- EPOCH      read-only
#
# A dry run unless --apply, as nfs7-client.sh. Never umount -f or -l, never a
# signal to a process of another run. Exit status as nfs7-client.sh.

GATE_PY=$BASE/unset
CONTEXT=system_u:object_r:container_file_t:s0
NM=nm/mnt

need_apply() {
	[ "$APPLY" = 1 ] && return 0
	say "+ $*"
	return 1
}

# pick_py NAME: nfs7-client.sh's PY is the script that has workload NAME.
pick_py() {
	case $1 in acks | acks-check | names | names-check | fill | fill-check | ids | root-id | sqlite-paced | sqlite-check) PY=$GATE_PY ;; esac
}

staged() {
	local f=$RUNDIR/bin
	[ ${#EXTRA[@]} = 2 ] || usage
	need_apply "check: $f/guestgate-client.py and guestgate-mount have SHA-256 ${EXTRA[*]}" || return 0
	[ "$(sha256sum "$f/guestgate-client.py" | cut -d' ' -f1)" = "${EXTRA[0]}" ] || fail "guestgate-client.py does not match the plan"
	[ "$(sha256sum "$f/guestgate-mount" | cut -d' ' -f1)" = "${EXTRA[1]}" ] || fail "guestgate-mount does not match the plan"
	say "PASS staged"
}

workload_root() {
	[ ${#EXTRA[@]} -ge 1 ] || usage
	need_apply "python3 $PY ${EXTRA[0]} --dir $RUNDIR/$NM ${EXTRA[*]:1}" || return 0
	journal "intent workload ${EXTRA[0]} $NM"
	python3 "$PY" "${EXTRA[0]}" --dir "$RUNDIR/$NM" "${EXTRA[@]:1}" 2>&1 | tee -a "$RUNDIR/client.log"
}

# mount_context: do_mount with one option more. mount_opts is replaced, so the
# rest (refusals, bound, journal, the check in mountinfo) stays do_mount's.
mount_context() {
	# shellcheck disable=SC2034 # nfs7-client.sh reads it
	PROFILE=p2
	eval "plain_$(declare -f mount_opts)"
	mount_opts() { printf '%s,context=%s\n' "$(plain_mount_opts)" "$CONTEXT"; }
	do_mount
}

# POD_SH ME PEER ROUNDS runs in the container: write my file of the round
# durably, then wait for the peer's and compare it.
# shellcheck disable=SC2016 # the container's shell expands it
POD_SH='me=$1 peer=$2 n=$3 i=1
bad() { echo "POD $me FAIL round $i: $*"; exit 1; }
cd /data || bad "no /data"
while [ "$i" -le "$n" ]; do
	t=$(date +%s)
	e=$(echo "$me round $i" | dd of="$me.$i.tmp" conv=fsync 2>&1) || bad "write: $e"
	e=$(mv "$me.$i.tmp" "$me.$i" 2>&1) || bad "rename: $e"
	w=0
	until [ -e "$peer.$i" ]; do
		[ "$w" -lt 60 ] || bad "nothing from $peer after 60 s"
		sleep 1
		w=$((w + 1))
	done
	got=$(cat "$peer.$i" 2>&1)
	[ "$got" = "$peer round $i" ] || bad "read: $got"
	echo "PROGRESS pods-$me $i round ok $((($(date +%s) - t) * 1000))"
	i=$((i + 1))
done
echo "POD $me DONE rounds=$n label=$(tr -d "\000" </proc/self/attr/current)"'

pods() {
	local image=${EXTRA[0]-} dir=$RUNDIR/mnt-$MNT p rc=0 pids=() pid
	[[ $image =~ ^[0-9a-f]{64}$ && -n $MNT ]] || usage
	need_apply "podman: pods hfs-gate-a and hfs-gate-b (no network, nothing pulled), image $image, $dir as /data" || return 0
	mounted "$dir" || refuse "$dir is not mounted"
	in_ns podman image exists "$image" || refuse "image $image is not in Rocky's store; nothing is pulled"
	for p in a b; do ! in_ns podman pod exists "hfs-gate-$p" || refuse "pod hfs-gate-$p is left from an earlier attempt; inspect it"; done
	journal "intent pods"
	for p in a b; do in_ns podman pod create --name "hfs-gate-$p" --network none >/dev/null || fail "pod create $p"; done
	in_ns podman run --rm --pull never --pod hfs-gate-a -v "$dir:/data" "$image" sh -c "$POD_SH" sh a b 20 2>&1 &
	pids+=("$!")
	in_ns podman run --rm --pull never --pod hfs-gate-b -v "$dir:/data" "$image" sh -c "$POD_SH" sh b a 20 2>&1 &
	pids+=("$!")
	for pid in "${pids[@]}"; do wait "$pid" || rc=1; done
	for p in a b; do in_ns podman pod rm "hfs-gate-$p" >/dev/null || rc=1; done
	journal "result pods rc=$rc"
	return "$rc"
}

nm() {
	need_apply "guestgate-mount ${EXTRA[*]} in Rocky's root mount namespace" || return 0
	(umask 077 && mkdir -p "$RUNDIR/nm/state" "$RUNDIR/$NM")
	journal "intent nm ${EXTRA[*]}"
	local rc=0
	"$RUNDIR/bin/guestgate-mount" "${EXTRA[0]}" --state "$RUNDIR/nm/state" --target "$RUNDIR/$NM" "${EXTRA[@]:1}" || rc=$?
	journal "result nm ${EXTRA[0]} rc=$rc"
	return "$rc"
}

nm_record() {
	local f
	[[ ${EXTRA[0]-} =~ ^[0-9]{1,3}$ ]] || usage
	f=$(compgen -G "$RUNDIR/nm/state/*-s${EXTRA[0]}-g0.json") || fail "no record of stage ${EXTRA[0]}"
	[ "$(wc -l <<<"$f")" = 1 ] || fail "more than one record of stage ${EXTRA[0]}"
	cat "$f"
}

# superblock SECONDS: the row of 172.31.254.1 (hex ac1ffe01) is gone from
# /proc/fs/nfsfs/volumes. Read-only; only then may the server stop.
superblock() {
	local limit=${EXTRA[0]-} t=0 v=$PROC/fs/nfsfs/volumes table
	[[ $limit =~ ^[0-9]{1,3}$ ]] || usage
	while :; do
		if [ ! -e "$v" ]; then
			! grep -q '^nfs ' "$PROC/modules" || fail "$v is absent although the nfs module is loaded"
			say "NFSFS ABSENT after $t s"
			return 0
		fi
		table=$(cat "$v") || fail "$v cannot be read"
		grep -q '^NV SERVER  *PORT' <<<"$table" || fail "$v has an unknown header"
		if ! awk '$2 == "ac1ffe01" {f = 1} END {exit !f}' <<<"$table"; then
			say "NFSFS GONE after $t s"
			return 0
		fi
		[ "$t" -lt "$limit" ] || break
		sleep 1
		t=$((t + 1))
	done
	printf '%s\nNFSFS ALIVE after %s s\n' "$table" "$t"
	return 3
}

below() {
	local dir=$RUNDIR/mnt-$MNT f
	[ -n "$MNT" ] || usage
	need_apply "the directory below $dir: ${EXTRA[0]-}" || return 0
	need_holder && { ! mounted "$dir" || refuse "$dir is mounted: its directory cannot be read"; }
	f=$dir/BELOW-MARKER
	case ${EXTRA[0]-} in
	before)
		in_ns mkdir -p -m 0700 "$dir"
		# An earlier attempt leaves its marker; anything else is not ours.
		case $(in_ns ls -A "$dir") in '' | BELOW-MARKER) ;; *) fail "$dir holds other files before the attempt" ;; esac
		in_ns sh -c 'echo "below the mount point" >"$1"' sh "$f"
		;;
	after) ;;
	*) usage ;;
	esac
	say "BELOW ${EXTRA[0]} names=$(in_ns ls -A "$dir" | paste -sd, -) sha=$(in_ns sha256sum "$f" | cut -d' ' -f1)"
}

facts() {
	python3 - "$PROC" <<'PY'
import json, os, subprocess, sys
def run(*a):
    try:
        p = subprocess.run(a, capture_output=True, text=True, timeout=30)
    except OSError:
        return None
    return p.stdout.strip() if p.returncode == 0 else None
def read(p):
    with open(p) as f:
        return f.read().strip()
k = os.uname().release
own = '/lib/modules/%s/kernel/' % k
names = [l.split()[0] for l in read(sys.argv[1] + '/modules').splitlines()]
path = {n: run('modinfo', '-F', 'filename', n) for n in names}
known = None not in path.values()
print(json.dumps({'kernel': k, 'boot_id': read(sys.argv[1] + '/sys/kernel/random/boot_id'), 'selinux': run('getenforce'),
                  'tainted': int(read(sys.argv[1] + '/sys/kernel/tainted')), 'modules_loaded': len(names),
                  'foreign_modules': sorted(n for n, p in path.items() if not p.startswith((own, '/usr' + own))) if known else None,
                  'kernel_vendor': run('rpm', '-qf', '--qf', '%{VENDOR}\n', '/lib/modules/%s/vmlinuz' % k)}, sort_keys=True))
PY
}

since_ok() { [[ ${EXTRA[0]-} =~ ^[0-9]{9,11}$ ]] || usage; }

kernlog() {
	local rc=0
	since_ok
	echo 'KERNLOG BEGIN'
	journalctl -k -q --no-pager -o short-iso --since "@${EXTRA[0]}" || rc=$?
	echo "KERNLOG END rc=$rc"
}

# avc: SELinux denials of containers since EPOCH. ausearch exits 1 without a match.
avc() {
	local out rc=0 n
	since_ok
	out=$(LC_ALL=C ausearch -m AVC -ts "$(LC_ALL=C date -d "@${EXTRA[0]}" +%x)" "$(LC_ALL=C date -d "@${EXTRA[0]}" +%X)" 2>&1) || rc=$?
	if [ "$rc" = 1 ] && grep -q '<no matches>' <<<"$out"; then rc=0; fi
	n=$(grep -c 'denied.*scontext=[^ ]*:container_t:' <<<"$out") || true
	[ "$n" = 0 ] || grep 'denied.*:container_t:' <<<"$out"
	say "AVC count=$n rc=$rc"
}

gate_main() {
	parse "$@"
	GATE_PY=$RUNDIR/bin/guestgate-client.py
	pick_py "${EXTRA[0]-}"
	case $ACTION in
	staged | nm | superblock | below | facts | kernlog | avc | pods | workload) "$ACTION" ;;
	workload-root) workload_root ;;
	nm-record) nm_record ;;
	mount-context) mount_context ;;
	*) usage ;;
	esac
}

gate_main "$@"
