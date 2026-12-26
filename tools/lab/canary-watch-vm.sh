#!/bin/sh
# canary-watch-vm.sh (task vk5, CN7): what only a real FreeBSD can show about
# canary-watch.sh. For a FreeBSD VM of one's own, never for f3: it refuses a
# host with a bhyve guest or with the lab's jail. One call, as root or not:
#     sh canary-watch-vm.sh [--step-clock] [--jail] [--daemon path/to/homelabfs] [path/to/canary-watch.sh]
# It asks the system's own ps, sysctl, swapinfo, timeout, date and daemon(8)
# what the tests could only assume, then runs the watcher itself for half a
# minute against a fake of nfs7-serve.sh, jexec and zfs, with looks of 1 s.
# It writes only into a new directory below /var/tmp, which it leaves there,
# changes no setting, and sends no signal but to processes it started itself
# (the watcher's "fail" goes to the fake).
#
# --step-clock (review vk5, W1), given by hand and as root only: it steps the
# system's clock 7 s forward and, some seconds later, 7 s back, each at the
# edge of a second, so that the clock is right again within about a tenth of
# a second. It asks what a step does to kern.boottime, to `ps -o lstart` and
# to a process's start counted since boot, and whether a second watcher runs
# through the step forward and ends its volume, with the signal, on the step
# back. If it is ended in between, it steps back first. If something else set
# the clock meanwhile, it leaves the clock alone and says so.
#
# --jail (review vk5, X1), given by hand and as root only: it makes a jail of
# its own name (canary-watch-vm-PID, root /, no network of its own), starts
# one process in it with a daemon's command line, and asks whether `ps -o
# jid` shows that jail, to root and to the user nobody, and whether the
# watcher's proof before a signal (`proved`) takes that process and refuses
# the same one outside the jail, with another start, or of another volume.
# Then it removes the jail again, which ends that process.
#
# --daemon BINARY (D98: trial 2, review A4), given by hand and as root only: the
# real daemon, a build of homelabfs for FreeBSD, serves a new volume in a jail
# made as nfs7-jail.sh makes the lab's: its root is the run's directory, with
# the link of the same name in it, and a network of its own (one address on its
# own lo0; the host's network is not touched). It asks whether the program
# refuses --textfile over that link, whether the smoke's own text (T_USE of
# canary-loadsteps.sh, which lies beside this file) reads the history's use, and
# whether the watcher's lines hold it. Then the jail and the daemon end.
#
# The last line is
#     RESULT PASS n checks        or        RESULT FAIL k of n: names
# Exit status: 0 PASS, 1 FAIL, 2 refused.
# docs/design/Canary-plan/06-watcher.md, "What only a real FreeBSD can show".
set -u

HERE=$(cd "$(dirname "$0")" && pwd)
STEP=0 JAILED=0 VMJAIL='' BINARY=''
while :; do
	case ${1-} in
	--step-clock) STEP=7 ;;
	--jail) JAILED=1 ;;
	--daemon)
		BINARY=${2-}
		[ -f "$BINARY" ] || { echo "RESULT REFUSED --daemon wants a build of homelabfs for FreeBSD"; exit 2; }
		shift
		;;
	*) break ;;
	esac
	shift
done
TOOL=${1:-$HERE/canary-watch.sh}
RUN=canary-20261224-r1
NAME=vmtest
N=0 BAD='' STEPPED=0

refuse() {
	echo "RESULT REFUSED $*"
	exit 2
}
# check NAME STATUS [DETAIL]: one line for each thing asked.
check() {
	N=$((N + 1))
	if [ "$2" = 0 ]; then
		echo "ok $1"
	else
		echo "not ok $1: ${3-}"
		BAD="$BAD $1"
	fi
}
# The watcher's own reading of a process and of the time since boot: its
# functions now, number, mono, near, shows, proc and proved, taken from its text.
own_functions() {
	awk '/^(now|number|mono|near|shows|proc|proved)\(\) \{/ {on = 1; first = 1}
		on {print}
		on && (/^}$/ || (first && /}$/)) {on = 0}
		{first = 0}' "$TOOL"
}

