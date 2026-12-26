package recovery_test

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// The report proves a staged fragment and no choice. A COMMIT in the
// side map at the report's own position cannot be part of that prefix.
func TestReviewReportDoesNotAdmitUnlistedCommit(t *testing.T) {
	w := newWorld(t)
	c := w.newClaim(0x31, false)
	if err := w.runTo(c, phasePrepared); err != nil {
		t.Fatal(err)
	}
	w.launches = append(w.launches, record.Launch{Node: nodeO, Incarnation: uid(0xc1)})
	l, s := w.ledger(w.previous()), w.submission()
	if r := recovery.Reconcile(l, s); r.Hold != recovery.Running || r.Verdicts[c.grantRef].Treatment != recovery.TreatDecline {
		t.Fatalf("staged fragment: hold %v, reason %q, verdict %+v", r.Hold, r.Reason, r.Verdicts[c.grantRef])
	}
	report := &s.Reports[0]
	raw, err := record.EncodeNormal(record.NormalRecord{
		Stream: report.Stream, Sequence: report.Ref.Sequence, Creator: s.Old,
		Operation: c.op, Observed: record.Time{Seconds: 2},
		Payload: record.OriginChoice{Grant: c.grantRef, Slot: c.grant.Slot, Choice: 1,
			Prepared: c.prepared, Fragment: []record.NormalRef{*c.fragment}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ref, err := record.NormalReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	report.Frames[ref] = raw
	if r := recovery.Reconcile(l, s); r.Hold != recovery.Quarantined || len(r.Seal.Reports)+len(r.Resend) != 0 {
		t.Fatalf("COMMIT at %d past prefix %d: hold %v, verdict %+v, sealed %d, resend %d",
			ref.Sequence, report.Payload.VerifiedThrough, r.Hold, r.Verdicts[c.grantRef], len(r.Seal.Reports), len(r.Resend))
	}
}
