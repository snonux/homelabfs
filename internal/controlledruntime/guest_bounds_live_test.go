package controlledruntime

import (
	"testing"

	"git.buetow.org/homelabfs/internal/viewcontrol"
)

// TestGuestViewBoundsLiveFamilies: guestViewBounds mirrors validBounds' live
// mode (task vv4 S2): LiveFamilies is 0 or within [2, MaxLiveFamilies], and
// a live enrollment's LedgerBytes floor gains domains x (L + 1) x
// (FamilyRowBytes + SealRowBytes), exactly.
func TestGuestViewBoundsLiveFamilies(t *testing.T) {
	base := viewcontrol.Bounds{Tickets: 64, ControlTickets: 32, Reservations: 4, Identities: 256, Sources: 64, SourceBytes: 64 << 10, WorkBytes: 320 << 20}
	floor := base.Reservations*(128<<10) + int(base.SourceBytes)*base.Sources*3 + (base.Tickets+base.ControlTickets)*(128<<10) + base.Identities*(32<<10)
	term := func(l int) int { return 2 * (l + 1) * (viewcontrol.FamilyRowBytes + viewcontrol.SealRowBytes) }
	for _, c := range []struct {
		name         string
		live, ledger int
		want         bool
	}{
		{"legacy at today's floor", 0, floor, true},
		{"live at its floor", 4, floor + term(4), true},
		{"live one byte below its floor", 4, floor + term(4) - 1, false},
		{"live at today's floor", 4, floor, false},
		{"live 1", 1, floor + term(1), false},
		{"live negative", -1, floor, false},
		{"live maximum", viewcontrol.MaxLiveFamilies, floor + term(viewcontrol.MaxLiveFamilies), true},
		{"live above maximum", viewcontrol.MaxLiveFamilies + 1, floor + term(viewcontrol.MaxLiveFamilies+1), false},
	} {
		b := base
		b.LiveFamilies, b.LedgerBytes = c.live, c.ledger
		if got := guestViewBounds(b, 2); got != c.want {
			t.Errorf("%s: guestViewBounds %v, want %v", c.name, got, c.want)
		}
	}
}
