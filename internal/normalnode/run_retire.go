package normalnode

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/storage"
)

// A's view gives up what lies below an agreed start
// (docs/spec/Transactions/15-memory-below-a-start.md). client_retire.go does it below a
// published checkpoint, and with transactions there is none: a start takes its place. All of
// this must hold:
//
//   - A noted that every node of the authority keeps the start, and reads it whole from its
//     own disk, now.
//   - The files that the view had at the start's cut are those of the start, and the start
//     names the operation of each claim that took effect. A difference ends this for good under the authority,
//     and A makes no more starts.
//   - A's answers table has the whole answer of each slot, and the memory role gave up each
//     slot of another origin. B is the memory of A's own ones.
//   - Nobody took the closure from A.
//
// The frames behind the claims need not be read again, as they must be there: no recovery
// asks for one below a start on which all nodes agree.

// belowStart is what one turn takes out of the view.
type belowStart struct {
	place  record.SelectedRef // of the view's version at the start's cut
	digest record.Hash        // of the start
	claims []leavingClaim
}

// retireDue: all agree on a start of hash, and the view may still have something below it. What
// was kept is tried again after a while.
func (s *startRound) retireDue(at keepstore.KeptStart, hash record.Hash, now time.Time) bool {
	return at.Authority == hash && at.Serial > s.retired && s.broken == nil && !now.Before(s.again)
}

// retireBelow is A's: the view gives up what the agreed start at covers.
func (c *CatchUp) retireBelow(ctx context.Context, r *catchUpRound, at keepstore.KeptStart) error {
	s := r.starts
	now := time.Now()
	s.again = now.Add(startRetry)
	cl, err := c.repl.roles.closureFor(at.Authority)
	if err != nil {
		return err
	}
	if cl.trust == nil || cl.runs == nil {
		s.retired = at.Serial
		return nil
	}
	damage, err := c.takeBelow(ctx, cl, at)
	switch {
	case err == nil:
		s.retired, s.keeps = at.Serial, time.Time{}
		s.lack, s.lacks = 0, time.Time{} // there is room now, so a later lack counts anew
		s.stuck.Store(false)
		s.holds.Store(false)
		return damage // of a later slot: the next turn meets it
	case ctx.Err() != nil: // the round ends, and no try of it says more
		return err
	case errors.Is(err, errContradiction):
		s.broken = err
		s.holds.Store(true)
	default: // the next try may do it
		if s.keeps.IsZero() {
			s.keeps = now
		}
		says, room := c.roles.runs.starts.patience()
		if s.holds.Store(now.Sub(s.keeps) >= room); errors.Is(err, errKept) && now.Sub(s.keeps) < says {
			return nil
		}
	}
	return err
}

// takeBelow is one try. damage is what the memory role found wrong with a copy, also if the turn went through.
func (c *CatchUp) takeBelow(ctx context.Context, cl *closure, at keepstore.KeptStart) (damage, err error) {
	start, images, ok, err := c.roles.runs.starts.store.LoadDigest(ctx, at.Digest)
	if err != nil || !ok {
		return nil, errors.Join(fmt.Errorf("normalnode: the start %x, below which A's view may give up its claims, cannot be read here", at.Digest[:4]), err)
	}
	b, err := cl.below(start, images)
	if err != nil {
		return nil, err
	}
	k := start.Checkpoint.Manifest.Cut
	if b == nil {
		return nil, cl.forgetPhases(ctx, k)
	}
	// Right before the turn, as in takeTurn: a slot that the memory role still holds keeps all others.
	damage = cl.releasePublished()
	if err := cl.serial.Sequence(ctx, func(ctx context.Context) error { return cl.giveUpBelow(ctx, b) }); err != nil {
		return damage, errors.Join(err, damage)
	}
	for ref := range cl.framesBelow(b.place.Slot) {
		if !cl.runs.service.Before(ref) { // the check of each later transaction reads the slot before its session's
			cl.frames.Forget(ref)
		}
	}
	return damage, cl.forgetPhases(ctx, k)
}

// forgetPhases lets the engine forget the phase slots before the cut k of a start on which all nodes agree. Before,
// the verifier proves that the view misses no effect up to k, for it cannot walk there any more afterwards.
func (c *closure) forgetPhases(ctx context.Context, k record.SelectedRef) error {
	if err := c.serial.Sequence(ctx, func(ctx context.Context) error {
		shown := c.view.Selected() // the next stage descends from here
		if shown != nil && shown.Slot.Serial >= k.Slot.Serial {
			return nil
		}
		return c.verifier.Reaches(ctx, shown, &k)
	}); err != nil {
		return fmt.Errorf("normalnode: the phases below slot %d stay in memory: %w", k.Slot.Serial, err)
	}
	return c.runs.service.Forget(k.Slot.Serial)
}

