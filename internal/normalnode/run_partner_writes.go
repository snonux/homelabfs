package normalnode

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/memory"
)

// This file is B's ordinary memory role for A's own writes over the carrier (r15 slice
// 4d-4g, part 1; docs/spec/Transactions/08-one-order-own-writes.md). Only RoleConfig.runs
// reaches it. A's end, which would make such a write, is part 2: no daemon has it.

// ownWaiting bounds what B keeps of A's frames that wait: a choice or a result for its
// DURABLE, a certificate for its result, and a DURABLE that overtook its frame. A well A
// has few of them at a time; one that sends more is refused, and its session ends.
const ownWaiting = 8

// partnerWrites is what waits at B of A's own writes, beside the ordinary role itself,
// which holds what it accepted. All of it is RAM, under the one lock of B's roles.
//
// It belongs to one session and is forgotten with it (R1 and R2 of the review of 4d-4g part
// 1). A frame and its DURABLE can only overtake each other on one session, and on the next
// one A sends again whatever B did not answer. So nothing that A sent wrongly waits for
// ever, and no frame forgets another: each goes when it was answered.
type partnerWrites struct {
	session record.UUID
	frames  map[record.NormalRef][]byte         // A's choice, certificate and result
	early   map[record.NormalRef]record.Durable // a DURABLE whose frame is still to come
}

// on makes w that of session: what waited on an earlier one is forgotten.
func (w *partnerWrites) on(session record.UUID) {
	if w.frames == nil || w.session != session {
		w.session = session
		w.frames, w.early = map[record.NormalRef][]byte{}, map[record.NormalRef]record.Durable{}
	}
}

// keep notes a frame of A that waits. A fragment does not wait: it is prepared at once.
func (w *partnerWrites) keep(ref record.NormalRef, frame []byte) error {
	if ref.Kind == record.NormalFragmentKind {
		return nil
	}
	if _, held := w.frames[ref]; !held && len(w.frames) >= ownWaiting {
		return fmt.Errorf("normalnode: A sent more than %d frames of its own that wait at B: %w", ownWaiting, memory.ErrCapacity)
	}
	w.frames[ref] = frame
	return nil
}

// wait notes a DURABLE that came before its frame.
func (w *partnerWrites) wait(d record.Durable) error {
	if _, waits := w.early[d.Last]; !waits && len(w.early) >= ownWaiting {
		return fmt.Errorf("normalnode: more than %d DURABLEs of A wait at B for their frames: %w", ownWaiting, fsapi.Invalid)
	}
	w.early[d.Last] = d
	return nil
}

// partnerOf returns B's kept roles if header is of a READY session on which A, the
// sequencer, speaks to this node as B under the installed authority, and this node has
// runs. Nil, nil: the message is for another role of this node.
func (r *Replication) partnerOf(header record.ControlHeader) (*KeptPartner, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.roles
	if s == nil || s.cfg.runs == nil || r.authority == nil || r.local != r.authority.OwnerPartner || header.Sender != r.authority.Sequencer {
		return nil, nil
	}
	if err := r.admitLocked(header); err != nil {
		return nil, err
	}
	p := s.partners.of(r.hash)
	if p == nil {
		return nil, fmt.Errorf("%w: B has no roles under this authority", ErrNotReady)
	}
	return p, nil
}

// ownOfSequencer reports whether ref names a frame of A's own stream that A created.
func ownOfSequencer(header record.ControlHeader, ref record.NormalRef) bool {
	return ref.Creator == header.Sender && ref.Stream.Origin == header.Sender.Node
}

// partnerData takes a DATA frame of A's own write at B: mine is false if it is none. The
// fragment is prepared and answered at once. A choice, a certificate and a result are
// kept; the first and the last are answered with their DURABLE, which may have come first.
func (r *Replication) partnerData(ctx context.Context, header record.ControlHeader, ref record.NormalRef, frame []byte) (mine bool, err error) {
	switch ref.Kind {
	case record.NormalFragmentKind, record.NormalChoiceKind, record.NormalResultKind, record.NormalSelectionKind:
	default:
		return false, nil
	}
	p, err := r.partnerOf(header)
	if p == nil || err != nil {
		return err != nil, err
	}
	if ref.Kind == record.NormalSelectionKind && !certificateOfOwn(header, frame) {
		return false, nil // of a write of B's own, for B's origin
	}
	if !ownOfSequencer(header, ref) {
		return true, fmt.Errorf("normalnode: a frame for B's memory role that is not of A's own stream: %w", fsapi.Permission)
	}
	return true, r.ownStep(ctx, header, p, func() (*memory.Acceptance, error) {
		if p.sealed {
			return nil, errSealed
		}
		p.writes.on(header.Session)
		if p.receipts.late(ref) {
			return nil, nil
		}
		if err := p.writes.keep(ref, frame); err != nil {
			return nil, err
		}
		if answer, released := p.receipts.answers[ref]; released && ref.Kind == record.NormalFragmentKind {
			return &memory.Acceptance{Frame: answer}, nil // of a slot that B let go: as before
		}
		if ref.Kind == record.NormalFragmentKind {
			a, err := p.Writes().Prepare(memory.Prepare{Fragment: frame})
			return &a, err
		}
		d, waited := p.writes.early[ref]
		if !waited {
			return nil, nil
		}
		delete(p.writes.early, ref)
		return p.asserted(d)
	})
}

