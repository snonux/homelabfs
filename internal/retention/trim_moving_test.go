package retention

import (
	"crypto/sha256"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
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

// A discharged release below the anchor frees nothing new. After a crash between
// the anchor and the unlinks its instances are still there, but the next pass
// writes the release of the whole prefix, and that finishes them too.
func TestTrimPassesReleaseBelowTheAnchor(t *testing.T) {
	seen := 0
	for step := 0; ; step++ {
		f := newMovedFixture(t)
		f.blockers = nil
		if _, err := Trim(f.ctx, f.config(newFaultFS(f.sim, step))); err == nil {
			break
		}
		f.sim.Crash()
		f.src = f.open(f.sim)
		if len(f.src.Anchors()) == 0 || !slices.ContainsFunc(f.src.LowerInstances(), func(in segment.OriginInstance) bool { return in.Last == 6 }) {
			continue
		}
		seen++
		res, err := f.trim()
		if err != nil || res.Through != 12 || res.Reused {
			t.Fatalf("step %d: %+v %v", step, res, err)
		}
	}
	if seen == 0 {
		t.Fatal("no crash left whole instances below an anchor")
	}
}

// A release that does not name the instance as it is on this disk is not used,
// though its prefix and checkpoint fit: an anchor made from it would not verify.
func TestTrimIgnoresReleaseOfOtherFiles(t *testing.T) {
	for name, change := range map[string]func(*record.SourceRelease){
		"another seal":       func(p *record.SourceRelease) { p.Seal[0] ^= 1 },
		"another last frame": func(p *record.SourceRelease) { p.Last.SHA256[0] ^= 1 },
		"another index":      func(p *record.SourceRelease) { p.Index++ },
	} {
		f := newMovedFixture(t)
		f.blockers = nil
		data, err := f.src.Read(f.ctx, f.releases(f.src)[0])
		if err != nil {
			t.Fatal(err)
		}
		r, err := record.DecodeNormal(data)
		if err != nil {
			t.Fatal(err)
		}
		p := r.Payload.(record.SourceRelease)
		change(&p)
		r.Sequence, r.Payload = nextSequence(f.src), p
		if data, err = record.EncodeNormal(r); err != nil {
			t.Fatal(err)
		}
		if _, err := f.src.Append(f.ctx, data); err != nil {
			t.Fatal(err)
		}
		if res, err := f.trim(); err != nil || res.Through != 12 || res.Reused {
			t.Fatalf("%s: %+v %v", name, res, err)
		}
		f.open(f.sim)
	}
}
