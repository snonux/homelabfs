package viewcontrol

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/guestbridge"
)

// Task vv4 step S3: the sweep's eligibility rule row by row, and the
// conditions under which no sweep may run, on synthetic rows. A fake exit
// source (alsoExited) marks the synthetic rows' processes exited.

// eligibilityRow is one synthetic retired family of domain 0 and what makes
// it (in)eligible.
type eligibilityRow struct {
	name    string
	exited  bool
	floor   uint64 // the row's Floor; High is 1
	add     func(c *Controller, scope guestbridge.Context, process string)
	last    bool // the session's LastRetire
	session int
	dropped bool
}

// eligibilityRows: one row per condition E, F, T, L, R and N, one eligible
// row, and an eligible row of the other session.
func eligibilityRows() []eligibilityRow {
	ticket := func(c *Controller, scope guestbridge.Context, process string) {
		c.state.Tickets[digest("ticket "+process)] = ticketState{Scope: scope, Request: guestbridge.Ticket{Credentials: guestbridge.Credentials{Process: process}}}
	}
	lease := func(c *Controller, scope guestbridge.Context, process string) {
		c.state.Leases[digest("lease "+process)] = leaseState{Lease: guestbridge.ViewLease{Scope: scope}, Process: process}
	}
	reservation := func(c *Controller, scope guestbridge.Context, process string) {
		c.state.Reservations[digest("reservation "+process)] = reservationState{Reservation: guestbridge.DirtyReservation{Scope: scope, Credentials: guestbridge.Credentials{Process: process}}, Status: "CLOSED"}
	}
	return []eligibilityRow{
		{name: "eligible", exited: true, floor: 1, dropped: true},
		{name: "E not exited", floor: 1},
		{name: "F floor below High", exited: true},
		{name: "T ticket", exited: true, floor: 1, add: ticket},
		{name: "L lease", exited: true, floor: 1, add: lease},
		{name: "R reservation", exited: true, floor: 1, add: reservation},
		{name: "N LastRetire", exited: true, floor: 1, last: true},
		{name: "other session", exited: true, floor: 1, session: 1},
	}
}

// TestSweepEligibility: exactly the eligible row of the requesting session
// is dropped, with its receipt; each of E, F, T, L, R and N alone keeps a
// row; the other session is untouched; Identities, tickets, leases and
// reservations do not change.
func TestSweepEligibility(t *testing.T) {
	r := newLiveRig(t, liveL)
	c := r.controller
	rows := eligibilityRows()
	var exited []string
	c.mu.Lock()
	for k, row := range rows {
		scope := r.scopes[row.session]
		process := uid(byte(200 + k)).String()
		key, receipt := digest("eligibility "+row.name), digest("receipt "+row.name)
		c.state.Families[key] = family{High: 1, Floor: row.floor, Scope: &scope, Receipt: receipt, Process: process}
		c.state.Retirements[receipt] = []byte(`{"status":"RETIRED"}`)
		if row.add != nil {
			row.add(c, scope, process)
		}
		if row.last {
			c.state.LastRetire = map[string]string{scope.Session: key}
		}
		if row.exited {
			exited = append(exited, process)
		}
	}
	before := fmt.Sprintf("%d %d %d %d", c.state.Identities, len(c.state.Tickets), len(c.state.Leases), len(c.state.Reservations))
	set := map[string]bool{}
	for _, p := range exited {
		set[p] = true
	}
	dropped := c.sweepExitedFamilies(r.scopes[0], set)
	after := fmt.Sprintf("%d %d %d %d", c.state.Identities, len(c.state.Tickets), len(c.state.Leases), len(c.state.Reservations))
	for _, row := range rows {
		_, kept := c.state.Families[digest("eligibility "+row.name)]
		_, receipt := c.state.Retirements[digest("receipt "+row.name)]
		if kept == row.dropped || receipt == row.dropped {
			t.Errorf("%s: row kept %v, receipt kept %v, want dropped %v", row.name, kept, receipt, row.dropped)
		}
	}
	c.mu.Unlock()
	if dropped != 1 || before != after {
		t.Fatalf("dropped %d rows (want 1); identities, tickets, leases, reservations %s -> %s", dropped, before, after)
	}
}

// fillToBound adds synthetic retired rows of exited processes (alsoExited)
// to domain i until it holds L + 1 rows, and returns their processes.
func (r *rig) fillToBound(i int) []string {
	r.t.Helper()
	rows, _, _ := r.liveRows(i)
	r.fillLiveFamilies(i, liveL+1-rows)
	var processes []string
	for k := range liveL + 1 - rows {
		processes = append(processes, uid(byte(200+k)).String())
	}
	r.alsoExited(i, processes...)
	return processes
}

