#!/bin/sh
# nfs7-jail.sh (task a55, fill r8, blocker B3): the VNET jail on f3 that holds
# 172.31.254.1 and runs the disposable homelabfs nfs-serve.
# docs/lab/NFS7-r8-jail.md: why, the FreeBSD sources, what only the lab shows.
#
# f3's pf drops every packet for an address of f3 on bridge vm-hfsnfs. So the
# address is not f3's: it is in a jail with its own network stack, joined to
# the bridge by an epair. f3 then only bridges the frames, and pf does not see
# bridged frames (net.link.bridge.pfil_member and pfil_bridge 0).
#
# Runs on f3 as root, always on stdin, never named on a command line there:
#     ssh -o BatchMode=yes f3 "doas -n /bin/sh -s -- ACTION --run RUN [...]" \
#         < tools/lab/nfs7-jail.sh
#
# Actions (each a dry run unless --apply: it prints every changing command
# and runs only read-only checks):
#   dry-run    apply without --apply; refuses --apply
#   apply      if_epair loaded if it is not; an epair, its ends renamed
#              hfsnfs7h (f3, member of vm-hfsnfs) and hfsnfs7j (the jail,
#              MAC 58:9c:fc:0a:55:01); jail hfsnfs7 with path
#              /var/tmp/hfs-nfs7-RUN; 172.31.254.1/24 in the jail; verify.
#              Run again after a cut-short apply it makes what is missing.
#              Needs the switch of nfs7-net.sh switch-apply
#   verify     read-only: all of the above is there and nothing else
#   self-test --bin-sha SHA256
#              the staged nfs7-serve.sh makes volume "selftest" and serves it
#              in the jail; a second, throw-away jail hfsnfs7t on the same
#              bridge with Rocky's private address and MAC (172.31.254.2,
#              58:9c:fc:0a:55:02) checks ping, an NFS NULL call from a
#              reserved port (answered), one from an unreserved port (refused
#              and counted by the daemon), and that pf counted no IPv4 packet
#              on the bridge or the epairs; then a broadcast ping must raise
#              pf's block counter (the counter can show a drop). The tester is
#              removed and the server stopped, pass or fail; the volume is
#              removed on a pass and kept on a failure
#   rollback --pin-clear
#              the tester, the jail, the epair and the root's link removed;
#              refused while the pin of section 5a holds or a process runs in
#              the jail. Before nfs7-net.sh's rollback (the switch). if_epair
#              stays loaded until f3's next reboot
#   status     a report, no verdict
#
# Runtime only: nothing under /etc, no jail.conf, no sysctl set, no pf rule
# or reload. Anything with one of these names that this run's journal does not
# name is refused and left alone. Journal:
# /var/tmp/hfs-nfs7-keep/RUN/jail.journal ("intent", then "result").
# Exit status: 0 done, 1 failed (STOP), 2 refused or usage, 3 pinned.
#
# A canary (task rk5, docs/design/Canary-plan.md) is a run named
# canary-YYYYMMDD-rN. Every path is made from the run name as for a window, so
# its root is /var/tmp/hfs-nfs7-canary-YYYYMMDD-rN: there the canary's dataset
# is mounted before `apply`, which keeps a directory that exists. Nothing else
# differs, and for a run named nfs7-* nothing differs at all.
set -eu

ROOT=
KEEP_BASE=$ROOT/var/tmp/hfs-nfs7-keep
PINNED=$ROOT/var/tmp/hfs-nfs7-PINNED
BRIDGE=vm-hfsnfs
JAIL=hfsnfs7 HEND=hfsnfs7h JEND=hfsnfs7j JMAC=58:9c:fc:0a:55:01 JADDR=172.31.254.1
TJAIL=hfsnfs7t THEND=hfsnfs7th TJEND=hfsnfs7tj TMAC=58:9c:fc:0a:55:02 TADDR=172.31.254.2
PORT=32049
SELF=selftest
RESERVED=905
UNRESERVED=40905
GONE_S=10

APPLY=0 RUN='' BIN_SHA='' PIN_CLEAR=0

