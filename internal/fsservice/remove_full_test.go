package fsservice

import (
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Task 2c5: whichever limit a volume ran into, the commands that make room
// (unlink, rmdir, truncate to smaller) and the lookup a client sends before
// them still pass, in the same serving generation and after a clean
// restart, also when setattrs and reads used up all they may.

// removeCase is one limit.
type removeCase struct {
	name      string
	configure func(*Config)
	// history: the limit is journal history, which nothing frees without
	// Trim. Growth stays refused and removes work down to a number, here at
	// least three (one of each command); otherwise every name can go and
	// growth works again.
	history bool
	// spent: removing makes no room for creations (reservations are never
	// given back), but every name can still go.
	spent bool
}

func removeCases() []removeCase {
	return []removeCase{
		{name: "operations", history: true, configure: func(c *Config) { c.Storage.Limits.Operations = 320 }},
		{name: "frames", history: true, configure: func(c *Config) { c.Apply.MaxFrames = 400 }},
		{name: "replay-bytes", history: true, configure: func(c *Config) { c.Apply.MaxBytes = 256 << 10 }},
		{name: "segment-bytes", history: true, configure: func(c *Config) { c.Segment.Recovery.Limits.Bytes = 256 << 10 }},
		{name: "segments", history: true, configure: func(c *Config) { c.Segment.MaximumBytes = 8 << 10; c.Segment.Recovery.Limits.Segments = 16 }},
		{name: "logical-bytes", configure: func(c *Config) { c.Limits.LogicalBytes = 128 }},
		{name: "objects", configure: func(c *Config) { c.Storage.Limits.Objects = 20 }},
		{name: "names", configure: func(c *Config) { c.Storage.Limits.Entries = 20 }},
		{name: "pins", configure: func(c *Config) { c.Storage.Limits.Pins = heldFiles }},
		{name: "lookups", configure: func(c *Config) { c.Limits.Lookups = heldFiles }},
		{name: "reservations", spent: true, configure: func(c *Config) { c.Limits.Reservations = 20 }},
	}
}

// heldFiles is how many lookups the fill keeps, like the NFS front end's
// reference table; the oldest is forgotten for a new one.
const heldFiles = 12

// removeRig is a volume being filled with files of 8 bytes in the root.
type removeRig struct {
	*fixture
	c     removeCase
	names []string
	held  []fsapi.ObjectID
}

func (r *removeRig) root() fsapi.ObjectID { return r.fixture.c.Storage.Root }

func (r *removeRig) forget(n int) {
	r.t.Helper()
	for _, id := range r.held[:n] {
		if c := r.try(fsapi.Command{Operation: fsapi.Forget, Object: id, Count: 1}).Code; c != fsapi.OK {
			r.t.Fatalf("a held reference cannot be dropped: %v", c)
		}
	}
	r.held = r.held[n:]
}

// grow makes one file of 8 bytes and keeps its lookup.
func (r *removeRig) grow(name string) fsapi.Errno {
	r.t.Helper()
	res := r.try(fsapi.Command{Operation: fsapi.Create, Parent: r.root(), Name: name, Mode: 0o666, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
	if res.Code != fsapi.OK {
		return res.Code
	}
	r.names = append(r.names, name)
	r.held = append(r.held, res.Attr.Object)
	code := r.try(fsapi.Command{Operation: fsapi.Write, Handle: res.Handle, Data: []byte("contents")}).Code
	if c := r.try(fsapi.Command{Operation: fsapi.Release, Handle: res.Handle}).Code; c != fsapi.OK {
		r.t.Fatalf("release after a create: %v", c)
	}
	return code
}

func (r *removeRig) fill() {
	r.t.Helper()
	res := r.try(fsapi.Command{Operation: fsapi.Mkdir, Parent: r.root(), Name: "dir", Mode: 0o777})
	if res.Code != fsapi.OK {
		r.t.Fatal(res.Code)
	}
	r.held = append(r.held, res.Attr.Object)
	keepsAll := r.c.name == "pins" || r.c.name == "lookups"
	for i := range 1000 {
		if len(r.held) == heldFiles && !keepsAll {
			r.forget(1)
		}
		switch code := r.grow(fmt.Sprintf("f%04d", i)); code {
		case fsapi.OK:
		case fsapi.NoSpace:
			r.t.Logf("%d files before NO_SPACE", len(r.names))
			return
		default:
			r.t.Fatal(code)
		}
	}
	r.t.Fatal("the volume never filled")
}

// wear repeats what a client may do on a full volume without removing:
// setattrs, then lookups that take a reference, and creates, each far past
// its refusal, so also the refusals must use nothing up.
func (r *removeRig) wear() {
	r.t.Helper()
	rounds := 700
	if !r.c.history {
		// A refused create keeps its reservation (task vb5), and the volume
		// must grow again after the removes.
		rounds = 100
	}
	for i := range rounds {
		mode := uint16(0o600 + i%2)
		commands := []fsapi.Command{{Operation: fsapi.Setattr, Object: r.root(), Attributes: fsapi.Attributes{Mode: &mode}}, {Operation: fsapi.Mkdir, Parent: r.root(), Name: "never", Mode: 0o777}}
		if !r.c.history {
			// These budgets leave the history alone: a setattr per round
			// would fill it instead of the limit under test.
			commands = commands[1:]
		}
		for _, c := range commands {
			res := r.try(c)
			if res.Code != fsapi.OK && res.Code != fsapi.NoSpace {
				r.t.Fatalf("%v: %v", c.Operation, res.Code)
			}
			if c.Operation == fsapi.Mkdir && res.Code == fsapi.OK {
				if !r.c.history {
					// A directory has no bytes, or the restart dropped the
					// references that filled the limit: take it back.
					r.forgetOne(res.Attr.Object)
					if c := r.try(fsapi.Command{Operation: fsapi.Rmdir, Parent: r.root(), Name: "never"}).Code; c != fsapi.OK {
						r.t.Fatalf("rmdir: %v", c)
					}
					return
				}
				r.t.Fatal("growth on a full history")
			}
		}
		if !r.c.history {
			continue
		}
		l := r.try(fsapi.Command{Operation: fsapi.Lookup, Parent: r.root(), Name: r.names[0]})
		switch l.Code {
		case fsapi.OK:
			r.forgetOne(l.Attr.Object)
		case fsapi.NoSpace:
		default:
			r.t.Fatal(l.Code)
		}
	}
}

func (r *removeRig) forgetOne(id fsapi.ObjectID) {
	r.t.Helper()
	if c := r.try(fsapi.Command{Operation: fsapi.Forget, Object: id, Count: 1}).Code; c != fsapi.OK {
		r.t.Fatalf("forget: %v", c)
	}
}

// lookup finds a name as the NFS front end does on a full volume.
func (r *removeRig) lookup(name string) fsapi.ObjectID {
	r.t.Helper()
	res := r.try(fsapi.Command{Operation: fsapi.Lookup, Parent: r.root(), Name: name, Unreferenced: true})
	if res.Code != fsapi.OK || res.Attr == nil {
		r.t.Fatalf("lookup of %s before its removal: %v", name, res.Code)
	}
	return res.Attr.Object
}

// remove shortens the first file, removes the directory, then the files
// until one is refused, and returns the number of commands that passed.
func (r *removeRig) remove() int {
	r.t.Helper()
	first := r.lookup(r.names[0])
	if c := r.try(fsapi.Command{Operation: fsapi.Truncate, Object: first, Size: 3}).Code; c != fsapi.OK {
		r.t.Fatalf("truncate to smaller on a full volume: %v", c)
	}
	r.lookup("dir")
	if c := r.try(fsapi.Command{Operation: fsapi.Rmdir, Parent: r.root(), Name: "dir"}).Code; c != fsapi.OK {
		r.t.Fatalf("rmdir on a full volume: %v", c)
	}
	done := 2
	for len(r.names) > 0 {
		name := r.names[len(r.names)-1]
		r.lookup(name)
		switch c := r.try(fsapi.Command{Operation: fsapi.Unlink, Parent: r.root(), Name: name}).Code; c {
		case fsapi.OK:
			r.names = r.names[:len(r.names)-1]
			done++
		case fsapi.NoSpace:
			return done
		default:
			r.t.Fatalf("unlink: %v", c)
		}
	}
	return done
}

func (r *removeRig) restart() {
	r.t.Helper()
	r.forget(len(r.held)) // as the front end's Close
	if err := r.service.Close(); err != nil {
		r.t.Fatal(err)
	}
	r.service = nil
	if err := reopen(r.fixture); err != nil {
		r.t.Fatalf("reopen with the same settings: %v", err)
	}
}

// listed counts the names left in the root.
func (r *removeRig) listed() int {
	r.t.Helper()
	res := r.try(fsapi.Command{Operation: fsapi.Readdir, Object: r.root(), Limit: 1000})
	if res.Code != fsapi.OK {
		r.t.Fatal(res.Code)
	}
	return len(res.Entries)
}

func TestRemoveAtEveryLimit(t *testing.T) {
	for _, c := range removeCases() {
		for _, when := range []string{"serving", "restarted"} {
			t.Run(c.name+"/"+when, func(t *testing.T) {
				t.Parallel()
				f := &fixture{t: t, backend: "sim", counter: 20000}
				setupIn(t, f)
				f.c.Segment.MaximumBytes = 64 << 10
				f.c.Limits.Reservations, f.c.Limits.Handles = 400, 16
				c.configure(&f.c)
				f.c.Reclamation = localPolicy(t, f)
				f.start()
				r := &removeRig{fixture: f, c: c}
				r.fill()
				if when == "restarted" {
					r.restart()
				}
				r.wear()
				files := len(r.names)
				done := r.remove()
				t.Logf("%d removing commands passed, %d of %d files left", done, len(r.names), files)
				if done < 3 || !c.history && len(r.names) != 0 {
					t.Fatalf("only %d removing commands passed, %d of %d files left", done, len(r.names), files)
				}
				r.forget(len(r.held))
				totals, err := f.service.applied.Store.Totals(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				if want := len(r.names) + 1; totals.Objects != want { // and the root
					t.Fatalf("%d live objects after the removes, want %d: a removed object was not reclaimed", totals.Objects, want)
				}
				if len(f.service.orphans) != 0 {
					t.Fatalf("%d reclaims still owed", len(f.service.orphans))
				}
				if !c.history && !c.spent {
					if code := r.grow("again"); code != fsapi.OK {
						t.Fatalf("growth after the removes: %v", code)
					}
				}
				r.restart()
				if n := r.listed(); n != len(r.names) {
					t.Fatalf("%d names after the last reopen, want %d", n, len(r.names))
				}
			})
		}
	}
}

// TestUnreferencedLookupIsOnlyALookup: the flag is refused for any other
// operation, takes no reference and journals nothing.
func TestUnreferencedLookupIsOnlyALookup(t *testing.T) {
	f := setup(t, "sim")
	f.start()
	a := f.create(f.c.Storage.Root, "a")
	f.ok(fsapi.Command{Operation: fsapi.Release, Handle: a.Handle})
	f.ok(fsapi.Command{Operation: fsapi.Forget, Object: a.Attr.Object, Count: 1})
	through := f.service.selection.Through
	res := f.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: "a", Unreferenced: true})
	if res.Attr == nil || res.Attr.Object != a.Attr.Object {
		t.Fatalf("lookup answered %+v", res.Attr)
	}
	if f.service.selection.Through != through || len(f.service.lifetimes) != 0 {
		t.Fatal("an unreferenced lookup journaled a frame or took a reference")
	}
	assertCode(t, f.request(fsapi.Command{Operation: fsapi.Forget, Object: a.Attr.Object, Count: 1}), fsapi.Stale)
	assertCode(t, f.try(fsapi.Command{Operation: fsapi.Getattr, Object: a.Attr.Object, Unreferenced: true}), fsapi.Invalid)
}
