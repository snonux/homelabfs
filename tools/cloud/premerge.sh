#!/bin/bash
# premerge.sh [BASE]: the checks before a merge to main (docs/Test-automation.md, "Which tests
# run when"), for the clean checkout it is called in, against BASE (default origin/main): names
# of tests that are gone, the quick set, the tests that mount, docs checks, the CSI rehearsal's
# offline tests, a search for secrets. "ALL PASS COMMIT" and exit 0 only if everything is green. Beside it run revdeps.sh.
set -uo pipefail
here=$(cd "$(dirname "$0")" && pwd)
base=${1:-origin/main}
L=$(mktemp -d "${TMPDIR:-/tmp}/premerge.XXXX")
cd "$(git rev-parse --show-toplevel)" || exit 2
[ -z "$(git status --porcelain)" ] || { echo "the checkout is not clean"; exit 2; }
bad=0

# gone: a deleted test that no other file has. Explain each in the merge commit, or bring it back.
gone() {
	git diff "$base" HEAD -- '*_test.go' '*.py' | grep -E '^-\s*(func Test|def test_)' |
		sed -E 's/^-\s*(func|def) ([A-Za-z0-9_]+).*/\2/' | while read -r n; do
		git grep -qE "(func|def) $n\b" HEAD -- '*_test.go' '*.py' || echo "$n"
	done
}

docs() {
	local k
	# shellcheck disable=SC2086 # each word of k is an argument
	for k in "doc_index.py check" "check_doc_size.py --base $base" "check_links.py --live" check_readme_size.py; do
		python3 tools/docs/$k >"$L/doc" 2>&1 || { echo "FAIL $k"; tail -3 "$L/doc"; }
	done
	python3 tools/cloud/test_csi_vms.py >"$L/csi" 2>&1 || { echo "FAIL test_csi_vms.py"; tail -5 "$L/csi"; }
	gitleaks git --redact --no-banner --log-opts="$base..HEAD" . >"$L/leaks" 2>&1 || echo "FAIL gitleaks: $L/leaks"
}

# The repository is public: no key, password, home path or new private address in new lines.
private() {
	git diff "$base" HEAD | grep '^+' |
		grep -nEi '(BEGIN [A-Z ]*PRIVATE|passwd|api[_-]?key|/home/[a-z]+|192\.168\.)' | cut -c1-160 | head -5
}

python3 tools/quickset.py "$base" >"$L/quick" 2>&1 &
quick=$!
bash "$here/nsmount.sh" >"$L/mounts" 2>&1 &
mounts=$!
g=$(gone); d=$(docs); s=$(private)
wait $quick; q=$?
wait $mounts; m=$?
[ -z "$g" ] || { bad=1; echo "tests that are gone: $g"; }
[ -z "$d" ] || { bad=1; echo "$d"; }
[ -z "$s" ] || { bad=1; echo "look at these lines, the repository is public:"; echo "$s"; }
grep -E '^FAIL|RESULT|^NOTE' "$L/quick" | cut -c1-200
echo "quick set exit $q"
echo "tests that mount exit $m"
[ $m = 0 ] || grep -vE 'exit 0,' "$L/mounts" | head -20
[ $q = 0 ] && [ $m = 0 ] && [ $bad = 0 ] && { echo "ALL PASS $(git rev-parse --short HEAD)"; exit 0; }
echo "NOT GREEN, logs in $L"
exit 1
