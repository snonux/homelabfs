package viewcontrol

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// The host's bound on ticket families (task uv4).
//
// A family row (family, controller.go) and its latest VIEW_RETIRE receipt
// (Retirements) are kept for good: the row's High/Floor counters are what
// keeps a recycled ticket number retired (recycling.go). Before uv4 nothing
// on the host counted the rows. Only the guest's HFS_VIEW_FAMILIES_MAX
// (4096 per session, families ever created) did, and the LedgerBytes floor
// had no term for them, so a guest that ignored its cap grew the ledger
// until save() exceeded LedgerBytes, which poisons the controller for every
// domain. Now:
//
//   - admitNew refuses the first ticket of a session's family beyond
//     MaxSessionFamilies with ErrFamilyBound before it changes anything.
//     admitNew is the only place a row is created: a VIEW_RETIRE of a family
//     without a row is BLOCKED (the bridge's schema wants through >= 1 and
//     the family's High is 0), and QUERY/CANCEL need an existing ticket.
//
// Open decision, not done in uv4: a family term in validBounds' LedgerBytes
// floor (domains x MaxSessionFamilies x FamilyRowBytes). The bound caps the
// rows at 5.7 MB per session, but the floor does not reserve them, so a
// ledger with little slack can still exceed LedgerBytes at save() before a
// session reaches the bound. The zq3 example spec has 524,288 bytes of
// slack, 376 rows; the term for its two domains is 12 MiB. Each ledger byte
// costs five host bytes (3x WorkBytes, 2x lifecycle endpoint), so the term
// needs 60 MiB of the spec's 4 GiB host budget, which has 38.8 MiB spare:
// ServiceBytes, Sources or HostBytes has to give, the bootstrap fixture has
// to be regenerated, and every test rig's Bounds raised (enforcing the term
// failed 202 tests in four packages). See internal/runtimeprep/README.md.
//
// The bound is a constant, not a Bounds field: the guest's enrollment
// decoder accepts exactly the eight Bounds fields (hfs_go_bounds, patch
// 0005), and a ninth would change every signed enrollment and need a guest
// rebuild. It counts per session, like the guest's cap, and like it counts
// families ever created: rows are never deleted.
//
// The bound counts single families, not pairs. A guest that ignores its own
// cap can therefore get an acquisition family as the last one and then have
// the release of that lease refused, because its control family would be
// one too many. That is the state of a guest that never releases a lease,
// which it could reach without the bound; what then frees the lease is not
// analysed here. A guest that keeps its cap never gets there.
//
// A reopened ledger above the bound is not refused (validateLedger): see
// there.

// MaxSessionFamilies bounds the ticket families one session ever creates.
// It equals the guest's HFS_VIEW_FAMILIES_MAX, so a guest that keeps its own
// cap never meets ErrFamilyBound. A process that takes a lease creates two
// (acquisition and control).
const MaxSessionFamilies = 4096

// FamilyRowBytes is the LedgerBytes share to plan for one retired family:
// its Families row with the owner's full scope plus its Retirements receipt
// row. The encoded pair is 1393 bytes with the largest counters; every scope
// field is a UUID or a SHA-256, so it does not get longer
// (TestFamilyRowBytesCoverTheEncodedRow measures it). 1536 makes a session's
// families 6 MiB. Nothing enforces it yet (see the open decision above).
const FamilyRowBytes = 1536

// ErrFamilyBound refuses the first ticket of a family beyond
// MaxSessionFamilies. It wraps fsapi.NoSpace, the code of the controller's
// other capacity refusals (ticketCapacity); nothing was allocated or saved,
// and every existing family of the session and every other session keeps
// working.
var ErrFamilyBound = fmt.Errorf("%w: session reached its %d view ticket families", fsapi.NoSpace, MaxSessionFamilies)

// familyRoom reports whether session may create one more family. A row
// written before task q64 names no owner until its next use and is not
// counted; such a ledger holds no more of them than it had when q64 landed.
func (c *Controller) familyRoom(session string) bool {
	return c.sessionFamilies(session) < MaxSessionFamilies
}

// sessionFamilies counts the family rows that name session as their owner.
func (c *Controller) sessionFamilies(session string) int {
	n := 0
	for _, f := range c.state.Families {
		if f.Scope != nil && f.Scope.Session == session {
			n++
		}
	}
	return n
}
