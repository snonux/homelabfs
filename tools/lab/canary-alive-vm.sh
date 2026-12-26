#!/bin/sh
# canary-alive-vm.sh (review vk5, A1 to A4): what only a real FreeBSD can show
# about `alive`, about the time limit of every ps, and about the dead-man's
# words, in nfs7-serve.sh and canary-watch.sh. For a FreeBSD VM of one's own,
# never for f3: it refuses a host with a bhyve guest or with the lab's jail.
# One call, as root, about a minute:
#     sh canary-alive-vm.sh [path/to/nfs7-serve.sh [path/to/canary-watch.sh]]
# It asks the system's own ps what the tests could only assume: its exit
# status when one of two PIDs is gone, `<defunct>` for a zombie, and what it
# shows the user nobody of a process with more arguments than the kernel
# keeps (the whole line on a default 15.1, or `[name]`). Then it runs the tools'
# own functions, taken from their text, against real processes and against a
# ps of its own that answers late, hangs and takes no SIGTERM, or prints
# `[name]` for arguments it could not read.
# It writes only into a new directory below /var/tmp, which it leaves there
# (and the tools' own files for ps's answers below /tmp, which they remove),
# changes no setting, makes no jail, and sends no signal but to processes it
# started itself. Not as root it leaves out what needs the user nobody.
# The last line is
#     RESULT PASS n checks        or        RESULT FAIL k of n: names
# Exit status: 0 PASS, 1 FAIL, 2 refused.
# docs/design/Canary-plan/06-watcher.md, "What only a real FreeBSD can show".
set -u

HERE=$(cd "$(dirname "$0")" && pwd)
TOOL=${1:-$HERE/nfs7-serve.sh}
WATCH=${2:-$HERE/canary-watch.sh}
RUN=canary-20990101-r1
NAME=vmtest
JCONFIG=/var/tmp/hfs-nfs7-$RUN/$NAME/config.json
WORDS="nfs-serve --config $JCONFIG"
N=0 BAD='' D='' GONE=''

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
# is NAME DETAIL COMMAND...: check, by whether COMMAND holds.
is() {
	is_n=$1 is_d=$2
	shift 2
	if "$@"; then check "$is_n" 0; else check "$is_n" 1 "$is_d"; fi
}
# functions FILE NAMES: those functions of a tool, from its text. NAMES is a
# pattern, as `ps|ps_late`.
functions() {
	awk -v names="$2" '$0 ~ "^(" names ")\\(\\) \\{" {on = 1; first = 1}
		on {print}
		on && (/^}$/ || (first && /}$/)) {on = 0}
		{first = 0}' "$1"
}
# started PID: a process of this script, ended when it leaves.
started() { echo "$1" >>"$D/pids"; }
# shellcheck disable=SC2329 # the trap calls it
leave() {
	[ -f "$D/pids" ] || return 0
	while read -r p; do
		kill -9 "$p" 2>/dev/null
	done <"$D/pids"
}
# daemon_like [ARG]: a process with the daemon's words in its arguments.
daemon_like() {
	/bin/sh -c 'while :; do sleep 1; done; :' x nfs-serve --config "$JCONFIG" "${1-}" >/dev/null 2>&1 &
	started $!
	echo $!
}
# asked [DIR]: what the tool's alive says of the lifetime, with DIR before PATH.
asked() { PATH=${1:+$1:}$PATH /bin/sh "$D/ask.sh" 2>"$D/ask.err"; }
life() {
	echo "$1" >"$D/life-1/server.pid"
	echo "${2:-run}" >"$D/life-1/mode"
	echo "${3-}" >"$D/life-1/supervisor.pid"
}

