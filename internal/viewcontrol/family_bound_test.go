package viewcontrol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/guestbridge"
)

// Task uv4: the host bounds the ticket families of one session itself
// (MaxSessionFamilies), where before only the guest's HFS_VIEW_FAMILIES_MAX
// did. These tests fill the ledger with synthetic retired family rows, as
// 2048 exited lease-taking processes leave them, and drive the last
// admissions through the real bridge.

// fillFamilies adds n fully retired family rows owned by domain i's session,
// each with its latest VIEW_RETIRE receipt, as recycling leaves them.
func (r *rig) fillFamilies(i, n int) {
	r.t.Helper()
	c := r.controller
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range n {
		owner := r.scopes[i]
		key := digest(fmt.Sprintf("uv4 family %d of %d", k, i))
		receipt := digest("receipt " + key)
		reply, err := canonical(map[string]any{"status": "RETIRED", "floor": 1, "proof_hash": receipt})
		must(r.t, err)
		c.state.Families[key] = family{High: 1, Floor: 1, Scope: &owner, Receipt: receipt}
		c.state.Retirements[receipt] = reply
	}
}

// process registers one more guest process of domain i and returns its
// credentials; its first ticket creates a new family.
func (r *rig) process(i int, n byte) guestbridge.Credentials {
	c := r.credentials[i]
	c.Process = uid(n).String()
	r.processes.add(r.scopes[i].Session, c)
	return c
}

// acquireAs sends the first VIEW_ACQUIRE of credentials c in domain i.
func (r *rig) acquireAs(i int, c guestbridge.Credentials, access guestbridge.ViewAccess) (json.RawMessage, error) {
	ticket := guestbridge.Ticket{Anchor: uid(110).String(), Nonce: uid(111).String(), Number: 1, Credentials: c}
	return r.execute(i, "VIEW_ACQUIRE", map[string]any{"request": ticket, "domain": r.domains[i], "access": access, "mode": "READ", "target": nil})
}

// ledgerShape is what a refused request must leave unchanged.
func (r *rig) ledgerShape() string {
	c := r.controller
	c.mu.Lock()
	defer c.mu.Unlock()
	return fmt.Sprintf("families %d tickets %d identities %d retirements %d poisoned %v", len(c.state.Families), len(c.state.Tickets), c.state.Identities, len(c.state.Retirements), c.poisoned.Load())
}

// TestFamilyBoundRefusesOnlyTheNewFamily: with MaxSessionFamilies-1 families
// the session's next family is still admitted (negative); the one after it
// is refused NoSpace before anything changes, and the controller keeps
// serving the session's existing families and the other domain.
func TestFamilyBoundRefusesOnlyTheNewFamily(t *testing.T) {
	r := newRig(t)
	_, description := r.create(0, "bound", false)
	_, other := r.create(1, "other", false)
	r.fillFamilies(0, MaxSessionFamilies-1)

	if _, first := r.acquire(0, page(description, 0), "READ"); first.Status != "GRANTED" {
		t.Fatalf("family %d of the session not admitted: %+v", MaxSessionFamilies, first)
	}
	before := r.ledgerShape()
	_, err := r.acquireAs(0, r.process(0, 200), page(description, 0))
	if !errors.Is(err, fsapi.NoSpace) || !errors.Is(err, ErrFamilyBound) {
		t.Fatalf("family %d of the session: %v, want ErrFamilyBound (NoSpace)", MaxSessionFamilies+1, err)
	}
	if after := r.ledgerShape(); after != before {
		t.Fatalf("refusal changed the ledger: %s, was %s", after, before)
	}
	// The refusal is one request's: the same session's existing family and
	// the other domain (a new family there) are still admitted.
	if _, again := r.acquire(0, page(description, 0), "READ"); again.Status != "GRANTED" {
		t.Fatalf("existing family after the refusal: %+v", again)
	}
	if _, peer := r.acquire(1, page(other, 0), "READ"); peer.Status != "GRANTED" {
		t.Fatalf("other domain after the refusal: %+v", peer)
	}
	raw, err := r.acquireAs(1, r.process(1, 201), page(other, 0))
	if err != nil || !bytes.Contains(raw, []byte(`"status":"GRANTED"`)) {
		t.Fatalf("other domain's new family after the refusal: %s %v", raw, err)
	}
}

