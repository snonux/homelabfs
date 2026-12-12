package sequencer_test

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// Two origins append to one file. The second grant is planned only after the
// first is published, so the offsets are 0 and 2 (Replication-protocol.md,
// "two appends get distinct successive offsets").
func TestAppendAppendOffsetsZeroThenTwo(t *testing.T) {
	f := newFixture(t)
	h1, h2 := f.appendHandle(), f.appendHandle()
	f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Write, Handle: h1, Data: []byte("ab")})
	f.submit(launchO2, 2, fsapi.Command{Operation: fsapi.Write, Handle: h2, Data: []byte("cd")})

	first := f.step(sequencer.Granted)
	o1 := f.origin(launchO1)
	o1.stage()
	if got := writeOffset(t, o1.g); got != 0 || first.Slot.Serial != 1 || o1.g.Predecessor != nil {
		t.Fatalf("first append offset=%d serial=%d predecessor=%v", got, first.Slot.Serial, o1.g.Predecessor)
	}
	f.step(sequencer.Waiting) // O2 queued behind the outstanding slot
	if err := f.machine.Choose(t.Context(), o1.choose(true)); err != nil {
		t.Fatal(err)
	}
	f.step(sequencer.Waiting) // selected is not published
	if err := f.machine.Protect(t.Context(), o1.protect()); err != nil {
		t.Fatal(err)
	}

	second := f.step(sequencer.Granted)
	o2 := f.origin(launchO2)
	o2.complete(true)
	if got := writeOffset(t, o2.g); got != 2 || second.Slot.Serial != 2 || o2.g.Predecessor == nil || *o2.g.Predecessor != o1.cut {
		t.Fatalf("second append offset=%d serial=%d predecessor=%v", got, second.Slot.Serial, o2.g.Predecessor)
	}
	if got := f.content(); got != "abcd" {
		t.Fatalf("committed content %q", got)
	}
	if v := f.view.Frontiers().Visible; v == nil || *v != o2.cut {
		t.Fatalf("visible cut %v, want %v", v, o2.cut)
	}
	if p := f.net.last(t, "published"); p.to != launchO2 || p.pub.Selected != o2.cut || p.pub.Generation != 2 {
		t.Fatalf("published %+v", p)
	}
	f.step(sequencer.Idle)
}

// chmod before a write changes the write's authorization: the write is
// planned on the cut that contains the chmod and is DENIED before any grant.
// The planner authorizes a handle-less data write (truncate) against the
// committed mode; handle writes keep their open-time access.
func TestChmodBeforeWriteDeniesWithoutGrant(t *testing.T) {
	readOnly := uint16(0o444)
	chmod := fsapi.Command{Operation: fsapi.Setattr, Object: file, Attributes: fsapi.Attributes{Mode: &readOnly}}
	write := fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 7}

	f := newFixture(t)
	f.submit(launchO1, 1, chmod)
	f.submit(launchO2, 2, write)
	f.step(sequencer.Granted)
	f.origin(launchO1).complete(true)
	next, grants := f.ledger.Next(), f.net.count("grant")
	denied := f.step(sequencer.Denied)
	if !errors.Is(denied.Code, fsapi.Permission) {
		t.Fatalf("denied code %v", denied.Code)
	}
	if r := f.net.last(t, "reply"); r.to != launchO2 || r.reply.State != 2 || r.reply.Code != uint16(fsapi.Permission) || r.reply.Grant != nil {
		t.Fatalf("deny reply %+v", r)
	}
	if f.ledger.Next() != next || f.net.count("grant") != grants {
		t.Fatal("a denied request consumed a slot or sent a grant")
	}
	f.step(sequencer.Idle)
	// The next request still takes serial 2: the denial used no slot.
	f.submit(launchO1, 3, fsapi.Command{Operation: fsapi.Setattr, Object: file, Attributes: fsapi.Attributes{Mode: &readOnly}})
	if e := f.step(sequencer.Granted); e.Slot.Serial != 2 {
		t.Fatalf("serial after denial %d", e.Slot.Serial)
	}

	// Negative: write before chmod is authorized at its own cut.
	f = newFixture(t)
	f.submit(launchO2, 2, write)
	f.submit(launchO1, 1, chmod)
	f.step(sequencer.Granted)
	f.origin(launchO2).complete(true)
	f.step(sequencer.Granted)
}