// below holds the view against the start. Nil, nil: the view has nothing up to there. It takes no
// lock of A's stream: published claims and the versions that the view keeps never change.
func (c *closure) below(start *origintxn.Start, images []storage.Snapshot) (*belowStart, error) {
	k := start.Checkpoint.Manifest.Cut
	// Asked before the versions: B's last word about a slot can be late, when all disks have it, and so the start too.
	// A start has a transaction only from its RESULT on, which A grants after the view shows it.
	if c.view.Open(k.Slot.Serial) {
		return nil, kept("a slot up to %d is still open in the view", k.Slot.Serial)
	}
	place, ok := c.view.NewestAt(k.Slot.Serial)
	if !ok {
		return nil, nil
	}
	claims, files, ok := c.view.Retirable(place)
	if !ok {
		return nil, kept("the view has an open claim, or no version, at slot %d", place.Slot.Serial)
	}
	if same, err := equalFiles(files, images); err != nil {
		return nil, err
	} else if !same {
		return nil, contradiction("the files after slot %d are not those of start %x", k.Slot.Serial, start.Digest[:4])
	}
	named := record.NewOperations(c.view.NamesObjects())
	for _, i := range start.Checkpoint.Mixed.Identities {
		named.Add(i.Operation)
	}
	b := &belowStart{place: place, digest: start.Digest}
	for _, claim := range claims {
		l := leavingClaim{claim: claim, answer: c.published.complete(claim.Stage.Slot.Serial)}
		switch {
		case !claim.Evidence.NoEffect && !named.Has(claim.Stage.Claim): // a start leaves out what was declined (origintxn.Recovered.used)
			return nil, contradiction("start %x does not name the operation of slot %d", start.Digest[:4], l.slot())
		case l.answer == nil:
			return nil, kept("slot %d has no whole answer", l.slot())
		case l.answer.cut() != claim.Evidence.Selected:
			return nil, contradiction("the answer for slot %d is about another claim than the view's", l.slot())
		}
		l.grant = l.answer.grant.ref()
		b.claims = append(b.claims, l)
	}
	return b, nil
}

// equalFiles compares files apart from their receipts: those of a start have the epoch in which it
// was proven, and the view may have dropped its own (logicalview.Store.raiseFloors).
func equalFiles(a, b []storage.Snapshot) (bool, error) {
	if len(a) != 1 || len(b) != 1 || a[0].Image.NamelessEnd != b[0].Image.NamelessEnd { // a closure has one volume
		return false, nil
	}
	var hashes [2]record.Hash
	for i, s := range []storage.Snapshot{a[0], b[0]} {
		image, err := storage.RaiseReceiptFloor(s.Image, s.Image.Position.Sequence)
		if err != nil {
			return false, err
		}
		if hashes[i], err = baseline.FilesHash(storage.Snapshot{Image: image, Data: s.Data}); err != nil {
			return false, err
		}
	}
	return hashes[0] == hashes[1], nil
}

// giveUpBelow is the turn, as giveUp: inside serial.Sequence, over memory only.
func (c *closure) giveUpBelow(ctx context.Context, b *belowStart) error {
	if c.source.fenced.Load() {
		return kept("the closure was released")
	}
	claims, _, ok := c.view.Retirable(b.place)
	if !ok || !slices.EqualFunc(claims, b.claims, func(c logicalview.Claim, l leavingClaim) bool { return c.Stage.Claim == l.claim.Stage.Claim }) {
		return kept("its claims up to slot %d are not those that were compared", b.place.Slot.Serial)
	}
	turn := retireTurn{cut: b.place, digest: b.digest}
	for _, l := range b.claims {
		if c.published.complete(l.slot()) != l.answer {
			return kept("the answer for slot %d is another one", l.slot())
		}
		if _, held := c.recipient.Holding(l.grant); held {
			return kept("the memory role still holds slot %d", l.slot())
		}
		turn.claims = append(turn.claims, l.claim.Stage.Claim) // also A's own: the start has them on every node
	}
	return c.trust.during(turn, func() error {
		proof := turn.digest[:]
		if err := c.view.MarkBacking(ctx, b.place, false, proof); err != nil {
			return err
		}
		if err := c.view.MarkBacking(ctx, b.place, true, proof); err != nil {
			return err
		}
		return c.view.Retire(ctx, b.place, turn.claims, proof)
	})
}

// roomBelowStarts reports whether a full view of A may expect room from the next start. The Machine
// asks it under A's stream lock. It is false where no start is made, or for long no step to one went well,
// as with a B that does not answer.
func (r *Replication) roomBelowStarts(hash record.Hash) bool {
	starts := r.roles.cfg.runs.starts
	if starts == nil {
		return false
	}
	s := starts.round.Load()
	return s != nil && s.hash == hash && !s.stuck.Load() && !s.holds.Load()
}

// lastSlot is RunGateConfig.StopAt, asked under the same lock.
func (r *Replication) lastSlot(hash record.Hash) uint64 {
	starts := r.roles.cfg.runs.starts
	if starts == nil {
		return 0
	}
	s := starts.round.Load()
	if s == nil || s.hash != hash {
		return 0
	}
	return s.stopAt.Load()
}

// beyondStart are those of frames, all of one stream, that a memory role may not forget by the start which
// all nodes keep: all but the ones below its cut that a trim took. Nobody can compare those with what the role
// holds, but no recovery reads below that start. One that is there still is read, as it may be another one.
func (c *CatchUp) beyondStart(r *catchUpRound, frames []record.NormalRef) []record.NormalRef {
	if len(frames) == 0 || c.roles.runs == nil || c.roles.runs.starts == nil || r.receiver == nil {
		return frames
	}
	stream := frames[0].Stream
	at, ok := c.roles.runs.starts.store.Agreed()
	last := at.At(stream)
	if !ok || at.Authority != r.starts.hash || last == nil {
		return frames
	}
	src, err := r.receiver.Copy(stream)
	if err != nil {
		return frames
	}
	_, low := inventoryOf(stream, src)
	return withoutTrimmed(frames, *last, low)
}

// withoutTrimmed takes out the frames below both the one at a start's cut and low, where the copy begins. One that
// is missing behind the cut is a loss, whatever took it.
func withoutTrimmed(frames []record.NormalRef, cut record.NormalRef, low uint64) []record.NormalRef {
	return slices.DeleteFunc(slices.Clone(frames), func(f record.NormalRef) bool {
		return f.Stream == cut.Stream && f.Sequence < low && f.Sequence < cut.Sequence
	})
}
