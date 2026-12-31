package origin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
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

// BarrierRequest is one BARRIER submission O -> A. The remote client
// carrier uses record.BarrierRequest.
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

// LostBarrierPeer is a BarrierPeer that knows whether to keeps the frame of a barrier that
// ended with its session. One that does not would end the session over it.
type LostBarrierPeer interface {
	KeepsLostBarrier(to record.Launch) bool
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
	// BarrierRefused means A refused the barrier with Code; fsync fails.
	BarrierRefused
	// BarrierBlocked means the origin was gated before A attested the
	// barrier; fsync fails with the gate error.
	BarrierBlocked
)

// ErrBarrierRefused reports a barrier A refused; the error also wraps the
// refusal code.
var ErrBarrierRefused = errors.New("origin: barrier refused")

// BarrierStatus reports one barrier; Barrier names O's synced frame and Code
// is A's refusal code for BarrierRefused.
type BarrierStatus struct {
	State   BarrierState
	Barrier *record.NormalRef
	Code    fsapi.Errno
}

// barrierOp is one admitted BARRIER. It shares the operation identity space
// with ordinary requests, so the frame's Operation names exactly it.
type barrierOp struct {
	id       record.UUID
	scope    BarrierScope
	state    BarrierState
	sent     bool
	frame    []byte
	ref      *record.NormalRef
	code     fsapi.Errno
	finished bool
	why      error // for BarrierBlocked: what gated the origin
	done     chan struct{}
}

func (b *barrierOp) status() BarrierStatus {
	st := BarrierStatus{State: b.state, Code: b.code}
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
// yet submitted are not covered. A stream without room for the frame gives
// ErrFull, and nothing is registered or sent.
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
	leave, err := o.enter()
	if err != nil {
		return BarrierStatus{}, err
	}
	defer leave()
	if b == nil {
		// A holds the closure from the capture until O's frame is durable, so
		// a barrier this stream has no room for must not reach A.
		if err := o.barrierRoom(id); err != nil {
			return BarrierStatus{}, err
		}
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

// barrierRoom asks the stream for the room of a barrier with one cut per volume
// and one source per volume and admitted origin. A's body can still name more,
// and other new work can take the room before it arrives; HandleBarrier then
// returns ErrFull, and the body can be delivered again.
func (o *Origin) barrierRoom(id record.UUID) error {
	if o.admitter() == nil {
		return nil
	}
	a := o.cfg.Authority
	p := record.NormalBarrier{Authority: a, Origin: o.cfg.Stream, Recipient: o.m}
	for _, v := range a.Volumes[:min(len(a.Volumes), 64)] {
		s := record.OriginStream{Cluster: a.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: a.Sequencer.Node, Journal: o.cfg.Stream.Journal}
		slot := record.OrderedSlot{Authority: o.hash, Sequencer: a.Sequencer, Serial: 1}
		p.Cuts = append(p.Cuts, record.NormalCut{Volume: v.Volume, Selected: record.SelectedRef{Slot: slot, Certificate: record.NormalRef{Stream: s, Sequence: 1, Creator: a.Sequencer, Kind: record.NormalSelectionKind}}})
		for _, node := range a.Admitted {
			if len(p.Sources) == 4096 {
				break
			}
			s.Origin = node
			holder := record.Launch{Node: node, Incarnation: o.cfg.Launch.Incarnation}
			p.Sources = append(p.Sources, record.SourceCoverage{Stream: s, Holder: holder, Through: 1, Last: record.NormalRef{Stream: s, Sequence: 1, Creator: holder, Kind: record.NormalResultKind}})
		}
	}
	frame, err := o.encodeAt(o.position(), id, p)
	if err == nil {
		err = o.room(frame)
	}
	if err != nil {
		return unwritten(err)
	}
	return nil
}

// HandleBarrier checks A's captured barrier body and durably records it in
// O's stream. The append syncs O's whole prefix, so every frame O wrote
// before is covered too. The frame and DURABLE then go to M. A redelivered
// body that encodes to the same bytes writes nothing new and resends the
// frame and DURABLE to M, so a lost first send is recoverable.
func (o *Origin) HandleBarrier(ctx context.Context, id record.UUID, body record.NormalBarrier) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	leave, err := o.enter()
	if err != nil {
		return err
	}
	defer leave()
	b := o.barriers[id]
	switch {
	case b == nil:
		return refused("barrier for unknown operation")
	case b.frame != nil:
		return o.redeliver(ctx, b, body)
	case b.state != BarrierSubmitted:
		return refused("barrier body for a finished operation")
	}
	if err := o.checkBarrier(body); err != nil {
		return err
	}
	frame, ref, encErr, err := o.place(ctx, id, body, nil)
	if encErr != nil {
		return unwritten(encErr)
	}
	if err != nil {
		b.finish(BarrierUncertain)
		o.gate(fmt.Errorf("%w: %w: %v", ErrBlocked, ErrUncertain, err))
		return fmt.Errorf("%w: %v", ErrUncertain, err)
	}
	b.frame, b.ref, b.state = frame, &ref, BarrierSynced
	return o.sendBarrier(ctx, b)
}

// redeliver compares a repeated body by its encoding under the synced
// frame's own header, so nil and empty sets are the same body. A match on a
// synced barrier resends the frame and DURABLE to M.
func (o *Origin) redeliver(ctx context.Context, b *barrierOp, body record.NormalBarrier) error {
	rec, err := record.DecodeNormal(b.frame)
	if err != nil {
		return refused("%v", err)
	}
	rec.Payload = body
	again, err := record.EncodeNormal(rec)
	if err != nil || !bytes.Equal(again, b.frame) {
		return refused("second barrier body for operation")
	}
	if b.state != BarrierSynced {
		return nil
	}
	return o.sendBarrier(ctx, b)
}

// sendBarrier sends the synced frame and DURABLE to M.
func (o *Origin) sendBarrier(ctx context.Context, b *barrierOp) error {
	if err := o.cfg.Peer.Data(ctx, o.m, b.frame); err != nil {
		return err
	}
	return o.durable(ctx, *b.ref)
}

// gate records the first gating error and finishes every barrier A has not
// attested yet with BarrierBlocked, so no fsync waits on a gated origin. Any
// other error replaces ErrAway, which Return could lift.
func (o *Origin) gate(err error) {
	if o.blocked == nil || errors.Is(o.blocked, ErrAway) {
		o.block(err)
	} else if o.bars == nil && !errors.Is(err, ErrStopped) {
		o.bars = err // behind a stop, which stays the reason that is told
	}
	for _, b := range o.barriers {
		if !b.finished {
			b.why = err
			b.finish(BarrierBlocked)
		}
	}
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
		if s.Stream == o.cfg.Stream && (s.Holder != o.cfg.Launch || s.Through >= o.position()) {
			return refused("barrier claims coverage of origin frames it does not hold")
		}
	}
	return nil
}

