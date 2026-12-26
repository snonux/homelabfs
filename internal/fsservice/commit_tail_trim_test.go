package fsservice

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The background check beside the journal trim. A test runs the check itself, on
// its own goroutine, and changes the journal from inside it: right before the
// check opens a file. So nothing here waits for two things to meet.

// checkerKey marks the context of the check that a test runs.
type checkerKey struct{}

// checkedSource calls opening before the test's own check opens a file.
type checkedSource struct {
	storage.Filesystem
	opening func(name string)
}

func (s *checkedSource) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	if ctx.Value(checkerKey{}) != nil && s.opening != nil {
		s.opening(name)
	}
	return s.Filesystem.Open(ctx, name, flag, perm)
}

// trimTail is a volume that trims its journal, with small segments.
type trimTail struct {
	*fixture
	src *checkedSource
	sim *vfs.Simulator
	n   int
	w   func()
}

func newTrimTail(t *testing.T, interval int64, pass time.Duration) *trimTail {
	t.Helper()
	f := setup(t, "sim")
	x := &trimTail{fixture: f, sim: f.c.Source.(*vfs.Simulator), src: &checkedSource{Filesystem: &harmedSource{Filesystem: f.c.Source}}}
	f.c.Source = x.src
	f.c.Storage.Reuse, f.c.Storage.Trim = true, true
	f.c.Storage.IntervalBytes = interval
	f.c.Segment.MaximumBytes = 4 << 10
	f.c.PrefixCheck = PrefixCheck{Pass: pass, BusyInterval: time.Millisecond} // a pass that is due at once is quick
	f.start()
	h := f.create(f.c.Storage.Root, "f").Handle
	x.w = func() { x.n++; f.writeCommit(h, x.n) }
	return x
}

func (x *trimTail) checker() context.Context {
	return context.WithValue(x.t.Context(), checkerKey{}, true)
}

// pins are the verified segments, oldest first.
func (x *trimTail) pins() (all []segment.VerifiedSegment) {
	t := &x.service.tail
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := range t.cursor.VerifiedSegments() {
		v, _ := t.cursor.Verified(i)
		all = append(all, v)
	}
	return all
}

// commitUntil commits until done, each time with its checkpoint and trim ended.
func (x *trimTail) commitUntil(what string, done func() bool) {
	x.t.Helper()
	for range 2000 {
		if done() {
			return
		}
		x.w()
		x.service.applied.Store.WaitTrimmed()
	}
	x.t.Fatalf("2000 commits without %s", what)
}

func (x *trimTail) gone(name string) bool {
	_, err := x.sim.Stat(x.t.Context(), name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		x.t.Fatal(err)
	}
	return err != nil
}

// TestPrefixCheckRenamedThenTrimmed: one check of a segment finds its file
// missing twice. First the SEAL renames it, then, before the check has opened the
// new name, a trim unlinks it. Nobody damaged the journal, but the check forgave
// only one missing file and stopped the volume for good with
// "journal-prefix-check-failed" (found under load by storagecrash
// TestTornTailRepairPowerCut).
func TestPrefixCheckRenamedThenTrimmed(t *testing.T) {
	x := newTrimTail(t, 1<<10, time.Hour)
	first := x.pins()[0]
	if first.Sealed {
		t.Fatalf("fixture: the first segment is sealed: %+v", first)
	}
	var opened []string
	x.src.opening = func(name string) {
		opened = append(opened, name)
		x.commitUntil("the end of "+name, func() bool { return x.gone(name) })
	}
	if err := x.service.checkSegment(x.checker(), first.First, noWait); err != nil {
		t.Fatalf("check of a segment that was renamed and then trimmed: %v", err)
	}
	if len(opened) != 2 || opened[0] != first.Name || opened[1] == first.Name {
		t.Fatalf("the check opened %v, want the open and then the sealed name", opened)
	}
	if x.service.Trim().Removed == 0 || x.pins()[0].First == first.First {
		t.Fatalf("no trim: %+v", x.service.Trim())
	}
	x.src.opening = nil
	x.w()
	if s := x.service.Status(); s.State != Serving {
		t.Fatalf("status %+v", s)
	}
}