# usage: a window's line as it always was; the canary's form only for a name
# that begins like one.
usage() {
	case $RUN in canary*) form=canary-YYYYMMDD-rN ;; *) form=nfs7-YYYYMMDD-rN ;; esac
	echo "Usage: nfs7-jail.sh {dry-run|apply|verify|self-test|rollback|status} --run $form [--apply] [--bin-sha SHA256] [--pin-clear]" >&2
	exit 2
}
say() { printf '%s\n' "$*"; }
refuse() {
	printf 'REFUSED %s\n' "$*" >&2
	exit 2
}
fail() {
	printf 'FAIL %s\n' "$*" >&2
	exit 1
}
journal() {
	[ "$APPLY" = 1 ] || return 0
	printf '%s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*" >>"$JOURNAL"
}
cmd() {
	say "+ $*"
	[ "$APPLY" = 1 ] || return 0
	"$@"
}
journaled() { [ -f "$JOURNAL" ] && grep -q " intent $1\$" "$JOURNAL"; }

parse() {
	ACTION=${1-}
	[ $# -gt 0 ] && shift
	while [ $# -gt 0 ]; do
		case $1 in
		--apply) APPLY=1 ;;
		--pin-clear) PIN_CLEAR=1 ;;
		--run | --bin-sha)
			[ $# -ge 2 ] || usage
			case $1 in --run) RUN=$2 ;; --bin-sha) BIN_SHA=$2 ;; esac
			shift
			;;
		*) usage ;;
		esac
		shift
	done
	printf '%s' "$RUN" | tr '\n' '/' | grep -Eq '^(nfs7|canary)-[0-9]{8}-r[0-9]{1,3}$' || usage # tr: grep reads each line by itself
	case $BIN_SHA in '') ;; *[!0-9a-f]*) usage ;; *) [ ${#BIN_SHA} = 64 ] || usage ;; esac
	KEEP=$KEEP_BASE/$RUN
	JOURNAL=$KEEP/jail.journal
	RUNDIR=$ROOT/var/tmp/hfs-nfs7-$RUN
	LINK=$RUNDIR/var/tmp/hfs-nfs7-$RUN
	RUNPATH=/var/tmp/hfs-nfs7-$RUN # the root as the jail names it
	SERVE=$RUNDIR/bin/nfs7-serve.sh # staged by the driver, for the dead-man too
}

# --- what is there (read-only) -------------------------------------------------

on_host() { ifconfig "$1" >/dev/null 2>&1; }
jail_up() { jls -j "$1" jid >/dev/null 2>&1; }
in_jail() { jail_up "$1" && ifconfig -j "$1" "$2" >/dev/null 2>&1; }
module_loaded() { kldstat -q -m if_epair; }
bridge_members() { ifconfig "$BRIDGE" 2>/dev/null | awk '$1 == "member:" {print $2}'; }
is_member() { bridge_members | grep -qx "$1"; }
link_ok() { [ -h "$LINK" ] && [ "$(readlink "$LINK")" = ../.. ]; }

# owned KEY JAIL HEND JEND: none of these exists, or this run's journal has
# "intent KEY". Everything else belongs to someone else: refused.
owned() {
	key=$1
	! journaled "$key" || return 0
	! jail_up "$2" || refuse "jail $2 exists and this run did not make it; left as it is"
	for i in "$3" "$4"; do
		! on_host "$i" || refuse "interface $i exists and this run did not make it; left as it is"
	done
}

# --- a jail and its epair --------------------------------------------------------

# last_epair KEY: the journal's last word on that pair: "intent KEY-epair"
# (create may have run, its name unknown), "result KEY-epair rc=0 epairNa"
# (made, not both renamed) or "result KEY-epair-named|-gone rc=0".
last_epair() { [ ! -f "$JOURNAL" ] || sed -n "s/^[^ ]* \([a-z]* $1-epair.*\)\$/\1/p" "$JOURNAL" | tail -n 1; }

# epair_new KEY HEND JEND
epair_new() {
	unnamed "$1"
	journal "intent $1-epair"
	say "+ ifconfig epair create (its ends renamed $2 and $3)"
	[ "$APPLY" = 1 ] || a=epairNa
	[ "$APPLY" = 0 ] || a=$(ifconfig epair create) || fail "ifconfig epair create"
	case $a in epair*a) ;; *) fail "ifconfig epair create printed '$a', not epairNa" ;; esac
	journal "result $1-epair rc=0 $a"
	# f3's end first: with it renamed, rollback can always destroy the pair.
	cmd ifconfig "$a" name "$2"
	cmd ifconfig "${a%a}b" name "$3"
	journal "result $1-epair-named rc=0"
}

