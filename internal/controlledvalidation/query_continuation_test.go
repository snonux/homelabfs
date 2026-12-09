package controlledvalidation

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/guestbridge"
	bolt "go.etcd.io/bbolt"
)

type queryCapture struct {
	allocationViews
	borrowed context.Context
}

func (v *queryCapture) CheckRequest(ctx context.Context, scope guestbridge.Context, operation string, raw json.RawMessage) error {
	if operation == "QUERY" {
		v.borrowed = ctx
	}
	return v.allocationViews.CheckRequest(ctx, scope, operation, raw)
}

// borrowedQuery is a controlled-protocol harness whose original is a GETATTR,
// after one real authenticated outer QUERY of it, with its token attached.
type borrowedQuery struct {
	h        *allocationHarness
	borrowed context.Context // the outer QUERY's context, without a token
	ctx      context.Context // borrowed with the token attached
	owned    queryContinuation
	verifier *facts
	b        guestbridge.Binding
	live     *atomic.Bool
}

func newBorrowedQuery(t *testing.T) borrowedQuery {
	h := newAllocationHarness(t)
	capture := &queryCapture{allocationViews: h.config.ViewProtocol.(allocationViews)}
	h.config.ViewProtocol = capture
	h.config.Native = &nativeFacts{native: h.native}
	h.original.Intent = guestbridge.Intent{Opcode: "GETATTR", Args: json.RawMessage(`{}`)}
	intent, err := canonicalJSON(h.original.Intent)
	mustAllocation(t, err)
	h.original.Claim.OriginalHash = hash(intent)
	h.bridge, err = guestbridge.New(t.Context(), h.config)
	mustAllocation(t, err)
	_, err = h.send("HELLO", h.config.Protocol)
	mustAllocation(t, err)
	_, err = h.send("QUERY", map[string]any{"claim": h.original.Claim})
	mustAllocation(t, err)
	outer, ok := guestbridge.VerifiedRequest(capture.borrowed)
	if !ok || outer.Operation != "QUERY" {
		t.Fatal("missing real outer QUERY")
	}
	q := borrowedQuery{h: h, borrowed: capture.borrowed, verifier: &facts{enrollment: h.f.provider.Enrollment()}, live: new(atomic.Bool)}
	h.f.provider.config.Facts = q.verifier
	q.b = guestbridge.Binding{Context: h.config.Scopes[0], Call: h.original}
	q.b.Canonical, err = canonicalCall(q.b.Call)
	mustAllocation(t, err)
	q.live.Store(true)
	q.owned = queryContinuation{h.f.provider, outer, q.b, q.live}
	q.ctx = context.WithValue(capture.borrowed, queryContinuationKey{}, q.owned)
	return q
}

// Unit-check the borrowed-token validator with a real authenticated outer QUERY.
// The in-package token below isolates its binding/lifetime checks; it cannot
// establish provider closure or source authority. The original is a GETATTR:
// since task o84 the token is not limited to cleanup opcodes. Actual 32767
// token creation is exercised end to end by the controlled runtime's recall
// workload model (TestZQ3R9PressureReleaseParksGetattr) and, for cleanup, by
// the C/Go dirty-session integration.
func TestQueryContinuationBindingAndExpiry(t *testing.T) {
	q := newBorrowedQuery(t)
	h, p, b, verifier, ctx, owned, live := q.h, q.h.f.provider, q.b, q.verifier, q.ctx, q.owned, q.live
	if err := VerifyQueryContinuation(ctx, h.f.service, verifier, b.Context, "CALL", b.Canonical); err != nil {
		t.Fatal(err)
	}
	wrongScope := b.Context
	wrongScope.Session = id(98).String()
	for _, check := range []struct {
		name    string
		ctx     context.Context
		service *fsservice.Service
		facts   Facts
		scope   guestbridge.Context
		op      string
		raw     json.RawMessage
	}{
		{"public", context.Background(), h.f.service, verifier, b.Context, "CALL", b.Canonical},
		{"unissued", q.borrowed, h.f.service, verifier, b.Context, "CALL", b.Canonical},
		{"service", ctx, &fsservice.Service{}, verifier, b.Context, "CALL", b.Canonical},
		{"facts", ctx, h.f.service, &facts{enrollment: p.Enrollment()}, b.Context, "CALL", b.Canonical},
		{"scope", ctx, h.f.service, verifier, wrongScope, "CALL", b.Canonical},
		{"operation", ctx, h.f.service, verifier, b.Context, "VIEW_ACK", b.Canonical},
		{"original", ctx, h.f.service, verifier, b.Context, "CALL", json.RawMessage(`{}`)},
	} {
		t.Run(check.name, func(t *testing.T) {
			if VerifyQueryContinuation(check.ctx, check.service, check.facts, check.scope, check.op, check.raw) == nil {
				t.Fatal("unbound continuation accepted")
			}
		})
	}
	changed := owned
	changed.outer.Controller = id(99)
	if VerifyQueryContinuation(context.WithValue(ctx, queryContinuationKey{}, changed), h.f.service, verifier, b.Context, "CALL", b.Canonical) == nil {
		t.Fatal("changed actual outer controller accepted")
	}
	live.Store(false)
	if VerifyQueryContinuation(ctx, h.f.service, verifier, b.Context, "CALL", b.Canonical) == nil {
		t.Fatal("expired invocation accepted")
	}
	// The actual factory must not widen old tuples, even with a private QUERY.
	live.Store(true)
	saved := entry{Binding: b, Original: &b, Status: "RESERVED", PreparationStage: "UNPREPARED"}
	original := p.queryContinuationContext(q.borrowed, b, saved, live)
	if original.Value(queryContinuationKey{}) != nil {
		t.Fatal("old tuple minted QUERY continuation")
	}
}

