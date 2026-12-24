package smokeadapter

import (
	"maps"
	"os"
	"slices"
	"testing"
)

// This package has some 200 cases that each need a volume on fake machines. All of them take
// longer than the quick set has (tools/quickset.py), so without HFS_ALL_KILLS=1 the large
// tables run a fixed sample. The full suite sets it (docs/Test-automation.md, "Which tests
// run when"); so does whoever works on one of these tests.
const allCases = "HFS_ALL_KILLS"

// every is the distance between the turns that are tried: n, or each of them.
func every(n int) int {
	if os.Getenv(allCases) != "" {
		return 1
	}
	return n
}

// sample takes each n-th case of a table, in the order of their names, always the same ones,
// and says so in the test's log.
func sample[V any](t *testing.T, n int, cases map[string]V) map[string]V {
	t.Helper()
	if every(n) == 1 {
		return cases
	}
	some := map[string]V{}
	for i, name := range slices.Sorted(maps.Keys(cases)) {
		if i%n == 0 {
			some[name] = cases[name]
		}
	}
	t.Logf("SAMPLE: %d of %d cases; %s=1 runs all", len(some), len(cases), allCases)
	return some
}

func TestSample(t *testing.T) {
	cases := map[string]int{"a": 1, "b": 2, "c": 3, "d": 4}
	t.Setenv(allCases, "")
	if some := sample(t, 3, cases); !maps.Equal(some, map[string]int{"a": 1, "d": 4}) || every(3) != 3 {
		t.Error(some)
	}
	t.Setenv(allCases, "1")
	if all := sample(t, 3, cases); !maps.Equal(all, cases) || every(3) != 1 {
		t.Error(all)
	}
}
