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
	// spent: removing makes no room for creations, but every name can still
	// go. This is a volume whose reservation files cannot be removed (task
	// vb5): normally each goes with its create and the limit is not reached.
	// A start that can remove them makes room again.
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
		{name: "reservations", spent: true, configure: func(c *Config) {
			c.Limits.Reservations = 20
			c.Reservations = &failingRoot{Filesystem: c.Reservations, syncs: 1 << 30}
			c.Logf = func(string, ...any) {}
		}},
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
	other map[string]string // files that hold something else (fullRig)
	roomy bool              // the fill met no limit (fullRig with Trim on)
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
	if !r.fillTo(1000) {
		r.t.Fatal("the volume never filled")
	}
}

// fillTo makes up to that many files and reports whether one was refused.
func (r *removeRig) fillTo(files int) bool {
	r.t.Helper()
	res := r.try(fsapi.Command{Operation: fsapi.Mkdir, Parent: r.root(), Name: "dir", Mode: 0o777})
	if res.Code != fsapi.OK {
		r.t.Fatal(res.Code)
	}
	r.held = append(r.held, res.Attr.Object)
	keepsAll := r.c.name == "pins" || r.c.name == "lookups"
	for i := range files {
		if len(r.held) == heldFiles && !keepsAll {
			r.forget(1)
		}
		switch code := r.grow(fmt.Sprintf("f%04d", i)); code {
		case fsapi.OK:
		case fsapi.NoSpace:
			r.t.Logf("%d files before NO_SPACE", len(r.names))
			return true
		default:
			r.t.Fatal(code)
		}
	}
	return false
}

// wear repeats what a client may do on a full volume without removing:
// setattrs, then lookups that take a reference, and creates, each far past
// its refusal, so also the refusals must use nothing up.
func (r *removeRig) wear() {
	r.t.Helper()
	// More rounds than Limits.Reservations: a refused create keeps no
	// reservation file (task vb5).
	for i := range 700 {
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
				if !r.c.history || r.fixture.c.Storage.Trim {
					// A directory has no bytes, or the restart dropped the
					// references that filled the limit, or a trim made room
					// in the history: take it back.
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
				if c.spent {
					f.c.Reservations.(*failingRoot).unlinks = 1 << 30
				}
				r.restart()
				if n := r.listed(); n != len(r.names) {
					t.Fatalf("%d names after the last reopen, want %d", n, len(r.names))
				}
				if c.spent {
					if code := r.grow("again"); code != fsapi.OK {
						t.Fatalf("growth after a start that removed the files: %v", code)
					}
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

// TestRefusedCreatesKeepNothing (tasks vb5 and 2c5 together): a create
// refused after its reservation file was made, whether by a volume budget
// or by the journal history, leaves no file, identity or operation ID. If
// the file cannot be removed, it is kept with both.
func TestRefusedCreatesKeepNothing(t *testing.T) {
	for _, c := range removeCases() {
		if c.name != "objects" && c.name != "operations" {
			continue
		}
		for _, broken := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/unlink-fails=%v", c.name, broken), func(t *testing.T) {
				t.Parallel()
				f := setup(t, "sim")
				c.configure(&f.c)
				f.c.Limits.Reservations = 400
				f.c.Reclamation = localPolicy(t, f)
				f.c.Logf = func(string, ...any) {}
				root := &failingRoot{Filesystem: f.c.Reservations, unlinks: 1 << 30, syncs: 1 << 30}
				f.c.Reservations = root
				f.start()
				r := &removeRig{fixture: f, c: c}
				r.fill()
				if broken {
					root.unlinks = 0
				}
				s := f.service
				ids, allocations := len(s.ids), len(s.allocations)
				const tries = 60
				for i := range tries {
					op := []fsapi.Operation{fsapi.Create, fsapi.Mkdir, fsapi.SymlinkOp}[i%3]
					assertCode(t, createAny(f, op, "never"), fsapi.NoSpace)
				}
				kept := 0
				if broken {
					kept = tries
				}
				wantFiles(t, f, "after the refusals", kept)
				if len(s.reserved) != kept || len(s.ids) != ids+kept || len(s.allocations) != allocations+kept {
					t.Fatalf("%d reservations, %d IDs, %d identities kept by %d refused creates, want %d of each", len(s.reserved), len(s.ids)-ids, len(s.allocations)-allocations, tries, kept)
				}
				for op, held := range s.reserved {
					if !s.ids[op] || !s.allocations[held.id] {
						t.Fatalf("a file is kept, but its operation or identity %v is free", held.id)
					}
				}
			})
		}
	}
}

// TestRefusalsWithoutAFileKeepNoID (task 2c5): a refusal that never had a
// reservation file gives its operation ID back too: a create at the
// reservation limit, and a rename on a full history.
func TestRefusalsWithoutAFileKeepNoID(t *testing.T) {
	for _, c := range removeCases() {
		if c.name != "reservations" && c.name != "operations" {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := setup(t, "sim")
			c.configure(&f.c)
			f.c.Reclamation = localPolicy(t, f)
			f.start()
			r := &removeRig{fixture: f, c: c}
			r.fill()
			from, to := r.names[0], "moved"
			rename := func() fsapi.Errno {
				return f.try(fsapi.Command{Operation: fsapi.RenameOp, Parent: r.root(), Name: from, Destination: r.root(), NewName: to, DestinationMount: f.c.Storage.Volume}).Code
			}
			// A rename owes less than a create, so some still fit.
			for i := 0; c.name == "operations" && rename() == fsapi.OK; i++ {
				if from, to = to, from; i == 100 {
					t.Fatal("renames never refused")
				}
			}
			ids := len(f.service.ids)
			for range 20 {
				if c.name == "reservations" {
					assertCode(t, createAny(f, fsapi.Create, "never"), fsapi.NoSpace)
					continue
				}
				if code := rename(); code != fsapi.NoSpace {
					t.Fatalf("rename: %v", code)
				}
			}
			if n := len(f.service.ids); n != ids {
				t.Fatalf("%d operation IDs kept by 20 refusals", n-ids)
			}
		})
	}
}
