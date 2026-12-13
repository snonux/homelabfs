package fullrestart

import (
	"testing"

	"git.buetow.org/homelabfs/internal/recovery/evidence"
)

// TestOfferLossOnlyWhenBlocked: RC17 hands its computed ACCEPT_LOSS offer
// to the survey; the report carries it only while BLOCKED with every launch
// excluded, never while RECOVERING.
func TestOfferLossOnlyWhenBlocked(t *testing.T) {
	f := newFixture(1, n0)
	c := coordinator(t, f)
	for _, n := range []int{n1, n2} {
		boot(t, c, f, n)
	}
	c.OfferLoss(&evidence.AcceptLoss{Cuts: []evidence.Cut{{Volume: stream(1, 0).Volume, Serial: 1}}})
	hasOffer := func(s Status) bool {
		for _, ch := range decodeReport(t, s).Choices {
			if ch.Action == "ACCEPT_LOSS" {
				return true
			}
		}
		return false
	}
	if s := c.Evaluate(at); s.State != Recovering || hasOffer(s) {
		t.Fatalf("offer while recovering: %+v", s.State)
	}
	c.Expire()
	if s := c.Evaluate(at); s.State != Blocked || !hasOffer(s) {
		t.Fatalf("blocked report without the offer: %s", s.State)
	}
	c.OfferLoss(nil)
	if s := c.Evaluate(at); hasOffer(s) {
		t.Fatal("withdrawn offer still reported")
	}
}
