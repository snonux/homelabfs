#!/bin/sh
# security-guest.sh: the VM's side of tools/cloud/security-suite.sh (docs/lab/Security-suite.md).
# Runs as root in the VMs n0 to n2, always on stdin:  ssh VM '/bin/sh -s -- ACTION RUN ARGS' <this
#
#   setup RUN                 the run's dataset hfsdata0/sec-DATE-rN with a child for the daemons' state,
#                             and WireGuard keys; prints the public ones
#   enable RUN SHA SHA        check the uploaded homelabfs and hfs-native
#   mesh RUN KEY KEY KEY KEY  wg0 to the other two nodes, and to the outsider (the fourth key)
#   outsider RUN KEY KEY      n2: a jail with a network stack of its own, its own key, and wg1 to n0 and n1
#   via RUN tunnel|host       how the outsider reaches n0: its own tunnel, or n2 as a router
#   nat RUN                   n2: what the outsider sends into wg0 gets n2's address
#   guard RUN on|off          the filter that keeps the tunnel's addresses inside wg0
#   guard RUN blocks|lines|narrow  the same on a host whose own rules keep state (kept_rules)
#   wire6 RUN on|off          IPv6 on the private wire, and a default route over it if there is none
#   tunnel RUN down|up|gone   wg0 goes down, comes up, or is destroyed (mesh makes it again)
#   detour RUN on|off PEER [6]  the route to PEER's tunnel address over the private wire; 6: to its IPv6 address
#   strong RUN 1|0            FreeBSD's own rule: a packet counts only on the card that has its address
#   family RUN 6|4            the daemons' addresses in the tunnel
#   listen RUN PART           fact: where the daemon's port is open
#   watch RUN LABEL           tcpdump on both cards outside of the tunnel; unwatch RUN PART LABEL: facts
#   states RUN PART LABEL     facts: to which card pf has bound the open connections between tunnel addresses
#   since RUN PART LABEL ACTION ARGS  a tunnel or detour of above, and the fact when it happened
#   leaks RUN PART LABEL      ends a watch too; facts: what this VM sent in clear before and after 2 s from that change
#   refused RUN PART LABEL    fact: what a refused start said, and what it left of the daemon's state
#   crypt RUN STEP PART       SEC09: make, lock, look, unlock, send, wrong, restore (see there)
#   snap|rollback RUN         of the daemons' state
#   jail RUN COMMAND ARGS     hfs-native inside the outsider's jail
#   tool RUN COMMAND ARGS     hfs-native here
#   keep RUN PART             a snapshot, and PART's record as a tar on stdout
#   undo RUN                  all of it back, but the dataset; repeatable
set -eu
umask 077
LC_ALL=C TZ=UTC0
export LC_ALL TZ
PATH=/sbin:/bin:/usr/sbin:/usr/bin
export PATH
NET=172.31.253 TUN=10.78.0 TUN6=fd78:: NET6=fd77:: OUT=172.31.254 PORT=32443 WG=51820 JAIL=hfsout POOL=hfsdata0
# What is the replication's. Reading asks for it again: tcpdump can take a packet before its filter is on.
OURS="(tcp port $PORT or net $TUN.0/24 or ip6 net $TUN6/64)"
BAD=0

refuse() {
	echo "REFUSED $*" >&2
	exit 2
}
bad() {
	echo "BAD $*"
	BAD=1
}
match() { printf '%s\n' "$1" | grep -Eqx -- "$2"; }
tool() {
	command=$1
	shift
	"$ROOT/bin/hfs-native" "$command" -root "$ROOT" "$@"
}
fact() { tool fact -part "$1" -name "$2" -number "$(($3))" -want "$4"; } # PART NAME NUMBER TEXT
module() { kldload -n "$1"; }

setup() {
	! zfs list -H -o name "$SET" >/dev/null 2>&1 && [ ! -e "$ROOT" ] || refuse "$SET exists: a run is never reused"
	zfs create -o quota=2G -o mountpoint="$ROOT" "$SET"
	mkdir -p "$ROOT/bin" "$ROOT/conf" "$ROOT/parts" "$ROOT/run"
	zfs create "$SET/state"
	chmod 0700 "$ROOT" "$ROOT/state"
	wg genkey >"$ROOT/conf/wg.key"
	wg pubkey <"$ROOT/conf/wg.key"
	[ "$N" != 2 ] || { wg genkey >"$ROOT/conf/outsider.key" && wg pubkey <"$ROOT/conf/outsider.key"; }
}
enable() {
	for f in homelabfs hfs-native; do
		[ "$(sha256 -q "$ROOT/bin/$f.new")" = "$1" ] || refuse "the uploaded $f differs"
		chmod 0500 "$ROOT/bin/$f.new"
		mv "$ROOT/bin/$f.new" "$ROOT/bin/$f"
		shift
	done
}

