package segment

import (
	"crypto/sha256"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func (f *anchorFixture) spooled(t *testing.T, s *OriginSource, n uint64) error {
	t.Helper()
	_, err := s.AppendSpooled(f.ctx, originFrame(t, n), "tmp-"+originName(n))
	return err
}

// fill appends ordinary frames until the source refuses one, and returns the
// next free sequence.
func (f *anchorFixture) fill(t *testing.T, s *OriginSource) uint64 {
	t.Helper()
	for n := s.next; ; n++ {
		_, err := s.Append(f.ctx, originFrame(t, n))
		if errors.Is(err, ErrLimit) {
			return n
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

// With ReserveRelease ordinary appends stop while the stream still takes a
// trim's release frames, across a Reopen; what results opens (task ib5).
func TestReserveReleaseLeavesRoom(t *testing.T) {
	for _, test := range []struct {
		name  string
		limit OriginLimits
		next  uint64 // first refused ordinary frame
		room  uint64 // release frames that still fit
	}{
		{"last instance too short to share", OriginLimits{Instance: Limits{Segments: 3, Bytes: 64 << 10}, Instances: 3}, 7, 3},
		{"last instance shared", OriginLimits{Instance: Limits{Segments: releaseRoomFrames + 2, Bytes: 64 << 10}, Instances: 2}, releaseRoomFrames + 5, releaseRoomFrames},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newAnchorFixture(t)
			f.limit = test.limit
			s := f.mustOpen(t)
			if err := s.ReserveRelease(f.ctx, []record.UUID{}); err != nil {
				t.Fatal(err)
			}
			if err := s.Reopen(f.ctx); err != nil {
				t.Fatal(err)
			}
			if n := f.fill(t, s); n != test.next {
				t.Fatalf("ordinary appends stop at %d, want %d", n, test.next)
			}
			for i := range test.room {
				if err := f.spooled(t, s, test.next+i); err != nil {
					t.Fatalf("release frame %d: %v", i, err)
				}
				if n := f.fill(t, s); n != test.next+i+1 {
					t.Fatalf("an ordinary append took the reserve at %d", n)
				}
			}
			if err := f.spooled(t, s, test.next+test.room); !errors.Is(err, ErrLimit) {
				t.Fatalf("beyond the bound: %v", err)
			}
			if got := f.mustOpen(t); got.next != test.next+test.room {
				t.Fatalf("reopened at %d", got.next)
			}
		})
	}
}

// The byte bound counts too: a last instance that has slots but no bytes left
// for the release frames takes no ordinary frame.
func TestReserveReleaseCountsBytes(t *testing.T) {
	f := newAnchorFixture(t)
	f.limit = OriginLimits{Instance: Limits{Segments: 4096, Bytes: (releaseRoomFrames + 2) * ReleaseRoomBytes}, Instances: 2}
	s := f.mustOpen(t)
	if err := s.ReserveRelease(f.ctx, []record.UUID{}); err != nil {
		t.Fatal(err)
	}
	f.fill(t, s)
	if len(s.sealed) != 1 || s.openBytes == 0 || s.limit.Bytes-s.openBytes < releaseRoomFrames*ReleaseRoomBytes {
		t.Fatalf("%d sealed, %d of %d bytes used", len(s.sealed), s.openBytes, s.limit.Bytes)
	}
}

// Off by default: every slot takes an ordinary frame. Limits under which
// nothing could ever be sealed and released are refused.
func TestReserveReleaseOffByDefault(t *testing.T) {
	f := newAnchorFixture(t)
	f.limit.Instances = 3
	if n := f.fill(t, f.mustOpen(t)); n != 10 {
		t.Fatalf("stopped at %d, want 10", n)
	}
	for _, limit := range []OriginLimits{
		{Instance: Limits{Segments: 100}, Instances: 1},
		{Instance: Limits{Segments: 1}, Instances: 100}, // N4: each release seals the one before
		{Instance: Limits{Bytes: 2*ReleaseRoomBytes - 1}, Instances: 100},
		{Instance: Limits{Segments: releaseRoomFrames}, Instances: 2},
		{Instance: Limits{Bytes: releaseRoomFrames * ReleaseRoomBytes}, Instances: 2},
		{Instance: Limits{Bytes: (releaseRoomFrames+1)*ReleaseRoomBytes - 1}, Instances: 2},
	} {
		f = newAnchorFixture(t)
		f.limit = limit
		if err := f.mustOpen(t).ReserveRelease(f.ctx, []record.UUID{}); !errors.Is(err, ErrLimit) {
			t.Fatalf("%+v: %v", limit, err)
		}
	}
}

// An install that would push the copy past what the opener accepts is refused
// before it writes, and the copy stays usable (task ib5).
func TestInstallResyncRefusedAtBounds(t *testing.T) {
	second := func(f *anchorFixture) ResyncInstall {
		in := f.install(20, nil)
		in.Policy.Sequence, in.Checkpoint = 7, record.Hash(sha256.Sum256([]byte("D3")))
		return in
	}
	refused := func(t *testing.T, f *anchorFixture, in ResyncInstall) *OriginSource {
		t.Helper()
		s := f.mustOpen(t)
		next, seals, anchors := s.next, len(s.sealed)+len(s.lower), len(s.anchors)
		if done, err := s.InstallResync(f.ctx, in); done || !errors.Is(err, ErrLimit) {
			t.Fatalf("install: %v %v", done, err)
		}
		if s.err != nil {
			t.Fatalf("refused install poisoned the copy: %v", s.err)
		}
		after := f.mustOpen(t)
		if after.next != next || len(after.sealed)+len(after.lower) != seals || len(after.anchors) != anchors {
			t.Fatal("refused install wrote")
		}
		return s
	}
	t.Run("anchors", func(t *testing.T) {
		f := newAnchorFixture(t)
		f.limit.Anchors = 1
		s := f.mustOpen(t)
		f.append(t, s, 1, 4)
		if _, err := s.InstallResync(f.ctx, f.install(9, nil)); err != nil {
			t.Fatal(err)
		}
		f.append(t, refused(t, f, second(f)), 10, 10)
	})
	t.Run("instances", func(t *testing.T) {
		f := newAnchorFixture(t)
		f.limit.Instances = 2
		f.append(t, f.mustOpen(t), 1, 5) // one seal, open 4..5
		f.append(t, refused(t, f, f.install(9, nil)), 6, 6)
	})
	t.Run("remnant", func(t *testing.T) {
		f := newAnchorFixture(t)
		f.limit.Instances = 3
		f.append(t, f.mustOpen(t), 1, 4)
		if _, err := f.mustOpen(t).InstallResync(f.ctx, f.install(9, nil)); err != nil { // two seals
			t.Fatal(err)
		}
		f.unlink(t, originName(1))
		f.append(t, f.mustOpen(t), 10, 10)
		if s := refused(t, f, second(f)); !s.partial {
			t.Fatal("no remnant")
		}
	})
	t.Run("no short seal needed", func(t *testing.T) {
		f := newAnchorFixture(t)
		f.limit.Instances = 2
		f.append(t, f.mustOpen(t), 1, 3)
		if done, err := f.mustOpen(t).InstallResync(f.ctx, f.install(9, nil)); err != nil || !done { // one seal fits
			t.Fatalf("%v %v", done, err)
		}
		if done, err := f.mustOpen(t).InstallResync(f.ctx, second(f)); err != nil || !done { // none open
			t.Fatalf("%v %v", done, err)
		}
		f.mustOpen(t)
	})
}

// A cursor that a trim left below the new base says so, instead of reading a
// missing file or a lower run (task ib5).
func TestOriginCursorBelowReleasedBase(t *testing.T) {
	f := newAnchorFixture(t)
	s := f.mustOpen(t)
	f.append(t, s, 1, 4)
	behind, err := s.Cursor(f.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := behind.Next(f.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InstallResync(f.ctx, f.install(9, nil)); err != nil {
		t.Fatal(err)
	}
	s = f.mustOpen(t) // the lower run 1..4 is still on disk
	behind.source = s
	if _, _, err := behind.Next(f.ctx); !errors.Is(err, ErrReleased) {
		t.Fatalf("below the base: %v", err)
	}
	if fresh, err := s.Cursor(f.ctx, nil); err != nil || fresh.next != 10 {
		t.Fatalf("fresh cursor: %v", err)
	}
}
