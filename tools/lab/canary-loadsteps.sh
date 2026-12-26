# shellcheck shell=bash
# canary-loadsteps.sh (CN5 of docs/design/Canary-plan.md): the canary's middle:
# smoke, load and unload. Sourced by canary-window.sh after canary-failsteps.sh.
# The rules, the order of each step and the way back from every point:
# docs/design/Canary-plan/08-load.md.
#
# Rules of every step here:
# - Every call has a time limit, also one that waits on a hard mount: the tool's
#   own on Rocky, and the driver's around the ssh.
# - No daemon without a guard. In the smoke the driver gives the heartbeat
#   itself, from this very process: if it dies, the heartbeat ends with it and
#   the dead-man acts after 120 s. From `watch` on the watcher gives it.
# - What the driver takes for the evidence is taken once, with its hash (put_ev).
#   The evidence's own journal: canary-verdictsteps.sh (ev_begin, ev_end).

# What these steps send or stage, beside the lists of the other files.
TOOLS+=(canary-hosts.sh canary-loadsteps.sh canary-verdictsteps.sh canary_evidence.py canary_eval.py canary_smoke.py guestgate-client.py)

BEAT_S=${CANARY_BEAT_S:-20} # between two heartbeats of the driver; the dead-man's time is 120 s
SMOKE_OVER_S=40             # what ssh and the start may take beside a smoke command's own limit
END_ROOM_S=1800             # the workload ends so long before the watcher's end: unload, unwatch
FIRST_S=180                 # the first round after the workload's start

# beat_now: one heartbeat. One that fails is noted; the next follows, and the
# dead-man, which reads them, decides.
beat_now() {
	serve heartbeat --name "$CVOL" --apply >>"$STEPS/heartbeats.log" 2>&1 || echo "$(utc) a heartbeat failed" >>"$STEPS/heartbeats.log"
}

# beating CMD...: CMD, with a heartbeat now and every BEAT_S while it runs. Its
# end is CMD's own: CMD has a time limit. Its variables stay in its own shell.
beating() {
	local pid last=-1000
	("$@") &
	pid=$!
	while [ -n "$(jobs -rp)" ]; do
		if [ $((SECONDS - last)) -ge "$BEAT_S" ]; then
			last=$SECONDS
			beat_now
		else sleep 0.3; fi
	done
	wait "$pid"
}

# last_of STEP: the file with the newest answer of that step.
last_of() { find "$STEPS" -maxdepth 1 -name "*-$1.txt" | LC_ALL=C sort | tail -n 1; }

run_ended() { # what this run's own files say against any step before its end
	local s
	not_closed
	for s in watcher-stop daemon-stop watcher-finish end-volume 'undo-.*'; do
		! named "$s" || die "this canary's end has begun (its journal names $s). Go on with: $(way_out)"
	done
	! grep -q '^[^ ]* ended-by-watcher ' "$E/journal" || die "the watcher ended this volume. Go on with: $(way_out)"
	for s in F1 F2 F3; do
		if named "$s" && ! passed "$s"; then die "$s is open or did not pass: it ended this canary. Go on with: $(way_out)"; fi
	done
}

# --- smoke ---------------------------------------------------------------------------------

