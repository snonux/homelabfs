#!/bin/bash
# native-suite-way.sh (task br3): how a test of the parts row-* reaches the lab's three
# guests, in the place of tools/cloud/vm.sh. native-suite-window.sh names it to the test
# (HFS_ROWS_WAY) while its window has the guests. Not for use by hand.
#
#   native-suite-way.sh ssh hfs-testN COMMAND       root in the guest, through f3, its host key pinned
#   native-suite-way.sh address hfs-testN           its address on the guests' own network
#   native-suite-way.sh tunnel hfs-testN PORT...    its 127.0.0.1:PORT is this machine's, until this ends
#
# It starts, stops and cuts no guest: whatever asks for that is refused (exit 2).
# shellcheck source=tools/lab/native-suite-window.sh
source "$(dirname "${BASH_SOURCE[0]}")/native-suite-window.sh"
[ -n "${HFS_ROWS_RUN-}" ] || { echo 'REFUSED no window runs this' >&2; exit 2; }
[[ ${2-} =~ ^hfs-test([012])$ ]] || { echo "REFUSED guest ${2-}" >&2; exit 2; }
n=${BASH_REMATCH[1]}
# The ssh takes the place of this script, so that whoever ends this ends it. The test and the
# window bound how long it runs: a daemon runs in such a call.
to=(-o ServerAliveInterval=5 -o ServerAliveCountMax=3 -o ControlMaster=no -o ControlPath=none "${GUEST[@]:1:${#GUEST[@]}-2}" "root@172.31.253.1$((n + 1))")
case $1 in
ssh)
	[ $# = 3 ] || { echo 'REFUSED ssh NAME COMMAND' >&2; exit 2; }
	exec ssh "${to[@]}" "$3"
	;;
address) echo "172.31.253.1$((n + 1))" ;;
tunnel)
	shift 2
	way=()
	for port; do
		[[ $port =~ ^[1-9][0-9]{3,4}$ ]] || { echo "REFUSED port $port" >&2; exit 2; }
		way+=(-R "127.0.0.1:$port:127.0.0.1:$port")
	done
	exec ssh -o ExitOnForwardFailure=yes -N "${way[@]}" "${to[@]}"
	;;
*) echo "REFUSED $1" >&2; exit 2 ;;
esac
