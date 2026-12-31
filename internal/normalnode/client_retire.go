package normalnode

// A's view gives claims up (task 9d5, slice 6c5d; docs/design/Core-client-retirement.md,
// "The view retires"; ClientOptions.Retirement, off by default). A claim is the proof of a
// slot with its result. The view has room for few of them, and without this it takes no
// write any more once it is full.
//
// Nothing goes that a published checkpoint D, with cut K, does not hold on this node's
// disk. The last step of a pass of the checkpoint producer takes every claim up to K out
// of the view, or none (Z1). All of this must hold:
//
//   - D was read back whole from the disk in this very pass (prove), and is still the
//     current checkpoint of a store that is certain about it. What was damaged was healed
//     before that, never after: a claim that is gone heals nothing.
//   - Each claim, whole and not only its digest, and the files at K are those that D has.
//   - The frames behind each claim were read from A's disk in this pass: the origin's
//     fragment, choice and result in A's copy, and A's grant, acceptances and selection in
//     its own stream.
//   - A's answers table has the whole answer of each slot, and the memory role gave the
//     slot up, which it does only over A's copy (client_release.go).
//   - Nobody took the closure from A.
//
// The last step looks at memory only, under A's stream lock. What does not hold yet is
// asked again in the next pass. A difference is not: then the producer ends for good.
//
// After the turn A's FrameStore forgets the frames of the slots below K (6c5e), but only
// those that this very pass read from A's disk. The frames of K stay until a later K.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

var (
	errContradiction = errors.New("normalnode: A's view and the checkpoint on its disk contradict each other; this A publishes and retires nothing any more")
	// errKept is why a turn took nothing. The next pass tries again.
	errKept = errors.New("normalnode: the view keeps its claims")
)

func kept(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{errKept}, args...)...)
}

func contradiction(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{errContradiction}, args...)...)
}

// freshRead is the current checkpoint as prove read it from the disk in this pass. The zero
// value, at the start of each pass, is none.
type freshRead struct {
	digest record.Hash
	cut    record.SelectedRef
	ranges []baseline.Range
	files  record.Hash
}

func newFreshRead(c closurestore.Checkpoint, b baseline.Baseline) (freshRead, error) {
	files, err := baseline.FilesHash(b.Snapshot)
	return freshRead{digest: c.Digest, cut: c.Manifest.Cut, ranges: b.Ranges, files: files}, err
}

// retirement is what a pass wants to take out of the view, made before the streams are read.
type retirement struct {
	cl     *closure
	cut    record.SelectedRef
	claims []leavingClaim
	frames map[record.NormalRef]bool // behind all of them; true once read in this pass
	early  error                     // a claim that cannot go yet, or never
	// old are the frames that A's FrameStore has of slots below cut, true once read in this
	// pass. Also of slots that were retired before, and also frames that no claim names.
	// The turn does not depend on them: one that is not read just stays.
	old map[record.NormalRef]bool
	// floor is where node C's return may start once these claims are gone, or nil.
	floor *nextFloor
}

type leavingClaim struct {
	claim     logicalview.Claim // shared with the view
	answer    *answer
	grant     record.NormalRef
	fragments []record.NormalRef
}

func (l leavingClaim) slot() uint64 { return l.claim.Stage.Slot.Serial }

// leaving returns the retirement through cut, or nil if there is none: without the key, if
// no claim up to cut is left, or if the view does not keep cut's version any more. From here
// on the producer keeps the hashes of these claims when it decodes them.
func (p *checkpointer) leaving(cl *closure, cut record.SelectedRef) *retirement {
	if !p.ranged() || cl.trust == nil {
		return nil
	}
	claims, _, ok := cl.view.Retirable(cut)
	held := map[uint64]bool{}
	for _, c := range claims {
		held[c.Stage.Slot.Serial] = true
	}
	p.decoded.Hold(held)
	if !ok || len(claims) == 0 {
		return nil
	}
	r := &retirement{cl: cl, cut: cut, frames: map[record.NormalRef]bool{}}
	for _, c := range claims {
		l, frames, err := cl.behind(c)
		if err != nil && r.early == nil {
			r.early = err
		}
		for _, ref := range frames {
			r.frames[ref] = false
		}
		r.claims = append(r.claims, l)
	}
	r.floor = cl.floorAt(r, r.claims[len(r.claims)-1].fragments)
	return r
}