# --textfile is the directory's path as the jail names it (/use: the jail's root is the run's
# directory). There /var/tmp/hfs-nfs7-RUN is a link, and the program refuses a path with a
# link in it (D98). Its stderr stays: it is the reason that rd names.
# shellcheck disable=SC2016 # the server's sh expands it
T_USE='u=hfs-nfs7-RUN/use j=$PWD/hfs-nfs7-RUN v=
mkdir -p -m 0700 "$u" || echo "FAILED mkdir"
timeout 30 jexec LIST "$j/bin/homelabfs" metrics --config "$j/canary/config.json" --textfile /use >/dev/null || echo "FAILED metrics"
for f in "$u"/*.prom; do
	if [ -f "$f" ]; then v=$(sed -n "s/^homelabfs_history_use{[^}]*limit=\"operations\"[^}]*} \([0-9]*\)\$/\1/p" "$f"); unlink "$f"; fi
done
rmdir "$u" || echo "FAILED rmdir"
echo "USE $v"
echo "== end"'

# use_read WHEN: the history's operations now, into USE.
use_read() {
	USE=''
	rd "smoke-use-$1" '^== end$' beating f3_text "$(text_of use "$T_USE" "$H_JAIL")" || { say "$RD_WHY"; return 1; }
	USE=$(sed -n 's/^USE //p' "$RD")
	[[ $USE =~ ^[0-9]+$ ]] || { say "the history's use was not read ($RD)"; return 1; }
}

smoke_daemon() {
	local rc=0
	serve start --name "$CVOL" --apply || return
	beat_now
	serves_now || rc=$?
	[ "$rc" != 0 ] || echo 'SERVES ok'
	return "$rc"
}
# smoke_restart: a clean stop and a new daemon in one call of the tool, while the
# mounts are there: it starts refuse-all by itself if the new one does not come.
smoke_restart() {
	local rc=0
	serve stop --name "$CVOL" --pin held --restart --apply || return
	serves_now || rc=$?
	[ "$rc" != 0 ] || echo 'RESTARTED ok'
	return "$rc"
}

# smoke_list PHASE: "NAME SECONDS TOOL ARGS..." a line, from the fixed list.
smoke_list() {
	python3 -B "$LAB/canary_smoke.py" commands --dir @a --other @b --outputs "$E/smoke" | python3 -c '
import json, sys
for line in sys.stdin:
    c = json.loads(line)
    if c["phase"] == sys.argv[1]:
        if not c["argv"]:
            sys.exit("the command of %s is not known" % c["name"])
        print(c["name"], c["seconds"], *c["argv"])' "$1"
}

# smoke_one SECONDS TOOL ARGS...: on Rocky, under two limits: the tool's
# `timeout -k` there, and a longer one here around the ssh.
smoke_one() {
	local ROCKY=("${ROCKY[@]}")
	ROCKY[3]=$(($1 + SMOKE_OVER_S))
	load smoke --tool "$2" --py-sha "${WANT[$2]}" --seconds "$1" --apply -- "${@:3}"
}

# smoke_phase PHASE: its commands in order; the first that fails ends it. Each
# output goes into the evidence, also a bad one.
smoke_phase() {
	local list line rc f w
	list=$(smoke_list "$1") && [ -n "$list" ] || { say "STOP the smoke's commands of the phase $1 are not known"; return 1; }
	while IFS= read -r line; do
		rc=0
		read -ra w <<<"$line"
		cstep "smoke-${w[0]}" '^RESULT \{' beating smoke_one "${w[@]:1}" || rc=$?
		f=$(last_of "smoke-${w[0]}")
		[ -z "$f" ] || put_ev "smoke/${w[0]}.out" "$f" 1 || return 1
		[ "$rc" = 0 ] || return "$rc"
	done <<<"$list"
}

client_up() { # NAME CMD...: the namespace, then the mounts M...
	local p=$1 m
	shift
	cstep "$p-ns-up" '^(PASS ns-up|holder [0-9]+ already holds)' "$@" client ns-up --py-sha "${WANT[nfs7-client.py]}" --apply
}
mount_up() { # NAME M CMD...
	local p=$1 m=$2
	shift 2
	cstep "$p-mount-$m" '^PASS mount ' "$@" client mount --mnt "$m" --profile "$H_MNT_PROFILE" --apply
}

smoke_before() {
	cstep smoke-daemon '^SERVES ok$' smoke_daemon || return
	use_read before || return 1
	USE_BEFORE=$USE
	client_up smoke beating && mount_up smoke a beating && mount_up smoke b beating || return
	smoke_phase before
}
smoke_after() {
	local v rc=0
	smoke_phase after || return
	use_read after || return 1
	printf '{"after": %s, "before": %s, "run": "%s"}\n' "$USE" "$USE_BEFORE" "$RUN" >"$STEPS/use.json" && put_ev smoke/use.json "$STEPS/use.json" 0 || return 1
	v=$(python3 -B "$LAB/canary_smoke.py" evaluate "$E/smoke" --use-before "$USE_BEFORE" --use-after "$USE") || rc=$?
	printf '%s\n' "$v" >"$STEPS/verdict.txt"
	[ "$rc" = 0 ] || { say "STOP the smoke's verdict is not pass: ${v:0:600}"; return 1; }
}

# smoke_steps: three steps of the evidence's journal, in this order.
smoke_steps() {
	local s f rc=0
	for s in smoke-before restart smoke-after; do
		ev_begin "$s" || return 1
		case $s in
		restart) cstep smoke-restart '^RESTARTED ok$' beating smoke_restart || rc=$? ;;
		*) f=${s//-/_}; "$f" || rc=$? ;;
		esac
		ev_end "$s" "$rc" || return 1
		[ "$rc" = 0 ] || return "$rc"
	done
}

# smoke_down: both mounts, the namespace, then the daemon: never the daemon
# before the kernel dropped the export. What the journal does not name was
# never begun and is not undone (D98); a call that failed or was lost is.
smoke_down() {
	local m
	for m in b a; do
		! named "smoke-mount-$m" || cstep "smoke-umount-$m" '(^PASS umount | is not mounted$)' beating client umount --mnt "$m" --apply || return
	done
	! named smoke-ns-up || cstep smoke-ns-down '^(PASS ns-down|no live holder)$' beating client ns-down --apply || return
	unpinned || { say "$RD_WHY"; say "PINNED: a mount is left on $H_CLIENT_NAME, or could not be ruled out"; return 3; }
	rd nfsfs '^NFSFS (GONE|ABSENT) ' beating gate_rocky superblock -- 60 || { say "$RD_WHY"; return 3; }
	cstep smoke-daemon-stop '' beating serve stop --name "$CVOL" --pin clear --apply
}

smoke_dry() {
	local l
	say "+ nfs7-serve.sh start; the driver gives the heartbeat every $BEAT_S s while the smoke runs"
	say "+ nfs7-client.sh ns-up; mount --mnt a, --mnt b --profile $H_MNT_PROFILE"
	while IFS= read -r l; do say "+ $l"; done < <(python3 -B "$LAB/canary_smoke.py" commands --dir @a --other @b --outputs "$E/smoke" | python3 -c '
import json, sys
for l in sys.stdin:
    c = json.loads(l)
    print(c["phase"] + ":", c["name"], "at most", c["seconds"], "s")')
	say "+ between the two phases: nfs7-serve.sh stop --pin held --restart; the mounts stay"
	say "+ the verdict of canary_smoke.py; umount b, a; ns-down; nfs7-serve.sh stop --pin clear"
	say "RESULT DRY RUN smoke: nothing was changed"
	return 3
}

canary_smoke() {
	local rc=0 down=0
	not_closed
	grep -q '^[^ ]* settled ' "$E/journal" 2>/dev/null || die "smoke needs a prepare of this run that passed (its journal has no line 'settled')"
	! named daemon || die "this run is watched already: the smoke comes before watch"
	! named smoke-daemon || die "this run's smoke was begun before: it is made once. $(smoke_passed && echo "It passed: go on with watch" || echo "Go on with: $(way_out)")"
	run_ended
	[ "$APPLY" = 1 ] || { smoke_dry; return; }
	STEPS=$E/smoke-run
	dlog_on
	canary_lock
	if ! still_true; then
		canary_end
		say "RESULT STOP smoke: a point is not true (above); no daemon was started. When it is true: smoke again, or: $(way_out)"
		return 1
	fi
	smoke_steps || rc=$?
	if [ "$rc" != 4 ]; then
		smoke_down || down=$?
		if [ "$down" != 0 ]; then
			[ "$rc" != 0 ] || rc=1
			[ "$rc$down" != 14 ] || rc=4 # a lost call is not known, here too
			say "the smoke's mounts or its daemon did not end (above). The driver gives no heartbeat any more: the dead-man ends the volume after $LATE_S s, and then an unmount can end"
		fi
	fi
	[ "$rc" != 0 ] || jline smoke-passed || rc=1
	canary_end
	case $rc in
	0) say "RESULT PASS smoke $RUN (its verdict is pass; unmounted, the daemon stopped cleanly). Next: $(cmd_of watch --apply)" ;;
	4) say "RESULT NOT KNOWN smoke at ${NOT_KNOWN:-its daemon}: nothing more was started. Without a heartbeat the dead-man ends the volume after $LATE_S s. The one command, some minutes later: $(way_out)" ;;
	*) say "RESULT FAILED smoke: a step did not pass (above): no watching begins, the volume is kept. The one command: $(way_out)"; rc=1 ;;
	esac
	return "$rc"
}
smoke_passed() { grep -q '^[^ ]* smoke-passed$' "$E/journal" 2>/dev/null; }

# --- load: the mount and the workload under the watcher -------------------------------------------

watch_end() { sed -n 's/^[^ ]* watching end=\([0-9][0-9]*\)$/\1/p' "$E/journal" | tail -n 1; }
# load_seconds: how long the workload may run from now on: to END_ROOM_S before the watcher's end.
load_seconds() {
	local left
	left=$(($(watch_end) - END_ROOM_S - $(date +%s)))
	[ "$left" -ge "$PACE" ] || left=$PACE
	echo "$left"
}
# watch_began: when the evidence's step `watch` began.
watch_began() {
	local at
	at=$(sed -n 's/^\([^ ]*\) intent watch$/\1/p' "$E/steps.journal" 2>/dev/null)
	[ -n "$at" ] && date -u -d "$at" +%s 2>/dev/null
}
# load_limit: the evidence allows no stretch of three paces without a round, from
# the begin of watch on: the workload's start must come some time before that.
load_limit() {
	local p
	p=$(plan_field pace_seconds) && [[ $p =~ ^[0-9]+$ ]] || p=0
	echo $((3 * p - (p < 120 ? p : 120)))
}

load_refused() {
	local began limit
	named daemon && [ -n "$(watch_end)" ] || die "load needs a watch of this run that passed (its journal has no line 'watching')"
	smoke_passed || die "load needs a smoke of this run that passed: no workload starts without it. Go on with: $(way_out)"
	run_ended
	! grep -q '^[^ ]* loaded$' "$E/journal" || die "the workload was started already: load runs once"
	PACE=$(plan_field pace_seconds) && [[ $PACE =~ ^[0-9]+$ ]] || die "plan.json has no pace_seconds"
	began=$(watch_began) || die "$E/steps.journal does not say when watch began"
	limit=$(load_limit)
	[ $(($(date +%s) - began)) -le "$limit" ] || die "watch began $(($(date +%s) - began)) s ago, and the first round must come within $limit s of it (three paces): this canary cannot pass any more. Go on with: $(way_out)"
}

# client_there: the namespace and the mount a, as far as they are missing.
client_there() {
	rd client-status '' client status || { say "$RD_WHY"; return 1; }
	local f=$RD
	grep -Eq '^HOLDER [0-9]+$' "$f" || client_up load || return
	grep -Eq '^MOUNT .*/mnt-a$' "$f" || mount_up load a
}

