#!/usr/bin/env bash
# guestgate-rehearse.sh (task tb5): the off-lab rehearsal of the NFS guest gate
# (docs/lab/Guest-gate-run.md, "Rehearsal"; docs/Test-automation.md, n45 rule).
#
#   sudo tools/lab/guestgate-rehearse.sh             the rehearsal (root, Linux)
#   tools/lab/guestgate-rehearse.sh --dry-run        settings and steps only
#
# One attempt of each case and two steps more: cleanup from a pinned state, and
# the audit log's positive control (SKIP without ausearch, auditctl or a running
# auditd). Every SKIP is a step of steps.tsv and summary.json.
# The attempts are made by guestgate.sh's own functions (attempt, wl,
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
#   SELinux label, no audit log. So G7-podman-selinux is always a SKIP.
# - Rocky's facts. The evaluator's findings about SELinux, kernel vendor,
#   modules and taint are printed as EXPECTED and do not count; every other
#   finding fails the step.
#
# Environment, output and exit status: as nfs7-rehearse.sh (HFS_NFS7R_*), but
# "RESULT ALL STEPS PASS" and 0 only if nothing was skipped. With skips and no
# failure the last line is "RESULT PASS WITH SKIPS: NAMES", the exit status 4.
# --dry-run ends with "RESULT DRY-RUN (...)" and 3, as guestgate.sh's dry runs.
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
for f in facts superblock kernlog since_ok below need_apply token_ok audit_mark audit_find avc; do from_rocky "$f"; done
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
	facts | superblock | kernlog | below | avc) "$action" ;;
	audit-mark) audit_mark ;;
	*) refuse "no local $action" ;;
	esac
)

# serve and client: nfs7-rehearse.sh's, plus what the gate adds.
eval "plain_$(declare -f serve)"
eval "plain_$(declare -f client)"
eval "$(declare -f s_wait_ready | sed 's/i < 150/i < 1000/')" # 100 s, as guestgate-f3.sh
serve() {
	local action=$1 name=$3
	if [ "$action" = "$DRILL" ] && [ "$PLANNED_AT" != 0 ]; then drill "$@"; return; fi # as in guestgate.sh
	shift
	case $action in
	init-small) local LOGICAL=${SMALL:?}; plain_serve volume-init "$@" ;;
	kill9) r_kill9 "$RDIR/vols/$name" && plain_serve start "$@" ;;
	restart9) plain_serve stop --pin held --restart "$@" ;;
	gstop) plain_serve stop --pin held --g8 "$@" ;;
	stop) # guestgate-f3.sh: a volume that is gone has nothing to stop
		case " $* " in *' --restart '* | *' --g8 '*) ;; *) [ -e "$RDIR/vols/$name" ] || return 0 ;; esac
		plain_serve stop "$@"
		;;
	logs) # as guestgate-f3.sh: a volume goes only after its daemon's logs were kept
		tail -n +1 -- "$RDIR/vols/$name"/life-*/server.* /dev/null
		echo 'LOGS END'
		;;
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
	mount) # the lines of nfs7-client.sh, which the evaluator reads
		out=$(plain_client "$@") || rc=$?
		case $out in mounted*) printf 'PASS mount%s\n' "${out#mounted}" ;; *) printf 'FAIL mount %s\n' "$out" ;; esac
		return "$rc"
		;;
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

