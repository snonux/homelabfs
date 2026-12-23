package segment

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Anchor compaction (task ib5; docs/spec/Checkpoints-W3-cleanup.md).

// foreignAnchor is the anchor of a copy's release at index, first index+1,
// whose basis lies in another stream.
func foreignAnchor(t *testing.T, f *anchorFixture, index uint64) OriginAnchor {
	t.Helper()
	r := originFixture()
	r.Stream.Journal = id(0x77)
	ref := record.NormalRef{Stream: r.Stream, Sequence: index, Creator: r.Creator, Kind: record.NormalSourceReleaseKind, SHA256: sha256.Sum256([]byte("release"))}
	return OriginAnchor{Index: index, First: index + 1, PreviousSeal: sha256.Sum256([]byte("seal")), LastHash: sha256.Sum256([]byte("last")),
		Basis: AnchorRelease, Ref: ref, Checkpoint: anchorCheckpoint}
}

// stacked is a stream whose n releases left n anchors and nothing else.
func stacked(t *testing.T, cfg vfs.Config, n uint64) *anchorFixture {
	t.Helper()
	f := newAnchorFixture(t)
	sim, err := vfs.NewSimulator(cfg)
	if err != nil {
		t.Fatal(err)
	}
	mkdirOrigin(t, sim, f.stream)
	f.sim = sim
	for i := uint64(1); i <= n; i++ {
		f.writeAnchor(t, foreignAnchor(t, f, i))
	}
	return f
}

func (f *anchorFixture) anchorFiles(t *testing.T) int {
	t.Helper()
	s := &OriginSource{backend: f.sim, stream: f.stream, maxAnchors: maxOriginAnchors + 1}
	l, err := s.discover(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	return len(l.anchors)
}

// compactDisk fails the unlink or directory sync that brings left to zero.
type compactDisk struct {
	Backend
	left int
	ops  []string
}

var errCompact = errors.New("injected")

func (d *compactDisk) step(op string) error {
	d.left--
	if d.left == 0 {
		return errCompact
	}
	d.ops = append(d.ops, op)
	return nil
}

func (d *compactDisk) Unlink(ctx context.Context, name string) error {
	if err := d.step("unlink"); err != nil {
		return err
	}
	return d.Backend.Unlink(ctx, name)
}

func (d *compactDisk) SyncDir(ctx context.Context, name string) error {
	if err := d.step("sync " + name); err != nil {
		return err
	}
	return d.Backend.SyncDir(ctx, name)
}

// At the hard bound a stream takes a further anchor again after compaction,
// also after a crash.
func TestCompactAnchorsAtHardBound(t *testing.T) {
	f := stacked(t, vfs.Config{}, maxOriginAnchors)
	s := f.mustOpen(t)
	if !s.AnchorsFull() {
		t.Fatal("not at the bound")
	}
	if n, err := s.CompactAnchors(f.ctx); n != maxOriginAnchors-1 || err != nil {
		t.Fatal(n, err)
	}
	if a := s.Anchors(); len(a) != 1 || a[0] != foreignAnchor(t, f, maxOriginAnchors) || s.AnchorsFull() {
		t.Fatalf("%d anchors, full %v", len(a), s.AnchorsFull())
	}
	f.sim.Crash()
	s = f.mustOpen(t)
	if a := s.Anchors(); len(a) != 1 || a[0] != foreignAnchor(t, f, maxOriginAnchors) {
		t.Fatalf("after the crash: %d", len(a))
	}
	if n, err := s.CompactAnchors(f.ctx); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	f.writeAnchor(t, foreignAnchor(t, f, maxOriginAnchors+1))
	f.mustOpen(t)
}

// Reopen counts the anchors a trim added behind the view.
func TestCompactAnchorsReopenCounts(t *testing.T) {
	f := stacked(t, vfs.Config{}, 1)
	f.limit.Anchors = 2
	s := f.mustOpen(t)
	f.writeAnchor(t, OriginAnchor{Index: 2, First: 2 + 1, PreviousSeal: sha256.Sum256([]byte("s")), LastHash: sha256.Sum256([]byte("l")), Basis: AnchorRelease, Ref: foreignAnchor(t, f, 2).Ref, Checkpoint: anchorCheckpoint})
	fresh := f.mustOpen(t)
	s.next, s.openFirst = fresh.next, fresh.openFirst // no frame here to tie the tail to
	if err := s.Reopen(f.ctx); err != nil || !s.AnchorsFull() {
		t.Fatalf("%v, full %v", err, s.AnchorsFull())
	}
}

// Any set of the lower anchors may survive a crash: with nothing below the
// authoritative anchor every one of them opens.
func TestCompactAnchorsEverySubsetOpens(t *testing.T) {
	const n = 5
	for set := range 1 << (n - 1) {
		f := stacked(t, vfs.Config{}, n)
		for i := range n - 1 {
			if set&(1<<i) != 0 {
				f.unlink(t, OriginAnchorName(uint64(i+1)))
			}
		}
		s, err := f.open()
		if err != nil {
			t.Fatalf("set %b: %v", set, err)
		}
		if a := s.Anchors(); a[len(a)-1] != foreignAnchor(t, f, n) {
			t.Fatalf("set %b: %+v", set, a)
		}
	}
}

// Every step fails once, with and without a crash. As long as the unlinks are
// not durable the anchors count, so no attempt can leave more than the bound.
func TestCompactAnchorsFailedStep(t *testing.T) {
	const n = 4
	for _, mode := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear} {
		for _, then := range []string{"retry", "crash", "reopen"} {
			for step := 1; step <= n; step++ {
				why := fmt.Sprintf("mode %d %s step %d", mode, then, step)
				ns := vfs.Lose
				if mode == vfs.Keep {
					ns = vfs.Keep
				}
				f := stacked(t, vfs.Config{Seed: uint64(step), DataLoss: mode, NamespaceLoss: ns}, n)
				f.limit.Anchors = n
				s := f.mustOpen(t)
				d := &compactDisk{Backend: f.sim, left: step}
				s.backend = d
				if _, err := s.CompactAnchors(f.ctx); !errors.Is(err, errCompact) {
					t.Fatalf("%s: %v", why, err)
				}
				// The view matches the directory, and the bound still counts all.
				if len(s.Anchors()) != f.anchorFiles(t) {
					t.Fatalf("%s: %d anchors in the view, %d files", why, len(s.Anchors()), f.anchorFiles(t))
				}
				if step == n {
					if !s.AnchorsFull() {
						t.Fatalf("%s: unsynced unlinks were taken as room", why)
					}
					if done, err := s.InstallResync(f.ctx, f.install(99, nil)); done || !errors.Is(err, ErrLimit) {
						t.Fatalf("%s: resync install %v %v", why, done, err)
					}
				}
				switch then {
				case "crash":
					f.sim.Crash()
					s = f.mustOpen(t)
				case "reopen": // the open syncs the directory, so what is gone stays gone
					if err := s.Reopen(f.ctx); err != nil || s.AnchorsFull() != (step == 1) {
						t.Fatalf("%s: %v, full %v with %d anchors", why, err, s.AnchorsFull(), len(s.Anchors()))
					}
				}
				if _, err := s.CompactAnchors(f.ctx); err != nil || s.AnchorsFull() || len(s.Anchors()) != 1 {
					t.Fatalf("%s: retry %v, %d anchors", why, err, len(s.Anchors()))
				}
				f.sim.Crash()
				if got := f.anchorFiles(t); got != 1 {
					t.Fatalf("%s: %d anchors after the retry and a crash", why, got)
				}
				f.mustOpen(t)
			}
		}
	}
}

