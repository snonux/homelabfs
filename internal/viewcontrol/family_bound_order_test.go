package viewcontrol

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/guestbridge"
)

// Task 1x4 closes two test gaps of the uv4 review: the order of the family
// bound and ticketCapacity in admitNew, and what a real reopen does with a
// ledger whose session is over its family bound. Task my4 adds the live-mode
// twin of the order test (the LiveFamilies bound before ticketCapacity).

// releaseState is the lease's release credit as ticketCapacity sees it.
func (r *rig) releaseState(id string) string {
	r.controller.mu.Lock()
	defer r.controller.mu.Unlock()
	l, ok := r.controller.state.Leases[id]
	return fmt.Sprintf("present %v credit %v ticket %q", ok, l.ReleaseCredit, l.ReleaseTicket)
}

// releaseAtBound grants a lease as the session's last family below the
// bound (filled rows + the lease's acquisition family), then sends its
// VIEW_RELEASE, whose control family is one more.
func releaseAtBound(t *testing.T, filled int) (r *rig, lease *guestbridge.ViewLease, before, credit string, err error) {
	r = newRig(t)
	return releaseAtBoundOn(t, r, r.fillFamilies, filled)
}

// releaseAtBoundOn is releaseAtBound on a given rig, whose fill adds the
// filled rows of domain 0 (legacy or live rows).
func releaseAtBoundOn(t *testing.T, r *rig, fill func(i, n int), filled int) (_ *rig, lease *guestbridge.ViewLease, before, credit string, err error) {
	_, description := r.create(0, "release-bound", false)
	fill(0, filled)
	_, granted := r.acquire(0, page(description, 0), "READ")
	if granted.Status != "GRANTED" || granted.Lease == nil {
		t.Fatalf("lease below the bound: %+v", granted)
	}
	lease = granted.Lease
	credit = r.releaseState(lease.ID)
	before = r.ledgerShape()
	payload := map[string]any{"request": r.controlTicket(0), "lease": lease}
	r.physical("VIEW_RELEASE", payload)
	_, err = r.execute(0, "VIEW_RELEASE", payload)
	return r, lease, before, credit, err
}

// TestFamilyBoundBeforeTicketCapacity pins admitNew's order: the family
// bound refuses a VIEW_RELEASE whose control family is one too many before
// ticketCapacity runs, which would otherwise bind the lease's release credit
// (Leases[id].ReleaseTicket) in memory for a ticket that is never admitted.
// Negative: one family fewer and the same release is admitted and spends
// the credit.
func TestFamilyBoundBeforeTicketCapacity(t *testing.T) {
	r, lease, before, credit, err := releaseAtBound(t, MaxSessionFamilies-1)
	if !errors.Is(err, ErrFamilyBound) {
		t.Fatalf("VIEW_RELEASE with family %d: %v, want ErrFamilyBound", MaxSessionFamilies+1, err)
	}
	if after := r.ledgerShape(); after != before {
		t.Fatalf("refused release changed the ledger: %s, was %s", after, before)
	}
	if got := r.releaseState(lease.ID); got != credit {
		t.Fatalf("refused release touched the release credit: %s, was %s", got, credit)
	}

	r, lease, _, credit, err = releaseAtBound(t, MaxSessionFamilies-2)
	if err != nil {
		t.Fatalf("VIEW_RELEASE with family %d: %v, want admitted", MaxSessionFamilies, err)
	}
	if got := r.releaseState(lease.ID); got == credit {
		t.Fatalf("admitted release left the release credit as it was: %s", got)
	}
}