# load_start: the workload's first life, if it is not there. After a call whose
# end was not known the unit's own state says whether it was started.
load_start() {
	load_read || { say "$RD_WHY"; return 1; }
	case ${L[UNIT]}:${L[STARTS]} in
	inactive:0) cstep load-start '^PASS start' load start --first --pace "$PACE" --max-seconds "$(load_seconds)" --py-sha "${WANT[canary-client.py]}" --apply ;;
	active:[01]) say "the workload runs already: it is not started again" ;;
	*) say "STOP the workload was started and does not run (its unit is ${L[UNIT]}, ${L[STARTS]} lifetimes): it is not started a second time"; return 1 ;;
	esac
}

load_steps() {
	still_good || return 1
	cstep load-mark '^PASS mark ' load mark --step watch --apply || return
	client_there && load_start || return
	FN=load BEGAN=0
	resumed 0 0 "$FIRST_S" || return
	ev_end watch 0 && jline loaded
}

load_dry() {
	say "+ look must be GOOD; the mark 'watch' into $H_CLIENT_NAME's kernel log"
	say "+ nfs7-client.sh ns-up; mount --mnt a --profile $H_MNT_PROFILE"
	say "+ canary-load.sh start --first --pace $PACE --max-seconds $(load_seconds): the unit hfs-$RUN.service; then its first round within $FIRST_S s"
	say "RESULT DRY RUN load: nothing was changed"
	return 3
}