# --- the network ---------------------------------------------------------------------
mesh() {
	module if_wg
	echo "$*" >"$ROOT/conf/wg.peers"
	ifconfig wg0 create
	wg set wg0 private-key "$ROOT/conf/wg.key" listen-port $WG
	for n in 0 1 2; do
		if [ "$n" != "$N" ]; then
			wg set wg0 peer "$1" endpoint "$NET.1$((n + 1)):$WG" allowed-ips "$TUN.$((n + 1))/32,$TUN6$((n + 1))/128"
		fi
		shift
	done
	wg set wg0 peer "$1" allowed-ips "$TUN.9/32,${TUN6}9/128"
	ifconfig wg0 inet "$TUN.$((N + 1))/24"
	ifconfig wg0 inet6 "$TUN6$((N + 1))/64" no_dad
	ifconfig wg0 up
	[ "$N" = 2 ] || route -n get "$OUT.2" 2>/dev/null | grep -q "gateway: $NET.13" || route add -net "$OUT.0/30" "$NET.13"
}
outsider() {
	module if_epair
	sysctl net.inet.ip.forwarding=1
	card=$(ifconfig epair create)
	echo "$card" >"$ROOT/run/epair"
	jail -c name=$JAIL vnet persist path=/
	ifconfig "${card%a}b" vnet $JAIL
	ifconfig "$card" inet "$OUT.1/30" up
	j() { jexec $JAIL "$@"; }
	j ifconfig lo0 127.0.0.1 up
	j ifconfig "${card%a}b" inet "$OUT.2/30" up
	j route add default "$OUT.1"
	j ifconfig wg1 create
	j wg set wg1 private-key "$ROOT/conf/outsider.key" listen-port $WG
	for n in 0 1; do
		j wg set wg1 peer "$1" endpoint "$NET.1$((n + 1)):$WG" allowed-ips "$TUN.$((n + 1))/32,$TUN6$((n + 1))/128" persistent-keepalive 5
		shift
	done
	j ifconfig wg1 inet "$TUN.9/24"
	j ifconfig wg1 inet6 "${TUN6}9/64" no_dad
	# n2's own addresses, borrowed: its key is not the one that n0 knows for them.
	j ifconfig wg1 inet "$TUN.3/32" alias
	j ifconfig wg1 inet6 "${TUN6}3/128" no_dad alias
	j ifconfig wg1 up
	# n1's own address, borrowed on the card without a tunnel.
	j ifconfig "${card%a}b" inet "$TUN.2/32" alias
}
via() {
	case $1 in
	host) jexec $JAIL route add -host "$TUN.1" "$OUT.1" ;;
	tunnel) jexec $JAIL route delete -host "$TUN.1" ;;
	*) refuse "via $1" ;;
	esac
}
filter() { # stdin: the rules. Only what a rule names is blocked; everything else passes.
	module pf
	pfctl -q -f -
	pfctl -q -s info | grep -q 'Status: Enabled' || pfctl -q -e
}
nat() {
	[ "$N" = 2 ] || refuse 'only n2 is a router'
	echo "nat on wg0 inet from $OUT.0/30 to any -> $TUN.3" | filter
}
block_rules() {
	cat <<-R
		set skip on lo0
		block drop quick on ! wg0 inet from $TUN.0/24 to any
		block drop quick on ! wg0 inet from any to $TUN.0/24
		block drop quick on ! wg0 inet6 from $TUN6/64 to any
		block drop quick on ! wg0 inet6 from any to $TUN6/64
	R
}
# kept_rules: rules as f3 has them, which keep state, behind the lines of runbook 05:
#   blocks  only its four block lines, the control: an open connection goes on by any card
#   lines   with its two pass lines
#   narrow  without these, on a host that lets only the daemon's port in by wg0: its own rules bind the state
# ssh to the VM keeps no state, since it is open when the filter comes on.
kept_rules() {
	block_rules
	case $1 in
	blocks) echo 'pass in quick on wg0 all' >"$ROOT/run/wg0.rules" ;;
	lines)
		cat <<-R
			pass quick on wg0 inet from $TUN.0/24 to $TUN.0/24 keep state (if-bound)
			pass quick on wg0 inet6 from $TUN6/64 to $TUN6/64 keep state (if-bound)
		R
		echo 'pass in quick on wg0 all' >"$ROOT/run/wg0.rules"
		;;
	narrow)
		cat >"$ROOT/run/wg0.rules" <<-R
			pass in quick on wg0 proto tcp from any to (wg0) port $PORT keep state (if-bound)
			pass out quick on wg0 all keep state (if-bound)
		R
		;;
	esac
	cat <<-R
		block drop in all
		pass in quick on vtnet0 proto tcp from any to (vtnet0) port 22 no state
		pass in quick on vtnet1 from $NET.0/24 to (vtnet1)
		pass in quick on vtnet0 inet6 proto ipv6-icmp all
		pass in quick on vtnet1 inet6 proto ipv6-icmp all
	R
	cat "$ROOT/run/wg0.rules"
	echo 'pass out quick all'
}
guard() {
	case $1 in
	on) block_rules | filter ;;
	blocks | lines | narrow)
		kept_rules "$1" | filter
		# The daemons have ended, but the system can still send the end of a connection that the control broke, by its floating state.
		pfctl -q -k $TUN.0/24
		pfctl -q -k $TUN6/64
		;;
	off) # and no state of it is left for the next filter
		! kldstat -q -n pf || { pfctl -q -d 2>/dev/null || true; pfctl -q -F states; }
		;;
	*) refuse "guard $1" ;;
	esac
}
tunnel() {
	case $1 in
	down) ifconfig wg0 down ;;
	up) ifconfig wg0 up ;;
	gone) ifconfig wg0 destroy ;;
	again)
		# shellcheck disable=SC2046 # four keys
		mesh $(cat "$ROOT/conf/wg.peers")
		;;
	*) refuse "tunnel $1" ;;
	esac
}
detour() {
	match "$2" '[012]' && [ "$2" != "$N" ] || refuse "peer $2"
	case $1${3-} in
	on) route add -host "$TUN.$(($2 + 1))" "$NET.1$(($2 + 1))" ;;
	off) route delete -host "$TUN.$(($2 + 1))" ;;
	on6) route add -inet6 -host "$TUN6$(($2 + 1))" "${NET6}1$(($2 + 1))" ;;
	off6) route delete -inet6 -host "$TUN6$(($2 + 1))" ;;
	*) refuse "detour $1 ${3-}" ;;
	esac
}
wire6() {
	case $1 in
	on)
		ifconfig vtnet1 inet6 "${NET6}1$((N + 1))/64" no_dad -ifdisabled
		route -n get -inet6 default >/dev/null 2>&1 || { route add -inet6 default "${NET6}1$(((N + 1) % 3 + 1))" && : >"$ROOT/run/default6"; }
		;;
	off)
		[ ! -e "$ROOT/run/default6" ] || { route delete -inet6 default && rm "$ROOT/run/default6"; }
		! ifconfig vtnet1 | grep -q "inet6 ${NET6}1" || ifconfig vtnet1 inet6 "${NET6}1$((N + 1))" delete
		;;
	*) refuse "wire6 $1" ;;
	esac
}
strong() {
	match "$1" '[01]' || refuse "strong $1"
	sysctl net.inet.ip.rfc1122_strong_es="$1"
}
family() {
	[ -e "$ROOT/conf/topology4.json" ] || { cp "$ROOT/conf/topology.json" "$ROOT/conf/topology4.json" && cp "$ROOT/conf/cluster.json" "$ROOT/conf/cluster4.json"; }
	cp "$ROOT/conf/topology$1.json" "$ROOT/conf/topology.json"
	cp "$ROOT/conf/cluster$1.json" "$ROOT/conf/cluster.json"
}

