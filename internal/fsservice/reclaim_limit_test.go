package fsservice

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/storage"
)

// Review 2c5-1 B1: a reclaim cites every released pin of its object, and one
// frame holds only so many. The command that takes an object's last name is
// accepted all the same: the object stays as an orphan and owes nothing.

// wornCase is one way to take the last name of an object with that many
// released pins.
type wornCase struct {
	op    fsapi.Operation
	trim  bool
	small bool // the segment, not the codec, is too small for the reclaim
	// restarted: the volume restarts before the removal, so the citations
	// come from the journal and not from memory.
	restarted bool
	// aged: checkpoints are cut by age while pins come and go, as on a slow
	// machine, so a trim drops citations before the removal.
	aged bool
}

func (c wornCase) name() string {
	return fmt.Sprintf("op%d/trim=%v/small=%v/restarted=%v/aged=%v", c.op, c.trim, c.small, c.restarted, c.aged)
}

// ageCut is longer than the age at which the store cuts a checkpoint.
const ageCut = 61 * time.Second

// retainedReleases counts the releases of id in the retained journal: what a
// reclaim of id has to cite. Inside a synctest bubble it first waits for a
// commit and trim under way.
func retainedReleases(f *fixture, id fsapi.ObjectID) int {
	f.t.Helper()
	synctest.Wait()
	s := f.service
	s.sourceCut.Lock()
	defer s.sourceCut.Unlock()
	refs, err := scannedReleases(f.t.Context(), s, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return len(refs)
}

// wearPins gives name's object n released pins, one lookup and forget each.
func wearPins(f *fixture, name string, n int) fsapi.ObjectID {
	f.t.Helper()
	var id fsapi.ObjectID
	for range n {
		id = f.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: name}).Attr.Object
		f.ok(fsapi.Command{Operation: fsapi.Forget, Object: id, Count: 1})
	}
	return id
}

// again stops f cleanly and starts it with the same settings; with Trim the
// workspace is kept, as a trimmed journal needs its checkpoint.
func again(f *fixture) {
	f.t.Helper()
	if err := f.service.Close(); err != nil {
		f.t.Fatal(err)
	}
	f.service = nil
	if f.c.Storage.Trim {
		f.counter++
		f.c.Workspace.ID = uid(f.counter)
	} else {
		f.workspace()
	}
	s, err := New(f.t.Context(), f.c)
	if err != nil {
		f.t.Fatalf("reopen: %v", err)
	}
	f.service = s
}

func orphanCount(f *fixture) int {
	f.t.Helper()
	totals, err := f.service.applied.Store.Totals(f.t.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	return totals.Orphans
}

// wornPins is a few more than one reclaim cites.
const wornPins = record.MaxArray + 4

// wornConfig is the configuration of every case: only the reclaim's own
// limits are in the way.
func wornConfig(t *testing.T, f *fixture, trim bool) {
	f.c.Segment.MaximumBytes = 1 << 20
	f.c.Segment.Recovery.Limits.Bytes = 256 << 20
	f.c.Apply.MaxFrames, f.c.Apply.MaxBytes = 131072, 256<<20
	f.c.Storage.Limits.Operations = 1 << 17
	f.c.Storage.Reuse, f.c.Storage.Trim = trim, trim
	f.c.Reclamation = localPolicy(t, f)
	f.c.ReportHistory = true
}

// makeWorn makes the object "worn" that a case removes with op, and forgets it.
func makeWorn(f *fixture, op fsapi.Operation) fsapi.ObjectID {
	f.t.Helper()
	c := fsapi.Command{Operation: fsapi.Create, Parent: f.c.Storage.Root, Name: "worn", Mode: 0o666, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}}
	if op == fsapi.Rmdir {
		c = fsapi.Command{Operation: fsapi.Mkdir, Parent: f.c.Storage.Root, Name: "worn", Mode: 0o777}
	}
	res := f.ok(c)
	if res.Handle != 0 {
		f.ok(fsapi.Command{Operation: fsapi.Release, Handle: res.Handle})
	}
	f.ok(fsapi.Command{Operation: fsapi.Forget, Object: res.Attr.Object, Count: 1})
	return res.Attr.Object
}