ask_ps() {
	proc $$
	a=$P_SINCE l=$P_LSTART
	[ "$P" = lives ] && number "$a"
	check ps-etimes-of-a-living-process $? "'$P' '$a': $(ps -o pid= -o state= -o etimes= -o lstart= -p "$$,$$" 2>&1)"
	sleep 2
	proc $$
	[ "$P" = lives ] && number "$a" && near "$a" "$P_SINCE"
	check ps-start-since-boot-stays $? "$a then $P_SINCE"
	printf '%s\n' "$l" | grep -Eq '^[A-Z][a-z]{2} +[A-Z][a-z]{2} +[0-9]{1,2} [0-9]{2}:[0-9]{2}:[0-9]{2} [0-9]{4}$'
	check ps-lstart-form $? "'$l'"
	# A PID that nothing has, up to kern.pid_max (99999): for one over it
	# FreeBSD's ps refuses the whole call ("process id too large"; the operator's
	# FreeBSD 15.1), and the watcher says "not known", never "gone".
	free=99999
	while [ -n "$(ps -o pid= -p "$free" 2>/dev/null)" ] && [ "$free" -gt 90000 ]; do free=$((free - 1)); done
	proc "$free"
	[ "$P" = gone ]
	check ps-of-no-process-is-gone $? "PID $free is '$P'"
	proc 99999999
	[ "$P" != lives ]
	check ps-of-a-pid-over-the-limit-is-not-alive $? "'$P'"
	echo "note ps for PID 99999999: '$P' ('$(ps -o pid= -p "99999999,$$" 2>&1 | head -n 1)')"
	# A zombie: its parent has become a sleep that waits for nobody.
	sh -c 'true & exec sleep 4' >/dev/null 2>&1 &
	sleep 1
	zp=$(ps -ax -o pid= -o ppid= -o state= | awk -v p=$! '$2 == p && $3 ~ /^Z/ {print $1; exit}')
	if [ -n "$zp" ]; then
		proc "$zp"
		[ "$P" = gone ]
		check ps-zombie-is-not-alive $? "PID $zp is '$P': '$(ps -o pid= -o state= -o etimes= -o lstart= -p "$zp" 2>&1)'"
	else
		check ps-zombie-is-not-alive 1 "no zombie could be made"
	fi
	wait
}

ask_time() {
	boot=$(sysctl -n kern.boottime 2>/dev/null | sed -n 's/^{ sec = \([0-9]*\),.*/\1/p')
	up=$(($(date +%s) - ${boot:-0}))
	[ -n "$boot" ] && [ "$up" -gt 0 ] && [ "$up" -lt 315360000 ]
	check kern-boottime-form $? "'$(sysctl -n kern.boottime 2>&1)'"
	[ "$(date -u -r 0 +%Y-%m-%dT%H:%M:%SZ 2>/dev/null)" = 1970-01-01T00:00:00Z ]
	check date-r-epoch $? "'$(date -u -r 0 +%Y-%m-%dT%H:%M:%SZ 2>&1)'"
	t0=$(date +%s)
	timeout 2 sleep 30
	rc=$?
	took=$(($(date +%s) - t0))
	[ "$rc" != 0 ] && [ "$took" -ge 1 ] && [ "$took" -le 5 ]
	check timeout-ends-a-command $? "status $rc after $took s"
}

