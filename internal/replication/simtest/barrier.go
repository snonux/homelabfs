package simtest

import (
	"context"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/transport"
)

// Barrier glue (R08). BARRIER O -> A, the captured body A -> O, O's synced
// NormalBarrier frame O -> M and DONE A -> O have no wire schema
// (Replication-protocol.md, "Out of scope here") and no R01 authz rule: the
// authorizer refuses a NormalBarrier record as live DATA. They travel the
// bus unchecked, like REQUEST. O's DURABLE for the barrier frame is an
// ordinary control message and is checked.

// sendUnchecked queues a message no authorizer rule covers yet. It still
// rides one per-link FIFO queue and sees faults like any message.
func (b *Bus) sendUnchecked(from, to Node, label string, class transport.Class, deliver func() error) {
	b.enqueue(&Message{From: from, To: to, Label: label, Unchecked: true, Frame: transport.Frame{Class: class}, deliver: deliver})
}

// BarrierDone records one DONE A handed to its network, with the number of
// sequencer events A had produced by then (to order it against grants).
type BarrierDone struct {
	Done    sequencer.BarrierDone
	AtEvent int
}

// Barrier is origin.BarrierPeer: BARRIER O -> A, submitted to A's machine
// under the sending lifetime.
func (p originPeer) Barrier(_ context.Context, to record.Launch, req origin.BarrierRequest) error {
	w, from := p.o.w, p.o.n
	if to != w.Launch(NodeA) {
		return fmt.Errorf("simtest: BARRIER to %v, not A", to)
	}
	r := sequencer.BarrierRequest{Operation: req.Operation, Origin: req.Origin, Launch: w.Launch(from), Scope: sequencer.BarrierScope(req.Scope)}
	w.Bus.sendUnchecked(from, NodeA, "barrier", transport.Live, func() error { return w.A.Machine.SubmitBarrier(r) })
	return nil
}

// Barrier is sequencer.BarrierNetwork: A's captured body to O.
func (n seqNet) Barrier(_ context.Context, l record.Launch, operation record.UUID, b record.NormalBarrier) error {
	to, err := n.remote(l)
	if err != nil {
		return err
	}
	w := n.s.w
	w.Bus.sendUnchecked(NodeA, to, "barrier body", transport.Live, func() error { return w.O[to].Origin.HandleBarrier(w.Ctx, operation, b) })
	return nil
}

// BarrierDone is sequencer.BarrierNetwork: DONE (or a refusal code) to O.
func (n seqNet) BarrierDone(_ context.Context, l record.Launch, d sequencer.BarrierDone) error {
	to, err := n.remote(l)
	if err != nil {
		return err
	}
	w := n.s.w
	n.s.Dones = append(n.s.Dones, BarrierDone{Done: d, AtEvent: len(n.s.Events)})
	var ref *record.NormalRef
	if d.Barrier.Kind != 0 {
		r := d.Barrier
		ref = &r
	}
	w.Bus.sendUnchecked(NodeA, to, "done", transport.Live, func() error { return w.O[to].Origin.HandleBarrierDone(w.Ctx, d.Operation, ref, d.Code) })
	return nil
}

// remote resolves a remote origin lifetime; owner-origin barriers need the
// missing O = A runtime.
func (n seqNet) remote(l record.Launch) (Node, error) {
	to, err := n.to(l)
	if err == nil && to == NodeA {
		err = fmt.Errorf("simtest: no owner-origin barrier runtime")
	}
	return to, err
}

// barrierFrame sends O's synced barrier frame to M=A, unchecked.
func (p originPeer) barrierFrame(frame []byte) {
	w, from, f := p.o.w, p.o.n, slices.Clone(frame)
	w.Bus.sendUnchecked(from, NodeA, "barrier frame", transport.Live, func() error { return w.A.data(from, f) })
}

// barrier is O's DURABLE for its barrier frame at A: M=A retains the frame
// (memory.RetainBarrier) and the receipt completes the outstanding barrier,
// which sends DONE and reopens the closure.
func (s *Sequencer) barrier(raw []byte, operation record.UUID, d record.Durable) error {
	receipt, err := s.Memory.RetainBarrier(memory.BarrierRetain{Barrier: raw, Durable: d})
	if err != nil {
		return err
	}
	return s.Machine.CompleteBarrier(s.w.Ctx, sequencer.BarrierProof{Operation: operation, Frame: raw, Durable: d,
		Retained: sequencer.Retained{Barrier: receipt.Barrier, Recipient: receipt.Recipient, DurableThrough: receipt.DurableThrough}})
}