# --- what is measured ---------------------------------------------------------------------
listen() {
	at=$(sockstat -l -P tcp -p $PORT | awk 'NR > 1 {print $6}' | sort | paste -sd ' ' -)
	fact "$1" listen 0 "$at"
}
watch() {
	! kldstat -q -n pf || pfctl -q -z # the packets that each rule has met, for unwatch
	for c in vtnet0 vtnet1; do
		rm -f "$ROOT/run/$1-$c.said"
		daemon -f -p "$ROOT/run/$c.pid" -o "$ROOT/run/$1-$c.said" tcpdump -n -p -U -i $c -w "$ROOT/run/$1-$c.pcap" "$OURS"
	done
	sleep 2
}
# watched LABEL: end that watch. Its last words say whether it saw every packet, else no count of it is one.
watched() {
	sleep 2
	for c in vtnet0 vtnet1; do
		kill -INT "$(cat "$ROOT/run/$c.pid")"
	done
	sleep 2
	for c in vtnet0 vtnet1; do
		grep -q '^0 packets dropped by kernel' "$ROOT/run/$1-$c.said" || refuse "tcpdump on $c missed packets, or did not end: $(tail -n 1 "$ROOT/run/$1-$c.said")"
	done
}
# unwatch: "clear" is every packet of the replication outside of the tunnel, "data" those that carry something,
# "cut" those that the block rules kept in.
unwatch() {
	watched "$2"
	all=0 data=0 text=
	for c in vtnet0 vtnet1; do
		tcpdump -n -t -r "$ROOT/run/$2-$c.pcap" "$OURS" 2>/dev/null >"$ROOT/run/$2-$c.txt" || refuse "the record of $c cannot be read"
		a=$(wc -l <"$ROOT/run/$2-$c.txt") d=$(grep -c 'Flags.*length [1-9]' "$ROOT/run/$2-$c.txt" || true)
		all=$((all + a)) data=$((data + d)) text="$text $c: $((a)) packets, $((d)) with data;"
	done
	text="$text first: $(cat "$ROOT/run/$2-vtnet0.txt" "$ROOT/run/$2-vtnet1.txt" | head -n 1 | cut -c 1-160)"
	fact "$1" "clear-$2" $all "$text"
	fact "$1" "data-$2" $data ''
	! kldstat -q -n pf || fact "$1" "cut-$2" "$(pfctl -vsr 2>/dev/null | awk '
		/^[^ ]/ { ours = /^block .* on ! wg0 / }
		ours && /Packets:/ { for (i = 1; i < NF; i++) if ($i == "Packets:") n += $(i + 1) }
		END { print n + 0 }')" 'packets met the block rules'
}
# states: "bound" are the open connections of the daemon whose state holds on wg0 alone, "floating" the others. pf keeps
# the state of a connection that ended without a word for a day, so the sockets say which ones are open.
states() {
	sockstat -c -s -P tcp -p $PORT | awk '$NF == "ESTABLISHED" { gsub(/[][]/, ""); print $6, $7 }' >"$ROOT/run/open.txt"
	pfctl -ss 2>/dev/null | awk '$2 == "tcp" { gsub(/\[/, ":"); gsub(/\]/, ""); print $3, $5, $1 }' >"$ROOT/run/states.txt"
	awk '
		NR == FNR { card[$1 " " $2] = $3; next }
		{ at = card[$1 " " $2]; if (at == "wg0") { bound++; b = $0 } else { floating++; f = (at == "" ? "no state" : at) " " $0 } }
		END { print bound + 0; print "such as " b; print floating + 0; print "such as " f }' "$ROOT/run/states.txt" "$ROOT/run/open.txt" >"$ROOT/run/$2.states"
	for kind in bound floating; do
		read -r number && read -r text || refuse 'no count of the states'
		fact "$1" "$kind-$2" "$number" "$text"
	done <"$ROOT/run/$2.states"
}

