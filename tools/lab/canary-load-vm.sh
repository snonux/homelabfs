#!/bin/bash
# canary-load-vm.sh (CN5): what only a stock Rocky 9.9 with SELinux and a real
# systemd can show about canary-load.sh and its unit: that the unit starts from
# a call on stdin and outlives it, what systemd was told, the stop within a
# round, both ends without a driver, the namespace of the real holder, a command
# on a mount whose server is gone, the mark in the real kernel log.
#
# For a Rocky VM of one's own, never for the lab's: it refuses a host with
# anything that has the lab's names or its address. One call, as root, about 5 to 8
# minutes, from a checkout (it needs nfs7-client.sh, nfs7-client.py,
# canary-client.py beside it, and the package nfs-utils):
#     bash canary-load-vm.sh [path/to/canary-load.sh]
# It makes the interface hfsvm0 with 172.31.254.1/32, exports one directory of
# /var/tmp to that address by the VM's own NFS server, mounts it in the holder's
# namespace, and takes all of it away again. If nfs-server did not run before, it
# is stopped. The run's directory and the export's below /var/tmp stay. No
# setting is changed. Its only signals: SIGSTOP to its own workload, once.
# The last line is
#     RESULT PASS n checks   or   RESULT FAIL of n: names   or   RESULT REFUSED why
# Exit status: 0 PASS, 1 FAIL, 2 refused.
# docs/design/Canary-plan/08-load.md, "What only a real host can show".
set -u

HERE=$(cd "$(dirname "$0")" && pwd)
TOOL=${1:-$HERE/canary-load.sh}
SERVER=172.31.254.1
RUN=canary-20990101-r$(($$ % 900 + 100))
DIR=/var/tmp/hfs-nfs7-$RUN
VOL=/var/tmp/hfsvm-export-$RUN
UNIT=hfs-$RUN.service
N=0 OUT='' RC=0 END='RESULT FAIL cut off' BAD='' LINK='' NFSD='' EXPORTED='' HELD='' T0=''

refuse() { END="RESULT REFUSED $*"; exit 2; }
check() { # NAME STATUS [MORE]
	N=$((N + 1))
	if [ "$2" = 0 ]; then echo "ok $1"; else echo "NOT ok $1: ${3-}"; BAD="$BAD $1;"; fi
}
want() { # NAME COMMAND...: in this shell, so that OUT is its last answer
	local w=$1
	shift
	"$@"
	check "$w" "$?" "$(tail -n 4 <<<"$OUT")"
}
# call SED ACTION ARGS...: the tool on stdin, as the driver sends it; SED may shorten its times.
call() {
	local s=$1 a=$2
	shift 2
	OUT=$(sed "$s" "$TOOL" | timeout 200 bash -s -- "$a" --run "$RUN" "$@" 2>&1)
	RC=$?
}
done_now() { call '' "$@" && [ "$RC" = 0 ]; }
status_of() { call '' status; sed -n "s/^$1 //p" <<<"$OUT"; }
client() { OUT=$(bash -s -- "$1" --run "$RUN" "${@:2}" <"$HERE/nfs7-client.sh" 2>&1); }
prop() { systemctl show -p "$1" --value "$UNIT"; }
until_is() { # SECONDS WHAT WORD: a field of status becomes WORD (or, with N+, at least N)
	local t=0 v
	while [ "$t" -lt "$1" ]; do
		v=$(status_of "$2")
		v=${v%% *}
		case $3 in *+) [ "${v:-0}" -ge "${3%+}" ] && return 0 ;; *) [ "$v" = "$3" ] && return 0 ;; esac
		sleep 1
		t=$((t + 1))
	done
	return 1
}
start() { # SED HOW SECONDS
	call "$1" start "$2" --pace 6 --max-seconds "$3" --py-sha "$(sum "$HERE/canary-client.py")" --apply
	[ "$RC" = 0 ]
}
sum() { sha256sum "$1" | cut -d' ' -f1; }