// behind returns c with A's answer for its slot, and the names of all frames that the slot
// left on A's disk. The answer must be about this very claim.
func (c *closure) behind(claim logicalview.Claim) (l leavingClaim, frames []record.NormalRef, err error) {
	l = leavingClaim{claim: claim, answer: c.published.complete(claim.Stage.Slot.Serial)}
	if l.answer == nil {
		return l, nil, kept("slot %d has no whole answer", l.slot())
	}
	certificate, err := record.DecodeNormal(claim.Evidence.Proof)
	if err != nil {
		return l, nil, err
	}
	selection, ok := certificate.Payload.(record.SlotSelection)
	result, err := record.NormalReference(claim.Evidence.Result)
	if err != nil {
		return l, nil, err
	}
	a := l.answer
	if !ok || a.cut() != claim.Evidence.Selected || a.grant.ref() != selection.Grant || a.result.ref() != result {
		return l, nil, contradiction("the answer for slot %d is about another claim than the view's", l.slot())
	}
	l.grant = selection.Grant
	raw, _ := c.frames.Frame(selection.Choice)
	made, err := record.DecodeNormal(raw)
	choice, ok := made.Payload.(record.OriginChoice)
	if err != nil || !ok {
		return l, nil, kept("the choice of slot %d is not at hand: %w", l.slot(), errors.Join(err, fsapi.IO))
	}
	l.fragments = choice.Fragment
	frames = append(slices.Clone(choice.Fragment), selection.Choice, result, // in the origin's stream
		selection.Grant, selection.Acceptance, claim.Evidence.Selected.Certificate, a.accepted.ref()) // in A's
	if choice.Prepared != nil {
		frames = append(frames, *choice.Prepared)
	}
	return l, frames, nil
}

// retire is the end of a pass: it takes all the claims of r out of the view, or none. None
// is no failure of a pass that published or proved what it should.
func (p *checkpointer) retire(ctx context.Context, generation uint64, r *retirement) error {
	if r == nil {
		return nil
	}
	var damage error
	err := p.compare(r)
	if err == nil {
		damage, err = p.takeTurn(ctx, generation, r)
	}
	p.mu.Lock()
	p.obs.Kept = err
	if errors.Is(err, errContradiction) {
		p.contradiction = err
		p.obs.Proven, p.obs.ProvenCut = record.Hash{}, 0 // nothing may rest on that checkpoint
	}
	p.mu.Unlock()
	if damage != nil {
		p.r.retired.refused(damage) // also if the turn went through: it is about a later slot then
	}
	switch {
	case p.contradiction != nil:
		p.r.retired.stop()
		return err
	case err == nil:
		p.r.retired.through(r.claims[len(r.claims)-1].slot(), r.frames)
		r.forgetFrames()
	case damage != nil:
		return fmt.Errorf("%w: %w", err, damage)
	case errors.Is(err, errKept):
		p.kept = err
		return nil
	}
	return err
}

// takeTurn lets the memory role release what A's copies have, right before the turn: a slot
// that it still holds would keep all the others. damage is what the release found wrong with
// a copy; one that is only behind is not.
func (p *checkpointer) takeTurn(ctx context.Context, generation uint64, r *retirement) (damage, err error) {
	damage = r.cl.releasePublished()
	if err := p.r.SnapshotCurrent(generation); err != nil {
		return damage, err
	}
	return damage, r.cl.serial.Sequence(ctx, func(ctx context.Context) error { return p.giveUp(ctx, r) })
}

