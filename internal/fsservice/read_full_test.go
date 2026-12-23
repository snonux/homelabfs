package fsservice

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Task xc5: a volume whose history is full can still be read, completely and
// as often as anybody likes.

// readName reads a file as the NFS front end does on a full volume: a lookup
// without a reference, a read-only open, a read, a release.
func readName(f *fixture, name, want string) fsapi.Errno {
	f.t.Helper()
	h, code := openToRead(f, name)
	if code != fsapi.OK {
		return code
	}
	f.data(h, []byte(want))
	return f.request(fsapi.Command{Operation: fsapi.Release, Handle: h}).Code
}

func openToRead(f *fixture, name string) (fsapi.OpenHandle, fsapi.Errno) {
	f.t.Helper()
	l := f.request(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: name, Unreferenced: true})
	if l.Code != fsapi.OK {
		return 0, l.Code
	}
	o := f.request(fsapi.Command{Operation: fsapi.Open, Object: l.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly}})
	return o.Handle, o.Code
}

// readAll reads every file twice.
func (r *removeRig) readAll(when string) {
	r.t.Helper()
	for round := range 2 {
		refused := 0
		for _, name := range r.names {
			want, ok := r.other[name]
			if !ok {
				want = "contents"
			}
			switch code := readName(r.fixture, name, want); code {
			case fsapi.OK:
			case fsapi.NoSpace:
				refused++
			default:
				r.t.Fatalf("%s: read of %s: %v", when, name, code)
			}
		}
		if refused != 0 {
			r.t.Errorf("%s, round %d: %d of %d files cannot be read", when, round+1, refused, len(r.names))
		}
	}
	wantPinsCounted(r.fixture, when)
}

// wantPinsCounted compares the pins admission counts as owed with a recount.
func wantPinsCounted(f *fixture, when string) {
	f.t.Helper()
	pins := 0
	for _, life := range f.service.lifetimes {
		if life.pin.Valid() {
			pins++
		}
	}
	if n := f.service.heldPins(); n != pins {
		f.t.Fatalf("%s: %d pins counted, %d held", when, n, pins)
	}
}

// fullRig is a volume filled up to one limit of its history. "off" and "on"
// are Trim; "later" fills with Trim off and starts with it on from then on,
// which fills a volume also where Trim keeps a history short. With "on" the
// volume need not fill: a trim paced by the limits (task ub5) makes room in
// time, but not for certain under limits as small as these. Then r.roomy is
// set, after more files than fit without a trim.
func fullRig(t *testing.T, c removeCase, trim string) *removeRig {
	f := &fixture{t: t, backend: "sim", counter: 20000}
	if trim != "off" { // only a persistent index can start on a trimmed journal
		f.backend, f.base = "os", t.TempDir()
	}
	setupIn(t, f)
	f.c.Segment.MaximumBytes = 64 << 10
	f.c.Limits.Reservations, f.c.Limits.Handles = 400, 16
	c.configure(&f.c)
	f.c.Reclamation = localPolicy(t, f)
	f.c.Storage.Reuse, f.c.Storage.Trim = trim == "on", trim == "on"
	f.start()
	r := &removeRig{fixture: f, c: c, other: map[string]string{}}
	if trim == "on" {
		r.roomy = !r.fillTo(trimmedFiles)
	} else {
		r.fill()
	}
	last := r.names[len(r.names)-1]
	if f.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: r.root(), Name: last, Unreferenced: true}).Attr.Size == 0 {
		r.other[last] = "" // its write was the refused command
	}
	return r
}

// trimmedFiles is more than any history case holds with Trim off.
const trimmedFiles = 200

func TestReadAtEveryHistoryLimit(t *testing.T) {
	for _, c := range removeCases() {
		if !c.history {
			continue
		}
		for _, trim := range []string{"off", "on", "later"} {
			t.Run(c.name+"/trim-"+trim, func(t *testing.T) {
				t.Parallel()
				r := fullRig(t, c, trim)
				r.readAll("serving")
				if !r.roomy {
					r.wear() // setattrs and lookups use up all they may
					r.readAll("worn")
				}
				if trim == "later" {
					r.forget(len(r.held))
					if err := r.service.Close(); err != nil {
						t.Fatal(err)
					}
					r.fixture.c.Storage.Reuse, r.fixture.c.Storage.Trim = true, true
					if err := reopen(r.fixture); err != nil { // in a new workspace
						t.Fatal(err)
					}
				}
				for _, when := range []string{"after one restart", "after two restarts", "after three restarts"} {
					r.forget(len(r.held))
					again(r.fixture)
					r.readAll(when)
				}
				if done := r.remove(); done < 3 {
					t.Fatalf("only %d removing commands passed after the reads", done)
				}
				if trim == "off" && len(r.names) == 0 {
					t.Fatal("every remove passed on a full history that nothing trims")
				}
				if len(r.names) != 0 { // else trims made room for every remove
					r.other[r.names[0]] = "con" // remove shortened it
				}
				r.readAll("after the removes")
			})
		}
	}
}

