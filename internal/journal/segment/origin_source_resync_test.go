package segment

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// tmpCounter keeps spool tmp names unique across retries, as UUIDs do.
var tmpCounter atomic.Uint64

func (f *anchorFixture) install(through uint64, fail func(string) error) ResyncInstall {
	policy := record.NormalRef{Stream: f.stream, Sequence: 3, Creator: originFixture().Creator, Kind: record.NormalReplicaPolicyKind, SHA256: sha256.Sum256([]byte("policy"))}
	policy.Stream.Origin, policy.Stream.Journal, policy.Creator.Node = id(0x41), id(0x42), id(0x41)
	return ResyncInstall{Through: through, LastHash: sha256.Sum256([]byte("frame at through")), Policy: policy, Checkpoint: anchorCheckpoint,
		TempName: func() string { return fmt.Sprintf("t%d", tmpCounter.Add(1)) }, Failpoint: fail}
}

// TestInstallResyncSealsAndAnchors: E5 install step 2 seals the open short
// instance and writes a RESYNC anchor at 1 + max(instance, anchor index); the
// copy reopens with the old run below the anchor and an empty suffix; a retry
// with the same basis writes nothing; a copy already at Through gets nothing.
func TestInstallResyncSealsAndAnchors(t *testing.T) {
	f := newAnchorFixture(t)
	s := f.mustOpen(t)
	f.append(t, s, 1, 4)
	done, err := s.InstallResync(f.ctx, f.install(9, nil))
	if err != nil || !done {
		t.Fatalf("install: %v %v", done, err)
	}
	if _, err := s.Append(f.ctx, originFrame(t, 10)); err == nil {
		t.Fatal("source still appends after an install changed its files")
	}
	s = f.mustOpen(t)
	a := s.Anchors()
	if len(a) != 1 || a[0].Index != 2 || a[0].First != 10 || a[0].Basis != AnchorResync {
		t.Fatalf("anchors %+v", a)
	}
	assertInstances(t, s.LowerInstances(), []OriginInstance{{Index: 0, First: 1, Last: 3, Sealed: true}, {Index: 1, First: 4, Last: 4, Sealed: true}})
	if done, err := s.InstallResync(f.ctx, f.install(9, nil)); err != nil || done {
		t.Fatalf("retry wrote again: %v %v", done, err)
	}
	f.append(t, s, 10, 11)
	// A copy whose last retained sequence already reaches Through is skipped.
	if done, err := s.InstallResync(f.ctx, f.install(11, nil)); err != nil || done {
		t.Fatalf("install at Through: %v %v", done, err)
	}
}

// TestInstallResyncEmptyCopy: a copy with neither frames nor anchors gets a
// RESYNC anchor at index 0.
func TestInstallResyncEmptyCopy(t *testing.T) {
	f := newAnchorFixture(t)
	s := f.mustOpen(t)
	if done, err := s.InstallResync(f.ctx, f.install(5, nil)); err != nil || !done {
		t.Fatalf("install: %v %v", done, err)
	}
	if a := f.mustOpen(t).Anchors(); len(a) != 1 || a[0].Index != 0 || a[0].First != 6 {
		t.Fatalf("anchors %+v", a)
	}
}

// TestInstallResyncSuperseded: a second resync of the same copy before any
// frame above the first anchor writes a higher anchor in index and first
// sequence, leaving an empty segment between the two.
func TestInstallResyncSuperseded(t *testing.T) {
	f := newAnchorFixture(t)
	s := f.mustOpen(t)
	f.append(t, s, 1, 4)
	if _, err := s.InstallResync(f.ctx, f.install(9, nil)); err != nil {
		t.Fatal(err)
	}
	in := f.install(20, nil)
	in.Policy.Sequence, in.Checkpoint = 7, sha256.Sum256([]byte("D3"))
	if done, err := f.mustOpen(t).InstallResync(f.ctx, in); err != nil || !done {
		t.Fatalf("second install: %v %v", done, err)
	}
	a := f.mustOpen(t).Anchors()
	if len(a) != 2 || a[1].Index != 3 || a[1].First != 21 {
		t.Fatalf("anchors %+v", a)
	}
	// Negative: an empty gap of two indexes below a RESYNC anchor while the
	// earlier run is present is still an out-of-order reclaim.
	g := newAnchorFixture(t)
	s = g.mustOpen(t)
	g.append(t, s, 1, 4)
	if _, err := s.InstallResync(g.ctx, g.install(9, nil)); err != nil {
		t.Fatal(err)
	}
	wide := a[1]
	wide.Index = 4
	g.writeAnchor(t, wide)
	if _, err := g.open(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("two-index empty gap accepted: %v", err)
	}
}

var errFailpoint = errors.New("failpoint")

// TestInstallResyncCrashEveryStep crashes at every install boundary under
// each loss mode; the copy always reopens, and the retry converges on one
// seal and one anchor.
func TestInstallResyncCrashEveryStep(t *testing.T) {
	for _, mode := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear} {
		for stop := 1; ; stop++ {
			f := newAnchorFixture(t)
			f.sim, _ = vfs.NewSimulator(vfs.Config{Seed: uint64(stop), DataLoss: mode, NamespaceLoss: map[bool]vfs.LossMode{true: vfs.Keep, false: vfs.Lose}[mode == vfs.Keep]})
			mkdirOrigin(t, f.sim, f.stream)
			s := f.mustOpen(t)
			f.append(t, s, 1, 4)
			hits := 0
			_, err := s.InstallResync(f.ctx, f.install(9, func(string) error {
				if hits++; hits == stop {
					return errFailpoint
				}
				return nil
			}))
			if err == nil {
				break
			}
			f.sim.Crash()
			s, err = f.open()
			if err != nil {
				t.Fatalf("mode %d stop %d: reopen: %v", mode, stop, err)
			}
			if _, err := s.InstallResync(f.ctx, f.install(9, nil)); err != nil {
				t.Fatalf("mode %d stop %d: retry: %v", mode, stop, err)
			}
			s = f.mustOpen(t)
			if a := s.Anchors(); len(a) != 1 || a[0].Index != 2 || a[0].First != 10 {
				t.Fatalf("mode %d stop %d: anchors %+v", mode, stop, a)
			}
		}
	}
}

// The seal and the anchor of an install that ended at any step, without a
// machine crash, survive a crash once a new lifetime exposed them (review 105
// round 2, B5).
func TestInstallResyncExposedFilesSurviveCrash(t *testing.T) {
	for stop := 1; ; stop++ {
		f := newAnchorFixture(t)
		s := f.mustOpen(t)
		f.append(t, s, 1, 4)
		hits, at := 0, ""
		if _, err := s.InstallResync(f.ctx, f.install(9, func(point string) error {
			if hits++; hits == stop {
				at = point
				return errFailpoint
			}
			return nil
		})); err == nil {
			break
		}
		exposed := f.mustOpen(t)
		f.sim.Crash()
		after := f.mustOpen(t)
		if !slices.Equal(after.Instances(), exposed.Instances()) || !slices.Equal(after.Anchors(), exposed.Anchors()) {
			t.Errorf("%s: exposed %v anchors %d, after the crash %v anchors %d", at, exposed.Instances(), len(exposed.Anchors()), after.Instances(), len(after.Anchors()))
		}
	}
}
