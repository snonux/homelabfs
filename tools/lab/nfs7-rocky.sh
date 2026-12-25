#!/bin/bash
# nfs7-rocky.sh (task a55 phase 2): Rocky's side of the NFS7 window.
# docs/lab/NFS7-window-plan.md sections 4 and 5a, steps W1, W5c and W9.
#
# Runs as root on Rocky, always on stdin, so no command line there names it:
#     ssh -o StrictHostKeyChecking=yes -o HostKeyAlias=rocky \
#         -o UserKnownHostsFile=docs/lab/rocky-known_hosts root@rocky.lan \
#         'bash -s -- ACTION --run RUN [--apply]' < tools/lab/nfs7-rocky.sh
#
# Actions (a dry run unless --apply; a dry run prints every changing command
# with its inputs and runs only read-only checks):
#   dry-run        the read-only checks of prep-packages and prep-net
#   lan-pin        W1 (B1): /etc/systemd/network/10-hfs-lan.link names the
#                  NIC with MAC 58:9c:fc:4c:38:84 enp0s5 for good (vm-bhyve
#                  puts network1 at 0:5:1, slot 5 turns multi-function and
#                  systemd would name the LAN NIC enp0s5f0), and the LAN
#                  connection holding 10.20.0.123 is bound by that MAC
#                  instead of the name. Nothing is renamed or reactivated
#                  until the next boot (W1b proves it)
#   lan-check      read-only: enp0s5 holds 10.20.0.123, named by the .link
#                  file (udev ID_NET_LINK_FILE), connection bound by MAC,
#                  nothing listening on port 111 (R1);
#                  with --with-nic also the interface with MAC
#                  58:9c:fc:0a:55:02, one, not enp0s5 (W5b: the initramfs
#                  names the LAN NIC enp0s5f0 once slot 5 has two functions,
#                  the real root's udev renames it by the .link file)
#   lan-unpin      lan-pin's rollback: refused while network1 is present;
#                  restores the connection's name binding, removes the
#                  .link file and nm-private's drop-in; takes effect at the
#                  next clean reboot
#   nm-private     W1 (B6, window r5): the NetworkManager drop-in
#                  conf.d/90-hfs-nfs7-private.conf, no-auto-default for the
#                  private card's MAC 58:9c:fc:0a:55:02 only (never *), so NM
#                  makes no DHCP default profile on it at boot; and, if the
#                  card is there, removes the default profile NM already made
#                  on it (an in-memory profile under /run). Any other profile
#                  on the card is refused; the LAN connection is never touched
#   boot-check     read-only (W5b, B6): waits while NetworkManager-wait-online
#                  or wg-quick@wg0 still starts (at most 120 s), then: no NM
#                  connection and no IPv4 on the private card, which has MTU
#                  1500 (its link may be up); wait-online succeeded in under
#                  30 s; wg-quick@wg0 active within 45 s of boot
#   prep-packages  W1: stock nfs-utils from Rocky's own repositories; the
#                  transaction is refused if it would install or update a
#                  kernel*, grub2*, systemd*, selinux-policy* or dracut*
#                  package, or use another repository; nothing is enabled,
#                  and rpcbind, if this transaction installs it, is
#                  disabled and stopped (R1); then nothing may listen on 111
#   prep-net       W5c: NetworkManager connection hfsnfs on the interface
#                  with MAC 58:9c:fc:0a:55:02 (172.31.254.2/24, never the
#                  default route, no autoconnect) and the runtime-only
#                  nftables table inet hfsnfs7; then the W5c checks
#   rollback       refused while the pin holds (exit 3); else delete the
#                  table and the connection this run made; with --packages
#                  also `dnf history undo` of this run's own transaction
#                  (which removes the rpcbind it disabled); without it,
#                  rpcbind stays disabled; nm-private's drop-in stays with
#                  the NIC (section 9; lan-unpin removes it)
#   status         read-only state and this run's journal
#   pin-check      section 5a: any NFS mount from 172.31.254.1 in any mount
#                  namespace (every /proc/PID/mountinfo). Exit 3 while it
#                  holds, 0 when not; with --apply it also writes the
#                  marker /var/tmp/hfs-nfs7-PINNED (naming the run and the
#                  mounts) and removes this run's marker once released; any read failure is exit 2 (callers treat it as
#                  pinned), and names the PID and why. A zombie (State Z
#                  or X) holds no mount namespace; one whose main thread
#                  ended while another lives: its live threads' tables
#                  count (task pc5)
#
# A passing dry run ends "RESULT DRY RUN ACTION: nothing was done", exit 0.
#
# Journal: /var/tmp/hfs-nfs7-keep/RUN/rocky.journal, "intent STEP" before
# and "result STEP rc=N" after each apply, so rollback can resume an apply
# that was cut short. Exit status: 0 done, 1 failed (STOP), 2 refused or
# usage, 3 pinned. Never: firewalld changes, a reboot, a service start.
#
# A canary (task rk5, docs/design/Canary-plan.md) is a run named
# canary-YYYYMMDD-rN. It takes only what a canary does on Rocky: prep-net,
# rollback without --packages, status, pin-check, lan-check and boot-check.
# The packages, the LAN pin and the NetworkManager drop-in are the window's
# (W1) and stay as it left them: for a canary those actions are refused before
# anything is read. For a run named nfs7-* nothing differs.
set -euo pipefail