ask_memory() {
	vm=$(sysctl -n vm.stats.vm.v_swappgsout vm.stats.vm.v_free_count vm.stats.vm.v_inactive_count vm.stats.vm.v_laundry_count hw.pagesize 2>&1)
	# shellcheck disable=SC2086
	set -- $vm
	ok=0
	[ $# = 5 ] || ok=1
	for v; do case $v in '' | *[!0-9]*) ok=1 ;; esac; done
	check sysctl-vm-five-numbers "$ok" "'$vm'"
	sw=$(swapinfo -k 2>&1)
	[ "$(printf '%s\n' "$sw" | awk 'NR == 1 {print $2}')" = 1K-blocks ]
	check swapinfo-header $? "'$sw'"
	sum=$(printf '%s\n' "$sw" | awk 'NR == 1 && $2 != "1K-blocks" {bad = 1}
		NR > 1 && $1 != "Total" {if ($2 !~ /^[0-9]+$/ || $3 !~ /^[0-9]+$/) bad = 1; t += $2; u += $3}
		END {if (bad || NR < 1) print "- -"; else printf "%d %d\n", t, u}')
	case $sum in *[!0-9\ ]*) ok=1 ;; *) ok=0 ;; esac
	check swapinfo-numbers "$ok" "'$sum' from '$sw'"
	echo "note swap: $sum KiB (in all, in use); devices: $(printf '%s\n' "$sw" | awk 'NR > 1 && $1 != "Total"' | wc -l | tr -d ' '); a Total line: $(printf '%s\n' "$sw" | grep -c '^Total')"
}

ask_daemon() {
	daemon -f -p "$D/d.pid" -o "$D/d.out" /bin/sh -c 'sleep 3; echo done'
	check daemon-starts $? "daemon(8) -f -p -o"
	sleep 1
	dp=$(cat "$D/d.pid" 2>/dev/null)
	pp=$(ps -o ppid= -p "${dp:-0}" 2>/dev/null | tr -d ' ')
	tty=$(ps -o tty= -p "${dp:-0}" 2>/dev/null | tr -d ' ')
	[ -n "$dp" ] && [ -n "$pp" ] && [ "$pp" != $$ ]
	check daemon-is-not-our-child $? "PID '$dp', parent '$pp', we are $$"
	case $tty in - | '?' | '??' | '') ok=0 ;; *) ok=1 ;; esac
	check daemon-has-no-terminal "$ok" "tty '$tty'"
	# As the watcher looks for the dead-man: the command line beside this shell's.
	out=$(ps -ww -o pid= -o state= -o command= -p "${dp:-0},$$" 2>&1)
	shows "$out" "$$" && printf '%s\n' "$out" | awk -v p="${dp:-0}" '$1 == p && $2 !~ /^Z/' | grep -qF -- "sleep 3; echo done"
	check ps-command-of-a-daemon $? "'$out'"
	sleep 4
	[ "$(cat "$D/d.out" 2>/dev/null)" = done ]
	check daemon-output-file $? "'$(cat "$D/d.out" 2>&1)'"
}

