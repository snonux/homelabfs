#!/bin/bash
# canary.sh [NAME...]: the canary exercises of hfs-lab (ov3, docs/Canary-exercises.md) on real VMs, as an operator gives them.
# Names: whole (TestLabCanaryVMs: deploy, restore, fence, remove) and power (TestLabCanaryPowerVMs: deploy, load, power-off and power-on with
# the generated manifest, remove); both without a name.
#
# The VMs are n0, n1, n2 (nodes, off before and off afterwards), r0 (client, Rocky) and, for whole, n3 (the store that never knew the
# volume). What is missing is made. About 10 GB of memory. Run nothing beside it on emulated VMs.
# Files as in vm.sh: HFS_VMS. Exit 0 only if all that was asked for passed; a skip is no pass.
set -euo pipefail
cd "$(dirname "$0")/../.."
readonly VM=tools/cloud/vm.sh
export MEM=${MEM:-1536} TB=${TB:-256}
vms=${HFS_VMS:-$HOME/hfs-vms}

# The lock of takeover.sh and the other suites, which use the same VMs.
mkdir -p "$vms/native-suite"
exec 7>"$vms/native-suite/lock"
flock -n 7 || { echo "another run uses these VMs"; exit 2; }

[ $# -gt 0 ] || set -- whole power
tests=()
for name in "$@"; do
	case $name in
	whole) tests+=(TestLabCanaryVMs) ;;
	power) tests+=(TestLabCanaryPowerVMs) ;;
	*) echo "whole or power, not $name"; exit 2 ;;
	esac
done

for v in "n0 2400" "n1 2401" "n2 2402" "n3 2403"; do
	read -r name port <<<"$v"
	$VM address "$name" >/dev/null 2>&1 || $VM make freebsd "$name" "$port"
	[ -e "$vms/$name/seeded" ] || { $VM start "$name" 7>&- && $VM stop "$name"; }
done
if $VM list | grep '^n[0123] .* running$'; then
	echo "these VMs run: stop them first ($VM stop NAME)"
	exit 2
fi
$VM address r0 >/dev/null 2>&1 || $VM make rocky r0 2404
if ! $VM list | grep '^r0 .* running$'; then
	$VM start r0 7>&-
	trap '$VM stop r0' EXIT
fi
$VM ssh r0 'command -v mount.nfs >/dev/null && command -v python3 >/dev/null || dnf -y -q install nfs-utils python3'

log=$(mktemp "${TMPDIR:-/tmp}/canary.XXXX")
pattern="^($(IFS='|'; echo "${tests[*]}"))$"
HFS_BUNDLE_VM=n3 HFS_M1_VMS="n0 n1 n2 r0" go test -count=1 -timeout 300m -v -run "$pattern" ./internal/daemoncli 2>&1 7>&- | tee "$log"
[ "$(grep -cE '^--- PASS: TestLabCanary' "$log")" = ${#tests[@]} ] || { echo "NOT GREEN, log $log"; exit 1; }
echo "PASS, log $log"