ROOT=
PROC=$ROOT/proc
KEEP_BASE=$ROOT/var/tmp/hfs-nfs7-keep
MARKER=$ROOT/var/tmp/hfs-nfs7-PINNED
MAC=58:9c:fc:0a:55:02
F3=172.31.254.1
ME=172.31.254.2/24
TABLE=hfsnfs7
CONN=hfsnfs
PORT=32049
LAN_IP=10.20.0.123
LAN_IF=enp0s5
LAN_MAC=58:9c:fc:4c:38:84
LINK=$ROOT/etc/systemd/network/10-hfs-lan.link
NMCONF=$ROOT/etc/NetworkManager/conf.d/90-hfs-nfs7-private.conf
NM_RUN=/run/NetworkManager/system-connections/
BOOT_WAIT=${HFS_NFS7_BOOT_WAIT:-120}

APPLY=0 RUN='' PACKAGES=0 ACTION='' WITH_NIC=0 LAN_UUID=''

# usage: a window's line as it always was; the canary's own only for a name
# that begins like one.
usage() {
	case $RUN in
	canary*) echo "Usage: nfs7-rocky.sh {prep-net|rollback|status|pin-check|lan-check|boot-check} --run canary-YYYYMMDD-rN [--apply] [--with-nic]" >&2 ;;
	*) echo "Usage: nfs7-rocky.sh {dry-run|prep-packages|prep-net|rollback|status|pin-check|lan-pin|lan-check|lan-unpin|nm-private|boot-check} --run nfs7-YYYYMMDD-rN [--apply] [--packages] [--with-nic]" >&2 ;;
	esac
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
journaled() { [ -f "$JOURNAL" ] && grep -q " intent $1\( \|\$\)" "$JOURNAL"; }
cmd() {
	say "+ $*"
	[ "$APPLY" = 1 ] || return 0
	"$@"
}

parse() {
	ACTION=${1-}
	[ $# -gt 0 ] && shift
	while [ $# -gt 0 ]; do
		case $1 in
		--apply) APPLY=1 ;;
		--packages) PACKAGES=1 ;;
		--with-nic) WITH_NIC=1 ;;
		--run)
			[ $# -ge 2 ] || usage
			RUN=$2
			shift
			;;
		*) usage ;;
		esac
		shift
	done
	[[ $RUN =~ ^(nfs7|canary)-[0-9]{8}-r[0-9]{1,3}$ ]] || usage
	[[ $RUN != canary-* ]] || canary_may
	KEEP=$KEEP_BASE/$RUN
	JOURNAL=$KEEP/rocky.journal
}

# canary_may: what a canary may ask of Rocky. Everything else is W1's.
canary_may() {
	case $ACTION in
	prep-net | rollback | status | pin-check | lan-check | boot-check) ;;
	*) refuse "a canary does not $ACTION on Rocky: packages, the LAN pin and the drop-in are the window's and stay" ;;
	esac
	[ "$PACKAGES" = 0 ] || refuse "a canary installed no package: rollback takes no --packages"
}

# proc_state DIR: the State letter in DIR/status (of a process or a thread),
# empty when it cannot be read.
proc_state() { awk '$1 == "State:" { print $2; exit }' "$1/status" 2>/dev/null || true; }

# mounts_in DIR LABEL: "ns LABEL mountpoint source" for every NFS mount from
# F3 in DIR/mountinfo; on a failed read status 1, and REASON says why.
mounts_in() {
	local f=$1/mountinfo ns
	REASON=
	if [ ! -f "$f" ]; then
		REASON='not a regular file'
	elif [ ! -r "$f" ]; then
		REASON='not readable'
	else
		ns=$(readlink "$1/ns/mnt" 2>/dev/null) || ns='?'
		awk -v ns="$ns" -v pid="$2" -v src="$F3:" '{
			for (i = 1; i <= NF; i++) if ($i == "-") break
			if ($(i+1) ~ /^nfs4?$/ && index($(i+2), src) == 1) print ns, pid, $5, $(i+2)
		}' "$f" 2>"$TMP/pin.err" && return 0
		REASON=$(tail -n 1 "$TMP/pin.err" 2>/dev/null) || REASON=
		REASON=${REASON##*: }
		REASON=${REASON:-read failed}
	fi
	return 1
}

# pin_one DIR LABEL process|thread (task pc5): the mounts of one process or
# thread. A zombie or dead one (State Z or X) holds no mount namespace, and a
# zombie's mountinfo exists, passes -r and gives EINVAL; but a process whose
# main thread ended while another thread lives shows Z too, so for a process
# the tables of its live threads count (label PID/TID). Read the state again
# after a failed read: it may have become a zombie or ended in between. Any
# other failure is "UNREADABLE LABEL: reason (state S)": fail closed. A live
# process's threads count too where their namespace is not the process's.
pin_one() {
	local dir=$1 label=$2 kind=$3 st
	st=$(proc_state "$dir")
	case $st in Z | X) [ "$kind" = thread ] || pin_threads "$dir" "$label"; return 0 ;; esac
	[ -e "$dir/mountinfo" ] || return 0 # it ended
	if ! mounts_in "$dir" "$label"; then
		[ -e "$dir/mountinfo" ] || return 0
		st=$(proc_state "$dir")
		case $st in Z | X) [ "$kind" = thread ] || pin_threads "$dir" "$label"; return 0 ;; esac
		[ -e "$dir/mountinfo" ] || return 0
		echo "UNREADABLE $label: $REASON (state ${st:-unknown})"
	fi
	[ "$kind" = thread ] || pin_threads "$dir" "$label" live
}

