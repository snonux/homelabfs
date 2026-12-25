#!/bin/sh
# nfs7-net.sh (task a55 phase 2): f3's side of the NFS7 private network.
# docs/lab/NFS7-window-plan.md sections 4 and 5a, steps W0 and W3.
#
# Runs on f3 as root, always on stdin, never named on a command line there:
#     ssh -o BatchMode=yes f3 "doas -n /bin/sh -s -- ACTION --run RUN [...]" \
#         < tools/lab/nfs7-net.sh
#
# Actions (every one is a dry run unless --apply is given; a dry run prints
# each command with its inputs and runs only read-only checks):
#   dry-run      the read-only checks of W0 and W3, the PCI slot check
#                included (--expect-slot SLOT:FUNCTION from the filled plan;
#                vm-bhyve 1.7.5 puts network1 in network0's slot as the next
#                function, 5:1 on Rocky, W0 B1)
#   switch-apply vm switch create hfsnfs (no uplink, and no address: f3's pf
#                drops everything for an address of f3, so 172.31.254.1 lives
#                in the jail of nfs7-jail.sh; fill r8, B3). Rocky may run
#   nic-apply    byte copy of rocky.conf into the keep directory, then the
#                three network1_* keys; Rocky must be stopped (--conf-sha:
#                W0's SHA-256 of rocky.conf)
#   rollback     W3's rollback: restore rocky.conf from the byte copy (Rocky
#                stopped) and compare SHA-256, destroy the switch only if
#                it has no member (nfs7-jail.sh rollback first);
#                --keep-switch: rocky.conf only, when that rollback failed.
#                Refused while the mount pin of section 5a holds: the f3
#                marker /var/tmp/hfs-nfs7-PINNED exists, or the driver did
#                not pass --pin-clear after nfs7-rocky.sh pin-check.
#   undo-check   read-only, never with --apply (B7): f3 is exactly as this
#                run's W3 left it, so undo-w3's rollback can restore it:
#                Rocky's last start had network0 and network1 at
#                --expect-slot, nothing else; rocky.conf is the byte copy plus
#                the three network1 keys; the copy's SHA-256 is W0's
#                --conf-sha; the switch exists and this run made it; the pin
#                is clear (--pin-clear). The rollback's own checks, before the
#                stop that its dry run needs.
#   status       read-only state and this run's journal: a report that checks
#                nothing (exit 0); the W0 checks are dry-run, W3's undo-check
#
# Journal: /var/tmp/hfs-nfs7-keep/RUN/net.journal. Each apply writes
# "intent STEP" before it acts and "result STEP rc=N" after, so a cut-short
# apply is seen by rollback, and rollback itself can be run again: every
# undo checks the real state first.
#
# Exit status: 0 done, 1 failed (STOP), 2 refused or usage, 3 pinned.
# Never: vm poweroff, bhyvectl --destroy, any pf rule or reload, a global
# sysctl, a key other than network1_type, network1_switch, network1_mac.
set -eu

ROOT=
CONF=$ROOT/zroot/bhyve/rocky/rocky.conf
VMLOG=$ROOT/zroot/bhyve/rocky/vm-bhyve.log
VMBHYVE_LIB=$ROOT/usr/local/lib/vm-bhyve
KEEP_BASE=$ROOT/var/tmp/hfs-nfs7-keep
PINNED=$ROOT/var/tmp/hfs-nfs7-PINNED
VMM=$ROOT/dev/vmm
SWITCH=hfsnfs
BRIDGE=vm-hfsnfs
JAIL_END=hfsnfs7h # nfs7-jail.sh's member of the bridge
MAC=58:9c:fc:0a:55:02

APPLY=0 RUN='' EXPECT_SLOT='' CONF_SHA='' PIN_CLEAR=0 KEEP_SWITCH=0