// openWithoutPin fills a volume to its operations and opens a file for
// reading, for whose pin there is no room.
func openWithoutPin(t *testing.T) (*removeRig, string, fsapi.OpenHandle) {
	t.Helper()
	r := fullRig(t, removeCases()[0], "off")
	r.forget(len(r.held))
	r.wear()
	name := r.names[0]
	through := r.service.selection.Through
	h, code := openToRead(r.fixture, name)
	if code != fsapi.OK {
		t.Fatalf("open for reading on a full volume: %v", code)
	}
	if r.service.selection.Through != through || r.service.heldPins() != 0 || len(r.service.lifetimes) != 1 {
		t.Fatalf("the open journaled a frame, or counts as a pin: %d pins, %d lifetimes", r.service.heldPins(), len(r.service.lifetimes))
	}
	return r, name, h
}

// A file that is removed while it is read without a pin stays readable until
// the release, and is reclaimed then.
func TestReadWithoutPinOutlivesTheName(t *testing.T) {
	r, name, h := openWithoutPin(t)
	objects := liveObjects(r.fixture)
	r.ok(fsapi.Command{Operation: fsapi.Unlink, Parent: r.root(), Name: name})
	r.ok(fsapi.Command{Operation: fsapi.Reap})
	r.data(h, []byte("contents"))
	if n := liveObjects(r.fixture); n != objects {
		t.Fatalf("%d live objects while the file is read, want %d", n, objects)
	}
	r.ok(fsapi.Command{Operation: fsapi.Release, Handle: h})
	if n := liveObjects(r.fixture); n != objects-1 || len(r.service.orphans) != 0 {
		t.Fatalf("%d live objects after the release, want %d; %d reclaims owed", n, objects-1, len(r.service.orphans))
	}
	assertCode(t, r.request(fsapi.Command{Operation: fsapi.Read, Handle: h, Size: 8}), fsapi.Stale)
}

// After a crash nobody can name such a file or hold a handle of it: the start
// reclaims it, where one with a pin would keep its space.
func TestReadWithoutPinAfterACrash(t *testing.T) {
	r, name, h := openWithoutPin(t)
	objects := liveObjects(r.fixture)
	old := r.fixture.c.Workspace.ID
	r.ok(fsapi.Command{Operation: fsapi.Unlink, Parent: r.root(), Name: name})
	if err := reopen(r.fixture); err != nil { // no close: nothing was released
		t.Fatal(err)
	}
	if n := liveObjects(r.fixture); n != objects-1 {
		t.Fatalf("%d live objects after the crash, want %d", n, objects-1)
	}
	assertCode(t, r.request(fsapi.Command{Operation: fsapi.Read, Handle: h, Generation: old, Size: 8}), fsapi.Stale)
}

// Only a read-only open goes without a pin, and only where a policy says when
// an object may go: every other reference is refused as before, also on an
// object that is already open without one.
func TestOnlyReadersGoWithoutPin(t *testing.T) {
	r, name, h := openWithoutPin(t)
	id := r.lookup(name)
	refused := func(when string) {
		t.Helper()
		assertCode(t, r.try(fsapi.Command{Operation: fsapi.Lookup, Parent: r.root(), Name: name}), fsapi.NoSpace)
		for _, a := range []fsapi.AccessMode{fsapi.WriteOnly, fsapi.ReadWrite} {
			assertCode(t, r.try(fsapi.Command{Operation: fsapi.Open, Object: id, Flags: fsapi.OpenFlags{Access: a}}), fsapi.NoSpace)
		}
		// A create that finds the file opens it, here for reading, and takes a
		// lookup reference too: that one must not go without a pin.
		assertCode(t, r.try(fsapi.Command{Operation: fsapi.Create, Parent: r.root(), Name: name, Mode: 0o666, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly, Create: true}}), fsapi.NoSpace)
	}
	ids := len(r.service.ids)
	refused("while it is read")
	r.ok(fsapi.Command{Operation: fsapi.Release, Handle: h})
	wantPinsCounted(r.fixture, "after the release")
	refused("closed")
	if n := len(r.service.ids); n != ids || len(r.service.lifetimes) != 0 {
		t.Fatalf("%d operation IDs and %d lifetimes kept by refusals", n-ids, len(r.service.lifetimes))
	}
	r.service.config.Reclamation = nil // the worker is idle
	if _, code := openToRead(r.fixture, name); code != fsapi.NoSpace {
		t.Fatalf("open for reading without a reclaim policy: %v", code)
	}
}

