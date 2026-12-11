package viewcontrol

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/guestbridge"
)

// Task vv4 step S2 (docs/design/vv4-family-retirement.md 3.0, 3.1, 3.6,
// 3.8): Bounds.LiveFamilies selects live mode. In live mode family and lease
// rows name their process, the ledger remembers each session's latest
// protected VIEW_RETIRE family, reopen checks all of it, and the family
// bound counts rows present against LiveFamilies + 1. Nothing is dropped
// yet (step S3), so a live session simply stops at that bound.

// liveL is the LiveFamilies bound of the live rigs.
const liveL = 4

// newLiveRig is newRig enrolled in live mode with LiveFamilies = l.
func newLiveRig(t *testing.T, l int) *rig {
	return newRig(t, func(c *Config) { c.Authorization.Enrollment.Bounds.LiveFamilies = l })
}

// zq3Floor is validBounds' LedgerBytes floor without a family term.
func zq3Floor(b Bounds) int {
	return b.Reservations*(128<<10) + int(b.SourceBytes)*b.Sources*3 + (b.Tickets+b.ControlTickets)*(128<<10) + b.Identities*(32<<10)
}

// TestValidBoundsLiveFamiliesTerm: the range is 0 or [2, MaxLiveFamilies];
// in live mode the LedgerBytes floor gains domains x (L + 1) x
// (FamilyRowBytes + SealRowBytes). The zq3 arithmetic of the design's 3.6
// table: 64 and 92 fit today's LedgerBytes, 93 and 128 do not, and 128 fits
// with LedgerBytes raised by 256 KiB.
func TestValidBoundsLiveFamiliesTerm(t *testing.T) {
	b := zq3SpecBounds(t)
	if slack := b.LedgerBytes - zq3Floor(b); slack != 524288 {
		t.Fatalf("zq3 slack %d, the design's table assumes 524288", slack)
	}
	for _, c := range []struct {
		live, extra int
		want        bool
	}{{0, 0, true}, {64, 0, true}, {92, 0, true}, {93, 0, false}, {128, 0, false}, {128, 256 << 10, true}, {1, 0, false}, {-1, 0, false}, {2, 0, true}} {
		v := b
		v.LiveFamilies, v.LedgerBytes = c.live, b.LedgerBytes+c.extra
		if got := validBounds(v, 2); got != c.want {
			t.Errorf("LiveFamilies %d LedgerBytes +%d: valid %v, want %v", c.live, c.extra, got, c.want)
		}
	}
	// The top of the range, with room for its term.
	for _, c := range []struct {
		live int
		want bool
	}{{MaxLiveFamilies, true}, {MaxLiveFamilies + 1, false}} {
		v := b
		v.LiveFamilies = c.live
		v.LedgerBytes = zq3Floor(b) + 2*(MaxLiveFamilies+2)*(FamilyRowBytes+SealRowBytes)
		if got := validBounds(v, 2); got != c.want {
			t.Errorf("LiveFamilies %d: valid %v, want %v", c.live, got, c.want)
		}
	}
	// The term is exact: one byte below it is refused.
	v := b
	v.LiveFamilies = 64
	v.LedgerBytes = zq3Floor(b) + 2*65*(FamilyRowBytes+SealRowBytes)
	if !validBounds(v, 2) {
		t.Fatal("LedgerBytes at the floor refused")
	}
	if v.LedgerBytes--; validBounds(v, 2) {
		t.Fatal("LedgerBytes one byte below the live floor accepted")
	}
}

