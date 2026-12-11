package viewcontrol

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/guestbridge"
)

// Task vv4 step S3 (docs/design/vv4-family-retirement.md 3.2 to 3.6, 5.1):
// in live mode the controller drops the family rows of exited processes
// that have no ticket, lease or reservation left, lazily, when a session's
// new family would exceed LiveFamilies + 1 rows; it never drops the family
// of the session's latest protected VIEW_RETIRE (rule N); and it refuses,
// before allocating anything, a request that would recreate a dropped
// family of an exited process.

// TestLiveFamiliesDropExitedProcesses (red before S3): L = 4. Ten processes
// in turn acquire, release, retire both families and exit. All ten are
// admitted, the session never holds more than L + 1 rows, every row keeps
// exactly one receipt and no receipt outlives its row, and Identities comes
// back to where it was after every process.
func TestLiveFamiliesDropExitedProcesses(t *testing.T) {
	r := newLiveRig(t, liveL)
	_, description := r.create(0, "live", false)
	_, _, identities := r.liveRows(0)
	for n := range 10 {
		r.leaseLife(0, r.process(0, livePID(n)), description)
		rows, receipts, now := r.liveRows(0)
		if rows > liveL+1 || receipts != rows || now != identities {
			t.Fatalf("after process %d: %d rows (bound %d), %d receipts, identities %d (was %d)", n, rows, liveL+1, receipts, now, identities)
		}
		r.controller.mu.Lock()
		retirements, err := len(r.controller.state.Retirements), r.controller.validateLedger()
		r.controller.mu.Unlock()
		if err != nil || retirements != receipts {
			t.Fatalf("after process %d: validateLedger %v, %d Retirements for %d receipts", n, err, retirements, receipts)
		}
	}
}

// b1Run is the B1 sequence of the design's 3.5 with L = 4: process A ran its
// lease life (rows dropped later), P released its lease, exited and retired
// its acquisition family, and live process Q holds a lease, so the session
// holds 4 rows when P's control family VIEW_RETIRE is protected directly by
// ExchangeView. retire is that VIEW_RETIRE's request and reply its RETIRED
// answer, which the bridge has not checked yet. The session then holds
// L + 1 rows: no sweep has run (the + 1 of the bound).
type b1Run struct {
	r             *rig
	description   guestbridge.Capability
	a, p          guestbridge.Credentials
	retire, reply json.RawMessage
}

func newB1Run(t *testing.T) *b1Run {
	t.Helper()
	r := newLiveRig(t, liveL)
	x := &b1Run{r: r}
	_, x.description = r.create(0, "b1", false)
	x.a = r.process(0, livePID(0))
	r.leaseLife(0, x.a, x.description)
	x.p = r.process(0, livePID(1))
	lease := r.acquireOwn(0, x.p, x.description)
	if got := r.releaseOwn(0, x.p, lease); got != "RELEASED" {
		t.Fatalf("P release: %s", got)
	}
	r.exitOwn(0, x.p)
	r.retireOwn(0, x.p, 111)
	var err error
	x.retire, err = canonical(r.retirementOf(0, x.p, 112))
	must(t, err)
	x.reply, err = r.controller.ExchangeView(t.Context(), r.scopes[0], "VIEW_RETIRE", x.retire)
	if err != nil || status(x.reply) != "RETIRED" {
		t.Fatalf("P control VIEW_RETIRE: %s %v", x.reply, err)
	}
	r.acquireOwn(0, r.process(0, livePID(2)), x.description) // Q, row L + 1
	if rows, _, _ := r.liveRows(0); rows != liveL+1 {
		t.Fatalf("%d rows before the sweep, want %d: a sweep ran below LiveFamilies + 1", rows, liveL+1)
	}
	return x
}

