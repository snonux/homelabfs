package apply

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The crash tests that the proposal "a start without trim syncs less" asks for
// (docs/spec/Durability/06-old-workspaces.md, task 6m5). They hold with the replay as it is, which
// syncs each object, and with the one that is proposed: there powerFS leaves out the syncs of the
// objects, as the replay would. They change nothing in the product.

var errPower = errors.New("the power is off")

// power goes off after a number of changes or syncs over all roots of a workspace.
type power struct {
	left  int // -1: never
	calls int
	lazy  bool // the syncs of objects are left out
}

func (p *power) on() error {
	if p.left == 0 {
		return errPower
	}
	return nil
}

func (p *power) did(err error) error {
	if p.calls++; p.left > 0 {
		p.left--
	}
	return errors.Join(err, p.on())
}

type powerFS struct {
	storage.Filesystem
	p *power
}

func ofObjects(name string) bool { return name == "objects" || strings.HasPrefix(name, "objects/") }

func (f powerFS) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	if err := f.p.on(); err != nil {
		return nil, err
	}
	file, err := f.Filesystem.Open(ctx, name, flag, perm)
	if err != nil {
		return nil, err
	}
	return powerFile{file, f.p, ofObjects(name)}, nil
}

func (f powerFS) change(do func() error) error {
	if err := f.p.on(); err != nil {
		return err
	}
	if err := do(); err != nil {
		return err
	}
	return f.p.did(nil)
}

func (f powerFS) Rename(ctx context.Context, a, b string) error {
	return f.change(func() error { return f.Filesystem.Rename(ctx, a, b) })
}
func (f powerFS) Mkdir(ctx context.Context, name string, perm fs.FileMode) error {
	return f.change(func() error { return f.Filesystem.Mkdir(ctx, name, perm) })
}
func (f powerFS) Unlink(ctx context.Context, name string) error {
	return f.change(func() error { return f.Filesystem.Unlink(ctx, name) })
}
func (f powerFS) SyncDir(ctx context.Context, name string) error {
	if f.p.lazy && ofObjects(name) {
		return f.p.on()
	}
	return f.change(func() error { return f.Filesystem.SyncDir(ctx, name) })
}

type powerFile struct {
	vfs.File
	p      *power
	object bool
}

func (f powerFile) WriteAt(ctx context.Context, b []byte, off int64) (int, error) {
	if err := f.p.on(); err != nil {
		return 0, err
	}
	n, err := f.File.WriteAt(ctx, b, off)
	return n, f.p.did(err)
}
func (f powerFile) Truncate(ctx context.Context, size int64) error {
	if err := f.p.on(); err != nil {
		return err
	}
	return f.p.did(f.File.Truncate(ctx, size))
}
func (f powerFile) Sync(ctx context.Context) error {
	if err := f.p.on(); err != nil || f.p.lazy && f.object {
		return err
	}
	return f.p.did(f.File.Sync(ctx))
}

// lossModes is what a power cut can do to what was not synced.
func lossModes() (modes []vfs.Config) {
	for _, data := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear, vfs.Random} {
		for _, names := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Random} {
			modes = append(modes, vfs.Config{Seed: 65, DataLoss: data, NamespaceLoss: names})
		}
	}
	return modes
}

func bare(t *testing.T, root storage.Filesystem) bool {
	t.Helper()
	d, err := root.(vfs.Discovery).OpenDir(t.Context(), ".")
	if err != nil {
		t.Fatal(err)
	}
	page, _ := d.ReadDir(t.Context(), 1)
	if err = d.Close(); err != nil {
		t.Fatal(err)
	}
	return len(page) == 0
}

// TestPowerCutAtEachChangeOfAReplay cuts the power after each change and each sync of a replay,
// loses, keeps or tears what was not synced, and starts again. A new workspace has everything. And
// the workspace that was cut is never taken for a whole one: a replay into it is refused, but when
// nothing at all is left of it, and then it is built from the journal like a new one.
func TestPowerCutAtEachChangeOfAReplay(t *testing.T) {
	for _, lazy := range []bool{false, true} {
		t.Run(fmt.Sprintf("syncs left out %v", lazy), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, "sim")
			f.history()
			cuts, refused, again := 0, 0, 0
			for _, mode := range lossModes() {
				for n := 1; ; n++ {
					p := &power{left: n, lazy: lazy}
					mode.Seed++
					roots := [3]storage.Filesystem{fresh(t, "sim", mode), fresh(t, "sim", mode), fresh(t, "sim", mode)}
					_, err := f.replay(powerFS{roots[0], p}, powerFS{roots[1], p}, powerFS{roots[2], p}, f.config)
					if err == nil && p.left != 0 {
						break
					}
					if err != nil && !errors.Is(err, errPower) {
						t.Fatal(err)
					}
					cuts++
					for _, r := range roots {
						r.(*vfs.Simulator).Crash()
					}
					config := f.config
					config.Workspace = uid(1001)
					result, err := f.replay(fresh(t, "sim", mode), fresh(t, "sim", mode), roots[2], config)
					if err != nil {
						t.Fatalf("%+v, cut %d: %v", mode, n, err)
					}
					f.oracle(result.Store)
					empty := bare(t, roots[0]) && bare(t, roots[1])
					result, err = f.replay(roots[0], roots[1], roots[2], config)
					switch {
					case empty && err == nil:
						again++
						f.oracle(result.Store)
					case !empty && err != nil && strings.Contains(err.Error(), "fresh replay destination"):
						refused++
					default:
						t.Fatalf("%+v, cut %d: a replay into what was left (nothing: %v) says %v", mode, n, empty, err)
					}
				}
			}
			t.Logf("%d cuts, %d workspaces refused, %d were empty", cuts, refused, again)
			if cuts < 300 || refused == 0 || again == 0 {
				t.Fatal("too few")
			}
		})
	}
}

