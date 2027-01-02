package normalnode

// A look at the journals and copies of a node that has not opened them (task ad5, T9, slice 9c-2;
// docs/spec/Takeover/18-building-the-controller.md, "A node that opened no journal"). A node that was started again
// behind its answer to D3 runs under no authority, so no round of the catch-up begins and nobody opens them; the
// controller has to know all the same what it has. The look comes to what an open would, and writes nothing.
//
// It has no lock against a writer, as an install would then wait for a slow disk. In this process only the roles
// of an install and a round of the catch-up write there. So the look begins only while there is neither, and what it
// read is thrown away if one of them began before its end. Another process that writes there needs the daemon stopped:
// its lock on the directory excludes that of a daemon that runs.

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

var (
	errLookedBeside = errors.New("an install or a round of the catch-up began while the journals were read; the next look finds them open")
	errOwnGone      = errors.New("this node has copies and no journal of its own, though each launch makes its own first")
	errOwnCut       = errors.New("its last write was cut off. The command journal-repair-tail, with this daemon stopped, sets that end aside")
)

// stillness names a time in which nobody writes to the journals and copies of this node.
type stillness struct{ installs, rounds uint64 }

// still is false while somebody may write. The order matters: an install that ends between the two reads has given
// the right, and one that begins later has another number at the end of the look.
func (c *CatchUp) still() (s stillness, ok bool) {
	c.repl.mu.Lock()
	s.installs = c.repl.generation
	c.repl.mu.Unlock()
	c.mu.RLock()
	defer c.mu.RUnlock()
	s.rounds = c.begun
	return s, c.round == nil && !c.beginning && c.repl.auth.Permitted(c.self) == 0
}

// begins notes a round that is being built, and gives what ends that.
func (c *CatchUp) begins() (over func()) {
	set := func(is bool) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.beginning = is; is {
			c.begun++
		}
	}
	set(true)
	return func() { set(false) }
}

// lookUnopened is planStreams and readAll for a node that is still since before.
func (c *CatchUp) lookUnopened(ctx context.Context, a record.NormalAuthority, hash record.Hash, before stillness, d *planDisk) {
	clean := *d
	d.words = map[record.OriginStream][]record.NormalRef{}
	if d.kept == nil {
		d.kept = &planKept{}
		d.kept.begins(hash, before.installs)
	}
	looks := d.kept.unopened(before)
	own, err := c.lookAtOwn(ctx, a, looks)
	copies, cerr := receiver.LookAtCopies(ctx, c.journals.backend, a, c.self.Node, c.journals.limits, looks)
	d.streams, d.unknown = own, late(errors.Join(err, cerr))
	if !slices.Contains(a.Volumes[0].Replicas, c.self.Node) {
		d.unknown = errors.Join(d.unknown, errors.New("this node keeps no copies of the volume"))
	}
	if len(own) == 0 && len(copies) > 0 && err == nil {
		d.unknown = errors.Join(d.unknown, errOwnGone)
	}
	seen := map[record.UUID]bool{c.self.Node: true}
	for _, l := range copies {
		seen[l.Stream.Origin] = true
		d.streams = append(d.streams, planStream{stream: l.Stream, src: l.Source, err: late(l.Err), unread: l.Left, stands: true, begun: l.Cut})
	}
	if cerr == nil {
		d.streams = append(d.streams, withoutCopy(a, c.self.Node, seen)...)
	}
	d.readAll(ctx, hash)
	c.compareWords(ctx, a, d)
	if now, ok := c.still(); !ok || now != before {
		*d.kept, *d = planKept{now: d.kept.now, span: d.kept.span, most: d.kept.most}, clean // somebody may have written what was read here
		d.unknown = errLookedBeside
	}
}

// late is err, or errPlanTime if err is the end of the time and nothing else.
func late(err error) error {
	if err != nil && onlyTheEnd(err) {
		return errPlanTime
	}
	return err
}