// liveScenario runs, in domain 0: an acquisition (acquisition family), a
// renewal, the release of the renewed lease (control family) and the
// retirement of both families, acquisition first. It returns the active
// lease rows seen before the release.
func (r *rig) liveScenario() []leaseState {
	r.t.Helper()
	_, description := r.create(0, "live", false)
	_, granted := r.acquire(0, page(description, 0), "READ")
	if granted.Status != "GRANTED" {
		r.t.Fatalf("acquire: %+v", granted)
	}
	renewed := r.view(0, "VIEW_RENEW", map[string]any{"request": r.ticket(0), "lease": granted.Lease})
	if renewed.Status != "GRANTED" {
		r.t.Fatalf("renew: %+v", renewed)
	}
	r.controller.mu.Lock()
	var leases []leaseState
	for _, l := range r.controller.state.Leases {
		leases = append(leases, l)
	}
	r.controller.mu.Unlock()
	if released := r.release(0, renewed.Lease); released.Status != "RELEASED" {
		r.t.Fatalf("release: %+v", released)
	}
	r.retireFamily(0, uid(111).String())
	r.retireFamily(0, uid(112).String())
	return leases
}

// familyKey is domain i's family key for this nonce.
func (r *rig) familyKey(i int, nonce byte) string {
	_, fk := ticketKeys(r.scopes[i], guestbridge.Ticket{Anchor: uid(110).String(), Nonce: uid(nonce).String(), Credentials: r.credentials[i]})
	return fk
}

// TestLiveModeRowsNameTheirProcess: in live mode both family rows and every
// lease revision name the requesting process, and LastRetire names the
// family of the latest protected VIEW_RETIRE (the control family, retired
// last).
func TestLiveModeRowsNameTheirProcess(t *testing.T) {
	r := newLiveRig(t, liveL)
	leases := r.liveScenario()
	process := r.credentials[0].Process
	if len(leases) != 2 {
		t.Fatalf("lease rows before the release: %d, want the granted and the renewed revision", len(leases))
	}
	for _, l := range leases {
		if l.Process != process {
			t.Fatalf("lease revision %d names process %q, want %q", l.Lease.Revision, l.Process, process)
		}
	}
	c := r.controller
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, nonce := range []byte{111, 112} {
		if f := c.state.Families[r.familyKey(0, nonce)]; f.Process != process || f.Floor != f.High || f.High == 0 {
			t.Fatalf("family %d: %+v, want retired and naming %s", nonce, f, process)
		}
	}
	if got := c.state.LastRetire[r.scopes[0].Session]; got != r.familyKey(0, 112) {
		t.Fatalf("LastRetire %q, want the control family %q", got, r.familyKey(0, 112))
	}
	if _, ok := c.state.LastRetire[r.scopes[1].Session]; ok {
		t.Fatal("LastRetire names a session that never retired")
	}
	must(t, c.validateLedger())
}

// TestLegacyModeWritesNoLiveFields: the same scenario without LiveFamilies
// writes no Process field and no LastRetire into the ledger bytes.
func TestLegacyModeWritesNoLiveFields(t *testing.T) {
	r := newRig(t)
	r.liveScenario()
	r.controller.mu.Lock()
	raw, err := r.controller.rawState()
	r.controller.mu.Unlock()
	must(t, err)
	for _, field := range []string{`"Process":`, `"LastRetire":`} {
		if bytes.Contains(raw, []byte(field)) {
			t.Fatalf("legacy ledger carries %s", field)
		}
	}
	// The live rig's ledger does carry them (the check above can fail).
	live := newLiveRig(t, liveL)
	live.liveScenario()
	live.controller.mu.Lock()
	raw, err = live.controller.rawState()
	live.controller.mu.Unlock()
	must(t, err)
	if !bytes.Contains(raw, []byte(`"Process":`)) || !bytes.Contains(raw, []byte(`"LastRetire":`)) {
		t.Fatal("live ledger lacks the live fields")
	}
}

