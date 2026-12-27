package keepstore

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/vfs"
)

const dir = "recovery/kept"

func disk(t *testing.T, seed uint64, loss vfs.LossMode) *vfs.Simulator {
	t.Helper()
	names := loss
	if loss == vfs.Tear {
		names = vfs.Keep
	}
	d, err := vfs.NewSimulator(vfs.Config{Seed: seed, DataLoss: loss, NamespaceLoss: names})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func open(t *testing.T, b Backend, limits Limits) *Store {
	t.Helper()
	s, err := Open(t.Context(), b, dir, limits)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func load(t *testing.T, s *Store) []origintxn.Equivalent {
	t.Helper()
	got, err := s.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// evidence is what a recovery hands over: copies first, one of them empty, then places.
func evidence() []origintxn.Equivalent {
	a, b := record.Launch{Node: record.UUID{1}, Incarnation: record.UUID{2}}, record.Launch{Node: record.UUID{3}, Incarnation: record.UUID{4}}
	zero, nine := uint64(0), uint64(9)
	return []origintxn.Equivalent{
		{Authority: record.Hash{7}, Holder: b, Missing: a.Node, Frames: [][]byte{{1, 2, 3}, bytes.Repeat([]byte{5}, 700)}},
		{Authority: record.Hash{7}, Holder: a, Missing: record.UUID{5}, Fence: record.Hash{6}},
		{Authority: record.Hash{7}, Holder: a, Missing: b.Node, EndsAt: &zero},
		{Authority: record.Hash{7}, Holder: a, Missing: record.UUID{5}, EndsAt: &nine},
	}
}

func TestKeptEvidenceComesBackInItsOrder(t *testing.T) {
	d, want := disk(t, 1, vfs.Lose), evidence()
	s := open(t, d, Limits{})
	if got := load(t, s); len(got) != 0 {
		t.Fatalf("a new store has %d records", len(got))
	}
	for range 2 { // the same again writes nothing
		if err := s.Keep(t.Context(), want); err != nil {
			t.Fatal(err)
		}
	}
	if got := load(t, s); !reflect.DeepEqual(got, want) {
		t.Fatalf("kept %+v, want %+v", got, want)
	}
	if _, err := Open(t.Context(), d, dir, Limits{}); !errors.Is(err, vfs.ErrLocked) {
		t.Fatalf("a second store: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Keep(t.Context(), want); !errors.Is(err, errClosed) {
		t.Fatalf("a closed store keeps: %v", err)
	}
	d.Crash()
	s = open(t, d, Limits{})
	more := origintxn.Equivalent{Authority: record.Hash{8}, Missing: record.UUID{9}}
	if err := s.Keep(t.Context(), []origintxn.Equivalent{want[1], more}); err != nil {
		t.Fatal(err)
	}
	if got := load(t, s); !reflect.DeepEqual(got, append(want, more)) {
		t.Fatalf("after a restart: %+v", got)
	}
}

// failing is a disk that ends at its operation number at, before that does anything.
type failing struct {
	*vfs.Simulator
	at, ops int
}

var errCut = errors.New("the power is gone")

func (f *failing) step() error {
	if f.ops++; f.at > 0 && f.ops >= f.at {
		return errCut
	}
	return nil
}

func (f *failing) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	if flag&os.O_CREATE != 0 {
		if err := f.step(); err != nil {
			return nil, err
		}
	}
	x, err := f.Simulator.Open(ctx, name, flag, perm)
	if err != nil {
		return nil, err
	}
	return failingFile{x, f}, nil
}

func (f *failing) Rename(ctx context.Context, from, to string) error {
	if err := f.step(); err != nil {
		return err
	}
	return f.Simulator.Rename(ctx, from, to)
}

func (f *failing) Unlink(ctx context.Context, name string) error {
	if err := f.step(); err != nil {
		return err
	}
	return f.Simulator.Unlink(ctx, name)
}

func (f *failing) SyncDir(ctx context.Context, name string) error {
	if err := f.step(); err != nil {
		return err
	}
	return f.Simulator.SyncDir(ctx, name)
}

type failingFile struct {
	vfs.File
	d *failing
}

func (f failingFile) Stat(ctx context.Context) (vfs.Info, error) {
	return f.File.(vfs.Statter).Stat(ctx)
}

func (f failingFile) WriteAt(ctx context.Context, p []byte, at int64) (int, error) {
	if err := f.d.step(); err != nil {
		return 0, err
	}
	return f.File.WriteAt(ctx, p, at)
}

func (f failingFile) Sync(ctx context.Context) error {
	if err := f.d.step(); err != nil {
		return err
	}
	return f.File.Sync(ctx)
}

// The power goes at each step of each write. What is there then is a beginning of what was
// to be kept, never shorter than what Keep had confirmed, and the same Keep completes it.
// The second cut hits the completion.
func TestAPowerCutLeavesABeginning(t *testing.T) {
	want := evidence()
	parts := map[int]bool{}
	for _, loss := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear, vfs.Random} {
		for at := 1; ; at++ {
			d := disk(t, uint64(at), loss) //nolint:gosec // small
			s := open(t, d, Limits{})
			if err := s.Keep(t.Context(), want[:1]); err != nil {
				t.Fatal(err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			confirmed, cut := 1, false
			for _, second := range []int{at, 1 + at%5, 0} {
				f := &failing{Simulator: d}
				s = open(t, f, Limits{})
				got := load(t, s) // the reader in between
				if len(got) < confirmed || len(got) > len(want) || !reflect.DeepEqual(got, want[:len(got)]) {
					t.Fatalf("loss %d, cut %d: %d records, %d were confirmed: %+v", loss, at, len(got), confirmed, got)
				}
				parts[len(got)] = true
				f.at, f.ops = second, 0
				err := s.Keep(t.Context(), want)
				switch {
				case err == nil:
					confirmed = len(want)
				case !errors.Is(err, errCut) || !errors.Is(err, ErrUncertain):
					t.Fatal(err)
				default:
					cut = true
					if again := s.Keep(t.Context(), want); !errors.Is(again, ErrUncertain) {
						t.Fatalf("a store goes on after a failed write: %v", again)
					}
					if _, err := s.Load(t.Context()); !errors.Is(err, ErrUncertain) {
						t.Fatalf("a store is read after a failed write: %v", err)
					}
				}
				d.Crash()
			}
			if got := load(t, open(t, d, Limits{})); !reflect.DeepEqual(got, want) {
				t.Fatalf("loss %d, cut %d: at the end %+v", loss, at, got)
			}
			if !cut {
				break
			}
			if at > 100 {
				t.Fatal("the cuts do not end")
			}
		}
	}
	for n := 1; n <= len(want); n++ {
		if !parts[n] {
			t.Errorf("no cut left %d records", n)
		}
	}
}

// Whatever is not exactly what was kept refuses the store.
func TestDamagedEvidenceIsRefused(t *testing.T) {
	for name, damage := range map[string]func(ctx context.Context, d *vfs.Simulator, names []string) error{
		"the first record is gone": func(ctx context.Context, d *vfs.Simulator, names []string) error {
			return d.Unlink(ctx, path.Join(dir, names[0]))
		},
		"one in the middle is gone": func(ctx context.Context, d *vfs.Simulator, names []string) error {
			return d.Unlink(ctx, path.Join(dir, names[2]))
		},
		"a changed byte": func(ctx context.Context, d *vfs.Simulator, names []string) error {
			return write(ctx, d, path.Join(dir, names[0]), []byte{0xff}, 60)
		},
		"a longer file": func(ctx context.Context, d *vfs.Simulator, names []string) error {
			return write(ctx, d, path.Join(dir, names[3]), []byte{0}, 200)
		},
		"a strange file": func(ctx context.Context, d *vfs.Simulator, _ []string) error {
			return write(ctx, d, path.Join(dir, "note"), []byte{1}, 0)
		},
		"another order": func(ctx context.Context, d *vfs.Simulator, names []string) error {
			return d.Rename(ctx, path.Join(dir, names[3]), path.Join(dir, "00000009"+names[3][digits:]))
		},
		"a number twice": func(ctx context.Context, d *vfs.Simulator, names []string) error {
			return d.Rename(ctx, path.Join(dir, names[3]), path.Join(dir, "00000001"+names[3][digits:]))
		},
	} {
		d := disk(t, 1, vfs.Lose)
		s := open(t, d, Limits{})
		if err := s.Keep(t.Context(), evidence()); err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(damage(t.Context(), d, slices.Clone(s.names)), s.Close()); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := Open(t.Context(), d, dir, Limits{}); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: %v", name, err)
		}
		if l, err := d.LockDir(t.Context(), dir); err != nil {
			t.Errorf("%s: the refused store keeps its lock: %v", name, err)
		} else {
			_ = l.Close()
		}
	}
}

func write(ctx context.Context, d *vfs.Simulator, name string, p []byte, at int64) error {
	f, err := d.Open(ctx, name, os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteAt(ctx, p, at)
	return errors.Join(err, f.Close())
}

func TestLimitsAndBadRecordsWriteNothing(t *testing.T) {
	want, at := evidence(), uint64(3)
	for name, c := range map[string]struct {
		limits Limits
		keep   []origintxn.Equivalent
		want   error
	}{
		"too many":            {Limits{Records: 3}, want, ErrFull},
		"too large":           {Limits{Bytes: 900}, want, ErrFull},
		"a place with frames": {Limits{}, append(slices.Clone(want), origintxn.Equivalent{Authority: record.Hash{1}, Missing: record.UUID{1}, EndsAt: &at, Frames: [][]byte{{1}}}), nil},
		"an empty frame":      {Limits{}, append(slices.Clone(want), origintxn.Equivalent{Authority: record.Hash{1}, Missing: record.UUID{1}, Frames: [][]byte{{}}}), nil},
		"no authority":        {Limits{}, append(slices.Clone(want), origintxn.Equivalent{Missing: record.UUID{1}}), nil},
	} {
		s := open(t, disk(t, 1, vfs.Lose), c.limits)
		if err := s.Keep(t.Context(), c.keep); err == nil || c.want != nil && !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
		if got := load(t, s); len(got) != 0 {
			t.Errorf("%s: %d records were written", name, len(got))
		}
		if err := s.Keep(t.Context(), want[:1]); err != nil {
			t.Errorf("%s: the store does not go on: %v", name, err)
		}
	}
	s := open(t, disk(t, 1, vfs.Lose), Limits{})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.Keep(ctx, want); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: %v", err)
	}
	if err := s.Keep(t.Context(), want); err != nil {
		t.Fatalf("after a canceled call: %v", err)
	}
}

func TestJoinOfStores(t *testing.T) {
	want := evidence()
	nine := uint64(9)
	want[2].EndsAt = &nine // a recovery ends an authority at one place
	got, err := Join(want[:2], want, nil, want[1:])
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("joined %+v: %v", got, err)
	}
	other := want[3]
	ten := uint64(10)
	other.EndsAt = &ten
	if _, err := Join(want, []origintxn.Equivalent{other}); !errors.Is(err, ErrDiffer) {
		t.Fatalf("another place: %v", err)
	}
	other.Authority = record.Hash{8}
	if _, err := Join(want, []origintxn.Equivalent{other}); err != nil {
		t.Fatalf("a place of another authority: %v", err)
	}
}

func TestKeepsOnARealDisk(t *testing.T) {
	root, err := vfs.NewOS(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	s := open(t, root, Limits{})
	if err := errors.Join(s.Keep(t.Context(), evidence()), s.Close()); err != nil {
		t.Fatal(err)
	}
	if got := load(t, open(t, root, Limits{})); !reflect.DeepEqual(got, evidence()) {
		t.Fatalf("read back %+v", got)
	}
}

// Every record has one encoding, and no bytes make decode panic or take too much.
func FuzzDecode(f *testing.F) {
	for _, e := range evidence() {
		raw, err := encode(e)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(raw)
		f.Add(raw[:len(raw)-1])
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		e, err := decode(slices.Clone(raw))
		if err != nil {
			return
		}
		if again, err := encode(e); err != nil || !bytes.Equal(again, raw) {
			t.Fatalf("%x is not the encoding of what it decodes to: %v", raw, err)
		}
	})
}
