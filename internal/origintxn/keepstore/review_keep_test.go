package keepstore

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"reflect"
	"slices"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The independent review of the store, its own attacks.

var errLook = errors.New("no more")

// lookDisk ends before its operation number at, from the first Mkdir on. Reads count too.
type lookDisk struct {
	*vfs.Simulator
	at, ops int
}

func (d *lookDisk) step() error {
	if d.ops++; d.at > 0 && d.ops >= d.at {
		return errLook
	}
	return nil
}

func (d *lookDisk) Mkdir(ctx context.Context, name string, mode fs.FileMode) error {
	if err := d.step(); err != nil {
		return err
	}
	return d.Simulator.Mkdir(ctx, name, mode)
}

func (d *lookDisk) SyncDir(ctx context.Context, name string) error {
	if err := d.step(); err != nil {
		return err
	}
	return d.Simulator.SyncDir(ctx, name)
}

func (d *lookDisk) OpenDir(ctx context.Context, name string) (vfs.Dir, error) {
	if err := d.step(); err != nil {
		return nil, err
	}
	return d.Simulator.OpenDir(ctx, name)
}

func (d *lookDisk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if err := d.step(); err != nil {
		return nil, err
	}
	return d.Simulator.Open(ctx, name, flag, mode)
}

func (d *lookDisk) Rename(ctx context.Context, from, to string) error {
	if err := d.step(); err != nil {
		return err
	}
	return d.Simulator.Rename(ctx, from, to)
}

// The process ends, or the power, before each step of the first Open and of the first Keep.
// The next Open always goes on. What Keep confirms then is there after a power cut, also if
// the names came from the process that died and never synced them.
func TestReviewEveryEndOfTheFirstLife(t *testing.T) {
	want := evidence()
	for _, loss := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Random} {
		for _, power := range []bool{false, true} {
			for at := 1; ; at++ {
				d := disk(t, uint64(at), loss) //nolint:gosec // small
				l := &lookDisk{Simulator: d, at: at}
				s, err := Open(t.Context(), l, dir, Limits{})
				if err == nil {
					err = errors.Join(s.Keep(t.Context(), want), s.Close())
				}
				if err != nil && !errors.Is(err, errLook) {
					t.Fatal(err)
				}
				if power {
					d.Crash()
				}
				again := open(t, d, Limits{}) // the lock is free, whatever ended the first
				if got := load(t, again); len(got) > len(want) || !reflect.DeepEqual(got, want[:len(got)]) && len(got) > 0 {
					t.Fatalf("loss %d, power %v, end %d: %+v", loss, power, at, got)
				}
				if err := again.Keep(t.Context(), want); err != nil {
					t.Fatal(err)
				}
				d.Crash()
				if got := load(t, open(t, d, Limits{})); !reflect.DeepEqual(got, want) {
					t.Fatalf("loss %d, power %v, end %d: Keep confirmed %d records and %d are there", loss, power, at, len(want), len(got))
				}
				if err == nil {
					break
				}
			}
		}
	}
}

// What fits on the way in opens again under the same limits, to the last byte and record.
func TestReviewAFullStoreOpensAgain(t *testing.T) {
	want, size := evidence(), int64(0)
	for _, e := range want {
		raw, err := encode(e)
		if err != nil {
			t.Fatal(err)
		}
		size += int64(len(raw))
	}
	d := disk(t, 1, vfs.Lose)
	limits := Limits{Records: len(want), Bytes: size}
	s := open(t, d, limits)
	if err := s.Keep(t.Context(), append(slices.Clone(want), want...)); err != nil {
		t.Fatal(err)
	}
	more := origintxn.Equivalent{Authority: record.Hash{8}, Missing: record.UUID{9}}
	if err := errors.Join(s.Keep(t.Context(), want), s.Close()); err != nil {
		t.Fatal(err)
	}
	s = open(t, d, limits)
	if err := s.Keep(t.Context(), append(slices.Clone(want), more)); !errors.Is(err, ErrFull) {
		t.Fatalf("one more: %v", err)
	}
	if got := load(t, s); !reflect.DeepEqual(got, want) {
		t.Fatalf("a full store: %+v", got)
	}
}

