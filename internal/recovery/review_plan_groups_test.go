package recovery

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"slices"
	"testing"
)

func TestReviewPlanRetryKeepsSealedGroupAndBytes(t *testing.T) {
	m, p, older := reviewReportMachine(t)
	s := m.cfg.Streams[0]
	m.scans = []Scan{reviewReportScan(t, s, older, 46), reviewReportScan(t, s, m.cfg.Previous, 45)}
	m.attestation = []byte{5, 6, 7}
	var plans []ReportIntent
	m.cfg.SaveReportIntent = func(_ context.Context, plan ReportIntent) error {
		if len(p.sent) != 2*len(plans) {
			t.Fatal("sequencer called before persisting plan")
		}
		plans = append(plans, plan)
		plan.Attestation[1] = 0
		return nil
	}
	if _, err := m.Step(t.Context()); !errors.Is(err, errReviewReportBusy) || len(p.sent) != 2 || len(plans) != 1 {
		t.Fatalf("first attempt %v, %d sent, %d plans", err, len(p.sent), len(plans))
	}
	newSum := sha256.Sum256(p.sent[0].Reports[0].Raw)
	oldSum := sha256.Sum256(p.sent[1].Reports[0].Raw)
	digest := sha256.Sum256(slices.Concat(newSum[:], oldSum[:]))
	for _, sub := range p.sent {
		sub.Reports[0].Raw[0] ^= 1
		sub.Reports[0].Payload.Last.Sequence = 999
		sub.Attestation[0] = 0
	}
	if st, err := m.Step(t.Context()); err != nil || st.Phase != Installing || len(p.sent) != 3 || len(plans) != 2 {
		t.Fatalf("second attempt %+v %v, %d sent, %d plans", st, err, len(p.sent), len(plans))
	}
	for _, plan := range plans {
		if plan.Count != 2 || plan.Digest != digest || plan.Attempt != m.cfg.Attempt || plan.Exclusion != m.exclusion {
			t.Fatalf("incomplete or changed plan %+v", plan)
		}
	}
	last := p.sent[2]
	if last.Old != older || !bytes.Equal(last.Attestation, []byte{5, 6, 7}) || last.Reports[0].Payload.Last.Sequence != 1 || sha256.Sum256(last.Reports[0].Raw) != oldSum {
		t.Fatal("sequencer or intent store changed retry")
	}
}
