package recovery_test

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

// Both volumes are installed and A is the recipient for both. G-10 still
// puts the acceptance in A's stream for the grant's particular volume.
func TestReviewRetainedVolume(t *testing.T) {
	w := newWorld(t)
	other := w.authority.Volumes[0]
	other.Volume, other.Generation, other.Configuration = uid(0x12), uid(0x23), uid(0x34)
	w.authority.Volumes = append(w.authority.Volumes, other)
	var err error
	w.hash, err = record.NormalAuthorityHash(w.authority)
	if err != nil {
		t.Fatal(err)
	}
	c := w.newClaim(0x31, false)
	if err := w.runTo(c, phasePrepared); err != nil {
		t.Fatal(err)
	}
	w.launches = append(w.launches, record.Launch{Node: nodeO, Incarnation: uid(0xc1)})
	s := w.submission()
	if good := recovery.Reconcile(w.ledger(w.previous()), s); good.Hold != recovery.Running {
		t.Fatalf("same volume: %v %s", good.Hold, good.Reason)
	}
	w.aStream.Volume, w.aStream.Generation, w.aStream.Configuration = other.Volume, other.Generation, other.Configuration
	w.aStream.Journal, w.aNext = uid(0xb1), 1
	w.accepted[0].ref = w.aFrame(c.op, w.accepted[0].payload)
	assertRetainedQuarantine(t, w.ledger(w.previous()), s)
}

// An unavailable PREPARED cannot erase a known durable claim past the
// clean end. The second case learns that claim only from CHOICE's bytes.
func TestReviewRetainedHoldOrder(t *testing.T) {
	for _, evidence := range []string{"explicit", "later acceptance"} {
		t.Run(evidence, func(t *testing.T) {
			w := newWorld(t)
			c := w.newClaim(0x31, false)
			if err := w.runTo(c, phaseChoiceAccept); err != nil {
				t.Fatal(err)
			}
			w.launches = append(w.launches, record.Launch{Node: nodeO, Incarnation: uid(0xc1)})
			s := w.submission()
			beyond := s.Reports[0].Payload.VerifiedThrough + 1
			if evidence == "explicit" {
				w.durable = append(w.durable, segment.DurableAssertion{Stream: w.stream, Through: beyond})
			} else {
				a := w.accepted[1].payload
				a.DurableThrough = beyond
				w.accepted[1].ref = w.aFrame(c.op, a)
			}
			l := w.ledger(w.previous())
			assertRetainedQuarantine(t, l, s)
			delete(l.RetainedFrames, *c.prepared)
			assertRetainedQuarantine(t, l, s)
		})
	}
}

func assertRetainedQuarantine(t *testing.T, l recovery.Ledger, s recovery.Submission) {
	t.Helper()
	got := recovery.Reconcile(l, s)
	if got.Hold != recovery.Quarantined || len(got.Seal.Reports)+len(got.Resend) != 0 {
		t.Fatalf("expected quarantine, got %v %s, %d sealed reports, %d resend frames", got.Hold, got.Reason, len(got.Seal.Reports), len(got.Resend))
	}
}