// wornVolume is a cleanly stopped volume with its complete journal, whose
// object "worn" has wornPins released pins. A pin costs a copy of the whole
// selection, so making them is most of the time of a case; the cases whose
// citations come from the journal start on copies of one volume.
type wornVolume struct {
	base                 string
	op                   fsapi.Operation // what will remove "worn"
	once                 sync.Once
	made                 bool
	source, reservations string
	id                   fsapi.ObjectID
}

// make makes the volume for the first case that needs it, outside that
// case's bubble, as the others wait for it here.
func (v *wornVolume) make(t *testing.T) {
	t.Helper()
	v.once.Do(func() {
		synctest.Test(t, func(t *testing.T) {
			f := setupIn(t, &fixture{t: t, backend: "os", counter: 40000, base: v.base})
			v.source, v.reservations = f.paths[0], f.paths[1]
			wornConfig(t, f, false)
			f.start()
			v.id = makeWorn(f, v.op)
			wearPins(f, "worn", wornPins)
			if err := f.service.Close(); err != nil {
				t.Fatal(err)
			}
			f.service = nil
			v.made = true
		})
	})
	if !v.made {
		t.Fatal("fixture: no worn volume")
	}
}

// copied is a fixture on a copy of v that is not started yet.
func (v *wornVolume) copied(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, backend: "os", counter: 20000, base: t.TempDir(), c: fixtureConfig("os")}
	f.c.Source, f.c.Reservations = f.fresh(), f.fresh()
	copyTree(t, v.source, f.paths[0])
	copyTree(t, v.reservations, f.paths[1])
	f.workspace()
	t.Cleanup(func() {
		if f.service != nil {
			_ = f.service.Close()
		}
	})
	return f
}

