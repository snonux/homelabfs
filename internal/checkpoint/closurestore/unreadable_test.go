package closurestore

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// Task 9d5, slice 6c5c2: files that the disk cannot give, bounded copies, and a pointer of
// another closure.

// badBlock is the witness with one file, by its identity and not by its name, that cannot be
// read: as a file with a bad block, it stays so under every name.
type badBlock struct {
	*witness
	file uint64
	err  error
}

type badFile struct {
	vfs.File
	d *badBlock
}

func (d *badBlock) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	f, err := d.witness.Open(ctx, name, flag, mode)
	if err != nil {
		return nil, err
	}
	return badFile{f, d}, nil
}

func (f badFile) Stat(ctx context.Context) (vfs.Info, error) { return f.File.(vfs.Statter).Stat(ctx) }

func (f badFile) ReadAt(ctx context.Context, p []byte, off int64) (int, error) {
	i, err := f.Stat(ctx)
	if err == nil && i.Identity.File == f.d.file && f.d.err != nil {
		return 0, &fs.PathError{Op: "read", Path: "x", Err: f.d.err}
	}
	return f.File.ReadAt(ctx, p, off)
}

func (d *badBlock) Link(ctx context.Context, from, to string) error {
	return d.do("link", func() error { return d.Simulator.Link(ctx, from, to) })
}

// breaks makes the file name of the fixture unreadable with err.
func (f *fixture) breaks(name string, err error) *badBlock {
	f.t.Helper()
	i, statErr := f.w.Stat(f.t.Context(), f.s.dir+"/"+name)
	if statErr != nil {
		f.t.Fatal(statErr)
	}
	d := &badBlock{witness: f.w, file: i.Identity.File, err: err}
	f.s.b = d
	return d
}

// kept returns the names of the damaged files that are kept.
func (f *fixture) kept() (out []string) {
	for name := range f.files() {
		if strings.HasPrefix(name, damagedPrefix) {
			out = append(out, name)
		}
	}
	return out
}

// reopens is heals over the disk d.
func (f *fixture) reopens(d *badBlock, known Known) error {
	f.t.Helper()
	if err := f.s.Close(); err != nil {
		f.t.Fatal(err)
	}
	s, err := OpenHealing(f.t.Context(), d, id(1), id(9), known, nil)
	if err == nil {
		f.s = s
	}
	return err
}

func TestUnreadableIsHealedInTheThirdPass(t *testing.T) {
	for _, target := range []string{"artifact", "manifest", "manifest before"} {
		t.Run(target, func(t *testing.T) {
			f, name, heal := healingFixture(t, vfs.Config{}, target)
			right := f.files()[name]
			var told []error
			f.s.heal.told = func(err error) { told = append(told, err) }
			d := f.breaks(name, syscall.EIO)
			fails := func(passes int) {
				t.Helper()
				for range passes {
					f.s.NextPass()
					for range 4 { // however often one pass reads it
						f.unchanged(heal, syscall.EIO)
						if err := heal(); errors.Is(err, ErrUnreadable) {
							t.Fatal(err)
						}
					}
				}
			}
			fails(2)
			d.err = nil // one whole read in between: it was a passing fault
			if err := heal(); err != nil || len(told) != 0 {
				t.Fatal(err, told)
			}
			d.err = syscall.EIO
			fails(2)
			f.s.NextPass()
			if err := heal(); err != nil || f.files()[name] != right {
				t.Fatal(err)
			}
			kept := f.kept()
			if len(kept) != 1 || f.files()[kept[0]] != right || len(told) != 1 || !errors.Is(told[0], ErrHealing) || !strings.Contains(told[0].Error(), name+" failed in 3 passes") || !strings.HasSuffix(told[0].Error(), "kept of it is "+kept[0]) {
				t.Fatalf("kept %v, told %v", kept, told)
			}
			for _, n := range []string{name, kept[0]} {
				if i, err := f.w.Stat(t.Context(), f.s.dir+"/"+n); err != nil || i.Links != 1 || (i.Identity.File == d.file) != (n == kept[0]) {
					t.Fatalf("%s: %+v %v", n, i, err)
				}
			}
			f.open()
			f.wantWhole("healed", 13)
		})
	}
}

