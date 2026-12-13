package simtest

import (
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
)

// Partner is machine B: the memory recipient of owner-origin (O = A)
// writes. Its acceptance ledger is RAM (G-10); its stream allocator is the
// node's, so it restarts empty with the lifetime.
type Partner struct {
	w      *World
	Memory *memory.Recipient
	// RoleErr is why this lifetime has no memory recipient: a B incarnation
	// the installed authority does not name cannot hold the role.
	RoleErr error
	seq     uint64
}

func newPartner(w *World) *Partner {
	p := &Partner{w: w}
	p.Memory, p.RoleErr = w.recipient(NodeB, partnerStream{p})
	return p
}

type partnerStream struct{ p *Partner }

func (s partnerStream) Next(h record.OriginStream, c record.Launch) (record.OriginStream, uint64, error) {
	w := s.p.w
	if c != w.Launch(NodeB) || h.Volume != w.volume {
		return record.OriginStream{}, 0, errors.New("simtest partner: foreign creator or history")
	}
	return w.Stream(NodeB), s.p.seq + 1, nil
}

func (p *Partner) emitted(a memory.Acceptance) {
	if a.Ref.Sequence > p.seq {
		p.seq = a.Ref.Sequence
	}
}

// owner is the owner-origin glue: origin.New refuses O = A (R10 wiring), so
// the harness writes A's origin frames in A's ledger and drives B.
type owner struct {
	call     *Call
	grantRaw []byte
	grant    record.NormalRef
	g        record.NormalGrant
	fragment record.NormalRef
	choice   record.NormalRef
	result   record.NormalRef
	replied  bool
}

// SubmitOwner invokes a client call at A itself (O = A, M = B).
func (w *World) SubmitOwner(attempt string, in Intent) *Call {
	call := w.History.invoke(attempt, w.uuid("op/"+attempt), NodeA, in)
	c := w.claimFor(NodeA, attempt, call.ID, in)
	if err := w.A.submit(c); err != nil {
		w.fatal("owner submit: %v", err)
	}
	w.A.owner = &owner{call: call}
	return call
}

// own appends one A-created origin frame to A's ledger and frames.
func (s *Sequencer) own(op record.UUID, payload any) (record.NormalRef, []byte, error) {
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: s.stream, Sequence: s.Ledger.Next(), Operation: op, Creator: s.w.Launch(NodeA), Payload: payload})
	if err != nil {
		return record.NormalRef{}, nil, err
	}
	ref, err := record.NormalReference(raw)
	if err != nil {
		return ref, nil, err
	}
	if err := s.Ledger.Install(s.w.Ctx, ref, raw); err != nil {
		return ref, nil, err
	}
	return ref, raw, s.Frames.Retain(ref, raw)
}

// OwnerStage stages A's own last grant: the fragment is synced in A's stream
// and sent with DURABLE to B.
func (w *World) OwnerStage() {
	s, o := w.A, w.A.owner
	if o == nil || len(s.OwnGrants) == 0 {
		w.fatal("simtest: no owner grant to stage")
	}
	o.grantRaw = s.OwnGrants[len(s.OwnGrants)-1]
	o.grant, _ = record.NormalReference(o.grantRaw)
	r, _ := record.DecodeNormal(o.grantRaw)
	o.g = r.Payload.(record.NormalGrant)
	ref, raw, err := s.own(o.g.Operation, record.OriginFragment{GrantBytes: o.grantRaw})
	if err != nil {
		w.fatal("owner fragment: %v", err)
	}
	o.fragment = ref
	w.ownerToB("fragment", raw, ref, func(b *Partner) (memory.Acceptance, error) { return b.Memory.Prepare(memory.Prepare{Fragment: raw}) })
}

// ownerToB sends one A origin frame and its DURABLE to B; B's handler runs on
// the DURABLE and answers ACCEPTED.
func (w *World) ownerToB(label string, raw []byte, ref record.NormalRef, handle func(*Partner) (memory.Acceptance, error)) {
	frame := slices.Clone(raw)
	w.Bus.send(NodeA, NodeB, label, transport.Data, transport.Live, frame, func() error { return nil })
	d := record.Durable{Stream: w.A.stream, Through: ref.Sequence, Last: ref}
	w.sendControl(NodeA, NodeB, "durable", transport.Control, d, func(record.NormalControl) error {
		a, err := handle(w.B)
		if err != nil {
			return err
		}
		w.B.emitted(a)
		f := slices.Clone(a.Frame)
		w.Bus.send(NodeB, NodeA, acceptanceLabel(f), transport.Accepted, transport.Live, f, func() error { return w.A.ownerAccepted(f) })
		return nil
	})
}

func acceptanceLabel(frame []byte) string {
	r, err := record.DecodeNormal(frame)
	if a, ok := r.Payload.(record.MemoryAcceptance); err == nil && ok {
		return phaseLabel(a.Phase)
	}
	return "accepted"
}

