#!/bin/bash
# three-nodes.sh [GO TEST ARGUMENT...]: milestone M1 in VMs (TODO.md, step 8). Three FreeBSD
# storage hosts n0, n1 and n2 and a Rocky client r0: what is missing is made, what is off is
# started, then TestLabNFSThreeVMs runs on them. The VMs stay up for the next run, and each
# run leaves its folder /hfsdata0/m1-TIME on every VM. Exit 0 only if the run passed.
#
# Files as in vm.sh: HFS_VMS. About 9 GB of memory. The ports 2400 to 2402 and 2404 of
# 127.0.0.1 must be free for the VMs that are not made yet.
set -euo pipefail
cd "$(dirname "$0")/../.."
readonly VM=tools/cloud/vm.sh VMS="n0 n1 n2 r0"

# One after the other for the download, together for the slow part: each VM starts twice the first time.
for v in "n0 freebsd 2400" "n1 freebsd 2401" "n2 freebsd 2402" "r0 rocky 2404"; do
	read -r name kind port <<<"$v"
	$VM address "$name" >/dev/null 2>&1 || $VM make "$kind" "$name" "$port"
done
pids=()
running=$($VM list | grep ' running$' || true) # not grep -q on the pipe: list would end by SIGPIPE
for v in $VMS; do
	grep -q "^$v port" <<<"$running" || { $VM start "$v" & pids+=($!); }
done
for p in "${pids[@]}"; do wait "$p"; done

# A skip would look green, so the log must have the PASS of this test.
log=$(mktemp "${TMPDIR:-/tmp}/three-nodes.XXXX")
HFS_M1_VMS=$VMS go test -count=1 -timeout 30m -v -run '^TestLabNFSThreeVMs$' "$@" ./internal/daemoncli 2>&1 | tee "$log"
grep -q '^--- PASS: TestLabNFSThreeVMs' "$log" || { echo "NOT GREEN, log $log"; exit 1; }
echo "PASS, log $log"
