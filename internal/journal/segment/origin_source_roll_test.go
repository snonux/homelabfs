package segment

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Roll makes the instances small. The limits stay those of the format: a reader without Roll takes the journal, one with it goes
// on behind a long open instance, and once half of the instances are used the journal is written as without it, so
// it takes as many frames in the end as its last instances hold.
func TestRollIsAWishAndNoBound(t *testing.T) {
	ctx := context.Background()
	sim, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	stream := originFixture().Stream
	mkdirOrigin(t, sim, stream)
	size := int64(len(originFrame(t, 2)))
	plain := OriginLimits{Instance: Limits{Segments: 6, Bytes: 64 << 10}, Instances: 6}
	early := plain
	early.Roll = 2*size + size/2
	open := func(l OriginLimits) *OriginSource {
		t.Helper()
		s, err := OpenRollingOriginSource(ctx, sim, stream, l)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	lengths := func(s *OriginSource, want ...uint64) {
		t.Helper()
		var got []uint64
		for _, in := range s.Instances() {
			got = append(got, in.Last-in.First+1)
		}
		if len(got) != len(want) {
			t.Fatalf("instances of %v frames, want %v", got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("instances of %v frames, want %v", got, want)
			}
		}
	}

	appendOrigin(t, open(plain), 1, 4)
	s := open(early) // an instance that is longer than Roll already goes on until it is full
	lengths(s, 4)
	appendOrigin(t, s, 5, 9)
	lengths(s, 6, 2, 1)
	sim.Crash()
	s = open(plain) // Roll is of the writer alone
	lengths(s, 6, 2, 1)
	s = open(early)
	appendOrigin(t, s, 10, 11)
	lengths(s, 6, 2, 2, 1) // three seals of six: from here on only a full one is left
	if err := s.Reopen(ctx); err != nil {
		t.Fatal(err)
	}
	appendOrigin(t, s, 12, 28)
	lengths(s, 6, 2, 2, 6, 6, 6)
	if _, err := s.Append(ctx, originFrame(t, 29)); !errors.Is(err, ErrNoRoom) {
		t.Fatal(err)
	}
}

// Beside what is held back an instance is left early only while all of that fits behind it.
func TestRollTakesNothingOfTheRoomHeldBack(t *testing.T) {
	f := newAnchorFixture(t)
	f.limit.Instances = 10
	f.limit.Roll = 400 // each frame its own instance, where there is room
	s := f.mustOpen(t)
	f.append(t, s, 1, 1)
	s.reserve, s.peers = true, map[record.UUID]bool{}
	s.expected = 1 // a grant of another node may still come, with the four frames behind it
	before := demand{}
	for n := uint64(2); ; n++ {
		b := originFrame(t, n)
		if s.Admits(b) != nil {
			break
		}
		before = s.owed().and(s.checkpointRoom(slotFrame{})).and(s.releaseRoom())
		if _, err := s.Append(f.ctx, b); err != nil {
			t.Fatal(n, err)
		}
		if !s.owed().and(releaseFrames(1)).fits(s, s.sealFiles(), s.next-s.openFirst, s.openBytes) {
			t.Fatalf("frame %d took room that is held back: %+v of %+v, instances %+v", n, s.owed(), before, s.Instances())
		}
	}
	// The fourth one is left only when it is full: with one instance less the room held back would not fit.
	if in := s.Instances(); before.frames == 0 || len(in) != 4 || in[3].First != 4 || in[3].Last != 6 {
		t.Fatalf("%+v beside %+v", in, before)
	}
}

// A look without Roll takes an instance for one that the next frame can have ended, as soon as a writer with EarlyInstance can have left it.
func TestASealIsDueForAReaderWithoutRoll(t *testing.T) {
	const mib = 1 << 20
	for _, c := range []struct {
		roll, bytes int64
		due         bool
	}{
		{0, 0, false}, {0, 100, false}, {0, EarlyInstance - record.MaxFrame, false}, {0, EarlyInstance - record.MaxFrame + 1, true}, {0, EarlyInstance, true}, {0, EarlyInstance + 1, false}, {0, 55 * mib, false}, {0, 60 * mib, true},
		{EarlyInstance, 100, false}, {EarlyInstance, 9 * mib, true}, {4 * EarlyInstance, 9 * mib, true}, {1000, 100, true}, {1000, 1000, true}, {1000, 1001, false}, {1000, 0, false},
	} {
		s := &OriginSource{roll: c.roll, limit: Limits{Segments: 4096, Bytes: 64 * mib}, openFirst: 1, next: 1, openBytes: c.bytes}
		if c.bytes > 0 {
			s.next = 2
		}
		if got := s.sealDue(); got != c.due {
			t.Errorf("Roll %d with %d bytes: %v", c.roll, c.bytes, got)
		}
	}
}