# epair_make KEY JAIL HEND JEND MAC: the pair, made as epairNa and epairNb, renamed
# at once. Transmit checksum offload is switched off before the pair joins the
# bridge: a frame with an unfinished checksum must never reach Rocky's tap
# (epair(4): the setting is copied to the other end). No IPv6: its multicast
# would only fill pf's log.
epair_make() {
	key=$1 jail=$2
	shift 2 # now HEND JEND MAC
	if ! on_host "$1"; then
		! on_host "$2" || fail "$2 is on f3 without $1: not a state this tool makes"
		epair_new "$key" "$1" "$2"
	elif ! on_host "$2" && ! in_jail "$jail" "$2"; then
		a=$(last_epair "$key" | sed -n 's/^result .* rc=0 \(epair[0-9]*\)a$/\1b/p')
		[ -n "$a" ] || fail "$1 is there, its other end $2 is not, and the journal does not name it"
		cmd ifconfig "$a" name "$2"
		journal "result $key-epair-named rc=0"
	else
		say "epair $1 already made by this run"
	fi
	cmd ifconfig "$1" -txcsum -txcsum6
	cmd ifconfig "$1" inet6 ifdisabled -auto_linklocal
	is_member "$1" || cmd ifconfig "$BRIDGE" addm "$1"
	cmd ifconfig "$1" up
	# The jail's end keeps its MAC in the jail; set only while it is on f3.
	if [ "$APPLY" = 0 ] || on_host "$2"; then cmd ifconfig "$2" ether "$3"; fi
}

# jail_make JAIL PATH [PARAM]: no jail.conf, no exec.*, no mounts, no /dev,
# no child jails.
jail_make() {
	if jail_up "$1"; then
		say "jail $1 already made by this run"
		return 0
	fi
	cmd jail -c "name=$1" "path=$2" "host.hostname=$1" vnet persist children.max=0 ${3:+"$3"}
}

# end_move JAIL JEND ADDR
end_move() {
	in_jail "$1" "$2" || cmd ifconfig "$2" vnet "$1"
	cmd ifconfig -j "$1" "$2" inet6 ifdisabled -auto_linklocal
	cmd ifconfig -j "$1" "$2" inet "$3/24" up
}

# pair_remove JAIL HEND JEND: the jail's end is taken back first, so that it
# is on f3 whatever a dying jail still holds, then the jail, then the pair
# (destroying one end destroys both). -R, not -r: that would run what an
# /etc/jail.conf says about a jail of this name, or of every name.
pair_remove() {
	! in_jail "$1" "$3" || cmd ifconfig "$3" -vnet "$1"
	! jail_up "$1" || cmd jail -R "$1"
	if on_host "$2"; then
		! is_member "$2" || cmd ifconfig "$BRIDGE" deletem "$2"
		cmd ifconfig "$2" destroy
	fi
	[ "$APPLY" = 1 ] || return 0
	i=0
	while jail_up "$1" || on_host "$2" || on_host "$3"; do
		[ "$i" -lt $((GONE_S * 10)) ] || { say "FAIL jail $1, $2 or $3 is still there after $GONE_S s"; return 1; }
		sleep 0.1
		i=$((i + 1))
	done
	say "removed: jail $1, $2, $3"
}

# unnamed KEY: an apply cut between "epair create" and the renames leaves an
# epair with its first name. Its journaled name is destroyed; without one,
# nothing is guessed. Once both ends were renamed, or the pair is gone, such a
# name is someone else's.
unnamed() {
	last=$(last_epair "$1")
	case $last in
	"result $1-epair rc=0 epair"*a)
		n=${last##* }
		for i in "$n" "${n%a}b"; do
			if on_host "$i"; then
				cmd ifconfig "$i" destroy
				break
			fi
		done
		;;
	"intent $1-epair")
		n=$(ifconfig -g epair 2>/dev/null | tr ' ' '\n' | grep '^epair' | tr '\n' ' ') || true
		[ -z "$n" ] || fail "an epair may be left from a cut-short create: $n; inspect, then ifconfig NAME destroy"
		;;
	*) return 0 ;;
	esac
	journal "result $1-epair-gone rc=0"
}

# --- apply, verify, rollback -----------------------------------------------------