prepare() {
	mkdir -p "$D/life-1" "$D/late" "$D/hangs" "$D/fails" "$D/brackets"
	chmod 755 "$D"
	ls "${TMPDIR:-/tmp}"/hfs-ps.* >"$D/before" 2>/dev/null
	GONE=99999
	while [ -n "$(ps -o pid= -p "$GONE" 2>/dev/null)" ]; do GONE=$((GONE - 1)); done
	{
		echo "APPLY=0 ACTION=status ALIVE=unknown PORT=1 VOL=$D JCONFIG=$JCONFIG"
		grep '^PS_S=' "$TOOL"
		echo 'now() { date +%s; }'
		# shellcheck disable=SC2016 # the tool's shell expands them
		echo 'watchdog() { echo "$*" >>"$VOL/watchdog.log"; }'
		echo 'jail_up() { :; }'
		echo 'port_free() { :; }'
		functions "$TOOL" 'ps|ps_late|alive'
	} >"$D/tool.sh"
	{
		echo ". $D/tool.sh"
		echo "alive $D/life-1 || :"
		# shellcheck disable=SC2016
		echo 'echo "$ALIVE"'
	} >"$D/ask.sh"
	# A ps that answers after 2 s; one that hangs and takes no SIGTERM; one that fails.
	printf '#!/bin/sh\nsleep 2\nexec /bin/ps "$@"\n' >"$D/late/ps"
	printf '#!/bin/sh\ntrap "" TERM HUP INT\necho $$ >>%s/pids\necho $$ >>%s/hung\nwhile :; do sleep 1; done\n' "$D" "$D" >"$D/hangs/ps"
	printf '#!/bin/sh\n/bin/ps "$@"\nexit 1\n' >"$D/fails/ps"
	# One that could not read the arguments of any PID but the asking shell's.
	# shellcheck disable=SC2016 # the ps of this script expands them
	printf '#!/bin/sh\nfor a; do l=$a; done\ncase "$*" in *pid=*) echo "${l#*,} sh"; echo "${l%%%%,*} [homelabfs]" ;; *) echo "[homelabfs]" ;; esac\n' >"$D/brackets/ps"
	chmod 755 "$D/late/ps" "$D/hangs/ps" "$D/fails/ps" "$D/brackets/ps"
}

# ask_ps: the system's ps alone.
ask_ps() {
	out=$(ps -ww -o pid= -o command= -p "$GONE,$$")
	rc=$?
	rows=$(printf '%s\n' "$out" | awk -v me=$$ '$1 == me {n++} END {print n + 0 "/" NR}')
	is ps-of-a-gone-pid-and-oneself-ends-with-0-and-one-row "rc $rc: $out" [ "$rc $rows" = '0 1/1' ]
	out=$(ps -ww -p "$GONE" -o command= 2>/dev/null)
	is ps-of-a-gone-pid-prints-nothing "$out" [ -z "$out" ]
	/bin/sh -c 'sleep 0 & echo $! >"$1"; exec sleep 40' x "$D/zombie" &
	started $!
	sleep 1
	z=$(cat "$D/zombie")
	out=$(ps -ww -o command= -p "$z" 2>/dev/null)
	is a-zombie-is-defunct "$out" [ "$out" = '<defunct>' ]
	is timeout-has-foreground '' timeout --foreground 5 true
	f=$(mktemp "${TMPDIR:-/tmp}/hfs-ps.XXXXXX") || f=''
	is mktemp-takes-the-form "$f" rm "$f"
}