# The pin. Mounts: this namespace's, as nfs7-rehearse.sh reads them. The marker:
# f3's, written, read and removed by the real nfs7-serve.sh below $RDIR/f3.
eval "mounts_$(declare -f pin_state)"
nothing_mounted() { [ "$(mounts_pin_state)" = clear ]; }
pin_state() { if [ ! -e "$RDIR/f3/var/tmp/hfs-nfs7-PINNED" ] && nothing_mounted; then echo clear; else echo held; fi; }
f3_tool() {
	[ "$1-$2" = nfs7-serve.sh-pin ] || { say "no local $1 $2"; return 1; }
	mkdir -p "$RDIR/f3/var/tmp"
	sed "s|^ROOT=\$|ROOT=$RDIR/f3|" "$LAB/nfs7-serve.sh" | sh -s -- "${@:2}"
}
# r_pin_check: the real pin-check, as `pins` sends it, read-only: 0 no mount, 3 pinned.
R_PROC=/proc
r_pin_check() { sed "s|^PROC=.*|PROC=$R_PROC|" "$LAB/nfs7-rocky.sh" | bash -s -- pin-check --run "$RUN"; }

# The tools and the evaluator are this checkout's: only plan makes a copy.
evaluator() { python3 -B "$EVAL" "$@"; }

# No jail, connection, table or holder is ever made here.
left_over() { :; }