# --- all_origin_replication_interface -------------------------------------------------------
since() {
	part=$1 label=$2
	shift 2
	case $1 in tunnel | detour) ;; *) refuse "since $1" ;; esac
	date +%s.%N >"$ROOT/run/$label.from"
	"$@"
	date +%s.%N >"$ROOT/run/$label.to"
	fact "$part" "changed-$label" 0 "$(paste -d ' ' "$ROOT/run/$label.from" "$ROOT/run/$label.to")"
}
# leaks: a packet from another node's address is that node's to tell. "early" had data and left between the
# beginning of the change and 2 s after its end, "late" had data and left at any other time, "seen" had none,
# on the card with fewer of them. "reset" are those of early and late that end a connection.
leaks() {
	watched "$2"
	from=0 to=-9 not=
	if [ -e "$ROOT/run/$2.from" ]; then from=$(cat "$ROOT/run/$2.from") to=$(cat "$ROOT/run/$2.to"); fi
	for n in 0 1 2; do
		[ "$n" = "$N" ] || not="$not and not src host $TUN.$((n + 1)) and not src host $TUN6$((n + 1))"
	done
	for c in vtnet0 vtnet1; do
		tcpdump -n -tt -r "$ROOT/run/$2-$c.pcap" "$OURS$not" 2>/dev/null >"$ROOT/run/$2-$c.txt" || refuse "the record of $c cannot be read"
	done
	awk -v from="$from" -v to="$to" '
		!/Flags.*length [1-9]/ { none[FILENAME ~ /vtnet0/ ? 0 : 1]++; next }
		/Flags \[R/ { reset++ }
		$1 + 0 >= from + 0 && $1 + 0 <= to + 2 { early++; last = $1 - from; sub(/.*length /, ""); bytes += $1; next }
		{ late++; if (late == 1) first = substr($0, 1, 160) }
		END {
			print early + 0
			print ": " bytes + 0 " bytes" (early ? sprintf(", the last %.2f s after it began", last) : "")
			print late + 0
			print (late ? "with data in clear, first: " first : "packets with data in clear at any other time")
			print (none[0] < none[1] ? none[0] : none[1]) + 0
			print "or more without data on each card (vtnet0 " none[0] + 0 ", vtnet1 " none[1] + 0 "), the probes with them"
			print reset + 0
			print "resets with data in clear"
		}' "$ROOT/run/$2-vtnet0.txt" "$ROOT/run/$2-vtnet1.txt" >"$ROOT/run/$2.leaks"
	for name in early late seen reset; do
		read -r number && read -r text || refuse 'no count of the packets'
		fact "$1" "$name-$2" "$number" "$text"
	done <"$ROOT/run/$2.leaks"
}
# refused: prepare had made these three, and nothing else is to be there. The log goes on over several starts.
refused() {
	at=$ROOT/state/$1
	find "$at" -mindepth 1 ! -path "$at/config.json" ! -path "$at/control" ! -path "$at/control/node.json" >"$ROOT/run/left.txt"
	fact "$1" "left-$2" "$(wc -l <"$ROOT/run/left.txt")" "$(sed "s|^$at/||" "$ROOT/run/left.txt" | paste -sd ' ' - | cut -c 1-300)"
	fact "$1" "said-$2" 0 "$(tail -n 1 "$ROOT/parts/$1/keyless.log" | cut -c 1-400)"
}

# --- SEC09: the state on an encrypted dataset ------------------------------------------------
crypt() {
	C=$SET/state/crypt P=$2 at=$ROOT/state/$2/control R=$ROOT/restored key=$ROOT/conf/crypt.key
	looks() { fact "$P" "$1" "$(find "$at" -mindepth 1 2>/dev/null | wc -l)" "keystatus $(zfs get -H -o value keystatus "$C"), mounted $(zfs get -H -o value mounted "$C")"; }
	open_at() { # DATASET DIRECTORY
		zfs set mountpoint="$2" "$1"
		[ "$(zfs get -H -o value mounted "$1")" = yes ] || zfs mount "$1"
	}
	case $1 in
	make) # what prepare and seed wrote moves onto a new encrypted dataset, mounted in its place
		dd if=/dev/urandom of="$key" bs=32 count=1 2>/dev/null
		zfs create -o encryption=aes-256-gcm -o keyformat=raw -o keylocation="file://$key" -o compression=off -o mountpoint="$at.new" "$C"
		tar -cf - -C "$at" . | tar -xpf - -C "$at.new"
		rm -r "$at"
		open_at "$C" "$at"
		rmdir "$at.new" 2>/dev/null || true
		;;
	lock)
		zfs unmount "$C"
		zfs unload-key "$C"
		looks locked
		;;
	look) looks "after-$3" ;;
	nodir) # the mountpoint itself is missing too, and what a refused start left there; never a file
		find -d "$at" -type d -empty -delete
		[ ! -e "$at" ] || refuse "there are files below $at"
		;;
	unlock)
		zfs load-key "$C"
		open_at "$C" "$at"
		looks unlocked
		;;
	send)
		zfs snapshot "$C@backup"
		id=$(sed -n 's/.*"node_id": *"\([^"]*\)".*/\1/p' "$at/node.json")
		[ -n "$id" ] || refuse 'no node ID to look for'
		fact "$P" plain-in-send "$(zfs send "$C@backup" | grep -ac "$id" || true)" 'lines of a decrypted stream with the node ID'
		fact "$P" plain-in-raw "$(zfs send -w "$C@backup" | grep -ac "$id" || true)" 'lines of the raw stream with the node ID'
		;;
	stream) exec zfs send -w "$C@backup" ;;
	key) exec cat "$key" ;;
	receive) exec zfs receive -u "$SET/restored" ;;
	take-key) cat >"$ROOT/run/offline.key" ;;
	wrong)
		dd if=/dev/urandom of="$ROOT/run/wrong.key" bs=32 count=1 2>/dev/null
		if zfs load-key -L "file://$ROOT/run/wrong.key" "$SET/restored" >"$ROOT/run/wrong.txt" 2>&1; then rc=0; else rc=1; fi
		if zfs mount "$SET/restored" >>"$ROOT/run/wrong.txt" 2>&1; then rc=0; fi
		fact "$P" wrong-key $rc "$(paste -sd ' ' "$ROOT/run/wrong.txt" | cut -c 1-300)"
		;;
	restore) # node 0's configuration is in $R/conf; only its disk is read here
		zfs load-key -L "file://$ROOT/run/offline.key" "$SET/restored"
		mkdir -p "$R/state/$P" "$R/parts/$P" "$R/run"
		open_at "$SET/restored" "$R/state/$P/control"
		"$ROOT/bin/hfs-native" inspect -root "$R" -part "$P"
		cp "$R/parts/$P/frames.json" "$ROOT/parts/$P/restored.json"
		;;
	*) refuse "crypt $1" ;;
	esac
}

