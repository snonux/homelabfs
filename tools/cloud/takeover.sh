#!/bin/bash
# takeover.sh [GO TEST ARGUMENT...]: node A dies under load and C takes the volume over with B
# (ad5, docs/spec/Takeover part 19), with real daemons in the FreeBSD VMs n0 (A), n1 (B) and n2 (C)
# of three-nodes.sh: TestLabTakeoverThreeVMs, TestLabTakeoverCutOffThreeVMs with an A that is
# only cut off and a slow disk at B, and TestLabTakeoverTwiceThreeVMs, in which A comes back and
# then B is lost, and TestLabTakeoverControllerDiesThreeVMs, and TestLabTakeoverMountThreeVMs, in which
# the Rocky VM r0 has the volume mounted at C, and TestLabTakeoverMountTransactionsThreeVMs, the same beside transactions, and TestLabTakeoverTransactionsCutThreeVMs, in which A dies while one is asked for, and TestLabTakeoverMountBackThreeVMs, in which C alone or all three nodes
# lose their power under that client and start again before the takeover, and TestLabTakeoverColdThreeVMs and TestLabTakeoverHostCutThreeVMs, in which
# all three nodes were down and B and C start again, and TestLabTakeoverMountDaemonsBackThreeVMs, in which only the daemons of B and C do, and TestLabTakeoverSuccessorColdThreeVMs, the same behind a takeover, and TestLabTakeoverSetThreeVMs, in which A dies while a snapshot set is held, and TestLabTakeoverCommitThreeVMs, in which C dies right behind the commit, and TestLabOlderDiskThreeVMs (docs/design/Fill-an-older-disk.md), in which the disk of C is set back, and TestLabOlderPartnerDiskThreeVMs, in which that of B is, and TestLabRollbackThreeVMs
# (or3, docs/design/Rollback-in-the-daemon.md), in which the volume goes back to a snapshot set twice before a takeover, TestLabRollbackTransactionsThreeVMs, the same with transactions, and TestLabRollbackSetCutThreeVMs, in which the power goes within the cut of a set, and TestLabPowerCycleThreeVMs
# (mv3, docs/Power-cycle-harness.md), in which all is powered off and on again in order under a client of r0, and TestLabOneNodeAwayThreeVMs
# (docs/One-node-away.md), in which one node after the other goes away and comes back while that client writes, and TestLabTwoVolumesPowerThreeVMs, the same with two volumes and then a power-off of both, and TestLabUpgrade*ThreeVMs
# (m15, docs/Upgrade.md), in which all three get a new build under that client, with transactions too, and go back to the older one; they need the history of the repository for the older build. About 20 minutes for each takeover. What is missing is made. etcd runs on this machine,
# so it outlives A. The fence host of the test (internal/recovery/exclusion/fencehost) has to start
# the VMs itself, as a proof of a stop needs the process from its start: the VMs must be off before,
# and are off afterwards. Each test leaves its folder /hfsdata0/m1-TIME on every VM.
#
# TestLabRecoveryBundleVMs (docs/spec/Backup-policy/07-recovery-bundle.md) is not among them, as it needs a fifth VM for the restore, made once and off:
#   tools/cloud/vm.sh make freebsd n3 2403; tools/cloud/vm.sh start n3; tools/cloud/vm.sh stop n3; tools/cloud/vm.sh start r0
#   cd internal; MEM=1536 TB=256 HFS_BUNDLE_VM=n3 HFS_M1_VMS="n0 n1 n2 r0" go test -count=1 -timeout 180m -v -run TestLabRecoveryBundleVMs ./daemoncli
#
# HFS_TAKEOVER_WRITES=600 confirms that many writes before A is lost (TestLabTakeoverThreeVMs, and each test that begins like it), to see
# how the length of a takeover grows with them; takeover_times.py reads it out of the log.
#
# Files as in vm.sh: HFS_VMS. MEM and TB as in vm.sh, here 2048 and 256: about 9 GB of memory.
# Exit 0 only if all passed; a skip is no pass.
set -euo pipefail
cd "$(dirname "$0")/../.."
readonly VM=tools/cloud/vm.sh
export MEM=${MEM:-2048} TB=${TB:-256}

# The lock of three-nodes.sh, native-suite.sh and mixed-versions.sh, which use the same VMs.
lock=${HFS_VMS:-$HOME/hfs-vms}/native-suite
mkdir -p "$lock"
exec 7>"$lock/lock"
flock -n 7 || { echo "another run uses these VMs"; exit 2; }

for v in "n0 2400" "n1 2401" "n2 2402"; do
	read -r name port <<<"$v"
	$VM address "$name" >/dev/null 2>&1 || $VM make freebsd "$name" "$port"
done
for n in n0 n1 n2; do # the first start of a new VM is two, which the fence host cannot do
	[ -e "${HFS_VMS:-$HOME/hfs-vms}/$n/seeded" ] || { $VM start "$n" 7>&- && $VM stop "$n"; }
done
if $VM list | grep '^n[012] .* running$'; then
	echo "these VMs run: stop them first ($VM stop NAME)"
	exit 2
fi

# The client runs beside all tests, and only one needs it.
$VM address r0 >/dev/null 2>&1 || $VM make rocky r0 2404
if ! $VM list | grep '^r0 .* running$'; then
	MEM=1536 $VM start r0 7>&-
	trap '$VM stop r0' EXIT
fi
$VM ssh r0 'command -v mount.nfs >/dev/null || dnf -y -q install nfs-utils'

log=$(mktemp "${TMPDIR:-/tmp}/takeover.XXXX")
HFS_M1_VMS="n0 n1 n2 r0" go test -count=1 -timeout 860m -v -run '^TestLab(Takeover(CutOff|Twice|ControllerDies|Mount|MountTransactions|TransactionsCut|MountBack|MountDaemonsBack|Cold|HostCut|SuccessorCold|Set|Commit)?|Rollback(Transactions|SetCut)?|OlderDisk|OlderPartnerDisk|PowerCycle|OneNodeAway|TwoVolumesPower|Upgrade(Back|Transactions)?)ThreeVMs$' "$@" ./internal/daemoncli 2>&1 7>&- | tee "$log"
[ "$(grep -cE '^--- PASS: TestLab(Takeover(CutOff|Twice|ControllerDies|Mount|MountTransactions|TransactionsCut|MountBack|MountDaemonsBack|Cold|HostCut|SuccessorCold|Set|Commit)?|Rollback(Transactions|SetCut)?|OlderDisk|OlderPartnerDisk|PowerCycle|OneNodeAway|TwoVolumesPower|Upgrade(Back|Transactions)?)ThreeVMs' "$log")" = 25 ] || { echo "NOT GREEN, log $log"; exit 1; }
echo "PASS, log $log"