# r_skip NAME WHY: a step that this host cannot do; it stays visible.
SKIPPED=()
r_skip() {
	say "SKIP $1: $2"
	r_record "$1" SKIP 0
	SKIPPED+=("$1")
}
# r_cleanup is nfs7-rehearse.sh's: volumes and logs are kept or removed as after a
# pass, only its line, the summary's result and the exit status differ.
# shellcheck disable=SC2034 # result is r_cleanup's
r_passed() { if [ ${#SKIPPED[@]} = 0 ]; then say "RESULT ALL STEPS PASS"; else result='PASS WITH SKIPS'; fi; }
r_exit() {
	[ "$1" = 0 ] && [ ${#SKIPPED[@]} != 0 ] || exit "$1"
	say "RESULT PASS WITH SKIPS: ${SKIPPED[*]}"
	exit 4
}
# shellcheck disable=SC2016 # text of that function
eval "$(declare -f r_cleanup | sed 's/say "RESULT ALL STEPS PASS"/r_passed/; s/exit "$code"/r_exit "$code"/')"
# shellcheck disable=SC2016
case $(declare -f r_cleanup) in *r_passed*'r_exit "$code"'*) ;; *) echo "FAIL nfs7-rehearse.sh's r_cleanup is not as expected" >&2; exit 1 ;; esac

eval "plain_$(declare -f r_dry_run)"
r_dry_run() { plain_r_dry_run && return 3; }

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
	out=$(evaluator attempt "$E" "$G" "$CASE-$NN") || true
	R_VERDICT=$(python3 -c '
import json, re, sys
j = json.loads(sys.argv[1])
found = [("violation", f) for f in j["violations"]] + [("inconclusive", f) for f in j["gaps"]]
print("\n".join("EXPECTED " + f if re.search(sys.argv[2], f) else "FOUND %s: %s" % (k, f) for k, f in found))' "$out" "$OFFLAB") || R_VERDICT="FOUND no verdict: $out"
	[ -z "$R_VERDICT" ] || say "$R_VERDICT"
	if grep -q '^FOUND' <<<"$R_VERDICT"; then serve mark --name "$VOL" --failed; else drop_volume "$VOL"; fi
}

# r_pinned_cleanup: a mount is left and the marker is written, as after an
# attempt that ended pinned. cleanup must leave server and mount alone. Once the
# mount is gone it must do its work, although the marker is still there.
# shellcheck disable=SC2034 # guestgate.sh's functions read them
r_pinned_cleanup() {
	local RUN=nfs7-20000101-r1 marker=$RDIR/f3/var/tmp/hfs-nfs7-PINNED rc=0
	G=cleanup CASE=pinned NN=01 D=$E/$STEP VOL=cleanup-pinned WHY='' NM_STAGED=0
	made && up && on a || return 1
	f3_tool nfs7-serve.sh pin --run "$RUN" --set --apply && [ -e "$marker" ] || { say "no marker"; return 1; }
	r_pin_check || rc=$?
	[ "$rc" = 3 ] || { say "pin-check does not see the mount (rc $rc)"; return 1; }
	rc=0
	(cleanup) || rc=$?
	[ "$rc" = 3 ] && [ -e "$marker" ] && [ "$(serve status --name "$VOL" | awk '$1 == "ALIVE" {print $2}')" = yes ] && ! nothing_mounted ||
		{ say "cleanup with a mount: rc $rc; it must refuse and touch neither server nor mount"; return 1; }
	off a && dropped && r_pin_check || return 1
	(cleanup) || { say "cleanup stops at the marker, although nothing is mounted"; return 1; }
	[ ! -e "$marker" ] && [ "$(serve status --name "$VOL" | awk '$1 == "ALIVE" {print $2}')" != yes ] || { say "marker or daemon is left"; return 1; }
	serve mark --name "$VOL" --passed
	drop_volume "$VOL"
}

# r_audit_control: the two records of G7 are written and found.
r_audit_control() {
	local token=hfs-gate-rehearsal-$$ t out
	t=$(now)
	gate_rocky audit-mark -- "$token" || return 1
	out=$(gate_rocky avc -- "$t" "$token") || return 1
	say "$out"
	grep -q '^AVC count=[0-9]* rc=0 control=2$' <<<"$out"
}
# no_audit: why this host has no audit log to look at; nothing if it has one.
no_audit() {
	command -v ausearch >/dev/null && command -v auditctl >/dev/null || { echo "ausearch or auditctl is not installed"; return; }
	grep -q '^pid [1-9]' <<<"$(auditctl -s 2>/dev/null)" || echo "auditd does not run"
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

r_cases() { evaluator table | awk '{print $1, $2}'; }
r_step_names() { r_cases | awk '{s = ($1 == "G8" && $2 != "open") ? "(SKIP)" : ""; print $1 "-" $2 s; if ($1 == "G7") print "G7-podman-selinux(SKIP)"} END {print "cleanup-pinned"; print "audit-control"}'; }

r_steps() {
	local g c
	python3 - "$E/plan.json" "$RUN" <<'PY' || r_die plan "plan.json not written"
import json, sys
v = {'R8_RUN': 'nfs7-20000101-r1', 'R8_W9': 'passed', 'KERNEL': '5.14.0-1.el9.x86_64', 'PROFILE': 'p2', 'HOMELABFS_COMMIT': '0' * 40, 'HOMELABFS_SHA256': '0' * 64, 'MSYNC_LIMIT_MS': 60000, 'OP_SLOWEST_MS': 500, 'G7_IMAGE': '0' * 64}
json.dump({'run': sys.argv[2], 'artifacts': {'homelabfs': v['HOMELABFS_SHA256']},
           'placeholders': [{'name': k, 'value': x, 'from': 'rehearsal'} for k, x in v.items()]}, open(sys.argv[1], 'w'))
PY
	sha_of "$E/plan.json" >"$E/plan.sha256"
	# Only the clock is read through ROCKY; its fourth word is the time limit.
	# shellcheck disable=SC2034 # guestgate.sh's functions read them
	ROCKY=(timeout -k 5 60 bash -c) F3=(false)
	while read -r g c <&3; do
		case $g-$c in
		G8-clean | G8-killed) r_skip "$g-$c" "internal/nodemount's mount is not a SOFT one; run TestRealNFSMount instead" ;;
		*) r_step "$g-$c" rehearsal r_case "$g" "$c" ;;
		esac
		case $g in
		G7) r_skip G7-podman-selinux "the exchange ran in two plain shells: no pods, no labels, no denials" ;;
		esac
	done 3< <(r_cases)
	r_step cleanup-pinned rehearsal r_pinned_cleanup
	c=$(no_audit)
	if [ -n "$c" ]; then r_skip audit-control "$c"; else r_step audit-control rehearsal r_audit_control; fi
}

if [ "${BASH_SOURCE[0]}" = "$0" ]; then r_main "$@"; fi
