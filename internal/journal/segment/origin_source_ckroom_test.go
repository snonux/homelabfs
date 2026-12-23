package segment

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// journalOf is the stream of one of origin's journals.
func journalOf(origin record.UUID, journal byte) record.OriginStream {
	s := originFixture().Stream
	s.Origin, s.Journal = origin, id(journal)
	return s
}

// checkpointFrame is a receiver checkpoint of about at n, as large as one gets:
// with its source and all three cuts.
func checkpointFrame(t *testing.T, n uint64, about record.OriginStream) []byte {
	t.Helper()
	r := originFixture()
	self, origin := r.Creator, about.Origin
	last := record.NormalRef{Stream: about, Sequence: 7, Creator: record.Launch{Node: origin, Incarnation: id(8)}, Kind: record.NormalOpen}
	cut := record.SelectedRef{Slot: record.OrderedSlot{Authority: record.Hash{1}, Sequencer: self, Serial: 3}, Certificate: record.NormalRef{Stream: r.Stream, Sequence: 9, Creator: self, Kind: record.NormalSelectionKind}}
	r.Sequence = n
	r.Payload = record.NormalFrontier{Stream: about, Received: 7, Durable: 7, Selected: &cut, Installed: &cut, Checkpoint: &cut,
		Sources: []record.SourceCoverage{{Stream: about, Holder: self, Through: 7, Last: last}}}
	b, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (f *anchorFixture) checkpoint(t *testing.T, s *OriginSource, origin record.UUID) error {
	t.Helper()
	return f.checkpointOf(t, s, journalOf(origin, 6))
}

func (f *anchorFixture) checkpointOf(t *testing.T, s *OriginSource, about record.OriginStream) error {
	t.Helper()
	next := s.next
	b := checkpointFrame(t, next, about)
	if len(b) > CheckpointRoomBytes {
		t.Fatalf("a checkpoint of %d bytes does not fit its room", len(b))
	}
	admits := s.Admits(b)
	_, err := s.Append(f.ctx, b)
	if (err == nil) != (admits == nil) {
		t.Fatalf("admits %v, append %v", admits, err)
	}
	if err != nil && (!errors.Is(err, ErrNoRoom) || s.next != next || s.err != nil) {
		t.Fatalf("refusal at %d: %v", next, err)
	}
	return err
}

func roomFixture(t *testing.T, instances int) (*anchorFixture, *OriginSource) {
	t.Helper()
	f := newAnchorFixture(t)
	f.limit = OriginLimits{Instance: Limits{Segments: 24, Bytes: 1 << 20}, Instances: instances}
	s := f.mustOpen(t)
	if err := s.ReserveRelease(f.ctx, []record.UUID{}); err != nil {
		t.Fatal(err)
	}
	return f, s
}

// trimFirst releases and unlinks the first instance behind the source's view.
func (f *anchorFixture) trimFirst(t *testing.T, s *OriginSource) {
	t.Helper()
	last := s.sealed[0].last
	f.frames[last] = f.read(t, originName(last))
	b := f.releaseFrame(t, s.next, last, 0)
	basis, err := s.AppendSpooled(f.ctx, b, "tmp-release")
	if err != nil {
		t.Fatal(err)
	}
	f.writeAnchor(t, OriginAnchor{Index: 1, First: last + 1, PreviousSeal: f.sealHash(t, 0), LastHash: f.ref(t, last).SHA256, Basis: AnchorRelease, Ref: basis, Checkpoint: anchorCheckpoint})
	f.unlinkFrames(t, 1, last)
	f.unlink(t, originSealName(0))
}

// A stream without room for new work takes a fixed number of checkpoints per
// foreign stream it already covers, whatever the others used, and the release
// frames after them (tasks ib5, qb5).
func TestCheckpointRoomPerForeignStream(t *testing.T) {
	f, s := roomFixture(t, 3)
	a, b, c := id(41), id(42), id(43)
	for _, o := range []record.UUID{a, b} {
		if err := f.checkpoint(t, s, o); err != nil {
			t.Fatal(err)
		}
	}
	if st := s.Reserve(); st.Checkpoints != 2*checkpointRoomFrames || st.NoCheckpoints {
		t.Fatalf("%+v", st)
	}
	stop := f.fill(t, s)
	if want := uint64(3*24 - releaseRoomFrames - 2*checkpointRoomFrames + 1); stop != want {
		t.Fatalf("new work stops at %d, want %d", stop, want)
	}
	if err := f.checkpoint(t, s, c); err == nil {
		t.Fatal("a first checkpoint of another stream took room")
	}
	take := func(o record.UUID, want int) {
		t.Helper()
		got := 0
		for ; f.checkpoint(t, s, o) == nil; got++ {
			if n := f.fill(t, s); n != s.next {
				t.Fatal("new work took checkpoint room")
			}
		}
		if got != want {
			t.Fatalf("%d checkpoints, want %d", got, want)
		}
	}
	take(a, checkpointRoomFrames)
	take(b, checkpointRoomFrames)
	if st := s.Reserve(); st.Checkpoints != 0 || !st.Full {
		t.Fatalf("%+v", st)
	}
	for i := range releaseRoomFrames {
		if err := f.spooled(t, s, s.next); err != nil {
			t.Fatalf("release frame %d: %v", i, err)
		}
	}
	if got := f.mustOpen(t); got.next != 3*24+1 {
		t.Fatalf("reopened at %d", got.next)
	}
}

// A reopen that freed nothing gives no new checkpoint room, and one that did
// gives it again. A stream whose checkpoint went is unknown again.
func TestCheckpointRoomRenewedByTrim(t *testing.T) {
	f, s := roomFixture(t, 3)
	a, gone := id(41), id(42)
	if f.checkpoint(t, s, gone) != nil || f.checkpoint(t, s, a) != nil {
		t.Fatal("empty stream refused")
	}
	f.fill(t, s)
	for f.checkpoint(t, s, a) == nil {
	}
	if err := s.Reopen(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.checkpoint(t, s, a); err == nil {
		t.Fatal("a reopen without a trim renewed the room")
	}
	f.trimFirst(t, s)
	if err := s.Reopen(f.ctx); err != nil {
		t.Fatal(err)
	}
	if len(s.foreign) != 1 || s.Reserve().Checkpoints != checkpointRoomFrames {
		t.Fatalf("%+v, %d foreign streams", s.Reserve(), len(s.foreign))
	}
	f.fill(t, s)
	if err := f.checkpoint(t, s, a); err != nil {
		t.Fatalf("after the trim: %v", err)
	}
}

// A restart finds the covered streams in the retained frames.
func TestCheckpointRoomAfterRestart(t *testing.T) {
	f, s := roomFixture(t, 3)
	if err := f.checkpoint(t, s, id(41)); err != nil {
		t.Fatal(err)
	}
	stop := f.fill(t, s)
	s = f.mustOpen(t)
	if err := s.ReserveRelease(f.ctx, []record.UUID{}); err != nil {
		t.Fatal(err)
	}
	if n := f.fill(t, s); n != stop {
		t.Fatalf("new work stops at %d, then at %d", stop, n)
	}
	if err := f.checkpoint(t, s, id(41)); err != nil {
		t.Fatal(err)
	}
}

// More origins than the limits allow: the first checkpoint of one that nobody
// named is refused, and a set of peers that large stops new work, visibly. The
// origins that have room keep it.
func TestCheckpointRoomNeedsLargeEnoughLimits(t *testing.T) {
	f, s := roomFixture(t, 2)
	if err := f.checkpoint(t, s, id(41)); err != nil {
		t.Fatal(err)
	}
	if err := f.checkpoint(t, s, id(42)); err == nil {
		t.Fatal("took a second origin that the limits have no room for")
	}
	if st := s.Reserve(); st.NoCheckpoints || st.Full || st.Checkpoints != checkpointRoomFrames || st.Unlisted != 1 {
		t.Fatalf("%+v", st)
	}
	s.ExpectPeers([]record.UUID{id(41), id(42)})
	if st := s.Reserve(); !st.NoCheckpoints || !st.Full || st.Peers != 2 || st.Unlisted != 0 {
		t.Fatalf("%+v", st)
	}
	if n := s.next; f.fill(t, s) != n {
		t.Fatal("new work taken")
	}
	for _, o := range []byte{41, 42} {
		if err := f.checkpoint(t, s, id(o)); err != nil {
			t.Fatalf("checkpoint of %d: %v", o, err)
		}
	}
	if err := f.mustOpen(t).ReserveRelease(f.ctx, []record.UUID{id(41), id(42)}); !errors.Is(err, ErrLimit) {
		t.Fatalf("start with too many peers: %v", err)
	}
	s.ExpectPeers([]record.UUID{id(41)})
	if st := s.Reserve(); !st.NoCheckpoints || st.Unlisted != 1 {
		t.Fatalf("a peer that left still has its checkpoint here: %+v", st)
	}
}

// Room for a peer is there before its first checkpoint, which may use it, and as
// much again for a stream that it begins later; an origin that nobody named gets none. While the peers are unknown, and after
// they grew beyond the room that is left, new work waits.
func TestCheckpointRoomOfPeers(t *testing.T) {
	f, s := roomFixture(t, 3)
	self, a, b := s.stream.Origin, id(41), id(42)
	s.ExpectPeers([]record.UUID{self, a, a})
	if st := s.Reserve(); st.Peers != 1 || st.Checkpoints != 2*checkpointRoomFrames || st.PeersUnknown {
		t.Fatalf("%+v", st)
	}
	if stop, want := f.fill(t, s), uint64(3*24-releaseRoomFrames-2*checkpointRoomFrames+1); stop != want {
		t.Fatalf("new work stops at %d, want %d", stop, want)
	}
	for i := range checkpointRoomFrames {
		if err := f.checkpoint(t, s, a); err != nil {
			t.Fatalf("checkpoint %d: %v", i, err)
		}
	}
	for _, o := range []record.UUID{a, b} {
		if err := f.checkpoint(t, s, o); err == nil {
			t.Fatal("took more than its room, or that of an unnamed origin")
		}
	}
	f.trimFirst(t, s)
	if err := s.Reopen(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.fill(t, s)
	s.ExpectPeers([]record.UUID{a, b})
	if st := s.Reserve(); !st.Full || st.NoCheckpoints || st.Checkpoints != 4*checkpointRoomFrames {
		t.Fatalf("a second peer: %+v", st)
	}
	if err := f.checkpoint(t, s, b); err != nil {
		t.Fatalf("first checkpoint of a new peer: %v", err)
	}
}

// Each stream of a peer has its own room, also those of its earlier journals.
// One that begins in a full stream shares the peer's spare room with others like
// it, and has its own after the next trim (review round 4, B2).
func TestCheckpointRoomPerJournal(t *testing.T) {
	f, s := roomFixture(t, 4)
	a := id(41)
	s.ExpectPeers([]record.UUID{a})
	for j := range byte(3) {
		if err := f.checkpointOf(t, s, journalOf(a, 6+j)); err != nil {
			t.Fatal(err)
		}
	}
	if st := s.Reserve(); st.Checkpoints != 4*checkpointRoomFrames || st.Earlier != 2 || st.Unlisted != 0 || st.Full {
		t.Fatalf("%+v", st)
	}
	f.fill(t, s)
	take := func(journal byte, want int) {
		t.Helper()
		got := 0
		for ; f.checkpointOf(t, s, journalOf(a, journal)) == nil; got++ {
			if n := f.fill(t, s); n != s.next {
				t.Fatal("new work took checkpoint room")
			}
		}
		if got != want {
			t.Fatalf("journal %d: %d checkpoints, want %d", journal, got, want)
		}
	}
	take(6, checkpointRoomFrames)
	if st := s.Reserve(); st.UsedUp != 1 {
		t.Fatalf("%+v", st)
	}
	if err := f.checkpointOf(t, s, journalOf(a, 20)); err != nil {
		t.Fatal(err)
	}
	take(21, checkpointRoomFrames-1)
	take(20, 0)
	take(7, checkpointRoomFrames)
	take(8, checkpointRoomFrames)
	if st := s.Reserve(); st.Checkpoints != 0 || st.UsedUp != 4 || st.Earlier != 2 || !st.Full {
		t.Fatalf("%+v", st)
	}
	f.trimFirst(t, s)
	if err := s.Reopen(f.ctx); err != nil {
		t.Fatal(err)
	}
	if st := s.Reserve(); st.Checkpoints != 6*checkpointRoomFrames || st.UsedUp != 0 || st.Earlier != 4 {
		t.Fatalf("after the trim: %+v", st)
	}
}

// The copies the receiver found have room before their first checkpoint here,
// named before or after the reserve is turned on, and keep it over a trim.
func TestCheckpointRoomOfCopies(t *testing.T) {
	for _, before := range []bool{true, false} {
		f := newAnchorFixture(t)
		f.limit = OriginLimits{Instance: Limits{Segments: 24, Bytes: 1 << 20}, Instances: 4}
		s := f.mustOpen(t)
		a := id(41)
		copies := []record.OriginStream{journalOf(a, 6), journalOf(a, 7), journalOf(a, 8), s.stream}
		if before {
			s.ExpectCopies(copies)
			if s.foreign != nil {
				t.Fatal("room without the reserve")
			}
		}
		if err := s.ReserveRelease(f.ctx, []record.UUID{a}); err != nil {
			t.Fatal(err)
		}
		if !before {
			s.ExpectCopies(copies)
		}
		want := func(when string) {
			t.Helper()
			if st := s.Reserve(); st.Checkpoints != 4*checkpointRoomFrames || st.Earlier != 2 {
				t.Fatalf("%s: %+v", when, st)
			}
		}
		want("start")
		f.fill(t, s)
		for j := range byte(2) { // the third stays without one
			for range checkpointRoomFrames {
				if err := f.checkpointOf(t, s, journalOf(a, 6+j)); err != nil {
					t.Fatal(err)
				}
			}
		}
		f.trimFirst(t, s)
		if err := s.Reopen(f.ctx); err != nil {
			t.Fatal(err)
		}
		want("after a trim")
	}
}

// More journals than the limits have room for stop new work, and Reserve says
// that it is them and not the number of peers. A higher bound ends it.
func TestCheckpointRoomTooManyJournals(t *testing.T) {
	f, s := roomFixture(t, 3)
	a := id(41)
	s.ExpectPeers([]record.UUID{a})
	var copies []record.OriginStream
	for j := range byte(7) {
		copies = append(copies, journalOf(a, 6+j))
	}
	s.ExpectCopies(copies[:6])
	if st := s.Reserve(); st.NoCheckpoints || st.TooManyJournals || st.Full || st.Earlier != 5 {
		t.Fatalf("%+v", st)
	}
	s.ExpectCopies(copies)
	if st := s.Reserve(); !st.NoCheckpoints || !st.TooManyJournals || !st.Full || st.Earlier != 6 {
		t.Fatalf("%+v", st)
	}
	if n := f.fill(t, s); n != 2 {
		t.Fatalf("new work up to %d", n)
	}
	if err := f.checkpointOf(t, s, copies[6]); err != nil {
		t.Fatalf("a checkpoint waits too: %v", err)
	}
	s.ExpectPeers([]record.UUID{a, id(42), id(43), id(44), id(45), id(46)})
	if st := s.Reserve(); !st.NoCheckpoints || st.TooManyJournals {
		t.Fatalf("too many peers as well: %+v", st)
	}
	f.limit.Instances++
	s = f.mustOpen(t)
	if err := s.ReserveRelease(f.ctx, []record.UUID{a}); err != nil {
		t.Fatal(err)
	}
	s.ExpectCopies(copies)
	if st := s.Reserve(); st.NoCheckpoints || st.Full {
		t.Fatalf("one more instance: %+v", st)
	}
}

// What a participant writes before it installs an authority does not wait for
// the peers that this install names (review round 4, N7).
func TestRoomBeforeInstall(t *testing.T) {
	for _, kind := range []uint16{record.NormalPromiseKind, record.NormalPlacementReadinessKind, record.NormalPlacementTransitionKind, record.NormalTransitionManifestKind} {
		if !finishesUncounted(kind) {
			t.Errorf("kind %d is new work", kind)
		}
	}
	f, s := roomFixture(t, 3)
	f.fill(t, s)
	s.ExpectPeers(nil)
	r := originFixture()
	r.Sequence = s.next
	r.Payload = record.TransitionPromise{Transition: id(9), PredecessorAuthority: record.Hash{1}, RegistryRevision: 1, Epoch: 2, Term: 1,
		Exclusions: []record.NormalRef{{Stream: r.Stream, Sequence: 1, Creator: r.Creator, Kind: record.NormalRecoveryKind}}}
	b, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(f.ctx, b); err != nil {
		t.Fatalf("promise without known peers: %v", err)
	}
	if n := s.next; f.fill(t, s) != n || s.Reserve().Short {
		t.Fatal("new work taken, or the last release frame gone")
	}
}

// While the peers are unknown there is no new work, and an origin that nobody
// named gets no room; one that has a checkpoint here keeps its own.
func TestCheckpointRoomUnknownPeers(t *testing.T) {
	f, s := roomFixture(t, 3)
	a, b, c := id(41), id(42), id(43)
	s.ExpectPeers([]record.UUID{a})
	if err := f.checkpoint(t, s, a); err != nil {
		t.Fatal(err)
	}
	s.ExpectPeers(nil)
	if st := s.Reserve(); !st.PeersUnknown || !st.Full {
		t.Fatalf("%+v", st)
	}
	if n := s.next; f.fill(t, s) != n || f.checkpoint(t, s, c) == nil {
		t.Fatal("took work while the peers are unknown")
	}
	if err := f.checkpoint(t, s, a); err != nil {
		t.Fatalf("checkpoint of an origin known from the stream: %v", err)
	}
	s.ExpectPeers([]record.UUID{a, b})
	if n := s.next; f.fill(t, s) == n {
		t.Fatal("no new work after the peers were named")
	}
}

// What open slots are owed goes before a checkpoint; without the reserve
// nothing is held back and nothing refused.
func TestCheckpointRoomComesAfterOwed(t *testing.T) {
	f, s := roomFixture(t, 3)
	if err := f.checkpoint(t, s, id(41)); err != nil {
		t.Fatal(err)
	}
	f.fill(t, s)
	s.slots[record.NormalRef{Sequence: 1}] = openSlot{first: 1, owed: stepChoice | stepResult | stepSelection, size: 200 << 10}
	s.slots[record.NormalRef{Sequence: 2}] = openSlot{first: 1, owed: stepChoice | stepResult | stepSelection, size: 200 << 10}
	if err := f.checkpoint(t, s, id(41)); err == nil {
		t.Fatal("a checkpoint took the room of an open slot")
	}
	f = newAnchorFixture(t)
	f.limit.Instances = 2
	s = f.mustOpen(t)
	for range 6 {
		if err := f.checkpoint(t, s, id(41)); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.checkpoint(t, s, id(41)); err == nil || len(s.foreign) != 0 {
		t.Fatalf("%v, %d", err, len(s.foreign))
	}
}

// Whatever is taken leaves the whole room behind it: a first checkpoint of
// another stream that of its own, an announced grant that of the checkpoints.
func TestCheckpointRoomIsNeverOvercommitted(t *testing.T) {
	whole := func(s *OriginSource) bool {
		return s.owed().and(s.releaseRoom()).and(s.checkpointRoom(slotFrame{})).fits(s, s.sealFiles(), s.next-s.openFirst, s.openBytes)
	}
	taken, refused, announced := 0, 0, 0
	for used := uint64(1); used < 8*24; used++ {
		f := newAnchorFixture(t)
		f.limit = OriginLimits{Instance: Limits{Segments: 24}, Instances: 8} // 64 MiB: an announced grant fits
		s := f.mustOpen(t)
		if err := s.ReserveRelease(f.ctx, []record.UUID{}); err != nil {
			t.Fatal(err)
		}
		for s.next < used {
			if _, err := s.Append(f.ctx, originFrame(t, s.next)); err != nil {
				break
			}
		}
		if err := s.ExpectGrants(0); err != nil {
			t.Fatal(err)
		}
		if f.checkpoint(t, s, id(41)) != nil {
			refused++
			continue
		}
		if taken++; !whole(s) {
			t.Fatalf("a first checkpoint at %d leaves %+v", used, s.Reserve())
		}
		for n := 1; s.ExpectGrants(n) == nil; n++ {
			if announced++; !whole(s) {
				t.Fatalf("%d grants announced at %d leave %+v", n, used, s.Reserve())
			}
		}
	}
	if taken < 10 || refused < 10 || announced < 10 {
		t.Fatalf("weak walk: %d, %d, %d", taken, refused, announced)
	}
}

// Restarts give every stream its room again, though it was used. What they
// take then never includes the last release frame.
func TestCheckpointRoomLeavesReleaseAfterRestarts(t *testing.T) {
	f, s := roomFixture(t, 3)
	if err := f.checkpoint(t, s, id(41)); err != nil {
		t.Fatal(err)
	}
	f.fill(t, s)
	for took := 1; took > 0; {
		took = 0
		for f.checkpoint(t, s, id(41)) == nil {
			took++
		}
		if took > checkpointRoomFrames {
			t.Fatalf("%d in one lifetime", took)
		}
		s = f.mustOpen(t)
		if err := s.ReserveRelease(f.ctx, []record.UUID{}); err != nil {
			t.Fatal(err)
		}
	}
	if s.next != 3*24 {
		t.Fatalf("stopped at %d", s.next)
	}
	if err := f.spooled(t, s, s.next); err != nil {
		t.Fatalf("no room for a release: %v", err)
	}
}

// A frame larger than a checkpoint can be gets none of the room.
func TestCheckpointRoomBoundsSize(t *testing.T) {
	f, s := roomFixture(t, 3)
	if err := f.checkpoint(t, s, id(41)); err != nil {
		t.Fatal(err)
	}
	f.fill(t, s)
	r, err := record.DecodeNormal(checkpointFrame(t, s.next, journalOf(id(41), 6)))
	if err != nil {
		t.Fatal(err)
	}
	p := r.Payload.(record.NormalFrontier)
	for i := range byte(12) {
		c := p.Sources[0]
		c.Stream.Origin, c.Last.Stream.Origin = id(50+i), id(50+i)
		c.Holder.Node = id(60 + i)
		c.Last.Creator.Node = id(50 + i)
		p.Sources = append(p.Sources, c)
	}
	p.Sources = p.Sources[1:]
	for i := range p.Sources {
		p.Sources[i].Stream, p.Sources[i].Last.Stream = p.Stream, p.Stream
		p.Sources[i].Last.Creator.Node = p.Stream.Origin
	}
	r.Payload = p
	b, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) <= CheckpointRoomBytes {
		t.Fatalf("%d bytes", len(b))
	}
	if _, err := s.Append(f.ctx, b); !errors.Is(err, ErrNoRoom) {
		t.Fatalf("%v", err)
	}
}
