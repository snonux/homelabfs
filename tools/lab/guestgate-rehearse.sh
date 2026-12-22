#!/usr/bin/env bash
# guestgate-rehearse.sh (task tb5): the off-lab rehearsal of the NFS guest gate
# (docs/lab/Guest-gate-run.md, "Rehearsal"; docs/Test-automation.md, n45 rule).
#
#   sudo tools/lab/guestgate-rehearse.sh             the rehearsal (root, Linux)
#   tools/lab/guestgate-rehearse.sh --dry-run        settings and steps only
#
# One attempt of each case, by guestgate.sh's own functions (attempt, wl,
# settle, the gN_CASE functions), the window's watchdog, the real workloads and
# the real evaluator. The remote layer, the network, the guard (nfs-guard.sh),
# the deadline and the cleanup are nfs7-rehearse.sh's, sourced unchanged: SOFT
# mounts only, a private mount namespace, a run directory under /var/tmp or
# /run, never a forced or lazy umount.
#
# What it cannot show, and says so:
# - G8 clean and killed: internal/nodemount mounts HARD, which is not allowed
#   here. SKIP. Its own test with a soft mount:
#   sudo HFS_NODEMOUNT_NFS=1 go test -run '^TestRealNFSMount$' -v ./internal/nodemount
# - G7: the two pods' script runs in two plain shells on the mount; no podman, no
#   SELinux label, no audit log.
# - Rocky's facts. The evaluator's findings about SELinux, kernel vendor,
#   modules and taint are printed as EXPECTED and do not count; every other
#   finding fails the step.
#
# Environment, output and exit status: as nfs7-rehearse.sh (HFS_NFS7R_*).
set -uo pipefail

# shellcheck source=guestgate.sh
. "$(dirname "${BASH_SOURCE[0]}")/guestgate.sh"
# shellcheck source=nfs7-rehearse.sh
. "$LAB/nfs7-rehearse.sh" # last: its local serve, client and pin_state replace the remote ones

GATE_RSH=$LAB/guestgate-rocky.sh
SMALL=$(sed -n 's/^JOURNAL_LOGICAL=\([0-9]*\)$/\1/p' "$LAB/guestgate-f3.sh")
# Findings that only Rocky can satisfy.
OFFLAB='SELinux is |not the planned 5.14.0-1.el9|the kernel is of |modules not from the kernel|kernel taint |the owner of kernel|selinux was not read'

r_usage() {
	sed -n '5,6p' "$0" >&2
	exit 2
}

# from_rocky NAME: one function of guestgate-rocky.sh, as it is.
from_rocky() { eval "$(sed -n "/^$1() {/,/^}/p" "$GATE_RSH")"; }
for f in facts superblock kernlog since_ok below need_apply; do from_rocky "$f"; done
# shellcheck disable=SC2034 # those functions read them
PROC=/proc EXTRA=() MNT=''
need_holder() { return 0; }
mounted() { r_mounted "$1"; }
refuse() { printf 'REFUSED %s\n' "$*" >&2; exit 2; }
fail() { printf 'FAIL %s\n' "$*" >&2; exit 1; }

# gate_rocky ACTION [--mnt a] [--apply] [-- ARGS]: in a subshell, as there.
# shellcheck disable=SC2034 # below and superblock read RUNDIR, MNT and EXTRA
gate_rocky() (
	action=$1
	shift
	RUNDIR=$RDIR
	while [ $# -gt 0 ] && [ "$1" != -- ]; do
		[ "$1" != --mnt ] || { MNT=$2; shift; }
		shift
	done
	[ $# = 0 ] || EXTRA=("${@:2}")
	case $action in
	facts | superblock | kernlog | below) "$action" ;;
	*) refuse "no local $action" ;;
	esac
)

# serve and client: nfs7-rehearse.sh's, plus what the gate adds.
eval "plain_$(declare -f serve)"
eval "plain_$(declare -f client)"
eval "$(declare -f s_wait_ready | sed 's/i < 150/i < 1000/')" # 100 s, as guestgate-f3.sh
serve() {
	local action=$1 name=$3
	shift
	case $action in
	init-small) local LOGICAL=${SMALL:?}; plain_serve volume-init "$@" ;;
	kill9) r_kill9 "$RDIR/vols/$name" && plain_serve start "$@" ;;
	restart9) plain_serve stop --pin held --restart "$@" ;;
	gstop) plain_serve stop --pin held --g8 "$@" ;;
	cleanup) [ "$(cat "$RDIR/vols/$name/verdict" 2>/dev/null)" = passed ] && rm -rf --one-file-system -- "$RDIR/vols/${name:?}" ;;
	pin) return 0 ;;
	*) plain_serve "$action" "$@" ;;
	esac
}

