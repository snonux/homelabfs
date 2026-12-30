package normalnode

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

// Beside B's writes: what B said of its own disk never holds C back, and what C said does
// as soon as C's report ends below it. The seal is the same as without any word.
func TestReviewStatedBesideThePartner(t *testing.T) {
	h, s, partner := partnerHistory(t)
	h.Partner = partner
	plain := h.Reconcile(s)
	if plain.Hold != recovery.Running {
		t.Fatal(plain.Reason)
	}
	b, c, end := partner[0].Ref.Stream, s.Reports[0].Stream, s.Reports[0].Payload.VerifiedThrough
	for _, tc := range []struct {
		stream  record.OriginStream
		through uint64
		runs    bool
	}{{b, 9, true}, {b, 1 << 40, true}, {c, 1, true}, {c, end, true}, {c, end + 1, false}, {c, 1 << 40, false}} {
		g := h
		g.Assertions = []segment.DurableAssertion{{Stream: b, Through: 9}, {Stream: tc.stream, Through: tc.through}, {Stream: c, Through: 1}}
		out := g.Reconcile(s)
		if (out.Hold == recovery.Running) != tc.runs || !tc.runs && out.Reason != "short-asserted-durable" {
			t.Errorf("%x through %d: %v %q", tc.stream.Origin[:2], tc.through, out.Hold, out.Reason)
		}
		if tc.runs {
			x, _, err := recovery.SealFrame(plain.Seal, h.Stream, h.Frontiers.Next, h.Authority.Sequencer, record.Time{})
			y, _, err2 := recovery.SealFrame(out.Seal, h.Stream, h.Frontiers.Next, h.Authority.Sequencer, record.Time{})
			if err != nil || err2 != nil || string(x) != string(y) {
				t.Errorf("another seal through %d", tc.through)
			}
		}
	}
}
