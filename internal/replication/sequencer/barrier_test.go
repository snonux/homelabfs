package sequencer_test

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

type barrierMessage struct {
	to        record.Launch
	operation record.UUID
	body      record.NormalBarrier
	done      sequencer.BarrierDone
}

func (n *network) Barrier(_ context.Context, to record.Launch, operation record.UUID, b record.NormalBarrier) error {
	if n.fail {
		return fsapi.Unavailable
	}
	n.barriers = append(n.barriers, barrierMessage{to: to, operation: operation, body: b})
	return nil
}

func (n *network) BarrierDone(_ context.Context, to record.Launch, d sequencer.BarrierDone) error {
	if n.fail {
		return fsapi.Unavailable
	}
	n.dones = append(n.dones, barrierMessage{to: to, operation: d.Operation, done: d})
	return nil
}

func (f *fixture) submitBarrier(from record.Launch, op byte) record.UUID {
	f.t.Helper()
	id := uid(100 + op)
	if err := f.machine.SubmitBarrier(sequencer.BarrierRequest{Operation: id, Origin: f.stream(from.Node), Launch: from, Scope: sequencer.FileSync}); err != nil {
		f.t.Fatal(err)
	}
	return id
}

// barrier makes O sync the last barrier body A sent it and returns the proof
// A needs: the exact frame, O's durable assertion and M's retention.
func (o *origin) barrier(operation record.UUID) sequencer.BarrierProof {
	o.f.t.Helper()
	sent := o.f.net.barriers[len(o.f.net.barriers)-1]
	if sent.to != o.launch || sent.operation != operation {
		o.f.t.Fatalf("barrier went to %v for %v", sent.to, sent.operation)
	}
	o.g.Operation = operation
	ref, raw := o.own(sent.body)
	return sequencer.BarrierProof{Operation: operation, Frame: raw, Durable: record.Durable{Stream: o.stream, Through: ref.Sequence, Last: ref},
		Retained: sequencer.Retained{Barrier: ref, Recipient: sent.body.Recipient, DurableThrough: ref.Sequence}}
}

// R08 verify trace: after O1 and O2 commit, O1's fsync barrier captures one
// selected cut whose sources cover both origin streams. A write queued behind
// the barrier is granted only after DONE and is outside the barrier's cut.
func TestBarrierCoversAllOriginsAndExcludesLaterWrite(t *testing.T) {
	f := newFixture(t)
	h1, h2 := f.appendHandle(), f.appendHandle()
	f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Write, Handle: h1, Data: []byte("ab")})
	f.submit(launchO2, 2, fsapi.Command{Operation: fsapi.Write, Handle: h2, Data: []byte("cd")})
	f.step(sequencer.Granted)
	o1, o2 := f.origin(launchO1), f.origin(launchO2)
	o1.complete(true)
	f.step(sequencer.Granted)
	o2.complete(true)

	op := f.submitBarrier(launchO1, 3)
	f.submit(launchO2, 4, fsapi.Command{Operation: fsapi.Write, Handle: h2, Data: []byte("ef")})
	requireAllOriginBarrier(t, f, op, o1, o2)
	requireQueueHeld(t, f, op)

	proof := o1.barrier(op)
	requireBarrierRefused(t, f, proof)
	if err := f.machine.CompleteBarrier(t.Context(), proof); err != nil {
		t.Fatal(err)
	}
	done := f.net.dones[len(f.net.dones)-1]
	if done.to != launchO1 || done.done.Barrier != proof.Retained.Barrier || done.done.Empty || done.done.Code != fsapi.OK || len(done.done.Cuts) != 1 || done.done.Cuts[0].Selected != o2.cut {
		t.Fatalf("barrier done %+v", done)
	}
	if _, ok := f.frames.Frame(proof.Retained.Barrier); !ok {
		t.Fatal("A did not retain the attested barrier frame")
	}

	later := f.step(sequencer.Granted)
	o2.stage()
	if later.Slot.Serial != o2.cut.Slot.Serial+1 || o2.g.Predecessor == nil || *o2.g.Predecessor != o2.cut || writeOffset(t, o2.g) != 4 {
		t.Fatalf("later write %+v", later)
	}
	for _, c := range done.done.Cuts {
		if c.Selected.Slot.Serial >= later.Slot.Serial {
			t.Fatal("the barrier cut includes the later write")
		}
	}
}