# ask_proof: the one ps call of the proof before a signal, as this user: six
# columns, this shell on the host (jail 0, or the jail this script runs in)
# and of this user. And the watcher's own `proved` refuses this shell, PID 1
# and a process outside the run's jail.
ask_proof() {
	row=$(ps -ww -o pid= -o ppid= -o etimes= -o jid= -o uid= -o command= -p "$$,$$" 2>&1)
	# shellcheck disable=SC2086
	set -- $row
	[ $# -ge 6 ] && [ "$1" = $$ ] && number "$2" && number "$3" && number "$4" && [ "$5" = "$(id -u)" ]
	check ps-proof-row-as-this-user $? "'$row'"
	echo "note ps -o jid of this shell, as user $(id -u): '${4-}'"
	RUNDIR=$D JAIL=canary-watch-vm-none JBIN=/bin/sh JCONFIG=$D/config.json
	proc $$
	! proved $$ "$P_SINCE" && ! proved 1 0 && ! proved "$PPID" 0
	check proved-refuses-what-is-not-the-daemon $? "this shell, PID 1 or PID $PPID was taken for a daemon"
}

# ask_jail (--jail, as root): a process in a jail of this script's own.
ask_jail() {
	VMJAIL=canary-watch-vm-$$
	jail -c name="$VMJAIL" path=/ persist >"$D/jail.out" 2>&1
	check jail-made $? "$(cat "$D/jail.out")"
	jid=$(jls -j "$VMJAIL" jid 2>/dev/null | tr -d ' ')
	mkdir -p "$D/jail/bin" "$D/jail/$NAME"
	printf '#!/bin/sh\ni=0\nwhile [ $i -lt 120 ]; do sleep 1; i=$((i + 1)); done\n' >"$D/jail/bin/homelabfs"
	chmod 755 "$D/jail/bin/homelabfs"
	RUNDIR=/ JAIL=$VMJAIL JBIN=$D/jail/bin/homelabfs JCONFIG=$D/jail/$NAME/config.json
	jexec "$VMJAIL" "$JBIN" nfs-serve --config "$JCONFIG" --disposable-validation >/dev/null 2>&1 &
	jp=$!
	"$JBIN" nfs-serve --config "$JCONFIG" --disposable-validation >/dev/null 2>&1 &
	hp=$!
	sleep 2
	row=$(ps -ww -o pid= -o ppid= -o etimes= -o jid= -o uid= -o command= -p "$jp,$$" 2>&1)
	[ -n "$jid" ] && [ "$jid" != 0 ] && [ "$(printf '%s\n' "$row" | awk -v p="$jp" '$1 == p {print $4}')" = "$jid" ]
	check ps-jid-of-a-jailed-process $? "jail '$jid': '$row'"
	as=$(su -m nobody -c "ps -ww -o pid= -o jid= -p $jp" 2>&1)
	[ "$(printf '%s\n' "$as" | awk -v p="$jp" '$1 == p {print $2}')" = "$jid" ]
	check ps-jid-of-a-jailed-process-as-nobody $? "'$as'"
	proc "$jp"
	js=$P_SINCE
	proved "$jp" "$js"
	check proved-takes-the-jailed-daemon $? "PID $jp, begun $js: '$row'"
	proc "$hp"
	! proved "$hp" "$P_SINCE"
	check proved-refuses-the-same-command-on-the-host $? "PID $hp"
	! proved "$jp" $((${js:-0} + 5)) && ! proved "$jp" ''
	check proved-refuses-another-start $? "PID $jp, begun $js"
	JCONFIG=$D/jail/other/config.json
	! proved "$jp" "$js"
	check proved-refuses-another-volume $? "PID $jp"
	kill "$hp" 2>/dev/null
	unjail
	sleep 1
	[ -z "$(ps -o pid= -p "$jp" 2>/dev/null)" ] && ! jls -j "canary-watch-vm-$$" >/dev/null 2>&1
	check jail-removed $? "PID $jp or the jail is still there"
}
# real_daemon: a jail as the lab's with the real daemon in it, for the run of
# the stage: its own network, and the link from the host's path to the root.
real_daemon() {
	VMJAIL=canary-watch-vm-$$
	J=/var/tmp/hfs-nfs7-$RUN
	NET=10.99.0 # any private net: it is on the jail's own lo0 only
	rm "$B/bin/jexec" # the system's own from here on
	sed "s|^JAIL=hfsnfs7\$|JAIL=$VMJAIL|" "$R/bin/canary-watch.sh" >"$B/w.sh" && grep -q "^JAIL=$VMJAIL\$" "$B/w.sh" && cp "$B/w.sh" "$R/bin/canary-watch.sh" || return 1
	mkdir -p "$R/var/tmp" && ln -s ../.. "$R$J" && cp "$BINARY" "$R/bin/homelabfs" && chmod 755 "$R/bin/homelabfs" && chmod 700 "$R/$NAME" || return 1
	jail -c name="$VMJAIL" path="$R" vnet persist && ifconfig -j "$VMJAIL" lo0 inet "$NET.1/32" up || return 1
	node=$(jexec "$VMJAIL" "$J/bin/homelabfs" node-init --control "/$NAME/control" | sed -n 's/.*"node_id": *"\([^"]*\)".*/\1/p')
	[ -n "$node" ] || return 1
	(umask 077 && printf '{"format_version":1,"node_id":"%s","volume_id":"%s","control_dir":"/%s/control","volume_dir":"/%s/volume","mountpoint":"/%s/fuse-unused","nfs_listen":"%s.1:32049","nfs_client":"%s.2","nfs_logical_bytes":67108864,"metrics":true}\n' \
		"$node" "$(uuidgen | tr 'A-F' 'a-f')" "$NAME" "$NAME" "$NAME" "$NET" "$NET" >"$R/$NAME/config.json")
	jexec "$VMJAIL" "$J/bin/homelabfs" volume-init --config "$J/$NAME/config.json" --disposable-validation || return 1
	jexec "$VMJAIL" "$J/bin/homelabfs" nfs-serve --config "$J/$NAME/config.json" --disposable-validation >"$B/served.out" 2>"$B/served.err" &
	i=0
	while ! grep -q '^{"profile"' "$B/served.out"; do
		[ "$i" -lt 60 ] || return 1
		i=$((i + 1))
		sleep 1
	done
}
# ask_daemon_use (--daemon, as root): the history's use, from the real daemon in
# the real jail, as the smoke and the watcher read it.
ask_daemon_use() {
	stage "$D/real" canary-20261224-r4
	check real-stage $? "a watcher's copy in $D/real"
	real_daemon >"$B/daemon.out" 2>&1
	check real-daemon-serves-in-a-jail-as-the-labs $? "$(cat "$B/daemon.out" "$B/served.err" 2>&1 | tail -n 5)"
	out=$(jexec "$VMJAIL" "$J/bin/homelabfs" metrics --config "$J/$NAME/config.json" --textfile "$J/watcher/metrics" 2>&1)
	[ $? != 0 ] && [ "${out#*path component is not a real directory: "$J"}" != "$out" ]
	check real-metrics-refuses-the-link $? "'$out'"
	sed -n "/^T_USE='/,/'\$/p" "$HERE/canary-loadsteps.sh" | sed "1s/^T_USE='//; \$s/'\$//; s/LIST/$VMJAIL/; s/RUN/$RUN/g; s|/canary/config|/$NAME/config|; s|\$PWD|/var/tmp|" >"$B/use.sh"
	out=$(cd "$B/root/var/tmp" && /bin/sh "$B/use.sh" 2>&1)
	printf '%s\n' "$out" | grep -Eq '^USE [0-9]+$' && [ "$(printf '%s\n' "$out" | tail -n 1)" = '== end' ] && [ ! -e "$R/use" ]
	check real-use-as-the-smoke-reads-it $? "'$out'"
	watch start --dataset zroot/vmtest --end $(($(date +%s) + 600)) --apply >"$B/start.out" 2>&1
	sleep 8
	[ "$(count "$W/minutes.jsonl")" -ge 2 ] && ! grep -Evq '"history_operations":[0-9]+,' "$W/minutes.jsonl" && ! grep -q 'use is not known' "$W/watcher.log"
	check real-use-in-every-line-of-the-watcher $? "$(tail -n 1 "$W/minutes.jsonl" 2>&1); $(tail -n 3 "$W/watcher.log" 2>&1)"
	unstage "$D/real"
	unjail
	! jls -j "canary-watch-vm-$$" >/dev/null 2>&1
	check real-jail-removed $? "the jail is still there"
}
# unjail: the jail of this script, if it made one, with what runs in it.
unjail() {
	[ -n "$VMJAIL" ] || return 0
	jail -r "$VMJAIL" >/dev/null 2>&1
	VMJAIL=''
}

# stage B RUN: the watcher with looks of 1 s and lines every 3 s, rooted in B,
# and fakes of what a VM does not have: nfs7-serve.sh with its dead-man (a
# shell that waits), the daemon (a sleep), jexec and zfs.
stage() {
	B=$1 RUN=$2
	R=$B/root/var/tmp/hfs-nfs7-$RUN
	W=$R/watcher
	mkdir -p "$R/bin" "$R/$NAME" "$B/bin" "$B/fake" || return 1
	sed "s|^ROOT=\$|ROOT=$B/root|; s|^TICK_S=10 |TICK_S=1 |; s|^MINUTE_S=60 |MINUTE_S=3 |" "$TOOL" >"$R/bin/canary-watch.sh"
	grep -q "^ROOT=$B/root\$" "$R/bin/canary-watch.sh" && grep -q '^TICK_S=1 ' "$R/bin/canary-watch.sh" || return 1
	sleep 600 &
	echo $! >"$B/fake/pid"
	echo 102400 >"$B/fake/rss"
	cat >"$R/bin/nfs7-serve.sh" <<EOF
#!/bin/sh
case \$1 in
status)
	echo "VOLUME x"
	echo "LIFETIME life-1 MODE run"
	echo "ALIVE yes PID \$(cat "$B/fake/pid")"
	echo "RSS \$(cat "$B/fake/rss")"
	echo 'READY {"profile":"disposable-validation","fail_for_good":true}'
	echo 'NFSSTATUS {"enabled":true,"serving":true,"domain_closed":false}' ;;
heartbeat) date +%s >>"$B/fake/beats"; date +%s >"$R/$NAME/heartbeat" ;;
fail) date +%s >>"$B/fake/fails"; [ ! -e "$B/fake/fail-refused" ] || exit 2 ;;
deadman) i=0; while [ ! -e "$B/fake/done" ] && [ \$i -lt 900 ]; do sleep 1; i=\$((i + 1)); done ;;
esac
EOF
	cat >"$B/bin/jexec" <<EOF
