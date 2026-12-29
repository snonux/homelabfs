#!/bin/bash
# suite-vms.sh: what native-suite.sh (with mixed-versions.sh) and security-suite.sh share: the VMs n0 to n2 of this
# machine and the binaries. Sourced by both, with TOP, VM and VMS_DIR set.

# vms_locked: one run of either suite at a time. The lock is file descriptor 7.
vms_locked() {
	mkdir -p "$VMS_DIR/native-suite"
	exec 7>>"$VMS_DIR/native-suite/lock"
	flock -n 7 || { echo 'another run of a suite has the VMs' >&2; exit 2; }
}

# vms_up: one after the other for the download, together for the slow first start.
vms_up() {
	local n running pids=() p bad=0
	for n in 0 1 2; do "$VM" address "n$n" >/dev/null 2>&1 || "$VM" make freebsd "n$n" "240$n"; done
	running=$("$VM" list | grep ' running$' || true)
	for n in 0 1 2; do
		# Without the lock, which a VM would keep for as long as it runs.
		grep -q "^n$n port" <<<"$running" || { "$VM" start "n$n" 7>&- & pids+=($!); }
	done
	for p in "${pids[@]}"; do wait "$p" || bad=1; done
	[ "$bad" = 0 ] || { echo 'a VM did not start' >&2; exit 2; }
}

# build DIR: the daemon and the tool, for here and for the guests. The same source gives the
# same bytes, from whatever folder: mixed-versions.sh compares two builds by them.
SAME=(-trimpath -buildvcs=false)
build() {
	local c
	for c in homelabfs hfs-native; do
		CGO_ENABLED=0 go -C "$TOP" build "${SAME[@]}" -ldflags="-s -w" -o "$1/$c" "./cmd/$c"
		CGO_ENABLED=0 GOOS=freebsd GOARCH=amd64 go -C "$TOP" build "${SAME[@]}" -ldflags="-s -w" -o "$1/$c.freebsd" "./cmd/$c"
	done
}

# on_n N COMMAND: root on VM nN, bounded.
on_n() {
	local n=$1
	shift
	timeout -k 5 "${FENCE_CALL:-150}" "$VM" ssh "n$n" "$@"
}