// sweepNow admits a new family (process R's first acquisition) at the
// bound, which sweeps, and requires what rule N keeps: A's rows and P's
// acquisition family are dropped, P's control family stays.
func (x *b1Run) sweepNow(t *testing.T) {
	t.Helper()
	r := x.r
	r.acquireOwn(0, r.process(0, livePID(3)), x.description)
	if r.hasFamily(0, x.a, 111) || r.hasFamily(0, x.a, 112) || r.hasFamily(0, x.p, 111) {
		t.Fatal("the sweep kept an eligible row (A's families or P's acquisition family)")
	}
	if !r.hasFamily(0, x.p, 112) || r.lastRetire(0) != r.familyOf(0, x.p, 112) {
		t.Fatal("the sweep dropped the family of the session's latest protected VIEW_RETIRE")
	}
}

// requireVouched requires the bridge's check of the RETIRED reply to pass
// and an exact replay of the VIEW_RETIRE to return the same receipt.
func (x *b1Run) requireVouched(t *testing.T) {
	t.Helper()
	r := x.r
	if err := r.controller.CheckResponse(t.Context(), r.scopes[0], "VIEW_RETIRE", x.retire, x.reply); err != nil {
		t.Fatalf("CheckResponse of the RETIRED reply after the sweep: %v", err)
	}
	again, err := r.controller.ExchangeView(t.Context(), r.scopes[0], "VIEW_RETIRE", x.retire)
	if err != nil || !bytes.Equal(again, x.reply) {
		t.Fatalf("replay after the sweep: %s %v, want %s", again, err, x.reply)
	}
}

// TestSweepKeepsReceiptBetweenExchangeAndCheck (B1): a sweep between
// ExchangeView's protected RETIRED and the bridge's CheckResponse must not
// drop that family's receipt (rule N); the check vouches for the reply.
func TestSweepKeepsReceiptBetweenExchangeAndCheck(t *testing.T) {
	x := newB1Run(t)
	x.sweepNow(t)
	x.requireVouched(t)
}

// TestSweepKeepsReceiptAcrossSigningRetry (B1): the mapped producer's
// signing check meets the controller's TryLock held by another lane
// (WouldBlock), the other lane's admission sweeps meanwhile, and the retried
// check must still vouch for RETIRED.
func TestSweepKeepsReceiptAcrossSigningRetry(t *testing.T) {
	x := newB1Run(t)
	r := x.r
	r.controller.mu.Lock()
	err := r.controller.CheckResponse(t.Context(), r.scopes[0], "VIEW_RETIRE", x.retire, x.reply)
	r.controller.mu.Unlock()
	if !errors.Is(err, fsapi.WouldBlock) {
		t.Fatalf("check while another lane holds the controller: %v, want WouldBlock", err)
	}
	x.sweepNow(t)
	x.requireVouched(t)
}

// TestLastRetireMovesOnlyOnRetired: a BLOCKED VIEW_RETIRE and an exact
// replay of an older family's VIEW_RETIRE leave LastRetire where it is; a
// RETIRED of another family moves it, and the next sweep then drops the
// family it named before.
func TestLastRetireMovesOnlyOnRetired(t *testing.T) {
	r := newLiveRig(t, liveL)
	_, description := r.create(0, "last", false)
	p := r.process(0, livePID(0))
	lease := r.acquireOwn(0, p, description)
	r.releaseOwn(0, p, lease)
	r.exitOwn(0, p)
	olderRetire := r.retirementOf(0, p, 111)
	older := r.retireOwn(0, p, 111)
	r.retireOwn(0, p, 112)
	pctl := r.familyOf(0, p, 112)
	q := r.process(0, livePID(1))
	qLease := r.acquireOwn(0, q, description)
	raw, err := r.execute(0, "VIEW_RETIRE", r.retirementOf(0, q, 111))
	if err != nil || status(raw) != "BLOCKED" || r.lastRetire(0) != pctl {
		t.Fatalf("BLOCKED retire of an active lease's family: %s %v; LastRetire moved: %v", raw, err, r.lastRetire(0) != pctl)
	}
	raw, err = r.execute(0, "VIEW_RETIRE", olderRetire)
	if err != nil || !bytes.Equal(raw, older) || r.lastRetire(0) != pctl {
		t.Fatalf("replay of the older retirement: %s %v; LastRetire moved: %v", raw, err, r.lastRetire(0) != pctl)
	}
	r.releaseOwn(0, q, qLease)
	r.retireOwn(0, q, 111)
	if got := r.lastRetire(0); got != r.familyOf(0, q, 111) {
		t.Fatal("a RETIRED of another family did not move LastRetire")
	}
	r.acquireOwn(0, r.process(0, livePID(2)), description) // row L + 1
	r.acquireOwn(0, r.process(0, livePID(3)), description) // sweeps
	if r.hasFamily(0, p, 111) || r.hasFamily(0, p, 112) || !r.hasFamily(0, q, 111) {
		t.Fatal("after LastRetire moved, the sweep must drop both of P's families and keep live Q's")
	}
}