# ask_unread: a process whose arguments ps does not show. On FreeBSD
# 15.1-RELEASE-p8 with its default settings ps shows the user nobody the
# whole command line of root's process, also beyond kern.ps_arg_cache_limit
# (seen by the operator, 2026-12-26): so this asks what ps shows to nobody,
# either answer, and that alive goes by it. `[name]` itself comes from a ps
# of this script's own. Not tried: a process that is just ending, and the
# security.bsd settings; no setting is changed here.
ask_unread() {
	limit=$(sysctl -n kern.ps_arg_cache_limit 2>/dev/null) || limit=''
	is the-kernel-keeps-the-daemons-arguments "kern.ps_arg_cache_limit is '$limit', the words have ${#WORDS} bytes" [ "${#WORDS}" -lt $((${limit:-0} - 80)) ]
	p=$(daemon_like)
	sleep 1
	life "$p"
	out=$(asked "$D/brackets")
	is alive-says-unknown-for-a-name-in-brackets "$out" [ "$out" = unknown ]
	kill -9 "$p"
	if [ "$(id -u)" != 0 ]; then
		echo "left out, not root: what ps shows to the user nobody"
		return 0
	fi
	long=$(awk -v n="$((${limit:-256} + 64))" 'BEGIN {while (n-- > 0) printf "x"}')
	p=$(daemon_like "$long")
	sleep 1
	life "$p"
	out=$(ps -ww -o command= -p "$p" 2>/dev/null)
	case $out in *"$WORDS"*) rc=0 ;; *) rc=1 ;; esac
	check root-reads-long-arguments $rc "$out"
	out=$(su -m nobody -c "ps -ww -o command= -p $p" 2>/dev/null)
	case $out in *"$WORDS"*) want=lives ;; '['*']') want=unknown ;; *) want='neither the arguments nor a name in brackets' ;; esac
	echo "to the user nobody ps shows of root's long command line: $(printf '%s' "$out" | cut -c1-60) ($want)"
	is ps-shows-nobody-the-arguments-or-a-name-in-brackets "$out" [ "${#want}" -lt 9 ]
	out=$(su -m nobody -c "/bin/sh $D/ask.sh" 2>/dev/null)
	is alive-as-nobody-goes-by-what-ps-shows "$out, wanted $want" [ "$out" = "$want" ]
	out=$(asked)
	is alive-says-lives-for-the-same-as-root "$out" [ "$out" = lives ]
	kill -9 "$p"
}

# ask_alive: the tool's alive against real processes.
ask_alive() {
	p=$(daemon_like)
	sleep 1
	life "$p"
	out=$(asked)
	is alive-lives "$out $(cat "$D/ask.err")" [ "$out" = lives ]
	out=$(asked "$D/fails")
	is alive-lives-although-ps-ends-with-1 "$out" [ "$out" = lives ]
	out=$(TMPDIR=$D/no-such-directory asked)
	is alive-lives-with-no-file-for-the-answer "$out" [ "$out" = lives ]
	t0=$(date +%s)
	out=$(asked "$D/late")
	is a-ps-that-answers-after-2-s-is-taken "$out" [ "$out" = lives ]
	out=$(asked "$D/hangs")
	t=$(($(date +%s) - t0))
	is a-ps-that-hangs-is-no-reading-and-the-caller-goes-on "$out after $t s" [ "$out $((t <= 20))" = 'unknown 1' ]
	is the-ps-that-hangs-is-left-behind "$(cat "$D/hung" 2>&1)" kill -0 "$(tail -n 1 "$D/hung")"
	kill -9 "$p"
	sleep 1
	out=$(asked)
	is alive-gone "$out" [ "$out" = gone ]
	out=$(asked "$D/fails")
	is a-ps-that-ends-with-1-is-no-gone "$out" [ "$out" = unknown ]
	life "$(cat "$D/zombie")"
	out=$(asked)
	is a-zombie-is-gone "$out" [ "$out" = gone ]
	sleep 30 &
	s=$!
	started $s
	life "$GONE" refuse-all "$s"
	out=$(asked)
	is a-supervisor-that-lives-is-no-gone "$out" [ "$out" = unknown ]
	kill -9 "$s"
	sleep 1
	out=$(asked)
	is without-its-supervisor-gone "$out" [ "$out" = gone ]
}