// fillLiveFamilies adds n retired live-mode family rows of domain i, each
// naming a process and keeping its receipt.
func (r *rig) fillLiveFamilies(i, n int) {
	r.t.Helper()
	c := r.controller
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range n {
		owner := r.scopes[i]
		key := digest(fmt.Sprintf("vv4 family %d of %d", k, i))
		receipt := digest("receipt " + key)
		reply, err := canonical(map[string]any{"status": "RETIRED", "floor": 1, "proof_hash": receipt})
		must(r.t, err)
		c.state.Families[key] = family{High: 1, Floor: 1, Scope: &owner, Receipt: receipt, Process: uid(byte(200 + k)).String()}
		c.state.Retirements[receipt] = reply
	}
}

// TestLiveFamilyBoundCountsRowsPresent: with L rows present the session's
// next family (row L + 1) is admitted; the one after it (L + 2) is refused
// ErrFamilyBound before anything changes. The other session is unaffected.
// A legacy rig admits that same family (its bound is MaxSessionFamilies).
func TestLiveFamilyBoundCountsRowsPresent(t *testing.T) {
	r := newLiveRig(t, liveL)
	_, description := r.create(0, "bound", false)
	_, other := r.create(1, "other", false)
	r.fillLiveFamilies(0, liveL)
	if _, first := r.acquire(0, page(description, 0), "READ"); first.Status != "GRANTED" {
		t.Fatalf("family %d (L + 1) not admitted: %+v", liveL+1, first)
	}
	before := r.ledgerShape()
	_, err := r.acquireAs(0, r.process(0, 190), page(description, 0))
	if !errors.Is(err, ErrFamilyBound) || !errors.Is(err, fsapi.NoSpace) {
		t.Fatalf("family %d (L + 2): %v, want ErrFamilyBound", liveL+2, err)
	}
	if after := r.ledgerShape(); after != before {
		t.Fatalf("refusal changed the ledger: %s, was %s", after, before)
	}
	if raw, err := r.acquireAs(1, r.process(1, 191), page(other, 0)); err != nil || status(raw) != "GRANTED" {
		t.Fatalf("other session's new family: %s %v", raw, err)
	}
	legacy := newRig(t)
	_, d := legacy.create(0, "bound", false)
	legacy.fillFamilies(0, liveL)
	legacy.acquire(0, page(d, 0), "READ")
	if raw, err := legacy.acquireAs(0, legacy.process(0, 190), page(d, 0)); err != nil || status(raw) != "GRANTED" {
		t.Fatalf("legacy family %d: %s %v", liveL+2, raw, err)
	}
}

// liveLedgerCase corrupts a copy of a valid live ledger in one way.
type liveLedgerCase struct {
	name    string
	corrupt func(r *rig, s *ledger)
}

// liveLedgerCases are the live-mode reopen checks of the design's 3.6.
func liveLedgerCases() []liveLedgerCase {
	session := func(r *rig) string { return r.scopes[0].Session }
	return []liveLedgerCase{
		{"family without Process", func(r *rig, s *ledger) {
			f := s.Families[r.familyKey(0, 111)]
			f.Process = ""
			s.Families[r.familyKey(0, 111)] = f
		}},
		{"family without Scope", func(r *rig, s *ledger) {
			f := s.Families[r.familyKey(0, 111)]
			f.Scope = nil
			s.Families[r.familyKey(0, 111)] = f
		}},
		{"lease without Process", func(r *rig, s *ledger) {
			for id, l := range s.Leases {
				l.Process = ""
				s.Leases[id] = l
			}
		}},
		{"more than L + 1 rows", func(r *rig, s *ledger) {
			owner := r.scopes[0]
			for k := range liveL {
				s.Families[digest(fmt.Sprintf("extra %d", k))] = family{High: 1, Floor: 1, Scope: &owner, Process: uid(7).String()}
			}
		}},
		{"orphan receipt", func(r *rig, s *ledger) { s.Retirements[digest("orphan")] = json.RawMessage(`{}`) }},
		{"LastRetire names no row", func(r *rig, s *ledger) { s.LastRetire[session(r)] = digest("no such family") }},
		{"LastRetire names another session's row", func(r *rig, s *ledger) {
			s.LastRetire[r.scopes[1].Session] = r.familyKey(0, 112)
		}},
	}
}

