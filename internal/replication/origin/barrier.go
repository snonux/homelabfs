package origin

import (
	"context"
	"fmt"
	"reflect"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// BarrierScope names the syscall a BARRIER serves. Every scope is served by
// A's conservative closure-wide cut (Durability.md), so it only labels the
// request.
type BarrierScope uint8

const (
	FileSync      BarrierScope = iota + 1 // fsync(file), O_SYNC
	DataSync                              // fdatasync(file), O_DSYNC
	DirectorySync                         // fsync(directory)
	VolumeSync                            // conservative volume barrier
)

// BarrierRequest is one BARRIER submission O -> A. Its wire schema is not
// specified yet (Replication-protocol.md, "Out of scope here").
type BarrierRequest struct {
	Operation record.UUID
	Origin    record.OriginStream
	Scope     BarrierScope
}

// BarrierPeer carries BARRIER submissions. A Peer that does not also
// implement it leaves barriers unsupported.
type BarrierPeer interface {
	Barrier(ctx context.Context, to record.Launch, req BarrierRequest) error
}

// BarrierState is one barrier's origin-side phase.
type BarrierState uint8

const (
	// BarrierSubmitted means BARRIER was issued and no body was synced.
	BarrierSubmitted BarrierState = iota + 1
	// BarrierSynced means the NormalBarrier frame is durable on O.
	BarrierSynced
	// BarrierDone means A attested the barrier (or found it empty).
	BarrierDone
	// BarrierUncertain means the barrier sync failed; recovery resolves it.
	BarrierUncertain
)

// BarrierStatus reports one barrier; Barrier names O's synced frame.
type BarrierStatus struct {
	State   BarrierState
	Barrier *record.NormalRef
}

// barrierOp is one admitted BARRIER. It shares the operation identity space
// with ordinary requests, so the frame's Operation names exactly it.
type barrierOp struct {
	id       record.UUID
	scope    BarrierScope
	state    BarrierState
	sent     bool
	body     *record.NormalBarrier
	ref      *record.NormalRef
	finished bool
	done     chan struct{}
}

func (b *barrierOp) status() BarrierStatus {
	st := BarrierStatus{State: b.state}
	if b.ref != nil {
		r := *b.ref
		st.Barrier = &r
	}
	return st
}

func (b *barrierOp) finish(state BarrierState) {
	b.state = state
	if !b.finished {
		b.finished = true
		close(b.done)
	}
}

// SubmitBarrier admits a BARRIER for fsync, fdatasync or directory fsync and
// sends it to A. A retry of the same ID returns the existing status. The
// barrier covers what A ordered before it across all origins; requests not
// yet submitted are not covered.
func (o *Origin) SubmitBarrier(ctx context.Context, id record.UUID, scope BarrierScope) (BarrierStatus, error) {
	peer, ok := o.cfg.Peer.(BarrierPeer)
	if !ok || scope < FileSync || scope > VolumeSync || !id.Valid() {
		return BarrierStatus{}, refused("barrier unsupported or malformed")
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if _, ok := o.ops[id]; ok {
		return BarrierStatus{}, ErrIDConflict
	}
	b := o.barriers[id]
	if b != nil && b.scope != scope {
		return BarrierStatus{}, ErrIDConflict
	}
	if b != nil && b.sent {
		return b.status(), nil
	}
	if o.blocked != nil {
		return BarrierStatus{}, o.blocked
	}
	if b == nil {
		b = &barrierOp{id: id, scope: scope, state: BarrierSubmitted, done: make(chan struct{})}
		if o.barriers == nil {
			o.barriers = map[record.UUID]*barrierOp{}
		}
		o.barriers[id] = b
	}
	if err := peer.Barrier(ctx, o.cfg.Authority.Sequencer, BarrierRequest{Operation: id, Origin: o.cfg.Stream, Scope: scope}); err != nil {
		return b.status(), err
	}
	b.sent = true
	return b.status(), nil
}

// HandleBarrier checks A's captured barrier body and durably records it in
// O's stream. The append syncs O's whole prefix, so every frame O wrote
// before is covered too. The frame and DURABLE then go to M. A redelivered
// identical body writes nothing new.
func (o *Origin) HandleBarrier(ctx context.Context, id record.UUID, body record.NormalBarrier) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.blocked != nil {
		return o.blocked
	}
	b := o.barriers[id]
	switch {
	case b == nil:
		return refused("barrier for unknown operation")
	case b.body != nil && reflect.DeepEqual(*b.body, body):
		return nil
	case b.state != BarrierSubmitted:
		return refused("second barrier body for operation")
	}
	if err := o.checkBarrier(body); err != nil {
		return err
	}
	frame, err := record.EncodeNormal(record.NormalRecord{Stream: o.cfg.Stream, Sequence: o.next, Operation: id, Creator: o.cfg.Launch, Observed: o.cfg.Now(), Payload: body})
	if err != nil {
		return refused("%v", err)
	}
	ref, err := o.cfg.Source.Append(ctx, frame)
	if err == nil && ref.Sequence != o.next {
		err = fmt.Errorf("source returned sequence %d, want %d", ref.Sequence, o.next)
	}
	if err != nil {
		b.finish(BarrierUncertain)
		o.blocked = fmt.Errorf("%w: %w: %v", ErrBlocked, ErrUncertain, err)
		return fmt.Errorf("%w: %v", ErrUncertain, err)
	}
	o.next++
	b.body, b.ref, b.state = &body, &ref, BarrierSynced
	if err := o.cfg.Peer.Data(ctx, o.m, frame); err != nil {
		return err
	}
	return o.durable(ctx, ref)
}

// checkBarrier is O's independent check of A's body: installed authority,
// its own stream and M, cuts issued by the installed sequencer, and any
// coverage of O's own stream held by O for frames O has written.
func (o *Origin) checkBarrier(b record.NormalBarrier) error {
	a := o.cfg.Authority
	h, err := record.NormalAuthorityHash(b.Authority)
	switch {
	case err != nil || h != o.hash:
		return refused("barrier authority is not the installed authority")
	case b.Origin != o.cfg.Stream || b.Recipient != o.m:
		return refused("barrier origin/recipient binding")
	case len(b.Cuts) == 0:
		return refused("barrier without a selected cut")
	}
	for _, c := range b.Cuts {
		if c.Selected.Slot.Authority != o.hash || c.Selected.Slot.Sequencer != a.Sequencer || !slices.ContainsFunc(a.Volumes, func(v record.NormalVolume) bool { return v.Volume == c.Volume }) {
			return refused("barrier cut not issued by the installed sequencer")
		}
	}
	for _, s := range b.Sources {
		if s.Stream == o.cfg.Stream && (s.Holder != o.cfg.Launch || s.Through >= o.next) {
			return refused("barrier claims coverage of origin frames it does not hold")
		}
	}
	return nil
}

// HandleBarrierDone completes the barrier on A's DONE. barrier names the
// attested frame and must be O's own synced frame; nil means A found nothing
// selected before the barrier, which is valid only before any body.
// The caller authenticates the session to A.
func (o *Origin) HandleBarrierDone(_ context.Context, id record.UUID, barrier *record.NormalRef) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.blocked != nil {
		return o.blocked
	}
	b := o.barriers[id]
	switch {
	case b == nil:
		return refused("DONE for unknown barrier")
	case b.state == BarrierDone && (barrier == nil) == (b.ref == nil) && (barrier == nil || *barrier == *b.ref):
		return nil
	case barrier == nil && b.state == BarrierSubmitted:
		b.finish(BarrierDone)
		return nil
	case barrier != nil && b.state == BarrierSynced && *barrier == *b.ref:
		b.finish(BarrierDone)
		return nil
	}
	return refused("DONE does not name this origin's synced barrier")
}

// BarrierStatus reports one barrier's state.
func (o *Origin) BarrierStatus(id record.UUID) (BarrierStatus, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	b := o.barriers[id]
	if b == nil {
		return BarrierStatus{}, false
	}
	return b.status(), true
}

// WaitBarrier blocks until the barrier is done or uncertain. Cancelling ctx
// only detaches the waiter.
func (o *Origin) WaitBarrier(ctx context.Context, id record.UUID) (BarrierStatus, error) {
	o.mu.Lock()
	b := o.barriers[id]
	o.mu.Unlock()
	if b == nil {
		return BarrierStatus{}, ErrUnknown
	}
	select {
	case <-b.done:
	case <-ctx.Done():
		return BarrierStatus{}, ctx.Err()
	}
	st, _ := o.BarrierStatus(id)
	if st.State == BarrierUncertain {
		return st, ErrUncertain
	}
	return st, nil
}