// compare holds r to what this pass read from the disk. It takes no lock of A's stream:
// published claims and the versions that the view keeps never change.
func (p *checkpointer) compare(r *retirement) error {
	if r.early != nil {
		return r.early
	}
	if p.back.cut != r.cut {
		return kept("no checkpoint at slot %d was read back in this pass", r.cut.Slot.Serial)
	}
	for ref, read := range r.frames {
		if !read {
			return kept("frame %d of origin %s, behind one of its slots, was not read from A's disk in this pass", ref.Sequence, ref.Stream.Origin)
		}
	}
	for _, l := range r.claims {
		mine, err := baseline.ClaimHash(l.claim)
		if err != nil {
			return err
		}
		if there, ok := p.decoded.ClaimIn(p.back.ranges, l.slot()); !ok {
			return kept("the claim of slot %d was not read in this pass", l.slot())
		} else if mine != there {
			return contradiction("the claim of slot %d", l.slot())
		}
	}
	_, files, ok := r.cl.view.Retirable(r.cut)
	if !ok || len(files) != 1 {
		return kept("the version of slot %d is gone", r.cut.Slot.Serial)
	}
	mine, err := baseline.FilesHash(files[0])
	if err != nil {
		return err
	}
	if mine != p.back.files {
		return contradiction("the files after slot %d", r.cut.Slot.Serial)
	}
	return nil
}

// giveUp is the turn. It runs inside serial.Sequence and looks at memory only. A closure
// belongs to one authority, and release fences it under this same lock: so one that is not
// fenced is still A's.
func (p *checkpointer) giveUp(ctx context.Context, r *retirement) error {
	cl := r.cl
	if cl.source.fenced.Load() {
		return kept("the closure was released")
	}
	if now, ok, err := p.store.Current(); err != nil || !ok || now.Digest != p.back.digest {
		return kept("the store is not certain about the checkpoint that was read: %w", errors.Join(err, fsapi.Stale))
	}
	claims, _, ok := cl.view.Retirable(r.cut)
	if !ok || !slices.EqualFunc(claims, r.claims, func(c logicalview.Claim, l leavingClaim) bool { return c.Stage.Claim == l.claim.Stage.Claim }) {
		return kept("its claims up to slot %d are not those that were compared", r.cut.Slot.Serial)
	}
	turn := retireTurn{cut: r.cut, digest: p.back.digest}
	for _, l := range r.claims {
		if cl.published.complete(l.slot()) != l.answer {
			return kept("the answer for slot %d is another one", l.slot())
		}
		if _, held := cl.recipient.Holding(l.grant); held {
			return kept("the memory role still holds slot %d", l.slot())
		}
		if l.claim.Stage.Origin.Origin == cl.recipientNode() {
			return kept("slot %d is A's own", l.slot())
		}
		turn.claims = append(turn.claims, l.claim.Stage.Claim)
		turn.origins = append(turn.origins, l.claim.Stage.Origin.Origin)
	}
	return cl.trust.during(turn, func() error {
		proof := turn.digest[:]
		if err := cl.view.MarkBacking(ctx, r.cut, false, proof); err != nil {
			return err
		}
		if err := cl.view.MarkBacking(ctx, r.cut, true, proof); err != nil {
			return err
		}
		return cl.view.Retire(ctx, r.cut, turn.claims, proof)
	})
}

// framesBelow names what the FrameStore has of the slots before k. A closure and its frames
// have one authority.
func (c *closure) framesBelow(k record.OrderedSlot) map[record.NormalRef]bool {
	old := map[record.NormalRef]bool{}
	for _, ref := range c.frames.Refs() {
		raw, _ := c.frames.Frame(ref)
		if serial, ok := framedSlot(raw); ok && serial < k.Serial {
			old[ref] = false
		}
	}
	return old
}