apply_jail() {
	owned jail-apply "$JAIL" "$HEND" "$JEND"
	if ! on_host "$BRIDGE"; then
		[ "$APPLY" = 0 ] || fail "bridge $BRIDGE is absent (nfs7-net.sh switch-apply first)"
		say "+ check: bridge $BRIDGE exists (nfs7-net.sh switch-apply --apply makes it; checked then)"
	fi
	if module_loaded; then
		say "if_epair is loaded"
	else
		journal "intent module-load"
		cmd kldload if_epair
		journal "result module-load rc=0"
	fi
	journal "intent jail-apply"
	[ -d "$RUNDIR" ] || cmd mkdir -m 0700 "$RUNDIR"
	if ! link_ok; then
		cmd mkdir -p "$RUNDIR/var/tmp"
		cmd ln -s ../.. "$LINK"
	fi
	epair_make jail "$JAIL" "$HEND" "$JEND" "$JMAC"
	jail_make "$JAIL" "$RUNDIR"
	end_move "$JAIL" "$JEND" "$JADDR"
	[ "$APPLY" = 1 ] || return 0
	verify || fail "the jail is not as planned (lines above); nfs7-jail.sh rollback removes it"
	journal "result jail-apply rc=0"
	say "PASS apply"
}

# want WHAT CMD...: one line of verify.
want() {
	what=$1
	shift
	if "$@"; then say "ok: $what"; else say "BAD: $what"; BADS=$((BADS + 1)); fi
}
has() { printf '%s\n' "$1" | grep -Eq -- "$2"; }
hasnt() { [ -n "$1" ] && ! has "$1" "$2"; }
sysctl_zero() { [ "$(sysctl -n "$1" 2>/dev/null)" = 0 ]; }
# only_ends NAMES JEND: a jail's interfaces are lo0 and JEND, and at most
# pflog0: while pflog is loaded, as on f3, the kernel puts one into every new
# network stack (sys/netpfil/pf/if_pflog.c, vnet_pflog_init). It logs only for
# a pf that is enabled in that stack, and here none is.
only_ends() { [ "$(printf '%s\n' "$1" | tr ' ' '\n' | grep -vx pflog0 | sort | tr '\n' ' ')" = "$2 lo0 " ]; }

verify() {
	BADS=0
	br=$(ifconfig "$BRIDGE" 2>/dev/null) || br=
	h=$(ifconfig "$HEND" 2>/dev/null) || h=
	j=$(ifconfig -j "$JAIL" "$JEND" 2>/dev/null) || j=
	for s in pfil_member pfil_bridge ipfw; do
		want "net.link.bridge.$s is 0 (f3 filters no bridged frame)" sysctl_zero "net.link.bridge.$s"
	done
	want "$BRIDGE exists without an IPv4 address" hasnt "$br" '^[[:space:]]inet '
	want "$HEND is a member of $BRIDGE" is_member "$HEND"
	want "$HEND is up" has "$h" 'flags=[0-9a-f]+<UP,'
	want "$HEND has no IPv4 address" hasnt "$h" '^[[:space:]]inet '
	want "f3 has no address in 172.31.254.0/24" hasnt "$(ifconfig -a)" 'inet 172\.31\.254\.'
	want "jail $JAIL has path $RUNDIR" [ "$(jls -j "$JAIL" path 2>/dev/null)" = "$RUNDIR" ]
	l=$(ifconfig -j "$JAIL" -l 2>/dev/null) || l=
	want "jail $JAIL has its own network stack: lo0 and $JEND only, pf's own pflog0 aside (it has: $l)" only_ends "$l" "$JEND"
	want "$JEND has MAC $JMAC" has "$j" "ether $JMAC"
	want "$JEND has $JADDR/24" has "$j" "inet $JADDR netmask 0xffffff00"
	want "$JEND is up" has "$j" 'flags=[0-9a-f]+<UP,'
	want "$JEND has transmit checksum offload off" hasnt "$j" '[<,]TXCSUM'
	want "the root's link $LINK" link_ok
	[ "$BADS" = 0 ] || { say "FAIL verify: $BADS line(s) BAD"; return 1; }
	say "PASS verify"
}

pin_gate() {
	if [ -e "$PINNED" ]; then
		printf 'PINNED %s\n' "$(head -n 3 "$PINNED" | tr '\n' ' ')" >&2
		exit 3
	fi
	[ "$PIN_CLEAR" = 1 ] || refuse "rollback needs --pin-clear: run nfs7-rocky.sh pin-check first (section 5a)"
}