// certificateOfOwn reports whether frame is A's certificate of a slot whose origin is A.
func certificateOfOwn(header record.ControlHeader, frame []byte) bool {
	rec, err := record.DecodeNormal(frame)
	if err != nil {
		return false
	}
	s, ok := rec.Payload.(record.SlotSelection)
	return ok && s.Choice.Creator == header.Sender
}

// partnerDurable takes A's DURABLE for a frame of its own write at B: mine is false if
// this node is not B with runs. One that overtook its frame waits for it.
func (r *Replication) partnerDurable(ctx context.Context, header record.ControlHeader, d record.Durable) (mine bool, err error) {
	p, err := r.partnerOf(header)
	if p == nil || err != nil {
		return err != nil, err
	}
	if !ownOfSequencer(header, d.Last) {
		return true, fmt.Errorf("normalnode: DURABLE names a frame that is not of A's own stream: %w", fsapi.Invalid)
	}
	switch d.Last.Kind {
	case record.NormalFragmentKind:
		return true, nil // its coverage comes with the choice
	case record.NormalChoiceKind, record.NormalResultKind:
	default:
		return true, fmt.Errorf("normalnode: DURABLE for kind %d is not routed: %w", d.Last.Kind, fsapi.Unsupported)
	}
	return true, r.ownStep(ctx, header, p, func() (*memory.Acceptance, error) {
		if p.sealed {
			return nil, errSealed
		}
		p.writes.on(header.Session)
		if p.receipts.late(d.Last) {
			return nil, nil
		}
		if _, held := p.writes.frames[d.Last]; !held {
			return nil, p.writes.wait(d)
		}
		return p.asserted(d)
	})
}

// asserted answers A's DURABLE for a choice or a result that B holds, under B's lock. What
// was answered waits no longer: a repeat brings its frame again.
func (p *KeptPartner) asserted(d record.Durable) (*memory.Acceptance, error) {
	if answer, released := p.receipts.answers[d.Last]; released { // of a slot that B let go
		delete(p.writes.frames, d.Last)
		return &memory.Acceptance{Frame: answer}, nil
	}
	raw := p.writes.frames[d.Last]
	rec, err := record.DecodeNormal(raw)
	if err != nil {
		return nil, err
	}
	var a memory.Acceptance
	switch body := rec.Payload.(type) {
	case record.OriginChoice:
		a, err = p.Writes().Choose(memory.Choice{Grant: body.Grant, Choice: raw, Durable: d})
	case record.NormalResult:
		selection, held := p.writes.frames[body.Selected.Certificate]
		if !held {
			return nil, fmt.Errorf("normalnode: A's result names a certificate that B does not hold: %w", fsapi.Invalid)
		}
		if a, err = p.Writes().Result(memory.Result{Grant: body.Grant, Result: raw, Selection: selection, Durable: d}); err == nil {
			delete(p.writes.frames, body.Selected.Certificate)
		}
	default:
		return nil, fmt.Errorf("normalnode: DURABLE for %T is not routed: %w", rec.Payload, fsapi.Unsupported)
	}
	if err != nil {
		return nil, err
	}
	delete(p.writes.frames, d.Last)
	return &a, nil
}

// ownStep runs a step of B's ordinary role under B's lock and sends what it answers. All of it
// has B's right as the memory, which a takeover stops: a stopped B keeps nothing, answers
// nothing, a repeat neither, and says that it is lost. That is no error, which would end the
// session, as for the phase role (orderwire.End.Frame).
func (r *Replication) ownStep(ctx context.Context, header record.ControlHeader, p *KeptPartner, step func() (*memory.Acceptance, error)) error {
	leave, err := r.partnerRight(p.authority)
	if err != nil {
		p.stop(ctx)
		return nil
	}
	defer leave()
	var answer *memory.Acceptance
	err = p.Locked(ctx, func() (err error) {
		answer, err = step()
		return err
	})
	if errors.Is(err, memory.ErrLost) && r.memoryStopped(p.authority) {
		p.stop(ctx) // the stop came between the right and the lock (watchMemory)
		return nil
	}
	return r.answerOwn(ctx, header, answer, err)
}

// answerOwn sends B's acceptance to A, outside B's lock. An error of the step ends the
// session, as every refusal of a memory role does: A's slot stays open, and A sends again.
func (r *Replication) answerOwn(ctx context.Context, header record.ControlHeader, answer *memory.Acceptance, err error) error {
	if err != nil || answer == nil {
		return err
	}
	return r.roles.carrier().Data(ctx, header.Sender, answer.Frame)
}
