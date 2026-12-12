package viewcontrol

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/guestbridge"
)

// The host's bound on ticket families (task uv4).
//
// In legacy mode a family row (family, controller.go) and its latest
// VIEW_RETIRE receipt (Retirements) are kept for good: the row's High/Floor
// counters are what keeps a recycled ticket number retired (recycling.go).
// Live mode is the exception: the sweep of exited processes drops them
// (family_retirement.go, step S3). Before uv4 nothing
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
// Decided for legacy mode (task 1x4, 2026-12-12): no family term in
// validBounds' LedgerBytes floor (domains x MaxSessionFamilies x
// FamilyRowBytes) and no budget change; live mode is the fix, and the zq3
// spec runs it. Legacy mode keeps the risk described here. The bound caps the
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
// In legacy mode (Bounds.LiveFamilies == 0) the bound is the constant
// MaxSessionFamilies. It counts per session, like the guest's cap, and like
// it counts families ever created: rows are never deleted. It is a constant
// because the old guest's enrollment decoder accepts exactly eight Bounds
// fields (hfs_go_bounds, patch 0005).
//
// Live mode (task vv4, docs/design/vv4-family-retirement.md) is the ninth,
// optional field Bounds.LiveFamilies. With omitempty it changes only the
// enrollments that set it: every enrollment without it keeps its signed
// bytes, enrollment hash, profile hash and ledger. An old guest refuses an
// enrollment that sets it, and an old host fails its operator signature
// (the decoded bytes lack the field), so neither serves it by mistake. In
// live mode:
//
//   - familyRoom counts the rows present against LiveFamilies + 1 (the
//     guest counts places to LiveFamilies; the + 1 is the family of the
//     session's latest protected VIEW_RETIRE, ledger.LastRetire, which the
//     later sweep never drops);
//   - admitNew writes family.Process, grantLease and renewLease write
//     leaseState.Process, protectRetirement writes LastRetire;
//   - validateLedger runs validLiveLedger;
//   - validBounds adds liveFamiliesBytes to the LedgerBytes floor, so the
//     rows a session can hold and their terminal seal copies are reserved.
//
// Step S3 (family_retirement.go) adds the sweep: when a live session is at
// LiveFamilies + 1 rows, admitNew drops the families of processes the
// provider's protected snapshot records as exited (rule N keeps the
// LastRetire family), and the dropped-family gate refuses any later request
// of such a family that a fresh row would wrongly admit.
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
// families 6 MiB. With live mode's family.Process the pair measures 1442.
// Legacy mode does not reserve it (decided, see above); live mode
// does (liveFamiliesBytes).
const FamilyRowBytes = 1536

// MaxLiveFamilies is the largest Bounds.LiveFamilies (design 3.8): the host
// keeps at most LiveFamilies + 1 rows, which stays within the guest's
// compile-time HFS_VIEW_FAMILIES_MAX.
const MaxLiveFamilies = MaxSessionFamilies - 1

// SealRowBytes is the LedgerBytes share to plan for one family row's copy in
// a terminal seal snapshot (SealTerminal copies every row of the scope into
// ledger.Terminal while the real rows stay). The copy with the largest
// counters, a Process and its key measures 1245 bytes in the ledger
// (TestFamilyRowBytesCoverTheEncodedRow; the design's 1168 left out the key).
const SealRowBytes = 1280

// ErrFamilyBound refuses the first ticket of a family beyond the session's
// bound (MaxSessionFamilies, or LiveFamilies + 1 rows in live mode). It wraps fsapi.NoSpace, the code of the controller's
// other capacity refusals (ticketCapacity); nothing was allocated or saved,
// and every existing family of the session and every other session keeps
// working.
//
// Unlike those, it is final for its bridge cell (guestbridge.Final, task
// 6y4): the lane worker retries a plain NoSpace every 10 ms, but only a
// guest that ignores its own count reaches this bound (design 3.7), and in
// legacy mode no row ever goes, so a retry cannot help it. Retried, the
// guest got no reply, waited out its 30 s deadline, took that for a lost
// host (transport_failed, which then halts even its exempt VIEW_RETIREs)
// and blocked the session, while the host kept the cell and could still
// admit it later. Final, the cell is blocked with class NO_SPACE at once,
// the guest reads an error (-EPROTO) and blocks the session, as design 3.7
// says. errors.Is(err, fsapi.NoSpace) still holds.
var ErrFamilyBound = guestbridge.Final(fmt.Errorf("%w: session reached its view ticket family bound", fsapi.NoSpace))

