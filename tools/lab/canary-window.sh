#!/bin/bash
# canary-window.sh (task tk5, CN5 of docs/design/Canary-plan.md): the driver of
# the first canary on the workstation. What it does and the defaults taken:
# docs/design/Canary-plan/04-driver.md.
#
#   canary-window.sh plan    --run RUN --bin HOMELABFS --suite RECORD [--evidence DIR] [--apply]
#   canary-window.sh check   --run RUN      read-only: the points B1 to B13
#   canary-window.sh status  --run RUN      read-only
#   canary-window.sh prepare --run RUN [--apply]   dataset, jail, network, volume; no daemon
#   canary-window.sh cleanup --run RUN [--apply]   takes back what the journal names
#   canary-window.sh kept    --run RUN --apply     a person closes a canary that keeps something
#   canary-window.sh state|texts|dry-dataset|dry-net --run RUN   read-only, before the first prepare
#   canary-window.sh watch|look|unwatch --run RUN [--apply]      the daemon with its watcher; the look at both; their clean end
#   canary-window.sh fail F1|F2|F3 --run RUN [--apply]           one planned failure: daemon killed, link cut, Rocky restarted
#   canary-window.sh smoke|load|unload --run RUN [--apply]       the smoke list; mount and workload; their end with the last check
#   canary-window.sh verdict --run RUN [--apply]                 the evidence directory and its verdict; no call to a host
# The order: plan, check, prepare, smoke, watch, load, fail F1, F2, F3, unload, unwatch, cleanup, verdict; look at any time.
#
# RUN is canary-YYYYMMDD-rN. plan writes the evidence directory on this machine
# and only with --apply; check and status only read. prepare, cleanup and kept
# are in canary-steps.sh and change a host only with --apply; they never ran on
# one (2026-12-25): what they do there is played in tests only.
#
# It sources guestgate.sh and uses its functions: the bounded remote calls, the
# reviewed copy of every tool that is sent, the plan check, the reads of f3 and
# Rocky. guestgate.sh sources nfs7-window.sh and that fence-owed.sh (the lock).
# So, as in the gate: no step but `fail F3` stops or starts a VM; every action but plan runs
# from the copy that plan made; what is sent is compared with the plan first.
#
# What is its own:
# - A point that cannot be read counts as not true. check reads every point,
#   says each one that is not true with its reason, and passes only with all 13.
# - Each call to a host has the driver's own time limit (CANARY_CALL_S; K8 of
#   the review of the dataset tool). A call that the limit ended is "not known":
#   never failed, never done. It is not tried again, and its point is not true.
# - check reads the journal of every canary it finds itself (the review of rk5:
#   an old checkout's undo can drop a canary's line from the lock).
# - A canary's dataset is refused while a zrepl job covers it; check says the
#   line and where it is put (the file may be rendered by a configuration tool).
#
# Exit status: 0 done or PASS, 1 a point is not true or a STOP, 2 refused, 3 a
# dry run (it ends with "RESULT DRY RUN ...") or cleanup with a mount left on
# Rocky, 4 a changing call whose end is not known.
set -uo pipefail

CANARY_SELF=$(realpath "${BASH_SOURCE[0]}")
CANARY_OWN='' # the evidence directory that holds this copy
case $CANARY_SELF in */reviewed/tools/lab/canary-window.sh) CANARY_OWN=${CANARY_SELF%/reviewed/tools/lab/canary-window.sh} ;; esac
NAME_RE='^canary-([0-9]{8})-(r[0-9]{1,3})$'

# canary_handoff ARGS...: every action but plan goes on in the copy that plan
# made, before anything else of this checkout is read (as guestgate.sh's).
canary_handoff() {
	local args=("$@") run='' e='' copy
	case ${1-} in check | status | prepare | cleanup | kept | state | texts | dry-dataset | dry-net | watch | look | unwatch | fail | smoke | load | unload | verdict) ;; *) return 0 ;; esac
	while [ $# -gt 0 ]; do
		case $1 in --run) run=${2-} ;; --evidence) e=${2-} ;; esac
		shift
	done
	[[ $run =~ $NAME_RE ]] || return 0 # parse says the usage
	e=$(realpath -m "${e:-${CANARY_OWN:-$(dirname "$CANARY_SELF")/../../docs/lab/results/${BASH_REMATCH[1]}-canary-${BASH_REMATCH[2]}}}")
	copy=$e/reviewed/tools/lab/canary-window.sh
	[ "$copy" != "$CANARY_SELF" ] || return 0
	[ -f "$e/plan.json" ] || { echo "REFUSED no $e/plan.json (run plan --apply first; the review checks its hash)" >&2; exit 2; }
	python3 -c '
import hashlib, json, sys
sha = lambda p: hashlib.sha256(open(p, "rb").read()).hexdigest()
e, copy = sys.argv[1:]
sys.exit(sha(e + "/plan.json") != open(e + "/plan.sha256").read().strip() or sha(copy) != json.load(open(e + "/plan.json"))["artifacts"]["canary-window.sh"])' "$e" "$copy" 2>/dev/null ||
		{ echo "REFUSED plan.json, or the run's copy $copy, is missing or not as planned" >&2; exit 2; }
	exec bash "$copy" "${args[@]}" --evidence "$e"
}
if [ "${BASH_SOURCE[0]}" = "$0" ]; then canary_handoff "$@"; fi

# shellcheck source=guestgate.sh
. "$(dirname "$CANARY_SELF")/guestgate.sh" # its main and its handoff run only as a command
# shellcheck disable=SC2034 # guestgate.sh's names: its own usage and copy are not used here
SELF=$CANARY_SELF OWN=$CANARY_OWN

CALL_S=${CANARY_CALL_S:-180} # one call to a host; above the 60 s of each call in canary-dataset.sh
# nfs7-serve.sh's status, heartbeat and fail have guestgate.sh's LOOK_S (40 s; GUESTGATE_LOOK_S), in its serve.
RETRY_S=${CANARY_RETRY_S:-$RETRY_S}
READS_S=${CANARY_READS_S:-600} # from the first read of the hosts to the verdict of check (reads_fresh)
LIST=${CANARY_VALUES:-$REPO/docs/lab/canary-values.json}
TOOLS=(nfs7-net.sh nfs7-jail.sh nfs7-rocky.sh nfs7-serve.sh nfs7-client.sh nfs7-client.py nfs7-window.sh fence-owed.sh
	guestgate.sh guestgate_eval.py guestgate-f3.sh guestgate-rocky.sh rocky-iormesh-check.sh canary-dataset.sh canary-window.sh canary-steps.sh
	canary-watchsteps.sh canary-watch.sh canary-failsteps.sh)
POINTS=(B1 B2 B3 B4 B5 B6 B7 B8 B9 B10 B11 B12 B13)
SUITE='' RESULTS='' D='' FAIL_WORD=''
declare -A VAL=() # the plan's values, read once (canary_plan_ok)
declare -A EV=()  # the plan's hashes of the evidence that B1 to B3, B6 and B7 read
# The evidence that B1 to B3 and B7 name, below docs/lab/results of the checkout
# that made the plan. A later run of one of them is a change of this file.
B1_WINDOW=20261223-nfs7-r8
B2_GATE=20261223-guest-gate-r9
# B3: the judge's verdict over both power cut runs together, made on 2026-12-25
# by "power-cut-window.sh judge 20261224-power-cut-r4 20261224-power-cut-r5" in
# docs/lab/results, and each run's own verdict as it stood then (C4 of the
# review of tk5). "FILE SHA-256", below docs/lab/results.
B3_JOINT='20261224-power-cut-r5/judge-r4-r5.txt 730d81f5f7f5b0be4af875a4187be994bf103911364f253617704be29d5d1eee'
B3_CUTS=(20261224-power-cut-r4 20261224-power-cut-r5)
B3_RUNS='20261224-power-cut-r4/verdict.txt 8f98b568ffccaf3621b743437567b03a3eb02748124d91ffd8c6d82d95e9ea9f
20261224-power-cut-r5/verdict.txt b6d900b5ba8a68cf1ee8912a9bd9106881d1c9c7579585ff40d101b154feb87e'
B7_WAIT=20261224-truncate-wait-vm/about.txt
SMOKE_GATES=(G1 G3 G8)
# What B1 to B3 and B7 read, below docs/lab/results: plan records one SHA-256
# each, and a point is not true if it differs then and now (C7 of the review of
# tk5: the checkout lives on after the plan was reviewed). A name with / at its
# end is a folder: one hash over the hash and name of every file in it.
EVIDENCE=("$B1_WINDOW/state.json" "$B1_WINDOW/journal" "$B2_GATE/" "${B3_JOINT% *}" "${B3_CUTS[0]}/verdict.txt" "${B3_CUTS[1]}/verdict.txt" "$B7_WAIT")
EVID_PY='
import hashlib, os, sys
def sha(p):
    return hashlib.sha256(open(p, "rb").read()).hexdigest()