// TestLiveFamiliesRefuseLiveProcesses: L + 1 rows of five live processes
// (each holds its lease); a new family is ErrFamilyBound, the ledger and its
// saved bytes are unchanged, and no row was dropped.
func TestLiveFamiliesRefuseLiveProcesses(t *testing.T) {
	r := newLiveRig(t, liveL)
	_, description := r.create(0, "live", false)
	for n := range liveL + 1 {
		r.acquireOwn(0, r.process(0, livePID(n)), description)
	}
	shape, saved := r.ledgerShape(), r.savedLedger()
	if _, err := r.acquireAs(0, r.process(0, livePID(9)), page(description, 0)); !errors.Is(err, ErrFamilyBound) {
		t.Fatalf("new family at L + 1 rows of live processes: %v, want ErrFamilyBound", err)
	}
	if r.ledgerShape() != shape || !bytes.Equal(r.savedLedger(), saved) {
		t.Fatal("the refusal changed the ledger")
	}
}

// droppedRun leaves domain 0 with process P's two families dropped by a
// sweep (P ran its lease life; Q's later retirement moved LastRetire). It
// returns P and P's (now gone) lease.
func droppedRun(t *testing.T) (*rig, guestbridge.Capability, guestbridge.Credentials, *guestbridge.ViewLease) {
	t.Helper()
	r := newLiveRig(t, liveL)
	_, description := r.create(0, "dropped", false)
	p := r.process(0, livePID(0))
	lease := r.acquireOwn(0, p, description)
	r.releaseOwn(0, p, lease)
	r.retireOwn(0, p, 111)
	r.retireOwn(0, p, 112)
	r.exitOwn(0, p)
	r.leaseLife(0, r.process(0, livePID(1)), description)
	r.acquireOwn(0, r.process(0, livePID(2)), description) // row L + 1
	r.acquireOwn(0, r.process(0, livePID(3)), description) // sweeps
	if r.hasFamily(0, p, 111) || r.hasFamily(0, p, 112) {
		t.Fatal("P's families were not dropped")
	}
	return r, description, p, lease
}