// ownerAccepted is B's ACCEPTED at A: PREPARED leads to A's durable COMMIT,
// CHOICE to selection, RESULT to publication and A's own reply.
func (s *Sequencer) ownerAccepted(frame []byte) error {
	o := s.owner
	ref, err := record.NormalReference(frame)
	if err != nil {
		return err
	}
	r, _ := record.DecodeNormal(frame)
	a, ok := r.Payload.(record.MemoryAcceptance)
	if !ok || o == nil || a.Grant != o.grant {
		return errors.New("owner acceptance for another grant")
	}
	if err := s.Frames.Retain(ref, frame); err != nil {
		return err
	}
	sources := func(last record.NormalRef) []record.SourceCoverage {
		return []record.SourceCoverage{{Stream: s.stream, Holder: s.w.Launch(NodeA), Through: last.Sequence, Last: last}}
	}
	switch a.Phase {
	case 1:
		return s.ownerCommit(ref)
	case 2:
		return s.Machine.Choose(s.w.Ctx, sequencer.Choice{Grant: o.grant, Choice: o.choice, Acceptance: ref, Sources: sources(o.choice)})
	case 3:
		raw, _ := s.Frames.Frame(o.result)
		if err := s.Machine.Protect(s.w.Ctx, sequencer.Protected{Result: raw, ResultAccept: ref, Sources: sources(o.result)}); err != nil {
			return err
		}
		o.replied = true
		s.w.History.ownerReplied(o)
	}
	return nil
}

func (s *Sequencer) ownerCommit(prepared record.NormalRef) error {
	o := s.owner
	ref, raw, err := s.own(o.g.Operation, record.OriginChoice{Grant: o.grant, Slot: o.g.Slot, Choice: 1, Prepared: &prepared, Fragment: []record.NormalRef{o.fragment}})
	if err != nil {
		return err
	}
	o.choice = ref
	s.w.ownerToB("choice", raw, ref, func(b *Partner) (memory.Acceptance, error) {
		return b.Memory.Choose(memory.Choice{Grant: o.grant, Choice: raw, Durable: record.Durable{Stream: s.stream, Through: ref.Sequence, Last: ref}})
	})
	return nil
}

// ownerSelected is A's SELECTED to itself: A syncs the fixed result and
// sends it with DURABLE to B.
func (s *Sequencer) ownerSelected(selection []byte) error {
	o := s.owner
	cert, err := record.NormalReference(selection)
	if err != nil || o == nil {
		return fmt.Errorf("owner selection: %v", err)
	}
	selected := record.SelectedRef{Slot: o.g.Slot, Certificate: cert}
	ref, raw, err := s.own(o.g.Operation, record.NormalResult{Grant: o.grant, Selected: selected, Value: o.g.Result})
	if err != nil {
		return err
	}
	o.result = ref
	s.w.ownerToB("result", raw, ref, func(b *Partner) (memory.Acceptance, error) {
		return b.Memory.Result(memory.Result{Grant: o.grant, Result: raw, Selection: selection, Durable: record.Durable{Stream: s.stream, Through: ref.Sequence, Last: ref}})
	})
	return nil
}

func (h *History) ownerReplied(o *owner) {
	tc := &h.Trace.Calls[o.call.index]
	if tc.Reply != nil {
		return
	}
	reply := &sim.ConcurrentResult{Status: "committed", Code: "ok", Origin: tc.Origin}
	reply.Object, reply.Offset = target(o.g)
	if o.call.Intent.Kind == "write" || o.call.Intent.Kind == "append" {
		reply.Count = int64(o.g.Result.AcceptedBytes)
	}
	tc.Reply, tc.Returned = reply, h.next()
}

// Crash stops the machine playing n: unsynced disk state and all RAM are
// lost, in every closure the machine serves. Queued messages it already sent
// still arrive; messages to it are lost.
func (w *World) Crash(n Node) {
	if err := w.machines[n].node.Crash(); err != nil {
		w.fatal("crash %s: %v", n, err)
	}
	w.machines[n].down = true
}

// Restart starts a fresh, never-resumed incarnation of the machine playing
// n. The machine is shared: every closure of the host re-arms the role that
// machine plays there. Nobody else learns it until Learn: delayed or
// unobserved restarts are the point of the traces.
func (w *World) Restart(n Node) {
	m := w.machines[n]
	if err := m.node.Restart(w.Ctx); err != nil {
		w.fatal("restart %s: %v", n, err)
	}
	m.down = false
	for _, c := range w.host.closures {
		c.restarted(c.role(w.Rotation[n]))
	}
}

// restarted gives role n of this closure the machine's new lifetime: a new
// authorizer, and a fresh B memory recipient or reopened origin.
func (w *World) restarted(n Node) {
	w.authorize(n)
	switch n {
	case NodeB:
		w.B = newPartner(w)
	case NodeC, NodeD, NodeE:
		w.O[n].open()
	}
}

// role is the role physical machine i plays in this closure.
func (w *World) role(i int) Node {
	for r, p := range w.Rotation {
		if p == i {
			return Node(r)
		}
	}
	w.fatal("simtest: machine %d plays no role", i)
	return 0
}

// Learn makes every other live machine expect n's current origin
// incarnation (R11 wiring after reconciliation) and connects its sessions.
// A and B incarnations are bound by the authority instead; they cannot be
// learned this way.
func (w *World) Learn(n Node) {
	for i, m := range w.machines {
		if Node(i) == n || m.down {
			continue
		}
		if err := m.auth.ExpectIncarnation(w.Launch(n)); err != nil {
			w.fatal("learn %s at %s: %v", n, m.name, err)
		}
		w.connect(n, Node(i))
	}
}