// requireAllOriginBarrier issues barrier op and checks it names the cut at
// o2's slot and durable coverage of both o1's and o2's streams.
func requireAllOriginBarrier(t *testing.T, f *fixture, op record.UUID, o1, o2 *origin) {
	t.Helper()
	issued := f.step(sequencer.BarrierIssued)
	if issued.Operation != op || issued.Slot != o2.cut.Slot {
		t.Fatalf("barrier event %+v, want cut at %+v", issued, o2.cut.Slot)
	}
	b := f.net.barriers[len(f.net.barriers)-1].body
	if len(b.Cuts) != 1 || b.Cuts[0] != (record.NormalCut{Volume: volume, Selected: o2.cut}) || b.Origin != o1.stream || b.Recipient != launchA {
		t.Fatalf("barrier cut/binding %+v", b)
	}
	covered := map[record.UUID]uint64{}
	for _, s := range b.Sources {
		covered[s.Stream.Origin] = s.Through
	}
	if len(covered) != 2 || covered[launchO1.Node] != o1.durable || covered[launchO2.Node] != o2.durable {
		t.Fatalf("barrier sources %+v do not cover both origin streams (O1 %d, O2 %d)", b.Sources, o1.durable, o2.durable)
	}
}

// requireQueueHeld checks that the outstanding barrier holds the closure: no
// grant is issued however often A steps.
func requireQueueHeld(t *testing.T, f *fixture, op record.UUID) {
	t.Helper()
	grants := f.net.count("grant")
	for range 3 {
		if e := f.step(sequencer.Waiting); e.Operation != op {
			t.Fatalf("waiting on %+v, want the barrier", e)
		}
	}
	if f.net.count("grant") != grants {
		t.Fatal("a later write was granted while the barrier held the queue cut")
	}
}

// A barrier whose body O could not write is refused: DONE carries the code,
// is not Empty and names no frame, no body goes to O, and the closure lease
// is released so the next write is granted.
func TestBarrierRefusalCarriesCodeAndReleasesLease(t *testing.T) {
	f := newFixture(t)
	f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 3})
	f.step(sequencer.Granted)
	f.origin(launchO1).complete(true)

	foreign := f.stream(launchO2.Node)
	foreign.Cluster = uid(99) // the codec refuses a barrier for another cluster's stream
	op := uid(120)
	if err := f.machine.SubmitBarrier(sequencer.BarrierRequest{Operation: op, Origin: foreign, Launch: launchO2, Scope: sequencer.FileSync}); err != nil {
		t.Fatal(err)
	}
	f.submit(launchO1, 2, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 1})
	e := f.step(sequencer.BarrierCompleted)
	if e.Operation != op || e.Code != fsapi.Invalid {
		t.Fatalf("refused barrier event %+v", e)
	}
	if len(f.net.barriers) != 0 || len(f.net.dones) != 1 {
		t.Fatalf("barriers %d dones %d", len(f.net.barriers), len(f.net.dones))
	}
	if d := f.net.dones[0]; d.to != launchO2 || d.done.Code != fsapi.Invalid || d.done.Empty || d.done.Barrier != (record.NormalRef{}) || d.done.Cuts != nil {
		t.Fatalf("refusal %+v", d)
	}
	if g := f.step(sequencer.Granted); g.Slot.Serial != 2 {
		t.Fatalf("grant after refusal %+v", g)
	}
}

// requireBarrierRefused offers incomplete or altered proofs; each leaves the
// barrier outstanding and sends no DONE.
func requireBarrierRefused(t *testing.T, f *fixture, p sequencer.BarrierProof) {
	t.Helper()
	unretained := p
	unretained.Retained = sequencer.Retained{}
	if err := f.machine.CompleteBarrier(t.Context(), unretained); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("barrier without M's retention: %v", err)
	}
	wrongM := p
	wrongM.Retained.Recipient = launchB
	if err := f.machine.CompleteBarrier(t.Context(), wrongM); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("barrier retained by B instead of M=A: %v", err)
	}
	stale := p
	stale.Durable.Through = p.Retained.Barrier.Sequence - 1
	stale.Durable.Last = p.Retained.Barrier
	stale.Durable.Last.Sequence, stale.Durable.Last.Kind = stale.Durable.Through, record.NormalResultKind
	if err := f.machine.CompleteBarrier(t.Context(), stale); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("DURABLE that stops before the barrier: %v", err)
	}
	altered := p
	altered.Frame = append([]byte(nil), p.Frame...)
	altered.Frame[len(altered.Frame)-1] ^= 1
	if err := f.machine.CompleteBarrier(t.Context(), altered); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("altered barrier frame: %v", err)
	}
	foreign := p
	foreign.Operation = uid(99)
	if err := f.machine.CompleteBarrier(t.Context(), foreign); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("proof for another barrier: %v", err)
	}
	if len(f.net.dones) != 0 {
		t.Fatal("DONE sent for a refused proof")
	}
	f.step(sequencer.Waiting)
}