// Known limit: the loss of the last records, or of the whole directory, looks like a store
// that never had them. The numbers show a gap only below a record that is still there.
func TestReviewALostEndIsNotSeen(t *testing.T) {
	d, want := disk(t, 1, vfs.Lose), evidence()
	s := open(t, d, Limits{})
	if err := s.Keep(t.Context(), want); err != nil {
		t.Fatal(err)
	}
	names := slices.Clone(s.names)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	for n := len(names) - 1; n >= 0; n-- {
		if err := d.Unlink(t.Context(), path.Join(dir, names[n])); err != nil {
			t.Fatal(err)
		}
		s := open(t, d, Limits{})
		if got := load(t, s); len(got) != n {
			t.Fatalf("%d records behind the loss of the end, want %d", len(got), n)
		}
		_ = s.Close()
	}
}

func TestReviewManyCallersAtOnce(t *testing.T) {
	d := disk(t, 1, vfs.Lose)
	s := open(t, d, Limits{})
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			e := evidence()[i%4]
			e.Authority[31] = byte(i / 2)
			if err := s.Keep(t.Context(), []origintxn.Equivalent{e}); err != nil {
				t.Error(err)
			}
			if _, err := s.Load(t.Context()); err != nil {
				t.Error(err)
			}
			if _, err := Open(t.Context(), d, dir, Limits{}); !errors.Is(err, vfs.ErrLocked) {
				t.Errorf("a second store: %v", err)
			}
		})
	}
	wg.Wait()
	n := len(load(t, s))
	_ = s.Close()
	d.Crash()
	if got := load(t, open(t, d, Limits{})); len(got) != n || n != 8 {
		t.Fatalf("%d records, then %d", n, len(got))
	}
}

// The bytes that an earlier life kept count too: a second life cannot pass the limit, which
// would refuse the store at the next Open. A store over smaller limits is refused as full.
func TestReviewTheBytesOfAnEarlierLifeCount(t *testing.T) {
	want, limits := evidence(), Limits{Bytes: 1200}
	d := disk(t, 1, vfs.Lose)
	s := open(t, d, limits)
	if err := errors.Join(s.Keep(t.Context(), want[:1]), s.Close()); err != nil {
		t.Fatal(err)
	}
	s = open(t, d, limits)
	big := want[0]
	big.Holder.Node[15]++ // as large as the first
	if err := s.Keep(t.Context(), []origintxn.Equivalent{big}); !errors.Is(err, ErrFull) {
		t.Fatalf("over the limit of both lives: %v", err)
	}
	if err := errors.Join(s.Keep(t.Context(), want[1:2]), s.Close()); err != nil {
		t.Fatal(err)
	}
	if got := load(t, open(t, d, limits)); len(got) != 2 {
		t.Fatalf("%d records", len(got))
	}
	d.Crash()
	for _, small := range []Limits{{Records: 1}, {Bytes: 100}} {
		if _, err := Open(t.Context(), d, dir, small); !errors.Is(err, ErrFull) || errors.Is(err, ErrCorrupt) {
			t.Fatalf("%+v: %v", small, err)
		}
	}
}

// canceling ends the caller's context in the middle of a publication.
type canceling struct {
	*vfs.Simulator
	cancel func()
}

func (d *canceling) Rename(ctx context.Context, from, to string) error {
	d.cancel()
	return d.Simulator.Rename(ctx, from, to)
}

// A caller that gives up between two steps of a write leaves a sound store: the record that
// was begun is durable, the next one is not begun, and the same Keep goes on.
func TestReviewACallerThatGivesUpInTheMiddle(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	d, want := &canceling{disk(t, 1, vfs.Lose), cancel}, evidence()
	s := open(t, d, Limits{})
	if err := s.Keep(ctx, want); !errors.Is(err, context.Canceled) || errors.Is(err, ErrUncertain) {
		t.Fatal(err)
	}
	if got := load(t, s); !reflect.DeepEqual(got, want[:1]) {
		t.Fatalf("%+v", got)
	}
	if err := s.Keep(t.Context(), want); err != nil {
		t.Fatal(err)
	}
	d.Crash()
	if got := load(t, open(t, d.Simulator, Limits{})); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
}