def tree(d):
    names = [os.path.relpath(os.path.join(at, f), d) for at, _, files in os.walk(d, followlinks=True) for f in files]
    lines = ["%s  %s\n" % (sha(os.path.join(d, n)), n) for n in sorted(names)]
    return hashlib.sha256("".join(lines).encode()).hexdigest() if names else "missing"
for name in sys.argv[2:]:
    try:
        print(name, tree(sys.argv[1] + "/" + name) if name.endswith("/") else sha(sys.argv[1] + "/" + name))
    except OSError:
        print(name, "missing")'
# The line of L1 (docs/design/Canary-plan/01-dataset-tool.md): a person adds it.
ZREPL_LINE='"zroot/hfs-canary<": false'
# shellcheck disable=SC2016 # the hosts' sh expands it
KEEP_READ='echo "== run dirs"
for d in /var/tmp/hfs-nfs7-*; do
	if [ -e "$d" ] || [ -L "$d" ]; then [ "$d" = /var/tmp/hfs-nfs7-keep ] || echo "$d"; fi
done
echo "== keep"
if [ -e /var/tmp/hfs-nfs7-keep ]; then ls -A /var/tmp/hfs-nfs7-keep || echo "FAILED ls"; fi
echo "== end"'
# The first read of f3: the sections of the window's snapshot (nfs7-window.sh) as
# the driver's own text, and what Rocky's bhyve holds (B10). A command that
# failed leaves a line FAILED, and the text ends with a mark: a text that was cut
# on its way runs only its first lines and ends with 0 (C1 of the review of tk5).
# ps is read before it is searched, so no grep is in its list.
# shellcheck disable=SC2016 # f3's sh expands it
F3_FIRST='echo "== vm list"; vm list || echo "FAILED vm list"
echo "== vmm"; ls /dev/vmm 2>/dev/null || true
echo "== swap"; swapinfo -k || echo "FAILED swapinfo"
echo "== sysctl"; sysctl hw.physmem hw.pagesize vm.stats.vm.v_free_count vm.stats.vm.v_inactive_count kstat.zfs.misc.arcstats.size kstat.zfs.misc.arcstats.c_min vfs.zfs.arc.max net.inet.ip.forwarding || echo "FAILED sysctl"
p=$(ps -ax -ww -o pid= -o rss= -o args=) || p="FAILED ps"
echo "== daemons"; printf "%s\n" "$p" | grep -E "^FAILED|nfs-serve --config /var/tmp/hfs-nfs7-|hfs-zq3-" || true
echo "== bhyve"; printf "%s\n" "$p" | grep -E "^FAILED|bhyve" || true
echo "== sockstat"; s=$(sockstat -4l -p 32049 2>&1) || s="x sockstat failed: $s"; printf "%s\n" "$s" | awk "NR > 1 || /^x /"
echo "== age"; a=$(ps -ax -o pid= -o etimes= -o comm=) || a="FAILED ps"; printf "%s\n" "$a" | awk "/^FAILED/ || \$3 == \"bhyve\" {print \$1, \$2}"
echo "== end"'
# shellcheck disable=SC2016 # f3's sh expands it
F3_MORE='echo "== jails"; j=$(jls name 2>&1) || j="FAILED $j"; echo "jails:" $j
echo "== interfaces"; i=$(ifconfig -l 2>&1) || i="FAILED $i"; echo "interfaces:" $i
echo "== zfs calls"; p=$(ps -ax -ww -o pid= -o args=) || p="FAILED ps"; printf "%s\n" "$p" | grep -E "^FAILED|(^|[ /])zfs (create|destroy|mount|unmount|set|rename) " || true
'$KEEP_READ

# Every tool that a step of a canary uses on each host. check asks for all of them
# before anything is made (B12): in the first trial on a pair of VMs a missing
# socat was found only after the connection and the table were there. Only what
# a canary's own actions call: test_canary_trial.py reads the texts.
NEEDS_F3='awk cat chmod cut daemon date fstat grep head id ifconfig jail jexec jls kill kldload kldstat ln ls mkdir mkfifo mktemp mount mv netstat od pfctl pgrep ps readlink rm rmdir sed sh sha256 sleep sockstat sort swapinfo sysctl sysrc tail timeout touch tr uniq unlink uuidgen vm wc zfs zpool zrepl'
NEEDS_ROCKY='awk cat chmod cut date find findmnt grep id ip journalctl kill ls mkdir mktemp mount mv nft nmcli nsenter pgrep ping ps python3 readlink realpath rm rmdir rpm sed setsid sh sha256sum sleep socat sort stat systemctl systemd-inhibit systemd-run tail tee timeout tr udevadm umount uname uniq unlink unshare wc who'
# tools_text HOST LIST: asks for each, and Rocky's python for the modules of the client's tools.
tools_text() {
	# shellcheck disable=SC2016 # the host's sh expands it
	printf 'echo "== tools"; for c in %s; do if command -v "$c" >/dev/null 2>&1; then echo "ok $c"; else echo "MISSING $c"; fi; done\n' "$2"
	[ "$1" = f3 ] || echo 'if python3 -c "import argparse, errno, fcntl, hashlib, importlib.util, json, math, mmap, os, re, signal, sqlite3, stat, sys, time" 2>/dev/null; then echo "ok modules-of-python3"; else echo "MISSING modules-of-python3"; fi'
	echo 'echo "== end"'
}

# --- arguments, plan ---------------------------------------------------------------------

usage() {
	sed -n '6,17p' "$CANARY_SELF" >&2
	exit 2
}

parse() {
	ACTION=${1-}
	[ $# -gt 0 ] && shift
	while [ $# -gt 0 ]; do
		# shellcheck disable=SC2034 # AF is for the tools' calls of prepare and cleanup
		case $1 in
		--apply) APPLY=1 AF=(--apply) ;;
		--run | --evidence | --bin | --suite)
			[ $# -ge 2 ] || usage
			case $1 in --run) RUN=$2 ;; --evidence) E=$2 ;; --bin) BIN=$2 ;; --suite) SUITE=$2 ;; esac
			shift
			;;
		F1 | F2 | F3) [ "$ACTION" = fail ] && [ -z "$FAIL_WORD" ] && FAIL_WORD=$1 || usage ;;
		*) usage ;;
		esac
		shift
	done
	[[ $RUN =~ $NAME_RE ]] || usage
	E=$(realpath -m "${E:-${OWN:-$REPO/docs/lab/results/${BASH_REMATCH[1]}-canary-${BASH_REMATCH[2]}}}")
}

# reads_dir KIND: a new folder for this call's reads (D); earlier ones stay.
reads_dir() {
	D=$E/$1-$(date -u +%Y%m%dT%H%M%SZ)-$$
	mkdir -p "$D" || die "no folder $D for the reads"
}

# values_ok FILE: the list has the form of the gate's and exactly this driver's
# names. A value may be null: then its point is not true (check), not the plan.
values_ok() {
	python3 -c '
import json, sys
names = [e["name"] for e in json.load(open(sys.argv[1]))["placeholders"]]
sys.exit(sorted(names) != ["FULL_SUITE_COMMAND", "HOMELABFS_COMMIT", "HOMELABFS_SHA256", "SMOKE_GATE"])' "$1" 2>/dev/null ||
		die "$1 is not the list of the canary's four values (docs/lab/canary-values.json)"
}

