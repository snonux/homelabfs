package keepstore

import (
	"context"
	"errors"
	"io/fs"
	"math/rand/v2"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// flaky is a disk on which the operation number at fails, and no later one. If after, the disk has
// done it all the same.
type flaky struct {
	*vfs.Simulator
	at, ops int
	after   bool
}

var errFlaky = errors.New("an I/O error")

func (f *flaky) do(what func() error) error {
	f.ops++
	if f.ops != f.at {
		return what()
	}
	if f.after {
		_ = what()
	}
	return errFlaky
}

func (f *flaky) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	x, err := f.Simulator.Open(ctx, name, flag, perm)
	if err != nil {
		return nil, err
	}
	return flakyFile{x, f}, nil
}

func (f *flaky) Rename(ctx context.Context, from, to string) error {
	return f.do(func() error { return f.Simulator.Rename(ctx, from, to) })
}

func (f *flaky) Unlink(ctx context.Context, name string) error {
	return f.do(func() error { return f.Simulator.Unlink(ctx, name) })
}

func (f *flaky) SyncDir(ctx context.Context, name string) error {
	return f.do(func() error { return f.Simulator.SyncDir(ctx, name) })
}

type flakyFile struct {
	vfs.File
	d *flaky
}

func (f flakyFile) Stat(ctx context.Context) (vfs.Info, error) {
	return f.File.(vfs.Statter).Stat(ctx)
}

func (f flakyFile) WriteAt(ctx context.Context, p []byte, at int64) (n int, err error) {
	err = f.d.do(func() (err error) { n, err = f.File.WriteAt(ctx, p, at); return err })
	return n, err
}

func (f flakyFile) Sync(ctx context.Context) error {
	return f.d.do(func() error { return f.File.Sync(ctx) })
}

// One operation of a Keep fails, done or not, and the disk lives on. The store is opened again
// without a power cut, keeps the same start or another one, and then the power goes. The last start
// is whole, and is the one that a Keep said it kept last.
func TestReview6dAKeepAfterAnIOError(t *testing.T) {
	all := chainOf(t)
	other := provenAt(t, 1, 11, all[0])
	for _, loss := range []vfs.LossMode{vfs.Lose, vfs.Tear, vfs.Random} {
		for _, after := range []bool{false, true} {
			for at := 1; ; at++ {
				d := disk(t, uint64(at), loss) //nolint:gosec // small
				f := &flaky{Simulator: d, after: after}
				s := openStarts(t, f, StartLimits{})
				keepAll(t, s, all[0])
				f.at, f.ops = at, 0
				err := s.Keep(t.Context(), all[1].Start, all[1].images)
				if err == nil {
					if f.ops >= at {
						t.Fatalf("%v at %d: a failed operation and no error", loss, at)
					}
					break
				}
				if !errors.Is(err, ErrUncertain) {
					t.Fatal(err)
				}
				if err := s.Keep(t.Context(), all[1].Start, all[1].images); !errors.Is(err, ErrUncertain) {
					t.Fatalf("a Keep behind a failed one: %v", err)
				}
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
				s = openStarts(t, d, StartLimits{})
				last := all[1]
				if len(s.names) == 1 && at%2 == 0 {
					last = other
				}
				keepAll(t, s, last)
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
				d.Crash()
				s = openStarts(t, d, StartLimits{})
				if err := last.is(s, t.Context()); err != nil || len(s.names) != 2 {
					t.Fatalf("%v at %d, done %v: %d starts, %v", loss, at, after, len(s.names), err)
				}
				next := provenAt(t, 1, 14, last)
				keepAll(t, s, next)
				if err := next.is(s, t.Context()); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}

// Keeps of a long chain with cuts and errors at random. No start that a Keep confirmed is ever gone,
// and each that is there is whole.
func TestReview6dManyCutKeeps(t *testing.T) {
	for seed := range uint64(24) {
		rng := rand.New(rand.NewPCG(seed, 9)) //nolint:gosec // seeded
		d := disk(t, seed, []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear, vfs.Random}[seed%4])
		var kept []*proven // confirmed, or found behind a cut
		for step := range 14 {
			f := &flaky{Simulator: d}
			s := openStarts(t, f, StartLimits{})
			if len(s.kept) != len(kept) {
				t.Fatalf("seed %d step %d: %d starts, want %d", seed, step, len(s.kept), len(kept))
			}
			for _, p := range kept {
				if err := p.loaded(s.LoadDigest(t.Context(), p.Digest)); err != nil {
					t.Fatalf("seed %d step %d: %v", seed, step, err)
				}
			}
			var last *proven
			line, serial := uint64(1), uint64(rng.IntN(3)+1) //nolint:gosec // small
			if len(kept) > 0 {
				last = kept[len(kept)-1]
				line, serial = uint64(len(last.Checkpoint.Mixed.Start.Alive)), last.Checkpoint.Manifest.Cut.Slot.Serial+serial
				if rng.IntN(3) == 0 { // a later authority names any one of them, or none
					line, serial = line+1, 1
					if i := rng.IntN(len(kept) + 1); i == len(kept) {
						last = nil
					} else {
						last = kept[i]
					}
				}
			}
			next := provenAt(t, line, serial, last)
			f.at, f.ops, f.after = 1+rng.IntN(90), 0, rng.IntN(2) == 0
			err := s.Keep(t.Context(), next.Start, next.images)
			if errC := s.Close(); errC != nil {
				t.Fatal(errC)
			}
			if rng.IntN(3) > 0 {
				d.Crash()
			}
			s = openStarts(t, d, StartLimits{})
			if len(s.kept) > len(kept) {
				kept = append(kept, next)
			} else if err == nil {
				t.Fatalf("seed %d step %d: a start that was kept is gone", seed, step)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
		}
		if len(kept) < 3 {
			t.Fatalf("seed %d: only %d starts", seed, len(kept))
		}
	}
}

// Finding L3. This node proved the slots of authority 1 up to 9. The first start of authority 2 goes on
// from the one at slot 4, and says that authority 1 came to slot 8 in all: then slot 9, whose result is
// durable, is in no history any more, and the store has both words. One that says 9 is taken.
func TestReview6dALaterAuthorityThatLostSlotsOfAKeptStart(t *testing.T) {
	all := chainOf(t)
	s := openStarts(t, disk(t, 1, vfs.Lose), StartLimits{})
	keepAll(t, s, all[0], all[1])
	next := provenAt(t, 2, 1, all[0], func(p *proven) {
		for i, x := range p.Checkpoint.Mixed.Highest {
			if x.Authority == hashOf(t, authority(1)) {
				p.Checkpoint.Mixed.Highest[i].Serial = 8
			}
		}
	})
	if err := s.Keep(t.Context(), next.Start, next.images); !errors.Is(err, ErrDiffer) {
		t.Errorf("a start is kept that has less of authority 1 than another one that is kept: %v", err)
	}
	next = provenAt(t, 2, 1, all[0], func(p *proven) {
		for i, x := range p.Checkpoint.Mixed.Highest {
			if x.Authority == hashOf(t, authority(1)) {
				p.Checkpoint.Mixed.Highest[i].Serial = 9
			}
		}
	})
	keepAll(t, s, next)
}