// retire makes an object, removes it and reclaims it, so that only its descriptor stays.
func (f *fixture) retire(id fsapi.ObjectID, name string) {
	f.create(name, id)
	f.write(id, 0, []byte("goes"))
	f.unlink(name)
	o := f.objects[id]
	f.next++
	f.append(uid(f.next), record.Reclaim{Object: id, ExpectedObjectRevision: o.meta.Revision, ExpectedLedgerRevision: o.ledger, Retention: f.selection.Effects[0]}, true)
	delete(f.objects, id)
}

// reopens opens the workspace with the image that APPLIED names, and says whether there is one.
func reopens(t *testing.T, f *fixture, d, j, p storage.Filesystem) (bool, error) {
	t.Helper()
	raw, err := readFile(t.Context(), p, "APPLIED", 0, progressSize)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		t.Fatal(err)
	}
	at, err := decodeProgress(raw)
	if err != nil {
		t.Fatal(err)
	}
	raw, err = readFile(t.Context(), p, imageName(at.workspace, at.index), 0, maxImageBytes(f.config))
	if err != nil {
		t.Fatal(err)
	}
	image, err := storage.DecodeImage(raw, f.config.Storage.Limits)
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(t.Context(), d, j, f.config.Storage, image)
	if err == nil {
		f.oracle(store)
	}
	return true, err
}

// TestPowerCutAtEachChangeOfASuspend: a suspend makes durable what it names. So after a cut at any
// of its changes, and right after it, a workspace with an APPLIED opens again and has everything, also
// if the replay before left out the syncs of the objects.
//
// One case does not hold with the syncs left out, and the proposal needs it: Open asks for the
// descriptor of each retired object, and Export syncs only those that live. Today the replay has synced
// it. Without that the workspace is refused, never opened with something missing. When Export syncs
// the retired ones too, the last condition here turns round.
func TestPowerCutAtEachChangeOfASuspend(t *testing.T) {
	for _, tc := range []struct{ lazy, retired bool }{{false, false}, {false, true}, {true, false}, {true, true}} {
		t.Run(fmt.Sprintf("syncs left out %v, a retired object %v", tc.lazy, tc.retired), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, "sim")
			f.history()
			if tc.retired {
				f.retire(oid(40), "retired")
			}
			opened, refused := 0, 0
			for _, mode := range lossModes() {
				for n, over := 1, false; !over; n++ {
					mode.Seed++
					p := &power{left: -1, lazy: tc.lazy}
					roots := [3]storage.Filesystem{fresh(t, "sim", mode), fresh(t, "sim", mode), fresh(t, "sim", mode)}
					result, err := f.replay(powerFS{roots[0], p}, powerFS{roots[1], p}, powerFS{roots[2], p}, f.config)
					if err != nil {
						t.Fatal(err)
					}
					p.left, p.lazy = n, false
					_, err = result.SuspendRestart(t.Context(), f.reader(), 1<<20)
					if over = err == nil; err != nil && !errors.Is(err, errPower) {
						t.Fatal(err)
					}
					for _, r := range roots {
						r.(*vfs.Simulator).Crash()
					}
					named, err := reopens(t, f, roots[0], roots[1], roots[2])
					switch {
					case over && !named:
						t.Fatalf("%+v: a suspend that ended left no APPLIED", mode)
					case named && err != nil && tc.lazy && tc.retired:
						refused++
					case err != nil:
						t.Fatalf("%+v, cut %d: APPLIED names a workspace that does not open: %v", mode, n, err)
					case named:
						opened++
					}
				}
			}
			t.Logf("%d opened, %d refused", opened, refused)
			if opened == 0 || (refused > 0) != (tc.lazy && tc.retired) {
				t.Fatalf("%d opened, %d refused", opened, refused)
			}
		})
	}
}