# ask_words: the dead-man's word for a ps that hangs, once a minute; and a
# log that takes no line, which ends every action but the dead-man.
ask_words() {
	rm -f "$D/watchdog.log"
	for i in 1 2; do
		PATH=$D/hangs:$PATH /bin/sh -c ". $D/tool.sh; APPLY=1 ACTION=deadman; ps -p 1 >/dev/null 2>&1; echo \$?" >"$D/rc.$i" 2>&1
	done
	is the-dead-man-says-once-that-ps-gives-no-answer "$(cat "$D/rc.1" "$D/rc.2" "$D/watchdog.log" 2>&1)" [ "$(cat "$D/rc.1" "$D/rc.2" | tr '\n' ' ')$(grep -c 'ps gave no answer' "$D/watchdog.log" 2>/dev/null)" = '124 124 1' ]
	ls "${TMPDIR:-/tmp}"/hfs-ps.* >"$D/after" 2>/dev/null
	is no-file-of-an-answer-is-left "$(cat "$D/after")" cmp -s "$D/before" "$D/after"
	{
		echo "NAME=$NAME RUNDIR=$D/rundir JOURNAL=$D/rundir/journal APPLY=1"
		echo 'say() { :; }'
		echo 'stamp() { date +%s; }'
		functions "$TOOL" 'journal|watchdog'
		echo 'watchdog word; journal word; echo went-on'
	} >"$D/words.sh"
	mkdir -p "$D/rundir/watchdog.log" "$D/rundir/journal"
	out=$(ACTION=deadman /bin/sh -e "$D/words.sh" 2>/dev/null)
	is a-word-never-ends-the-dead-man "$out" [ "$out" = went-on ]
	out=$(ACTION=fail /bin/sh -e "$D/words.sh" 2>/dev/null)
	is a-word-still-ends-every-other-action "$out" [ -z "$out" ]
}

# ask_watcher: the watcher's own ps, with the same limit.
ask_watcher() {
	{
		echo "W=$D/w"
		grep '^PS_S=' "$WATCH"
		echo 'now() { date +%s; }'
		# shellcheck disable=SC2016
		echo 'note() { echo "$*" >>"$W/watcher.log"; }'
		functions "$WATCH" 'ps|ps_late'
		echo 'ps -o pid= -p $$; echo "rc $?"'
	} >"$D/watch.sh"
	mkdir -p "$D/w"
	out=$(PATH=$D/late:$PATH /bin/sh "$D/watch.sh" 2>&1 | tr -s ' \n' ' ')
	case $out in *' rc 0 ') rc=0 ;; *) rc=1 ;; esac
	check the-watcher-takes-a-ps-that-answers-after-2-s $rc "$out"
	t0=$(date +%s)
	out=$(PATH=$D/hangs:$PATH /bin/sh "$D/watch.sh" 2>&1 | tr -s ' \n' ' ')
	t=$(($(date +%s) - t0))
	is the-watcher-goes-on-without-a-ps-that-hangs-and-says-so "$out after $t s" [ "$out$((t <= 10)) $(grep -c 'ps gave no answer' "$D/w/watcher.log" 2>/dev/null)" = 'rc 124 1 1' ]
}

[ "$(uname -s)" = FreeBSD ] || refuse "this asks a real FreeBSD; here is $(uname -s)"
[ -z "$(ls /dev/vmm 2>/dev/null)" ] || refuse "this host runs bhyve guests: use a VM of your own, never f3"
! jls -j hfsnfs7 >/dev/null 2>&1 || refuse "the lab's jail hfsnfs7 is here: use a VM of your own, never f3"
for f in "$TOOL" "$WATCH"; do
	[ -f "$f" ] || refuse "no $f"
	grep -q '^PS_S=' "$f" || refuse "$f has no PS_S"
done
D=$(mktemp -d /var/tmp/canary-alive-vm.XXXXXX) || refuse "no directory below /var/tmp"
trap leave EXIT
trap 'exit 1' INT TERM HUP
echo "FreeBSD $(uname -r), files in $D (left there)"
is sh-reads-nfs7-serve '/bin/sh -n' /bin/sh -n "$TOOL"
is sh-reads-canary-watch '/bin/sh -n' /bin/sh -n "$WATCH"
prepare
ask_ps
ask_unread
ask_alive
ask_words
ask_watcher
if [ -z "$BAD" ]; then
	echo "RESULT PASS $N checks"
	exit 0
fi
# shellcheck disable=SC2086
set -- $BAD
echo "RESULT FAIL $# of $N:$BAD"
exit 1