#!/bin/sh
for a; do last=\$a; done
echo 'homelabfs_history_use{limit="operations",volume="v"} 2500' >"$R\$last/vm.prom"
EOF
	printf '#!/bin/sh\necho 1073741824\n' >"$B/bin/zfs"
	chmod 755 "$B/bin/jexec" "$B/bin/zfs"
	/bin/sh "$R/bin/nfs7-serve.sh" deadman --run "$RUN" --name "$NAME" --apply &
	echo $! >"$R/$NAME/deadman.pid"
}
# unstage B: the fakes of B end, and a watcher that still runs there.
unstage() {
	[ -d "$1/fake" ] || return 0
	: >"$1/fake/done"
	for w in "$1"/root/var/tmp/hfs-nfs7-*/watcher; do [ ! -d "$w" ] || : >"$w/stop"; done
	kill "$(cat "$1/fake/pid" 2>/dev/null)" 2>/dev/null
}
# leave: whatever ends this script, the clock is stepped back and nothing of it runs on.
leave() {
	step_back >/dev/null
	unjail
	unstage "$D"
	unstage "$D/step"
	unstage "$D/alone"
	unstage "$D/real"
}

watch() { PATH=$B/bin:$PATH /bin/sh "$R/bin/canary-watch.sh" "$@" --run "$RUN" --name "$NAME"; }
count() { wc -l <"$1" 2>/dev/null | tr -d ' '; }