# jail_processes: ps's lines for the jail, its header first. ps exits 1 with
# the header alone when nothing runs there (bin/ps/ps.c), so no header means
# that ps failed.
jail_processes() { ps -ww -o pid,command -J "$JAIL" 2>/dev/null || true; }

# rolled_back: this run's rollback came to its end, and the run began nothing
# after it. The names of jail and epair are every run's: what carries them now
# is a later run's, also when no jail is up yet (third look at tk5, E5).
rolled_back() {
	[ -f "$JOURNAL" ] || return 1
	grep -E ' intent (jail-apply|tester-make|self-test)$| result jail-rollback rc=0$' "$JOURNAL" | tail -n 1 | grep -q ' result jail-rollback rc=0$'
}

rollback() {
	pin_gate
	if rolled_back; then
		for i in "$HEND" "$JEND" "$THEND" "$TJEND"; do
			! on_host "$i" || refuse "interface $i is there after this run's rollback came to its end: it is another run's; left as it is"
		done
		if jail_up "$JAIL" || jail_up "$TJAIL"; then
			refuse "a jail is up after this run's rollback came to its end: it is another run's; left as it is"
		fi
		say "this run's rollback came to its end before; nothing is left"
		return 0
	fi
	owned jail-apply "$JAIL" "$HEND" "$JEND"
	owned tester-make "$TJAIL" "$THEND" "$TJEND"
	if ! journaled jail-apply; then
		say "no jail was made by this run"
		return 0
	fi
	# The jail's name is every run's, and the journal keeps "intent jail-apply"
	# after this run's own rollback. A jail that is up is this run's only if its
	# path is this run's directory (second review of tk5, D1).
	if jail_up "$JAIL" && [ "$(jls -j "$JAIL" path 2>/dev/null)" != "$RUNDIR" ]; then
		refuse "jail $JAIL is up with another path than $RUNDIR: it is another run's; left as it is"
	fi
	# A self-test that was killed leaves its server.
	if [ -d "$RUNDIR/$SELF" ] && [ -f "$SERVE" ]; then
		say "+ nfs7-serve.sh stop --name $SELF"
		[ "$APPLY" = 0 ] || srv stop --pin clear || true
	fi
	if jail_up "$JAIL"; then
		p=$(jail_processes)
		[ -n "$p" ] || fail "cannot read the processes of jail $JAIL"
		p=$(printf '%s\n' "$p" | sed 1d)
		[ -z "$p" ] || refuse "processes run in jail $JAIL; stop them first (nfs7-serve.sh stop): $p"
	fi
	journal "intent jail-rollback"
	pair_remove "$TJAIL" "$THEND" "$TJEND" || exit 1
	unnamed tester
	pair_remove "$JAIL" "$HEND" "$JEND" || exit 1
	unnamed jail
	[ ! -h "$LINK" ] || cmd rm -f "$LINK"
	for d in "$RUNDIR/var/tmp" "$RUNDIR/var"; do [ ! -d "$d" ] || cmd rmdir "$d"; done
	journal "result jail-rollback rc=0"
	say "if_epair stays loaded until f3's next reboot (no interface uses it now)"
	say "PASS rollback"
}

# --- the self-test ------------------------------------------------------------------

# pf_counts BLOCK|ALL IF...: packets pf counted for IPv4 on these interfaces
# (pfctl -vv -s Interfaces); fails if one is not listed.
pf_counts() {
	what=$1
	shift
	pfctl -vv -s Interfaces | awk -v what="$what" -v want="$*" '
		BEGIN {n = split(want, w, " "); for (i = 1; i <= n; i++) need[w[i]] = 1}
		/^[^[:space:]]/ {on = ($1 in need); if (on) seen[$1] = 1; next}
		on && $1 ~ /^(In|Out)4\// && (what == "ALL" || $1 ~ /Block/) {
			for (i = 1; i < NF; i++) if ($i == "Packets:") {sum += $(i + 1); lines++}}
		END {for (i in need) if (!(i in seen)) exit 1; if (!lines) exit 1; print sum + 0}'
}

