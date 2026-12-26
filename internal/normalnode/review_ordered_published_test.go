package normalnode

import (
	"crypto/sha256"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Start with a durable seal and a durable readback. The acknowledgements
// in the two directions cover different bytes, even on the same session.
func TestReviewOrderedPublishedAcknowledgement(t *testing.T) {
	c, p := reviewPublishedPending(t, 9981)
	r := c.nodes[roleA].r
	ticket := *p.ticket
	ticket.exclusion, ticket.proposal = &p.proof, p.report
	next := p.a.serial.Next()
	report := sha256.Sum256(p.readback)
	if report != ticket.report.SHA256 {
		t.Fatal("fixture is missing the exact report")
	}
	for name, ack := range map[string]record.Hash{
		"seal":         sha256.Sum256(ticket.Bytes()),
		"other report": sha256.Sum256(reviewPublishedRetimed(t, p.readback)),
		"no report":    {},
	} {
		if err := ticket.Activate(t.Context(), ack); !errors.Is(err, ErrNotReady) {
			t.Fatalf("%s acknowledgement: %v", name, err)
		}
		reviewPublishedHeld(t, r, p, p.proof.old)
	}
	ticket.proposal = reviewPublishedRetimed(t, p.report)
	if err := ticket.Activate(t.Context(), report); !errors.Is(err, ErrNotReady) {
		t.Fatalf("original acknowledgement for a different proposal: %v", err)
	}
	reviewPublishedHeld(t, r, p, p.proof.old)
	c.machine(func(cl *closure) {
		held := cl.machine.Coverage()
		if len(held) != 1 || held[0].Holder != p.proof.old || held[0].Through+1 != ticket.report.Sequence || cl.serial.Next() != next {
			t.Error("acknowledgement changed coverage or extended A's journal")
		}
	})
}
