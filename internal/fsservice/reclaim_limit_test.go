package fsservice

import (
	"context"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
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
}

func (c wornCase) name() string {
	return fmt.Sprintf("op%d/trim=%v/small=%v/restarted=%v", c.op, c.trim, c.small, c.restarted)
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

// floorHold keeps the journal floor where it is while held. The store also
// commits, and so trims, once a layer is a minute old: on a slow host that
// would drop the citations while a case is still making them.
type floorHold struct{ held atomic.Bool }

func (h *floorHold) Name() string { return "test" }

func (h *floorHold) Keep(context.Context, index.Mark) (storage.Need, error) {
	return storage.Need{Unknown: h.held.Load(), None: !h.held.Load()}, nil
}

// A case with 4100 pins takes minutes with -race. There only one of them
// runs, beside the small segments, unless HFS_RACE_FULL=1; plain go test
// runs all.
func TestRemoveObjectWithMoreReleasesThanAReclaimCites(t *testing.T) {
	var cases []wornCase
	for _, restarted := range []bool{false, true} {
		for _, op := range []fsapi.Operation{fsapi.Unlink, fsapi.Rmdir, fsapi.RenameOp} {
			cases = append(cases, wornCase{op: op, restarted: restarted}, wornCase{op: op, restarted: restarted, trim: true})
		}
		cases = append(cases, wornCase{op: fsapi.Unlink, restarted: restarted, small: true})
	}
	if raceDetector && os.Getenv("HFS_RACE_FULL") == "" {
		cases = []wornCase{{op: fsapi.Unlink}, {op: fsapi.Unlink, small: true}, {op: fsapi.Unlink, small: true, restarted: true}}
	}
	for _, c := range cases {
		t.Run(c.name(), func(t *testing.T) {
			t.Parallel()
			f := &fixture{t: t, backend: "sim", counter: 20000}
			var hold floorHold
			hold.held.Store(true)
			if c.trim { // only a persistent index can start on a trimmed journal
				f.backend, f.base = "os", t.TempDir()
			}
			setupIn(t, f)
			f.c.Storage.Holders = []storage.FloorHolder{&hold}
			f.c.Segment.MaximumBytes = 1 << 20
			f.c.Segment.Recovery.Limits.Bytes = 256 << 20
			f.c.Apply.MaxFrames, f.c.Apply.MaxBytes = 131072, 256<<20
			f.c.Storage.Limits.Operations = 1 << 17
			f.c.Storage.Reuse, f.c.Storage.Trim = c.trim, c.trim
			f.c.Reclamation = localPolicy(t, f)
			pins := 4100
			if c.small {
				f.c.Segment.MaximumBytes = 8 << 10
				pins = 100
			}
			f.start()
			root := f.c.Storage.Root
			made := map[bool]fsapi.Command{
				false: {Operation: fsapi.Create, Parent: root, Name: "worn", Mode: 0o666, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}},
				true:  {Operation: fsapi.Mkdir, Parent: root, Name: "worn", Mode: 0o777},
			}[c.op == fsapi.Rmdir]
			res := f.ok(made)
			if res.Handle != 0 {
				f.ok(fsapi.Command{Operation: fsapi.Release, Handle: res.Handle})
			}
			f.ok(fsapi.Command{Operation: fsapi.Forget, Object: res.Attr.Object, Count: 1})
			id := wearPins(f, "worn", pins)
			remove := fsapi.Command{Operation: c.op, Parent: root, Name: "worn"}
			if c.op == fsapi.RenameOp {
				a := f.create(root, "new")
				f.ok(fsapi.Command{Operation: fsapi.Release, Handle: a.Handle})
				f.ok(fsapi.Command{Operation: fsapi.Forget, Object: a.Attr.Object, Count: 1})
				remove = fsapi.Command{Operation: c.op, Parent: root, Name: "new", Destination: root, NewName: "worn"}
			}
			if c.restarted {
				hold.held.Store(false)
				again(f)
			}
			if code := f.request(remove).Code; code != fsapi.OK {
				t.Fatalf("removal of an object with %d released pins: %v", pins, code)
			}
			l := f.request(fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: "worn", Unreferenced: true})
			if gone := l.Code == fsapi.NotFound || c.op == fsapi.RenameOp && l.Code == fsapi.OK && l.Attr.Object != id; !gone {
				t.Fatalf("the old name after its removal: %v", l.Code)
			}
			want := 1
			if c.trim && c.restarted {
				want = 0 // the clean stop trimmed the citations away
			}
			if n := orphanCount(f); n != want {
				t.Fatalf("%d orphans after the removal, want %d", n, want)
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
			hold.held.Store(false)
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
			orphanOf(f, "last")
		})
	}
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
	assertCode(t, f.request(fsapi.Command{Operation: fsapi.Unlink, Parent: f.c.Storage.Root, Name: "a"}), fsapi.IO)
	f.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: "a", Unreferenced: true})
}