// TestPrefixCheckTrimLeavesNoSegmentOut: a trim takes the oldest segments while a
// pass is at a later one. Every segment that was there when the pass began and
// still is must be read in it: damage is to be found within two passes.
func TestPrefixCheckTrimLeavesNoSegmentOut(t *testing.T) {
	x := newTrimTail(t, 16<<10, time.Hour)
	x.commitUntil("five segments", func() bool { return len(x.pins()) >= 5 })
	before := x.pins()
	at, removed := before[len(before)-2], x.service.Trim().Removed
	opened := map[string]bool{}
	x.src.opening = func(name string) {
		opened[name] = true
		if name == at.Name {
			x.commitUntil("a trim", func() bool { return x.service.Trim().Removed > removed })
		}
	}
	// The pass began long ago, so every piece is due.
	if _, done, err := x.service.prefixPass(x.checker(), time.Now().Add(-2*time.Hour)); err != nil || !done {
		t.Fatalf("pass: done %t, %v", done, err)
	}
	if x.service.Trim().Removed == removed {
		t.Fatal("no trim during the pass")
	}
	began := map[uint64]bool{}
	for _, v := range before {
		began[v.First] = true
	}
	kept := 0
	for _, v := range x.pins() {
		if !began[v.First] {
			continue
		}
		kept++
		if !opened[v.Name] {
			t.Errorf("segment %s was there all the time, and the pass did not read it", v.Name)
		}
	}
	if kept == 0 {
		t.Fatal("fixture: the trim left no segment of the pass")
	}
}

// TestPrefixCheckDamageAfterRename: that a missing file is tried again excuses
// nothing. The segment is renamed inside the check, and what is under its new name
// is gone or changed.
func TestPrefixCheckDamageAfterRename(t *testing.T) {
	for kind, harm := range segmentHarm {
		t.Run(kind, func(t *testing.T) {
			x := newTrimTail(t, 1<<20, time.Hour) // no checkpoint is due, so no trim
			first := x.pins()[0]
			opened := 0
			x.src.opening = func(name string) {
				if opened++; opened == 1 {
					x.commitUntil("a SEAL", func() bool { return x.gone(name) })
					harm(x, x.pins()[0].Name)
				}
			}
			if err := x.service.checkSegment(x.checker(), first.First, noWait); !errors.Is(err, segment.ErrPrefixChanged) {
				t.Fatalf("check of a %s segment: %v, want ErrPrefixChanged", kind, err)
			}
			if opened != 2 {
				t.Fatalf("the check opened %d files, want 2", opened)
			}
		})
	}
}

// TestPrefixCheckDamageAfterTrim: the running check of a volume that has trimmed
// stops it when a retained segment is missing or changed.
func TestPrefixCheckDamageAfterTrim(t *testing.T) {
	for kind, harm := range segmentHarm {
		t.Run(kind, func(t *testing.T) {
			x := newTrimTail(t, 1<<10, 20*time.Millisecond)
			x.commitUntil("a trim that leaves a sealed segment", func() bool {
				return x.service.Trim().Removed > 0 && x.pins()[0].Sealed
			})
			if s := x.service.Status(); s.State != Serving {
				t.Fatalf("before the damage: %+v", s)
			}
			harm(x, x.pins()[0].Name)
			if !waitFor(func() bool { return x.service.State() == Blocked }, progressHang) {
				t.Fatalf("a %s segment did not stop the volume", kind)
			}
			if s := x.service.Status(); s.WaitReason != "journal-prefix-check-failed" {
				t.Fatalf("status %+v", s)
			}
		})
	}
}

var segmentHarm = map[string]func(x *trimTail, name string){
	"missing": func(x *trimTail, name string) {
		if err := x.sim.Unlink(x.t.Context(), name); err != nil {
			x.t.Fatal(err)
		}
	},
	"changed": func(x *trimTail, name string) {
		f, err := x.sim.Open(x.t.Context(), name, os.O_RDWR, 0)
		if err != nil {
			x.t.Fatal(err)
		}
		b := []byte{0}
		if _, err = f.ReadAt(x.t.Context(), b, 200); err == nil {
			b[0] ^= 0x5a
			_, err = f.WriteAt(x.t.Context(), b, 200)
		}
		if err = errors.Join(err, f.Close()); err != nil {
			x.t.Fatal(err)
		}
	},
}
