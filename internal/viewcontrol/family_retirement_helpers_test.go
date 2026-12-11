package viewcontrol

import (
	"bytes"
	"context"
	"encoding/json"

	"git.buetow.org/homelabfs/internal/guestbridge"
	bolt "go.etcd.io/bbolt"
)

// Helpers of the vv4 step S3 tests (family_retirement_test.go): guest
// processes beyond the enrolled one take a lease through the real bridge,
// retire its two families and exit with a real PROCESS_EXIT, whose Exited
// marker the provider protects and the controller reads.

// livePID is the process uid byte of the n-th extra process of the S3 tests.
func livePID(n int) byte { return byte(150 + n) }

// acquireOwn sends credentials c's first VIEW_ACQUIRE (acquisition family
// number 1) of a READ page lease and returns its lease, requiring GRANTED.
func (r *rig) acquireOwn(i int, c guestbridge.Credentials, description guestbridge.Capability) *guestbridge.ViewLease {
	r.t.Helper()
	raw, err := r.acquireAs(i, c, page(description, 0))
	must(r.t, err)
	var reply viewReply
	must(r.t, json.Unmarshal(raw, &reply))
	if reply.Status != "GRANTED" || reply.Lease == nil {
		r.t.Fatalf("acquire as %s: %s", c.Process, raw)
	}
	return reply.Lease
}

// releaseOwn sends credentials c's first VIEW_RELEASE (control family number
// 1) of lease, completing a clean recall if it started one, and returns the
// final reply status.
func (r *rig) releaseOwn(i int, c guestbridge.Credentials, lease *guestbridge.ViewLease) string {
	r.t.Helper()
	ticket := guestbridge.Ticket{Anchor: uid(110).String(), Nonce: uid(112).String(), Number: 1, Credentials: c}
	payload := map[string]any{"request": ticket, "lease": lease}
	r.physical("VIEW_RELEASE", payload)
	raw, err := r.execute(i, "VIEW_RELEASE", payload)
	must(r.t, err)
	if status(raw) == "PENDING" {
		r.completeCleanRecall()
		raw, err = r.execute(i, "VIEW_QUERY", map[string]any{"request": ticket})
		must(r.t, err)
	}
	return status(raw)
}

// retirementOf is credentials c's VIEW_RETIRE payload that retires the
// family (anchor 110, nonce) through its High.
func (r *rig) retirementOf(i int, c guestbridge.Credentials, nonce byte) map[string]any {
	r.t.Helper()
	ticket := guestbridge.Ticket{Anchor: uid(110).String(), Nonce: uid(nonce).String(), Credentials: c}
	r.controller.mu.Lock()
	_, fk := ticketKeys(r.scopes[i], ticket)
	f := r.controller.state.Families[fk]
	hashes := []string{}
	for n := f.Floor + 1; n <= f.High; n++ {
		ticket.Number = n
		key, _ := ticketKeys(r.scopes[i], ticket)
		var reply struct{ ID string }
		_ = json.Unmarshal(r.controller.state.Tickets[key].Current, &reply)
		hashes = append(hashes, reply.ID)
	}
	r.controller.mu.Unlock()
	payload := map[string]any{"anchor": ticket.Anchor, "nonce": ticket.Nonce, "credentials": c, "through": f.High, "result_hashes": hashes}
	r.physical("VIEW_RETIRE", payload)
	return payload
}

// retireOwn retires credentials c's family through the bridge and requires
// RETIRED.
func (r *rig) retireOwn(i int, c guestbridge.Credentials, nonce byte) json.RawMessage {
	r.t.Helper()
	raw, err := r.execute(i, "VIEW_RETIRE", r.retirementOf(i, c, nonce))
	must(r.t, err)
	if status(raw) != "RETIRED" {
		r.t.Fatalf("retire %s family %d: %s", c.Process, nonce, raw)
	}
	return raw
}

// exitOwn runs credentials c's PROCESS_EXIT through the bridge to TERMINAL
// OK: the provider then holds c's Exited marker.
func (r *rig) exitOwn(i int, c guestbridge.Credentials) {
	r.t.Helper()
	call := r.originalCall(i, "PROCESS_EXIT", map[string]any{"process": c.Process, "exit_sequence": 1})
	call.Credentials = c
	if res := r.sendCall(i, call); res.Code != "OK" {
		r.t.Fatalf("PROCESS_EXIT of %s: %+v", c.Process, res)
	}
}