// exactUnprepared is the entry half of the mint: only the exact original,
// still RESERVED and never prepared, may borrow the inner CALL check.
func TestQueryContinuationNeedsExactUnpreparedOriginal(t *testing.T) {
	intent := guestbridge.Intent{Opcode: "GETATTR", Args: json.RawMessage(`{}`)}
	b := guestbridge.Binding{Context: guestbridge.Context{Session: id(1).String()}, Call: guestbridge.Call{Intent: intent}}
	var err error
	b.Canonical, err = canonicalCall(b.Call)
	mustAllocation(t, err)
	other := b
	other.Canonical = json.RawMessage(`{}`)
	exact := entry{Binding: b, Original: &b, Status: "RESERVED", PreparationStage: "UNPREPARED"}
	if !exactUnprepared(exact, b) {
		t.Fatal("exact never-prepared original refused")
	}
	for name, change := range map[string]func(*entry){
		"no original":       func(e *entry) { e.Original = nil },
		"other original":    func(e *entry) { e.Original = &other },
		"pending":           func(e *entry) { e.Status = "PENDING" },
		"preparing":         func(e *entry) { e.PreparationStage = "PREPARING" },
		"admission refused": func(e *entry) { e.PreparationStage = "ADMISSION_REFUSED" },
		"other binding":     func(e *entry) { e.Binding = other },
	} {
		changed := exact
		change(&changed)
		if exactUnprepared(changed, b) {
			t.Errorf("%s: minted a QUERY continuation", name)
		}
	}
}