# r_kill9 VOL: guestgate-f3.sh's kill9 for a local lifetime.
r_kill9() {
	local VOL=$1 L pid i
	L=$(s_life)
	s_live && [ "$(s_mode "$L")" = run ] || { printf 'REFUSED no live nfs-serve of %s\n' "$VOL" >&2; return 2; }
	pid=$(cat "$L/server.pid")
	kill -KILL "$pid"
	s_gone "$L" 10 || return 1
	nfs_guard_server ""
	for ((i = 0; i < 50; i++)); do [ -s "$L/server.exit" ] && break; sleep 0.1; done
	find "$VOL/control" -maxdepth 1 -type s -name 'admin-*.sock' -delete
	printf 'KILLED pid=%s life=%s status=%s\n' "$pid" "$(s_current)" "$(cat "$L/server.exit" 2>/dev/null || echo unknown)"
}

client() {
	local action=$1 mnt='' out rc=0
	case $action in
	umount)
		out=$(plain_client "$@") || rc=$?
		case $out in unmounted*) printf 'PASS umount%s\n' "${out#unmounted}" ;; '') ;; *) printf 'FAIL umount %s\n' "$out" ;; esac
		return "$rc"
		;;
	workload)
		mnt=$3
		while [ "$1" != -- ]; do shift; done
		if grep -q "'$2': w_" "$LAB/guestgate-client.py"; then
			python3 -B "$LAB/guestgate-client.py" "$2" --dir "$RDIR/mnt-$mnt" "${@:3}"
			return
		fi
		[ "$2" != mmap ] || { plain_client workload --mnt a --other b "$@"; return; }
		plain_client workload --mnt "$mnt" "$@"
		;;
	*) plain_client "$@" ;;
	esac
}

admit() { [ "$(pin_state)" = clear ] || { say "a mount is left"; return 1; }; }

# The two pods' script in two plain shells: the exchange over NFS only.
g7_pods() {
	local sh p rc=0 pids=()
	sh=$(sed -n "/^POD_SH='/,/^echo \"POD.*'\$/p" "$GATE_RSH")
	eval "$sh"
	up && on a || return
	for p in 'a b' 'b a'; do
		# shellcheck disable=SC2086 # two words on purpose
		timeout 300 sh -c "${POD_SH//\/data/$RDIR/mnt-a}" sh $p 20 >>"$D/exchange.out" 2>&1 &
		pids+=("$!")
	done
	for p in "${pids[@]}"; do wait "$p" || rc=1; done
	off a && [ "$rc" = 0 ] && [ "$(grep -c '^POD [ab] DONE rounds=20 ' "$D/exchange.out")" = 2 ]
}

# verdict: the real evaluator's; what only Rocky can satisfy does not count.
verdict() {
	local out
	out=$(python3 -B "$EVAL" attempt "$E" "$G" "$CASE-$NN") || true
	R_VERDICT=$(python3 -c '
import json, re, sys
j = json.loads(sys.argv[1])
found = [("violation", f) for f in j["violations"]] + [("inconclusive", f) for f in j["gaps"]]
print("\n".join("EXPECTED " + f if re.search(sys.argv[2], f) else "FOUND %s: %s" % (k, f) for k, f in found))' "$out" "$OFFLAB") || R_VERDICT="FOUND no verdict: $out"
	[ -z "$R_VERDICT" ] || say "$R_VERDICT"
	if grep -q '^FOUND' <<<"$R_VERDICT"; then serve mark --name "$VOL" --failed; else drop_volume "$VOL"; fi
}

r_case() {
	G=$1
	attempt "$2" 01 || return
	if [ "$G" = G7 ]; then # no pods.out, avc.txt or workload: only the exchange counts
		[ "$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["rc"])' "$D/attempt.json")" = 0 ]
		return
	fi
	! grep -q '^FOUND' <<<"$R_VERDICT"
}

r_cases() { python3 -B "$EVAL" table | awk '{print $1, $2}'; }
r_step_names() { r_cases | awk '{s = ($1 == "G8" && $2 != "open") ? "(SKIP)" : ""; print $1 "-" $2 s}'; }

r_steps() {
	local g c
	python3 - "$E/plan.json" "$RUN" <<'PY' || r_die plan "plan.json not written"
import json, sys
v = {'R8_RUN': 'nfs7-20000101-r1', 'R8_W9': 'passed', 'KERNEL': '5.14.0-1.el9.x86_64', 'PROFILE': 'p2', 'HOMELABFS_SHA256': '0' * 64, 'MSYNC_LIMIT_MS': 60000, 'OP_SLOWEST_MS': 500, 'G7_IMAGE': '0' * 64}
json.dump({'run': sys.argv[2], 'placeholders': [{'name': k, 'value': x, 'from': 'rehearsal'} for k, x in v.items()]}, open(sys.argv[1], 'w'))
PY
	# attempt reads the clock through ROCKY; nothing else may use either host.
	# shellcheck disable=SC2034 # guestgate.sh's functions read them
	ROCKY=(bash -c) F3=(false)
	while read -r g c <&3; do
		case $g-$c in
		G8-clean | G8-killed) say "SKIP $g-$c: internal/nodemount mounts HARD; run TestRealNFSMount instead" ;;
		*) r_step "$g-$c" rehearsal r_case "$g" "$c" ;;
		esac
	done 3< <(r_cases)
}

if [ "${BASH_SOURCE[0]}" = "$0" ]; then r_main "$@"; fi
