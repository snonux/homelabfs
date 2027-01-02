#!/bin/bash
# rows.sh [NAME...]: failure rows of docs/Integration-tests.md on the three FreeBSD VMs n0 (A), n1
# (B) and n2 (C) of three-nodes.sh, with clients that write meanwhile (task 205; docs/lab/Native-suite.md,
# "Rows in VMs"): TestLabRow<NAME>ThreeVMs of internal/daemoncli, all without a NAME:
#   EtcdAndLinks LostHistory PartnerDies SlowReplica   8 to 15 minutes each
#   ResyncInterrupted                                  16 minutes, with the mounts of the Rocky VM r0 as well
#   LaggingSuccessor PausedOwner                       40 to 45 minutes each, with a whole takeover
#   OldOwnerReturns                                    70 minutes, with two takeovers
#   PartnerStops                                       12 minutes, two volumes one after the other
#   PartnerRestarts                                    34 minutes, with a whole takeover
#   NewPartner                                         46 minutes, with two whole takeovers
#   NewPartnerTransactions                             34 minutes, the same with transactions on the volume
#   ThirdGivenUp                                       37 min, with two whole takeovers and transactions
#   ThirdDiesUnderMounts                               17 minutes, with a whole takeover, under the mounts of the Rocky VM r0
#   NewDisk                                            32 minutes, with two whole takeovers; each node loses its disk once
#   NewDiskInATakeover                                 17 minutes, with a whole takeover behind one that is lost with the disk of C
#   FourthNode                                         with two whole takeovers, on a fourth FreeBSD VM, n3; 9 GB of memory
#   AllRestart TakeoverRace                            30 and 13 minutes, with a whole takeover each
#   ThreeVolumes                                       62 minutes, with a whole takeover; 3 GB of memory for each VM
#                                                      (HFS_ROWS_FULL_SPEED=1: its clients write without a pause)
#   FullDisk BrokenDisk SlowPair                       22, 20 and 28 minutes, the disk of each node in turn
#   DamagedJournal                                     50 minutes, with a whole takeover
#   SharedNames                                        15 minutes, clients at two nodes at the same names, with a whole takeover
#   SharedMounts                                       20 minutes, programs in three mounts at the same names, with a whole takeover
# As for takeover.sh the VMs must be off before and are off afterwards; what is missing is made. etcd
# runs on this machine. Each test leaves its folder /hfsdata0/m1-TIME on every VM.
#
# Files as in vm.sh: HFS_VMS. MEM and TB as in vm.sh, here 2048 and 256: about 7 GB of memory, 9 with r0.
# Exit 0 only if all that were asked for passed; a skip is no pass.
set -euo pipefail
cd "$(dirname "$0")/../.."
readonly VM=tools/cloud/vm.sh
export MEM=${MEM:-2048} TB=${TB:-256}
readonly ALL="EtcdAndLinks LostHistory PartnerDies SlowReplica ResyncInterrupted LaggingSuccessor PausedOwner OldOwnerReturns PartnerStops PartnerRestarts NewPartner NewPartnerTransactions ThirdGivenUp ThirdDiesUnderMounts NewDisk NewDiskInATakeover FourthNode AllRestart TakeoverRace ThreeVolumes FullDisk BrokenDisk SlowPair DamagedJournal SharedNames SharedMounts"
[ $# -gt 0 ] || read -ra all <<<"$ALL"
[ $# -gt 0 ] || set -- "${all[@]}"
[ -z "$(printf '%s\n' "$@" | sort | uniq -d)" ] || { echo "a name is there twice"; exit 2; }
for name in "$@"; do
	[[ $name =~ ^[A-Za-z]+$ && " $ALL " == *" $name "* ]] || { echo "no such row test: $name"; exit 2; }
done

# The lock of the other scripts that use these VMs.
lock=${HFS_VMS:-$HOME/hfs-vms}/native-suite
mkdir -p "$lock"
exec 7>"$lock/lock"
flock -n 7 || { echo "another run uses these VMs"; exit 2; }

for v in "n0 freebsd 2400" "n1 freebsd 2401" "n2 freebsd 2402" "r0 rocky 2404"; do
	read -r name kind port <<<"$v"
	$VM address "$name" >/dev/null 2>&1 || $VM make "$kind" "$name" "$port"
done
fourth=
if [[ " $* " == *" FourthNode "* ]]; then
	fourth=n3
	$VM address n3 >/dev/null 2>&1 || $VM make freebsd n3 2403
fi
for n in n0 n1 n2 $fourth; do # the first start of a new VM is two, which the fence host cannot do
	[ -e "${HFS_VMS:-$HOME/hfs-vms}/$n/seeded" ] || { $VM start "$n" 7>&- && $VM stop "$n"; }
done
if $VM list | grep '^\(n[0123]\|r0\) .* running$'; then
	echo "these VMs run: stop them first ($VM stop NAME)"
	exit 2
fi

log=$(mktemp "${TMPDIR:-/tmp}/rows.XXXX")
names=$(IFS='|'; echo "$*")
HFS_M1_FOURTH=$fourth HFS_M1_VMS="n0 n1 n2 r0" go test -count=1 -timeout 660m -v -run "^TestLabRow($names)ThreeVMs\$" ./internal/daemoncli 2>&1 7>&- | tee "$log"
[ "$(grep -cE "^--- PASS: TestLabRow($names)ThreeVMs" "$log")" = $# ] || { echo "NOT GREEN, log $log"; exit 1; }
echo "PASS, log $log"