// O1's grant is outstanding and O1 stops answering. However long it waits,
// and whatever is cancelled, O2 gets no grant: the hole blocks the closure
// until O1's evidence arrives.
func TestPausedGrantHoleBlocksSecondOrigin(t *testing.T) {
	f := newFixture(t)
	h1, h2 := f.appendHandle(), f.appendHandle()
	f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Write, Handle: h1, Data: []byte("ab")})
	f.submit(launchO2, 2, fsapi.Command{Operation: fsapi.Write, Handle: h2, Data: []byte("cd")})
	first := f.step(sequencer.Granted)

	for range 50 {
		f.step(sequencer.Waiting)
	}
	expired, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.machine.Step(expired); !errors.Is(err, context.Canceled) {
		t.Fatalf("step with cancelled context: %v", err)
	}
	if r := f.machine.Cancel(f.stream(launchO1.Node), first.Operation); r.State != 2 || r.Grant == nil || *r.Grant != first.Grant {
		t.Fatalf("cancel of a granted request %+v", r)
	}
	if err := f.machine.Resend(t.Context()); err != nil {
		t.Fatal(err)
	}
	if f.net.count("grant") != 2 || f.net.last(t, "grant").to != launchO1 {
		t.Fatal("O2 received a grant while O1's slot is outstanding")
	}
	if e := f.step(sequencer.Waiting); e.Grant != first.Grant || e.Slot != first.Slot {
		t.Fatalf("waiting on %+v", e)
	}

	f.origin(launchO1).complete(true)
	second := f.step(sequencer.Granted)
	o2 := f.origin(launchO2)
	o2.stage()
	if second.Slot.Serial != 2 || writeOffset(t, o2.g) != 2 || f.net.last(t, "grant").to != launchO2 {
		t.Fatalf("O2 grant after the hole closed: %+v", second)
	}
}

// O1 durably DECLINEs; A resolves NO_EFFECT, the view is unchanged and the
// resolved slot advances order. A DECLINE that is not durable on O, or a
// choice for another grant, resolves nothing.
func TestDeclineResolvesNoEffect(t *testing.T) {
	f := newFixture(t)
	h1, h2 := f.appendHandle(), f.appendHandle()
	f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Write, Handle: h1, Data: []byte("ab")})
	f.submit(launchO2, 2, fsapi.Command{Operation: fsapi.Write, Handle: h2, Data: []byte("cd")})
	f.step(sequencer.Granted)
	o1 := f.origin(launchO1)
	o1.stage()
	c := o1.choose(false)

	requireUnresolved(t, f, o1, c)
	if err := f.machine.Choose(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if err := f.machine.Protect(t.Context(), o1.protect()); err != nil {
		t.Fatal(err)
	}
	selection := decodeSelection(t, f.net.last(t, "selected").frame)
	if selection.Outcome != 2 || selection.Choice != o1.choice {
		t.Fatalf("selection %+v", selection)
	}
	if got := f.content(); got != "" {
		t.Fatalf("NO_EFFECT changed the view: %q", got)
	}
	if v := f.view.Frontiers().Visible; v == nil || *v != o1.cut {
		t.Fatalf("NO_EFFECT did not advance the visible cut: %v", v)
	}
	f.step(sequencer.Granted)
	o2 := f.origin(launchO2)
	o2.complete(true)
	if writeOffset(t, o2.g) != 0 || o2.g.Slot.Serial != 2 || *o2.g.Predecessor != o1.cut {
		t.Fatalf("grant after NO_EFFECT: offset=%d %+v", writeOffset(t, o2.g), o2.g.Slot)
	}
	if got := f.content(); got != "cd" {
		t.Fatalf("content %q", got)
	}
}