ask_watcher() {
	stage "$D" canary-20261224-r1
	check stage $? "the watcher's copy in $D"
	watch start --dataset zroot/vmtest --end $(($(date +%s) + 600)) --apply >"$D/start.out" 2>&1
	check watcher-starts $? "$(cat "$D/start.out")"
	watch start --dataset zroot/vmtest --apply >"$D/second.out" 2>&1
	[ $? = 2 ] && grep -q 'a watcher of .* runs' "$D/second.out"
	check second-watcher-refused $? "$(cat "$D/second.out")"
	sleep 8
	beats=$(count "$D/fake/beats")
	[ "${beats:-0}" -ge 4 ] && [ ! -e "$D/fake/fails" ]
	check heartbeats-in-8-s $? "${beats:-0} heartbeats; $(cat "$W/watcher.log" 2>&1 | tail -n 3)"
	lines=$(count "$W/minutes.jsonl")
	[ "${lines:-0}" -ge 2 ] && ! grep -q null "$W/minutes.jsonl" && ! grep -vq '"heartbeat":true' "$W/minutes.jsonl"
	check minutes-without-null $? "$(tail -n 2 "$W/minutes.jsonl" 2>&1)"
	echo 614400 >"$D/fake/rss"
	sleep 4
	[ "$(count "$D/fake/fails")" = 1 ] && grep -q ' memory 629145600 bytes' "$W/ended"
	check a-limit-ends-the-volume-once $? "fails: $(cat "$D/fake/fails" 2>&1); ended: $(cat "$W/ended" 2>&1)"
	sleep 2
	watch status >"$D/status.out" 2>&1
	grep -q '^WATCHER no$' "$D/status.out"
	check watcher-gone-after-the-end $? "$(head -n 1 "$D/status.out")"
	watch finish --apply >"$D/finish.out" 2>&1 && tail -n 1 "$W/minutes.jsonl" | grep -q "^{\"end\":\".*\",\"minutes\":[0-9]*,\"run\":\"$RUN\"}\$"
	check end-line $? "$(cat "$D/finish.out"); $(tail -n 1 "$W/minutes.jsonl" 2>&1)"
	unstage "$D"
}