// TestSweepRunsDuringRecall: a recall in progress does not stop the sweep
// (no recall can name an eligible process's rows); the new family is
// admitted PENDING behind the recall.
func TestSweepRunsDuringRecall(t *testing.T) {
	r := newLiveRig(t, liveL)
	_, description := r.create(0, "recall", false)
	r.startReleaseRecall()
	r.fillToBound(0)
	raw, err := r.acquireAs(0, r.process(0, livePID(0)), page(description, 0))
	r.controller.mu.Lock()
	recalling := r.controller.state.Recall != nil
	r.controller.mu.Unlock()
	if rows, _, _ := r.liveRows(0); err != nil || status(raw) != "PENDING" || !recalling || rows != 3 {
		t.Fatalf("new family during a recall: %s %v, recall %v, %d rows (want the 2 enrolled and the new one)", raw, err, recalling, rows)
	}
}

// TestSweepProviderError: the exit read fails; the admission returns that
// error, not ErrFamilyBound, and nothing changes. With the read back, the
// same admission sweeps and is admitted.
func TestSweepProviderError(t *testing.T) {
	r := newLiveRig(t, liveL)
	_, description := r.create(0, "provider", false)
	synthetic := r.fillToBound(0)
	r.controller.mu.Lock()
	r.controller.exitRead = func(context.Context, guestbridge.Context, uint64) (map[string]bool, uint64, error) {
		return nil, 0, fsapi.Unavailable
	}
	r.controller.mu.Unlock()
	shape, saved := r.ledgerShape(), r.savedLedger()
	p := r.process(0, livePID(0))
	acquire := map[string]any{"request": ownTicket(p, 111, 1), "domain": r.domains[0], "access": page(description, 0), "mode": "READ", "target": nil}
	if _, err := r.exchange(0, "VIEW_ACQUIRE", acquire); !errors.Is(err, fsapi.Unavailable) || errors.Is(err, ErrFamilyBound) {
		t.Fatalf("admission with a failing exit read: %v, want Unavailable", err)
	}
	if r.ledgerShape() != shape || !bytes.Equal(r.savedLedger(), saved) {
		t.Fatal("a failed exit read changed the ledger")
	}
	r.alsoExited(0, synthetic...) // the exit read is back
	if raw, err := r.exchange(0, "VIEW_ACQUIRE", acquire); err != nil || status(raw) != "GRANTED" {
		t.Fatalf("admission with the exit read back: %s %v", raw, err)
	}
}

// TestExitedSetCacheFollowsVersion: the gate decodes the provider's exit
// markers once per snapshot version, and a new PROCESS_EXIT (a new version)
// is seen at once: number 1 of the just-exited process's new family is
// refused Stale by the next lookup.
func TestExitedSetCacheFollowsVersion(t *testing.T) {
	r := newLiveRig(t, liveL)
	_, description := r.create(0, "cache", false)
	decodes := 0
	provider := r.providers[0]
	r.controller.mu.Lock()
	r.controller.exitRead = func(ctx context.Context, scope guestbridge.Context, known uint64) (map[string]bool, uint64, error) {
		exited, version, err := provider.ExitedProcesses(ctx, scope, known)
		if exited != nil {
			decodes++
		}
		return exited, version, err
	}
	r.controller.mu.Unlock()
	r.acquireOwn(0, r.process(0, livePID(0)), description)
	r.acquireOwn(0, r.process(0, livePID(1)), description)
	if decodes != 1 {
		t.Fatalf("two new families at one snapshot version: %d decodes, want 1", decodes)
	}
	exiting := r.process(0, livePID(2))
	r.exitOwn(0, exiting)
	acquire := map[string]any{"request": ownTicket(exiting, 111, 1), "domain": r.domains[0], "access": page(description, 0), "mode": "READ", "target": nil}
	if raw, err := r.exchange(0, "VIEW_ACQUIRE", acquire); !errors.Is(err, fsapi.Stale) || decodes != 2 {
		t.Fatalf("first family of a just-exited process: %s %v after %d decodes, want Stale after 2", raw, err, decodes)
	}
	r.acquireOwn(0, r.process(0, livePID(3)), description)
	if decodes != 2 {
		t.Fatalf("unchanged version decoded again: %d decodes", decodes)
	}
}