// lookAtOwn are the streams that every launch of this node wrote under a. One that this launch has open already, for
// a step of the takeover or before it was stopped, is read as it is open, once no append to it runs.
func (c *CatchUp) lookAtOwn(ctx context.Context, a record.NormalAuthority, looks *segment.OriginLooks) ([]planStream, error) {
	streams, err := EarlierStreams(ctx, segment.ReadOnly(c.journals.backend), a, c.self.Node, record.UUID{})
	if err == nil && len(streams) > maxStreams {
		err = fmt.Errorf("this node has %d journals of its own: %w", len(streams), segment.ErrLimit)
	}
	if err != nil {
		return nil, err
	}
	var out []planStream
	takes := c.journals.cuts.Load()
	for _, stream := range streams {
		s := planStream{stream: stream, own: true}
		j, err := c.journals.openedWithin(ctx, stream)
		switch {
		case err != nil:
		case j != nil:
			s.src, err = j.OriginSource, j.settled(ctx)
		default:
			if s.src, s.cut, err = looks.Look(ctx, c.journals.backend, stream, c.journals.limits); err == nil && s.cut != nil {
				if _, _, err = s.cut.Creator(); err == nil && !takes {
					err = errOwnCut
				}
			}
			s.unread, s.stands = looks.Left(stream), true // it has just listed the files
		}
		s.err = late(err)
		out = append(out, s)
	}
	return out, nil
}

// withoutCopy is a line for each node of a of which self should have a stream and none was seen.
func withoutCopy(a record.NormalAuthority, self record.UUID, seen map[record.UUID]bool) (out []planStream) {
	if onlyCopiesUnder(a, self) {
		// Of the pair no word to a client rests on a copy here, and the next pair always has the node that serves them. Of a fourth node one can, and
		// only if this node confirmed the copy: then its own checkpoint names it (compareWords).
		return nil
	}
	for _, node := range a.Admitted {
		if !seen[node] && !onlyCopiesUnder(a, node) && !slices.Contains(survey.NoCopy(a), node) { // of a node without a copy another disk can have it all
			out = append(out, planStream{stream: record.OriginStream{Origin: node}, absent: true, err: errors.New("no copy of a stream of this node is here")})
		}
	}
	return out
}

// onlyCopiesUnder says that no launch of node has a right under a, so no journal of its own has a change, but for a node without a copy, which can have one (successor_fourth.go). It is a node that the takeover
// before a gave up: that one is admitted, and neither the sequencer nor its partner (FollowSuccessor).
func onlyCopiesUnder(a record.NormalAuthority, node record.UUID) bool {
	return record.TakenOver(a) && node != a.Sequencer.Node && node != a.OwnerPartner.Node
}

// neverServed says that disk-fill proved it of a, and that this node is the partner there on a new disk (docs/spec/Takeover/24-a-new-disk.md, "Behind the
// commit"). Its disk has no frame of the launch that a names, and lost none that anybody was told of.
func (t *takeoverStart) neverServed(a record.NormalAuthority) bool {
	if t == nil || len(t.unserved) == 0 {
		return false
	}
	hash, err := record.NormalAuthorityHash(a)
	return err == nil && t.unserved[hex.EncodeToString(hash[:])]
}

// IdleKind is idleKind, for disk-fill.
func IdleKind(kind uint16) bool { return idleKind(kind) }

// idleKind: a frame of this kind is in a journal also if its node never served a client, nor the sequencer. Any other one is not, or is new. The second frame of an A
// whose authority began with a rollback says what that left out, and is there before the volume serves.
func idleKind(kind uint16) bool {
	return kind == record.NormalOpen || kind == record.NormalLossRecoveryKind || kind == record.NormalFrontierKind || segment.RecoveryKind(kind)
}

// passesAbsent takes away the lines of withoutCopy at a node of a successor that never served, as after an end between the commit and the
// first write. A client is told of a write only once the node that serves it has its own frame of it, synced. This node has its journals
// from the first frame on, and no such frame in them, so no word to a client rests on the copy. The launch that the authority names for this
// node had one before the commit (preparation): without that this disk lost something. The sessions between launches that the successor does not name do not open: it would never come.
func (d *planDisk) passesAbsent() {
	if !record.TakenOver(d.authority) || d.unknown != nil {
		return
	}
	var wrote []record.UUID
	for _, s := range d.streams {
		if s.stream.Origin != d.self {
			continue
		}
		if s.err != nil || s.src == nil || s.first != 1 || s.facts.acted != 0 {
			return
		}
		wrote = append(wrote, s.facts.launches...) // none in one without a frame: that launch ended, or had no room, before its first one
	}
	named := record.Launch{}
	for _, l := range []record.Launch{d.authority.Sequencer, d.authority.OwnerPartner} {
		if l.Node == d.self {
			named = l
		}
	}
	if len(wrote) > 0 && (named == (record.Launch{}) || slices.Contains(wrote, named.Incarnation)) {
		d.streams = slices.DeleteFunc(d.streams, func(s planStream) bool { return s.absent })
	}
}

