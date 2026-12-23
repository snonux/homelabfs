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
#   workload-root -- VOLUME NAME ARGS    the same on nodemount's mount (root ns)
#   mount-context --mnt a           HARD, p2 and an SELinux context (G7)
#   pods --mnt a -- IMAGE           G7's two pods, in the namespace
#   pods-rm                         removes this run's pods, never a running one
#   nm -- VOLUME stage|umount ARGS  guestgate-mount in Rocky's root namespaces, at
#                                   the volume's own target nm/VOLUME/mnt
#   nm-record -- VOLUME STAGE       nodemount's durable record of that stage
#   superblock -- SECONDS           waits until the kernel dropped the export
#   below --mnt a -- before|after   the directory under the mount point
#   facts | kernlog -- EPOCH        read-only
#   image -- IMAGE                  read-only: G7's image as podman has it, one IMAGE line
#   left                            read-only: this gate's connection, nftables
#                                   table and holder, one "LEFT WHAT" line each
#   audit-mark -- TOKEN             one record of our own into the audit log, by
#                                   auditctl -m
#   avc -- EPOCH TOKEN              a second one, then SELinux denials since EPOCH
#
# A dry run unless --apply, as nfs7-client.sh. Never umount -f or -l, never a
# signal to a process of another run. Exit status as nfs7-client.sh.

GATE_PY=$BASE/unset
CONTEXT=system_u:object_r:container_file_t:s0

need_apply() {
	[ "$APPLY" = 1 ] && return 0
	say "+ $*"
	return 1
}

# pick_py NAME: nfs7-client.sh's PY is the script that has workload NAME.
pick_py() {
	case $1 in acks | acks-check | names | names-check | fill | fill-check | ids | root-id | sqlite-paced | sqlite-check) PY=$GATE_PY ;; esac
}

