# shellcheck shell=bash
# canary-hand.sh (task yk5, CN10): what docs/lab/Canary-run.md types beside the
# driver canary-window.sh: reads of the two hosts, and nothing that the driver
# has an action for.
#
#     RUN=canary-YYYYMMDD-rN; . tools/lab/canary-hand.sh
#
# Sourced, in bash, at the root of the checkout. It makes no call when it is
# sourced, and writes nothing into the run's journal. A tool that it sends is
# the reviewed copy that `plan` made, compared with the plan as the driver does.
#
#   f3 CMD, rocky CMD    one command there, with a time limit
#   client status        nfs7-client.sh on Rocky: holder and mounts
#   load status          canary-load.sh on Rocky: unit, rounds, errors
#   left_f3, left_rocky  what is there after the end

[[ ${RUN-} =~ ^canary-([0-9]{8})-(r[0-9]{1,3})$ ]] || { echo "REFUSED RUN is '${RUN-}', not canary-YYYYMMDD-rN" >&2; return 2; }
E=$PWD/docs/lab/results/${BASH_REMATCH[1]}-canary-${BASH_REMATCH[2]}
COPIES=$E/reviewed/tools/lab # the reviewed copies

f3() { timeout -k 5 100 ssh -o BatchMode=yes -o ConnectTimeout=10 f3 "$@"; }
rocky() {
	timeout -k 5 200 ssh -o BatchMode=yes -o StrictHostKeyChecking=yes -o "UserKnownHostsFile=$PWD/docs/lab/rocky-known_hosts" \
		-o HostKeyAlias=rocky -o ConnectTimeout=10 root@rocky.lan "$@"
}

# reviewed_copy NAME: that copy's path, if it is still the plan's.
reviewed_copy() {
	[ -f "$E/plan.json" ] || { echo "REFUSED no $E/plan.json: plan --apply first, at the root of the checkout" >&2; return 2; }
	python3 -c 'import hashlib, json, sys
e, name = sys.argv[1:]
plan = open(e + "/plan.json", "rb").read()
copy = open("%s/reviewed/tools/lab/%s" % (e, name), "rb").read()
same = hashlib.sha256(plan).hexdigest() == open(e + "/plan.sha256").read().strip()
sys.exit(not same or hashlib.sha256(copy).hexdigest() != json.loads(plan)["artifacts"][name])' "$E" "$1" 2>/dev/null ||
		{ echo "REFUSED $COPIES/$1 is missing or not as planned" >&2; return 2; }
	echo "$COPIES/$1"
}

# on_rocky NAME ACTION ARGS...: the reviewed tool, on stdin.
on_rocky() {
	local copy
	copy=$(reviewed_copy "$1") || return
	rocky "bash -s -- $2 --run $RUN ${*:3}" <"$copy"
}
client() { on_rocky nfs7-client.sh "$@"; }
load() { on_rocky canary-load.sh "$@"; }

left_f3() {
	f3 "doas -n /bin/sh -c 'jls name; ifconfig -l; zfs list -H -o name -r zroot/hfs-canary; ls -A /var/tmp; sockstat -4l -p 32049; echo LEFT f3 end'" </dev/null
}
left_rocky() {
	rocky 'ls -A /var/tmp /run | grep hfs; nmcli -t -f NAME connection show; nft list tables; systemctl list-units --all --no-legend "hfs-canary-*"' </dev/null
	on_rocky nfs7-rocky.sh pin-check
}
