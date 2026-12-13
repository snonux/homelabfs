package txconformance_test

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/txconformance"
)

// families lists every case family the SN25 plan requires.
var families = []string{"rename", "hardlink", "negatives", "duplicates", "delayed-apply", "closure-recovery", "cache"}

func run(t *testing.T, bugs txconformance.Bug) map[string]txconformance.Result {
	t.Helper()
	results := txconformance.Run(txconformance.FakeFactory(bugs), txconformance.Cases())
	byName := make(map[string]txconformance.Result, len(results))
	for _, r := range results {
		byName[r.Case] = r
	}
	return byName
}

func TestSuitePassesAgainstFake(t *testing.T) {
	results := run(t, 0)
	seen := map[string]bool{}
	for name, r := range results {
		seen[r.Family] = true
		if r.Status != txconformance.Pass {
			t.Errorf("%s: %s %s", name, r.Status, r.Detail)
		}
	}
	for _, family := range families {
		if !seen[family] {
			t.Errorf("family %q has no case", family)
		}
	}
}

func TestSuiteRefutesPlantedFakes(t *testing.T) {
	planted := []struct {
		bug      txconformance.Bug
		mustFail []string
	}{
		{txconformance.BugNonAtomic, []string{"delayed-apply/held-commit-invisible", "closure-recovery/crash-after-decision"}},
		{txconformance.BugReexecuteDuplicates, []string{"duplicates/same-id-retry"}},
		{txconformance.BugNoAliasInvalidation, []string{"cache/alias-write-coherence", "cache/mmap-across-restart"}},
		{txconformance.BugSkipPermissions, []string{"negatives/permissions"}},
		{txconformance.BugPrematureReclaim, []string{"hardlink/open-unlink"}},
	}
	for _, p := range planted {
		results := run(t, p.bug)
		for _, name := range p.mustFail {
			r, ok := results[name]
			if !ok {
				t.Fatalf("bug %s: no case %s", p.bug, name)
			}
			if r.Status != txconformance.Fail {
				t.Errorf("bug %s: case %s = %s, want FAIL", p.bug, name, r.Status)
			}
		}
	}
}

func TestSuiteSkipsMissingCapabilities(t *testing.T) {
	results := txconformance.Run(txconformance.TransactionsOnlyFactory(txconformance.FakeFactory(0)), txconformance.Cases())
	var skipped []string
	for _, r := range results {
		switch r.Status {
		case txconformance.Fail:
			t.Errorf("%s failed without capabilities: %s", r.Case, r.Detail)
		case txconformance.Skip:
			if r.Detail == "" {
				t.Errorf("%s skipped without a reason", r.Case)
			}
			skipped = append(skipped, r.Case)
		}
	}
	for _, want := range []string{"delayed-apply/held-commit-invisible", "closure-recovery/crash-after-decision", "hardlink/open-unlink", "cache/mmap-across-restart"} {
		if !slices.Contains(skipped, want) {
			t.Errorf("%s did not skip without its capability", want)
		}
	}
	if !strings.HasPrefix(results[0].Case, "rename/") || results[0].Status != txconformance.Pass {
		t.Errorf("transaction-only cases must still run: %+v", results[0])
	}
}

// TestLabPlanCoversEveryFamily keeps tools/lab/native-txn-plan.py in step
// with Cases().
func TestLabPlanCoversEveryFamily(t *testing.T) {
	source, err := os.ReadFile("../../tools/lab/native-txn-plan.py")
	if err != nil {
		t.Fatal(err)
	}
	match := regexp.MustCompile(`(?s)FAMILIES = \((.*?)\)`).FindSubmatch(source)
	if match == nil {
		t.Fatal("no FAMILIES tuple in the lab driver")
	}
	var planned []string
	for _, quoted := range regexp.MustCompile(`'([a-z-]+)'`).FindAllSubmatch(match[1], -1) {
		planned = append(planned, string(quoted[1]))
	}
	var suite []string
	for _, c := range txconformance.Cases() {
		if !slices.Contains(suite, c.Family()) {
			suite = append(suite, c.Family())
		}
	}
	if !slices.Equal(planned, suite) || !slices.Equal(suite, families) {
		t.Fatalf("lab plan families %v, suite %v, required %v", planned, suite, families)
	}
}