# plan_numbers FILE: "HOURS PACE ROUNDS" for plan.json, as part 5 reads them:
# the hours of watching, the workload's pace, and the rounds that must be
# complete (nine tenths of what fits, if the list does not say). The watcher
# takes an end at most 26 h away, and one hour is kept for the clean end.
plan_numbers() {
	python3 -c '
import json, sys
v = json.load(open(sys.argv[1]))
h, p = v.get("watch_hours", 24), v.get("pace_seconds", 300)
ok = type(h) is int and 1 <= h <= 25 and type(p) is int and 1 <= p <= 3600
m = v.get("min_rounds", min(300, max(1, h * 3600 // p * 9 // 10)) if ok else None)
if not ok or type(m) is not int or not 1 <= m <= 300:
    sys.exit(1)
print(h, p, m)' "$1" 2>/dev/null
}

# plan_text: "NAME SHA-256" of everything the plan records, from the checkout.
plan_text() {
	local t
	for t in "${TOOLS[@]}"; do printf '%s %s\n' "$t" "$(sha_of "$LAB/$t")" || return 1; done
	printf 'rocky-known_hosts %s\n' "$(sha_of "$REPO/$HOSTS")"
	printf 'homelabfs %s\nfull-suite %s\n' "$(sha_of "$BIN")" "$(sha_of "$SUITE")"
}

# evidence_now ROOT NAME...: "NAME SHA-256" of each, or "NAME missing".
evidence_now() { python3 -c "$EVID_PY" "$@"; }

# ev_same NAME...: each is now what the plan recorded.
ev_same() {
	local name v rc=0
	while read -r name v; do
		[ "$v" != missing ] && [ "$v" = "${EV[$name]-}" ] && continue
		echo "$RESULTS/$name is not what the plan recorded (plan.json, evidence), or it was not read then or now"
		rc=1
	done < <(evidence_now "$RESULTS" "$@")
	return "$rc"
}

# plan_evidence: the names of EVIDENCE and the folder of SMOKE_GATE, if the
# list of values names one, with their hashes in this checkout.
plan_evidence() {
	local gate
	gate=$(value SMOKE_GATE "$LIST" 2>/dev/null) || gate=''
	[[ $gate =~ ^[0-9]{8}-guest-gate-r[0-9]{1,3}$ ]] || gate=''
	evidence_now "$REPO/docs/lab/results" "${EVIDENCE[@]}" ${gate:+"$gate/"}
}

# plan: without --apply it says what it would record and writes nothing.
plan() {
	local t copy=$E/reviewed text ev numbers
	[ -f "$BIN" ] && [ -f "$SUITE" ] || die "plan needs --bin (FreeBSD homelabfs) and --suite (the record of the full suite on its commit: B4)"
	[ ! -e "$E/plan.json" ] || die "$E/plan.json exists: a run has one plan"
	values_ok "$LIST"
	numbers=$(plan_numbers "$LIST") || die "$LIST: watch_hours (1 to 25), pace_seconds (1 to 3600) or min_rounds (1 to 300) is no whole number in its range"
	for t in "${TOOLS[@]}"; do [ -f "$LAB/$t" ] || die "$LAB/$t is missing"; done
	text=$(plan_text) || die "a tool could not be read"
	ev=$(plan_evidence) || die "the evidence of B1 to B7 could not be read"
	if [ "$APPLY" != 1 ]; then
		while IFS= read -r t; do say "+ record $t"; done <<<"$text"
		while IFS= read -r t; do say "+ record evidence $t"; done <<<"$ev"
		say "+ copy the tools, $HOSTS, the binary and the record into $E"
		say "RESULT DRY RUN plan: nothing was written"
		return 3
	fi
	mkdir -p "$copy/tools/lab" "$copy/docs/lab" && cp "$REPO/$HOSTS" "$copy/docs/lab/" || die "$HOSTS could not be copied"
	realpath "$REPO" >"$E/checkout" || die "$E/checkout could not be written"
	for t in "${TOOLS[@]}"; do cp "$LAB/$t" "$copy/tools/lab/" || die "$t could not be copied"; done
	cp "$BIN" "$E/homelabfs.bin" && cp "$SUITE" "$E/full-suite.txt" || die "the binary or the record could not be copied"
	python3 -c '
import json, sys
arts = dict(l.split() for l in sys.stdin)
ev = dict(l.split() for l in sys.argv[4].splitlines())
h, p, m = map(int, sys.argv[5].split())
text = json.dumps({"run": sys.argv[1], "kind": "canary", "artifacts": arts, "evidence": ev, "placeholders": json.load(open(sys.argv[2]))["placeholders"],
           "binary_sha256": arts["homelabfs"], "watch_hours": h, "pace_seconds": p, "min_rounds": m}, indent=1, sort_keys=True)
open(sys.argv[3], "w").write(text + "\n") # the evaluator takes a last line without its end for a cut file' "$RUN" "$LIST" "$E/plan.json" "$ev" "$numbers" <<<"$text" ||
		die "plan.json could not be written"
	sha_of "$E/plan.json" >"$E/plan.sha256"
	REPO=$copy LAB=$copy/tools/lab # from here on the copy is what counts
	canary_plan_ok
	say "plan $E/plan.json sha256 $(cat "$E/plan.sha256")"
	CANARY_SELF=$LAB/canary-window.sh
	say "every later action runs from that copy. The next: $(cmd_of check)"
}

# canary_plan_ok: only the planned fill runs (as the window's plan_ok and the
# gate's, in one read): plan.json unchanged, the run its own, and every tool, the
# hosts file, the binary and the record with the SHA-256 that the plan holds.
canary_plan_ok() {
	local why name v
	[ -f "$E/plan.json" ] || die "no $E/plan.json (run plan --apply first; the review checks its hash)"
	why=$(python3 -c '
import hashlib, json, sys
e, lab, hosts, run = sys.argv[1:5]
sha = lambda p: hashlib.sha256(open(p, "rb").read()).hexdigest()
if sha(e + "/plan.json") != open(e + "/plan.sha256").read().strip():
    sys.exit("plan.json changed after its hash was recorded")
plan = json.load(open(e + "/plan.json"))
if plan.get("run") != run or plan.get("kind") != "canary":
    sys.exit(e + " holds another run")
arts = plan["artifacts"]
files = {t: lab + "/" + t for t in sys.argv[5:]}
files.update({"rocky-known_hosts": hosts, "homelabfs": e + "/homelabfs.bin", "full-suite": e + "/full-suite.txt"})
if sorted(files) != sorted(arts):
    sys.exit("the plan does not name exactly the tools of this driver")
for name, path in sorted(files.items()):
    if sha(path) != arts[name]:
        sys.exit(name + " differs from the reviewed fill")
for p in plan["placeholders"]:
    print("%s\t%s" % (p["name"], "" if p["value"] is None else p["value"]))
for name, v in sorted(plan.get("evidence", {}).items()):
    print("EV %s\t%s" % (name, v))' "$E" "$LAB" "$REPO/$HOSTS" "$RUN" "${TOOLS[@]}" 2>&1) || die "${why##*$'\n'}"
	VAL=() EV=()
	while IFS=$'\t' read -r name v; do
		if [[ $name == EV\ * ]]; then EV[${name#EV }]=$v; else VAL[$name]=$v; fi
	done <<<"$why"
	load_hashes
	IFS= read -r RESULTS <"$E/checkout" && [ -n "$RESULTS" ] || die "$E/checkout names no checkout"
	RESULTS=$RESULTS/docs/lab/results
}
# val NAME: a value of the plan, empty if it is not set (null).
val() { printf '%s\n' "${VAL[$1]-}"; }

# cmd_of ACTION [--apply]: this run's ACTION as a command that a person can paste
# anywhere: with bash, for the copy that plan made is no executable file.
cmd_of() { printf 'bash %q %s --run %s --evidence %q%s' "$CANARY_SELF" "$1" "$RUN" "$E" "${2:+ $2}"; }

# --- the reads of check: bounded, and a cut call is not known --------------------------

# look NAME CMD...: one read of a host into $D/NAME.txt. A call that ssh itself
# could not make or lost (255) is tried up to three times; what a tool answered
# stands. A call that the time limit ended (timeout's 124, or 137 after its
# KILL) is not tried again: $D/NAME.cut says so, and got says "not known".
# What the call wrote on stderr is no answer and lies beside it, in NAME.err: ssh
# itself warns there (three lines of OpenSSH 10 for Rocky's sshd, at every call),
# and a reader would take them for what the host said (told, err_note).
look() {
	local name=$1 i rc=0 t0
	t0=$(now)
	shift
	: >"$D/$name.txt"
	for i in 1 2 3; do
		rc=0
		"$@" >"$D/$name.txt" 2>"$D/$name.err" </dev/null || rc=$?
		case $rc in
		255) [ "$i" = 3 ] || sleep "$RETRY_S" ;;
		124 | 137)
			echo "$CALL_S" >"$D/$name.cut"
			break
			;;
		*) break ;;
		esac
	done
	echo "$rc" >"$D/$name.rc"
	echo "$name $t0 $(now) $rc" >>"$D/reads.log"
}

# err_of FILE: what the call of the answer FILE (NAME.txt) wrote on stderr, less
# ssh's own lines ("** ..."). told FILE: the answer and then that: for a tool's
# own FAIL and REFUSED lines, never for "nothing was found".
err_of() { grep -v '^\*\* ' "${1%.txt}.err" 2>/dev/null || true; }
told() { cat "$1" 2>/dev/null; err_of "$1"; }
# err_note FILE: for a sentence about a failed call: where its stderr is, and its last own line.
err_note() {
	local l
	[ -s "${1%.txt}.err" ] || return 0
	l=$(err_of "$1" | tail -n 1)
	printf '; its stderr %s%s' "${1%.txt}.err" "${l:+: ${l:0:300}}"
}

# Each read notes its name, begin, end and status in $D/reads.log (reads_fresh).
# got NAME: the read ended with 0. Else the reason on stdout, and 1.
got() {
	local rc=''
	if [ -e "$D/$1.cut" ]; then
		echo "the read '$1' was ended by the driver's time limit of $(cat "$D/$1.cut") s: not known (what it found, and whether it still runs on the host); it counts as not true"
		return 1
	fi
	[ ! -f "$D/$1.rc" ] || IFS= read -r rc <"$D/$1.rc"
	[ "$rc" = 0 ] || { echo "the read '$1' failed (status ${rc:-none}; $D/$1.txt$(err_note "$D/$1.txt")): it counts as not true"; return 1; }
}

# whole NAME LINE: the read ended with 0 and with LINE as its last line. Without
# it nobody knows how far the text got on the host: not known, so not true.
whole() {
	got "$1" || return 1
	[ "$(tail -n 1 "$D/$1.txt")" = "$2" ] && return 0
	echo "the read '$1' did not come to its last line '$2' ($D/$1.txt$(err_note "$D/$1.txt")): not known what it would have found; it counts as not true"
	return 1
}

# f3_first: the first read of f3 came to its end mark and no command in it failed.
f3_first() {
	local bad
	whole f3 '== end' || return 1
	bad=$(grep -m 1 -E '^(FAILED|x sockstat failed)' "$D/f3.txt") || return 0
	echo "f3: a command of the read failed ($bad): not known what it would have shown; it counts as not true"
	return 1
}

f3_first_read() { f3_sh "$F3_FIRST"; }
f3_more() { f3_sh "$F3_MORE"; }
rocky_keep() { "${ROCKY[@]}" 'bash -s' <<<"$KEEP_READ"; }
rocky_iormesh() {
	local TEXT
	reviewed rocky-iormesh-check.sh || return
	"${ROCKY[@]}" 'bash -s' < <(printf '%s' "$TEXT")
}
# read_hosts: every read of check, each bounded by itself; the calls feed their own stdin.
read_hosts() {
	look f3 f3_first_read
	look f3-more f3_more
	look f3-net f3_tool nfs7-net.sh status --run "$RUN"
	look f3-dataset f3_tool canary-dataset.sh create --run "$RUN"
	look rocky-status rocky_tool nfs7-rocky.sh status --run "$RUN"
	look rocky-lan rocky_tool nfs7-rocky.sh lan-check --run "$RUN" --with-nic
	look rocky-pins pins pin-check
	look rocky-left gate_rocky left
	look rocky-iormesh rocky_iormesh
	look rocky-keep rocky_keep
	look f3-tools f3_sh "$(tools_text f3 "$NEEDS_F3")"
	look rocky-tools rocky_text "$(tools_text rocky "$NEEDS_ROCKY")"
}

# --- B1 to B7: what earlier runs and the review of the build showed ------------------

point_B1() {
	local d=$RESULTS/$B1_WINDOW debt rc=0
	ev_same "$B1_WINDOW/state.json" "$B1_WINDOW/journal" || rc=1
	python3 -c '
import json, sys
s = json.load(open(sys.argv[1]))
sys.exit(any(s.get(k, {}).get("outcome") != "passed" for k in ("W6", "W7", "W8", "W9")))' "$d/state.json" 2>/dev/null ||
		{ echo "$d/state.json does not show W6, W7, W8 and W9 passed, or was not read"; return 1; }
	debt=$(debt_text "$d")
	[ -z "$debt" ] || { echo "the window's journal $d/journal is not settled: $debt"; return 1; }
	return "$rc"
}

point_B2() {
	local d=$RESULTS/$B2_GATE out rc=0
	ev_same "$B2_GATE/" || rc=1
	out=$(evaluator evaluate "$d" 2>&1) || { echo "guestgate_eval.py does not say PASS for $d: $(tail -n 1 <<<"$out")"; return 1; }
	return "$rc"
}

# B3: the judge's own word over both runs, not a sum of the lines of two files:
# cases of two builds, a verdict that was cut, or one run twice would add up to
# the same lines. The joint verdict is one file with a fixed SHA-256, and it
# must say PASS all and name both runs; each run's verdict is the one that
# stood beside it. The judge itself is not run again here (it needs go).
point_B3() {
	local f sha rc=0 joint=$RESULTS/${B3_JOINT% *}
	ev_same "${B3_JOINT% *}" "${B3_CUTS[0]}/verdict.txt" "${B3_CUTS[1]}/verdict.txt" || rc=1
	while read -r f sha; do
		[ -f "$RESULTS/$f" ] && [ -r "$RESULTS/$f" ] || { echo "$RESULTS/$f was not read"; rc=1; continue; }
		[ "$(sha_of "$RESULTS/$f")" = "$sha" ] || { echo "$RESULTS/$f is not the verdict that was judged (its SHA-256 is not $sha)"; rc=1; }
	done <<<"$B3_JOINT"$'\n'"$B3_RUNS"
	[ "$rc" = 0 ] || return 1
	[ "$(grep -E '^[^ ]' "$joint" | tail -n 1)" = 'PASS all' ] || { echo "$joint does not end with the judge's PASS all"; rc=1; }
	while read -r f _; do
		grep -q "^  power-cut-${f:0:8}-${f:19:2}: rounds " "$joint" || { echo "$joint does not name the run of $f"; rc=1; }
	done <<<"$B3_RUNS"
	return "$rc"
}

# suite_field NAME: the value of "NAME: value" in the record, if it has that line once.
suite_field() { awk -v k="$1:" '$1 == k {n++; sub(/^[^:]*: */, ""); v = $0} END {if (n == 1) print v}' "$E/full-suite.txt"; }

# B4: the record that plan copied names the commit, the command and PASS.
point_B4() {
	local commit rc=0
	commit=$(val HOMELABFS_COMMIT)
	[[ $commit =~ ^[0-9a-f]{40}$ ]] || { echo "HOMELABFS_COMMIT is not set in the plan's values (docs/lab/canary-values.json)"; return 1; }
	[ "$(suite_field commit)" = "$commit" ] || { echo "full-suite.txt is not of the reviewed commit $commit (its line 'commit: ...')"; rc=1; }
	[ "$(suite_field result)" = PASS ] || { echo "full-suite.txt does not say 'result: PASS'"; rc=1; }
	[ -n "$(val FULL_SUITE_COMMAND)" ] && [ "$(suite_field command)" = "$(val FULL_SUITE_COMMAND)" ] ||
		{ echo "full-suite.txt does not name the command of the full suite (FULL_SUITE_COMMAND, its line 'command: ...')"; rc=1; }
	return "$rc"
}

point_B5() {
	local commit rc=0
	commit=$(val HOMELABFS_COMMIT)
	[[ $(val HOMELABFS_SHA256) =~ ^[0-9a-f]{64}$ ]] || { echo "HOMELABFS_SHA256 is not set in the plan's values"; return 1; }
	[ "$(sha_of "$E/homelabfs.bin")" = "$(val HOMELABFS_SHA256)" ] || { echo "homelabfs.bin is not the reviewed build (HOMELABFS_SHA256)"; rc=1; }
	[[ $commit =~ ^[0-9a-f]{40}$ ]] && built_from "$E/homelabfs.bin" "$commit" ||
		{ echo "homelabfs.bin was not built from a clean checkout of the reviewed commit (HOMELABFS_COMMIT)"; rc=1; }
	return "$rc"
}

# B6: a guest gate ran with exactly this program, and G1, G3 and G8 passed.
# Whether the daemon changed since r9 is not asked: all three, always.
point_B6() {
	local name d g rc=0 said
	name=$(val SMOKE_GATE)
	[[ $name =~ ^[0-9]{8}-guest-gate-r[0-9]{1,3}$ ]] || { echo "SMOKE_GATE is not set in the plan's values (the folder of the gate run with this program)"; return 1; }
	d=$RESULTS/$name
	ev_same "$name/" || rc=1
	python3 -c '
import hashlib, json, sys
d, sha = sys.argv[1:]
plan = open(d + "/plan.json", "rb").read()
p = json.loads(plan)
ok = hashlib.sha256(plan).hexdigest() == open(d + "/plan.sha256").read().strip() and p["artifacts"]["homelabfs"] == sha
sys.exit(not ok)' "$d" "$(sha_of "$E/homelabfs.bin")" 2>/dev/null || { echo "$d did not run this program (its plan's homelabfs), or its plan was not read"; return 1; }
	for g in "${SMOKE_GATES[@]}"; do
		said=$(evaluator next "$d" "$g" 2>/dev/null) || said='not read'
		[ "$said" = 'DONE PASS' ] || { echo "$g of $d: ${said:-not read}, not DONE PASS"; rc=1; }
	done
	return "$rc"
}

point_B7() {
	local rc=0
	ev_same "$B7_WAIT" || rc=1
	# The whole sentence: "in all but two of the ten" begins the same way (C6).
	grep -q '^Result: under 1 s in all ten commits, so B7 of the canary plan is met\.' "$RESULTS/$B7_WAIT" 2>/dev/null ||
		{ echo "$RESULTS/$B7_WAIT does not say 'Result: under 1 s in all ten commits, so B7 of the canary plan is met.', or was not read"; rc=1; }
	return "$rc"
}

# --- B8: no other run holds the lab or owes an end --------------------------------------

# What a folder of runs is, for B8. One line "KIND <tab> RUN <tab> DIR" for every
# folder but this run's own in the folders that hold runs:
# - canary: by the run in its plan.json, else by its name YYYYMMDD-canary-rN. Its
#   RUN is "?" when it is a canary's and says no run: its name goes on after
#   -canary-rN (what a person does with a failed run) or it holds the driver's
#   copy, and its plan is missing or damaged (C2 of the review of tk5).
# - window: an NFS window's or a guest gate's, by its plan, else by the beginning
#   of its name (20261219-nfs7-r6-undo is one).
# - other: every other folder. unread: a folder of runs that cannot be listed.
# One process for all of them, and each list is read once and sorted: the real
# check spent most of its 83 s starting one process a folder (C8).
FOLDERS_PY='
import json, os, re, sys
own = sys.argv[1]
def plan_run(d):
    try:
        r = json.load(open(d + "/plan.json")).get("run")
    except (OSError, ValueError, AttributeError):
        return ""
    return r if isinstance(r, str) else ""
def kind(d):
    name, run = os.path.basename(d), plan_run(d)
    if re.fullmatch(r"canary-[0-9]{8}-r[0-9]{1,3}", run):
        return "canary", run
    m = re.fullmatch(r"([0-9]{8})-canary-(r[0-9]{1,3})", name)
    if m:
        return "canary", "canary-%s-%s" % m.groups()
    if "-canary-r" in name or os.path.exists(d + "/reviewed/tools/lab/canary-window.sh"):
        return "canary", "?"
    if re.fullmatch(r"nfs7-[0-9]{8}-r[0-9]{1,3}", run):
        return "window", run
    m = re.match(r"([0-9]{8})-(nfs7|guest-gate)-(r[0-9]{1,3})", name)
    if m:
        return "window", "nfs7-%s-%s" % (m.group(1), m.group(3))
    return "other", "-"
for at in sys.stdin.read().splitlines():
    if not os.path.exists(at):
        continue
    try:
        names = sorted(os.listdir(at))
    except OSError:
        print("unread\t-\t" + at)
        continue
    for n in names:
        d = at + "/" + n
        if os.path.isdir(d) and not (os.path.exists(own) and os.path.samefile(d, own)):
            print("%s\t%s\t%s" % (kind(d) + (d,)))'
FOLDERS='' # read once a check (folders_read)

# canary_parents: the folders that hold runs: the checkout's, this run's, and
# those of the runs that the lock names.
canary_parents() {
	local kind d
	{
		echo "$RESULTS"
		dirname "$E"
		lock_read | while IFS=$'\t' read -r _ kind d; do [ "$kind" = unread ] || dirname "$d"; done
	} | LC_ALL=C sort -u
}

# folders_read: FOLDERS (FOLDERS_PY) for this check.
folders_read() { FOLDERS=$(canary_parents | python3 -c "$FOLDERS_PY" "$E") || FOLDERS=$'unread\t-\tthe folders of runs'; }

# canaries_owe: one line for each other canary whose journal shows a step and
# no "undone", read here, whatever the lock says, and for each folder of a
# canary that says no run. A folder that cannot be listed is one line too.
canaries_owe() {
	local kind run d debt
	while IFS=$'\t' read -r kind run d; do
		case $kind:$run in
		unread:*) echo "the folder $d cannot be read, so its canaries are unknown" ;;
		canary:\?) echo "the folder $d is a canary's, but its run is not known: its name is not YYYYMMDD-canary-rN and its plan.json names no canary. What it owes cannot be read; give it its name back, then check reads its journal" ;;
		canary:*)
			debt=$(debt_text "$d" "$run")
			[ -z "$debt" ] || echo "the canary $run owes its cleanup (its journal $d/journal: $debt): $(undo_command cleanup "$run" "$d")"
			;;
		esac
	done <<<"$FOLDERS"
}