// leaseLife runs one lease-taking guest process to its end: acquire,
// release, retire both families, PROCESS_EXIT.
func (r *rig) leaseLife(i int, c guestbridge.Credentials, description guestbridge.Capability) {
	r.t.Helper()
	lease := r.acquireOwn(i, c, description)
	if got := r.releaseOwn(i, c, lease); got != "RELEASED" {
		r.t.Fatalf("release of %s: %s", c.Process, got)
	}
	r.retireOwn(i, c, 111)
	r.retireOwn(i, c, 112)
	r.exitOwn(i, c)
}

// sessionRows counts domain i's family rows and receipts, and returns the
// ledger's Identities.
func (r *rig) liveRows(i int) (rows, receipts, identities int) {
	c := r.controller
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, f := range c.state.Families {
		if f.Scope != nil && f.Scope.Session == r.scopes[i].Session {
			rows++
			if f.Receipt != "" {
				receipts++
			}
		}
	}
	return rows, receipts, c.state.Identities
}

// hasFamily reports whether credentials c's family (anchor 110, nonce) has a
// row in domain i.
func (r *rig) hasFamily(i int, c guestbridge.Credentials, nonce byte) bool {
	_, fk := ticketKeys(r.scopes[i], guestbridge.Ticket{Anchor: uid(110).String(), Nonce: uid(nonce).String(), Credentials: c})
	r.controller.mu.Lock()
	defer r.controller.mu.Unlock()
	_, ok := r.controller.state.Families[fk]
	return ok
}

// exchange sends op straight to the controller (no bridge), as a guest whose
// bridge did not refuse it would; it reaches the controller's own checks.
func (r *rig) exchange(i int, op string, payload any) (json.RawMessage, error) {
	r.t.Helper()
	raw, err := canonical(payload)
	must(r.t, err)
	return r.controller.ExchangeView(r.t.Context(), r.scopes[i], op, raw)
}

// savedLedger is the ledger bytes the controller last protected.
func (r *rig) savedLedger() []byte {
	r.t.Helper()
	var raw []byte
	must(r.t, r.controller.db.View(func(tx *bolt.Tx) error {
		raw = bytes.Clone(tx.Bucket([]byte(version)).Get([]byte("state")))
		return nil
	}))
	return raw
}

// lastRetire is domain i's LastRetire family key.
func (r *rig) lastRetire(i int) string {
	r.controller.mu.Lock()
	defer r.controller.mu.Unlock()
	return r.controller.state.LastRetire[r.scopes[i].Session]
}

// familyOf is credentials c's family key (anchor 110, nonce) in domain i.
func (r *rig) familyOf(i int, c guestbridge.Credentials, nonce byte) string {
	_, fk := ticketKeys(r.scopes[i], guestbridge.Ticket{Anchor: uid(110).String(), Nonce: uid(nonce).String(), Credentials: c})
	return fk
}

// ownTicket is credentials c's ticket number n of the family (anchor 110,
// nonce).
func ownTicket(c guestbridge.Credentials, nonce byte, n uint64) guestbridge.Ticket {
	return guestbridge.Ticket{Anchor: uid(110).String(), Nonce: uid(nonce).String(), Number: n, Credentials: c}
}

// alsoExited makes the controller's exit read report extra processes as
// exited on top of the provider's real markers (a fake exit source for
// synthetic rows, which no real PROCESS_EXIT backs).
func (r *rig) alsoExited(i int, extra ...string) {
	p := r.providers[i]
	r.controller.mu.Lock()
	defer r.controller.mu.Unlock()
	r.controller.exitRead = func(ctx context.Context, scope guestbridge.Context, _ uint64) (map[string]bool, uint64, error) {
		exited, version, err := p.ExitedProcesses(ctx, scope, 0)
		if err != nil || scope != r.scopes[i] {
			return exited, version, err
		}
		for _, process := range extra {
			exited[process] = true
		}
		return exited, version, nil
	}
}
