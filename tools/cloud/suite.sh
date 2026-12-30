#!/bin/bash
# suite.sh: the full suite of the clean checkout it is called in, as docs/Test-automation.md
# asks for after ten merges: every Go package with -race, the large ones in parts, then the
# tests that mount, then the lab tools' tests. It took 45 minutes on 32 cores with 61 GB.
#
# WIDTH (default: a quarter of the CPUs) is how many parts and packages run at once in each
# group. Below 16 CPUs the groups run one after the other, else together. TMPDIR should be
# in memory (tmpfs): on a slow disk the crash tests take two to seven times as long.
#
# The last line says "SUITE GREEN COMMIT" or "SUITE RED COMMIT"; exit 0 only if green.
set -u
here=$(cd "$(dirname "$0")" && pwd)
cd "$(git rev-parse --show-toplevel)" || exit 2
[ -z "$(git status --porcelain)" ] || { echo "the checkout is not clean"; exit 2; }
# HFS_CL5_LONG: all orders of the repair tests; HFS_ALL_KILLS: every case of internal/smokeadapter.
export HFS_CL5_LONG=1 HFS_ALL_KILLS=1
WIDTH=${WIDTH:-$((($(nproc) + 3) / 4))}
L=$(mktemp -d "${TMPDIR:-/tmp}/suite.XXXX")
LARGE='internal/(fsservice|normalnode|daemoncli|powercut|storage/storagecrash|replication/sequencer)$'
bad=0

# step NAME COMMAND...: output to a file of its own, the exit to NAME.exit
step() {
	local name=$1 t=$SECONDS
	shift
	"$@" >"$L/$name.log" 2>&1
	echo "$? after $((SECONDS - t)) s" >"$L/$name.exit"
}
# shellcheck disable=SC2329 # step calls it
rest() {
	# shellcheck disable=SC2046 # one word for each package
	go test -race -count=1 -p "$WIDTH" -timeout 60m $(go list ./... | grep -vE "$LARGE")
}
together() { if [ "$(nproc)" -ge 16 ]; then "$@" & else "$@"; fi; }

echo "suite of $(git rev-parse HEAD), width $WIDTH, logs $L"
together step packages rest
for p in fsservice normalnode daemoncli powercut storage/storagecrash replication/sequencer; do
	together step "$(basename "$p")" bash "$here/parts.sh" "internal/$p" "$WIDTH" -race
done
wait
RACE=-race step mounts bash "$here/nsmount.sh"
step labtools bash "$here/labtests.sh"

for x in "$L"/*.exit; do
	n=$(basename "$x" .exit)
	echo "$n: exit $(cat "$x")"
	[ "$(cut -d' ' -f1 "$x")" = 0 ] && [ "$n" != packages ] && { tail -1 "$L/$n.log"; continue; }
	[ "$(cut -d' ' -f1 "$x")" = 0 ] || { bad=1; grep -aE '^ *--- FAIL|^FAIL|^panic|DATA RACE|^BAD|build failed|exit [1-9]' "$L/$n.log" | sort | uniq -c | head -30; }
done
echo "packages: $(grep -c '^ok' "$L/packages.log") ok, $(grep -c '^FAIL.*/' "$L/packages.log") red"
[ $bad = 0 ] && { echo "SUITE GREEN $(git rev-parse --short HEAD)"; exit 0; }
echo "SUITE RED $(git rev-parse --short HEAD)"
exit 1