// framedSlot is the slot of a frame of A or of an origin. That of a sync is the one it cuts
// at: a later one says all that it says.
func framedSlot(raw []byte) (serial uint64, ok bool) {
	if slot, err := originSlot(raw); err == nil {
		return slot.Serial, true
	}
	r, err := record.DecodeNormal(raw)
	b, is := r.Payload.(record.NormalBarrier)
	if err != nil || !is || len(b.Cuts) != 1 { // a closure has one volume
		return 0, false
	}
	return b.Cuts[0].Selected.Slot.Serial, true
}

// forgetFrames comes after the turn, which took every claim up to the cut. Who asks for one
// of these frames now gets what Core-client-release.md lists ("The frames go").
//
// With a floor A forgets what lies below that, and only together with it (return_floor.go).
func (r *retirement) forgetFrames() {
	if r.cl.floor.on {
		r.cl.moveFloor(r)
		return
	}
	for ref, read := range r.old {
		if read {
			r.cl.frames.Forget(ref)
		}
	}
}

// makesRoom reports whether a full view of c may expect room from the producer. A full view
// makes a pass due (runBeside), so nobody needs to ask whether one is running. No room is to
// be expected, and waiting may not help:
//
//   - without a producer, or once it is closed;
//   - after a pass that failed, not even while the next try runs. A pass that hangs counts
//     as failed once it is late, and one that kept the claims after a few more of them;
//   - after a pass that began with this very newest slot and left nothing to try: the view
//     is full all the same.
//
// The Machine asks this under A's stream lock.
func (s *roleState) makesRoom(c *closure) bool {
	p := s.producer.Load()
	if p == nil || p.failure() != nil {
		return false
	}
	newest, _ := c.published.Newest()
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.looked < newest.Slot.Serial
}

// failure is why nobody may expect anything from the producer now, or nil.
func (p *checkpointer) failure() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return errCheckpointClosed
	}
	return p.obs.Err
}

// recipientNode is the node of A, whose own slots another node's memory protects.
func (c *closure) recipientNode() record.UUID { return c.serial.Stream().Origin }

// retireTurn is all that one turn may do.
type retireTurn struct {
	cut     record.SelectedRef
	digest  record.Hash // of the checkpoint, which is the proof
	claims  []fsapi.UUID
	origins []record.UUID
}

// retireTrust answers A's view when it asks whether it may mark a cut as backed or retire
// claims: yes for exactly what the turn under way named, while it runs. Everything else
// goes to the delegate of the configuration, and the daemon's refuses it.
type retireTrust struct {
	inner logicalview.Verifier

	mu   sync.Mutex
	turn *retireTurn
}

func (t *retireTrust) during(turn retireTurn, do func() error) error {
	t.set(&turn)
	defer t.set(nil)
	return do()
}

func (t *retireTrust) set(turn *retireTurn) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.turn = turn
}

// Check is logicalview.Verifier.
func (t *retireTrust) Check(ctx context.Context, c logicalview.Check) error {
	t.mu.Lock()
	turn := t.turn
	t.mu.Unlock()
	if turn != nil && turn.names(c) {
		return ctx.Err()
	}
	return t.inner.Check(ctx, c)
}

func (t *retireTurn) names(c logicalview.Check) bool {
	if c.Evidence.Selected != t.cut || string(c.Evidence.Proof) != string(t.digest[:]) || len(c.Domains) > 0 {
		return false
	}
	switch c.Phase {
	case logicalview.BackingInstalled, logicalview.BackingDurable:
		return true
	case logicalview.Retirement:
		return slices.Equal(c.Evidence.Claims, t.claims) && !slices.Contains(t.origins, c.Authority.Sequencer.Node)
	}
	return false
}

// retiredState is what the status of A says about claims that its view gave up (Z5).
type retiredState struct {
	mu   sync.Mutex
	last uint64 // the highest slot
	// ends is how far the frames behind the retired claims go in each stream.
	ends    map[record.OriginStream]uint64
	read    time.Time // since when every frame of the copies was read, at least up to last
	damage  error     // of the last pass that could not
	stopped bool      // errContradiction
}

