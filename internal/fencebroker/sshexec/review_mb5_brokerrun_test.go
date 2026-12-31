package sshexec

// Attacks of the independent review of broker-run (docs/reviews/REVIEW-mb5-broker-run.md).

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// "Its plan_sha256 is the digest of just that. So an approval is for these guests with these roles": a plans file that names another role under the
// digest that the person approved is not that plan, and nothing may be stopped for it.
func TestReviewAPlanWithMoreRolesUnderTheApprovedDigest(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t)
	name := filepath.Join(f.dir, "plans.json")
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	const more = `"collateral": [ {"kind": "mount", "subject": "91111111-2222-4333-8444-555555555550"},`
	changed := strings.Replace(string(raw), `"collateral": [`, more, 1)
	if changed == string(raw) {
		t.Fatalf("no such place in\n%s", raw)
	}
	f.put("plans.json", []byte(changed))
	err = f.c.run(t.Context(), f.args)
	if got := f.h.get("calls"); got != "" {
		t.Errorf("the guest was stopped (%q) under an approval of another plan: %v\n%s", got, err, f.out)
	}
}

// The runbook has broker-run tried before there is any attempt (step 12 of section 2). Without a plan it cannot start, not even with nothing asked.
func TestReviewTheFirstTrialNeedsAPlan(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t)
	if err := os.RemoveAll(filepath.Join(f.dir, "calls", "ask")); err != nil {
		t.Fatal(err)
	}
	f.put("plans.json", []byte(`{"plans":[]}`))
	if err := f.c.run(t.Context(), f.args); err == nil || !strings.Contains(err.Error(), "there is none") {
		t.Errorf("%v\n%s", err, f.out)
	}
}