# ask_no_signal: nfs7-serve.sh cannot end the volume, so the watcher is at its
# own signal. Its daemon here is a sleep on the host, in no jail of the run:
# it must get no signal, and the watcher must say so and leave with status 1.
ask_no_signal() {
	stage "$D/alone" canary-20261224-r3
	check alone-stage $? "a third watcher's copy in $D/alone"
	sed "s|^END_TRIES=12 |END_TRIES=3 |; s|^FAIL_S=60 |FAIL_S=5 |" "$R/bin/canary-watch.sh" >"$B/w.sh" && cp "$B/w.sh" "$R/bin/canary-watch.sh"
	: >"$B/fake/fail-refused"
	watch start --dataset zroot/vmtest --end $(($(date +%s) + 600)) --apply >"$B/start.out" 2>&1
	sleep 3
	echo 614400 >"$B/fake/rss"
	sleep 8
	[ -n "$(ps -o pid= -p "$(cat "$B/fake/pid")" 2>/dev/null)" ] && [ -s "$W/not-ended" ] && grep -q 'no signal: PID .* is not proved' "$W/watcher.log"
	check no-signal-to-a-process-outside-the-jail $? "not-ended: $(cat "$W/not-ended" 2>&1); $(tail -n 4 "$W/watcher.log" 2>&1)"
	unstage "$D/alone"
}

# --- the step of the clock (--step-clock, as root) ---------------------------

boot() { sysctl -n kern.boottime 2>/dev/null | sed -n 's/^{ sec = \([0-9]*\),.*/\1/p'; }
# step_clock BY: at the edge of a second, so that a step forward and one back
# leave the clock where it was. SET_AT, SET_UP: the clock and the time since
# boot right after it.
step_clock() {
	s=$(date +%s)
	while [ "$(date +%s)" = "$s" ]; do :; done
	date "$(date -r $((s + 1 + $1)) +%Y%m%d%H%M.%S)" >/dev/null || return 1
	STEPPED=$((STEPPED + $1))
	SET_AT=$(date +%s) SET_UP=$(mono)
}
# step_back: undo what is left of the steps, unless something else has set the
# clock since (then the clock is not where this script put it, and it stays).
step_back() {
	[ "$STEPPED" != 0 ] || return 0
	off=$(($(date +%s) - SET_AT - ($(mono) - SET_UP)))
	if [ "${off#-}" -gt 2 ]; then
		echo "note the clock was set by something else meanwhile ($off s): it is left alone; this script's own steps sum to $STEPPED s"
		STEPPED=0
		return 1
	fi
	step_clock "-$STEPPED"
}