// TestDroppedFamilyRequestsRefused: after the drop, number 1 of P's dropped
// families is refused by the controller itself (the bridge, which would
// refuse P's acquisitions first, is bypassed): VIEW_ACQUIRE, VIEW_RELEASE of
// the old lease, DIRTY_FREEZE and VIEW_RETIRE are Stale, VIEW_QUERY and
// VIEW_CANCEL Permission. No family, ticket or receipt row appears, no
// identity is charged and nothing is saved.
func TestDroppedFamilyRequestsRefused(t *testing.T) {
	r, description, p, lease := droppedRun(t)
	shape, saved := r.ledgerShape(), r.savedLedger()
	reservation := syntheticReservation(r, p, description, lease)
	acquire := map[string]any{"request": ownTicket(p, 111, 1), "domain": r.domains[0], "access": page(description, 0), "mode": "READ", "target": nil}
	retire := map[string]any{"anchor": uid(110).String(), "nonce": uid(111).String(), "credentials": p, "through": 1, "result_hashes": []string{digest("old reply")}}
	for _, c := range []struct {
		op      string
		payload any
		want    error
	}{
		{"VIEW_ACQUIRE", acquire, fsapi.Stale},
		{"VIEW_RELEASE", map[string]any{"request": ownTicket(p, 112, 1), "lease": lease}, fsapi.Stale},
		{"DIRTY_FREEZE", freezeRequest(ownTicket(p, 112, 1), reservation, uid(77).String(), "61"), fsapi.Stale},
		{"VIEW_RETIRE", retire, fsapi.Stale},
		{"VIEW_QUERY", map[string]any{"request": ownTicket(p, 111, 1)}, fsapi.Permission},
		{"VIEW_CANCEL", map[string]any{"request": ownTicket(p, 111, 1)}, fsapi.Permission},
	} {
		if raw, err := r.exchange(0, c.op, c.payload); !errors.Is(err, c.want) {
			t.Errorf("%s 1 of a dropped family: %s %v, want %v", c.op, raw, err, c.want)
		}
	}
	if r.hasFamily(0, p, 111) || r.hasFamily(0, p, 112) || r.ledgerShape() != shape || !bytes.Equal(r.savedLedger(), saved) {
		t.Fatalf("a refused request changed the ledger: %s, was %s", r.ledgerShape(), shape)
	}
}

// syntheticReservation is a schema-valid reservation of credentials c on
// lease that the controller never issued (DIRTY_FREEZE's gate refuses it
// before looking for it, for an exited process without the row).
func syntheticReservation(r *rig, c guestbridge.Credentials, description guestbridge.Capability, lease *guestbridge.ViewLease) guestbridge.DirtyReservation {
	n := guestbridge.ClaimNumber{Realm: uid(100).String(), Subject: "616263", Anchor: uid(101).String(), Nonce: uid(103).String(), Number: 99}
	reservation := guestbridge.DirtyReservation{Scope: r.scopes[0], LeaseID: lease.ID, Description: description, Credentials: c, Offset: 0, Length: 4096, ClaimNumber: n, Provenance: uid(78).String(), DrainCredit: hash([]byte("drain"))}
	reservation.ID = objectID(reservation)
	return reservation
}

// TestExitedHolderFirstReleaseAdmitted: P exits while it holds a lease. Its
// first VIEW_RELEASE creates its control family after the exit and is
// RELEASED (the gate's lease-row exception). Its families are kept while
// they hold tickets, the acquisition family is dropped once both retired,
// the control family only after LastRetire moved on.
func TestExitedHolderFirstReleaseAdmitted(t *testing.T) {
	r := newLiveRig(t, liveL)
	_, description := r.create(0, "holder", false)
	p := r.process(0, livePID(0))
	lease := r.acquireOwn(0, p, description)
	r.exitOwn(0, p)
	if got := r.releaseOwn(0, p, lease); got != "RELEASED" {
		t.Fatalf("first VIEW_RELEASE of an exited holder: %s", got)
	}
	r.acquireOwn(0, r.process(0, livePID(1)), description)
	r.acquireOwn(0, r.process(0, livePID(2)), description)
	r.acquireOwn(0, r.process(0, livePID(3)), description) // row L + 1
	if _, err := r.acquireAs(0, r.process(0, livePID(4)), page(description, 0)); !errors.Is(err, ErrFamilyBound) || !r.hasFamily(0, p, 111) || !r.hasFamily(0, p, 112) {
		t.Fatalf("P's unretired families: admission %v; both must be kept", err)
	}
	r.retireOwn(0, p, 111)
	r.retireOwn(0, p, 112)
	r.acquireOwn(0, r.process(0, livePID(4)), description) // sweeps
	if r.hasFamily(0, p, 111) || !r.hasFamily(0, p, 112) {
		t.Fatal("after both retired: the acquisition family must go, the LastRetire control family stay")
	}
}