// A barrier queued behind an outstanding grant waits for it to publish and
// then captures exactly that slot; DONE is repeated after a send failure
// before the closure reopens.
func TestBarrierWaitsForOutstandingSlot(t *testing.T) {
	f := newFixture(t)
	f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 3})
	f.step(sequencer.Granted)
	op := f.submitBarrier(launchO2, 2)
	f.step(sequencer.Waiting)
	if len(f.net.barriers) != 0 {
		t.Fatal("barrier issued while a grant was outstanding")
	}
	o1 := f.origin(launchO1)
	o1.complete(true)
	f.step(sequencer.BarrierIssued)
	b := f.net.barriers[0].body
	if b.Cuts[0].Selected != o1.cut || b.Recipient != launchA || len(b.Sources) != 1 || b.Sources[0].Stream != o1.stream {
		t.Fatalf("barrier %+v", b)
	}
	proof := f.origin(launchO2).barrier(op)
	f.net.fail = true
	if err := f.machine.CompleteBarrier(t.Context(), proof); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("done send failure: %v", err)
	}
	f.net.fail = false
	f.submit(launchO1, 3, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 1})
	f.step(sequencer.Waiting)
	if err := f.machine.Resend(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(f.net.dones) != 1 || f.net.dones[0].done.Barrier != proof.Retained.Barrier {
		t.Fatalf("resent done %+v", f.net.dones)
	}
	if e := f.step(sequencer.Granted); e.Slot.Serial != 2 {
		t.Fatalf("grant after barrier %+v", e)
	}
}

// At the baseline nothing is ordered before the barrier: it completes at
// once, consumes no slot and needs no frame.
func TestBarrierAtBaselineCompletesEmpty(t *testing.T) {
	f := newFixture(t)
	op := f.submitBarrier(launchO1, 1)
	e := f.step(sequencer.BarrierCompleted)
	if e.Operation != op || len(f.net.barriers) != 0 || len(f.net.dones) != 1 || !f.net.dones[0].done.Empty || f.net.dones[0].to != launchO1 {
		t.Fatalf("baseline barrier %+v %+v", e, f.net.dones)
	}
	f.step(sequencer.Idle)
	f.submit(launchO1, 2, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 1})
	if e := f.step(sequencer.Granted); e.Slot.Serial != 1 {
		t.Fatalf("serial after empty barrier %d", e.Slot.Serial)
	}
}

// Submission checks: admitted origin, own stream, unique operation; a queued
// barrier is withdrawn by its own origin only.
func TestBarrierSubmitAndCancel(t *testing.T) {
	f := newFixture(t)
	stranger := record.Launch{Node: uid(90), Incarnation: uid(91)}
	if err := f.machine.SubmitBarrier(sequencer.BarrierRequest{Operation: uid(1), Origin: f.stream(stranger.Node), Launch: stranger}); !errors.Is(err, fsapi.Permission) {
		t.Fatalf("barrier from an unadmitted origin: %v", err)
	}
	if err := f.machine.SubmitBarrier(sequencer.BarrierRequest{Operation: uid(1), Origin: f.stream(launchO2.Node), Launch: launchO1}); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("barrier for another origin's stream: %v", err)
	}
	op := f.submitBarrier(launchO1, 1)
	if err := f.machine.SubmitBarrier(sequencer.BarrierRequest{Operation: op, Origin: f.stream(launchO1.Node), Launch: launchO1}); !errors.Is(err, fsapi.Exists) {
		t.Fatalf("duplicate barrier: %v", err)
	}
	if f.machine.CancelBarrier(f.stream(launchO2.Node), op) {
		t.Fatal("another origin withdrew the barrier")
	}
	if !f.machine.CancelBarrier(f.stream(launchO1.Node), op) {
		t.Fatal("own origin could not withdraw a queued barrier")
	}
	f.step(sequencer.Idle)
}