# The journals of two windows and of the gate r9 end without what settles a
# journal today (their runs ended before that rule; the review of tk5 read every
# journal, and only these are open). Each is taken as settled by its folder's
# name and the SHA-256 of its journal, and by nothing else.
SETTLED_OLD='20261218-nfs7-r3 f2a858a85a87b11f1f23a4a48f1238da8881ce68167b99ba423e8dc22a5a7cf4
20261218-nfs7-r5 94ec5d641757bfa92b1d34536978762203091ee175a4efae92f5ef75fbd03db0
20261223-guest-gate-r9 032f61e580490639a95149d3dccfbaf470f06a7073881c3763f7e0db125ed14e'

# windows_owe: as canaries_owe, for the journal of every NFS window and guest
# gate: an old checkout's undo drops their lines from the lock too (C2).
windows_owe() {
	local kind run d debt way CHECKOUT=${RESULTS%/docs/lab/results}
	while IFS=$'\t' read -r kind run d; do
		[ "$kind" = window ] || continue
		debt=$(debt_text "$d" "$run")
		[ -n "$debt" ] || continue
		! grep -qxF "${d##*/} $(sha_of "$d/journal" 2>/dev/null)" <<<"$SETTLED_OLD" || continue
		way=$(journal_debt "$d" "$run" | sed -n 's/^way //p')
		# A gate's way out is its cleanup, which never starts a VM. Its committed
		# folder has no copy of the driver (r9), so the name says it too.
		if [ -e "$d/reviewed/tools/lab/guestgate.sh" ] || [[ ${d##*/} == *-guest-gate-r* ]]; then case $way in rollback | w9) way=cleanup ;; esac fi
		echo "the run $run owes its end (its journal $d/journal: $debt): $(undo_command "${way:-look}" "$run" "$d")"
	done <<<"$FOLDERS"
}

# lock_mark: what the lock and the copy beside it hold now, as one word.
lock_mark() {
	{
		cat "$LOCK" 2>/dev/null || echo absent
		echo --
		cat "$LOCK.new" 2>/dev/null || echo absent
	} | sha256sum | cut -d' ' -f1
}

# reads_fresh: the reads of the hosts are of now. The lock holds what it held
# before them, and they began at most READS_S ago: a run that began and ended
# meanwhile leaves its line, and check itself holds no lock, since a read must
# not keep another driver out (C2). prepare holds the lock and needs neither.
reads_fresh() {
	local rc=0 t0
	[ -z "${LOCK_FD-}" ] || return 0
	[ "$(lock_mark)" = "$(cat "$D/lock.before" 2>/dev/null)" ] ||
		{ echo "$LOCK changed while the hosts were read: a driver ran meanwhile, so what was read is not what is there. Run check again"; rc=1; }
	t0=$(head -n 1 "$D/reads.log" 2>/dev/null | cut -d' ' -f2)
	[[ $t0 =~ ^[0-9]+$ ]] && [ $(($(now) - t0)) -le "$READS_S" ] ||
		{ echo "the reads of the hosts began over $READS_S s ago, or their times were not noted: not known what is there now. Run check again"; rc=1; }
	return "$rc"
}

# lock_free: a record is there and no driver holds it. Without the file nothing
# says which runs there were: fence-window.sh owed says NO RECORD and fails too.
lock_free() {
	if [ ! -e "$LOCK" ]; then
		echo "no record of a driver of this user ($LOCK is missing): a run elsewhere would not be seen. A person looks for runs in other checkouts and on the hosts, then writes the line 'no run yet' into that file"
		return 1
	fi
	[ -n "${LOCK_FD-}" ] || flock -s -n "$LOCK" true || { echo "a driver lives ($(head -n 1 "$LOCK" | tr '\0' '?')): start nothing"; return 1; }
}

point_B8() {
	local rc=0 list f
	folders_read
	lock_free || rc=1
	list=$(REPO=${RESULTS%/docs/lab/results} && owing) || { echo "what other runs owe was not read"; rc=1; }
	[ -z "$list" ] || { echo "$list"; rc=1; }
	for f in canaries_owe windows_owe; do
		list=$("$f") || { echo "the journals were not read ($f)"; rc=1; }
		[ -z "$list" ] || { echo "$list"; rc=1; }
	done
	reads_fresh || rc=1
	return "$rc"
}

# --- B9 to B13: f3 and Rocky, from the reads -------------------------------------------

point_B9() {
	local rc=0
	f3_first && only_rocky_runs "$D/f3.txt" || rc=1
	if [ -e "$D/rocky-iormesh.cut" ]; then
		got rocky-iormesh
		rc=1
	elif [ "$(cat "$D/rocky-iormesh.rc" 2>/dev/null)" != 0 ] || [ "$(tail -n 1 "$D/rocky-iormesh.txt")" != 'iormesh-check: clean' ]; then
		echo "rocky-iormesh-check.sh is not clean, or was not read ($D/rocky-iormesh.txt$(err_note "$D/rocky-iormesh.txt")): $(tail -n 1 "$D/rocky-iormesh.txt")"
		rc=1
	fi
	return "$rc"
}

# swap_read FILE: the section is swapinfo's own table: its header, then devices
# with a number in use. An error text in its place is not "no swap in use".
swap_read() { snap_section "$1" swap | awk 'NR == 1 && $1 != "Device" {bad = 1} NR > 1 && $3 !~ /^[0-9]+$/ {bad = 1} END {exit bad || NR < 1}'; }

# rocky_pid FILE: the PID of Rocky's bhyve, as vm list names it.
rocky_pid() {
	local pid
	pid=$(snap_section "$1" 'vm list' | awk '$1 == "rocky" && $NF ~ /^\([0-9]+\)$/ {gsub(/[()]/, "", $NF); print $NF}')
	[[ $pid =~ ^[0-9]+$ ]] && echo "$pid"
}
# rocky_holds FILE: the KiB that Rocky's bhyve holds: its one line in the
# section bhyve, by that PID. rocky_age FILE: the seconds since its start.
rocky_holds() {
	local pid
	pid=$(rocky_pid "$1") || return 1
	snap_section "$1" bhyve | awk -v p="$pid" '$1 == p {n++; v = $2} END {if (n != 1 || v !~ /^[0-9]+$/) exit 1; print v}'
}
rocky_age() {
	local pid
	pid=$(rocky_pid "$1") || return 1
	snap_section "$1" age | awk -v p="$pid" '$1 == p {n++; v = $2} END {if (n != 1 || v !~ /^[0-9]+$/) exit 1; print v}'
}

# b10_swap, b10_age: f3's swap is 0 and Rocky's bhyve is young. In a day and a
# half with Rocky up the swap grew from 0 to 93 % of 2 GiB, and a full swap
# ends in FreeBSD killing Rocky's bhyve: a canary of some days starts on a
# fresh one. The way out is a person's; this driver stops and starts no VM.
B10_AGE_S=43200 # 12 hours
b10_swap() {
	local used
	swap_read "$1" || { echo "f3's swap was not read (swapinfo's table is not in the read): not known; it counts as not true"; return 1; }
	used=$(swap_used "$1")
	[ "$used" = 0 ] || { echo "swap is in use on f3: $used KiB (swapinfo -k), and B10 wants 0"; return 1; }
}
b10_age() {
	local age
	age=$(rocky_age "$1") || { echo "when Rocky's bhyve was started was not read (its one line of ps, by the PID of vm list): not known; it counts as not true"; return 1; }
	[ "$age" -le "$B10_AGE_S" ] && return 0
	echo "Rocky's bhyve was started $((age / 3600)) h $((age % 3600 / 60)) min ago, and B10 wants at most $((B10_AGE_S / 3600)) h: f3's swap fills while Rocky is up. The way out: a clean stop and start of Rocky by the run sheet (docs/Lab-operations.md), by a person or the window's operator, never by this driver; then check again"
	return 1
}

# B10: swap 0, a young bhyve, and room: with Rocky stopped, f3 would have what
# is available now and what Rocky's bhyve really holds, and never more than it
# has. The window's sum added Rocky's whole 12 GiB, most of which Rocky never
# touched: it gave 24 GiB on this host of 15.7 and was true on any day (C5 of
# the review of tk5). All three are told, not only the first. It says nothing
# about a day later: prepare reads again, and F3 before it stops Rocky.
point_B10() {
	local f=$D/f3.txt bad=0
	f3_first || return 1
	b10_swap "$f" || bad=1
	b10_age "$f" || bad=1
	b10_arc "$f" || bad=1
	b10_room "$f" || bad=1
	return "$bad"
}
# b10_arc: f3's ZFS cache has its limit. It is set at runtime, so a start of f3
# takes it away, and then the cache and Rocky's memory push each other into swap.
b10_arc() {
	local max set
	max=$(sysctl_of "$1" vfs.zfs.arc.max)
	set="$H_ARC_WHY. A person sets it on the host again: sysctl vfs.zfs.arc.max=$H_ARC_MAX; then check again"
	[[ $max =~ ^[0-9]+$ ]] || { echo "the limit of f3's ZFS cache was not read (vfs.zfs.arc.max): not known; it counts as not true"; return 1; }
	[ "$max" != 0 ] || { echo "f3's ZFS cache has no limit (vfs.zfs.arc.max is 0): $set"; return 1; }
	[ "$max" -le "$H_ARC_MAX" ] || { echo "the limit of f3's ZFS cache is $max bytes (vfs.zfs.arc.max), and B10 wants at most $H_ARC_MAX: $set"; return 1; }
}
b10_room() {
	local f=$1 m0 held phys after ps
	m0=$(mem_available "$f") || { echo "f3's memory was not read"; return 1; }
	held=$(rocky_holds "$f") || { echo "what Rocky's bhyve holds was not read (its one line of ps, by the PID of vm list)"; return 1; }
	phys=$(sysctl_of "$f" hw.physmem) ps=$(sysctl_of "$f" hw.pagesize)
	[[ $phys =~ ^[0-9]+$ ]] || { echo "f3's memory was not read (hw.physmem)"; return 1; }
	after=$((m0 + held * 1024))
	[ "$after" -le "$phys" ] || after=$phys
	[ "$after" -ge $((13 * GIB)) ] && return 0
	echo "f3 has $m0 bytes available ($(sysctl_of "$f" vm.stats.vm.v_free_count) pages free + $(sysctl_of "$f" vm.stats.vm.v_inactive_count) inactive of $ps bytes, + what the ARC can give back: $(sysctl_of "$f" kstat.zfs.misc.arcstats.size) - $(sysctl_of "$f" kstat.zfs.misc.arcstats.c_min)); with the $((held * 1024)) that Rocky's bhyve holds, at most the $phys of f3, that is under 13 GiB: a restart of Rocky (F3) could not be admitted"
	return 1
}

# B11: the dataset tool's dry run of create reads the pool, its room and every
# job that could take the dataset. Its FAIL and REFUSED lines are the reasons;
# they are on its stderr.
point_B11() {
	local f=$D/f3-dataset.txt said
	said=$(told "$f")
	if [ -e "$D/f3-dataset.cut" ]; then
		got f3-dataset
		return 1
	fi
	if grep -Eq 'a zrepl job selects the dataset|cannot be read with certainty' <<<"$said"; then
		echo "a zrepl job on f3 covers the canary's dataset. This line belongs under 'filesystems:' of every job that covers zroot in f3's /usr/local/etc/zrepl/zrepl.yml. Change it where the file is made: in the configuration tool's source if one renders the file, else in the file; then 'zrepl configcheck' and one 'service zrepl restart' (docs/design/Canary-plan/01-dataset-tool.md, the exclusion on f3):"
		echo "    $ZREPL_LINE"
	fi
	[ "$(cat "$D/f3-dataset.rc" 2>/dev/null)" = 0 ] && [ "$(tail -n 1 "$f")" = 'RESULT DRY RUN create: nothing was done' ] && ! grep -Eq '^(FAIL|REFUSED) ' <<<"$said" && return 0
	grep -E '^(FAIL|REFUSED) ' <<<"$said" | sed 's/^/canary-dataset.sh create (dry run): /'
	echo "the dry run of canary-dataset.sh create did not pass ($f)"
	return 1
}

# tools_there HOST: the read HOST-tools came to its end and says "ok" for every
# tool of the list. One that it does not name is not known: not there.
tools_there() {
	local t list=$NEEDS_F3 bad=''
	[ "$1" = f3 ] || list="$NEEDS_ROCKY modules-of-python3"
	whole "$1-tools" '== end' || return 1
	for t in $list; do grep -qxF "ok $t" "$D/$1-tools.txt" || bad+=", $t"; done
	[ -z "$bad" ] && return 0
	echo "${1/rocky/Rocky} does not have every tool that a step of the canary uses there (command -v): ${bad#, } ($D/$1-tools.txt). A person installs what is missing, then check again"
	return 1
}

# B12: what the canary needs on the hosts: the switch, the card, nfs-utils and every tool.
point_B12() {
	local rc=0 h
	got f3-net && grep -qx 'switch hfsnfs: present' "$D/f3-net.txt" || { echo "f3 has no switch hfsnfs (nfs7-net.sh status), or it was not read"; rc=1; }
	got rocky-lan && grep -q '^PASS lan-check' "$D/rocky-lan.txt" && grep -q '^network1: ' "$D/rocky-lan.txt" ||
		{ echo "Rocky's second network card is not there (nfs7-rocky.sh lan-check --with-nic), or it was not read"; rc=1; }
	got rocky-status && grep -Eq '^nfs-utils-[0-9]' "$D/rocky-status.txt" || { echo "nfs-utils is not installed on Rocky (nfs7-rocky.sh status), or it was not read"; rc=1; }
	for h in f3 rocky; do tools_there "$h" || rc=1; done
	return "$rc"
}

# closed_kept: the runs of canaries that a person closed as kept (canary-steps.sh,
# kept): their folder's journal has "closed-kept" with the SHA-256 of its KEPT.md and owes nothing. Their
# directories on the hosts stay, and no later run is refused for them.
closed_kept() {
	local kind run d sha
	while IFS=$'\t' read -r kind run d; do
		[ "$kind" = canary ] && [ "$run" != '?' ] && [ -z "$(journal_debt "$d" "$run")" ] || continue
		# The line holds the SHA-256 of what the person wrote down: without that file, the line says nothing.
		sha=$(sed -n 's/^[^ ]* closed-kept by-hand KEPT.md=\([0-9a-f]\{64\}\)$/\1/p' "$d/journal" 2>/dev/null | tail -n 1)
		[ -n "$sha" ] && [ -f "$d/KEPT.md" ] && [ "$(sha_of "$d/KEPT.md")" = "$sha" ] || continue
		echo "$run"
	done <<<"$FOLDERS"
}

# kept HOST: what a canary left in /var/tmp of HOST (the read HOST-keep, or f3's
# f3-more): a run directory, a keep directory, the marker of a pin. Who removes
# them: docs/design/Canary-plan/04-driver.md, "The keep directories".
kept() {
	local f=$D/$2.txt rc=0 d
	[ "$(tail -n 1 "$f")" = '== end' ] && ! grep -q '^FAILED' <<<"$(snap_section "$f" keep)" || { echo "$1: /var/tmp was not read to its end"; return 1; }
	while IFS= read -r d; do
		case $d in
		'') ;;
		/var/tmp/hfs-nfs7-PINNED) echo "$1: the marker of a pin, $d"; rc=1 ;;
		/var/tmp/hfs-nfs7-canary-*) grep -qxF "${d#/var/tmp/hfs-nfs7-}" <<<"$CLOSED" || { echo "$1: the run directory $d of a canary is left: its cleanup removes it, after a failed canary a person (once that one is closed with 'kept', check passes over it)"; rc=1; } ;;
		esac
	done <<<"$(snap_section "$f" 'run dirs')"
	while IFS= read -r d; do
		case $d in canary-*) grep -qxF "$d" <<<"$CLOSED" || { echo "$1: /var/tmp/hfs-nfs7-keep/$d of a canary is left: its cleanup removes it, after a failed canary a person (once that one is closed with 'kept', check passes over it); W0 of an NFS window refuses it too"; rc=1; } ;; esac
	done <<<"$(snap_section "$f" keep)"
	return "$rc"
}