// The file that a healing wrote gets three passes of its own: one failed read of it, right
// after the rename or later, does not make it unreadable.
func TestHealedFileIsCountedAnew(t *testing.T) {
	for _, target := range []string{"artifact", "manifest", "manifest before"} {
		f, name, heal := healingFixture(t, vfs.Config{}, target)
		d := f.breaks(name, syscall.EIO)
		for range 2 {
			f.s.NextPass()
			f.unchanged(heal, syscall.EIO)
		}
		f.s.NextPass()
		if err := heal(); err != nil {
			t.Fatal(err)
		}
		i, err := f.w.Stat(t.Context(), f.s.dir+"/"+name)
		if err != nil {
			t.Fatal(err)
		}
		d.file = i.Identity.File
		for pass := range 3 {
			f.s.NextPass()
			_, _, err := f.s.sum(t.Context(), name)
			if !errors.Is(err, syscall.EIO) || errors.Is(err, ErrUnreadable) != (pass == 2) {
				t.Fatalf("%s: pass %d after the healing: %v", target, pass+1, err)
			}
		}
	}
}

// The count goes over to the next store of the same process, whose open is a pass too.
func TestUnreadableIsCountedOverReopenedStores(t *testing.T) {
	f, name, _ := healingFixture(t, vfs.Config{}, "manifest")
	right := f.files()[name]
	d := f.breaks(name, syscall.EIO)
	known := f.s.Known()
	for pass := range 3 {
		err := f.reopens(d, known)
		if (err == nil) != (pass == 2) || err != nil && !errors.Is(err, syscall.EIO) {
			t.Fatalf("pass %d: %v", pass+1, err)
		}
	}
	if f.files()[name] != right || len(f.kept()) != 1 {
		t.Fatal("not healed at the open")
	}
}

// What does not say that the disk cannot give the bytes is never healed, however often it
// comes; nor is CURRENT, whose name says nothing about its bytes; nor does a store without
// healing write.
func TestUnreadableIsNotEveryError(t *testing.T) {
	for _, err := range []error{syscall.EACCES, syscall.EPERM, syscall.ENXIO, syscall.EINTR, fs.ErrNotExist, context.DeadlineExceeded, errInjected} {
		f, name, heal := healingFixture(t, vfs.Config{}, "artifact")
		f.breaks(name, err)
		for range 5 {
			f.s.NextPass()
			f.unchanged(heal, err)
		}
	}
	f, _, point := healingFixture(t, vfs.Config{}, "pointer")
	d := f.breaks(pointerName, syscall.EIO)
	for range 5 {
		f.s.NextPass()
		f.unchanged(point, syscall.EIO)
		if err := point(); errors.Is(err, ErrUnreadable) {
			t.Fatal(err) // it would say that the pointer may be written again
		}
	}
	f.unchanged(func() error { return f.reopens(d, f.s.Known()) }, syscall.EIO)

	f, name, _ := healingFixture(t, vfs.Config{}, "artifact")
	data := []byte(f.files()[name])
	f.open()
	f.breaks(name, syscall.EIO)
	for range 5 {
		f.s.NextPass()
		f.unchanged(func() error { _, err := f.s.Put(t.Context(), data); return err }, syscall.EIO)
	}
	// Another mode, a second link and a missing file stay what they were, also for a file
	// that failed often enough.
	f, name, heal := healingFixture(t, vfs.Config{}, "manifest")
	f.breaks(name, syscall.EIO)
	for range 2 {
		f.s.NextPass()
		f.unchanged(heal, syscall.EIO)
	}
	f.s.NextPass()
	f.w.meta = func(i vfs.Info) vfs.Info { i.Mode = 0o644; return i }
	f.unchanged(heal, ErrCorrupt)
	f.w.meta = func(i vfs.Info) vfs.Info { i.Links = 2; return i }
	f.unchanged(heal, ErrCorrupt)
	f.w.meta = nil
	if err := f.w.Unlink(t.Context(), f.s.dir+"/"+name); err != nil {
		t.Fatal(err)
	}
	f.unchanged(heal, fs.ErrNotExist)
}