canary_load() {
	local rc=0
	load_refused
	[ "$APPLY" = 1 ] || { load_dry; return; }
	STEPS=$E/load
	dlog_on
	canary_lock
	load_steps || rc=$?
	canary_end
	case $rc in
	0) say "RESULT PASS load $RUN (the workload runs on its mount, its first round was acknowledged). Look with: $(cmd_of look); then fail F1" ;;
	4) say "RESULT NOT KNOWN load at $NOT_KNOWN: nothing more was started; the watcher goes on. Again: $(cmd_of load --apply), or: $(way_out)" ;;
	*) say "RESULT STOP load (above): the watcher goes on. Again: $(cmd_of load --apply), or: $(way_out)"; rc=1 ;;
	esac
	return "$rc"
}

# --- unload: the workload's end, the last check, the unmount ---------------------------------------

# kernel_take NAME: this boot's kernel log since `watch` began, whole, as $E/client-boots/NAME.
# F3 takes it before Rocky goes down: the log of a boot may be gone after it.
kernel_take() {
	local since
	since=$(watch_began) || { say "$E/steps.journal does not say when watch began"; return 1; }
	rd "kernlog-$1" '^END$' load kernlog --since "$((since - 2))" || { say "$RD_WHY"; return 1; }
	mkdir -p "$E/client-boots" && cp "$RD" "$E/client-boots/$1.txt"
}
# kernel_home: the logs of both boots become the evidence's one, with one END.
kernel_home() {
	local d=$E/client-boots
	kernel_take 2-last || return 1
	{ [ ! -f "$d/1-before-F3.txt" ] || sed '$d' "$d/1-before-F3.txt"; cat "$d/2-last.txt"; } >"$STEPS/kernel.log" && put_ev client/kernel.log "$STEPS/kernel.log" 0
}