# b13_f3: nothing of a run on f3, from its two reads.
b13_f3() {
	local rc=0 s
	if f3_first; then
		grep -qx '== daemons' "$D/f3.txt" && grep -qx '== sockstat' "$D/f3.txt" || { echo "f3: processes and listeners were not read"; rc=1; }
		[ -z "$(snap_section "$D/f3.txt" daemons)" ] || { echo "f3: an nfs-serve process runs"; rc=1; }
		[ -z "$(snap_section "$D/f3.txt" sockstat)" ] || { echo "f3: something listens on port 32049"; rc=1; }
	else rc=1; fi
	got f3-more || return 1
	s=$(snap_section "$D/f3-more.txt" jails)$'\n'$(snap_section "$D/f3-more.txt" interfaces)
	[[ $s == jails:*$'\n'interfaces:* && $s != *FAILED* ]] || { echo "f3: jails and interfaces were not read"; rc=1; }
	s=$(tr ' ' '\n' <<<"$s" | grep -E '^(hfsnfs7|epair[0-9])' | paste -sd' ' -)
	[ -z "$s" ] || { echo "f3: a jail or an epair is left: $s"; rc=1; }
	s=$(snap_section "$D/f3-more.txt" 'zfs calls')
	case $s in
	'') ;;
	FAILED*) echo "f3: the processes were not read (ps failed): not known whether a zfs command still runs; it counts as not true"; rc=1 ;;
	*) echo "f3: a changing zfs command still runs: $(head -n 1 <<<"$s")"; rc=1 ;;
	esac
	kept f3 f3-more || rc=1
	return "$rc"
}