# A stop of nfs-server takes every export that is not in /etc/exports away.
server_up() { systemctl start nfs-server && exportfs -o rw,no_root_squash,insecure,fsid=7791 "$SERVER:$VOL"; }

# held: the holder of the namespace runs; the mount lives in its namespace only.
held() { client status; grep -Eq '^HOLDER [0-9]+$' <<<"$OUT"; }

undo() {
	if [ -n "$HELD" ] && held; then
		[ -z "$EXPORTED" ] || server_up # else the unmount below could not end
		call '' stop --apply
		client umount --mnt a --apply
		client ns-down --apply
		! held || echo "LEFT: the holder of $DIR, with its mount if it has one; look before the VM is used again"
	fi
	[ -z "$EXPORTED" ] || exportfs -u "$SERVER:$VOL"
	[ -z "$NFSD" ] || systemctl stop nfs-server
	[ -z "$LINK" ] || ip link del hfsvm0
}
finish() {
	undo
	echo "$END"
}

no_lab_here() {
	[ "$(id -u)" = 0 ] || refuse 'root is needed'
	grep -q '^PLATFORM_ID="platform:el9"' /etc/os-release || refuse 'this is no Rocky 9'
	[ "$(getenforce)" = Enforcing ] || refuse 'SELinux is not enforcing: this would show nothing'
	systemd-detect-virt -q --vm || refuse 'this is no virtual machine'
	command -v exportfs mount.nfs4 >/dev/null || refuse 'nfs-utils is not installed'
	[ -r /var/log/audit/audit.log ] || refuse 'no /var/log/audit/audit.log: denials could not be seen'
	[ -z "$(find /var/tmp -maxdepth 1 -name 'hfs-nfs7-*')" ] || refuse 'a run of the lab was here (/var/tmp/hfs-nfs7-*)'
	[ -z "$(systemctl list-units --all --no-legend --plain 'hfs-*')" ] || refuse 'a unit hfs-* is here'
	! ip -o addr | grep -q '172\.31\.254\.' || refuse "the lab's address is in use here"
	! nft list tables 2>/dev/null | grep -q hfs || refuse "the lab's nftables table is here"
	# No etab: this host never exported anything, and exportfs would complain about the file.
	[ ! -e /var/lib/nfs/etab ] || [ -z "$(exportfs)" ] || refuse 'this host exports something already'
	for f in nfs7-client.sh nfs7-client.py canary-client.py; do [ -f "$HERE/$f" ] || refuse "$f is not beside this script"; done
}

make() {
	T0=$(date +%s)
	(umask 077 && mkdir -p "$DIR/bin" "$VOL") && cp "$HERE/nfs7-client.py" "$HERE/canary-client.py" "$DIR/bin/" || refuse 'no directory'
	ip link add hfsvm0 type dummy && LINK=1 && ip addr add "$SERVER/32" dev hfsvm0 && ip link set hfsvm0 up || refuse 'no interface'
	systemctl -q is-active nfs-server || NFSD=1
	server_up && EXPORTED=1 || refuse 'the NFS server does not start'
	HELD=1
	client ns-up --py-sha "$(sum "$HERE/nfs7-client.py")" --apply || refuse "no holder: $OUT"
	mkdir -p "$DIR/mnt-a"
	nsenter --target "$(cat "$DIR/holder.pid")" --mount -- timeout 60 mount -t nfs4 -o vers=4.2,hard,timeo=50 "$SERVER:$VOL" "$DIR/mnt-a" || refuse 'no mount'
	# A server that just began may let a client wait for 90 s (its grace time).
	nsenter --target "$(cat "$DIR/holder.pid")" --mount -- timeout -k 5 150 dd if=/dev/zero of="$DIR/mnt-a/begin" bs=1 count=1 status=none || refuse 'the mount takes no file'
}