# workload_home: the log of acknowledged writes and every lifetime's output.
workload_home() {
	local r=hfs-nfs7-$RUN n
	fetch rocky "$r/workload/*" || return 1
	for n in "$E/home/rocky/$r/workload"/*; do
		case ${n##*/} in acks.log | acks.log.run | paced-*.out) put_ev "workload/${n##*/}" "$n" 0 || return 1 ;; esac
	done
}

unload_stop() {
	cstep unload-mark '^PASS mark ' load mark --step stop-workload --apply || return
	cstep unload-stop '^PASS stop' load stop --apply || return
	workload_home
}
unload_remount() {
	rd client-status '' client status || { say "$RD_WHY"; return 1; }
	! grep -q '^MOUNT ' "$RD" || cstep unload-umount '^PASS umount ' client umount --mnt a --apply || return
	# A new mount with no page cache: the kernel must have dropped the old one.
	rd nfsfs '^NFSFS (GONE|ABSENT) ' gate_rocky superblock -- 60 || { say "$RD_WHY"; return 1; }
	mount_up unload a
}
unload_check() {
	local i v=''
	for i in 1 2 3; do
		rd final-check '^RESULT \{' load check && v=pass || v=$(sed -n '$s/^RESULT .*"verdict": "\([a-z]*\)".*/\1/p' "$RD")
		[ -z "$v" ] || [ "$v" = unknown ] || break
		[ "$i" = 3 ] || sleep "$POLL_S"
	done
	[ -n "$v" ] || { say "the last check gave no RESULT: ${RD_WHY:-$RD}"; return 4; }
	[ "$v" != unknown ] || { say "the last check says unknown three times ($RD)"; return 1; }
	put_ev workload/check-final.out "$RD" 0 || return 1
	[ "$v" = pass ] || { FAILED_BY="the last check of the ledger says $v ($RD)"; say "$FAILED_BY"; return 9; }
}

# unload_steps: three steps of the evidence's journal; one that passed is not made
# again. A check that says `fail` is a result, not a stop: the unmount still follows.
unload_steps() {
	local s rc
	for s in stop-workload remount final-check; do
		! ev_done "$s" || continue
		rc=0
		ev_begin "$s" || return 1
		case $s in stop-workload) unload_stop || rc=$? ;; remount) unload_remount || rc=$? ;; *) unload_check || rc=$? ;; esac
		case $rc in
		0 | 9) ev_end "$s" "$rc" || return 1 ;;
		*) return "$rc" ;; # no result: unload again takes it up here
		esac
	done
	rd client-status '' client status || { say "$RD_WHY"; return 1; }
	! grep -q '^MOUNT ' "$RD" || cstep unload-umount-last '^PASS umount ' client umount --mnt a --apply || return
	[ -f "$E/client/kernel.log" ] || kernel_home || return 1
	cstep unload-ns-down '^(PASS ns-down|no live holder)$' client ns-down --apply || return
	unpinned || { say "$RD_WHY"; say "PINNED: a mount is left on $H_CLIENT_NAME, or could not be ruled out"; return 3; }
	jline unloaded
}

