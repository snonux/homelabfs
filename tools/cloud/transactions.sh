#!/bin/bash
# transactions.sh [GO TEST ARGUMENT...]: transactions beside real mounts in VMs (TODO.md, u15). Three FreeBSD storage hosts
# n0, n1 and n2 of three-nodes.sh, and the Rocky VM r0 as the client. What is missing is made, then TestTransactionSuiteThreeVMs
# runs: the kernel of r0 has the volume mounted at A and at C, and the cases of internal/txconformance rename and link between
# the two mounts by "homelabfs transaction". As in takeover.sh the test starts n0 to n2 itself, so they must be off before, and are
# off afterwards; the run leaves its folder /hfsdata0/m1-TIME on every VM. Exit 0 only if it passed; a skip is no pass.
# The takeover with transactions under a mount, TestLabTakeoverMountTransactionsThreeVMs, is in takeover.sh.
#
# Files as in vm.sh: HFS_VMS. MEM and TB as in vm.sh, here 1536 and 256: about 8 GB of memory.
set -euo pipefail
cd "$(dirname "$0")/../.."
readonly VM=tools/cloud/vm.sh
export MEM=${MEM:-1536} TB=${TB:-256}

# The lock of three-nodes.sh, takeover.sh, native-suite.sh and mixed-versions.sh, which use the same VMs.
lock=${HFS_VMS:-$HOME/hfs-vms}/native-suite
mkdir -p "$lock"
exec 7>"$lock/lock"
flock -n 7 || { echo "another run uses these VMs"; exit 2; }

for v in "n0 freebsd 2400" "n1 freebsd 2401" "n2 freebsd 2402" "r0 rocky 2404"; do
	read -r name kind port <<<"$v"
	$VM address "$name" >/dev/null 2>&1 || $VM make "$kind" "$name" "$port"
done
for n in n0 n1 n2; do # the first start of a new VM is two, which the fence host cannot do
	[ -e "${HFS_VMS:-$HOME/hfs-vms}/$n/seeded" ] || { $VM start "$n" 7>&- && $VM stop "$n"; }
done
if $VM list | grep '^n[012] .* running$'; then
	echo "these VMs run: stop them first ($VM stop NAME)"
	exit 2
fi

if ! $VM list | grep '^r0 .* running$'; then
	$VM start r0 7>&-
	trap '$VM stop r0' EXIT
fi
$VM ssh r0 'command -v mount.nfs >/dev/null || dnf -y -q install nfs-utils'

log=$(mktemp "${TMPDIR:-/tmp}/transactions.XXXX")
HFS_M1_VMS="n0 n1 n2 r0" go test -count=1 -timeout 110m -v -run '^TestTransactionSuiteThreeVMs$' "$@" ./internal/daemoncli 2>&1 7>&- | tee "$log"
grep -q '^--- PASS: TestTransactionSuiteThreeVMs' "$log" || { echo "NOT GREEN, log $log"; exit 1; }
echo "PASS, log $log"
