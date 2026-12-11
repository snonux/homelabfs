package viewcontrol

import (
	"context"

	"git.buetow.org/homelabfs/internal/controlledvalidation"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/guestbridge"
)

// Host-side family retirement (task vv4 step S3,
// docs/design/vv4-family-retirement.md 3.2 to 3.6). Live mode only
// (Bounds.LiveFamilies > 0); legacy mode never reads an exit, never gates
// and never drops a row, so its ledger stays byte-identical.
//
// The controller learns that a process exited by reading, not by being
// told: the bridge's Exited markers in the provider's protected snapshot
// (controlledvalidation Provider.ExitedProcesses). A marker is written in
// the same provider transaction that makes the PROCESS_EXIT TERMINAL, before
// the guest can see the answer, and it is never removed. So no write ever
// spans the provider's and the controller's ledgers: "exited" is the
// provider's fact, "dropped" the controller's, and a drop is a pure function
// of protected state that a crash before its save simply repeats.
//
// Rows are dropped lazily (sweepExitedFamilies), inside admitNew, when a new
// family of the session would exceed LiveFamilies + 1 rows; nowhere else. A
// row may go once its process exited and has no ticket, lease or
// reservation left, its floor is at its last number, and it is not the
// family of the session's latest protected VIEW_RETIRE (ledger.LastRetire,
// rule N): that family keeps its receipt until the guest has the reply,
// because the bridge checks the reply again after ExchangeView returned, and
// the mapped producer once more when it signs (and again after a signing
// WouldBlock). The guest sends a session's next VIEW_RETIRE only after it
// has the previous answer (precondition P-G, design 3.5), so the remembered
// family moves on only after both checks passed. The + 1 of the host bound
// pays for that one row.
//
// Once a row is gone its numbers must stay unusable. The dropped-family gate
// (droppedFamilyGate, and in retire) refuses Stale, before anything is
// allocated, every request of an exited process on a family without a row,
// except a VIEW_RELEASE of an existing lease row and a DIRTY_FREEZE of an
// existing reservation of the same credentials. A dropped family's process
// has neither (eligibility conditions L and R), so the exceptions only serve
// a process that exited while it held a lease (its first VIEW_RELEASE
// creates its control family after the exit).

// ExitReader is the exit read the controller needs from each domain's
// provider in live mode. *controlledvalidation.Provider implements it; since
// Config.Providers holds that concrete type, New's requirement that live
// mode has an exit reader is this compile-time assertion.
type ExitReader interface {
	ExitedProcesses(ctx context.Context, scope guestbridge.Context, known uint64) (map[string]bool, uint64, error)
}

var _ ExitReader = (*controlledvalidation.Provider)(nil)

// exitCache is one session's last exited set and the snapshot version it was
// decoded at; memory only, guarded by mu, never part of the ledger. The set
// only grows, so a cache that missed a new exit could only make the gate
// admit by today's rules and the sweep drop less; the version read makes it
// exact anyway.
type exitCache struct {
	version uint64
	exited  map[string]bool
}

// exitedSet returns scope's exited processes through the per-session cache:
// one version read per use, a decode only when the version moved.
func (c *Controller) exitedSet(ctx context.Context, scope guestbridge.Context) (map[string]bool, error) {
	cached, ok := c.exits[scope.Session]
	known := cached.version
	if !ok {
		known = 0 // version 0 is decoded every time: it names no snapshot
	}
	exited, version, err := c.readExits(ctx, scope, known)
	if err != nil {
		return nil, err
	}
	if exited != nil || !ok {
		if exited == nil {
			exited = map[string]bool{}
		}
		cached = exitCache{version: version, exited: exited}
		if c.exits == nil {
			c.exits = map[string]exitCache{}
		}
		c.exits[scope.Session] = cached
	}
	return cached.exited, nil
}

// readExits is the provider's exit read, or the test seam exitRead.
func (c *Controller) readExits(ctx context.Context, scope guestbridge.Context, known uint64) (map[string]bool, uint64, error) {
	if c.exitRead != nil {
		return c.exitRead(ctx, scope, known)
	}
	p := c.config.Providers[scope.Session]
	if p == nil {
		return nil, 0, fsapi.Permission
	}
	return p.ExitedProcesses(ctx, scope, known)
}