ask_step() {
	stage "$D/step" canary-20261224-r2
	check step-stage $? "a second watcher's copy in $D/step"
	watch start --dataset zroot/vmtest --end $(($(date +%s) + 600)) --apply >"$B/start.out" 2>&1
	check step-watcher-starts $? "$(cat "$B/start.out")"
	sleep 4
	dp=$(cat "$B/fake/pid")
	proc "$dp"
	s0=$P_SINCE l0=$P_LSTART b0=$(boot) beats0=$(count "$B/fake/beats")
	step_clock "$STEP"
	check step-forward-is-set $? "date could not set the clock"
	sleep 5
	proc "$dp"
	s1=$P_SINCE l1=$P_LSTART b1=$(boot)
	d=$((${b1:-0} - ${b0:-0}))
	[ "$d" -ge $((STEP - 1)) ] && [ "$d" -le $((STEP + 1)) ]
	check step-moves-kern-boottime $? "from '$b0' to '$b1'"
	echo "note ps -o lstart of a living process: '$l0' before the step forward, '$l1' after: $([ "$l0" = "$l1" ] && echo "it did not move" || echo "it moved")"
	number "$s0" && number "$s1" && near "$s0" "$s1"
	check step-leaves-the-start-since-boot $? "'$s0' before, '$s1' after"
	[ "$(count "$B/fake/beats")" -ge $((${beats0:-0} + 3)) ] && [ ! -e "$B/fake/fails" ] && [ ! -e "$W/ended" ] && grep -q 'the clock jumped by [6-8] s' "$W/watcher.log"
	check watcher-runs-through-a-step-forward $? "$(cat "$W/ended" 2>&1 | head -n 1); $(tail -n 3 "$W/watcher.log" 2>&1)"
	watch start --dataset zroot/vmtest --apply >"$B/second.out" 2>&1
	[ $? = 2 ] && grep -q 'a watcher of .* runs' "$B/second.out"
	check lock-of-a-living-watcher-after-a-step $? "$(cat "$B/second.out")"
	step_back
	check step-back-is-set $? "the clock is not where it was: look at it"
	sleep 5
	grep -q 'set back' "$W/ended" 2>/dev/null && [ "$(count "$B/fake/fails")" = 1 ]
	check watcher-ends-with-the-signal-on-a-step-back $? "ended: $(cat "$W/ended" 2>&1); fails: $(cat "$B/fake/fails" 2>&1); $(tail -n 3 "$W/watcher.log" 2>&1)"
	unstage "$D/step"
}

[ "$(uname -s)" = FreeBSD ] || refuse "this asks a real FreeBSD; here is $(uname -s)"
[ -z "$(ls /dev/vmm 2>/dev/null)" ] || refuse "this host runs bhyve guests: use a VM of your own, never f3"
! jls -j hfsnfs7 >/dev/null 2>&1 || refuse "the lab's jail hfsnfs7 is here: use a VM of your own, never f3"
[ -f "$TOOL" ] || refuse "no $TOOL"
[ "$STEP" = 0 ] || [ "$(id -u)" = 0 ] || refuse "--step-clock sets the clock: as root only"
[ "$JAILED" = 0 ] || [ "$(id -u)" = 0 ] || refuse "--jail makes a jail: as root only"
eval "$(grep '^SAME_S=[0-9]* ' "$TOOL")"
eval "$(own_functions)"
[ -n "${SAME_S-}" ] || refuse "$TOOL has no SAME_S"
for f in now number mono near shows proc proved; do
	command -v "$f" >/dev/null 2>&1 || refuse "$TOOL has no function $f"
done
[ -z "$BINARY" ] || [ "$(id -u)" = 0 ] || refuse "--daemon makes a jail: as root only"
D=$(mktemp -d /var/tmp/canary-watch-vm.XXXXXX) || refuse "no directory below /var/tmp"
trap leave EXIT
trap 'exit 1' INT TERM HUP
echo "FreeBSD $(uname -r), files in $D (left there)"
/bin/sh -n "$TOOL"
check sh-reads-the-script $? "/bin/sh -n"
ask_ps
ask_time
ask_memory
ask_daemon
ask_proof
ask_watcher
ask_no_signal
[ "$JAILED" = 0 ] || ask_jail
[ -z "$BINARY" ] || ask_daemon_use
[ "$STEP" = 0 ] || ask_step
if [ -z "$BAD" ]; then
	echo "RESULT PASS $N checks"
	exit 0
fi
# shellcheck disable=SC2086
set -- $BAD
echo "RESULT FAIL $# of $N:$BAD"
exit 1