// familyRoom reports whether session may create one more family: below
// MaxSessionFamilies rows in legacy mode, below LiveFamilies + 1 rows present
// in live mode. A row written before task q64 names no owner until its next
// use and is not counted; such a ledger holds no more of them than it had
// when q64 landed, and is always legacy (a live ledger is written by vv4 code
// from its first byte, since a ledger is bound to its enrollment hash).
func (c *Controller) familyRoom(session string) bool {
	if l := c.liveFamilies(); l > 0 {
		return c.sessionFamilies(session) < l+1
	}
	return c.sessionFamilies(session) < MaxSessionFamilies
}

// liveFamilies is the signed Bounds.LiveFamilies: 0 in legacy mode.
func (c *Controller) liveFamilies() int {
	return c.config.Authorization.Enrollment.Bounds.LiveFamilies
}

// liveProcess is what a new family or lease row records as its process: the
// credentials' process in live mode, nothing in legacy mode, whose rows stay
// byte-identical to the layout before vv4.
func (c *Controller) liveProcess(credentials guestbridge.Credentials) string {
	if c.liveFamilies() > 0 {
		return credentials.Process
	}
	return ""
}

// ValidLiveFamilies reports whether l is a valid Bounds.LiveFamilies: 0
// (legacy mode) or within [2, MaxLiveFamilies]. A live bound of 1 could not
// hold a lease-taking process's two families.
func ValidLiveFamilies(l int) bool {
	return l == 0 || (l >= 2 && l <= MaxLiveFamilies)
}

// LiveFamiliesLedgerBytes is live mode's term of the LedgerBytes floor:
// every domain's LiveFamilies + 1 rows with their receipts, plus each row's
// copy in a terminal seal snapshot. It is 0 in legacy mode, whose floor
// keeps no family term (decided by task 1x4, see above).
func LiveFamiliesLedgerBytes(b Bounds, domains int) int64 {
	if b.LiveFamilies <= 0 {
		return 0
	}
	return int64(domains) * int64(b.LiveFamilies+1) * (FamilyRowBytes + SealRowBytes)
}

// recordLastRetire remembers, in live mode, fk as the family of session's
// latest VIEW_RETIRE that protected a RETIRED floor (design 3.5, rule N).
// protectRetirement calls it in the same protected write as the floor and
// receipt; a BLOCKED answer is not saved and does not move it.
func (c *Controller) recordLastRetire(session, fk string) {
	if c.liveFamilies() == 0 {
		return
	}
	if c.state.LastRetire == nil {
		c.state.LastRetire = map[string]string{}
	}
	c.state.LastRetire[session] = fk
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

// validLiveLedger runs live mode's reopen checks (design 3.6); legacy mode
// keeps today's rules. A live ledger is written by vv4 code from its first
// byte, so a failed check can only be corruption and is refused Stale:
//
//   - every family row has a Process and a Scope, and every lease row a
//     Process, except in a Fenced session: RetireFenced rewrites its rows as
//     {High, Floor, Scope} and drops its leases (fenced_retirement.go);
//   - no session holds more than LiveFamilies + 1 rows (familyRoom);
//   - every Retirements key is the Receipt of a family row (the row and its
//     latest receipt go together; validRecycling checks the other way);
//   - every LastRetire value names a family row of that session.
func (c *Controller) validLiveLedger() error {
	s := c.state
	l := c.liveFamilies()
	if l == 0 {
		return nil
	}
	rows, receipts := map[string]int{}, map[string]bool{}
	for _, f := range s.Families {
		if f.Scope == nil {
			return fsapi.Stale
		}
		if _, fenced := s.Fenced[f.Scope.Session]; f.Process == "" && !fenced {
			return fsapi.Stale
		}
		if rows[f.Scope.Session]++; rows[f.Scope.Session] > l+1 {
			return fsapi.Stale
		}
		receipts[f.Receipt] = true
	}
	for _, lease := range s.Leases {
		if _, fenced := s.Fenced[lease.Lease.Scope.Session]; lease.Process == "" && !fenced {
			return fsapi.Stale
		}
	}
	for key := range s.Retirements {
		if !receipts[key] {
			return fsapi.Stale
		}
	}
	for session, fk := range s.LastRetire {
		if f, ok := s.Families[fk]; !ok || f.Scope.Session != session {
			return fsapi.Stale
		}
	}
	return nil
}
