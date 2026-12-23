package retention

import (
	"crypto/sha256"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// newMovedFixture has the release 9 of the prefix 6, which nobody has
// discharged, and a stream that went on to 13: the next grant allows 12.
func newMovedFixture(t *testing.T) *trimFixture {
	t.Helper()
	f := newTrimFixture(t, vfs.Lose)
	f.blockers = []record.Launch{trimReplica}
	if _, err := f.trim(); !errors.Is(err, ErrNotDischarged) {
		t.Fatal(err)
	}
	f.appendThrough(13)
	f.leases.floors, f.leases.cover = floors(nil), 13
	return f
}

// The prefix moves on while the replicas discharge a release. That release is
// used before another one is written, else a stream whose prefix moves in every
// pass writes releases for ever and is never trimmed (task hc5, N9).
func TestTrimUsesDischargedReleaseOfShorterPrefix(t *testing.T) {
	f := newMovedFixture(t)
	if _, err := f.trim(); !errors.Is(err, ErrNotDischarged) {
		t.Fatal(err)
	}
	f.blockers = nil
	res, err := f.trim()
	if err != nil || res.Through != 6 || !res.Reused || res.Release.Sequence != 9 || !slices.Equal(res.Reclaimed, []uint64{0, 1}) {
		t.Fatalf("%+v %v", res, err)
	}
	f.sim.Crash()
	f.wantTrimmed()
	f.src = f.open(f.sim)
	if res, err = f.trim(); err != nil || res.Through != 12 || res.Reused {
		t.Fatalf("the rest: %+v %v", res, err)
	}
	f.open(f.sim)
}

// It is used under its own checkpoint only: another one may not cover it.
func TestTrimIgnoresShorterReleaseOfAnotherCheckpoint(t *testing.T) {
	f := newMovedFixture(t)
	f.blockers = nil
	next := record.Hash(sha256.Sum256([]byte("closure checkpoint D2")))
	f.leases.checkpoint = &next
	if res, err := f.trim(); err != nil || res.Through != 12 || res.Reused || res.Anchor == nil || res.Anchor.Checkpoint != next {
		t.Fatalf("%+v %v", res, err)
	}
}

// A shorter floor than the release's prefix still wins.
func TestTrimKeepsFloorBelowDischargedRelease(t *testing.T) {
	f := newMovedFixture(t)
	f.blockers = nil
	f.leases.floors = floors(map[uint16]uint64{2: 4})
	if res, err := f.trim(); err != nil || res.Through != 3 || res.Reused || !slices.Equal(res.Reclaimed, []uint64{0}) {
		t.Fatalf("%+v %v", res, err)
	}
}

// A failure at any step of it leaves a stream that opens, and passes that
// follow release all of the prefix.
func TestTrimOfShorterReleaseSurvivesFaults(t *testing.T) {
	for step := 0; ; step++ {
		f := newMovedFixture(t)
		f.blockers = nil
		faulty := newFaultFS(f.sim, step)
		if _, err := Trim(f.ctx, f.config(faulty)); err == nil {
			if step < 8 {
				t.Fatalf("only %d steps failed", step)
			}
			return
		}
		f.sim.Crash()
		f.src = f.open(f.sim)
		for range 3 {
			if _, err := f.trim(); err != nil {
				t.Fatalf("step %d: %v", step, err)
			}
			f.src = f.open(f.sim)
		}
		if first := f.src.Instances()[0].First; first != 13 {
			t.Fatalf("step %d: the stream begins at %d", step, first)
		}
	}
}