# usage: a window's line as it always was. A canary (task rk5: a run named
# canary-YYYYMMDD-rN) only reads here: the switch and Rocky's second card are
# the window's and stay; its own line only for a name that begins like one.
usage() {
	case $RUN in canary*)
		echo "Usage: nfs7-net.sh status --run canary-YYYYMMDD-rN" >&2
		exit 2
		;;
	esac
	echo "Usage: nfs7-net.sh {dry-run|switch-apply|nic-apply|rollback|undo-check|status} --run nfs7-YYYYMMDD-rN [--apply] [--expect-slot SLOT:FUNCTION] [--conf-sha SHA] [--pin-clear] [--keep-switch]" >&2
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
now() { date -u +%Y-%m-%dT%H:%M:%SZ; }
journal() {
	[ "$APPLY" = 1 ] || return 0
	printf '%s %s\n' "$(now)" "$*" >>"$JOURNAL"
}
# cmd: print a changing command with its inputs; run it only with --apply.
cmd() {
	say "+ $*"
	[ "$APPLY" = 1 ] || return 0
	"$@"
}
journaled() { test -f "$JOURNAL" && grep -q " intent $1\$" "$JOURNAL"; }

parse() {
	ACTION=${1-}
	[ $# -gt 0 ] && shift
	while [ $# -gt 0 ]; do
		case $1 in
		--apply) APPLY=1 ;;
		--pin-clear) PIN_CLEAR=1 ;;
		--keep-switch) KEEP_SWITCH=1 ;;
		--run | --expect-slot | --conf-sha)
			[ $# -ge 2 ] || usage
			case $1 in
			--run) RUN=$2 ;;
			--expect-slot) EXPECT_SLOT=$2 ;;
			--conf-sha) CONF_SHA=$2 ;;
			esac
			shift
			;;
		*) usage ;;
		esac
		shift
	done
	printf '%s' "$RUN" | tr '\n' '/' | grep -Eq '^(nfs7|canary)-[0-9]{8}-r[0-9]{1,3}$' || usage # tr: grep reads each line by itself
	case $RUN:$ACTION:$APPLY in canary-*:status:0 | nfs7-*) ;; *) refuse "a canary only reads here (status): the switch and Rocky's second card are the window's" ;; esac
	case $EXPECT_SLOT in '' | [0-9]:[0-7] | [12][0-9]:[0-7] | 3[01]:[0-7]) ;; *) usage ;; esac
	case $CONF_SHA in '') ;; *[!0-9a-f]*) usage ;; *) [ ${#CONF_SHA} = 64 ] || usage ;; esac
	KEEP=$KEEP_BASE/$RUN
	JOURNAL=$KEEP/net.journal
	COPY=$KEEP/rocky.conf.before
}

vm_state() { vm list | awk -v n="$1" '$1==n {print $NF}'; }
rocky_stopped() { [ "$(vm_state rocky)" = Stopped ] && [ ! -e "$VMM/rocky" ]; }
switch_exists() { vm switch list | awk -v s="$SWITCH" 'NR>1 && $1==s {f=1} END {exit !f}'; }
bridge_exists() { ifconfig "$BRIDGE" >/dev/null 2>&1; }
bridge_members() { ifconfig "$BRIDGE" 2>/dev/null | awk '$1=="member:" {print $2}'; }
forwarding_zero() { [ "$(sysctl -n net.inet.ip.forwarding)" = 0 ]; }
network1_keys() { grep -E '^network1_' "$CONF" || true; }

# slot_of TOKEN: bus:slot:function of a bhyve -s argument (N, N:F or B:N:F).
slot_of() {
	printf '%s\n' "$1" | awk -F: '{ if (NF == 3) print $1 ":" $2 ":" $3; else if (NF == 2) print "0:" $1 ":" $2; else print "0:" $1 ":0" }'
}

# bhyve_slots: one "bus:slot:function device" line per -s argument of the last
# bhyve start recorded in vm-bhyve.log (options and devices lines).
bhyve_slots() {
	for marker in 'bhyve options:' 'bhyve devices:'; do
		grep -F "$marker" "$VMLOG" | tail -n 1
	done | awk '{for (i = 1; i < NF; i++) if ($i == "-s") {split($(i+1), a, ","); print a[1], a[2]}}' |
		while read -r token device; do
			printf '%s %s\n' "$(slot_of "$token")" "$device"
		done
}

# slot_list: print the slots of Rocky's last start (read-only, no verdict).
slot_list() {
	say "slots of Rocky's last bhyve start:"
	printf '%s\n' "$1" | sed 's/^/  /'
}

# slot_check: the PCI slot and function vm-bhyve will give network1 must be
# known (the filled plan's --expect-slot, cross-checked with vm-bhyve
# 1.7.5's rule: every NIC in network0's slot, the function counted up, so
# 0:5:0 gives 0:5:1 and slot 5 becomes multi-function), not used by Rocky's
# last start, and its slot not named in bhyve_options. Fail closed.
slot_check() {
	slots=$(bhyve_slots) || slots=
	slot_list "$slots"
	say "vm-bhyve slot code (read-only, for the reviewer):"
	grep -n '_slot\|_func' "$VMBHYVE_LIB"/vm-run 2>/dev/null | sed 's/^/  /' || say "  (not readable)"
	[ -n "$slots" ] || fail "slot check: no bhyve options/devices line in $VMLOG"
	nets=$(printf '%s\n' "$slots" | awk '$2=="virtio-net" {print $1}')
	[ "$(printf '%s\n' "$nets" | grep -c .)" = 1 ] || fail "slot check: want exactly one virtio-net (network0), found: $nets"
	guess=$(printf '%s\n' "$nets" | awk -F: '{print $1 ":" $2 ":" $3 + 1}')
	[ -n "$EXPECT_SLOT" ] || fail "slot check: network1's slot cannot be determined without --expect-slot (W0's filled plan); vm-bhyve gives network1 $guess"
	[ "0:$EXPECT_SLOT" = "$guess" ] || fail "slot check: filled plan says 0:$EXPECT_SLOT, vm-bhyve gives network1 $guess (network0's slot, next function)"
	if printf '%s\n' "$slots" | awk -v s="$guess" '$1==s {f=1} END {exit !f}'; then
		fail "slot check: $guess is already used by Rocky"
	fi
	for token in $(sysrc -f "$CONF" -n bhyve_options 2>/dev/null | awk '{for (i = 1; i < NF; i++) if ($i == "-s") {split($(i+1), a, ","); print a[1]}}'); do
		[ "$(slot_of "$token" | cut -d: -f1,2)" != "${guess%:*}" ] || fail "slot check: slot ${guess%:*} appears in bhyve_options"
	done
	say "PASS slot check: network1 gets $guess, free (slot ${guess%:*} becomes multi-function: Rocky's LAN pin of W1 must hold)"
}

# state_lines: the read-only state the dry run, undo-check and status print.
state_lines() {
	say "f3 state for $RUN (read-only)"
	say "rocky: $(vm_state rocky)"
	if switch_exists; then say "switch $SWITCH: present"; else say "switch $SWITCH: absent"; fi
	say "forwarding: $(sysctl -n net.inet.ip.forwarding)"
	say "rocky.conf network1 keys: $(network1_keys | tr '\n' ' ')"
	say "rocky.conf sha256: $(sha256 -q "$CONF")"
	pfctl -s info 2>/dev/null | head -n 1 | sed 's/^/pf: /' || say "pf: not readable"
}

# Read-only checks shared by the dry run and the applies.
check_dry() {
	state_lines
	slot_check
}

switch_apply() {
	forwarding_zero || fail "net.inet.ip.forwarding is not 0"
	if journaled switch-apply && switch_exists && bridge_exists; then
		say "switch $SWITCH already made by this run"
	else
		switch_exists && fail "switch $SWITCH exists and this run did not make it"
		bridge_exists && fail "bridge $BRIDGE exists and this run did not make it"
		journal "intent switch-apply"
		cmd vm switch create "$SWITCH"
	fi
	[ "$APPLY" = 1 ] || return 0
	bridge_exists || fail "$BRIDGE is absent after vm switch create"
	! ifconfig "$BRIDGE" | grep -q '^[[:space:]]inet ' || fail "$BRIDGE has an IPv4 address; f3's pf would answer for it"
	others=$(bridge_members | grep -vx "$JAIL_END" || true)
	[ -z "$others" ] || fail "$BRIDGE has members: $others"
	forwarding_zero || fail "forwarding changed"
	journal "result switch-apply rc=0"
	say "PASS switch-apply"
}

# conf_delta: the lines rocky.conf gained over the byte copy, or FAIL if a
# line was removed or changed.
conf_delta() {
	diff "$COPY" "$CONF" | awk '/^</ {bad=1} /^>/ {print substr($0, 3)} END {exit bad}'
}

nic_keys_only() {
	delta=$(conf_delta) || return 1
	want=$(printf 'network1_mac="%s"\nnetwork1_switch="%s"\nnetwork1_type="virtio-net"\n' "$MAC" "$SWITCH")
	[ "$(printf '%s\n' "$delta" | sort)" = "$want" ]
}

# copy_sha: the byte copy's recorded SHA-256. A cut between `cp -p` and the
# record leaves none: then only W0's --conf-sha, if the copy matches it, is
# recorded (with --apply); otherwise FAIL (fail closed).
copy_sha() {
	if [ -f "$COPY.sha256" ]; then
		cat "$COPY.sha256"
		return 0
	fi
	[ -n "$CONF_SHA" ] && [ "$(sha256 -q "$COPY")" = "$CONF_SHA" ] ||
		fail "byte copy $COPY has no recorded SHA-256; rerun nic-apply with W0's --conf-sha"
	[ "$APPLY" = 0 ] || printf '%s\n' "$CONF_SHA" >"$COPY.sha256"
	printf '%s\n' "$CONF_SHA"
}

nic_apply() {
	rocky_stopped || refuse "Rocky must be stopped (vm list and $VMM/rocky) before rocky.conf changes"
	if [ -f "$COPY" ]; then
		copysum=$(copy_sha) || exit 1
		[ "$(sha256 -q "$COPY")" = "$copysum" ] || fail "byte copy $COPY does not match its SHA-256"
		if nic_keys_only; then
			say "rocky.conf already has exactly the three network1 keys"
			journal "result nic-apply rc=0"
			return 0
		fi
		[ "$(sha256 -q "$CONF")" = "$copysum" ] || fail "rocky.conf differs from the copy in more than the three keys"
	else
		[ -n "$CONF_SHA" ] || refuse "--conf-sha (W0's SHA-256 of rocky.conf) is required"
		[ "$(sha256 -q "$CONF")" = "$CONF_SHA" ] || fail "rocky.conf changed since W0"
		[ -z "$(network1_keys)" ] || fail "rocky.conf already has network1 keys"
		journal "intent nic-copy"
		cmd cp -p "$CONF" "$COPY"
		cmd chmod 0600 "$COPY"
		[ "$APPLY" = 0 ] || sha256 -q "$COPY" >"$COPY.sha256"
		journal "result nic-copy rc=0 sha256=$CONF_SHA"
	fi
	journal "intent nic-apply"
	cmd sysrc -f "$CONF" network1_type=virtio-net "network1_switch=$SWITCH" "network1_mac=$MAC"
	[ "$APPLY" = 1 ] || return 0
	nic_keys_only || fail "rocky.conf differs from the copy by more or less than the three keys"
	journal "result nic-apply rc=0"
	say "PASS nic-apply"
}

# pin_gate: every rollback asks first. The marker is written by the driver
# when nfs7-rocky.sh pin-check finds a mount from 172.31.254.1 on Rocky.
pin_gate() {
	if [ -e "$PINNED" ]; then
		printf 'PINNED %s\n' "$(head -n 3 "$PINNED" | tr '\n' ' ')" >&2
		exit 3
	fi
	[ "$PIN_CLEAR" = 1 ] || refuse "rollback needs --pin-clear: run nfs7-rocky.sh pin-check first (section 5a)"
}

rollback_conf() {
	# W0's SHA-256 judges rocky.conf itself, whatever became of the copy.
	if [ -n "$CONF_SHA" ]; then
		if [ "$(sha256 -q "$CONF")" = "$CONF_SHA" ]; then
			# bc5 review round 1, N3: a part check says ok:, so a refusal
			# that follows never leaves a PASS line last on stdout.
			say "ok: rocky.conf is W0's (--conf-sha)"
			return 0
		fi
		[ -s "$COPY" ] || fail "rocky.conf is not W0's (--conf-sha $CONF_SHA) and there is no byte copy $COPY to restore"
	fi
	[ -f "$COPY" ] || { say "no byte copy: rocky.conf was not changed by this run"; return 0; }
	want=$(copy_sha) || exit 1
	# G1 (B7): the copy is checked before anything else, so the dry run
	# checks it too, even while Rocky runs and the restore is refused.
	[ "$(sha256 -q "$COPY")" = "$want" ] || fail "byte copy $COPY does not match its SHA-256 $want"
	[ -z "$CONF_SHA" ] || [ "$want" = "$CONF_SHA" ] || fail "the byte copy's recorded SHA-256 $want is not W0's --conf-sha $CONF_SHA"
	say "ok: byte copy $COPY: SHA-256 $want = its record$([ -z "$CONF_SHA" ] || echo ' = --conf-sha')"
	if [ "$(sha256 -q "$CONF")" = "$want" ]; then
		say "rocky.conf already equals the byte copy"
		return 0
	fi
	rocky_stopped || refuse "Rocky must be stopped to restore rocky.conf (bhyve has no PCI hot-plug)"
	journal "intent rollback-conf"
	cmd cp -p "$COPY" "$CONF"
	[ "$APPLY" = 1 ] || return 0
	[ "$(sha256 -q "$CONF")" = "$want" ] || fail "restored rocky.conf does not match the byte copy's SHA-256"
	journal "result rollback-conf rc=0"
}

rollback_switch() {
	[ "$KEEP_SWITCH" = 0 ] || { say "switch $SWITCH kept (--keep-switch)"; return 0; }
	switch_exists || { say "switch $SWITCH absent"; return 0; }
	journaled switch-apply || refuse "switch $SWITCH was not made by this run; left as it is"
	[ -z "$(bridge_members)" ] || refuse "switch $SWITCH still has members: $(bridge_members)"
	journal "intent rollback-switch"
	cmd vm switch destroy "$SWITCH"
	journal "result rollback-switch rc=0"
}

# slot_check_w3: the state after W3 and W5b (B7): Rocky's last start had
# exactly two virtio-net, network0 at B:S:F and network1 at the filled
# plan's --expect-slot, which vm-bhyve 1.7.5 gives as B:S:F+1; no slot and
# function twice. A third NIC, another slot or a start without network1
# fails (the rollback was planned for W3's state only).
slot_check_w3() {
	slots=$(bhyve_slots) || slots=
	slot_list "$slots"
	[ -n "$slots" ] || fail "undo-check: no bhyve options/devices line in $VMLOG"
	[ -n "$EXPECT_SLOT" ] || fail "undo-check: needs --expect-slot (the filled plan's network1 slot)"
	[ -z "$(printf '%s\n' "$slots" | awk '{print $1}' | sort | uniq -d)" ] || fail "undo-check: a PCI slot and function is used twice"
	nets=$(printf '%s\n' "$slots" | awk '$2=="virtio-net" {print $1}')
	[ "$(printf '%s\n' "$nets" | grep -c .)" = 2 ] ||
		fail "undo-check: want network0 and network1 (two virtio-net) as W3 and W5b left them, found: $(printf '%s\n' "$nets" | tr '\n' ' ')"
	n0=$(printf '%s\n' "$nets" | head -n 1)
	n1=$(printf '%s\n' "$nets" | tail -n 1)
	[ "$n1" = "0:$EXPECT_SLOT" ] || fail "undo-check: network1 is at $n1, the filled plan says 0:$EXPECT_SLOT"
	[ "$(printf '%s\n' "$n0" | awk -F: '{print $1 ":" $2 ":" $3 + 1}')" = "$n1" ] ||
		fail "undo-check: network0 at $n0 does not give network1 0:$EXPECT_SLOT (network0's slot, next function)"
	say "PASS slot check (undo): network0 $n0, network1 $n1, nothing else"
}

# undo_check: the read-only part of rollback, before Rocky is stopped (B7).
undo_check() {
	[ "$APPLY" = 0 ] || refuse "undo-check is read-only; it takes no --apply"
	[ -n "$CONF_SHA" ] || refuse "undo-check needs --conf-sha (W0's SHA-256 of rocky.conf)"
	pin_gate
	state_lines
	slot_check_w3
	[ -f "$JOURNAL" ] || fail "undo-check: no journal $JOURNAL: W3 of $RUN did not run here"
	sed 's/^/journal: /' "$JOURNAL"
	for s in switch-apply nic-apply; do
		grep -q " result $s rc=0\$" "$JOURNAL" || fail "undo-check: the journal has no \"result $s rc=0\""
	done
	! grep -q ' intent rollback-' "$JOURNAL" || fail "undo-check: the journal holds a rollback already; resume it with rollback by hand"
	[ -f "$COPY" ] || fail "undo-check: no byte copy $COPY"
	copysum=$(copy_sha) || exit 1
	[ "$copysum" = "$CONF_SHA" ] || fail "undo-check: the byte copy's recorded SHA-256 $copysum is not W0's $CONF_SHA"
	[ "$(sha256 -q "$COPY")" = "$copysum" ] || fail "undo-check: byte copy $COPY does not match its SHA-256 $copysum"
	nic_keys_only || fail "undo-check: rocky.conf is not the byte copy plus W3's three keys (network1_type virtio-net, network1_switch $SWITCH, network1_mac $MAC)"
	switch_exists || fail "undo-check: switch $SWITCH is absent: not W3's state"
	bridge_exists || fail "undo-check: bridge $BRIDGE is absent: not W3's state"
	say "members of $BRIDGE: $(bridge_members | tr '\n' ' ')"
	! bridge_members | grep -q '^hfsnfs7' || fail "undo-check: a jail's epair is still a member of $BRIDGE (nfs7-jail.sh rollback first)"
	say "PASS undo-check: f3 is as $RUN's W3 left it; the rollback restores the byte copy (SHA-256 $copysum) once Rocky is stopped and destroys switch $SWITCH once it has no member"
}

# status: a report, no verdict (B7: it never runs a check whose fail exits).
status() {
	state_lines
	slots=$(bhyve_slots 2>&1) || slots="(vm-bhyve.log not readable: $slots)"
	slot_list "$slots"
	say "members of $BRIDGE: $(bridge_members | tr '\n' ' ')"
	[ -e "$PINNED" ] && say "PINNED marker: $(head -n 1 "$PINNED")"
	[ -f "$JOURNAL" ] && sed 's/^/journal: /' "$JOURNAL"
	return 0
}

main() {
	parse "$@"
	if [ "$APPLY" = 1 ]; then
		umask 077
		mkdir -p "$KEEP"
		chmod 0700 "$KEEP"
	else
		say "DRY RUN: nothing is changed (add --apply)"
	fi
	case $ACTION in
	dry-run) check_dry ;;
	switch-apply) switch_apply ;;
	nic-apply) nic_apply ;;
	rollback) pin_gate && rollback_conf && rollback_switch && say "PASS rollback (keep directory $KEEP kept)" ;;
	undo-check) undo_check ;;
	status) status ;;
	*) usage ;;
	esac
	dry_run_end $?
}

# dry_run_end RC (task bc5): a dry run that passed ends with its own line,
# never the PASS line of an apply; undo-check and status only read. Returns RC.
dry_run_end() {
	case $ACTION in undo-check | status) return "$1" ;; esac
	[ "$1" != 0 ] || [ "$APPLY" = 1 ] || say "RESULT DRY RUN $ACTION: nothing was done"
	return "$1"
}

main "$@"