// TestSweepPerFamily: P's acquisition family is dropped while its control
// family is kept as LastRetire. Number 1 of the dropped family meets the
// gate (Stale); the kept family is served as before vv4: a replay of its
// VIEW_RETIRE gets the receipt and its retired number 1 gets RETIRED_ID.
func TestSweepPerFamily(t *testing.T) {
	r := newLiveRig(t, liveL)
	_, description := r.create(0, "per-family", false)
	p := r.process(0, livePID(0))
	lease := r.acquireOwn(0, p, description)
	r.releaseOwn(0, p, lease)
	r.exitOwn(0, p)
	r.retireOwn(0, p, 111)
	retire := r.retirementOf(0, p, 112)
	receipt := r.retireOwn(0, p, 112)
	for n := 1; n <= 4; n++ {
		r.acquireOwn(0, r.process(0, livePID(n)), description) // the fourth sweeps
	}
	if r.hasFamily(0, p, 111) || !r.hasFamily(0, p, 112) {
		t.Fatal("want P's acquisition family dropped and its LastRetire control family kept")
	}
	acquire := map[string]any{"request": ownTicket(p, 111, 1), "domain": r.domains[0], "access": page(description, 0), "mode": "READ", "target": nil}
	if raw, err := r.exchange(0, "VIEW_ACQUIRE", acquire); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("number 1 of the dropped family: %s %v, want Stale", raw, err)
	}
	if raw, err := r.exchange(0, "VIEW_RETIRE", retire); err != nil || !bytes.Equal(raw, receipt) {
		t.Fatalf("replay of the kept family's VIEW_RETIRE: %s %v", raw, err)
	}
	release := map[string]any{"request": ownTicket(p, 112, 1), "lease": lease}
	if raw, err := r.exchange(0, "VIEW_RELEASE", release); err != nil || status(raw) != "RETIRED_ID" {
		t.Fatalf("retired number 1 of the kept family: %s %v, want RETIRED_ID", raw, err)
	}
}

// keptRun: P ran its lease life, Q's lease life moved LastRetire away, and
// live process X holds row L + 1. The caller adds P's lingering state, then
// admitKept admits a new family, which sweeps.
func keptRun(t *testing.T) (*rig, guestbridge.Capability, guestbridge.Credentials, leaseState) {
	t.Helper()
	r := newLiveRig(t, liveL)
	_, description := r.create(0, "kept", false)
	p := r.process(0, livePID(0))
	lease := r.acquireOwn(0, p, description)
	r.controller.mu.Lock()
	row := r.controller.state.Leases[lease.ID]
	r.controller.mu.Unlock()
	r.releaseOwn(0, p, lease)
	r.retireOwn(0, p, 111)
	r.retireOwn(0, p, 112)
	r.exitOwn(0, p)
	r.leaseLife(0, r.process(0, livePID(1)), description)
	r.acquireOwn(0, r.process(0, livePID(2)), description) // row L + 1
	return r, description, p, row
}

// TestSweepKeepsLeaseAndReservation: an inactive lease row of P (kept
// referenced, as a non-conforming guest's reservation on P's lease would
// keep it) or a reservation row of P keeps all of P's families (conditions L
// and R). With the lease row present, the gate's VIEW_RELEASE exception
// would admit number 1 of P's control family if the sweep had dropped it (a
// retired number admitted again, design N6): it must stay RETIRED_ID.
func TestSweepKeepsLeaseAndReservation(t *testing.T) {
	t.Run("lease", func(t *testing.T) {
		r, description, p, row := keptRun(t)
		row.Active = false
		r.controller.mu.Lock()
		r.controller.state.Leases[row.Lease.ID] = row
		r.controller.mu.Unlock()
		r.acquireOwn(0, r.process(0, livePID(3)), description) // sweeps
		if !r.hasFamily(0, p, 111) || !r.hasFamily(0, p, 112) {
			t.Fatal("a lease row of P did not keep P's families")
		}
		_, _, before := r.liveRows(0)
		raw, err := r.exchange(0, "VIEW_RELEASE", map[string]any{"request": ownTicket(p, 112, 1), "lease": row.Lease})
		if _, _, after := r.liveRows(0); err != nil || status(raw) != "RETIRED_ID" || after != before {
			t.Fatalf("VIEW_RELEASE 1 of P's retired control family: %s %v, identities %d -> %d", raw, err, before, after)
		}
	})
	t.Run("reservation", func(t *testing.T) {
		r, description, p, row := keptRun(t)
		reservation := syntheticReservation(r, p, description, &row.Lease)
		r.controller.mu.Lock()
		r.controller.state.Reservations[reservation.ID] = reservationState{Reservation: reservation, Status: "CLOSED"}
		r.controller.mu.Unlock()
		r.acquireOwn(0, r.process(0, livePID(3)), description) // sweeps
		if !r.hasFamily(0, p, 111) || !r.hasFamily(0, p, 112) {
			t.Fatal("a reservation row of P did not keep P's families")
		}
	})
}

