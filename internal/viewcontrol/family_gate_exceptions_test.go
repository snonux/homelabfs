package viewcontrol

import (
	"bytes"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/guestbridge"
)

// The dropped-family gate's two exceptions (droppedFamilyGate; task qx4,
// review round 1, blocker 1). Exited process P's families were dropped
// (droppedRun). P sends number 1 of its dropped control family quoting a
// lease or reservation row that EXISTS but is not P's own: another
// process's, another scope's, or a different value under the same ID. It
// must be refused before admitNew allocates. A refusal after the allocation
// (changeLease, freeze) would admit a retired number again and charge an
// identity (design I1, I5).
//
// Two layers refuse these requests. ExchangeView first runs the bridge
// schema (guestbridge.DecodeCommandVersion). It binds a VIEW_RELEASE
// lease's credential_hash to the request's credentials (Permission), a
// DIRTY_FREEZE reservation's credentials to the request's (Invalid), and
// every lease and reservation ID to its content (Invalid). The gate's own
// conditions are the second layer. Through ExchangeView they never decide,
// so they are tested by calling droppedFamilyGate directly
// (TestDroppedFamilyGateConditions). TestDroppedGateForeignRowsAllocateNothing
// pins the end-to-end result: refused, nothing allocated.

// foreignLease is a live lease row of a process other than p in domain 0.
func (r *rig) foreignLease(p guestbridge.Credentials) leaseState {
	r.t.Helper()
	r.controller.mu.Lock()
	defer r.controller.mu.Unlock()
	for _, row := range r.controller.state.Leases {
		if row.Active && row.Process != "" && row.Process != p.Process && row.Lease.Scope == r.scopes[0] {
			return row
		}
	}
	r.t.Fatal("no live lease of another process")
	return leaseState{}
}

// putLease stores row under its lease ID, as a ledger could hold it.
func (r *rig) putLease(row leaseState) {
	r.controller.mu.Lock()
	r.controller.state.Leases[row.Lease.ID] = row
	r.controller.mu.Unlock()
}

// putReservation stores an OPEN reservation row.
func (r *rig) putReservation(reservation guestbridge.DirtyReservation) {
	r.controller.mu.Lock()
	r.controller.state.Reservations[reservation.ID] = reservationState{Reservation: reservation, Status: "OPEN"}
	r.controller.mu.Unlock()
}

// requireNoAllocation sends op as P (number 1 of P's dropped control
// family). It requires a refusal with nothing allocated: no family row for
// P, no identity charge, the ledger shape and the saved bytes unchanged.
func (r *rig) requireNoAllocation(name string, p guestbridge.Credentials, op string, payload any) {
	r.t.Helper()
	shape, saved := r.ledgerShape(), r.savedLedger()
	_, _, identities := r.liveRows(0)
	raw, err := r.exchange(0, op, payload)
	if err == nil {
		r.t.Errorf("%s: %s, want a refusal", name, raw)
	}
	_, _, after := r.liveRows(0)
	if r.hasFamily(0, p, 112) || after != identities || r.ledgerShape() != shape || !bytes.Equal(r.savedLedger(), saved) {
		r.t.Errorf("%s: the refusal allocated (family row %v, identities %d -> %d, shape %s, was %s)", name, r.hasFamily(0, p, 112), identities, after, r.ledgerShape(), shape)
	}
}

// TestDroppedGateForeignRowsAllocateNothing: the review's scenarios end to
// end. P quotes Q's live lease, Q's reservation, or P's lease row moved to
// another scope. Each is refused and nothing is allocated (by the schema
// layer, see the file comment).
func TestDroppedGateForeignRowsAllocateNothing(t *testing.T) {
	r, description, p, _ := droppedRun(t)
	q := r.foreignLease(p)
	r.requireNoAllocation("Q's live lease", p, "VIEW_RELEASE", map[string]any{"request": ownTicket(p, 112, 1), "lease": q.Lease})
	other := p
	other.Process = q.Process
	reservation := syntheticReservation(r, other, description, &q.Lease)
	r.putReservation(reservation)
	r.requireNoAllocation("Q's reservation", p, "DIRTY_FREEZE", freezeRequest(ownTicket(p, 112, 1), reservation, uid(77).String(), "61"))
	moved := q
	moved.Lease.Scope, moved.Lease.CredentialHash, moved.Process = r.scopes[1], digest(p), p.Process
	moved.Lease.ID = objectID(moved.Lease)
	r.putLease(moved)
	r.requireNoAllocation("P's lease row in another scope", p, "VIEW_RELEASE", map[string]any{"request": ownTicket(p, 112, 1), "lease": moved.Lease})
}

