#!/bin/bash
# native-suite-way.sh: tools/lab/native-suite-way.sh for native-suite.sh: the VMs n0 to n2 in the place of the lab's guests.
set -euo pipefail
VM=$(dirname "${BASH_SOURCE[0]}")/vm.sh
[[ ${2-} =~ ^hfs-test([012])$ ]] || { echo "REFUSED guest ${2-}" >&2; exit 2; }
n=${BASH_REMATCH[1]}
case $1 in
ssh | tunnel) exec "$VM" "$1" "n$n" "${@:3}" ;;
address) echo "172.31.253.1$((n + 1))" ;;
*) echo "REFUSED $1" >&2; exit 2 ;;
esac