# null_call PORT: an NFSv3 NULL call from TADDR:PORT; prints the reply in hex.
null_call() {
	printf '\200\000\000\050\162\070\000\001\000\000\000\000\000\000\000\002\000\001\206\243\000\000\000\003\000\000\000\000\000\000\000\000\000\000\000\000\000\000\000\000\000\000\000\000' |
		{ jexec "$TJAIL" /usr/bin/nc -n -w 3 -s "$TADDR" -p "$1" "$JADDR" "$PORT" 2>/dev/null || true; } |
		od -An -v -tx1 | tr -d ' \n'
}
NULL_REPLY=80000018723800010000000100000000000000000000000000000000

# srv ACTION [...]: the staged nfs7-serve.sh on the self-test's volume.
srv() {
	a=$1
	shift
	/bin/sh "$SERVE" "$a" --run "$RUN" --name "$SELF" "$@" --apply
}

# daemon_field KEY: a number of the daemon's nfs-status.
daemon_field() {
	jexec "$JAIL" "$RUNPATH/bin/homelabfs" nfs-status --config "$RUNPATH/$SELF/config.json" 2>/dev/null |
		tr -d ' \n' | sed -n "s/.*\"$1\":\([0-9]*\).*/\1/p"
}

# listens: nfs7-serve.sh's port check, on a port that is in use.
listens() {
	netstat -j "$JAIL" -an -p tcp | awk -v p="$JADDR.$PORT" '$NF == "LISTEN" && $4 == p {f = 1} END {exit !f}'
}

tester_make() {
	journal "intent tester-make"
	epair_make tester "$TJAIL" "$THEND" "$TJEND" "$TMAC"
	# path=/: it runs only f3's own ping and nc, for seconds, as fixed commands.
	jail_make "$TJAIL" / allow.raw_sockets
	end_move "$TJAIL" "$TJEND" "$TADDR"
	journal "result tester-make rc=0"
}

tester_checks() {
	BADS=0
	ifs="$BRIDGE $HEND $THEND"
	# shellcheck disable=SC2086 # three interface names
	p0=$(pf_counts ALL $ifs) || { say "BAD: pf's counters of $ifs cannot be read"; return 1; }
	r0=$(daemon_field refused_connections)
	want "netstat sees the daemon listen on port $PORT in jail $JAIL" listens
	want "ping $JADDR from $TADDR" jexec "$TJAIL" /sbin/ping -n -c 3 -t 5 "$JADDR"
	want "NULL call from port $RESERVED is answered" [ "$(null_call "$RESERVED")" = "$NULL_REPLY" ]
	want "the daemon refused nothing so far ($r0)" [ "$(daemon_field refused_connections)" = "${r0:-none}" ]
	want "NULL call from port $UNRESERVED gets no answer" [ -z "$(null_call "$UNRESERVED")" ]
	r1=$(daemon_field refused_connections)
	want "the daemon counted that refusal (${r0:-none} -> ${r1:-none})" [ "${r1:-0}" -gt "${r0:-0}" ]
	# shellcheck disable=SC2086
	p1=$(pf_counts ALL $ifs) || p1=unreadable
	want "pf counted no IPv4 packet on $ifs ($p0 -> $p1)" [ "$p1" = "$p0" ]
	if pfctl -s info 2>/dev/null | grep -q '^Status: Enabled'; then
		# The control: a broadcast is copied to f3's own stack, where pf's
		# "block in all" drops it. If this shows nothing, the line above
		# proves nothing.
		# shellcheck disable=SC2086
		b0=$(pf_counts BLOCK $ifs) || b0=0
		jexec "$TJAIL" /sbin/ping -n -c 2 -t 3 172.31.254.255 >/dev/null 2>&1 || true
		# shellcheck disable=SC2086
		b1=$(pf_counts BLOCK $ifs) || b1=0
		want "control: a broadcast ping raises pf's block counter ($b0 -> $b1)" [ "$b1" -gt "$b0" ]
	else
		say "pf is not enabled on f3: no control"
	fi
	[ "$BADS" = 0 ]
}

tester_gone() {
	if pair_remove "$TJAIL" "$THEND" "$TJEND"; then
		journal "result tester-remove rc=0"
	else
		say "FAIL self-test: the tester is still there; Rocky must not get $TADDR"
		return 1
	fi
}