# nm_target: EXTRA's first word is one of G8's two volumes. Each has its own mount
# point: nodemount refuses a stage that is not newer than the last one there.
nm_target() {
	[[ ${EXTRA[0]-} =~ ^g8-(clean|killed)$ ]] || usage
	TARGET=$RUNDIR/nm/${EXTRA[0]}/mnt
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
	nm_target
	[ ${#EXTRA[@]} -ge 2 ] || usage
	need_apply "python3 $PY ${EXTRA[1]} --dir $TARGET ${EXTRA[*]:2}" || return 0
	journal "intent workload ${EXTRA[1]} ${EXTRA[0]}"
	python3 "$PY" "${EXTRA[1]}" --dir "$TARGET" "${EXTRA[@]:2}" 2>&1 | tee -a "$RUNDIR/client.log"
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
echo "POD $me START"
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
	need_apply "podman: pods hfs-gate-a and hfs-gate-b (no network, no pause image, nothing pulled), image $image, $dir as /data" || return 0
	mounted "$dir" || refuse "$dir is not mounted"
	in_ns podman image exists "$image" || refuse "image $image is not in Rocky's store; nothing is pulled"
	pods_rm
	for p in a b; do ! podman pod exists "hfs-gate-$p" || refuse "pod hfs-gate-$p is there and is not this run's"; done
	journal "intent pods"
	# Without the infra container podman needs no pause image; the network option
	# is then the container's.
	for p in a b; do in_ns podman pod create --name "hfs-gate-$p" --infra=false --label "hfs-gate=$RUN" >/dev/null || fail "pod create $p"; done
	in_ns podman run --rm --pull never --network none --pod hfs-gate-a -v "$dir:/data" "$image" sh -c "$POD_SH" sh a b 20 2>&1 &
	pids+=("$!")
	in_ns podman run --rm --pull never --network none --pod hfs-gate-b -v "$dir:/data" "$image" sh -c "$POD_SH" sh b a 20 2>&1 &
	pids+=("$!")
	for pid in "${pids[@]}"; do wait "$pid" || rc=1; done
	for p in a b; do in_ns podman pod rm "hfs-gate-$p" >/dev/null || rc=1; done
	journal "result pods rc=$rc"
	return "$rc"
}

# image: what decides how the pods' `sh -c` runs. Without a value podman leaves a field
# out or empty; both are null here.
image() {
	[[ ${EXTRA[0]-} =~ ^[0-9a-f]{64}$ ]] || usage
	local rc=0 out
	podman image exists "${EXTRA[0]}" || rc=$?
	[ "$rc" != 1 ] || { say "IMAGE absent"; return 0; }
	[ "$rc" = 0 ] && out=$(podman image inspect "${EXTRA[0]}") || fail "podman did not answer"
	python3 -c '
import json, sys
i, = json.loads(sys.argv[1])
c = i.get("Config") or {}
null = lambda v: json.dumps(v or None, separators=(",", ":"))
print("IMAGE user=[%s] entrypoint=%s cmd=%s arch=%s os=%s volumes=%s" % (c.get("User") or i.get("User") or "", null(c.get("Entrypoint")), null(c.get("Cmd")), i["Architecture"], i["Os"], null(c.get("Volumes"))))' "$out"
}

# pods_rm: hfs-gate-a and hfs-gate-b, if their label names this run. Never with
# force: podman refuses a pod with a container that runs. In Rocky's own
# namespaces, so it also works without the holder.
pods_rm() {
	local p run rc=0
	need_apply "podman pod rm hfs-gate-a and hfs-gate-b, if they are of $RUN" || return 0
	command -v podman >/dev/null || return 0
	for p in hfs-gate-a hfs-gate-b; do
		podman pod exists "$p" || { [ $? = 1 ] && continue; rc=1; continue; }
		run=$(podman pod inspect --format '{{index .Labels "hfs-gate"}}' "$p") || run=unread
		[ "$run" = "$RUN" ] || { say "pod $p is kept: it is not of this run ($run)"; continue; }
		journal "intent pod rm $p"
		podman pod rm "$p" >/dev/null || { say "pod $p could not be removed"; rc=1; }
	done
	return "$rc"
}

nm() {
	local rc=0
	nm_target
	need_apply "guestgate-mount ${EXTRA[*]:1} at $TARGET in Rocky's root mount namespace" || return 0
	(umask 077 && mkdir -p "$RUNDIR/nm/state" "$TARGET")
	journal "intent nm ${EXTRA[*]}"
	"$RUNDIR/bin/guestgate-mount" "${EXTRA[1]}" --state "$RUNDIR/nm/state" --target "$TARGET" --volume "${EXTRA[0]}" "${EXTRA[@]:2}" || rc=$?
	journal "result nm ${EXTRA[*]:0:2} rc=$rc"
	return "$rc"
}

# nm_record: internal/nodemount names a record by its target and its stage.
nm_record() {
	local key
	nm_target
	[[ ${EXTRA[1]-} =~ ^[0-9]{1,3}$ ]] || usage
	key=$(printf '%s' "$TARGET" | sha256sum | cut -c1-32)
	cat "$RUNDIR/nm/state/$key-s${EXTRA[1]}-g0.json" || fail "no record of ${EXTRA[0]}, stage ${EXTRA[1]}"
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

# left: a read that fails is a failure, never "nothing is left".
left() {
	local c t
	c=$(nmcli -t -f NAME connection show) && [ -n "$c" ] || fail "the connections were not read"
	t=$(nft list tables) || fail "the nftables tables were not read"
	! grep -qx hfsnfs <<<"$c" || say "LEFT connection hfsnfs"
	! grep -qx 'table inet hfsnfs7' <<<"$t" || say "LEFT table inet hfsnfs7"
	! holder_ok || say "LEFT holder $(holder_pid)"
	say "LEFT END"
}

since_ok() { [[ ${EXTRA[0]-} =~ ^[0-9]{9,11}$ ]] || usage; }

kernlog() {
	local rc=0
	since_ok
	echo 'KERNLOG BEGIN'
	journalctl -k -q --no-pager -o short-iso --since "@${EXTRA[0]}" || rc=$?
	echo "KERNLOG END rc=$rc"
}

token_ok() { [[ ${1-} =~ ^[A-Za-z0-9-]{8,80}$ ]] || usage; }

audit_mark() {
	token_ok "${EXTRA[0]-}"
	need_apply "auditctl -m ${EXTRA[0]}-begin (one user record in the audit log)" || return 0
	auditctl -m "${EXTRA[0]}-begin"
}

# audit_find TYPE: records of TYPE since EPOCH. This shell's stdin is no terminal,
# and ausearch then reads events from stdin and not the log, finds nothing and
# says so: hence --input-logs, and nothing on stdin.
audit_find() {
	LC_ALL=C ausearch --input-logs -m "$1" -ts "$(LC_ALL=C date -d "@${EXTRA[0]}" +%x)" "$(LC_ALL=C date -d "@${EXTRA[0]}" +%X)" </dev/null 2>&1
}

# avc: SELinux denials of containers since EPOCH, and the positive control: how
# many of our own two records (audit-mark's and one of now) the same search
# finds. ausearch exits 1 without a match.
avc() {
	local out rc=0 n i m control=0
	since_ok
	token_ok "${EXTRA[1]-}"
	need_apply "auditctl -m ${EXTRA[1]}-end; ausearch for it and for AVC since ${EXTRA[0]}" || return 0
	auditctl -m "${EXTRA[1]}-end" || true
	for i in 1 2 3 4 5; do # auditd writes a moment later
		control=0
		out=$(audit_find USER) || true
		for m in begin end; do ! grep -qF -- "${EXTRA[1]}-$m " <<<"$out" || control=$((control + 1)); done
		[ "$control" != 2 ] && [ "$i" != 5 ] || break
		sleep 1
	done
	out=$(audit_find AVC) || rc=$?
	if [ "$rc" = 1 ] && grep -q '<no matches>' <<<"$out"; then rc=0; fi
	n=$(grep -c 'denied.*scontext=[^ ]*:container_t:' <<<"$out") || true
	[ "$n" = 0 ] || grep 'denied.*:container_t:' <<<"$out"
	say "AVC count=$n rc=$rc control=$control"
}

gate_main() {
	parse "$@"
	GATE_PY=$RUNDIR/bin/guestgate-client.py
	if [ "$ACTION" = workload-root ]; then pick_py "${EXTRA[1]-}"; else pick_py "${EXTRA[0]-}"; fi
	case $ACTION in
	staged | nm | superblock | below | facts | image | left | kernlog | avc | pods | workload) "$ACTION" ;;
	workload-root) workload_root ;;
	nm-record) nm_record ;;
	pods-rm) pods_rm ;;
	audit-mark) audit_mark ;;
	mount-context) mount_context ;;
	*) usage ;;
	esac
}

gate_main "$@"