// TestLiveFamilyBoundBeforeTicketCapacity is the live-mode twin (task my4):
// with Bounds.LiveFamilies set, liveNewFamily refuses the VIEW_RELEASE
// whose control family would be row L + 2 before ticketCapacity runs, so
// the lease's release credit stays unbound and the ledger is unchanged. The
// filled rows name processes that have not exited, so the sweep drops
// nothing. Negative: one row fewer and the same release is admitted and
// spends the credit.
func TestLiveFamilyBoundBeforeTicketCapacity(t *testing.T) {
	r := newLiveRig(t, liveL)
	r, lease, before, credit, err := releaseAtBoundOn(t, r, r.fillLiveFamilies, liveL)
	if !errors.Is(err, ErrFamilyBound) {
		t.Fatalf("live VIEW_RELEASE with row %d: %v, want ErrFamilyBound", liveL+2, err)
	}
	if after := r.ledgerShape(); after != before {
		t.Fatalf("refused live release changed the ledger: %s, was %s", after, before)
	}
	if got := r.releaseState(lease.ID); got != credit {
		t.Fatalf("refused live release touched the release credit: %s, was %s", got, credit)
	}

	r = newLiveRig(t, liveL)
	r, lease, _, credit, err = releaseAtBoundOn(t, r, r.fillLiveFamilies, liveL-1)
	if err != nil {
		t.Fatalf("live VIEW_RELEASE with row %d: %v, want admitted", liveL+1, err)
	}
	if got := r.releaseState(lease.ID); got == credit {
		t.Fatalf("admitted live release left the release credit as it was: %s", got)
	}
}

// TestFamilyBoundOverfullLedgerReopens: a legacy ledger saved with a session
// above MaxSessionFamilies (as a host before uv4 could leave it) passes a
// real reopen through New, which TestFamilyBoundKeepsAnOverfullLedgerOpen
// checks only at validateLedger. The reopened controller serves that
// session's existing family, refuses its next one ErrFamilyBound, and gives
// the other domain a new family. Live mode is the opposite: a ledger above
// LiveFamilies + 1 rows can only be corruption and New refuses it Stale.
func TestFamilyBoundOverfullLedgerReopens(t *testing.T) {
	r := newRig(t)
	_, description := r.create(0, "overfull", false)
	_, other := r.create(1, "other", false)
	if _, first := r.acquire(0, page(description, 0), "READ"); first.Status != "GRANTED" {
		t.Fatalf("existing family: %+v", first)
	}
	r.fillFamilies(0, MaxSessionFamilies+8)
	r.controller.mu.Lock()
	must(t, r.controller.save())
	r.controller.mu.Unlock()
	r.reopen()

	if got := r.controller.sessionFamilies(r.scopes[0].Session); got <= MaxSessionFamilies {
		t.Fatalf("reopened ledger has %d rows for the session, want above %d", got, MaxSessionFamilies)
	}
	// The rig's bridges hold the closed controller; after a reopen the
	// requests go to ExchangeView directly, as in the other reopen tests.
	acquire := func(i int, ticket guestbridge.Ticket, access guestbridge.ViewAccess) (json.RawMessage, error) {
		return r.exchange(i, "VIEW_ACQUIRE", map[string]any{"request": ticket, "domain": r.domains[i], "access": access, "mode": "READ", "target": nil})
	}
	if raw, err := acquire(0, r.ticket(0), page(description, 0)); err != nil || status(raw) != "GRANTED" {
		t.Fatalf("existing family after reopen: %s %v", raw, err)
	}
	fresh := guestbridge.Ticket{Anchor: uid(110).String(), Nonce: uid(111).String(), Number: 1}
	fresh.Credentials = r.process(0, 200)
	if _, err := acquire(0, fresh, page(description, 0)); !errors.Is(err, ErrFamilyBound) {
		t.Fatalf("new family after reopen: %v, want ErrFamilyBound", err)
	}
	fresh.Credentials = r.process(1, 201)
	if raw, err := acquire(1, fresh, page(other, 0)); err != nil || status(raw) != "GRANTED" {
		t.Fatalf("other domain's new family after reopen: %s %v", raw, err)
	}
}

// TestLiveLedgerOverBoundRefusedOnReopen: the live counterpart through a
// real reopen (TestLiveLedgerReopenChecks reopens only its first case).
func TestLiveLedgerOverBoundRefusedOnReopen(t *testing.T) {
	for _, tc := range liveLedgerCases() {
		if tc.name == "more than L + 1 rows" {
			liveLedgerWithLease(t).requireReopenRefused(tc)
			return
		}
	}
	t.Fatal("no live case for more than L + 1 rows")
}