# pin_threads DIR PID [live]: the threads of a process whose main thread ended.
# live (batch review 8, N5; was guestgate-pins.sh of 5d5): those of a live
# process whose mount namespace is not the process's, since one thread can hold
# a mount in a namespace of its own. The comparison is the shell's own, without
# a process for each thread; a namespace that cannot be compared is read. A
# task that is there but cannot be listed is unreadable; none at all means no
# other thread (Linux always has one: the fakes of the tests may not).
pin_threads() {
	local t
	if [ -n "${3-}" ] && [ ! -e "$1/task" ] && [ ! -L "$1/task" ]; then return 0; fi
	if [ ! -d "$1/task" ] || [ ! -r "$1/task" ] || [ ! -x "$1/task" ]; then
		[ -e "$1" ] || return 0 # it ended
		if [ -n "${3-}" ]; then
			echo "UNREADABLE $2: $1/task cannot be read (state $(proc_state "$1"))"
		else
			echo "UNREADABLE $2: its main thread ended and $1/task cannot be read (state Z)"
		fi
		return 0
	fi
	for t in "$1"/task/[0-9]*; do
		[ -e "$t" ] || continue
		if [ -n "${3-}" ]; then
			[ "${t##*/}" != "${1##*/}" ] || continue
			[ ! "$t/ns/mnt" -ef "$1/ns/mnt" ] || continue
		fi
		pin_one "$t" "$2/${t##*/}" thread
	done
}

# pin_mounts: "ns pid mountpoint source" for every NFS mount from F3 seen in
# any process's (or live thread's) mountinfo, one line per namespace and
# mount point, after an "UNREADABLE ..." line for each that cannot be read.
pin_mounts() {
	local all dir
	compgen -G "$PROC/[0-9]*/mountinfo" >/dev/null || return 2
	all=$(for dir in "$PROC"/[0-9]*; do pin_one "$dir" "${dir##*/}" process; done)
	grep '^UNREADABLE ' <<<"$all" || true
	{ grep -v '^UNREADABLE ' <<<"$all" || true; } | sed '/^$/d' | sort -u -k1,1 -k3,3
}

# pin_check: 0 not pinned, 3 pinned, 2 cannot tell (fail closed). With a
# run, the marker names the run while pinned and goes once it is released.
pin_check() {
	local mounts rc=0
	mounts=$(pin_mounts) || rc=$?
	if [ "$rc" != 0 ]; then
		say "PIN-CHECK FAILED: no readable $PROC/PID/mountinfo; treat as pinned"
		return 2
	fi
	# A table that cannot be read, of a process or thread that lives, may
	# hide a mount: fail closed, and name each with its reason.
	if grep -q '^UNREADABLE ' <<<"$mounts"; then
		sed -n 's/^UNREADABLE \(.*\)$/PIN-CHECK FAILED: cannot read the mount table of \1; treat as pinned/p' <<<"$mounts"
		return 2
	fi
	if [ -n "$mounts" ]; then
		printf '%s\n' "$mounts" | sed 's/^/PIN /'
		if [ -n "$RUN" ] && [ "$APPLY" = 1 ]; then
			printf 'PINNED run %s since %s\n%s\n' "$RUN" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$mounts" >"$MARKER"
		fi
		say "RESULT PINNED: Rocky must not be stopped or rebooted; no rollback or cleanup"
		return 3
	fi
	if [ "$APPLY" = 1 ] && [ -f "$MARKER" ] && grep -q "^PINNED run $RUN " "$MARKER"; then
		rm -f "$MARKER"
		say "marker $MARKER removed: no mount from $F3 is left"
	fi
	say "RESULT NOT PINNED"
	return 0
}

# --- W1: packages ------------------------------------------------------------

last_dnf_id() { dnf history info last 2>/dev/null | awk '/^Transaction ID/ {print $NF; exit}'; }

# check_transaction FILE: refuse a dnf --assumeno listing that does more than
# install nfs-utils and its hard dependencies from Rocky's own repositories.
check_transaction() {
	awk '
		/^Transaction Summary/ { body = 0 }
		/^(Installing|Installing dependencies|Installing weak dependencies):/ { body = 1; next }
		/^[A-Z][A-Za-z ]*:$/ { if (body || started) { print "section " $0; bad = 1 }; next }
		/^ Package / { started = 1; next }
		body && /^ [^ ]/ {
			if (NF < 5) { print "unparsed row:" $0; bad = 1; next }
			if ($1 ~ /^(kernel|grub2|systemd|selinux-policy|dracut)/) { print "forbidden package " $1; bad = 1 }
			if ($4 != "baseos" && $4 != "appstream") { print "repository " $4 " for " $1; bad = 1 }
			if ($1 == "nfs-utils") nfs = 1
		}
		END { if (!nfs) { print "nfs-utils not in the transaction"; bad = 1 }; exit bad }
	' "$1"
}