// copyTree copies the files and directories in from, with their modes, into
// the existing directory to.
func copyTree(t *testing.T, from, to string) {
	t.Helper()
	err := filepath.WalkDir(from, func(name string, d fs.DirEntry, err error) error {
		if err != nil || name == from {
			return err
		}
		rel, err := filepath.Rel(from, name)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.Mkdir(filepath.Join(to, rel), info.Mode().Perm())
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(to, rel), raw, info.Mode().Perm())
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The cases run on synctest's clock, which stands still unless the test
// sleeps: a checkpoint is cut by age where a case says so and never because
// the machine is slow.
func TestRemoveObjectWithMoreReleasesThanAReclaimCites(t *testing.T) {
	var cases []wornCase
	for _, restarted := range []bool{false, true} {
		for _, op := range []fsapi.Operation{fsapi.Unlink, fsapi.Rmdir, fsapi.RenameOp} {
			cases = append(cases, wornCase{op: op, restarted: restarted}, wornCase{op: op, restarted: restarted, trim: true})
		}
		cases = append(cases, wornCase{op: fsapi.Unlink, restarted: restarted, small: true})
	}
	for _, op := range []fsapi.Operation{fsapi.Unlink, fsapi.Rmdir, fsapi.RenameOp} {
		cases = append(cases, wornCase{op: op, trim: true, aged: true})
	}
	file := &wornVolume{base: t.TempDir(), op: fsapi.Unlink}
	dir := &wornVolume{base: t.TempDir(), op: fsapi.Rmdir}
	for _, c := range cases {
		var v *wornVolume
		if (c.restarted || c.aged) && !c.small {
			if v = file; c.op == fsapi.Rmdir {
				v = dir
			}
		}
		t.Run(c.name(), func(t *testing.T) {
			t.Parallel()
			if v != nil {
				v.make(t)
			}
			synctest.Test(t, func(t *testing.T) { removeWorn(t, c, v) })
		})
	}
}

// removeWorn is one case, on a copy of worn or, without one, on a new volume.
func removeWorn(t *testing.T, c wornCase, worn *wornVolume) {
	var f *fixture
	var id fsapi.ObjectID
	if worn != nil {
		f, id = worn.copied(t), worn.id
		wornConfig(t, f, c.trim)
		f.start()
		for i := 0; c.aged && i < 5; i++ {
			wearPins(f, "worn", 10)
			time.Sleep(ageCut) // the next command cuts
		}
	} else {
		f = &fixture{t: t, backend: "sim", counter: 20000}
		if c.trim { // only a persistent index can start on a trimmed journal
			f.backend, f.base = "os", t.TempDir()
		}
		setupIn(t, f)
		wornConfig(t, f, c.trim)
		pins := wornPins
		if c.small {
			f.c.Segment.MaximumBytes = 8 << 10
			pins = 100
		}
		f.start()
		id = makeWorn(f, c.op)
		wearPins(f, "worn", pins)
	}
	root := f.c.Storage.Root
	remove := fsapi.Command{Operation: c.op, Parent: root, Name: "worn"}
	if c.op == fsapi.RenameOp {
		a := f.create(root, "new")
		f.ok(fsapi.Command{Operation: fsapi.Release, Handle: a.Handle})
		f.ok(fsapi.Command{Operation: fsapi.Forget, Object: a.Attr.Object, Count: 1})
		remove = fsapi.Command{Operation: c.op, Parent: root, Name: "new", Destination: root, NewName: "worn"}
	}
	if c.restarted {
		again(f)
	}
	// With Trim, age cuts or a clean stop leave few enough to cite.
	trimmed := c.trim && (c.restarted || c.aged)
	retained := retainedReleases(f, id)
	if fits := retained <= record.MaxArray; !c.small && fits != trimmed {
		t.Fatalf("fixture: %d releases retained, a reclaim cites at most %d", retained, record.MaxArray)
	}
	if code := f.request(remove).Code; code != fsapi.OK {
		t.Fatalf("removal of an object with %d releases retained: %v", retained, code)
	}
	l := f.request(fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: "worn", Unreferenced: true})
	if gone := l.Code == fsapi.NotFound || c.op == fsapi.RenameOp && l.Code == fsapi.OK && l.Attr.Object != id; !gone {
		t.Fatalf("the old name after its removal: %v", l.Code)
	}
	want := 1
	if trimmed {
		want = 0
	}
	if n := orphanCount(f); n != want {
		t.Fatalf("%d orphans after the removal with %d releases retained, want %d", n, retained, want)
	}
	if n := f.service.Status().History.UnreclaimableOrphans; n != want {
		t.Fatalf("%d unreclaimable orphans reported, want %d", n, want)
	}
	if len(f.service.orphans) != 0 {
		t.Fatal("a reclaim that cannot be journaled is owed")
	}
	// The explicit sweep and later commands work with it there.
	f.ok(fsapi.Command{Operation: fsapi.Reap})
	orphanOf(f, "other")
	if n := orphanCount(f); n != want {
		t.Fatalf("%d orphans after another file came and went, want %d", n, want)
	}
	service := f.service
	again(f)
	if got := service.Status().Catalog.Totals; got.Orphans != want {
		t.Fatalf("the status after the clean stop shows %d orphans, want %d", got.Orphans, want)
	}
	if c.trim {
		want = 0 // now the start's sweep can reclaim it
	}
	if n := orphanCount(f); n != want {
		t.Fatalf("%d orphans after the last start, want %d", n, want)
	}
	if n := f.service.Status().History.UnreclaimableOrphans; n != want {
		t.Fatalf("%d unreclaimable orphans reported after the last start, want %d", n, want)
	}
	orphanOf(f, "last")
}

// Review 2c5-1 N1: a trim that moved the floor since the last command makes
// the next one compact the release list in place, after it planned the
// reclaim that cites it. The plan must hold a copy, or a citation is there
// twice and the unlink answers IO.
func TestUnlinkAfterATrimDroppedSomeReleases(t *testing.T) {
	f := setup(t, "sim")
	f.c.Storage.Reuse, f.c.Storage.Trim = true, true
	f.c.Storage.IntervalBytes = 1 << 10
	f.c.Segment.MaximumBytes = 4 << 10
	f.c.Reclamation = localPolicy(t, f)
	f.start()
	s := f.service
	h := f.create(f.c.Storage.Root, "busy").Handle
	a := f.create(f.c.Storage.Root, "a")
	f.ok(fsapi.Command{Operation: fsapi.Release, Handle: a.Handle})
	f.ok(fsapi.Command{Operation: fsapi.Forget, Object: a.Attr.Object, Count: 1})
	// pending reports a trim no command has seen yet that drops some of the
	// citations and keeps some.
	pending := func() bool {
		s.sourceCut.Lock()
		defer s.sourceCut.Unlock()
		floor, below := storage.MarkSequence(s.anchor), 0
		refs := s.releases[a.Attr.Object]
		for _, r := range refs {
			if r.Position.Sequence <= floor {
				below++
			}
		}
		return below > 0 && below < len(refs)
	}
	for i := 1; ; i++ {
		if i > 5000 {
			t.Fatal("fixture: no trim between two commands dropped some releases and kept others")
		}
		wearPins(f, "a", 1)
		f.writeCommit(h, i)
		for wait := 0; wait < 10 && !pending(); wait++ {
			time.Sleep(100 * time.Microsecond)
		}
		if pending() {
			break
		}
	}
	f.ok(fsapi.Command{Operation: fsapi.Unlink, Parent: f.c.Storage.Root, Name: "a"})
	assertCode(t, f.request(fsapi.Command{Operation: fsapi.Getattr, Object: a.Attr.Object}), fsapi.NotFound)
}

// Review 2c5-1 N6: a lookup that gets one ID and not the second for its pin
// gives the first one back.
func TestRefusedPinKeepsNoID(t *testing.T) {
	f := setup(t, "sim")
	f.start()
	a := f.create(f.c.Storage.Root, "a")
	f.ok(fsapi.Command{Operation: fsapi.Release, Handle: a.Handle})
	f.ok(fsapi.Command{Operation: fsapi.Forget, Object: a.Attr.Object, Count: 1})
	s := f.service
	allowance := s.config.Apply.MaxFrames + s.config.Limits.Reservations*2 + s.config.Limits.Handles*2
	for n := uint64(1 << 40); len(s.ids) < allowance-1; n++ {
		s.ids[uid(n)] = true
	}
	assertCode(t, f.request(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: "a"}), fsapi.NoSpace)
	if len(s.ids) != allowance-1 {
		t.Fatalf("%d IDs after a refused lookup, want %d", len(s.ids), allowance-1)
	}
}

// Any other encoding error still refuses the command: here a citation that
// is there twice, as the slice bug of 5c6985e made it.
func TestOtherReclaimEncodingErrorStillRefuses(t *testing.T) {
	f := setup(t, "sim")
	f.c.Reclamation = localPolicy(t, f)
	f.start()
	a := f.create(f.c.Storage.Root, "a")
	id := a.Attr.Object
	f.ok(fsapi.Command{Operation: fsapi.Release, Handle: a.Handle})
	f.ok(fsapi.Command{Operation: fsapi.Forget, Object: id, Count: 1})
	once := f.service.releases[id]
	f.service.releases[id] = append([]record.FrameRef{once[0]}, once...)
	ids := len(f.service.ids)
	assertCode(t, f.request(fsapi.Command{Operation: fsapi.Unlink, Parent: f.c.Storage.Root, Name: "a"}), fsapi.IO)
	if n := len(f.service.ids); n != ids {
		t.Fatalf("%d IDs after the refusal, want %d", n, ids)
	}
	f.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: "a", Unreferenced: true})
}
