#!/bin/bash
# guest-vm-rocky.sh (task qc5): Rocky's side of the guest_vm window
# (docs/lab/Guest-vm-window.md). Runs as root, always on stdin:
#     ssh ... root@rocky.lan 'bash -s -- ACTION RUN' < tools/lab/guest-vm-rocky.sh
#
#   facts RUN        read-only: room and what the window needs; exit 1 on BAD
#   setup RUN        the run's folder
#   ready RUN SHA    check the uploaded test binary, make it runnable
#   stage RUN        ask f3's canary for a stage, with this boot's own ID
#   probe RUN        ask its NFS export for FSSTAT, from a reserved port
#   remove RUN       the run's folder
# Nothing is mounted, so nothing here can hang Rocky or hold up its shutdown.
# It changes no unit, no package and no network setting.
# Exit: 0 done, 1 a check failed, 2 refused.
set -euo pipefail
umask 077
P=
action=${1-} RUN=${2-}
[[ $RUN =~ ^guest-vm-[0-9]{8}-r[0-9]{1,2}$ ]] || { echo "REFUSED action and run: $action $RUN" >&2; exit 2; }
DIR=$P/var/tmp/hfs-$RUN

refuse() {
	echo "REFUSED $*" >&2
	exit 2
}
ours() { [ ! -L "$DIR" ] && [ "$(cat "$DIR/run" 2>/dev/null)" = "$RUN" ] || refuse "$DIR is not this run's"; }
role() {
	ours
	cd "$DIR"
	HOMELABFS_LAB_ROLE=$1 HOMELABFS_LAB_DIR=$DIR timeout 100 "$DIR/hfs-lab" '-test.run=^TestGuestVMLab$' -test.v
}
facts() {
	local free c
	for c in sha256sum tar timeout; do command -v "$c" >/dev/null || { echo "BAD no $c"; return 1; }; done
	free=$(df -Pk "$P/var/tmp" | awk 'NR == 2 {print $4}')
	[[ $free =~ ^[0-9]+$ ]] && [ "$free" -ge 1048576 ] || { echo "BAD free in /var/tmp: $free KiB, want 1 GiB"; return 1; }
	echo "OK $free KiB free in /var/tmp"
}

case "$action $#" in
'facts 2') facts ;;
'setup 2')
	[ ! -e "$DIR" ] && [ ! -L "$DIR" ] || refuse "$DIR exists: a run number is never reused"
	mkdir "$DIR"
	echo "$RUN" >"$DIR/run"
	;;
'ready 3')
	ours
	[ "$(sha256sum "$DIR/hfs-lab" | cut -d' ' -f1)" = "$3" ] || refuse 'the uploaded binary differs'
	[ -f "$DIR/guest/guest.json" ] || refuse 'no client files'
	chmod 0500 "$DIR/hfs-lab"
	;;
'stage 2' | 'probe 2') role "$action" ;;
'remove 2')
	[ -e "$DIR" ] || [ -L "$DIR" ] || exit 0
	ours
	rm -r "$DIR"
	;;
*) refuse "action or argument count: $action $#" ;;
esac