// word notes what an own receiver checkpoint confirms, of each stream the highest frame, and each different one of
// that number, as the receiver does at its open.
func (d *planDisk) word(w factWord) {
	switch had := d.words[w.stream]; {
	case len(had) == 0 || w.last.Sequence > had[0].Sequence:
		d.words[w.stream] = []record.NormalRef{w.last}
	case w.last.Sequence == had[0].Sequence && !slices.Contains(had, w.last):
		d.words[w.stream] = append(had, w.last)
	}
}

// compareWords wants each stream to have what this node once confirmed of it, by its receiver checkpoints and by
// its closure checkpoint. A disk that lost confirmed frames looks like one that never had them.
func (c *CatchUp) compareWords(ctx context.Context, a record.NormalAuthority, d *planDisk) {
	c.mu.RLock()
	was, lost := c.wasUnknown, maps.Clone(c.lost)
	c.mu.RUnlock()
	// The copy of a node that left S is not looked at, so a word about it finds nothing.
	maps.DeleteFunc(d.words, func(s record.OriginStream, _ []record.NormalRef) bool { return !slices.Contains(a.Admitted, s.Origin) })
	doubt := d.ownDoubt()
	if was {
		doubt = errOwnWasUnknown
	}
	covered := map[record.OriginStream]record.NormalRef{}
	if d.checkpoint != nil {
		for _, cut := range d.checkpoint.sources {
			if cut.Last != nil && slices.Contains(a.Admitted, cut.Stream.Origin) {
				covered[cut.Stream] = *cut.Last
			}
		}
	}
	for i := range d.streams {
		s := &d.streams[i]
		words := slices.Clone(d.words[s.stream])
		if ref, ok := covered[s.stream]; ok {
			words = append(words, ref)
		}
		delete(d.words, s.stream)
		delete(covered, s.stream)
		s.lacks(ctx, words)
		if !s.own {
			s.doubts(doubt)
			s.doubts(late(d.checkpointErr)) // it may cover more than the copy has
		}
		if l, ok := lost[s.stream]; ok {
			s.doubts(fmt.Errorf("it ended at %d when it was opened, and this node had confirmed %d", l.Through, l.Confirmed))
		}
	}
	if d.unknown != nil {
		return // it says that there may be more streams than these
	}
	gone := slices.AppendSeq(slices.Collect(maps.Keys(d.words)), maps.Keys(covered))
	slices.SortFunc(gone, compareStreams)
	for _, stream := range slices.Compact(gone) {
		d.streams = append(d.streams, planStream{stream: stream, err: errors.New("this node confirmed frames of it, and nothing of it is here")})
	}
}

// ownDoubt is why the words of this node are not all known.
func (d *planDisk) ownDoubt() (doubt error) {
	for _, s := range d.streams {
		switch {
		case !s.own || s.err == nil:
		case s.err.Error() == errPlanTime.Error():
			doubt = errPlanTime
		default:
			return errOwnUnknown
		}
	}
	return doubt
}

// doubts adds err to what stands against s, once.
func (s *planStream) doubts(err error) {
	if err != nil && (s.err == nil || s.err.Error() != err.Error()) {
		s.err = errors.Join(s.err, err)
	}
}

// lacks looks for each frame of words. The last one that a trim released is known by its hash alone.
func (s *planStream) lacks(ctx context.Context, words []record.NormalRef) {
	if s.src == nil {
		return // and says why
	}
	for _, ref := range words {
		_, err := s.src.Read(ctx, ref)
		if err == nil || s.released(ref) {
			continue
		}
		if err = late(err); !errors.Is(err, errPlanTime) {
			err = fmt.Errorf("this node confirmed frame %d of it, which is not here: %w", ref.Sequence, err)
		}
		s.doubts(err)
	}
}

func (s *planStream) released(ref record.NormalRef) bool {
	anchors := s.src.Anchors()
	if len(anchors) == 0 {
		return false
	}
	top := anchors[len(anchors)-1]
	return top.Basis == segment.AnchorRelease && top.First-1 == ref.Sequence && top.LastHash == ref.SHA256
}