// liveLedgerWithLease is a live rig after liveScenario plus one active lease
// in domain 0, so every row kind is present.
func liveLedgerWithLease(t *testing.T) *rig {
	r := newLiveRig(t, liveL)
	r.liveScenario()
	_, description := r.create(0, "held", false)
	if _, granted := r.acquire(0, page(description, 0), "READ"); granted.Status != "GRANTED" {
		t.Fatalf("held lease: %+v", granted)
	}
	return r
}

// TestLiveLedgerReopenChecks: each live-mode check refuses its corrupt
// ledger with Stale, both in validateLedger and through a real reopen; the
// valid ledger reopens.
func TestLiveLedgerReopenChecks(t *testing.T) {
	r := liveLedgerWithLease(t)
	c := r.controller
	c.mu.Lock()
	valid, err := c.rawState()
	c.mu.Unlock()
	must(t, err)
	for _, tc := range liveLedgerCases() {
		var s ledger
		must(t, json.Unmarshal(valid, &s))
		tc.corrupt(r, &s)
		c.mu.Lock()
		kept := c.state
		c.state = s
		err := c.validateLedger()
		c.state = kept
		c.mu.Unlock()
		if !errors.Is(err, fsapi.Stale) {
			t.Errorf("%s: validateLedger %v, want Stale", tc.name, err)
		}
	}
	r.reopen()
	r.requireReopenRefused(liveLedgerCases()[0])
}

// requireReopenRefused saves tc's corrupt ledger and requires New to refuse
// it with Stale.
func (r *rig) requireReopenRefused(tc liveLedgerCase) {
	r.t.Helper()
	c := r.controller
	c.mu.Lock()
	tc.corrupt(r, &c.state)
	must(r.t, c.save())
	raw, err := c.rawState()
	c.mu.Unlock()
	must(r.t, err)
	r.facts.mu.Lock()
	r.facts.recovery = hash(raw)
	r.facts.mu.Unlock()
	must(r.t, c.Close())
	r.controller = nil
	if reopened, err := New(r.t.Context(), r.cc); !errors.Is(err, fsapi.Stale) {
		if reopened != nil {
			_ = reopened.Close()
		}
		r.t.Fatalf("%s: reopen %v, want Stale", tc.name, err)
	}
}

// TestLiveLedgerFencedSessionExempt: a fenced retirement rewrites the
// session's rows as {High, Floor, Scope} without Process and drops its
// leases; the live checks exempt that session, so the ledger validates and
// reopens, while the same row without Process in the unfenced session is
// still refused.
func TestLiveLedgerFencedSessionExempt(t *testing.T) {
	b := zq3SpecBounds(t)
	b.LiveFamilies = 92
	r := newRig(t, func(c *Config) { c.Authorization.Enrollment.Bounds = b })
	r.fenceStalledM1()
	must(t, r.retireFenced(1))
	r.requireMinimalFamilies(1)
	c := r.controller
	c.mu.Lock()
	bare := 0
	for _, f := range c.state.Families {
		if f.Scope != nil && f.Scope.Session == r.scopes[1].Session && f.Process == "" {
			bare++
		}
	}
	err := c.validateLedger()
	c.mu.Unlock()
	if bare == 0 || err != nil {
		t.Fatalf("fenced session's %d rows without Process: validateLedger %v", bare, err)
	}
	r.reopen()
	c = r.controller
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, f := range c.state.Families {
		if f.Scope != nil && f.Scope.Session == r.scopes[0].Session {
			f.Process = ""
			c.state.Families[key] = f
			if err := c.validateLedger(); !errors.Is(err, fsapi.Stale) {
				t.Fatalf("unfenced row without Process: %v, want Stale", err)
			}
			return
		}
	}
	t.Fatal("no family row of the unfenced session")
}