// A pool without space while the pin is journaled blocks the volume, as any
// failed append does: that is no refusal a reader may go on after.
func TestReaderOnAPoolWithoutSpaceIsRefused(t *testing.T) {
	f := setup(t, "sim")
	f.c.Reclamation = localPolicy(t, f)
	full := false
	f.c.Segment.Failpoint = func(string) error {
		if full {
			return fsapi.NoSpace
		}
		return nil
	}
	f.start()
	a := f.create(f.c.Storage.Root, "a")
	f.ok(fsapi.Command{Operation: fsapi.Release, Handle: a.Handle})
	f.ok(fsapi.Command{Operation: fsapi.Forget, Object: a.Attr.Object, Count: 1})
	full = true
	if h, code := openToRead(f, "a"); code == fsapi.OK || h != 0 || f.service.State() != Blocked {
		t.Fatalf("open: %v, handle %d, state %v", code, h, f.service.State())
	}
	if n := len(f.service.lifetimes); n != 0 {
		t.Fatalf("%d lifetimes on the blocked volume", n)
	}
}

// With room again the next reference of the object journals its pin, and the
// last one its release.
func TestPinFollowsWhenThereIsRoom(t *testing.T) {
	r, name, h := openWithoutPin(t)
	r.service.config.Storage.Limits.Operations = 1 << 14 // the worker is idle
	id := r.lookup(name)
	r.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: r.root(), Name: name})
	if n := r.service.heldPins(); n != 1 {
		t.Fatalf("%d pins held, want 1", n)
	}
	r.ok(fsapi.Command{Operation: fsapi.Release, Handle: h})
	r.forgetOne(id)
	pins, err := r.service.applied.Store.PinsOf(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range pins {
		if p.Active {
			t.Fatal("a pin is active after the last reference")
		}
	}
	if len(r.service.lifetimes) != 0 || r.service.heldPins() != 0 {
		t.Fatalf("%d lifetimes, %d pins", len(r.service.lifetimes), r.service.heldPins())
	}
}

// A file that lost its name while it was read without a pin gets its pin late:
// its reclaim then cites one release more, and that is owed too. With the byte
// limit exactly at what is used and owed the last release still reclaims it.
func TestLatePinOfAnOrphanIsOwed(t *testing.T) {
	r, name, first := openWithoutPin(t)
	id, objects := r.lookup(name), liveObjects(r.fixture)
	r.ok(fsapi.Command{Operation: fsapi.Unlink, Parent: r.root(), Name: name})
	before := r.service.orphans[id]

	// Refused: the pin was not journaled, so nothing more is owed.
	second := r.ok(fsapi.Command{Operation: fsapi.Open, Object: id, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly}}).Handle
	if n := r.service.orphans[id]; before == 0 || n != before {
		t.Fatalf("%d bytes owed after an open without a pin, before %d", n, before)
	}
	r.service.config.Storage.Limits.Operations = 1 << 14 // the worker is idle
	third := r.ok(fsapi.Command{Operation: fsapi.Open, Object: id, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly}}).Handle
	owed, err := r.service.owed(id.Allocation, nil)
	if err != nil {
		t.Fatal(err)
	}
	usage := r.service.writer.Usage()
	if r.service.heldPins() != 1 || owed.frames != 2 || owed.bytes > usage.Left {
		t.Fatalf("fixture: %d pins, %+v owed, %d bytes left in the segment", r.service.heldPins(), owed, usage.Left)
	}
	r.service.config.Apply.MaxBytes = usage.Bytes + owed.bytes + startBytes // no tier uses the last rotation
	for _, h := range []fsapi.OpenHandle{first, second, third} {
		r.ok(fsapi.Command{Operation: fsapi.Release, Handle: h})
	}
	if n := liveObjects(r.fixture); n != objects-1 || len(r.service.orphans) != 0 {
		t.Fatalf("%d live objects after the last release, want %d; %d reclaims owed", n, objects-1, len(r.service.orphans))
	}
}

func liveObjects(f *fixture) int {
	f.t.Helper()
	totals, err := f.service.applied.Store.Totals(f.t.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	return totals.Objects
}
