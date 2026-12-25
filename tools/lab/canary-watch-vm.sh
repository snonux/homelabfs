#!/bin/sh
# canary-watch-vm.sh (task vk5, CN7): what only a real FreeBSD can show about
# canary-watch.sh. For a FreeBSD VM of one's own, never for f3: it refuses a
# host with a bhyve guest or with the lab's jail. One call, as root or not:
#     sh canary-watch-vm.sh [path/to/canary-watch.sh]
# It asks the system's own ps, sysctl, swapinfo, timeout, date and daemon(8)
# what the tests could only assume, then runs the watcher itself for half a
# minute against a fake of nfs7-serve.sh, jexec and zfs, with looks of 1 s.
# It writes only into a new directory below /var/tmp, which it leaves there,
# changes no setting, and sends no signal but to processes it started itself
# (the watcher's "fail" goes to the fake). The last line is
#     RESULT PASS n checks        or        RESULT FAIL k of n: names
# Exit status: 0 PASS, 1 FAIL, 2 refused.
# docs/design/Canary-plan/06-watcher.md, "What only a real FreeBSD can show".
set -u

HERE=$(cd "$(dirname "$0")" && pwd)
TOOL=${1:-$HERE/canary-watch.sh}
RUN=canary-20261224-r1
NAME=vmtest
N=0 BAD=''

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
# lstart PID: as canary-watch.sh reads it.
lstart() { ps -o state= -o lstart= -p "$1" 2>/dev/null | tr -s ' ' | sed -n 's/^ //; s/ $//; /^Z/d; s/^[^ ]* //p'; }

ask_ps() {
	a=$(lstart $$) b=$(lstart $$)
	[ -n "$a" ] && [ "$a" = "$b" ] && [ "$(printf '%s\n' "$a" | wc -l | tr -d ' ')" = 1 ]
	check ps-lstart-of-a-living-process $? "'$a' then '$b'"
	printf '%s\n' "$a" | grep -Eq '^[A-Z][a-z]{2} [A-Z][a-z]{2} [0-9]{1,2} [0-9]{2}:[0-9]{2}:[0-9]{2} [0-9]{4}$'
	check ps-lstart-form $? "'$a'"
	[ -z "$(lstart 99999999)" ]
	check ps-of-no-process-is-empty $? "'$(lstart 99999999)'"
	# A zombie: its parent has become a sleep that waits for nobody.
	sh -c 'true & exec sleep 4' >/dev/null 2>&1 &
	sleep 1
	zp=$(ps -ax -o pid= -o ppid= -o state= | awk -v p=$! '$2 == p && $3 ~ /^Z/ {print $1; exit}')
	if [ -n "$zp" ]; then
		[ -z "$(lstart "$zp")" ]
		check ps-zombie-is-not-alive $? "PID $zp: '$(ps -o state= -o lstart= -p "$zp" 2>&1)'"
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
	sleep 4
	[ "$(cat "$D/d.out" 2>/dev/null)" = done ]
	check daemon-output-file $? "'$(cat "$D/d.out" 2>&1)'"
}

# stage: the watcher with looks of 1 s and lines every 3 s, rooted in $D, and
# fakes of the three things a VM does not have.
stage() {
	R=$D/root/var/tmp/hfs-nfs7-$RUN
	W=$R/watcher
	mkdir -p "$R/bin" "$R/$NAME" "$D/bin" "$D/fake" || return 1
	sed "s|^ROOT=\$|ROOT=$D/root|; s|^TICK_S=10 |TICK_S=1 |; s|^MINUTE_S=60 |MINUTE_S=3 |" "$TOOL" >"$R/bin/canary-watch.sh"
	grep -q "^ROOT=$D/root\$" "$R/bin/canary-watch.sh" && grep -q '^TICK_S=1 ' "$R/bin/canary-watch.sh" || return 1
	sleep 600 &
	echo $! >"$D/fake/pid"
	echo 102400 >"$D/fake/rss"
	cat >"$R/bin/nfs7-serve.sh" <<EOF
#!/bin/sh
case \$1 in
status)
	echo "VOLUME x"
	echo "LIFETIME life-1 MODE run"
	echo "ALIVE yes PID \$(cat "$D/fake/pid")"
	echo "RSS \$(cat "$D/fake/rss")"
	echo 'NFSSTATUS {"enabled":true,"serving":true,"domain_closed":false}' ;;