// TestLegacyLedgerReopensUnchanged: a ledger written in legacy mode decodes
// and re-encodes to exactly its bytes with the vv4 types, reopens, and keeps
// its family, receipt and lease rows byte for byte (New then refreshes only
// its current source, as before vv4).
func TestLegacyLedgerReopensUnchanged(t *testing.T) {
	r := newRig(t)
	r.liveScenario()
	before := r.ledgerRows()
	r.controller.mu.Lock()
	raw, err := r.controller.rawState()
	r.controller.mu.Unlock()
	must(t, err)
	var decoded ledger
	must(t, json.Unmarshal(raw, &decoded))
	if again := mustJSON(t, decoded); !bytes.Equal(again, raw) {
		t.Fatalf("legacy ledger re-encodes differently:\n%s\n%s", raw, again)
	}
	r.reopen()
	if after := r.ledgerRows(); after != before {
		t.Fatalf("legacy rows changed across reopen:\n%s\n%s", before, after)
	}
}

// ledgerRows encodes the family, receipt, lease and LastRetire rows.
func (r *rig) ledgerRows() string {
	r.controller.mu.Lock()
	defer r.controller.mu.Unlock()
	s := r.controller.state
	return string(mustJSON(r.t, []any{s.Families, s.Retirements, s.Leases, s.LastRetire}))
}

// TestLiveDowngradeRefused: a binary without vv4 decodes the signed live
// enrollment into a Bounds without LiveFamilies, drops the field, and
// verifies the operator signature over json.Marshal of what it decoded
// (New). Those bytes lack the field, so the signature fails and New returns
// Permission before it opens the ledger. The strict decoders of such a
// binary refuse the field even earlier (unknown field).
func TestLiveDowngradeRefused(t *testing.T) {
	r := newLiveRig(t, liveL)
	signed, err := json.Marshal(r.cc.Authorization.Enrollment)
	must(t, err)
	if !strings.Contains(string(signed), `"LiveFamilies":4`) {
		t.Fatalf("live enrollment bytes lack the field: %s", signed)
	}
	operator := r.operator.Public().(ed25519.PublicKey)
	if !ed25519.Verify(operator, signed, r.cc.Authorization.Operator) {
		t.Fatal("live enrollment signature does not verify")
	}
	downgraded := oldBinaryEncoding(t, signed)
	if bytes.Equal(downgraded, signed) || ed25519.Verify(operator, downgraded, r.cc.Authorization.Operator) {
		t.Fatal("an old binary's re-encoding of the live enrollment still verifies")
	}
	// Positive control: the simulation re-encodes a legacy enrollment to
	// exactly its signed bytes, so only the dropped field breaks it.
	_, legacy := legacyFixtureEnrollment(t)
	if !bytes.Equal(oldBinaryEncoding(t, legacy), legacy) {
		t.Fatal("old-binary simulation changes a legacy enrollment")
	}
}

// oldBounds is the pre-vv4 Bounds: exactly the eight fields main had.
type oldBounds struct {
	WorkBytes                                                  int64
	Tickets, ControlTickets, Reservations, Identities, Sources int
	SourceBytes                                                int64
	LedgerBytes                                                int
}

// oldBinaryEncoding is what a binary without vv4 signs-checks: the
// enrollment decoded into its Enrollment (Bounds without LiveFamilies, the
// other fields kept as raw bytes) and marshalled again.
func oldBinaryEncoding(t *testing.T, signed []byte) []byte {
	t.Helper()
	var decoded struct {
		TicketFamilies    json.RawMessage
		Version           string
		ID                json.RawMessage
		Domains           json.RawMessage
		PageSize          uint64
		Bounds            oldBounds
		Baseline          json.RawMessage
		BaselineStateHash string
	}
	must(t, json.Unmarshal(signed, &decoded))
	return mustJSON(t, decoded)
}

// mustJSON is json.Marshal that fails the test on error.
func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	must(t, err)
	return raw
}