# rpcbind_off LIST (R1): rpcbind comes in as a hard dependency of nfs-utils,
# and Rocky's preset (90-default.preset: enable rpcbind.*) enables it. The
# client mounts with vers=3, fixed port and mountport and nolock, so it
# needs no local portmapper: when this run's transaction installs rpcbind,
# disable and stop it at once. A rpcbind that was there before is left.
rpcbind_off() {
	if ! grep -Eq '^ rpcbind ' "$1"; then
		say "rpcbind is not installed by this transaction: left as it is"
		return 0
	fi
	journal "intent rpcbind-off"
	cmd systemctl disable --now rpcbind.socket rpcbind.service
	[ "$APPLY" = 1 ] || return 0
	journal "result rpcbind-off rc=0"
}

# no_portmapper: nothing listens on port 111 (TCP or UDP).
no_portmapper() {
	local l
	l=$(ss -Hlntu '( sport = :111 )') || return 1
	[ -z "$l" ] || { say "port 111: $l"; return 1; }
}

prep_packages() {
	local before after list=$TMP/dnf-assumeno.txt why
	[ "$APPLY" = 0 ] || list=$KEEP/dnf-assumeno.txt
	if rpm -q nfs-utils; then
		say "nfs-utils already installed; nothing to do"
		journal "result prep-packages rc=0 installed-before"
	else
		dnf --assumeno install --setopt=install_weak_deps=False nfs-utils >"$list" 2>&1 || true
		cat "$list"
		why=$(check_transaction "$list") || fail "dnf transaction refused (W1): $why"
		before=$(last_dnf_id)
		journal "intent prep-packages before_id=${before:-none}"
		cmd dnf -y install --setopt=install_weak_deps=False nfs-utils
		if [ "$APPLY" = 1 ]; then
			after=$(last_dnf_id)
			[ -n "$after" ] && [ "$after" != "$before" ] || fail "no new dnf history transaction"
			journal "result prep-packages rc=0 dnf_id=$after"
		fi
		rpcbind_off "$list"
		[ "$APPLY" = 1 ] || return 0
	fi
	[ "$APPLY" = 1 ] || return 0
	rpm -q nfs-utils
	command -v mount.nfs >/dev/null || [ -x /usr/sbin/mount.nfs ] || fail "mount.nfs missing"
	needs-restarting -r || fail "needs-restarting -r asks for a reboot (W1 STOP)"
	systemctl is-enabled nfs-server rpcbind rpc-statd || true
	no_portmapper || fail "rpcbind listens on port 111 after W1 (R1)"
	say "PASS prep-packages"
}

# --- W5c: interface and filter -------------------------------------------------

# if_with_mac MAC: the interface(s) carrying MAC (case does not matter).
if_with_mac() {
	ip -o link show | awk -v m="$1" '{for (i = 1; i < NF; i++) if ($i == "link/ether" && tolower($(i+1)) == tolower(m)) {n = $2; sub(/:$/, "", n); sub(/@.*/, "", n); print n}}'
}
new_if() { if_with_mac "$MAC"; }
conn_exists() { grep -qx "$CONN" <<<"$(nmcli -t -f NAME connection show)"; }
table_exists() { nft list table inet "$TABLE" >/dev/null 2>&1; }

# low_chains: base chains (forward, input, output) of other tables with a
# priority below -300. Symbolic priorities are resolved (raw -300, mangle
# -150, dstnat -100, filter 0, security 50, srcnat 100); a priority that is
# missing or cannot be resolved is printed as "?" (fail closed).
low_chains() {
	nft -a list chains | awk -v mine="$TABLE" '
		BEGIN { v["raw"] = -300; v["mangle"] = -150; v["dstnat"] = -100; v["filter"] = 0; v["security"] = 50; v["srcnat"] = 100 }
		$1 == "table" { t = $3; next }
		$1 == "chain" { c = $2; next }
		$1 == "type" && t != mine {
			h = ""; p = 0
			for (i = 1; i <= NF; i++) { if ($i == "hook") { h = $(i+1); sub(/;$/, "", h) } if ($i == "priority") p = i }
			if (h != "forward" && h != "input" && h != "output") next
			s = p ? $(p+1) : ""; sub(/;$/, "", s)
			if (!(s in v) && s !~ /^-?[0-9]+$/) { print t, c, h, "?"; next }
			n = (s in v) ? v[s] : s + 0
			if ($(p+2) == "+") { o = $(p+3); sub(/;$/, "", o); n += o }
			if ($(p+2) == "-") { o = $(p+3); sub(/;$/, "", o); n -= o }
			if (n < -300) print t, c, h, n
		}'
}

# nft_file IFNAME: the table. One statement per line, and no chain named fwd,
# a reserved word: nft 1.0.9 refused the first form (fill r7's review). W0
# and the rehearsal parse and load this same text.
# They cut this function out of the script up to its first line "}", so the
# table is indented.
nft_file() {
	cat <<EOF
  table inet $TABLE {
    chain forw {
      type filter hook forward priority -300; policy accept;
      ip daddr 172.31.254.0/24 counter drop
      oifname "$1" counter drop
    }
    chain in {
      type filter hook input priority -300; policy accept;
      iifname "$1" ct state established,related accept
      iifname "$1" counter drop
    }
    chain out {
      type filter hook output priority -300; policy accept;
      oifname "$1" ip daddr $F3 tcp sport 1-1023 tcp dport $PORT accept
      oifname "$1" ip daddr $F3 icmp type echo-request accept
      oifname "$1" counter drop
    }
  }
EOF
}