# b13_rocky: no mount, connection, table or holder on Rocky, and nothing of a
# canary in its /var/tmp. pin-check counts only with its own last line: a text
# that was cut on its way prints nothing and ends with 0 (C1).
b13_rocky() {
	local rc=0 s
	whole rocky-pins 'RESULT NOT PINNED' || { echo "Rocky: a mount from the server is left, or could not be ruled out"; rc=1; }
	if got rocky-left && [ "$(tail -n 1 "$D/rocky-left.txt")" = 'LEFT END' ]; then
		s=$(sed -n 's/^LEFT //p' "$D/rocky-left.txt" | grep -vx END | paste -sd, -)
		[ -z "$s" ] || { echo "Rocky: still there: ${s//,/, }"; rc=1; }
	else
		echo "Rocky: connection, table and holder were not read"
		rc=1
	fi
	if got rocky-keep; then kept Rocky rocky-keep || rc=1; else rc=1; fi
	return "$rc"
}

point_B13() {
	local rc=0 debt CLOSED
	folders_read
	CLOSED=$(closed_kept)
	debt=$(debt_text "$E" "$RUN")
	[ -z "$debt" ] || { echo "this run's own journal has steps ($debt): check is for before prepare; see status"; rc=1; }
	# Also a journal that ends with "undone": the run was there (C6).
	[ ! -s "$E/journal" ] && [ ! -e "$E/state.json" ] || { echo "this run has a journal or a state already: a run name is used once; a new canary takes a new name"; rc=1; }
	b13_f3 || rc=1
	b13_rocky || rc=1
	return "$rc"
}