// HandleBarrierDone applies A's answer. With code OK, barrier names the
// attested frame and must be O's own synced frame; nil means A found nothing
// selected before the barrier, which is valid only before any body. A
// nonzero code is A's refusal, valid only before any body and with no frame:
// the barrier ends BarrierRefused and WaitBarrier returns ErrBarrierRefused,
// so a refused fsync never reports success. The caller authenticates the
// session to A.
func (o *Origin) HandleBarrierDone(_ context.Context, id record.UUID, barrier *record.NormalRef, code fsapi.Errno) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	leave, err := o.enter()
	if err != nil {
		return err
	}
	defer leave()
	b := o.barriers[id]
	switch {
	case b == nil:
		return refused("DONE for unknown barrier")
	case code != fsapi.OK:
		if barrier == nil && b.state == BarrierSubmitted {
			b.code = code
			b.finish(BarrierRefused)
			return nil
		}
		if barrier == nil && b.state == BarrierRefused && b.code == code {
			return nil
		}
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

// WaitBarrier blocks until the barrier is done, uncertain, refused or
// blocked. Uncertain returns ErrUncertain, refused ErrBarrierRefused wrapping
// A's code, and blocked the origin's gating error: the first one, except that
// any other replaces ErrAway. It is never nil, also when Return lifted the gate
// or A's answer dropped the barrier since. Cancelling ctx only detaches the waiter.
func (o *Origin) WaitBarrier(ctx context.Context, id record.UUID) (BarrierStatus, error) {
	o.mu.Lock()
	b := o.barriers[id]
	o.mu.Unlock()
	if b == nil {
		return BarrierStatus{}, ErrUnknown
	}
	select {
	case <-b.done:
	case <-o.stopping():
		o.mu.Lock() // a step that had the right ends first
		if !b.finished {
			o.stop(errStop)
		}
		o.mu.Unlock()
	case <-ctx.Done():
		return BarrierStatus{}, ctx.Err()
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	st := b.status()
	switch st.State {
	case BarrierUncertain:
		return st, ErrUncertain
	case BarrierRefused:
		return st, fmt.Errorf("%w: %w", ErrBarrierRefused, st.Code)
	case BarrierBlocked:
		if o.blocked != nil {
			return st, o.blocked
		}
		return st, b.why
	}
	return st, nil
}