unload_refused() {
	local began hours left
	named load-start || die "this run's journal names no workload: there is nothing to end. Go on with: $(way_out)"
	run_ended
	! grep -q '^[^ ]* unloaded$' "$E/journal" || die "the workload was ended already. Go on with: $(cmd_of unwatch --apply)"
	began=$(watch_began) && hours=$(plan_field watch_hours) && [[ $hours =~ ^[0-9]+$ ]] || die "when watch began, or the plan's watch_hours, was not read"
	left=$((began + hours * 3600 - $(date +%s)))
	[ "$left" -lt 0 ] || die "the plan's $hours h of watching are over in $left s: unload ends the canary's good way only then. To end it now, as a canary that cannot pass: $(way_out)"
}

canary_unload() {
	local rc=0 f
	unload_refused
	for f in F1 F2 F3; do passed "$f" || say "NOTE $f was not made: the verdict will not be PASS"; done
	if [ "$APPLY" != 1 ]; then
		say "+ the mark 'stop-workload'; canary-load.sh stop (after its round); its log and outputs come home"
		say "+ umount, a new mount, canary-client.py check; umount; the kernel's log; ns-down; pin-check"
		say "RESULT DRY RUN unload: nothing was changed"
		return 3
	fi
	STEPS=$E/unload
	dlog_on
	canary_lock
	if still_good_to_end; then unload_steps || rc=$?; else rc=1; fi
	canary_end
	[ "$rc" != 0 ] || ev_good final-check || rc=9
	case $rc in
	0) say "RESULT PASS unload $RUN (every acknowledged entry is there on a new mount; nothing is mounted). Next: $(cmd_of unwatch --apply)" ;;
	9) say "RESULT FAILED unload: ${FAILED_BY:-the last check did not pass}. Nothing is mounted. Next: $(cmd_of unwatch --apply); then cleanup, which keeps the volume, and verdict"; rc=1 ;;
	4) say "RESULT NOT KNOWN unload at ${NOT_KNOWN:-the last check}: nothing more was started; the watcher goes on. Again: $(cmd_of unload --apply)" ;;
	*) say "RESULT STOP unload (above): the watcher goes on. Again: $(cmd_of unload --apply), or: $(way_out)"; rc=1 ;;
	esac
	return "$rc"
}
# still_good_to_end: a mount needs a daemon that answers. A history at 80% does not matter any more.
still_good_to_end() {
	look_settled
	[ "$VERDICT" = good ] || { say "NOT TRUE look is GOOD: it says $VERDICT, ${WHY:-no reason}. A volume that is not served is ended by: $(way_out)"; return 1; }
}

# --- the parts of other steps -------------------------------------------------------------------------

# load_only_reads: `look --apply` with the watcher's flag (80% of the history): the
# workload gets its own, once. The watcher cannot reach Rocky itself.
load_only_reads() {
	[ -n "$READ_ONLY" ] && [ "$APPLY" = 1 ] && [ -z "$BUSY" ] && named load-start && ! named unload-stop && ! passed load-read-only || return 0
	dlog_on
	cstep load-read-only '^PASS read-only' load read-only --apply || say "the workload was NOT told to read only: look --apply again"
}

# client_used: this run may have a mount, a namespace or a workload on Rocky.
client_used() { named 'F[123]' || named smoke-ns-up || named load-ns-up; }

# undo_mounts: cleanup's part: each mount that is there, by one normal unmount.
undo_mounts() {
	local m
	rd client-status '' client status || { say "$RD_WHY"; return 1; }
	for m in $(sed -n 's/^MOUNT .*\/mnt-\([ab]\)$/\1/p' "$RD" | sort -r); do
		cstep "undo-umount${m#a}" '^PASS umount ' client umount --mnt "$m" --apply || return
	done
}