told() { # what systemd was told: 600 s more than the 600 of the start, and 15 minutes for the end
	OUT="$(prop RuntimeMaxUSec) $(prop TimeoutStopUSec) $(prop Transient)"
	[ "$OUT" = '20min 15min yes' ]
}
label() {
	OUT=$(ps -o label= -o args= -p "$(prop MainPID)")
	echo "the unit's process: $OUT"
	[[ $OUT == *canary-client.py* ]]
}
own_group() { OUT=$(prop ControlGroup) && [[ $OUT == /system.slice/$UNIT ]]; }
refused() { [ "$RC" = 2 ]; }

unit() {
	want 'the start is a dry run without --apply' done_now start --first --pace 6 --max-seconds 600 --py-sha "$(sum "$HERE/canary-client.py")"
	want 'and nothing runs then' until_is 2 UNIT inactive
	want 'the unit starts under SELinux' start '' --first 600
	want 'the call is over and the unit runs in systemd, not in the login' own_group
	want 'systemd holds its limits, and no unit file' told
	want 'its main process is the client' label
	want 'three rounds' until_is 60 ENDED 3+
	start '' --first 600
	check 'a second start is refused' "$(refused; echo $?)" "$OUT"
	want 'the check beside it' done_now check
	until_is 30 OPEN yes || true # a round is short here: the stop may also come between two
	want 'the stop, after its round' done_now stop --apply
	want 'no round is cut' until_is 2 OPEN no
	want 'the client says why it ended' grep -q '^RESULT .*SIGTERM' "$DIR/workload/paced-01.out"
	want 'the stopped unit is gone' until_is 5 UNIT inactive
}

ends_alone() {
	want 'the second lifetime' start '' --resume 15
	want 'it ends by its own seconds, with nobody there' until_is 60 UNIT inactive
	want 'the third lifetime' start 's/^OVER_S=600 /OVER_S=1 /; s/^UNIT_STOP_S=900 /UNIT_STOP_S=5 /' --resume 15
	kill -STOP "$(prop MainPID)" # a client that cannot act any more
	want 'systemd ends one that hangs' until_is 60 UNIT inactive
	want 'the last check' done_now check
	want 'its verdict is pass' grep -q '^RESULT .*"verdict": "pass"' <<<"$OUT"
}

server_gone() {
	local t
	systemctl stop nfs-server
	t=$(date +%s)
	call '' smoke --tool nfs7-client.py --py-sha "$(sum "$HERE/nfs7-client.py")" --seconds 10 --apply -- basic --dir @a
	t=$(($(date +%s) - t))
	check "a command on a dead mount is ended after 10 s (it was $t s, status $RC)" "$([ "$t" -ge 9 ] && [ "$t" -le 30 ] && [ "$RC" != 0 ]; echo $?)" "$OUT"
	server_up
	want 'the mount goes on when the server is back' done_now check
}

one_mark() { [ "$(grep -Ec "^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9:]{8}(\+0000|\+00:00) [^ ]+ (kernel|unknown): hfs-canary-mark $RUN watch\$" <<<"$OUT")" = 1 ]; }
kernel() {
	want 'the mark' done_now mark --step watch --apply
	want 'the mark again: there already' done_now mark --step watch --apply
	want 'the kernel log is read' done_now kernlog --since "$((T0 - 2))"
	want 'one mark, in the form of the evaluator' one_mark
	check 'its last line' "$([ "$(tail -n 1 <<<"$OUT")" = END ]; echo $?)" "$OUT"
}

# denied: SELinux denials since the begin that name what this run started.
denied() {
	OUT=$(awk -v t="$T0" '/avc: +denied/ {split($0, a, /audit\(|\./); if (a[2] >= t) print}' /var/log/audit/audit.log | grep -E 'canary|python|nsenter|hfs|systemd-inhibit' || true)
	[ -z "$OUT" ]
}

trap finish EXIT
trap 'exit 1' INT TERM HUP
no_lab_here
make
unit
ends_alone
server_gone
kernel
want 'SELinux denied nothing of it' denied
want 'the unmount' client umount --mnt a --apply
want 'the end of the namespace' client ns-down --apply
[ -z "$BAD" ] || { END="RESULT FAIL of $N:$BAD"; exit 1; }
END="RESULT PASS $N checks"