// Nothing goes while anything below the authoritative anchor is left, nor
// below a RESYNC anchor.
func TestCompactAnchorsKeeps(t *testing.T) {
	check := func(name string, f *anchorFixture, anchors int) {
		t.Helper()
		s := f.mustOpen(t)
		d := &compactDisk{Backend: f.sim, left: -1}
		s.backend = d
		if n, err := s.CompactAnchors(f.ctx); n != 0 || err != nil || len(s.Anchors()) != anchors || len(d.ops) != 0 {
			t.Fatalf("%s: %d %v, %d anchors, %v", name, n, err, len(s.Anchors()), d.ops)
		}
	}
	f := newAnchorFixture(t)
	check("no anchor", f, 0)

	f = newAnchorFixture(t)
	a := f.released(t)
	below := OriginAnchor{Index: 0, First: 2, LastHash: sha256.Sum256([]byte("x")), Basis: AnchorResync, Ref: f.install(1, nil).Policy, Checkpoint: anchorCheckpoint}
	f.writeAnchor(t, a)
	f.unlinkFrames(t, 1, 3)
	f.unlink(t, originSealName(0))
	f.writeAnchor(t, below)
	check("a lower instance", f, 2)
	f.unlinkFrames(t, 5, 5)
	check("a remnant", f, 2)
	f.unlink(t, originName(4), originName(6))
	check("a remnant's seal", f, 2)
	f.unlink(t, originSealName(1))
	s := f.mustOpen(t)
	if n, err := s.CompactAnchors(f.ctx); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	f.append(t, s, 10, 10) // the source stays usable

	f = stacked(t, vfs.Config{}, 3)
	f.writeAnchor(t, OriginAnchor{Index: 4, First: 9, LastHash: sha256.Sum256([]byte("x")), Basis: AnchorResync, Ref: f.install(1, nil).Policy, Checkpoint: anchorCheckpoint})
	check("a RESYNC anchor on top", f, 4)

	s = stacked(t, vfs.Config{}, 3).mustOpen(t)
	s.err = errCompact
	if n, err := s.CompactAnchors(context.Background()); n != 0 || !errors.Is(err, errCompact) {
		t.Fatal("poisoned source", n, err)
	}
}

// An unlink that failed after it happened does not block the retry.
func TestCompactAnchorsMissingFile(t *testing.T) {
	f := stacked(t, vfs.Config{}, 3)
	s := f.mustOpen(t)
	f.unlink(t, OriginAnchorName(1))
	if n, err := s.CompactAnchors(f.ctx); err != nil || len(s.Anchors()) != 1 || n != 2 {
		t.Fatal(n, err)
	}
}

// Cancellation stops between two unlinks and what went is made durable.
func TestCompactAnchorsCanceled(t *testing.T) {
	f := stacked(t, vfs.Config{}, 4)
	s := f.mustOpen(t)
	ctx, stop := context.WithCancel(f.ctx)
	s.backend = &cancelDisk{Backend: f.sim, stop: stop}
	if n, err := s.CompactAnchors(ctx); n != 1 || !errors.Is(err, context.Canceled) {
		t.Fatal(n, err)
	}
	f.sim.Crash()
	if got := len(f.mustOpen(t).Anchors()); got != 3 {
		t.Fatalf("%d anchors", got)
	}
}

type cancelDisk struct {
	Backend
	stop func()
}

func (d *cancelDisk) Unlink(ctx context.Context, name string) error {
	defer d.stop()
	return d.Backend.Unlink(ctx, name)
}