# --- check, status ---------------------------------------------------------------------

# check: every point is read and said, whatever the one before gave. It writes
# its reads into a new folder $E/check-TIME-PID and nothing else, anywhere.
check() {
	local b why bad=0 l
	reads_dir check
	lock_mark >"$D/lock.before"
	read_hosts
	for b in "${POINTS[@]}"; do
		if why=$("point_$b" 2>&1) && [ -z "$why" ]; then
			say "$b true"
		else
			bad=$((bad + 1))
			say "$b NOT TRUE"
			while IFS= read -r l; do say "  $b: $l"; done <<<"${why:-no reason was given: it counts as not true}"
		fi
	done
	if [ "$bad" = 0 ]; then
		say "PASS check: B1 to B13 are true; nothing was changed"
		return 0
	fi
	say "STOP check: $bad of ${#POINTS[@]} points are not true; nothing was changed and nothing may start"
	return 1
}

# status: what this machine and one look at each host show. It judges nothing.
status() {
	local debt
	say "lock $LOCK: $(if [ ! -e "$LOCK" ]; then echo 'no file'; elif flock -s -n "$LOCK" true; then echo free; else echo "held, $(head -n 1 "$LOCK" | tr '\0' '?')"; fi)"
	tail -n 5 "$E/journal" 2>/dev/null
	debt=$(debt_text "$E" "$RUN")
	say "this run owes: ${debt:-nothing}"
	reads_dir status
	look status-pins pins pin-check
	if [ -e "$D/status-pins.cut" ]; then
		say "mounts from the server on Rocky: $(got status-pins)"
	elif [ "$(cat "$D/status-pins.rc")" = 0 ]; then
		say "mounts from the server on Rocky: $(whole status-pins 'RESULT NOT PINNED' >/dev/null && echo none || echo "not known: pin-check did not come to its last line ($D/status-pins.txt)")"
	else
		say "mounts from the server on Rocky: left, or not read ($D/status-pins.txt$(err_note "$D/status-pins.txt"))"
	fi
	look status-dataset f3_tool canary-dataset.sh verify --run "$RUN"
	if [ -e "$D/status-dataset.cut" ]; then
		say "dataset: $(got status-dataset)"
	else
		say "dataset: $(told "$D/status-dataset.txt" | grep -E '^(PASS|FAIL|REFUSED) ' | head -n 3 | paste -sd';' - | sed 's/;/; /g; s/^$/not read/')"
	fi
	# The daemon and its watcher, as look says them; nothing is changed here.
	if named daemon; then
		STEPS=$D
		look_judge
		[ "$KIND" = firm ] || say "one reading only: look reads again before it says or does this"
		[ "$VERDICT" != end ] || say "RESULT END IT look: $WHY. With: $(cmd_of look --apply)"
		look_end || true
	fi
	return 0
}

