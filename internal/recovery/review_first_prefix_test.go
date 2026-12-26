package recovery_test

import (
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"testing"
)

func reviewFirstPosition(t *testing.T, raw []byte, n uint64, payload any) ([]byte, record.NormalRef) {
	t.Helper()
	r, err := record.DecodeNormal(raw)
	if err != nil {
		t.Fatal(err)
	}
	r.Sequence = n
	if payload != nil {
		r.Payload = payload
	}
	b, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := record.NormalReference(b)
	if err != nil {
		t.Fatal(err)
	}
	return b, ref
}

// The disk has a COMMIT. A has issued PREPARED but has seen neither
// the choice nor the assertion that the choice is durable. Last is an
// independent indication that a report without Choices cannot be true.
func TestReviewSerialChoiceOnlyInLast(t *testing.T) {
	w, c := crashedAt(t, phaseChoice)
	h, s := serialHistory(w), w.submission()
	if got := h.Reconcile(s); got.Hold != recovery.Running || got.Verdicts[c.grantRef].Treatment != recovery.TreatReaccept {
		t.Fatalf("complete report: %v %q", got.Hold, got.Reason)
	}
	r := &s.Reports[0]
	if *r.Payload.Last != *c.choice {
		t.Fatal("expected a final choice")
	}
	r.Payload.Choices = nil
	delete(r.Frames, *c.choice)
	r.Raw, r.Ref = reviewFirstPosition(t, r.Raw, r.Ref.Sequence, r.Payload)
	got := h.Reconcile(s)
	if got.Hold != recovery.Quarantined || len(got.Verdicts) != 0 || got.Seal.State != 0 {
		t.Fatalf("unlisted final choice: hold %v reason %q treatment %v unresolved %d", got.Hold, got.Reason, got.Verdicts[c.grantRef].Treatment, len(got.Seal.Unresolved))
	}
}

// Last and the entire list agree here, but position one is unaccounted
// for. This first-restart path only handles ordinary origin frames.
func TestReviewSerialGapBeforeLast(t *testing.T) {
	w, c := crashedAt(t, phasePrepared)
	h, s := serialHistory(w), w.submission()
	r := &s.Reports[0]
	b, ref := reviewFirstPosition(t, r.Frames[*c.fragment], 2, nil)
	r.Frames = map[record.NormalRef][]byte{ref: b}
	r.Payload.Fragments = []record.NormalRef{ref}
	r.Payload.Last = &ref
	r.Payload.VerifiedThrough = 2
	r.Raw, r.Ref = reviewFirstPosition(t, r.Raw, 3, r.Payload)
	got := h.Reconcile(s)
	if got.Hold == recovery.Running || len(got.Verdicts) != 0 || got.Seal.State != 0 {
		t.Fatalf("incomplete prefix: hold %v reason %q unresolved %d", got.Hold, got.Reason, len(got.Seal.Unresolved))
	}
}
