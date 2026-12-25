# shellcheck shell=bash
# canary-hand.sh (task yk5, CN10): the middle of the canary, by hand. The driver
# canary-window.sh has no action for the mount, the smoke, the first start of the
# workload, its end and the last check (docs/design/Canary-plan/04-driver.md,
# "Left open"). docs/lab/Canary-run.md says when each function is typed.
#
#     RUN=canary-YYYYMMDD-rN; . tools/lab/canary-hand.sh
#
# Sourced, in bash, at the root of the checkout. It makes no call when it is
# sourced. Its functions send the reviewed copies that `plan` made, as the
# driver does, and write nothing into the run's journal: cleanup stops at a
# step that it does not know.
#
#   client ACTION ... , load ACTION ...   nfs7-client.sh, canary-load.sh on Rocky
#   mount_a [--apply]    the namespace and the canary's mount
#   umount_a             the unmount and the namespace's end
#   smoke_stage, smoke_run before|after, smoke_remount, smoke_verdict, smoke_clear
#   load_first [--apply] the workload's first start, until an hour before the watcher's end
#   check_final          the last check, on a fresh mount
#   kernel_log, client_clear, left_f3, left_rocky, readonly_on
#
# Not in plan.json, so not compared by the driver: this file, canary_smoke.py
# and guestgate-client.py. hand_same keeps their SHA-256 in the evidence at the
# first call, and refuses every later one with another file.

[[ ${RUN-} =~ ^canary-([0-9]{8})-(r[0-9]{1,3})$ ]] || { echo "REFUSED RUN is '${RUN-}', not canary-YYYYMMDD-rN" >&2; return 2; }
E=$PWD/docs/lab/results/${BASH_REMATCH[1]}-canary-${BASH_REMATCH[2]}
COPIES=$E/reviewed/tools/lab    # the reviewed copies
R=/var/tmp/hfs-nfs7-$RUN   # the run's directory, on f3 and on Rocky
SMOKE=/run/hfs-smoke       # on Rocky, only for the smoke
HAND_FILES=(canary-hand.sh canary_smoke.py guestgate-client.py)

sha() { sha256sum "$1" | cut -d' ' -f1; }
f3() { timeout -k 5 100 ssh -o BatchMode=yes -o ConnectTimeout=10 f3 "$@"; }
rocky() {
	timeout -k 5 200 ssh -o BatchMode=yes -o StrictHostKeyChecking=yes -o "UserKnownHostsFile=$PWD/docs/lab/rocky-known_hosts" \
		-o HostKeyAlias=rocky -o ConnectTimeout=10 root@rocky.lan "$@"
}

# hand_same: the files of HAND_FILES are those of the run's first call.
hand_same() {
	local now
	[ -f "$E/plan.json" ] || { echo "REFUSED no $E/plan.json: plan --apply first, at the root of the checkout" >&2; return 2; }
	now=$(cd tools/lab && sha256sum "${HAND_FILES[@]}") || return 2
	[ -e "$E/hand.sha256" ] || printf '%s\n' "$now" >"$E/hand.sha256"
	[ "$(cat "$E/hand.sha256")" = "$now" ] || { echo "REFUSED a file of $E/hand.sha256 was changed since the first call" >&2; return 2; }
}

# reviewed_copy NAME: that copy's path, if it is still the plan's.
reviewed_copy() {
	hand_same || return
	python3 -c 'import hashlib, json, sys
e, name = sys.argv[1:]
plan = open(e + "/plan.json", "rb").read()
copy = open("%s/reviewed/tools/lab/%s" % (e, name), "rb").read()
same = hashlib.sha256(plan).hexdigest() == open(e + "/plan.sha256").read().strip()
sys.exit(not same or hashlib.sha256(copy).hexdigest() != json.loads(plan)["artifacts"][name])' "$E" "$1" 2>/dev/null ||
		{ echo "REFUSED $COPIES/$1 is missing or not as planned" >&2; return 2; }
	echo "$COPIES/$1"
}