// TestSweepNeedsExit: rows with Floor == High and no view state of a process
// that has not exited are kept, and the new family is ErrFamilyBound; once
// the process exits, the same admission drops them and is admitted.
func TestSweepNeedsExit(t *testing.T) {
	r := newLiveRig(t, liveL)
	_, description := r.create(0, "exit", false)
	var done []guestbridge.Credentials
	for n := range 2 {
		p := r.process(0, livePID(n))
		lease := r.acquireOwn(0, p, description)
		r.releaseOwn(0, p, lease)
		r.retireOwn(0, p, 111)
		r.retireOwn(0, p, 112)
		done = append(done, p)
	}
	r.acquireOwn(0, r.process(0, livePID(2)), description) // row L + 1
	next := r.process(0, livePID(3))
	if _, err := r.acquireAs(0, next, page(description, 0)); !errors.Is(err, ErrFamilyBound) || !r.hasFamily(0, done[0], 111) {
		t.Fatalf("new family with only unexited retired rows: %v, want ErrFamilyBound and nothing dropped", err)
	}
	r.exitOwn(0, done[0])
	r.acquireOwn(0, next, description)
	if r.hasFamily(0, done[0], 111) || r.hasFamily(0, done[0], 112) || !r.hasFamily(0, done[1], 111) {
		t.Fatal("after the exit only the exited process's rows must go")
	}
}

// TestSweepSaveFailpoint: a crash after the sweep's save and before the
// admission. The reopened ledger has the rows dropped and no ticket of the
// admission; its retry is admitted.
func TestSweepSaveFailpoint(t *testing.T) {
	r := newLiveRig(t, liveL)
	_, description := r.create(0, "crash", false)
	a := r.process(0, livePID(0))
	r.leaseLife(0, a, description)
	r.leaseLife(0, r.process(0, livePID(1)), description)
	r.acquireOwn(0, r.process(0, livePID(2)), description) // row L + 1
	y := r.process(0, livePID(3))
	acquire := map[string]any{"request": ownTicket(y, 111, 1), "domain": r.domains[0], "access": page(description, 0), "mode": "READ", "target": nil}
	crash := errors.New("crash after the sweep's save")
	r.controller.mu.Lock()
	r.controller.config.Failpoint = func(point string) error {
		if point == "family-sweep-saved" {
			return crash
		}
		return nil
	}
	r.controller.mu.Unlock()
	if _, err := r.exchange(0, "VIEW_ACQUIRE", acquire); !errors.Is(err, crash) {
		t.Fatalf("admission: %v, want the failpoint", err)
	}
	r.reopen()
	if r.hasFamily(0, a, 111) || r.hasFamily(0, a, 112) || r.hasFamily(0, y, 111) {
		t.Fatal("reopened ledger: the sweep's drop was not protected, or the admission was")
	}
	if raw, err := r.exchange(0, "VIEW_ACQUIRE", acquire); err != nil || status(raw) != "GRANTED" {
		t.Fatalf("retry after reopen: %s %v", raw, err)
	}
}