# shellcheck source=canary-steps.sh
. "$(dirname "$CANARY_SELF")/canary-steps.sh" # prepare, cleanup, kept
# shellcheck source=canary-watchsteps.sh
. "$(dirname "$CANARY_SELF")/canary-watchsteps.sh" # watch, look, unwatch, driver.log, taken.list
# shellcheck source=canary-failsteps.sh
. "$(dirname "$CANARY_SELF")/canary-failsteps.sh" # fail F1, F2, F3
# shellcheck source=canary-hosts.sh
. "$(dirname "$CANARY_SELF")/canary-hosts.sh" # names, addresses and sizes of the two hosts
# shellcheck source=canary-loadsteps.sh
. "$(dirname "$CANARY_SELF")/canary-loadsteps.sh" # smoke, load, unload
# shellcheck source=canary-verdictsteps.sh
. "$(dirname "$CANARY_SELF")/canary-verdictsteps.sh" # the evidence's journal, verdict

# limits_ok: the limits that the environment may set are numbers in their
# range. READS_S can only be lowered.
limits_ok() {
	# timeout 0 is no limit at all (C6). Under the 60 s of a call inside the
	# dataset tool the limit only cuts earlier: more "not known", never a "true".
	[[ $CALL_S =~ ^[0-9]{1,3}$ ]] && [ "$CALL_S" -ge 1 ] && [ "$CALL_S" -le 600 ] || die "CANARY_CALL_S is $CALL_S: a number from 1 to 600"
	[[ $READS_S =~ ^[0-9]{1,3}$ ]] && [ "$READS_S" -ge 1 ] && [ "$READS_S" -le 600 ] || die "CANARY_READS_S is $READS_S: a number from 1 to 600"
	[[ $SNAP_S =~ ^[0-9]{1,4}$ ]] && [ "$SNAP_S" -le 3600 ] || die "CANARY_SNAP_S is $SNAP_S: a number from 0 to 3600"
}

canary_main() {
	parse "$@"
	limits_ok
	remotes "$CALL_S"
	case $ACTION in
	plan)
		plan
		return
		;;
	check | status)
		[ "$APPLY" = 0 ] || die "$ACTION only reads: it takes no --apply"
		canary_plan_ok
		"$ACTION"
		;;
	state | texts | dry-dataset | dry-net)
		[ "$APPLY" = 0 ] || die "$ACTION only reads: it takes no --apply"
		canary_plan_ok
		"canary_${ACTION//-/_}"
		;;
	prepare | cleanup | kept | watch | look | unwatch | fail | smoke | load | unload | verdict)
		canary_plan_ok
		"canary_$ACTION" # guestgate.sh has a prepare and a cleanup of its own
		;;
	*) usage ;;
	esac
}

if [ "${BASH_SOURCE[0]}" = "$0" ]; then canary_main "$@"; fi