// One failed step, or one whose result is lost, alone or with a crash: the name has the old
// file or the right one, a second link never stays, and the healing can be repeated. After a
// crash a new lifetime, which knows nothing, opens the store as it would have before.
func TestUnreadableHealingFailureAtEveryStep(t *testing.T) {
	halves := 0
	for _, target := range []string{"artifact", "manifest", "manifest before"} {
		for seed := range uint64(12) {
			for _, crash := range []bool{false, true} {
				for _, lost := range []bool{false, true} {
					c := vfs.Config{NamespaceLoss: []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Random}[seed%3], Seed: seed}
					steps := 0
					for failUnreadable(t, c, target, crash, lost, steps, &halves) {
						steps++
					}
					if steps != 6 { // create, write, sync, link, rename, sync of the directory
						t.Fatalf("%d steps", steps)
					}
				}
			}
		}
	}
	if halves == 0 {
		t.Fatal("no crash left a second link: the test tests nothing")
	}
}

// failUnreadable reports false when the healing has no step k.
func failUnreadable(t *testing.T, c vfs.Config, target string, crash, lost bool, k int, halves *int) bool {
	t.Helper()
	f, name, heal := healingFixture(t, c, target)
	d := f.breaks(name, syscall.EIO)
	for range unreadPasses - 1 {
		f.s.NextPass()
		f.unchanged(heal, syscall.EIO)
	}
	f.s.NextPass()
	seen, down := 0, false
	hook := func(string) error {
		if seen++; seen == k+1 || down {
			down = crash
			return errInjected
		}
		return nil
	}
	if lost {
		f.w.after = hook
	} else {
		f.w.step = hook
	}
	err := heal()
	f.w.step, f.w.after = nil, nil
	if seen <= k {
		if err != nil {
			t.Fatal(err)
		}
		return false
	}
	if errors.Is(err, ErrUncertain) || err != nil && !errors.Is(err, errInjected) {
		t.Fatalf("step %d: %v", k, err)
	}
	path, known := f.s.dir+"/"+name, f.s.Known()
	if crash {
		f.w.Crash()
		if i, err := f.w.Stat(t.Context(), path); err != nil {
			t.Fatalf("step %d: the file is gone: %v", k, err)
		} else if i.Links > 1 {
			*halves++
		}
		if err := f.reopens(d, Known{}); (err != nil) != (target == "manifest" && f.isBad(d, path)) {
			t.Fatalf("step %d: a new lifetime: %v", k, err)
		}
		if err := f.reopens(d, known); err != nil && !errors.Is(err, syscall.EIO) {
			t.Fatalf("step %d: %v", k, err)
		}
	}
	for range unreadPasses {
		if f.s.NextPass(); err != nil {
			err = heal()
		}
	}
	if err != nil || f.isBad(d, path) {
		t.Fatalf("step %d, again: %v", k, err)
	}
	for _, n := range append(f.kept(), name) {
		if i, err := f.w.Stat(t.Context(), f.s.dir+"/"+n); err != nil || i.Links != 1 {
			t.Fatalf("step %d: %s: %+v %v", k, n, i, err)
		}
	}
	f.w.Crash()
	f.open()
	f.wantWhole(fmt.Sprintf("step %d", k), 13)
	return true
}

func (f *fixture) isBad(d *badBlock, path string) bool {
	i, err := f.w.Stat(f.t.Context(), path)
	return err != nil || i.Identity.File == d.file
}