out_drops() { nft list chain inet "$TABLE" out | awk '/counter/ && /drop/ {for (i = 1; i <= NF; i++) if ($i == "packets") print $(i+1)}' | tail -n 1; }

prep_net_conn() {
	local ifname=$1
	if conn_exists; then
		journaled prep-net-conn || fail "connection $CONN exists and this run did not make it"
		say "connection $CONN already made by this run"
	else
		grep -q inet <<<"$(ip -o -4 addr show dev "$ifname")" && fail "$ifname already has an IPv4 address"
		journal "intent prep-net-conn ifname=$ifname"
		cmd nmcli connection add type ethernet ifname "$ifname" con-name "$CONN" ipv4.method manual \
			ipv4.addresses "$ME" ipv4.never-default yes ipv6.method disabled connection.autoconnect no
	fi
	cmd nmcli connection up "$CONN"
	journal "result prep-net-conn rc=0"
}

prep_net_table() {
	local ifname=$1 file=$KEEP/$TABLE.nft low
	low=$(low_chains) || fail "nft -a list chains failed"
	[ -z "$low" ] || fail "base chains below priority -300 exist: $low"
	if table_exists; then
		journaled prep-net-nft || fail "table inet $TABLE exists and this run did not make it"
		say "table inet $TABLE already loaded by this run"
	else
		# Parsed first, in a dry run too; -c changes nothing.
		nft_file "$ifname" | nft -c -f - || fail "nft does not accept the table"
		[ "$APPLY" = 0 ] || nft_file "$ifname" >"$file"
		say "+ nft -f $file <<"
		nft_file "$ifname"
		journal "intent prep-net-nft"
		if [ "$APPLY" = 1 ] && ! nft -f "$file"; then
			journal "result prep-net-nft rc=1"
			fail "nft -f $file failed (atomic: no table was loaded)"
		fi
	fi
	journal "result prep-net-nft rc=0"
}

prep_net_verify() {
	local ifname=$1 before after
	ping -c 3 -W 2 "$F3" || fail "ping $F3"
	grep -q "dev $ifname " <<<"$(ip route get "$F3")" || fail "route to $F3 does not use $ifname"
	grep -q "dev $ifname" <<<"$(ip route show default)" && fail "default route uses $ifname"
	before=$(out_drops)
	# socat, because Rocky has no nc (fill r7's W0). Exit 0 means connected.
	# Any other exit, a broken probe included, must also raise the counter.
	if timeout 10 socat -u OPEN:/dev/null "TCP4:$F3:$PORT,sourceport=40000,connect-timeout=3"; then
		fail "a connection from unreserved port 40000 reached $F3:$PORT"
	fi
	after=$(out_drops)
	[ "${after:-0}" -gt "${before:-0}" ] || fail "the out drop counter did not rise ($before -> $after)"
	nft list table inet "$TABLE"
	say "PASS prep-net ($ifname, drops $before -> $after)"
}

prep_net() {
	local ifname
	ifname=$(new_if)
	[ -n "$ifname" ] || fail "no interface with MAC $MAC (W5b)"
	[ "$(printf '%s\n' "$ifname" | wc -l)" = 1 ] || fail "more than one interface with MAC $MAC"
	say "interface $ifname (MAC $MAC)"
	prep_net_conn "$ifname"
	prep_net_table "$ifname"
	[ "$APPLY" = 1 ] || return 0
	prep_net_verify "$ifname"
}

# --- W1 (B1): the LAN name pin ------------------------------------------------

link_text() {
	printf '%s\n' "# HomelabFS NFS7 (task a55, plan W1): keep Rocky's LAN NIC named $LAN_IF" \
		"# when network1 makes PCI slot 5 multi-function. Rollback: nfs7-rocky.sh" \
		"# lan-unpin (only once network1 is gone), then a clean reboot." \
		'[Match]' "MACAddress=$LAN_MAC" '' '[Link]' "Name=$LAN_IF"
}

# lan_facts: 10.20.0.123 on enp0s5 with the LAN MAC, and the UUID of the
# NetworkManager connection active there (LAN_UUID). Read-only.
lan_facts() {
	local ifn
	ifn=$(ip -o -4 addr show | awk -v ip="$LAN_IP/" 'index($4, ip) == 1 {print $2}')
	[ "$ifn" = "$LAN_IF" ] || fail "$LAN_IP is on '${ifn:-nothing}', not on $LAN_IF"
	[ "$(if_with_mac "$LAN_MAC")" = "$LAN_IF" ] || fail "$LAN_IF does not carry MAC $LAN_MAC"
	LAN_UUID=$(nmcli -g GENERAL.CON-UUID device show "$LAN_IF")
	[ -n "$LAN_UUID" ] || fail "no NetworkManager connection is active on $LAN_IF"
}
# nm_get FIELD: one property of the LAN connection, unescaped.
nm_get() { nmcli -g "$1" connection show "$LAN_UUID" | sed 's/\\//g'; }
lower() { tr '[:upper:]' '[:lower:]'; }

