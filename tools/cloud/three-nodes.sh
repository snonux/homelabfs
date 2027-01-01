#!/bin/bash
# three-nodes.sh [GO TEST ARGUMENT...]: milestone M1 in VMs (TODO.md, step 8), and the same
# volume mounted by a stock Linux kernel. Three FreeBSD storage hosts n0, n1 and n2 and a Rocky
# client r0: what is missing is made, what is off is started, then TestLabNFSThreeVMs,
# TestLabMountThreeVMs, TestLabMountGoesOnThreeVMs (the same with retirement, 400 changes
# and more), TestLabMountCachedThreeVMs (two clients with the mount options of a guest),
# TestLabMountBehaviorThreeVMs (the checks of cmd/hfs-behavior through each mount),
# TestLabInspectThreeVMs (the smoke adapter asks the replicas),
# TestLabSmokeThreeVMs (the smoke adapter makes, checks, keeps and stops such a volume),
# TestLabWholeThreeVMs (a whole smoke run by the real runner, up to the removal; needs root, for
# addresses on the loopback, and about 20 minutes),
# TestLabRestartThreeVMs (cuts the power of n2 and starts it again), TestLabRestartUnderLoadThreeVMs
# (the same while two programs write, HFS_M1_CUTS times), TestLabRestartGoesOnThreeVMs (the same with
# retirement, 200 writes) and TestSnapshotThreeVMs (S01, docs/lab/results/20261229-snapshot-s01-vm/README.md) run on them.
# The last cuts the power of n0 and starts it again. The VMs stay up for the next run, and each
# test leaves its folder /hfsdata0/m1-TIME on every VM, TestLabInspectThreeVMs and
# TestLabSmokeThreeVMs also /var/db/homelabfs-smoke/RUN, TestLabSmokeThreeVMs /var/db/hfs-smoke/HASH;
# TestLabWholeThreeVMs only if it fails. Exit 0 only if all passed.
#
# Not here, since it needs a fifth VM: TestLabMountTwoGuestsThreeVMs, with a second Linux guest.
#   tools/cloud/vm.sh make rocky r1 2405, start all five with TB=256, install nfs-utils on r1, then
#   HFS_M1_GUEST2=r1 HFS_M1_VMS="n0 n1 n2 r0" go test -run TestLabMountTwoGuestsThreeVMs ./internal/daemoncli
#
# Files as in vm.sh: HFS_VMS. About 9 GB of memory. The ports 2400 to 2402 and 2404 of
# 127.0.0.1 must be free for the VMs that are not made yet.
set -euo pipefail
cd "$(dirname "$0")/../.."
readonly VM=tools/cloud/vm.sh VMS="n0 n1 n2 r0"

# The lock of native-suite.sh and mixed-versions.sh, which use the same VMs. No VM and no test
# gets it (7>&-): a VM would keep it for as long as it runs.
lock=${HFS_VMS:-$HOME/hfs-vms}/native-suite
mkdir -p "$lock"
exec 7>"$lock/lock"
flock -n 7 || { echo "another run uses these VMs"; exit 2; }

# One after the other for the download, together for the slow part: each VM starts twice the first time.
for v in "n0 freebsd 2400" "n1 freebsd 2401" "n2 freebsd 2402" "r0 rocky 2404"; do
	read -r name kind port <<<"$v"
	$VM address "$name" >/dev/null 2>&1 || $VM make "$kind" "$name" "$port"
done
pids=()
running=$($VM list | grep ' running$' || true) # not grep -q on the pipe: list would end by SIGPIPE
for v in $VMS; do
	grep -q "^$v port" <<<"$running" || { $VM start "$v" 7>&- & pids+=($!); }
done
bad=0
for p in "${pids[@]}"; do wait "$p" || bad=1; done
[ $bad = 0 ] || { echo "a VM did not start"; exit 1; }
# A VM whose first start timed out can run without the private wire.
$VM ssh r0 "for a in $(for v in n0 n1 n2; do $VM address $v; done | xargs); do ping -c1 -W10 \$a >/dev/null || { echo no way to \$a; exit 1; }; done"

$VM ssh r0 'command -v mount.nfs >/dev/null || dnf -y -q install nfs-utils'

# A skip would look green, so the log must have the PASS of all tests.
log=$(mktemp "${TMPDIR:-/tmp}/three-nodes.XXXX")
HFS_M1_VMS=$VMS go test -count=1 -timeout 165m -v -run '^Test(LabNFS|LabMount|LabMountGoesOn|LabMountCached|LabMountBehavior|LabInspect|LabSmoke|LabWhole|LabRestart|LabRestartUnderLoad|LabRestartGoesOn|Snapshot)ThreeVMs$' "$@" ./internal/daemoncli 2>&1 7>&- | tee "$log"
[ "$(grep -oE '^--- PASS: Test(LabNFS|LabMount|LabMountGoesOn|LabMountCached|LabMountBehavior|LabInspect|LabSmoke|LabWhole|LabRestart|LabRestartUnderLoad|LabRestartGoesOn|Snapshot)ThreeVMs' "$log" | sort -u | wc -l)" = 12 ] || { echo "NOT GREEN, log $log"; exit 1; }
echo "PASS, log $log"