// requireUnresolved offers DECLINE evidence that must not resolve the slot:
// not durable on O, or naming another grant. The slot stays granted.
func requireUnresolved(t *testing.T, f *fixture, o *origin, c sequencer.Choice) {
	t.Helper()
	undurable := c
	undurable.Sources = o.sources(o.fragment)
	if err := f.machine.Choose(t.Context(), undurable); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("NO_EFFECT from a DECLINE not durable on O: %v", err)
	}
	foreign := c
	foreign.Grant = o.fragment
	if err := f.machine.Choose(t.Context(), foreign); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("choice for another grant: %v", err)
	}
	if err := f.machine.Protect(t.Context(), sequencer.Protected{}); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("protect before selection: %v", err)
	}
	f.step(sequencer.Waiting)
}

// A COMMIT whose COMMIT_ACCEPT is missing cannot be selected, and a COMMIT
// can never be turned into NO_EFFECT.
func TestCommitNeedsRetainedAcceptance(t *testing.T) {
	f := newFixture(t)
	f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 3})
	f.step(sequencer.Granted)
	o1 := f.origin(launchO1)
	o1.stage()
	c := o1.choose(true)
	missing := c
	missing.Acceptance = o1.fragment
	if err := f.machine.Choose(t.Context(), missing); err == nil {
		t.Fatal("selected without M's COMMIT_ACCEPT")
	}
	if err := f.machine.Choose(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if s := decodeSelection(t, f.net.last(t, "selected").frame); s.Outcome != 1 {
		t.Fatalf("COMMIT selected as outcome %d", s.Outcome)
	}
	// A repeated identical choice is idempotent; another one is stale.
	if err := f.machine.Choose(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if err := f.machine.Choose(t.Context(), missing); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("second choice for a selected slot: %v", err)
	}
}

// Network loss and ledger failure: a failed send keeps the slot and Resend
// repeats the exact bytes; a failed ledger install poisons the machine.
func TestSendFailureKeepsSlotAndLedgerFailurePoisons(t *testing.T) {
	f := newFixture(t)
	f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 3})
	f.net.fail = true
	if _, err := f.machine.Step(t.Context()); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("grant send failure: %v", err)
	}
	f.net.fail = false
	f.step(sequencer.Waiting)
	if err := f.machine.Resend(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.origin(launchO1).complete(true)

	f.submit(launchO2, 2, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 1})
	f.ledger.fail = true
	if _, err := f.machine.Step(t.Context()); !errors.Is(err, sequencer.ErrPoisoned) {
		t.Fatalf("ledger failure: %v", err)
	}
	f.ledger.fail = false
	if _, err := f.machine.Step(t.Context()); !errors.Is(err, sequencer.ErrPoisoned) {
		t.Fatalf("poisoned machine issued again: %v", err)
	}
}

// A queued request can be withdrawn by its own origin only; duplicates and
// mismatched credentials are refused at submission.
func TestSubmitAndCancelQueued(t *testing.T) {
	f := newFixture(t)
	op := f.submit(launchO2, 2, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 1})
	if r := f.machine.Cancel(f.stream(launchO1.Node), op); r.State != 3 {
		t.Fatalf("cancel from another origin %+v", r)
	}
	if r := f.machine.Cancel(f.stream(launchO2.Node), op); r.State != 1 {
		t.Fatalf("withdraw %+v", r)
	}
	f.step(sequencer.Idle)
	f.submit(launchO2, 3, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 1})
	dup := sequencer.Request{Wire: record.Request{Operation: uid(103), Origin: f.stream(launchO2.Node), Credentials: record.Credentials{UID: 1000, GID: 1000, Groups: []uint32{1000}}}, Launch: launchO2, Cred: owner}
	if err := f.machine.Submit(dup); !errors.Is(err, fsapi.Exists) {
		t.Fatalf("duplicate operation: %v", err)
	}
	dup.Wire.Operation = uid(104)
	if err := f.machine.Submit(dup); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("public or missing request document (G-09): %v", err)
	}
	dup.Wire.Document = record.RequestDocument{Class: 2, Internal: &record.InternalRequest{Version: 1}}
	dup.Cred = fsapi.Cred{UID: 0}
	if err := f.machine.Submit(dup); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("credentials differ from claim: %v", err)
	}
}

func decodeSelection(t *testing.T, raw []byte) record.SlotSelection {
	t.Helper()
	r, err := record.DecodeNormal(raw)
	if err != nil {
		t.Fatal(err)
	}
	return r.Payload.(record.SlotSelection)
}