// mintsFor against terminal-protocol outer observations. A direct bridge
// cannot carry a terminal-protocol (bridge minor 4) command without the real
// mapped transport, so the observations are built from the fields
// Service.Execute's observeCommand records (scope, protocol, operation and the
// digest of the exact payload bytes the guest sent). That a real terminal
// QUERY reaches this decision and mints is covered end to end by the
// controlled runtime's TestZQ3R9PressureReleaseParksGetattr.
func TestQueryContinuationMintNeedsExactTerminalQuery(t *testing.T) {
	f := newFixture(t)
	terminal := guestbridge.TerminalProtocol()
	f.provider.config.Authorization.Enrollment.Protocol = &terminal
	call := guestbridge.Call{Claim: guestbridge.Claim{Realm: id(60).String(), Subject: "616263", Anchor: id(61).String(), Nonce: id(62).String(), Number: 1}, Intent: guestbridge.Intent{Opcode: "GETATTR", Args: json.RawMessage(`{}`)}}
	b := guestbridge.Binding{Context: f.pc.Authorization.Enrollment.Scope, Call: call}
	var err error
	b.Canonical, err = canonicalCall(call)
	mustAllocation(t, err)
	saved := entry{Binding: b, Original: &b, Status: "RESERVED", PreparationStage: "UNPREPARED"}
	observe := func(op string, scope guestbridge.Context, payload any) guestbridge.CommandObservation {
		raw, err := canonicalJSON(payload)
		mustAllocation(t, err)
		protocol := terminal
		return guestbridge.CommandObservation{Scope: scope, Protocol: &protocol, Operation: op, PayloadHash: hash(raw)}
	}
	if !f.provider.mintsFor(observe("QUERY", b.Context, map[string]any{"claim": call.Claim}), b, saved) {
		t.Fatal("exact terminal QUERY of a GETATTR minted no continuation")
	}
	otherNonce, otherNumber := call.Claim, call.Claim
	otherNonce.Nonce = id(97).String()
	otherNumber.Number++
	otherScope := b.Context
	otherScope.Session = id(98).String()
	older := observe("QUERY", b.Context, map[string]any{"claim": call.Claim})
	controlled := guestbridge.ControlledProtocol()
	older.Protocol = &controlled
	for name, outer := range map[string]guestbridge.CommandObservation{
		"cancel outer":     observe("CANCEL", b.Context, map[string]any{"claim": call.Claim}),
		"call outer":       observe("CALL", b.Context, map[string]any{"claim": call.Claim}),
		"other nonce":      observe("QUERY", b.Context, map[string]any{"claim": otherNonce}),
		"other number":     observe("QUERY", b.Context, map[string]any{"claim": otherNumber}),
		"extra field":      observe("QUERY", b.Context, map[string]any{"claim": call.Claim, "extra": 1}),
		"other scope":      observe("QUERY", otherScope, map[string]any{"claim": call.Claim}),
		"older protocol":   older,
		"missing protocol": {Scope: b.Context, Operation: "QUERY", PayloadHash: older.PayloadHash},
	} {
		if f.provider.mintsFor(outer, b, saved) {
			t.Errorf("%s: minted a QUERY continuation", name)
		}
	}
}

// boundDrainFixture is a provider ledger for one DRAIN_WRITE: its exact call
// (as BindFrozen binds it into the claim's open dirty earmark), its
// never-prepared RESERVED claim entry, which has no Original, and the
// earmark record that putEarmark stores.
func boundDrainFixture(t *testing.T) (*fixture, guestbridge.Binding, entry, Earmark) {
	f := newFixture(t)
	intent := guestbridge.Intent{Opcode: "DRAIN_WRITE", Args: json.RawMessage(`{"data":"58595a"}`)}
	raw, err := canonicalJSON(intent)
	mustAllocation(t, err)
	call := guestbridge.Call{Claim: guestbridge.Claim{Realm: id(60).String(), Subject: "616263", Anchor: id(61).String(), Nonce: id(62).String(), Number: 7, OriginalHash: hash(raw)}, Intent: intent}
	b := guestbridge.Binding{Context: f.pc.Authorization.Enrollment.Scope, Call: call}
	b.Canonical, err = canonicalCall(call)
	mustAllocation(t, err)
	saved := entry{Binding: b, Status: "RESERVED", PreparationStage: "UNPREPARED"}
	return f, b, saved, Earmark{Scope: b.Context, Reservation: id(63).String(), Bound: &call}
}

func putEarmark(t *testing.T, p *Provider, claim guestbridge.Claim, e Earmark) {
	t.Helper()
	mustAllocation(t, p.db.Update(func(tx *bolt.Tx) error {
		return put(p.bucket(tx, "earmarks"), claimKey(claim), e)
	}))
}