// through notes that every claim up to slot is gone, with frames behind them.
func (s *retiredState) through(slot uint64, frames map[record.NormalRef]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.last = max(s.last, slot)
	if s.ends == nil {
		s.ends = map[record.OriginStream]uint64{}
	}
	for ref := range frames {
		s.ends[ref.Stream] = max(s.ends[ref.Stream], ref.Sequence)
	}
}

// refusedCopies are the copies that rcv refuses, and those that end before a frame of a
// retired claim or are not there at all. rcv may be of a later round than the retirement: it
// knows only what it found on the disk, and refuses nothing where it found nothing.
func (s *retiredState) refusedCopies(rcv *receiver.Receiver, own record.UUID) []receiver.RefusedCopy {
	out := rcv.Refused()
	s.mu.Lock()
	defer s.mu.Unlock()
	streams := slices.SortedFunc(maps.Keys(s.ends), func(a, b record.OriginStream) int { return bytes.Compare(a.Origin[:], b.Origin[:]) })
	for _, stream := range streams {
		known := slices.ContainsFunc(out, func(c receiver.RefusedCopy) bool { return c.Stream == stream })
		if has := rcv.Status(stream).Through; !known && stream.Origin != own && has < s.ends[stream] {
			out = append(out, receiver.RefusedCopy{Stream: stream, Err: fmt.Errorf("the copy ends at %d, and the view gave claims up that rest on frame %d", has, s.ends[stream])})
		}
	}
	return out
}

// startsOver forgets what the view of an authority gave up that a takeover replaced (checkpointer.startsOver).
func (s *retiredState) startsOver() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.last, s.ends, s.read, s.damage = 0, nil, time.Time{}, nil
}

func (s *retiredState) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopped = true
}

func (s *retiredState) hasStopped() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopped
}

func (s *retiredState) refused(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.damage = err
}

// copiesRead notes for the status how the reading of the copies ended. Since began every frame of them was read.
func (p *checkpointer) copiesRead(ctx context.Context, began time.Time, err error) {
	if !p.ranged() || ctx.Err() != nil {
		return // a pass that was stopped says nothing about a copy
	}
	p.r.retired.mu.Lock()
	defer p.r.retired.mu.Unlock()
	if p.r.retired.damage = err; err == nil {
		p.r.retired.read = began
	}
}

// adminRetirement is the line of the status about what A's view gave up, or nil on another
// node and without the key. copies are those that A may not rest on right now (refusedCopies).
func (r *Replication) adminRetirement(copies []receiver.RefusedCopy) *admin.Retirement {
	if r.releasing() == nil || r.roles.cfg.Limits.Ledger == 0 {
		return nil
	}
	s := &r.retired
	s.mu.Lock()
	defer s.mu.Unlock()
	out := &admin.Retirement{State: "OK", Through: s.last, Refused: []string{}}
	if p := r.roles.producer.Load(); p != nil {
		if err := p.failure(); err != nil {
			out.LastPass = cutText(err.Error())
		}
		p.mu.Lock()
		err := p.obs.Kept
		p.mu.Unlock()
		if errors.Is(err, errKept) {
			out.State, out.Kept = "WARNING(claims-kept)", cutText(err.Error())
		}
	}
	if !s.read.IsZero() {
		out.CopiesRead = s.read.UTC().Format(time.RFC3339)
	}
	shown := min(len(copies), adminRefusedCopies)
	out.Omitted = len(copies) - shown
	for _, c := range copies[:shown] {
		out.Refused = append(out.Refused, cutText(fmt.Sprintf("origin %s: %v", c.Stream.Origin, c.Err)))
	}
	if s.damage != nil {
		out.Refused = append(out.Refused, cutText(s.damage.Error()))
	}
	if len(out.Refused) > 0 {
		out.State = "WARNING(one-disk)"
	}
	if s.stopped {
		out.State = "STOPPED(contradiction)"
	}
	return out
}