// gateCase is one droppedFamilyGate call: P's request op with lease or
// reservation quoted, after the rows in setup were stored.
type gateCase struct {
	name  string
	op    string
	setup func(*rig)
	req   request
	want  error
}

// gateCases builds the cases from P's own lease row own (P's hash, scope 0)
// and Q's credentials q. Each refused case breaks exactly one condition.
func gateCases(r *rig, p, q guestbridge.Credentials, own guestbridge.ViewLease, description guestbridge.Capability) []gateCase {
	foreign := own
	foreign.CredentialHash = digest(q)
	scoped := own
	scoped.Scope = r.scopes[1]
	changed := own
	changed.Revision++ // same ID key, another value
	ownRes := syntheticReservation(r, p, description, &own)
	qRes := syntheticReservation(r, q, description, &own)
	scopedRes := ownRes
	scopedRes.Scope = r.scopes[1]
	scopedRes.ID = objectID(scopedRes)
	changedRes := ownRes
	changedRes.Length++ // same ID key, another value
	ticket := ownTicket(p, 112, 1)
	lease := func(stored guestbridge.ViewLease) func(*rig) {
		return func(r *rig) { r.putLease(leaseState{Lease: stored, Process: p.Process}) }
	}
	res := func(stored guestbridge.DirtyReservation) func(*rig) {
		return func(r *rig) { r.putReservation(stored) }
	}
	return []gateCase{
		{"own lease row", "VIEW_RELEASE", lease(own), request{Request: ticket, Lease: own}, nil},
		{"V9 lease row of other credentials", "VIEW_RELEASE", lease(foreign), request{Request: ticket, Lease: foreign}, fsapi.Stale},
		{"V2 lease row of another scope", "VIEW_RELEASE", lease(scoped), request{Request: ticket, Lease: scoped}, fsapi.Stale},
		{"V10 lease row of another value", "VIEW_RELEASE", lease(own), request{Request: ticket, Lease: changed}, fsapi.Stale},
		{"V15 own reservation row", "DIRTY_FREEZE", res(ownRes), request{Request: ticket, Reservation: ownRes}, nil},
		{"V3 reservation row of other credentials", "DIRTY_FREEZE", res(qRes), request{Request: ticket, Reservation: qRes}, fsapi.Stale},
		{"V16 reservation row of another scope", "DIRTY_FREEZE", res(scopedRes), request{Request: ticket, Reservation: scopedRes}, fsapi.Stale},
		{"V17 reservation row of another value", "DIRTY_FREEZE", res(ownRes), request{Request: ticket, Reservation: changedRes}, fsapi.Stale},
	}
}

// TestDroppedFamilyGateConditions: the gate's exceptions hold only when
// every condition holds. Each refused case breaks one condition and kills
// the mutant named in it: V9 (lease credential hash), V2 (lease scope), V10
// (lease value), V3 (reservation credentials), V16 (reservation scope), V17
// (reservation value). The two admitted cases (own lease, own reservation)
// kill V15 (DIRTY_FREEZE never excepted).
func TestDroppedFamilyGateConditions(t *testing.T) {
	r, description, p, _ := droppedRun(t)
	q := r.foreignLease(p)
	own := q.Lease
	own.CredentialHash = digest(p)
	other := p
	other.Process = q.Process
	exited := map[string]bool{p.Process: true}
	for _, c := range gateCases(r, p, other, own, description) {
		c.setup(r)
		r.controller.mu.Lock()
		err := r.controller.droppedFamilyGate(r.scopes[0], c.op, c.req, exited)
		r.controller.mu.Unlock()
		if !errors.Is(err, c.want) || (c.want == nil) != (err == nil) {
			t.Errorf("%s: gate %v, want %v", c.name, err, c.want)
		}
	}
}

// TestDroppedGateOwnReservationAllocated: end to end, DIRTY_FREEZE 1 of P's
// dropped control family with P's own reservation row passes the gate and
// is allocated (V15 refuses it Stale with nothing allocated).
func TestDroppedGateOwnReservationAllocated(t *testing.T) {
	r, description, p, lease := droppedRun(t)
	reservation := syntheticReservation(r, p, description, lease)
	r.putReservation(reservation)
	_, _, identities := r.liveRows(0)
	raw, err := r.exchange(0, "DIRTY_FREEZE", freezeRequest(ownTicket(p, 112, 1), reservation, uid(77).String(), "61"))
	if _, _, after := r.liveRows(0); !r.hasFamily(0, p, 112) || after != identities+1 {
		t.Fatalf("DIRTY_FREEZE 1 with P's own reservation: %s %v; want it past the gate and allocated (family row %v, identities %d -> %d)", raw, err, r.hasFamily(0, p, 112), identities, after)
	}
}