// TestQueryContinuationBoundDrain is task ou4 (zq3-r29 R29-4): a DRAIN_WRITE
// claim has no ALLOCATE original, so exactUnprepared never minted for it and
// every QUERY resume of a WouldBlock-parked drain was refused PERMISSION.
// Its original is the call its open earmark bound; only that exact binding,
// RESERVED, never prepared and not a gap, may mint, and only under the exact
// terminal QUERY of its claim (mintsFor).
func TestQueryContinuationBoundDrain(t *testing.T) {
	f, b, saved, earmark := boundDrainFixture(t)
	p := f.provider
	if p.boundDrainUnprepared(saved, b) {
		t.Fatal("minted without a bound earmark")
	}
	putEarmark(t, p, b.Call.Claim, earmark)
	if !p.boundDrainUnprepared(saved, b) {
		t.Fatal("exact never-prepared bound DRAIN_WRITE refused")
	}
	other := b
	other.Canonical = json.RawMessage(`{}`)
	for name, change := range map[string]func(*entry){
		"original":      func(e *entry) { e.Original = &b },
		"gap":           func(e *entry) { e.Gap = true },
		"pending":       func(e *entry) { e.Status = "PENDING" },
		"preparing":     func(e *entry) { e.PreparationStage = "PREPARING" },
		"other binding": func(e *entry) { e.Binding = other },
	} {
		changed := saved
		change(&changed)
		if p.boundDrainUnprepared(changed, b) {
			t.Errorf("%s: minted a QUERY continuation", name)
		}
	}
	getattr := b
	getattr.Call.Intent.Opcode = "GETATTR"
	if p.boundDrainUnprepared(entry{Binding: getattr, Status: "RESERVED", PreparationStage: "UNPREPARED"}, getattr) {
		t.Error("a non-DRAIN_WRITE without an original minted")
	}
	otherCall := *earmark.Bound
	otherCall.Intent.Args = json.RawMessage(`{"data":"414243"}`)
	otherScope := earmark.Scope
	otherScope.Session = id(98).String()
	for name, change := range map[string]func(*Earmark){
		"closed":      func(e *Earmark) { e.Closed = true },
		"unbound":     func(e *Earmark) { e.Bound = nil },
		"other call":  func(e *Earmark) { e.Bound = &otherCall },
		"other scope": func(e *Earmark) { e.Scope = otherScope },
	} {
		changed := earmark
		change(&changed)
		putEarmark(t, p, b.Call.Claim, changed)
		if p.boundDrainUnprepared(saved, b) {
			t.Errorf("%s earmark: minted a QUERY continuation", name)
		}
	}
	putEarmark(t, p, b.Call.Claim, earmark)
	terminal := guestbridge.TerminalProtocol()
	p.config.Authorization.Enrollment.Protocol = &terminal
	query, err := canonicalJSON(map[string]any{"claim": b.Call.Claim})
	mustAllocation(t, err)
	outer := guestbridge.CommandObservation{Scope: b.Context, Protocol: &terminal, Operation: "QUERY", PayloadHash: hash(query)}
	if !p.mintsFor(outer, b, saved) {
		t.Error("exact terminal QUERY of a bound DRAIN_WRITE minted no continuation")
	}
	outer.Operation = "CANCEL"
	if p.mintsFor(outer, b, saved) {
		t.Error("a CANCEL outer minted for a bound DRAIN_WRITE")
	}
}

// TestQueryContinuationBoundNonDrainRefused is task ev4: the opcode check in
// boundDrainUnprepared is defence in depth, because BindFrozen only ever
// binds a DRAIN_WRITE into an earmark. This test writes the state BindFrozen
// cannot produce straight into the ledger: an open earmark in the right scope
// whose Bound call is a GETATTR, and that exact GETATTR as a never-prepared
// RESERVED entry without an Original. Every other condition of
// boundDrainUnprepared holds, so only the opcode check refuses it. The same
// state with the opcode DRAIN_WRITE mints, which proves the fixture is
// otherwise complete.
func TestQueryContinuationBoundNonDrainRefused(t *testing.T) {
	f, drain, _, earmark := boundDrainFixture(t)
	p := f.provider
	bind := func(opcode string) (guestbridge.Binding, entry) {
		t.Helper()
		call := drain.Call
		call.Intent.Opcode = opcode
		b := guestbridge.Binding{Context: drain.Context, Call: call}
		var err error
		b.Canonical, err = canonicalCall(call)
		mustAllocation(t, err)
		bound := earmark
		bound.Bound = &call
		putEarmark(t, p, call.Claim, bound)
		return b, entry{Binding: b, Status: "RESERVED", PreparationStage: "UNPREPARED"}
	}
	b, saved := bind("DRAIN_WRITE")
	if !p.boundDrainUnprepared(saved, b) {
		t.Fatal("control: the same state bound to a DRAIN_WRITE refused")
	}
	b, saved = bind("GETATTR")
	if p.boundDrainUnprepared(saved, b) {
		t.Fatal("an earmark bound to a GETATTR minted a QUERY continuation")
	}
	terminal := guestbridge.TerminalProtocol()
	p.config.Authorization.Enrollment.Protocol = &terminal
	query, err := canonicalJSON(map[string]any{"claim": b.Call.Claim})
	mustAllocation(t, err)
	outer := guestbridge.CommandObservation{Scope: b.Context, Protocol: &terminal, Operation: "QUERY", PayloadHash: hash(query)}
	if p.mintsFor(outer, b, saved) {
		t.Error("exact terminal QUERY of an earmark-bound GETATTR minted a continuation")
	}
}
