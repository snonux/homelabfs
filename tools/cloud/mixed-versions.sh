#!/bin/bash
# mixed-versions.sh [COMMIT] [--out DIR]: the first pass of row M03 (task m15): an old and a new
# build in one cluster of three FreeBSD VMs. COMMIT is the old build (default: main of
# 2026-12-23, before --version-gate); the new one is this checkout, with --version-gate.
#
# The part `upgrade` (internal/nativesuite/upgrade.go judges it):
#   1. all three daemons are old, then C, then B, then A becomes new. In each step every node has
#      a new journal, and at its end the other two have acknowledged all of it. The bytes on the
#      three disks are compared once, at the end of the part.
#   2. with all new, C greets A in a later version of the wire format: A refuses it by that
#      version. None loses READY for more than 20 s, and nothing is owed afterwards.
#   3. on each node the new build is started over copies of the state: with a later format of
#      cluster.json, with a journal of a later format, and for another volume. Each start has to
#      be refused for just that, and must change nothing in the copy.
#
# What it does not show: an upgrade without a full stop. Every step stops all three daemons cleanly and
# gives them a new authority. No client reads or writes, and the journals are synthetic. With clients,
# and one daemon after the other: TestLabUpgradeThreeVMs in takeover.sh (docs/Upgrade.md). It is no lab run and no PASS of M03.
#
# VMs, files, lock and exit codes are those of native-suite.sh, which this sources.
set -euo pipefail
OLD=8203bd29f OUT_ARG=()
while [ $# -gt 0 ]; do
	case $1 in
	--out) [ $# -ge 2 ] || { echo '--out needs a value' >&2; exit 2; }; OUT_ARG=(--out "$2"); shift ;;
	-*) sed -n '2,/^set /p' "$0" | grep '^#' >&2; exit 2 ;;
	*) OLD=$1 ;;
	esac
	shift
done
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
readonly OLD HERE
git -C "$HERE" rev-parse -q --verify "$OLD^{commit}" >/dev/null || { echo "no commit $OLD here; in a shallow clone: git fetch --unshallow" >&2; exit 2; }
# Two builds with the gate would show nothing about the step to it.
! git -C "$HERE/../.." cat-file -e "$OLD:internal/daemoncli/version_gate.go" 2>/dev/null || { echo "$OLD has the version gate already: no old build" >&2; exit 2; }
# shellcheck source=tools/cloud/native-suite.sh
source "$HERE/native-suite.sh" --parts etcd "${OUT_ARG[@]}"

build_old() {
	mkdir "$BUILD/old" && git -C "$TOP" archive "$OLD" | tar -xf - -C "$BUILD/old" &&
		CGO_ENABLED=0 GOOS=freebsd GOARCH=amd64 go -C "$BUILD/old" build "${SAME[@]}" -ldflags='-s -w' -o "$BUILD/homelabfs.old" ./cmd/homelabfs
}
build_old || { echo "$OLD does not build" >&2; exit 2; }

more_parts() { CASES+=(upgrade) SOME="$SOME upgrade"; }

eval "base_$(declare -f guests_up)"
guests_up() {
	local n sum
	[ "$UP" = 0 ] || return 0
	base_guests_up || return 1
	sum=$(sha_of "$BUILD/homelabfs.old")
	echo "$(git -C "$TOP" log -1 --format='%H of %cs' "$OLD"), FreeBSD binary sha256 $sum" >"$E/old-build"
	for n in 0 1 2; do
		FENCE_CALL=900 on "$n" "cat >$ROOT/bin/homelabfs.old" <"$BUILD/homelabfs.old" &&
			on "$n" "chmod 0500 $ROOT/bin/homelabfs.old && [ \$(sha256 -q $ROOT/bin/homelabfs.old) = $sum ]" </dev/null || { say "STOP: guest $n did not take the old build"; UP=0; return 1; }
	done
}

# lifetimes BUILD BUILD BUILD: a new daemon on every node, with these builds, and one authority.
lifetimes() {
	local n runs=("$@") inc=()
	for n in 0 1 2; do
		native "$n" start -part "$C" -name daemon -build "${runs[n]}" && native "$n" incarnation -part "$C" -within 60s || return 1
		inc+=("$(cat "$D/last.out")")
	done
	INC_C=${inc[2]}
	for n in 0 1 2; do
		native "$n" install -part "$C" -build "${runs[n]}" -a 0 -b 1 -incarnation-a "${inc[0]}" -incarnation-b "${inc[1]}" || return 1
	done
}
part_upgrade() {
	each prepare -part "$C" || return 1
	each seed -part "$C" -frames "$FRAMES" && stage all-old && lifetimes old old old && all_well && halt || return 1
	each seed -part "$C" -frames "$FRAMES" -number 2 && stage new-C && lifetimes old old new && all_well && halt || return 1
	each seed -part "$C" -frames "$FRAMES" -number 3 && stage new-B-C && lifetimes old new new && all_well && halt || return 1
	each seed -part "$C" -frames "$FRAMES" -number 4 && stage all-new && lifetimes new new new && all_well || return 1
	native 2 probe -part "$C" -peer 0 -incarnation-a "$INC_C" && stage greeted && all_well && halt || return 1
	each refuse -part "$C"
}

suite