// A cancellation between the link and the rename: the next call takes the second name back,
// so the file is not refused for its links.
func TestUnreadableHealingCanceled(t *testing.T) {
	f, name, heal := healingFixture(t, vfs.Config{}, "manifest")
	f.breaks(name, syscall.EIO)
	for range 2 {
		f.s.NextPass()
		f.unchanged(heal, syscall.EIO)
	}
	f.s.NextPass()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.w.after = func(op string) error {
		if op == "link" {
			cancel()
		}
		return nil
	}
	if err := f.s.Mend(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	f.w.after = nil
	if err := f.s.ready(t.Context()); err != nil || len(f.kept()) != 0 || len(f.temps()) != 0 {
		t.Fatalf("%v, kept %v", err, f.kept())
	}
	if err := heal(); err != nil || len(f.kept()) != 1 {
		t.Fatal(err, f.kept())
	}
}

// noLinks is a backend without second names.
type noLinks struct{ Backend }

// Four damaged files are kept in a store, whatever they are of; of later ones only the log
// tells. They are healed all the same, as is one that cannot be linked aside.
func TestKeptFilesAreBounded(t *testing.T) {
	f, name, heal := healingFixture(t, vfs.Config{}, "artifact")
	right := f.files()[name]
	var told []error
	f.s.heal.told = func(err error) { told = append(told, err) }
	for i := range 7 {
		f.overwrite(name, fmt.Appendf(nil, "other bytes %d", i))
		if err := heal(); err != nil || f.files()[name] != right {
			t.Fatal(err)
		}
		if want := min(i+1, 4); len(f.kept()) != want || len(told) != i+1 || strings.Contains(told[i].Error(), "kept of it is nothing") != (i >= 4) {
			t.Fatalf("damage %d: kept %v, told %v", i, f.kept(), told[i])
		}
	}
	unread := func() {
		t.Helper()
		d := f.breaks(name, syscall.EIO)
		for range 2 {
			f.s.NextPass()
			f.unchanged(heal, syscall.EIO)
		}
		f.s.NextPass()
		f.s.b = d
		if err := heal(); err != nil || f.files()[name] != right || f.isBad(d, f.s.dir+"/"+name) || !strings.Contains(told[len(told)-1].Error(), "kept of it is nothing") {
			t.Fatal(err, told[len(told)-1])
		}
	}
	unread()
	if len(f.kept()) != 4 {
		t.Fatal(f.kept())
	}
	for _, k := range f.kept()[1:] {
		if err := f.w.Unlink(t.Context(), f.s.dir+"/"+k); err != nil {
			t.Fatal(err)
		}
	}
	d := f.breaks(name, syscall.EIO)
	f.s.b = noLinks{d}
	for range 3 {
		f.s.NextPass()
		_ = heal()
	}
	if last := told[len(told)-1].Error(); f.isBad(d, f.s.dir+"/"+name) || len(f.kept()) != 1 || !strings.HasSuffix(last, "nothing: "+errNoLink.Error()) {
		t.Fatal(last, f.kept())
	}
}

// A kept file that cannot even be listed does not shut the store.
func TestKeptFilesDoNotShutTheStore(t *testing.T) {
	f, _, _ := healingFixture(t, vfs.Config{}, "artifact")
	known := f.s.Known()
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := OpenHealing(t.Context(), noList{f.w}, id(1), id(9), known, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.s = s
}

type noList struct{ *witness }

func (noList) OpenDir(context.Context, string) (vfs.Dir, error) { return nil, syscall.EIO }

// A pointer of another closure is refused by a publication too, with the key or without it.
func TestPublishKeepsThePointerOfAnotherClosure(t *testing.T) {
	for _, healing := range []bool{true, false} {
		f, _, _ := healingFixture(t, vfs.Config{}, "pointer")
		if !healing {
			f.open()
		}
		f.append(6)
		foreign := string(pointer{cluster: id(1), closure: id(8)}.encode())
		f.overwrite(pointerName, []byte(foreign))
		if err := f.checkpoint(t.Context()); !errors.Is(err, errForeign) || errors.Is(err, ErrUncertain) || f.files()[pointerName] != foreign {
			t.Fatalf("healing %v: %v", healing, err)
		}
		if len(f.temps()) != 0 || f.s.heal != nil && f.s.heal.next != nil {
			t.Fatal("something is left of it")
		}
		f.overwrite(pointerName, []byte(flipped(foreign))) // damaged, it is nobody's
		if err := f.checkpoint(t.Context()); err != nil {
			t.Fatal(err)
		}
		f.open()
		f.wantWhole("published over damage", f.last())
	}
}

func TestPointerOfAnotherClosureStays(t *testing.T) {
	for how, foreign := range map[string]pointer{
		"cluster":     {cluster: id(2), closure: id(9)},
		"closure":     {cluster: id(1), closure: id(8)},
		"same digest": {cluster: id(1), closure: id(8)},
	} {
		f, _, point := healingFixture(t, vfs.Config{}, "pointer")
		if how == "same digest" {
			foreign.digest, foreign.length = f.s.current.Digest, uint64(len(f.s.current.Object))
		}
		f.overwrite(pointerName, foreign.encode())
		before := f.files()
		f.unchanged(point, errForeign)
		f.unchanged(func() error { return f.heals(f.s.Known(), nil) }, errForeign)
		if !maps.Equal(before, f.files()) {
			t.Fatal(how)
		}
	}
}
