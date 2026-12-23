package fsservice

import (
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/txconformance"
)

// The SN25 suite against the real engine, view and planner. Every case that
// does not pass is listed with its reason, so a gap cannot hide: a new skip, a
// new failure and an unexpected pass all fail this test.
func TestTransactionServiceConformance(t *testing.T) {
	gaps := map[string]struct {
		status txconformance.Status
		detail string
	}{
		"hardlink/shared-bytes-metadata":        {txconformance.Skip, "no ordinary alias operations"},
		"hardlink/locks":                        {txconformance.Skip, "no ordinary alias operations"},
		"hardlink/open-unlink":                  {txconformance.Skip, "no ordinary alias operations"},
		"cache/alias-write-coherence":           {txconformance.Skip, "no ordinary alias operations"},
		"cache/mmap-across-restart":             {txconformance.Skip, "no ordinary alias operations"},
		"duplicates/unknown-and-retired":        {txconformance.Fail, "retirement: state 5 floor 0"},
		"closure-recovery/crash-after-decision": {txconformance.Fail, errNoResume.Error()},
	}
	var harnesses []*txHarness
	factory := func(fx txconformance.Fixture) (txconformance.Target, error) {
		h, err := newTxHarness(t, fx, nil, nil)
		if err == nil {
			harnesses = append(harnesses, h)
		}
		return h, err
	}
	cases := txconformance.Cases()
	for _, r := range txconformance.Run(factory, cases) {
		gap, known := gaps[r.Case]
		if !known {
			gap.status = txconformance.Pass
		}
		if r.Status != gap.status || !strings.Contains(r.Detail, gap.detail) {
			t.Errorf("%s: %s %q, want %s %q", r.Case, r.Status, r.Detail, gap.status, gap.detail)
		}
		delete(gaps, r.Case)
	}
	if len(gaps) != 0 || len(harnesses) != len(cases) {
		t.Fatalf("cases missing: %v; %d targets", gaps, len(harnesses))
	}
	for _, h := range harnesses {
		h.idle()
		if err := h.Err(); err != nil {
			t.Errorf("service failed: %v", err)
		}
		// The whole chain passes the independent graph rules G-T1..G-T11.
		if err := h.verifyGraph(); err != nil {
			t.Errorf("graph: %v", err)
		}
	}
}

func (h *txHarness) verifyGraph() error {
	h.TransactionService.mu.Lock()
	defer h.TransactionService.mu.Unlock()
	return h.seq.Verify()
}