# link_state: ours (the exact file), absent, or FAIL for anything that could
# name the NIC first: another file there, or an earlier .link file.
link_state() {
	local d f
	for d in "$ROOT/etc/systemd/network" "$ROOT/run/systemd/network" "$ROOT/usr/lib/systemd/network"; do
		for f in "$d"/*.link; do
			[ -e "$f" ] && [ "$f" != "$LINK" ] || continue
			[[ ${f##*/} > ${LINK##*/} ]] || fail "$f sorts before ${LINK##*/} and may name the NIC first"
		done
	done
	[ -e "$LINK" ] || { echo absent; return 0; }
	[ "$(cat "$LINK")" = "$(link_text)" ] || fail "$LINK exists with other content; this run did not make it"
	echo ours
}

lan_pin() {
	local link ifn mac match
	lan_facts
	link=$(link_state) || exit 1
	ifn=$(nm_get connection.interface-name) mac=$(nm_get 802-3-ethernet.mac-address | lower)
	match=$(nm_get match.interface-name)
	[ -z "$match" ] || fail "connection $LAN_UUID has match.interface-name=$match: a binding this plan does not model"
	[ -z "$mac" ] || [ "$mac" = "$LAN_MAC" ] || fail "connection $LAN_UUID is bound to another MAC $mac"
	say "LAN: $LAN_IP on $LAN_IF ($LAN_MAC), connection $LAN_UUID if=${ifn:-none} mac=${mac:-none}"
	if [ "$link" = ours ]; then
		say "$LINK already in place"
	else
		journal "intent lan-link"
		say "+ install -m 0644 $LINK <<"
		link_text
		if [ "$APPLY" = 1 ]; then
			[ -d "${LINK%/*}" ] || install -d -m 0755 "${LINK%/*}"
			link_text >"$KEEP/10-hfs-lan.link"
			install -m 0644 "$KEEP/10-hfs-lan.link" "$LINK"
		fi
		journal "result lan-link rc=0"
	fi
	if [ "$mac" = "$LAN_MAC" ]; then
		say "connection $LAN_UUID already bound by MAC"
	else
		journal "intent lan-conn uuid=$LAN_UUID if=${ifn:-none} mac=none"
		cmd nmcli connection modify "$LAN_UUID" 802-3-ethernet.mac-address "$LAN_MAC" connection.interface-name ""
		journal "result lan-conn rc=0"
	fi
	say "PASS lan-pin (applies at the next boot: W1b)"
}

lan_check() {
	local file nic
	lan_facts
	[ "$(link_state)" = ours ] || fail "$LINK is missing"
	file=$(udevadm info -q property "/sys/class/net/$LAN_IF" | sed -n 's/^ID_NET_LINK_FILE=//p')
	[ "$file" = /etc/systemd/network/10-hfs-lan.link ] || fail "$LAN_IF was not named by 10-hfs-lan.link (ID_NET_LINK_FILE=${file:-none})"
	[ "$(nm_get 802-3-ethernet.mac-address | lower)" = "$LAN_MAC" ] || fail "connection $LAN_UUID is not bound by MAC $LAN_MAC"
	no_portmapper || fail "rpcbind listens on port 111 (R1: W1 disabled it; nothing may enable it again)"
	lsinitrd 2>/dev/null | grep -E '\.link$|virtio_net' | sed 's/^/initramfs: /' || true
	if [ "$WITH_NIC" = 1 ]; then
		nic=$(new_if)
		[ -n "$nic" ] || fail "no interface with MAC $MAC (network1)"
		if [ "$(wc -l <<<"$nic")" != 1 ] || [ "$nic" = "$LAN_IF" ]; then
			fail "MAC $MAC is on '$(tr '\n' ' ' <<<"$nic")', not on one interface other than $LAN_IF"
		fi
		say "network1: $nic (MAC $MAC)"
	fi
	say "PASS lan-check: $LAN_IP on $LAN_IF ($LAN_MAC), named by $file, connection $LAN_UUID bound by MAC"
}