// TestRetireOfUnknownFamilyCreatesNoRow pins why admitNew is the only place
// the bound is needed: a VIEW_RETIRE of a family without a row is answered
// BLOCKED and leaves the ledger as it was, and the bridge refuses the one
// range (through 0) the controller would otherwise retire.
func TestRetireOfUnknownFamilyCreatesNoRow(t *testing.T) {
	r := newRig(t)
	retire := func(c guestbridge.Credentials, through uint64, hashes []string) (json.RawMessage, error) {
		payload := map[string]any{"anchor": uid(110).String(), "nonce": uid(111).String(), "credentials": c, "through": through, "result_hashes": hashes}
		r.physical("VIEW_RETIRE", payload)
		return r.execute(0, "VIEW_RETIRE", payload)
	}
	before := r.ledgerShape()
	raw, err := retire(r.process(0, 200), 1, []string{digest("no such reply")})
	if err != nil || !bytes.Contains(raw, []byte(`"status":"BLOCKED"`)) {
		t.Fatalf("retire of an unknown family: %s %v", raw, err)
	}
	if _, err = retire(r.process(0, 201), 0, []string{}); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("retire through 0 of an unknown family: %v, want Invalid", err)
	}
	if after := r.ledgerShape(); after != before {
		t.Fatalf("retire of an unknown family changed the ledger: %s, was %s", after, before)
	}
}

// TestFamilyBoundKeepsAnOverfullLedgerOpen: validateLedger does not refuse a
// reopened ledger whose session is above the bound (it would lose every
// domain's state for good); the session only gets no further family.
func TestFamilyBoundKeepsAnOverfullLedgerOpen(t *testing.T) {
	r := newRig(t)
	_, description := r.create(0, "overfull", false)
	r.fillFamilies(0, MaxSessionFamilies+8)
	r.controller.mu.Lock()
	err := r.controller.validateLedger()
	r.controller.mu.Unlock()
	if err != nil {
		t.Fatalf("overfull ledger refused: %v", err)
	}
	if _, err = r.acquireAs(0, r.process(0, 200), page(description, 0)); !errors.Is(err, ErrFamilyBound) {
		t.Fatalf("new family above the bound: %v", err)
	}
}

// TestFamilyRowBytesCoverTheEncodedRow measures what one retired family
// costs the ledger (its Families row plus its Retirements receipt row) with
// the rig's full 17-field scope, the largest counters and live mode's
// Process field (task vv4), and checks that FamilyRowBytes covers it. It
// then measures the same row's copy inside a terminal seal snapshot
// (ledger.Terminal, as SealTerminal stores it) and checks SealRowBytes. Both
// are the sizes the LedgerBytes floor is stated in (family_bound.go).
func TestFamilyRowBytesCoverTheEncodedRow(t *testing.T) {
	r := newRig(t)
	owner := r.scopes[0]
	// The widest scope the bridge accepts would be longer only by free-form
	// fields this rig does not have; every field here is a UUID or SHA-256.
	key, receipt := digest("family"), digest("receipt")
	reply, err := canonical(map[string]any{"status": "RETIRED", "floor": ^uint64(0), "proof_hash": digest("proof")})
	must(t, err)
	size := func(l ledger) int {
		raw, err := json.Marshal(l)
		must(t, err)
		return len(raw)
	}
	row := family{High: ^uint64(0), Floor: ^uint64(0), Scope: &owner, Receipt: receipt, Process: uid(255).String()}
	empty := ledger{Families: map[string]family{"x": {}}, Retirements: map[string]json.RawMessage{"x": json.RawMessage(`0`)}}
	one := ledger{Families: map[string]family{"x": {}, key: row}, Retirements: map[string]json.RawMessage{"x": json.RawMessage(`0`), receipt: reply}}
	measured := size(one) - size(empty)
	t.Logf("one retired family: %d ledger bytes (row with Process and receipt); %d families: %d bytes per session", measured, MaxSessionFamilies, measured*MaxSessionFamilies)
	if measured > FamilyRowBytes || FamilyRowBytes > measured+measured/4 {
		t.Fatalf("FamilyRowBytes %d does not cover the measured %d closely", FamilyRowBytes, measured)
	}
	sealed := func(families map[string]family) int {
		snapshot, err := canonical(terminalSnapshot{Scope: owner, Families: families})
		must(t, err)
		return size(ledger{Terminal: map[string]terminalScope{owner.Session: {Snapshot: snapshot}}})
	}
	copied := sealed(map[string]family{"x": {}, key: row}) - sealed(map[string]family{"x": {}})
	t.Logf("one family row in a terminal seal snapshot: %d ledger bytes", copied)
	if copied > SealRowBytes || SealRowBytes > copied+copied/4 {
		t.Fatalf("SealRowBytes %d does not cover the measured %d closely", SealRowBytes, copied)
	}
}