# self_end: whatever ends the self-test (a failed command, a lost ssh), the
# tester goes first, then the server stops. Its volume is kept: it failed.
# With ssh lost, stdout is a closed pipe and every line written to it fails,
# here and in nfs7-serve.sh, whose stop would end at its first line. So the
# lines go to a file in the keep directory and are shown from there.
self_end() {
	set +e
	trap '' INT TERM HUP PIPE
	end=$KEEP/self-test-end.log
	true 2>/dev/null >>"$end" || end=/dev/null
	self_undo >>"$end" 2>&1
	cat "$end" 2>/dev/null
}
self_undo() {
	tester_gone
	srv stop --pin clear
	[ ! -d "$RUNDIR/$SELF" ] || srv mark --failed
}

self_test_dry() {
	say "+ check: verify passes (the jail is made with --apply; checked then)"
	say "+ nfs7-serve.sh volume-init, start --name $SELF --apply (the staged copy, on f3)"
	tester_make
	say "+ ping, NULL calls from ports $RESERVED and $UNRESERVED, pf's counters, a broadcast ping as control"
	say "+ remove jail $TJAIL, $THEND and $TJEND"
	say "+ nfs7-serve.sh stop, mark --passed, cleanup --name $SELF --apply; verify"
}

self_test() {
	[ -n "$BIN_SHA" ] || refuse "self-test needs --bin-sha (the filled plan's homelabfs)"
	owned tester-make "$TJAIL" "$THEND" "$TJEND"
	[ "$APPLY" = 1 ] || { self_test_dry; return 0; }
	verify || fail "self-test: the server jail is not as planned"
	[ -f "$SERVE" ] || fail "self-test: $SERVE is not staged"
	[ ! -e "$RUNDIR/$SELF" ] || fail "self-test: $RUNDIR/$SELF exists (an earlier self-test failed; kept for inspection)"
	journal "intent self-test"
	trap self_end EXIT
	trap 'exit 1' INT TERM HUP PIPE
	pair_remove "$TJAIL" "$THEND" "$TJEND" || exit 1
	srv volume-init --bin-sha "$BIN_SHA" || fail "self-test: volume-init in the jail"
	srv start || fail "self-test: no server in the jail"
	tester_make
	tester_checks || fail "self-test (BAD lines above)"
	tester_gone || exit 1
	srv stop --pin clear || fail "self-test: the server did not stop cleanly"
	trap - EXIT
	srv mark --passed
	srv cleanup --pin clear || fail "self-test: $RUNDIR/$SELF not removed"
	verify || fail "self-test: the server jail changed"
	journal "result self-test rc=0"
	say "PASS self-test"
}

status() {
	if module_loaded; then say "if_epair: loaded"; else say "if_epair: not loaded"; fi
	for x in "$JAIL" "$TJAIL"; do
		if jail_up "$x"; then say "jail $x: path $(jls -j "$x" path), interfaces $(ifconfig -j "$x" -l)"; else say "jail $x: absent"; fi
	done
	for x in "$HEND" "$JEND" "$THEND" "$TJEND"; do
		if on_host "$x"; then say "on f3: $x"; fi
	done
	say "members of $BRIDGE: $(bridge_members | tr '\n' ' ')"
	! jail_up "$JAIL" || jail_processes | sed 's/^/process: /'
	[ ! -e "$PINNED" ] || say "PINNED marker: $(head -n 1 "$PINNED")"
	[ ! -f "$JOURNAL" ] || sed 's/^/journal: /' "$JOURNAL"
}

main() {
	parse "$@"
	case $ACTION in
	dry-run | verify | status) [ "$APPLY" = 0 ] || refuse "$ACTION is read-only; it takes no --apply" ;;
	esac
	if [ "$APPLY" = 1 ]; then
		umask 077
		mkdir -p "$KEEP"
	else
		say "DRY RUN: nothing is changed (add --apply)"
	fi
	case $ACTION in
	dry-run | apply) apply_jail ;;
	verify) verify ;;
	self-test) self_test ;;
	rollback) rollback ;;
	status) status ;;
	*) usage ;;
	esac
	dry_run_end $?
}

# dry_run_end RC (task bc5): a dry run that passed ends with its own line,
# never the PASS line of an apply; verify and status only read. Returns RC.
dry_run_end() {
	case $ACTION in verify | status) return "$1" ;; esac
	[ "$1" != 0 ] || [ "$APPLY" = 1 ] || say "RESULT DRY RUN $ACTION: nothing was done"
	return "$1"
}

main "$@"