heartbeat) date +%s >>"$D/fake/beats" ;;
fail) date +%s >>"$D/fake/fails" ;;
esac
EOF
	cat >"$D/bin/jexec" <<EOF
#!/bin/sh
for a; do last=\$a; done
echo 'homelabfs_history_use{limit="operations",volume="v"} 2500' >"$D/root\$last/vm.prom"
EOF
	printf '#!/bin/sh\necho 1073741824\n' >"$D/bin/zfs"
	chmod 755 "$D/bin/jexec" "$D/bin/zfs"
}

watch() { PATH=$D/bin:$PATH /bin/sh "$R/bin/canary-watch.sh" "$@" --run "$RUN" --name "$NAME"; }

ask_watcher() {
	stage
	check stage $? "the watcher's copy in $D"
	watch start --dataset zroot/vmtest --end $(($(date +%s) + 600)) --apply >"$D/start.out" 2>&1
	check watcher-starts $? "$(cat "$D/start.out")"
	watch start --dataset zroot/vmtest --apply >"$D/second.out" 2>&1
	[ $? = 2 ] && grep -q 'a watcher of .* runs' "$D/second.out"
	check second-watcher-refused $? "$(cat "$D/second.out")"
	sleep 8
	beats=$(wc -l <"$D/fake/beats" 2>/dev/null | tr -d ' ')
	[ "${beats:-0}" -ge 4 ] && [ ! -e "$D/fake/fails" ]
	check heartbeats-in-8-s $? "${beats:-0} heartbeats; $(cat "$W/watcher.log" 2>&1 | tail -n 3)"
	lines=$(wc -l <"$W/minutes.jsonl" 2>/dev/null | tr -d ' ')
	[ "${lines:-0}" -ge 2 ] && ! grep -q null "$W/minutes.jsonl" && ! grep -vq '"heartbeat":true' "$W/minutes.jsonl"
	check minutes-without-null $? "$(tail -n 2 "$W/minutes.jsonl" 2>&1)"
	echo 614400 >"$D/fake/rss"
	sleep 4
	[ "$(wc -l <"$D/fake/fails" 2>/dev/null | tr -d ' ')" = 1 ] && grep -q ' memory 629145600 bytes' "$W/ended"
	check a-limit-ends-the-volume-once $? "fails: $(cat "$D/fake/fails" 2>&1); ended: $(cat "$W/ended" 2>&1)"
	sleep 2
	watch status >"$D/status.out" 2>&1
	grep -q '^WATCHER no$' "$D/status.out"
	check watcher-gone-after-the-end $? "$(head -n 1 "$D/status.out")"
	watch finish --apply >"$D/finish.out" 2>&1 && tail -n 1 "$W/minutes.jsonl" | grep -q "^{\"end\":\".*\",\"minutes\":[0-9]*,\"run\":\"$RUN\"}\$"
	check end-line $? "$(cat "$D/finish.out"); $(tail -n 1 "$W/minutes.jsonl" 2>&1)"
	kill "$(cat "$D/fake/pid")" 2>/dev/null
}

[ "$(uname -s)" = FreeBSD ] || refuse "this asks a real FreeBSD; here is $(uname -s)"
[ -z "$(ls /dev/vmm 2>/dev/null)" ] || refuse "this host runs bhyve guests: use a VM of your own, never f3"
! jls -j hfsnfs7 >/dev/null 2>&1 || refuse "the lab's jail hfsnfs7 is here: use a VM of your own, never f3"
[ -f "$TOOL" ] || refuse "no $TOOL"
D=$(mktemp -d /var/tmp/canary-watch-vm.XXXXXX) || refuse "no directory below /var/tmp"
echo "FreeBSD $(uname -r), files in $D (left there)"
/bin/sh -n "$TOOL"
check sh-reads-the-script $? "/bin/sh -n"
ask_ps
ask_time
ask_memory
ask_daemon
ask_watcher
if [ -z "$BAD" ]; then
	echo "RESULT PASS $N checks"
	exit 0
fi
# shellcheck disable=SC2086
set -- $BAD
echo "RESULT FAIL $# of $N:$BAD"
exit 1