snap() { zfs snapshot "$SET/state@old"; }
rollback() { zfs rollback "$SET/state@old"; }

keep() {
	zfs snapshot "$SET@$1" >&2 || echo "NOTE no snapshot of $SET for $1" >&2
	exec tar -cf - -C "$ROOT/parts" "$1"
}

undo() {
	[ -d "$ROOT/run" ] || return 0
	for c in vtnet0 vtnet1; do
		[ ! -e "$ROOT/run/$c.pid" ] || ! pgrep -q -F "$ROOT/run/$c.pid" tcpdump || kill "$(cat "$ROOT/run/$c.pid")"
	done
	[ ! -x "$ROOT/bin/hfs-native" ] || [ ! -e "$ROOT/conf/self" ] || tool end-all || BAD=1
	guard off
	strong 0
	for n in 0 1 2; do
		if route -n get -host "$TUN.$((n + 1))" 2>/dev/null | grep -q "gateway: $NET"; then detour off "$n"; fi
		if route -n get -inet6 -host "$TUN6$((n + 1))" 2>/dev/null | grep -q "gateway: ${NET6}1$((n + 1))$"; then detour off "$n" 6; fi
	done
	wire6 off
	if jls -j $JAIL >/dev/null 2>&1; then jail -r $JAIL; fi
	if [ -e "$ROOT/run/epair" ]; then
		sleep 1 # the cards of a jail come back when it is gone
		ifconfig "$(cat "$ROOT/run/epair")" destroy && rm "$ROOT/run/epair" || BAD=1
		sysctl net.inet.ip.forwarding=0
	fi
	[ "$N" = 2 ] || route -n get "$OUT.2" 2>/dev/null | grep -q "gateway: $NET.13" && route delete -net "$OUT.0/30" || true
	! ifconfig wg0 >/dev/null 2>&1 || ifconfig wg0 destroy
	at=$(sockstat -l -P tcp -p $PORT,32379,32380,32444 | awk 'NR > 1')
	[ -z "$at" ] || bad "still open: $at"
}

action=${1-} run=${2-} N=
match "$run" 'security-suite-[0-9]{8}-r[0-9]{1,2}' || refuse 'run name'
for n in 0 1 2; do
	if ifconfig vtnet1 | grep -q "inet $NET.1$((n + 1)) "; then N=$n; fi
done
[ -n "$N" ] || refuse 'this is none of the three VMs'
SET=$POOL/sec-${run#security-suite-} ROOT=/sec-${run#security-suite-}
shift 2
case $action in
setup | enable | mesh | outsider | via | nat | guard | tunnel | detour | wire6 | strong | family | listen | watch | unwatch | states | since | leaks | refused | crypt | snap | rollback | keep | undo) "$action" "$@" ;;
tool) tool "$@" ;;
jail)
	command=$1
	shift
	jexec $JAIL "$ROOT/bin/hfs-native" "$command" -root "$ROOT" "$@"
	;;
*) refuse "action $action" ;;
esac
exit "$BAD"