// TestNoSweepAfterSeal: a sealed session is refused before admitNew, so no
// sweep drops a row its terminal snapshot holds; the snapshot recomputed
// from the ledger still equals the sealed one (what VerifyTerminalSeal
// compares). The seal is installed directly: a real one needs the terminal
// protocol of the controlled runtime.
func TestNoSweepAfterSeal(t *testing.T) {
	r := newLiveRig(t, liveL)
	_, description := r.create(0, "seal", false)
	r.fillToBound(0)
	c := r.controller
	c.mu.Lock()
	snapshot, err := c.terminalSnapshot(r.scopes[0])
	must(t, err)
	c.state.Terminal = map[string]terminalScope{r.scopes[0].Session: {Snapshot: snapshot}}
	c.mu.Unlock()
	shape := r.ledgerShape()
	p := r.process(0, livePID(0))
	acquire := map[string]any{"request": ownTicket(p, 111, 1), "domain": r.domains[0], "access": page(description, 0), "mode": "READ", "target": nil}
	if _, err = r.exchange(0, "VIEW_ACQUIRE", acquire); !errors.Is(err, fsapi.Permission) || r.ledgerShape() != shape {
		t.Fatalf("admission in a sealed session: %v, ledger %s (was %s)", err, r.ledgerShape(), shape)
	}
	c.mu.Lock()
	again, err := c.terminalSnapshot(r.scopes[0])
	c.mu.Unlock()
	if err != nil || !bytes.Equal(again, snapshot) {
		t.Fatalf("terminal snapshot changed: %v", err)
	}
}

// TestNoSweepFencedSession: a fenced session is refused before admitNew, so
// its rows stay; the operator's fenced retirement then reduces them, and
// RetiredScopeClean holds.
func TestNoSweepFencedSession(t *testing.T) {
	b := zq3SpecBounds(t)
	b.LiveFamilies = liveL
	r := newRig(t, func(c *Config) { c.Authorization.Enrollment.Bounds = b })
	r.fenceStalledM1()
	r.fillToBound(1)
	shape := r.ledgerShape()
	p := r.process(1, livePID(0))
	ticket := ownTicket(p, 111, 1)
	acquire := map[string]any{"request": ticket, "domain": r.domains[1], "access": guestbridge.ViewAccess{Kind: "DOMAIN"}, "mode": "READ", "target": nil}
	if _, err := r.exchange(1, "VIEW_ACQUIRE", acquire); !errors.Is(err, ErrSessionFenced) || r.ledgerShape() != shape {
		t.Fatalf("admission in a fenced session: %v, ledger %s (was %s)", err, r.ledgerShape(), shape)
	}
	must(t, r.retireFenced(1))
	r.controller.mu.Lock()
	raw, err := r.controller.rawState()
	rows := r.controller.sessionFamilies(r.scopes[1].Session)
	r.controller.mu.Unlock()
	must(t, err)
	if !RetiredScopeClean(raw, r.scopes[1]) || rows != liveL+1 {
		t.Fatalf("fenced retirement: clean %v, %d rows, want %d kept", RetiredScopeClean(raw, r.scopes[1]), rows, liveL+1)
	}
}

// TestLegacyModeNeverReadsExits: without LiveFamilies the controller never
// reads an exit, never gates and never sweeps. An exited process's
// VIEW_RETIRE of a family without a row stays BLOCKED, as before vv4, and
// its first VIEW_RELEASE of an unknown lease is not refused by a gate.
func TestLegacyModeNeverReadsExits(t *testing.T) {
	r := newRig(t)
	_, description := r.create(0, "legacy", false)
	reads := 0
	r.controller.mu.Lock()
	r.controller.exitRead = func(context.Context, guestbridge.Context, uint64) (map[string]bool, uint64, error) {
		reads++
		return nil, 0, fsapi.Unavailable
	}
	r.controller.mu.Unlock()
	p := r.process(0, livePID(0))
	r.leaseLife(0, p, description)
	retire := map[string]any{"anchor": uid(110).String(), "nonce": uid(111).String(), "credentials": r.process(0, livePID(1)), "through": 1, "result_hashes": []string{digest("none")}}
	r.physical("VIEW_RETIRE", retire)
	if raw, err := r.exchange(0, "VIEW_RETIRE", retire); err != nil || status(raw) != "BLOCKED" {
		t.Fatalf("legacy VIEW_RETIRE of a family without a row: %s %v, want BLOCKED", raw, err)
	}
	r.fillFamilies(0, MaxSessionFamilies-2) // with the process's 2 rows: at the bound
	if _, err := r.acquireAs(0, r.process(0, livePID(2)), page(description, 0)); !errors.Is(err, ErrFamilyBound) || reads != 0 {
		t.Fatalf("legacy bound: %v after %d exit reads, want ErrFamilyBound and none", err, reads)
	}
}
