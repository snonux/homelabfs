#!/bin/bash
# labtests.sh [MODULE...]: each test of the lab tools (tools/lab/test_*.py) in a process of its
# own, several at a time (JOBS, default three quarters of the CPUs). They touch no lab. A test
# may use 4 GB where systemd can limit it: one that ran away once took 62 GB and the suite
# with it. LIMIT is the seconds for one test (600): a machine with few cores needs more, since
# test_nfs7_way_out.Sweep starts as many parts at once as there are CPUs. Prints the red ones
# with their last lines, then the count; the whole output of a red one stays in the logs'
# folder, NAME.whole and NAME.stdout. Exit 0 without a red one.
set -u
cd "$(dirname "$0")/../lab" || exit 2
[ $# -gt 0 ] || mapfile -t mods < <(ls test_*.py)
[ $# = 0 ] || mods=("$@")
mods=("${mods[@]%.py}")
JOBS=${JOBS:-$(($(nproc) * 3 / 4 + 1))}
export L CAP='' LIMIT=${LIMIT:-600}
L=$(mktemp -d "${TMPDIR:-/tmp}/labtests.XXXX")
# Some tests take a HOME of their own: without these a test that builds a tool would
# compile everything from nothing (test_power_cut.py: 20 s of all CPUs for each of its tests).
GOCACHE=$(go env GOCACHE) GOMODCACHE=$(go env GOMODCACHE)
export GOCACHE GOMODCACHE
if systemd-run --user --scope -q -p MemoryMax=4G true 2>/dev/null; then
	CAP='systemd-run --user --scope -q -p MemoryMax=4G -p MemorySwapMax=0 -p OOMPolicy=kill'
else
	echo "NOTE no memory limit for a single test here"
fi

one() {
	local out rc
	# python3 is started with the default action for SIGINT: some tests send it and look at the exit.
	# shellcheck disable=SC2086 # CAP is a command with its arguments, or nothing
	out=$($CAP timeout "$LIMIT" python3 -c 'import os,signal,subprocess,sys
signal.signal(signal.SIGINT, signal.SIG_DFL)
name, whole, said = sys.argv[1], sys.argv[2] + ".whole", sys.argv[2] + ".stdout"
with open(whole, "wb") as err, open(said, "wb") as std:
    p = subprocess.run([sys.executable, "-m", "unittest", name], stdout=std, stderr=err)
print("\n".join(open(whole, errors="replace").read().strip().splitlines()[-25:])[:3000])
if p.returncode == 0: os.unlink(whole); os.unlink(said)
sys.exit(p.returncode)' "$1" "$L/$1" 2>&1)
	rc=$?
	# A test that the limit ended has said something too.
	[ -n "$out" ] || out=$(tail -n 25 "$L/$1.whole" 2>/dev/null)
	if [ $rc = 0 ]; then echo "ok $1"; else echo "BAD $rc $1"; echo "$out" | tail -15; fi
}
export -f one

python3 -B - "${mods[@]}" >"$L/names" <<'P' || exit 1
import sys, unittest
sys.path.insert(0, '.')
def walk(s):
    for t in s:
        if isinstance(t, unittest.TestSuite): yield from walk(t)
        else: yield t.id()
for m in sys.argv[1:]:
    print('\n'.join(walk(unittest.defaultTestLoader.loadTestsFromName(m))))
P
# shellcheck disable=SC2016 # the inner bash expands it
xargs -P "$JOBS" -I{} bash -c 'one "$1" >"$L/$1.out"' _ {} <"$L/names"
cat "$L"/*.out >"$L/all"
grep -A15 '^BAD' "$L/all" | cut -c1-240 | head -120
ok=$(grep -c '^ok ' "$L/all") red=$(grep -c '^BAD' "$L/all")
echo "lab tool tests: $(wc -l <"$L/names") in all, $ok ok, $red bad, logs $L"
[ "$red" = 0 ] && [ "$ok" = "$(wc -l <"$L/names")" ]
