package normalnode

import (
	"bytes"
	"context"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// How A ends what the earlier launch of a restarted origin left open
// (docs/design/Lab-mount.md, "Node C comes back"). All of it happens on the connection of
// the restart, behind A's durable seal and before the successor may open a session: it
// never commits a write, it only ends the one that is open. No failure here is repaired;
// the slot then stays open, and A serves nobody.

// allowOpen lets old leave one write or one sync open, whose last frames are tail.
func (x *serialExclusion) allowOpen(tail [][]byte) {
	x.unfinished = true
	x.returned, tail = takeReturned(tail)
	for _, raw := range tail {
		x.tail = append(x.tail, bytes.Clone(raw))
	}
}

// finishLeft drops the sync and carries the write as far as the frames of old and the
// successor's go: its DECLINE, before that its fragment if the disk of old had nothing of
// the write (Takeover part 2, stage-then-DECLINE). It returns A's certificate if the successor still has to write
// the result. The caller is inside Sequence, and has installed seal.
func (c *closure) finishLeft(ctx context.Context, seal record.LifetimeSeal, r recovery.Report, added [][]byte) ([]byte, error) {
	c.machine.EndRevokedBarriers(seal.Old)
	if c.syncRoute != nil {
		c.syncRoute.clear()
	}
	for ref, raw := range r.Frames { // it stays in old's journal, and A needs all of that at the next return
		if _, held := c.frames.Frame(ref); !held && ref.Kind == record.NormalBarrierKind {
			if err := c.frames.Retain(ref, raw); err != nil {
				return nil, err
			}
		}
	}
	left, ok := c.machine.LeftBy(seal.Old)
	if !ok || left.Barrier || left.Grant == nil && (len(seal.Unresolved) != 0 || len(added) != 0) {
		return nil, ErrNotReady
	}
	if left.Grant == nil {
		return nil, nil
	}
	grant, err := record.NormalReference(left.Grant)
	if err != nil {
		return nil, err
	}
	a, ok := record.AdoptionOf(seal, left.Grant)
	if !ok || a.Declines() != (len(added) != 0) {
		return nil, ErrNotReady
	}
	var frames [][]byte
	for _, refs := range [][]record.NormalRef{r.Payload.Fragments, r.Payload.Choices, r.Payload.Results} {
		for _, ref := range refs {
			if raw := r.Frames[ref]; ofGrant(raw, grant) {
				frames = append(frames, raw)
			}
		}
	}
	behind, unstaged := r.Ref, len(frames) == 0
	if unstaged {
		if a, ok = a.Unstaged(); !ok || len(added) != 2 {
			return nil, ErrNotReady
		}
		if behind, err = record.NormalReference(added[0]); err != nil {
			return nil, err
		}
		if behind.Creator != seal.Successor || behind.Stream != r.Ref.Stream || behind.Sequence != r.Ref.Sequence+1 {
			return nil, ErrNotReady
		}
		frames, added = added[:1], added[1:]
	}
	var decline []byte
	if len(added) == 1 {
		decline = added[0]
	}
	w, ok := record.OpenWriteOf(frames)
	if !ok || len(added) > 1 || w.GrantRef != grant || decline != nil && (w.Choice != nil || !isDecline(w, decline, behind, seal.Successor)) {
		return nil, ErrNotReady
	}
	if err := c.machine.Adopt(seal.Old, a); err != nil {
		return nil, err
	}
	if unstaged {
		c.forgetUnsaved(grant, seal.Old)
	}
	c.recipient.Adopt(a)
	c.verifier.Adopt(a)
	c.view.Adopt(a)
	if err := c.endWrite(ctx, w, decline, left.Selected); err != nil {
		return nil, err
	}
	return c.machine.Adopted()
}

// forgetUnsaved drops the fragment that old sent for grant and never saved. The caller has
// installed the seal, which says so, and the memory role takes the successor's instead.
func (c *closure) forgetUnsaved(grant record.NormalRef, old record.Launch) {
	for _, ref := range c.frames.Refs() {
		if raw, ok := c.frames.Frame(ref); ok && ref.Kind == record.NormalFragmentKind && ref.Creator == old && ofGrant(raw, grant) {
			c.frames.Forget(ref)
		}
	}
}

// ofGrant reports whether raw, a frame of an origin, belongs to grant.
func ofGrant(raw []byte, grant record.NormalRef) bool {
	f, err := record.DecodeNormal(raw)
	if err != nil {
		return false
	}
	switch p := f.Payload.(type) {
	case record.OriginFragment:
		ref, err := record.NormalReference(p.GrantBytes)
		return err == nil && ref == grant
	case record.OriginChoice:
		return p.Grant == grant
	case record.NormalResult:
		return p.Grant == grant
	}
	return false
}

// isDecline reports whether raw is the DECLINE that successor wrote for w right behind
// its report, or behind its own fragment. The memory role checks the rest.
func isDecline(w record.OpenWrite, raw []byte, behind record.NormalRef, successor record.Launch) bool {
	ref, err := record.NormalReference(raw)
	if err != nil {
		return false
	}
	f, err := record.DecodeNormal(raw)
	p, ok := f.Payload.(record.OriginChoice)
	fragment, ferr := record.NormalReference(w.Fragment)
	return err == nil && ok && ferr == nil && p.Choice == 2 && len(p.Fragment) == 1 && p.Fragment[0] == fragment &&
		ref.Creator == successor && ref.Stream == behind.Stream && ref.Sequence == behind.Sequence+1
}

// endWrite feeds A's memory role and its Machine as the origin's messages would have.
func (c *closure) endWrite(ctx context.Context, w record.OpenWrite, decline []byte, selected bool) error {
	for _, raw := range [][]byte{w.Fragment, w.Choice, w.Result, decline} {
		if raw == nil {
			continue
		}
		ref, err := record.NormalReference(raw)
		if err != nil {
			return err
		}
		if err := c.frames.Retain(ref, raw); err != nil {
			return err
		}
	}
	choice := w.Choice
	if choice == nil {
		choice = decline
	}
	if choice == nil {
		return ErrNotReady
	}
	if !selected {
		if err := c.step(ctx, func() (memory.Acceptance, error) { return c.recipient.Prepare(memory.Prepare{Fragment: w.Fragment}) }, nil); err != nil {
			return err
		}
		d, sources, err := spoken(choice)
		if err != nil {
			return err
		}
		if err := c.step(ctx, func() (memory.Acceptance, error) {
			return c.recipient.Choose(memory.Choice{Grant: w.GrantRef, Choice: choice, Durable: d})
		}, func(accepted record.NormalRef) error {
			return c.machine.Choose(ctx, sequencer.Choice{Grant: w.GrantRef, Choice: d.Last, Acceptance: accepted, Sources: sources})
		}); err != nil {
			return err
		}
	}
	if w.Result == nil {
		return nil
	}
	return c.endResult(ctx, w.Result)
}

// endResult publishes the slot with the origin's durable result.
func (c *closure) endResult(ctx context.Context, raw []byte) error {
	d, sources, err := spoken(raw)
	if err != nil {
		return err
	}
	f, err := record.DecodeNormal(raw)
	if err != nil {
		return err
	}
	p, ok := f.Payload.(record.NormalResult)
	if !ok {
		return ErrNotReady
	}
	selection, ok := c.frames.Frame(p.Selected.Certificate)
	if !ok {
		return ErrNotReady
	}
	return c.step(ctx, func() (memory.Acceptance, error) {
		return c.recipient.Result(memory.Result{Grant: p.Grant, Result: raw, Selection: selection, Durable: d})
	}, func(accepted record.NormalRef) error {
		return c.machine.Protect(ctx, sequencer.Protected{Result: raw, ResultAccept: accepted, Sources: sources})
	})
}

// spoken is the DURABLE of raw's creator for it. The report or the readback on the same
// connection has proved it.
func spoken(raw []byte) (record.Durable, []record.SourceCoverage, error) {
	ref, err := record.NormalReference(raw)
	d := record.Durable{Stream: ref.Stream, Through: ref.Sequence, Last: ref}
	return d, []record.SourceCoverage{{Stream: ref.Stream, Holder: ref.Creator, Through: ref.Sequence, Last: ref}}, err
}

// step is accept without a session: one step of the memory role, its acceptance on A's
// stream unless it is there, and the Machine's step.
func (c *closure) step(ctx context.Context, step func() (memory.Acceptance, error), next func(record.NormalRef) error) error {
	a, err := step()
	if err != nil {
		return err
	}
	if _, held := c.frames.Frame(a.Ref); !held {
		if err := c.serial.Ledger().Install(ctx, a.Ref, a.Frame); err != nil {
			return err
		}
		if err := c.frames.Retain(a.Ref, a.Frame); err != nil {
			return err
		}
	}
	if next == nil {
		return nil
	}
	return next(a.Ref)
}

// Certificate is A's certificate for the choice of the open write, after Activate. With
// it the successor writes the result, and Finish takes that. nil: nothing is open.
func (t *RestartSeal) Certificate() []byte { return bytes.Clone(t.certificate) }

// Finish publishes the open write with the successor's durable result, right behind its
// report or its DECLINE, and only then admits the successor.
func (t *RestartSeal) Finish(ctx context.Context, raw []byte) error {
	r := t.sessions.Node.repl
	ctx, release, err := r.lease.take(ctx)
	if err != nil {
		return err
	}
	defer release()
	if err := t.finish(ctx, raw); err != nil {
		return err
	}
	return t.admitSuccessor(ctx, t.exclusion.successor)
}

// finish runs under the authority lease.
func (t *RestartSeal) finish(ctx context.Context, raw []byte) error {
	ref, err := record.NormalReference(raw)
	if err != nil {
		return err
	}
	if t.certificate == nil || t.exclusion == nil || t.adopted == nil || ref.Creator != t.exclusion.successor || ref.Stream != t.report.Stream ||
		ref.Sequence != t.last.Sequence+1 || ref.Kind != record.NormalResultKind {
		return ErrNotReady
	}
	r, cl := t.sessions.Node.repl, t.adopted
	if now, err := r.roles.closureFor(t.prior.hash); err != nil || now != cl {
		return ErrNotReady
	}
	return cl.serial.Sequence(ctx, func(ctx context.Context) error {
		if ctx.Err() != nil || r.exclusion(ref.Stream.Origin) != t.prior || cl.source.fenced.Load() {
			return ErrNotReady
		}
		if err := cl.frames.Retain(ref, raw); err != nil {
			return err
		}
		if err := cl.endResult(ctx, raw); err != nil {
			return err
		}
		if err := cl.completed(t); err != nil {
			return err
		}
		t.certificate = nil
		return nil
	})
}
