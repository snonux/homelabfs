package normalnode

// A snapshot set from the producer beside clients (task cb5; docs/spec/Checkpoints-W3-producer.md, "A set beside clients").
// A takeover needs that producer, as only it brings the permanent ledger. So the barrier captures with it, too.

import (
	"context"
	"errors"

	ckpt "git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
)

// setCapture publishes a checkpoint of the newest slot for the barrier that holds the gate, and proves it. The caller holds the authority
// lease. No claim leaves the view here: the next turn of the loop, behind the release, retires.
func (p *checkpointer) setCapture(ctx context.Context, a record.NormalAuthority, hash record.Hash, generation uint64) (out barrier.Capture, err error) {
	if a.Sequencer != p.r.local {
		return out, ErrSnapshotAuthority
	}
	cl, err := p.r.roles.closureFor(hash)
	if err != nil {
		return out, err
	}
	if p.contradiction != nil {
		return out, p.contradiction
	}
	p.owes.Store(true)
	p.back = freshRead{}
	p.decoded.Pass()
	defer p.decoded.Hold(nil)
	if p.store != nil {
		p.store.NextPass()
	}
	release, err := p.reservePass(a, cl)
	if err != nil {
		return out, err
	}
	defer release()
	e, err := p.gather(ctx, a, generation)
	if err != nil {
		return out, err
	}
	cut, err := p.awaitCut(ctx, a, cl)
	if err != nil {
		return out, err
	}
	if !p.r.snapshot.held(holdBarrier) { // asked behind the cut: it was closed all the time, as only the barrier opens it
		return out, errors.New("normalnode: the gate opened before the cut of the set was taken")
	}
	if e.current != nil && e.current.Manifest.Cut == cut.Cut {
		return p.currentAgain(ctx, a, cl, e)
	}
	if err := p.askRoom(ctx, 0); err != nil {
		return out, err
	}
	out, err = barrier.ClosureCapturer{Publish: e.Publish, View: func(ctx context.Context, _ record.UUID) (ckpt.View, ckpt.Meta, error) {
		return e.captureBeside(ctx, cut)
	}}.Capture(ctx, a.Closure)
	if err == nil {
		err = p.prove(ctx, a, e.store)
	}
	if err != nil {
		return barrier.Capture{}, err
	}
	p.diskWorks()
	return out, nil
}

// diskWorks takes back the failure of an earlier pass: a view that gets full before the next one may wait for it.
func (p *checkpointer) diskWorks() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.obs.Err = nil
}

// currentAgain gives the barrier the current checkpoint, which has every slot already: no second one can name the same slots. It is read
// back whole for it, and healed if it is damaged.
func (p *checkpointer) currentAgain(ctx context.Context, a record.NormalAuthority, cl *closure, e *checkpointEvidence) (barrier.Capture, error) {
	err := p.prove(ctx, a, e.store)
	if err != nil {
		err = p.heal(ctx, a, cl, e.store, err)
	}
	if err = errors.Join(err, p.r.SnapshotCurrent(e.generation)); err != nil {
		return barrier.Capture{}, err
	}
	return barrier.FromCheckpoint(e.current.Manifest)
}