lan_unpin() {
	local line uuid ifn
	[ -z "$(new_if)" ] || refuse "network1 (MAC $MAC) is present: without the pin systemd would rename $LAN_IF to ${LAN_IF}f0 at the next boot; roll back W3 first"
	line=$(sed -n 's/.* intent lan-conn \(uuid=.*\)$/\1/p' "$JOURNAL" 2>/dev/null | tail -n 1)
	if [ -n "$line" ]; then
		uuid=${line#uuid=} ifn=${line#* if=}
		uuid=${uuid%% *} ifn=${ifn%% *}
		[ "$ifn" != none ] || ifn=''
		journal "intent lan-unconn uuid=$uuid"
		cmd nmcli connection modify "$uuid" connection.interface-name "$ifn" 802-3-ethernet.mac-address ""
		journal "result lan-unconn rc=0"
	fi
	if journaled lan-link && [ "$(link_state)" = ours ]; then
		journal "intent lan-unlink"
		cmd rm -f "$LINK"
		journal "result lan-unlink rc=0"
	fi
	if journaled nm-conf && [ -e "$NMCONF" ] && [ "$(cat "$NMCONF")" = "$(nm_text)" ]; then
		journal "intent nm-unconf"
		cmd rm -f "$NMCONF"
		journal "result nm-unconf rc=0"
	fi
	say "PASS lan-unpin: takes effect at the next clean reboot of Rocky (vms.sh stop-rocky, start-rocky; never forced)"
}

# --- W1 and W5b (B6, window r5): NetworkManager on the private card -----------

nm_text() {
	printf '%s\n' "# HomelabFS NFS7 (task a55, B6): no NetworkManager default profile on the" \
		"# private NFS7 card (MAC $MAC) only; W5c makes its profile. Rollback:" \
		"# nfs7-rocky.sh lan-unpin (only once network1 is gone)." '[main]' "no-auto-default+=mac:$MAC"
}

# nm_on_card IFNAME: "uuid<TAB>device<TAB>file<TAB>name" of every NetworkManager
# connection active on IFNAME (nmcli -t: NAME last, it may hold a colon).
nm_on_card() {
	local uuid dev file name
	while IFS=: read -r uuid dev file name; do
		[ "$dev" = "$1" ] && printf '%s\t%s\t%s\t%s\n' "$uuid" "$dev" "$file" "$name"
	done <<<"$(nmcli -t -f UUID,DEVICE,FILENAME,NAME connection show)"
	return 0
}

nm_conf() {
	if [ -e "$NMCONF" ]; then
		[ "$(cat "$NMCONF")" = "$(nm_text)" ] || fail "$NMCONF exists with other content; this run did not make it"
		say "$NMCONF already in place"
		return 0
	fi
	journal "intent nm-conf"
	say "+ install -m 0644 $NMCONF <<"
	nm_text
	if [ "$APPLY" = 1 ]; then
		nm_text >"$KEEP/${NMCONF##*/}"
		install -D -m 0644 "$KEEP/${NMCONF##*/}" "$NMCONF"
	fi
	journal "result nm-conf rc=0"
}

# nm_private: the drop-in (read by NetworkManager at its next start, W1b),
# then NM's default profile on the card, if the card is there, removed.
nm_private() {
	local nic uuid dev file name
	nm_conf
	nic=$(new_if)
	if [ -z "$nic" ]; then
		say "no interface with MAC $MAC: no NetworkManager profile to remove"
		say "PASS nm-private"
		return 0
	fi
	if [ "$(wc -l <<<"$nic")" != 1 ] || [ "$nic" = "$LAN_IF" ]; then
		fail "MAC $MAC is on '$(tr '\n' ' ' <<<"$nic")'"
	fi
	while IFS=$'\t' read -r uuid dev file name; do
		[ -n "$uuid" ] || continue
		if [ "$name" = "$CONN" ] && journaled prep-net-conn; then
			say "connection $CONN on $nic: made by this run (W5c), kept"
		elif [ "${file#"$NM_RUN"}" != "$file" ]; then
			journal "intent nm-auto-del uuid=$uuid"
			cmd nmcli connection delete "$uuid"
			journal "result nm-auto-del rc=0"
		else
			fail "connection '$name' ($uuid, $file) on $nic is not NetworkManager's default profile; left as it is"
		fi
	done <<<"$(nm_on_card "$nic")"
	say "PASS nm-private ($nic)"
}

# unit_prop SHOW UNIT KEY: one property of UNIT in `systemctl show` output.
unit_prop() {
	awk -v u="$2" -v k="$3=" 'BEGIN {RS = ""; FS = "\n"}
		{id = ""; v = ""; for (i = 1; i <= NF; i++) {if ($i == "Id=" u) id = u; if (index($i, k) == 1) v = substr($i, length(k) + 1)}
		 if (id != "") print v}' <<<"$1"
}

boot_units() {
	systemctl show -p Id -p ActiveState -p Result -p ExecMainStartTimestampMonotonic -p ExecMainExitTimestampMonotonic \
		-p ActiveEnterTimestampMonotonic NetworkManager-wait-online.service wg-quick@wg0.service
}

# boot_check (W5b, read-only): what window r5 lacked. Each failure is printed.
boot_check() {
	local units w=NetworkManager-wait-online.service g=wg-quick@wg0.service nic t0 t1 wg bad=0 i
	for ((i = 0; ; i += 5)); do
		units=$(boot_units) || fail "systemctl show failed"
		# Wait while wait-online or wg0 still starts (review round 1: wg0
		# activating right after wait-online's exit is no late boot).
		if { [ "$(unit_prop "$units" "$w" ActiveState)" != activating ] && [ "$(unit_prop "$units" "$g" ActiveState)" != activating ]; } ||
			[ "$i" -ge "$BOOT_WAIT" ]; then break; fi
		sleep 5
	done
	nic=$(new_if)
	if [ -n "$nic" ]; then
		grep -q " mtu 1500 " <<<"$(ip -o link show | grep "^[0-9]*: ${nic}[:@]")" || { say "boot-check: $nic has no MTU 1500"; bad=1; }
		# Section 6 W5b: no NM connection and no IPv4 on the private card;
		# its link may be up (NM raises it with no profile, r5).
		if grep -q inet <<<"$(ip -o -4 addr show dev "$nic")"; then
			say "boot-check: $nic has an IPv4 address before W5c (none expected)"
			bad=1
		fi
		if [ -n "$(nm_on_card "$nic")" ]; then
			say "boot-check: NetworkManager connection on the private card $nic: $(nm_on_card "$nic" | cut -f4 | tr '\n' ' ')"
			bad=1
		fi
	fi
	t0=$(unit_prop "$units" "$w" ExecMainStartTimestampMonotonic) t1=$(unit_prop "$units" "$w" ExecMainExitTimestampMonotonic)
	if [ "$(unit_prop "$units" "$w" Result)" != success ] || [ "$(unit_prop "$units" "$w" ActiveState)" != active ]; then
		say "boot-check: $w $(unit_prop "$units" "$w" ActiveState), result $(unit_prop "$units" "$w" Result)"
		bad=1
	elif ! [[ $t0 =~ ^[0-9]+$ && $t1 =~ ^[0-9]+$ ]] || [ $((t1 - t0)) -ge 30000000 ]; then
		say "boot-check: $w took ${t0:-?}..${t1:-?} us (30 s or more, or unreadable)"
		bad=1
	fi
	wg=$(unit_prop "$units" "$g" ActiveEnterTimestampMonotonic)
	if [ "$(unit_prop "$units" "$g" ActiveState)" != active ] || ! [[ $wg =~ ^[0-9]+$ ]] || [ "$wg" -ge 45000000 ]; then
		say "boot-check: $g $(unit_prop "$units" "$g" ActiveState), active since ${wg:-?} us after boot (45 s or more is late)"
		bad=1
	fi
	[ "$bad" = 0 ] || fail "boot-check (B6): NetworkManager, network-online or wg0 not as planned"
	say "PASS boot-check: ${nic:-no private card}; wait-online $(((t1 - t0) / 1000)) ms; wg0 active $((wg / 1000)) ms after boot"
}

# --- rollback and status ------------------------------------------------------

rollback() {
	local rc=0 id
	pin_check || rc=$?
	[ "$rc" = 0 ] || { say "REFUSED rollback: pin-check exit $rc (section 5a)"; exit 3; }
	if table_exists; then
		journaled prep-net-nft || refuse "table inet $TABLE was not made by this run; left as it is"
		journal "intent rollback-nft"
		cmd nft delete table inet "$TABLE"
		journal "result rollback-nft rc=0"
	fi
	if conn_exists; then
		journaled prep-net-conn || refuse "connection $CONN was not made by this run; left as it is"
		journal "intent rollback-conn"
		cmd nmcli connection delete "$CONN"
		journal "result rollback-conn rc=0"
	fi
	if [ "$PACKAGES" = 1 ]; then
		id=$(sed -n 's/.* result prep-packages rc=0 dnf_id=\([0-9][0-9]*\)$/\1/p' "$JOURNAL" 2>/dev/null | tail -n 1)
		[ -n "$id" ] || refuse "no dnf transaction of this run in $JOURNAL; nothing to undo"
		journal "intent rollback-packages dnf_id=$id"
		cmd dnf -y history undo "$id"
		journal "result rollback-packages rc=0"
		! journaled rpcbind-off || say "rpcbind-off: undone by removing rpcbind with the transaction"
	elif journaled rpcbind-off; then
		say "rpcbind.socket and rpcbind.service stay disabled with nfs-utils (end state, plan section 9)"
	fi
	! journaled nm-conf || say "$NMCONF stays with the NIC (plan section 9); lan-unpin removes it once network1 is gone"
	! journaled nm-auto-del || say "nm-auto-del: no undo; NetworkManager makes no default profile on $MAC while the drop-in is in place"
	say "PASS rollback"
}

status() {
	ip -br addr || true
	nmcli -t connection show || true
	nft list table inet "$TABLE" 2>/dev/null || say "table inet $TABLE: absent"
	rpm -q nfs-utils || true
	findmnt -t nfs,nfs4 || true
	pin_check || true
	[ -f "$JOURNAL" ] && sed 's/^/journal: /' "$JOURNAL"
	return 0
}

main() {
	parse "$@"
	TMP=$(mktemp -d)
	trap 'rm -rf "$TMP"' EXIT
	if [ "$APPLY" = 1 ]; then
		umask 077
		mkdir -p "$KEEP"
		chmod 0700 "$KEEP"
	elif [ "$ACTION" != pin-check ] && [ "$ACTION" != lan-check ] && [ "$ACTION" != boot-check ]; then
		say "DRY RUN: nothing is changed (add --apply)"
	fi
	case $ACTION in
	dry-run)
		prep_packages
		prep_net
		;;
	prep-packages) prep_packages ;;
	prep-net) prep_net ;;
	rollback) rollback ;;
	status) status ;;
	pin-check) pin_check ;;
	lan-pin) lan_pin ;;
	lan-check) lan_check ;;
	lan-unpin) lan_unpin ;;
	nm-private) nm_private ;;
	boot-check) boot_check ;;
	*) usage ;;
	esac
	dry_run_end $?
}

# dry_run_end RC (task pc5, as bc5 gave the other tools): a dry run that
# passed ends with its own line, never the PASS line of an apply; status,
# pin-check, lan-check and boot-check only read. Returns RC.
dry_run_end() {
	case $ACTION in status | pin-check | lan-check | boot-check) return "$1" ;; esac
	[ "$1" != 0 ] || [ "$APPLY" = 1 ] || say "RESULT DRY RUN $ACTION: nothing was done"
	return "$1"
}

main "$@"
