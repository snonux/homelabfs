package memory

import (
	"bytes"
	"cmp"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// BarrierRetain is a protected BARRIER as M receives it: O's exact synced
// NormalBarrier frame and O's durable assertion, which M checks structurally
// only (the caller's session authenticates it).
type BarrierRetain struct {
	Barrier []byte
	Durable record.Durable
}

// BarrierReceipt attests that M owns a copy of O's barrier frame. normal3
// has no MemoryAcceptance phase for a barrier (an acceptance names a grant),
// so the receipt is a session fact for A, not a frame in M's stream.
type BarrierReceipt struct {
	Barrier        record.NormalRef
	Recipient      record.Launch
	DurableThrough uint64
}

// barrierHolding is M's owned copy of one barrier frame and its lease.
type barrierHolding struct {
	frame   []byte
	origin  record.OriginStream
	receipt BarrierReceipt
	lease   *admission.Lease
}

// RetainBarrier verifies O's barrier against the installed authority, M's
// role and its retained order, reserves Memory-pool credits, owns a copy and
// returns the receipt. A redelivered identical frame returns the original
// receipt without a second charge.
func (r *Recipient) RetainBarrier(in BarrierRetain) (BarrierReceipt, error) {
	rec, ref, err := decode(in.Barrier)
	if err != nil {
		return BarrierReceipt{}, err
	}
	b, ok := rec.Payload.(record.NormalBarrier)
	if !ok || rec.Stream != b.Origin || rec.Creator.Node != b.Origin.Origin {
		return BarrierReceipt{}, fmt.Errorf("%w: not a barrier written by its origin", ErrInvalid)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if held := r.barriers[ref]; held != nil {
		return held.receipt, nil // equal refs name equal bytes
	}
	if err := r.checkBarrier(rec, b); err != nil {
		return BarrierReceipt{}, err
	}
	if err := checkDurable(in.Durable, b.Origin, ref); err != nil {
		return BarrierReceipt{}, err
	}
	lease, err := r.reserveBarrier(b.Origin, rec.Creator, ref, uint64(len(in.Barrier)))
	if err != nil {
		return BarrierReceipt{}, err
	}
	receipt := BarrierReceipt{Barrier: ref, Recipient: r.cfg.Self, DurableThrough: in.Durable.Through}
	if r.barriers == nil {
		r.barriers = map[record.NormalRef]*barrierHolding{}
	}
	r.barriers[ref] = &barrierHolding{frame: bytes.Clone(in.Barrier), origin: b.Origin, receipt: receipt, lease: lease}
	return receipt, nil
}

// checkBarrier requires the installed authority, Self as the distinct M the
// origin's writes use, cuts issued by the installed sequencer no older than
// the slot M last retained, and no slot pending at M: A issues a barrier
// only when its queue holds no outstanding slot.
func (r *Recipient) checkBarrier(rec record.NormalRecord, b record.NormalBarrier) error {
	installed := r.cfg.Authority
	if h, err := record.NormalAuthorityHash(b.Authority); err != nil || h != r.authority {
		return ErrAuthority
	}
	want := installed.Sequencer
	if b.Origin.Origin == installed.Sequencer.Node {
		want = installed.OwnerPartner
	}
	if b.Recipient != r.cfg.Self || r.cfg.Self != want || rec.Creator.Node == r.cfg.Self.Node {
		return ErrRole
	}
	for _, c := range b.Cuts {
		if c.Selected.Slot.Authority != r.authority || c.Selected.Slot.Sequencer != installed.Sequencer {
			return ErrAuthority
		}
		if r.last != nil && c.Selected.Slot.Serial < r.last.Slot.Serial {
			return ErrOrder
		}
	}
	if r.pending != nil || r.handedOff != nil {
		return ErrState
	}
	if r.cfg.OneOrder != nil {
		return r.cfg.OneOrder.barrier(b.Cuts)
	}
	return nil
}

func barrierObligation(ref record.NormalRef) string {
	return "b/" + hex.EncodeToString(ref.SHA256[:])
}

// reserveBarrier charges and accepts the barrier's owned bytes.
func (r *Recipient) reserveBarrier(origin record.OriginStream, creator record.Launch, ref record.NormalRef, owned uint64) (*admission.Lease, error) {
	lease, err := r.budget.Reserve(admission.Request{
		Peer:   hex.EncodeToString(creator.Node[:]),
		Volume: hex.EncodeToString(origin.Volume[:]),
		Class:  admission.Memory,
		Cost:   admission.Resources{Bytes: owned, Operations: 1, OwnerRAM: owned},
	})
	if err != nil {
		if errors.Is(err, admission.ErrCapacity) {
			return nil, fmt.Errorf("%w: %w", ErrCapacity, err)
		}
		return nil, err
	}
	if err := lease.Accept(barrierObligation(ref)); err != nil {
		_ = lease.Release()
		return nil, err
	}
	return lease, nil
}

// Barrier returns M's owned copy of a retained barrier frame.
func (r *Recipient) Barrier(ref record.NormalRef) ([]byte, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.barriers[ref]
	if h == nil {
		return nil, false
	}
	return bytes.Clone(h.frame), true
}

// HeldBarriers lists the barriers that M retains, which ReleaseBarrier may be asked for,
// by their sequence. An authority of a mount has one stream with barriers.
func (r *Recipient) HeldBarriers() []record.NormalRef {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := slices.Collect(maps.Keys(r.barriers))
	slices.SortFunc(out, func(a, b record.NormalRef) int { return cmp.Compare(a.Sequence, b.Sequence) })
	return out
}

// ReleaseBarrier retires a retained barrier on verified equivalent durable
// coverage of O's stream through the barrier frame, held by an admitted node
// other than O. The verifier sees Coverage with Grant naming the barrier, the
// barrier as its one frame and a zero Slot. Reply, disconnect and timeout never
// release it. The verifier may read a disk, so nobody waits for it here: M goes
// on, as in Release.
func (r *Recipient) ReleaseBarrier(ref record.NormalRef, c record.SourceCoverage) error {
	r.mu.Lock()
	h := r.barriers[ref]
	r.mu.Unlock()
	if h == nil {
		return ErrState
	}
	if err := r.checkBarrierCoverage(h, ref, c); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.barriers[ref] != h {
		return ErrState // released meanwhile
	}
	key := barrierObligation(ref)
	evidence := fmt.Sprintf("coverage:%s:%d", hex.EncodeToString(c.Holder.Node[:]), c.Through)
	r.gate.permit(key, evidence)
	defer r.gate.revoke(key)
	if err := h.lease.ReleaseAccepted(evidence); err != nil {
		return err
	}
	delete(r.barriers, ref)
	return nil
}

// checkBarrierCoverage needs a retained barrier; r.mu is not held. A holding never changes.
func (r *Recipient) checkBarrierCoverage(h *barrierHolding, ref record.NormalRef, c record.SourceCoverage) error {
	tail := c.Last.Stream == c.Stream && c.Last.Sequence == c.Through && (c.Through > ref.Sequence || c.Last == ref)
	if c.Stream != h.origin || !tail || c.Through < ref.Sequence || c.Holder.Node == h.origin.Origin || !slices.Contains(r.cfg.Authority.Admitted, c.Holder.Node) {
		return fmt.Errorf("%w: coverage does not span the barrier on another holder", ErrCoverage)
	}
	if r.cfg.Coverage == nil {
		return fmt.Errorf("%w: no coverage verifier configured", ErrCoverage)
	}
	if err := r.cfg.Coverage.VerifyCoverage(Coverage{Grant: ref, Source: c, Frames: []record.NormalRef{ref}}); err != nil {
		return fmt.Errorf("%w: %w", ErrCoverage, err)
	}
	return nil
}