// droppedFamilyGate refuses Stale (design 3.2), in live mode, a new family's
// first ticket of an exited process, unless it is a VIEW_RELEASE of its own
// existing lease row or a DIRTY_FREEZE of its own existing reservation. It
// runs before admitNew allocates, so a refusal leaves no family row, ticket,
// identity charge or ledger write.
//
// The exception's conditions are a second layer. ExchangeView's schema
// decode (guestbridge.DecodeCommandVersion) already binds the quoted lease's
// credential_hash and the quoted reservation's credentials to the request,
// and every lease and reservation ID to its content. So through
// ExchangeView a quoted row that exists but is another process's, another
// scope's or another value is refused before this gate
// (TestDroppedGateForeignRowsAllocateNothing). The conditions are kept so
// the gate is sound on its own (TestDroppedFamilyGateConditions).
//
// The gate covers only families without a row. An exited process's
// VIEW_ACQUIRE on a family the sweep kept (for example its LastRetire
// acquisition family) passes here: the controller relies on the bridge,
// which refuses an exited process's VIEW_ACQUIRE as Stale
// (guestbridge admitCredentials). It is design 3.2's split.
func (c *Controller) droppedFamilyGate(scope guestbridge.Context, op string, r request, exited map[string]bool) error {
	if !exited[r.Request.Credentials.Process] {
		return nil
	}
	switch op {
	case "VIEW_RELEASE":
		row, ok := c.state.Leases[r.Lease.ID]
		if ok && equal(row.Lease, r.Lease) && row.Lease.Scope == scope && row.Lease.CredentialHash == digest(r.Request.Credentials) {
			return nil
		}
	case "DIRTY_FREEZE":
		row, ok := c.state.Reservations[r.Reservation.ID]
		if ok && equal(row.Reservation, r.Reservation) && row.Reservation.Scope == scope && equal(row.Reservation.Credentials, r.Request.Credentials) {
			return nil
		}
	}
	return fsapi.Stale
}

// liveNewFamily runs live mode's steps 2 and 3 of admitNew for a family
// without a row (design 3.6): the dropped-family gate, then, at
// LiveFamilies + 1 rows, the sweep, whose drop is saved at once, even if the
// admission is then refused. Both share one exited-set lookup. An exit read
// failure is returned as it is (an availability failure), never as
// ErrFamilyBound, and changes nothing.
func (c *Controller) liveNewFamily(ctx context.Context, scope guestbridge.Context, op string, r request) error {
	exited, err := c.exitedSet(ctx, scope)
	if err != nil {
		return err
	}
	if err = c.droppedFamilyGate(scope, op, r, exited); err != nil {
		return err
	}
	if c.familyRoom(scope.Session) {
		return nil
	}
	if c.sweepExitedFamilies(scope, exited) > 0 {
		if err = c.save(); err != nil {
			return err
		}
		if err = c.fail("family-sweep-saved"); err != nil {
			return err
		}
	}
	if !c.familyRoom(scope.Session) {
		return ErrFamilyBound
	}
	return nil
}

// retireGate is the gate in retire (design 3.2): in live mode, a VIEW_RETIRE
// of a family without a row whose process exited is Stale. Such a family
// was dropped, or never had a row; a conforming guest sends neither (3.5:
// only a session already blocked re-sends a VIEW_RETIRE whose reply it
// lost). Before vv4 it was BLOCKED, which is still what legacy mode answers.
func (c *Controller) retireGate(ctx context.Context, scope guestbridge.Context, fk string, credentials guestbridge.Credentials) error {
	if c.liveFamilies() == 0 {
		return nil
	}
	if _, ok := c.state.Families[fk]; ok {
		return nil
	}
	exited, err := c.exitedSet(ctx, scope)
	if err != nil {
		return err
	}
	if exited[credentials.Process] {
		return fsapi.Stale
	}
	return nil
}

// sweepExitedFamilies drops, in live mode, every family row of scope's
// session that is eligible (design 3.3) and returns how many it dropped.
// Dropping deletes the row and its latest receipt; no ticket, lease,
// reservation, identity, UUID or source changes. The caller saves. Only the
// requesting session's rows are touched; a sealed or fenced session never
// gets here (ExchangeView refuses it before admitNew).
func (c *Controller) sweepExitedFamilies(scope guestbridge.Context, exited map[string]bool) int {
	session := scope.Session
	busy := c.processesWithViewState(session)
	keep := c.state.LastRetire[session]
	dropped := 0
	for key, f := range c.state.Families {
		if f.Scope == nil || f.Scope.Session != session || f.Process == "" {
			continue
		}
		// E exited, T/L/R no ticket, lease or reservation of the process,
		// F floor at the last number, N not the latest retirement.
		if !exited[f.Process] || busy[f.Process] || f.Floor != f.High || key == keep {
			continue
		}
		if f.Receipt != "" {
			delete(c.state.Retirements, f.Receipt)
		}
		delete(c.state.Families, key)
		dropped++
	}
	return dropped
}

// processesWithViewState lists the processes of session with any ticket row
// (T), any lease row, active or not (L), or any reservation row in any
// status (R). Any one keeps every family of the process. L is needed for
// I1, not only for bookkeeping: a lease row left behind would let the
// gate's VIEW_RELEASE exception admit number 1 of the process's dropped
// control family, a retired number admitted again.
func (c *Controller) processesWithViewState(session string) map[string]bool {
	busy := map[string]bool{}
	for _, t := range c.state.Tickets {
		if t.Scope.Session == session {
			busy[t.Request.Credentials.Process] = true
		}
	}
	for _, l := range c.state.Leases {
		if l.Lease.Scope.Session == session {
			busy[l.Process] = true
		}
	}
	for _, r := range c.state.Reservations {
		if r.Reservation.Scope.Session == session {
			busy[r.Reservation.Credentials.Process] = true
		}
	}
	return busy
}