# on_rocky NAME ACTION ARGS...: the reviewed tool, on stdin.
on_rocky() {
	local copy
	copy=$(reviewed_copy "$1") || return
	rocky "bash -s -- $2 --run $RUN ${*:3}" <"$copy"
}
client() { on_rocky nfs7-client.sh "$@"; }
load() { on_rocky canary-load.sh "$@"; }
in_ns() { rocky "nsenter --target \$(cat $R/holder.pid) --mount -- $*" </dev/null; }

mount_a() {
	client ns-up --py-sha "$(sha "$COPIES/nfs7-client.py")" "$@" && client mount --mnt a --profile p2 "$@"
}
umount_a() { client umount --mnt a --apply && client ns-down --apply; }

# --- the smoke -----------------------------------------------------------------------------

# use: the history's operations, from the file that the watcher writes every
# 10 s. It removes the old one first, so one read can find none.
use() {
	local i n
	for i in 1 2 3 4 5 6; do
		n=$(f3 "doas -n /bin/sh -c 'cat $R/watcher/metrics/*.prom'" </dev/null 2>/dev/null |
			sed -n 's/^homelabfs_history_use{[^}]*limit="operations"[^}]*} \([0-9]*\)$/\1/p')
		[[ ! $n =~ ^[0-9]+$ ]] || { echo "$n"; return 0; }
		[ "$i" = 6 ] || sleep 3
	done
	echo "the watcher's metrics were not read" >&2
	return 1
}

smoke_stage() {
	local copy
	copy=$(reviewed_copy nfs7-client.py) && mkdir -p "$E/smoke" || return
	rocky "umask 077; mkdir -p $SMOKE && cat >$SMOKE/nfs7-client.py" <"$copy" &&
		rocky "cat >$SMOKE/guestgate-client.py" <tools/lab/guestgate-client.py &&
		client mount --mnt b --profile p2 --apply
}

