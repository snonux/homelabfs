#!/bin/sh
# canary-fail-vm.sh (task wk5, CN8): what only a real FreeBSD can show about
# canary-fail.sh: ifconfig's own words, daemon(8), ps, jls, and that a guard
# without its caller sets the link up again. For a FreeBSD VM of one's own,
# never for f3: it refuses a host with a bhyve guest or with anything that has
# the lab's names. One call, as root, about 4 minutes:
#     sh canary-fail-vm.sh [path/to/canary-fail.sh]
# It makes the bridge vm-hfsnfs, the pair hfsnfs7h/hfsnfs7j and the jail
# hfsnfs7 (path: the played run's directory), as nfs7-jail.sh names them, with
# addresses of 192.0.2.0/30, and takes them away again. The run's directory
# below /var/tmp stays. No setting is changed; no signal is sent.
# The last line is
#     RESULT PASS n checks        or        RESULT FAIL of n: names
# Exit status: 0 PASS, 1 FAIL, 2 refused.
# docs/design/Canary-plan/07-failures.md, "What only a real host can show".
set -u

TOOL=${1:-$(cd "$(dirname "$0")" && pwd)/canary-fail.sh}
RUN=canary-20990101-r$(($$ % 900 + 100))
DIR=/var/tmp/hfs-nfs7-$RUN
KEEP=/var/tmp/hfs-nfs7-keep/$RUN
N=0 OUT='' RC=0 BAD='' BR='' PAIR='' JAILED=''

refuse() { echo "RESULT REFUSED $*"; exit 2; }
check() {
	N=$((N + 1))
	if [ "$2" = 0 ]; then echo "ok $1"; else echo "NOT ok $1 ${3-}"; BAD="$BAD $1;"; fi
}
call() {
	a=$1
	shift
	OUT=$(/bin/sh -s -- "$a" --run "$RUN" "$@" <"$TOOL" 2>&1)
	RC=$?
}
field() { echo "$OUT" | sed -n "s/^$1 //p"; }
says() { call link; [ "$(field LINK)" = "$1" ]; }
pings() { ping -c 1 -t 2 192.0.2.2 >/dev/null 2>&1; }

undo() {
	[ -z "$JAILED" ] || { ifconfig hfsnfs7j -vnet hfsnfs7; jail -r hfsnfs7; }
	[ -z "$PAIR" ] || ifconfig "$PAIR" destroy 2>/dev/null || ifconfig hfsnfs7h destroy
	[ -z "$BR" ] || ifconfig "$BR" destroy
}

make() {
	[ "$(uname -s)" = FreeBSD ] || refuse 'this is no FreeBSD'
	[ "$(id -u)" = 0 ] || refuse 'root is needed for a bridge, a pair and a jail'
	[ -z "$(ls /dev/vmm 2>/dev/null)" ] || refuse 'a bhyve guest is on this host: never on f3'
	for i in vm-hfsnfs hfsnfs7h hfsnfs7j; do ! ifconfig "$i" >/dev/null 2>&1 || refuse "$i exists: the lab's names are in use"; done
	! jls -j hfsnfs7 >/dev/null 2>&1 || refuse 'a jail hfsnfs7 exists'
	[ ! -e "$DIR" ] || refuse "$DIR exists"
	mkdir -p "$DIR/bin" "$KEEP" && cp "$TOOL" "$DIR/bin/canary-fail.sh" || refuse 'no directory'
	echo '2099-01-01T00:00:00Z intent jail-apply' >"$KEEP/jail.journal"
	trap undo EXIT
	trap 'exit 1' INT TERM HUP
	b=$(ifconfig bridge create) && ifconfig "$b" name vm-hfsnfs >/dev/null && BR=vm-hfsnfs || refuse 'no bridge'
	PAIR=$(ifconfig epair create) || refuse 'no epair'
	ifconfig "$PAIR" name hfsnfs7h >/dev/null && ifconfig "${PAIR%a}b" name hfsnfs7j >/dev/null || refuse 'no names'
	PAIR=hfsnfs7h
	jail -c name=hfsnfs7 path="$DIR" vnet persist && JAILED=1 || refuse 'no jail'
	ifconfig vm-hfsnfs addm hfsnfs7h && ifconfig vm-hfsnfs inet 192.0.2.1/30 up && ifconfig hfsnfs7h up && ifconfig hfsnfs7j vnet hfsnfs7 &&
		ifconfig -j hfsnfs7 hfsnfs7j inet 192.0.2.2/30 up || refuse 'no network'
}

# want NAME COMMAND...: the command runs in this shell, so that OUT is its last answer.
want() {
	w=$1
	shift
	"$@"
	check "$w" "$?" "$OUT"
}
done_now() { call "$@" && [ "$RC" = 0 ]; }
refused_up() { call "$@"; [ "$RC" = 2 ] && says UP; }
guarded() { says "$1" && case $(field GUARD) in "$2"*) ;; *) return 1 ;; esac; }
silent() { ! pings; }
between() { [ "$1" -ge "$2" ] && [ "$1" -le "$3" ]; }
soon() { echo $(($(date +%s) + 30)); }

unused_guard() {
	want 'no cut without a guard' refused_up cut --not-after "$(soon)" --apply
	want 'daemon(8) starts the guard' done_now arm --sha "$SHA" --apply
	want 'ps shows it, and the link is UP' guarded UP runs
	sleep 66
	want 'a guard that waited 60 s lets no cut begin' refused_up cut --not-after "$(soon)" --apply
	want 'and it ended' guarded UP no
}

cut_and_back() {
	want 'a new guard after one that was not used' done_now arm --sha "$SHA" --apply
	want 'a cut that comes too late is refused' refused_up cut --not-after $(($(date +%s) - 1)) --apply
	want 'the cut' done_now cut --not-after "$(soon)" --apply
	want 'ifconfig says that it is down' says DOWN
	want 'nothing passes' silent
	sleep 64 # nobody calls the tool now: what comes back is the guard's
	want 'the guard set it up again' says UP
	s=$(($(field UP) - $(field DOWN)))
	want "after 60 s (it was $s)" between "$s" 59 66
	sleep 3
	want 'it answers again, with its address and its place in the bridge' pings
	sleep 35
	want 'the guard ended, the link stays up' guarded UP no
	want 'F2 is made once' refused_up arm --sha "$SHA" --apply
}

record() {
	call record --fail F2 --ok true --ended "$(date +%s)" --facts link_up=true,io_errors=0 --apply
	check 'the record' "$RC" "$OUT"
	t='"[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z"'
	grep -Eqx "\{\"began\": $t, \"ended\": $t, \"facts\": \{\"link_up\": true, \"io_errors\": 0\}, \"failure\": \"F2\", \"ok\": true, \"run\": \"$RUN\"\}" "$DIR/failures/F2.json"
	check 'its form' "$?" "$(cat "$DIR/failures/F2.json")"
}

make
SHA=$(sha256 -q "$TOOL")
sleep 2
want 'the pair passes packets' pings
unused_guard
cut_and_back
record
echo "guard: $(cat "$DIR"/failures/link/guard.log)"
[ -z "$BAD" ] || { echo "RESULT FAIL of $N:$BAD"; exit 1; }
echo "RESULT PASS $N checks"