# smoke_run PHASE: before or after of canary_smoke.py's list; each output in $E/smoke/NAME.out.
smoke_run() {
	local name secs line
	hand_same || return
	if [ "$1" = before ]; then use >"$E/smoke/use-before" || return; fi
	while read -r name secs line; do
		in_ns "timeout $secs env PYTHONDONTWRITEBYTECODE=1 python3 $SMOKE/$line" >"$E/smoke/$name.out" 2>"$E/smoke/$name.err"
		echo "$name: $(tail -n 1 "$E/smoke/$name.out" | cut -c1-100)"
	done < <(python3 tools/lab/canary_smoke.py commands --dir "$R/mnt-a" --other "$R/mnt-b" --outputs "$E/smoke" | python3 -c '
import json, shlex, sys
for c in map(json.loads, sys.stdin):
    if c["phase"] == sys.argv[1]:
        print(c["name"], c["seconds"], shlex.join(c["argv"] or ["NOT-READY"]))' "$1")
}

# smoke_remount: in the place of the daemon's restart, which nothing can do here.
smoke_remount() { client umount --mnt b --apply && client umount --mnt a --apply && client mount --mnt a --profile p2 --apply; }

smoke_verdict() {
	local before after
	sleep "${HAND_METRICS_S:-15}" # the watcher reads the history every 10 s
	before=$(cat "$E/smoke/use-before") && after=$(use) || return 3
	printf '{"run": "%s", "before": %s, "after": %s}\n' "$RUN" "$before" "$after" >"$E/smoke/use.json"
	python3 tools/lab/canary_smoke.py evaluate "$E/smoke" --use-before "$before" --use-after "$after"
}

# smoke_clear: what the smoke left on Rocky, by name. cleanup stops at a directory mnt-b.
smoke_clear() {
	rocky "rmdir $R/mnt-b; unlink $SMOKE/nfs7-client.py; unlink $SMOKE/guestgate-client.py; rmdir $SMOKE; [ ! -e $R/mnt-b ] && [ ! -e $SMOKE ] && echo 'SMOKE cleared'" </dev/null
}

# --- the workload -----------------------------------------------------------------------------

# seconds_left: until an hour before the watcher's end, as F3 counts it.
seconds_left() {
	local end
	end=$(sed -n 's/^[^ ]* watching end=\([0-9][0-9]*\)$/\1/p' "$E/journal" | tail -n 1)
	[ -n "$end" ] || { echo "the journal has no line 'watching': no watch passed" >&2; return 1; }
	echo $((end - 3600 - $(date +%s)))
}
load_first() {
	local pace left
	pace=$(python3 -c 'import json, sys; print(json.load(open(sys.argv[1]))["pace_seconds"])' "$E/plan.json") && left=$(seconds_left) || return
	load start --first --pace "$pace" --max-seconds "$left" --py-sha "$(sha "$COPIES/canary-client.py")" "$@"
}
readonly_on() { rocky "touch $R/workload/read-only && echo 'READ ONLY from now on'" </dev/null; }

# check_final: the first answer stays; a later one gets another name.
check_final() {
	local out=$E/workload/check-final.out n=2 rc
	mkdir -p "$E/workload" || return
	while [ -e "$out" ]; do out=$E/workload/check-final-$n.out n=$((n + 1)); done
	load check >"$out"
	rc=$?
	cat "$out"
	return "$rc"
}

kernel_log() {
	rocky 'journalctl _TRANSPORT=kernel -o short-iso --no-pager --since -26h' </dev/null >"$E/rocky-kernel.txt" || return
	grep 'not responding' "$E/rocky-kernel.txt"
	echo 'KERNEL LOG kept'
}

# client_clear: only for a canary with a mount and without F1 to F3, whose files
# cleanup does not know. They come home, are compared, and go by their names.
client_clear() {
	local tar=$E/rocky-client.tar there names what='workload client.journal client.log holder.log'
	! grep -q '^[^ ]* intent F[123]$' "$E/journal" || { echo "REFUSED a planned failure was begun: cleanup takes these files itself" >&2; return 2; }
	there=$(rocky "cd $R && [ ! -e holder.pid ] && for f in $what; do [ ! -e \$f ] || echo \$f; done; echo THERE" </dev/null | tr '\n' ' ')
	[[ $there =~ ^[a-z.\ ]*THERE\ $ && $there != 'THERE ' ]] || { echo "REFUSED nothing of the client was found, or its holder still lives (umount first)" >&2; return 2; }
	there=${there%THERE }
	mkdir -p "$E/rocky-client" && rocky "cd $R && tar cf - $there" </dev/null >"$tar" && tar xf "$tar" -C "$E/rocky-client" || return
	names=$(cd "$E/rocky-client" && find . -type f | sed 's|^\./||' | LC_ALL=C sort | tr '\n' ' ')
	[[ $names =~ ^[A-Za-z0-9._/\ -]+$ ]] || { echo "REFUSED a name with other characters: $names" >&2; return 2; }
	# shellcheck disable=SC2086 # names without blanks, one word each
	[ "$(cd "$E/rocky-client" && sha256sum $names)" = "$(rocky "cd $R && sha256sum $names" </dev/null)" ] || { echo "FAIL a file did not come home whole; nothing was removed" >&2; return 1; }
	client_home
	rocky "cd $R && for f in $names; do unlink \$f || exit; done; for d in workload mnt-a; do [ ! -e \$d ] || rmdir \$d || exit; done; echo 'CLIENT cleared'" </dev/null
}
# client_home: the workload's files where the evaluator wants them; none is overwritten.
client_home() {
	local f
	mkdir -p "$E/workload"
	for f in "$E/rocky-client/workload"/*; do
		[ ! -s "$f" ] || [ -e "$E/workload/${f##*/}" ] || cp "$f" "$E/workload/"
	done
}

# --- nothing is left ----------------------------------------------------------------------------

left_f3() {
	f3 "doas -n /bin/sh -c 'jls name; ifconfig -l; zfs list -H -o name -r zroot/hfs-canary; ls -A /var/tmp; sockstat -4l -p 32049; echo LEFT f3 end'" </dev/null
}
left_rocky() {
	local copy
	rocky 'ls -A /var/tmp /run | grep hfs; nmcli -t -f NAME connection show; nft list tables; systemctl list-units --all --no-legend "hfs-canary-*"' </dev/null
	copy=$(reviewed_copy nfs7-rocky.sh) && rocky "bash -s -- pin-check --run $RUN" <"$copy"
}
