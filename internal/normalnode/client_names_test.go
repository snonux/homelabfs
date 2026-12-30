package normalnode

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
)

// Task tg5, slice 2: UNLINK, RMDIR and RENAME of C's and B's clients. The same over
// sockets is in daemoncli (clientio_operations_test.go).

// newNamesWorld is newLedgerWorld with the bounds of a real daemon, but for the room of
// the view: with the 60 ms of the other tests A gives up a slow holder on a busy machine,
// and the next write is Unavailable for a reason that is not of this file.
func newNamesWorld(t *testing.T, seed uint64, n int, edit ...func(*RoleConfig)) *clientWorld {
	t.Helper()
	return newClientWorldLimited(t, seed, ClientOptions{Retirement: true}, ledgerLimits(n), edit...)
}

// namelessEnd is the key all_origin_nameless_end: an object ends with its last name.
func namelessEnd(c *RoleConfig) { c.NamelessEnd = true }

// bothEnds runs test without the key all_origin_nameless_end and with it.
func bothEnds(t *testing.T, test func(t *testing.T, edit ...func(*RoleConfig))) {
	t.Run("nameless objects stay", func(t *testing.T) { test(t) })
	t.Run("nameless objects end", func(t *testing.T) { test(t, namelessEnd) })
}

func (c *clientWorld) namelessEnds() bool { return c.nodes[roleA].r.roles.cfg.NamelessEnd }

// nameless wants object to have no name for both nodes: it has 0 links, or with the key it
// is not found.
func (c *clientWorld) nameless(object fsapi.ObjectID) {
	c.t.Helper()
	if !c.namelessEnds() {
		c.links(object, 0)
		return
	}
	for _, i := range []int{roleB, roleC} {
		if r := c.done(i, fsapi.Command{Operation: fsapi.Getattr, Object: object}); r.Code != fsapi.NotFound {
			c.t.Fatalf("node %d: an object without a name: %v %+v", i, r.Code, r.Attr)
		}
	}
}

func unlinkOf(parent fsapi.ObjectID, name string) fsapi.Command {
	return fsapi.Command{Operation: fsapi.Unlink, Parent: parent, Name: name}
}

func rmdirOf(parent fsapi.ObjectID, name string) fsapi.Command {
	return fsapi.Command{Operation: fsapi.Rmdir, Parent: parent, Name: name}
}

func (c *clientWorld) renameOf(parent fsapi.ObjectID, name string, to fsapi.ObjectID, newName string) fsapi.Command {
	return fsapi.Command{Operation: fsapi.RenameOp, Parent: parent, Name: name, Destination: to, DestinationMount: c.authority.Volumes[0].Volume, NewName: newName}
}

// does runs command at node i and wants success.
func (c *clientWorld) does(i int, command fsapi.Command) fsapi.Result {
	c.t.Helper()
	r := c.callsAs(i, fsapi.Cred{}, command)
	if r.Code != fsapi.OK {
		c.t.Fatalf("operation %d of %q: %v; A: %v", command.Operation, command.Name, r.Code, c.net.carriers[roleA].LastError())
	}
	return r
}

func (c *clientWorld) mkdir(i int, parent fsapi.ObjectID, name string) fsapi.ObjectID {
	c.t.Helper()
	return c.does(i, fsapi.Command{Operation: fsapi.Mkdir, Parent: parent, Name: name, Mode: 0o755}).Attr.Object
}

// sees wants both nodes to find object under name, or nothing if object is zero.
func (c *clientWorld) sees(parent fsapi.ObjectID, name string, object fsapi.ObjectID) {
	c.t.Helper()
	for _, i := range []int{roleB, roleC} {
		r := c.done(i, fsapi.Command{Operation: fsapi.Lookup, Parent: parent, Name: name, Unreferenced: true})
		if object.Valid() && (r.Code != fsapi.OK || r.Attr.Object != object) || !object.Valid() && r.Code != fsapi.NotFound {
			c.t.Fatalf("node %d finds %q: %v %+v", i, name, r.Code, r.Attr)
		}
	}
}

// links wants both nodes to see this many links of object.
func (c *clientWorld) links(object fsapi.ObjectID, n uint64) {
	c.t.Helper()
	for _, i := range []int{roleB, roleC} {
		if r := c.done(i, fsapi.Command{Operation: fsapi.Getattr, Object: object}); r.Code != fsapi.OK || r.Attr.Nlink != n {
			c.t.Fatalf("node %d: %v %+v, not %d links", i, r.Code, r.Attr, n)
		}
	}
}

// Every errno of the planner for the three. What the look at the name finds out is not
// sent as a REQUEST; the rest A refuses. None takes a slot.
func TestClientNameErrors(t *testing.T) {
	c := newNamesWorld(t, 9200, 64)
	volume, root := c.authority.Volumes[0].Volume, c.rootOf(roleC)
	user, owner := fsapi.Cred{UID: 1000, GID: 1000}, fsapi.Cred{UID: 7, GID: 7}
	file := c.file(roleC, "file")
	dir := c.mkdir(roleC, root, "dir")
	sub := c.mkdir(roleC, dir, "sub")
	c.mkdir(roleC, sub, "deep")
	c.mkdir(roleC, root, "empty")
	link := c.does(roleC, fsapi.Command{Operation: fsapi.SymlinkOp, Parent: root, Name: "link", Data: []byte("file")}).Attr.Object
	c.does(roleC, fsapi.Command{Operation: fsapi.LinkOp, Object: file, Destination: root, DestinationMount: volume, NewName: "hard"})
	open := c.mkdir(roleC, root, "open") // everybody may change it, but not take others' names away
	c.does(roleC, fsapi.Command{Operation: fsapi.Create, Parent: open, Name: "file", Flags: clientFlags})
	c.mkdir(roleC, open, "dir")
	c.does(roleC, fsapi.Command{Operation: fsapi.Setattr, Object: open, Attributes: fsapi.Attributes{Mode: ptr(uint16(0o1777))}})
	free := c.mkdir(roleC, root, "free") // no sticky bit
	c.mkdir(roleC, free, "dir")
	c.does(roleC, fsapi.Command{Operation: fsapi.Setattr, Object: free, Attributes: fsapi.Attributes{Mode: ptr(uint16(0o777))}})
	shut := c.mkdir(roleC, root, "shut") // others may not even look
	c.does(roleC, fsapi.Command{Operation: fsapi.Create, Parent: shut, Name: "file", Flags: clientFlags})
	c.does(roleC, fsapi.Command{Operation: fsapi.Setattr, Object: shut, Attributes: fsapi.Attributes{Mode: ptr(uint16(0o700))}})
	if r := c.callsAs(roleC, owner, fsapi.Command{Operation: fsapi.Create, Parent: open, Name: "of the owner", Flags: clientFlags}); r.Code != fsapi.OK {
		t.Fatal(r.Code)
	}
	absent := fsapi.ObjectID{Home: volume, Allocation: sim.UUID(1, "absent")}
	foreign := fsapi.ObjectID{Home: sim.UUID(1, "another volume"), Allocation: sim.UUID(1, "x")}
	c.net.settle()
	slots := c.published()

	with := func(command fsapi.Command, edit func(*fsapi.Command)) fsapi.Command {
		edit(&command)
		return command
	}
	noReplace := func(c *fsapi.Command) { c.NoReplace = true }
	type row struct {
		what    string
		sent    bool // A refuses it
		cred    fsapi.Cred
		command fsapi.Command
		want    fsapi.Errno
	}
	rows := []row{
		{"unlink of a directory", true, fsapi.Cred{}, unlinkOf(root, "empty"), fsapi.IsDirectory},
		{"unlink without permission", true, user, unlinkOf(root, "file"), fsapi.Permission},
		{"unlink of another user's name", true, user, unlinkOf(open, "file"), fsapi.Permission},
		{"unlink with NoReplace", false, fsapi.Cred{}, with(unlinkOf(root, "file"), noReplace), fsapi.Unsupported},
		{"unlink of an object", false, fsapi.Cred{}, with(unlinkOf(root, "file"), func(c *fsapi.Command) { c.Object = file }), fsapi.Unsupported},
		{"rmdir of a file", true, fsapi.Cred{}, rmdirOf(root, "file"), fsapi.NotDirectory},
		{"rmdir of a symlink", true, fsapi.Cred{}, rmdirOf(root, "link"), fsapi.NotDirectory},
		{"rmdir of a full directory", true, fsapi.Cred{}, rmdirOf(root, "dir"), fsapi.NotEmpty},
		{"rmdir without permission", true, user, rmdirOf(root, "empty"), fsapi.Permission},
		{"rmdir of another user's name", true, user, rmdirOf(open, "dir"), fsapi.Permission},

		{"rename to a name that exists, without replacing", true, fsapi.Cred{}, with(c.renameOf(root, "file", root, "link"), noReplace), fsapi.Exists},
		{"rename onto itself, without replacing", true, fsapi.Cred{}, with(c.renameOf(root, "file", root, "file"), noReplace), fsapi.Exists},
		{"rename of a directory over a file", true, fsapi.Cred{}, c.renameOf(root, "empty", root, "file"), fsapi.NotDirectory},
		{"rename of a file over a directory", true, fsapi.Cred{}, c.renameOf(root, "file", root, "empty"), fsapi.IsDirectory},
		{"rename over a full directory", true, fsapi.Cred{}, c.renameOf(root, "empty", root, "dir"), fsapi.NotEmpty},
		{"rename into itself", true, fsapi.Cred{}, c.renameOf(root, "dir", dir, "x"), fsapi.Invalid},
		{"rename over its own child", true, fsapi.Cred{}, c.renameOf(root, "dir", dir, "sub"), fsapi.Invalid},
		{"rename into its own subtree", true, fsapi.Cred{}, c.renameOf(root, "dir", sub, "x"), fsapi.Invalid},
		{"rename over its own ancestor", true, fsapi.Cred{}, c.renameOf(sub, "deep", root, "dir"), fsapi.NotEmpty},
		{"rename into no directory", true, fsapi.Cred{}, c.renameOf(root, "file", absent, "x"), fsapi.NotFound},
		{"rename into a file", true, fsapi.Cred{}, c.renameOf(root, "file", file, "x"), fsapi.NotDirectory},
		{"rename to a reserved name", true, fsapi.Cred{}, c.renameOf(root, "file", root, ".homelabfs-control-v1"), fsapi.Invalid},
		{"rename without permission", true, user, c.renameOf(root, "file", root, "x"), fsapi.Permission},
		{"rename out of a directory without permission", true, user, c.renameOf(root, "file", open, "x"), fsapi.Permission},
		{"rename into a directory without permission", true, owner, c.renameOf(open, "of the owner", root, "x"), fsapi.Permission},
		{"rename into a directory without a look", true, owner, c.renameOf(open, "of the owner", shut, "file"), fsapi.Permission},
		{"rename of another user's name", true, user, c.renameOf(open, "file", open, "x"), fsapi.Permission},
		{"rename over another user's name", true, owner, c.renameOf(open, "of the owner", open, "file"), fsapi.Permission},
		{"rename of another user's directory to a new parent", true, user, c.renameOf(free, "dir", open, "x"), fsapi.Permission},
		{"rename to a dot", false, fsapi.Cred{}, c.renameOf(root, "file", root, "."), fsapi.Invalid},
		{"rename to two dots", false, fsapi.Cred{}, c.renameOf(dir, "sub", sub, ".."), fsapi.Invalid},
		{"rename to no name", false, fsapi.Cred{}, c.renameOf(root, "file", root, ""), fsapi.Invalid},
		{"rename to a path", false, fsapi.Cred{}, c.renameOf(root, "file", root, "dir/x"), fsapi.Invalid},
		{"rename to a long name", false, fsapi.Cred{}, c.renameOf(root, "file", root, strings.Repeat("n", 256)), fsapi.NameTooLong},
		{"rename to another mount", false, fsapi.Cred{}, with(c.renameOf(root, "file", root, "x"), func(c *fsapi.Command) { c.DestinationMount = foreign.Home }), fsapi.CrossDevice},
		{"rename into another volume", false, fsapi.Cred{}, c.renameOf(root, "file", foreign, "x"), fsapi.Unsupported},
	}
	for what, of := range map[string]func(fsapi.ObjectID, string) fsapi.Command{"unlink": unlinkOf, "rmdir": rmdirOf,
		"rename": func(parent fsapi.ObjectID, name string) fsapi.Command { return c.renameOf(parent, name, root, "x") }} {
		rows = append(rows,
			row{what + " of nothing", false, fsapi.Cred{}, of(root, "nothing"), fsapi.NotFound},
			row{what + " in no directory", false, fsapi.Cred{}, of(absent, "file"), fsapi.NotFound},
			row{what + " in a file", false, fsapi.Cred{}, of(file, "x"), fsapi.NotDirectory},
			row{what + " in a symlink", false, fsapi.Cred{}, of(link, "x"), fsapi.NotDirectory},
			row{what + " in a directory that may not be read", false, user, of(shut, "file"), fsapi.Permission},
			row{what + " of a reserved name", false, fsapi.Cred{}, of(root, ".homelabfs-control-v1"), fsapi.Invalid},
			row{what + " of a dot", false, fsapi.Cred{}, of(dir, "."), fsapi.Invalid},
			row{what + " of two dots", false, fsapi.Cred{}, of(dir, ".."), fsapi.Invalid},
			row{what + " of no name", false, fsapi.Cred{}, of(root, ""), fsapi.Invalid},
			row{what + " of a path", false, fsapi.Cred{}, of(root, "dir/sub"), fsapi.Invalid},
			row{what + " of a zero byte", false, fsapi.Cred{}, of(root, "a\x00"), fsapi.Invalid},
			row{what + " of a long name", false, fsapi.Cred{}, of(root, strings.Repeat("n", 256)), fsapi.NameTooLong},
			row{what + " on another volume", false, fsapi.Cred{}, of(foreign, "file"), fsapi.Unsupported})
	}
	for _, x := range rows {
		before := c.net.requestsSent()
		if got := c.callsAs(roleC, x.cred, x.command).Code; got != x.want {
			t.Errorf("%s: %v, want %v; C: %v", x.what, got, x.want, c.net.carriers[roleC].LastError())
		}
		if sent := c.net.requestsSent() - before; sent != 0 && !x.sent || sent != 1 && x.sent {
			t.Errorf("%s: %d REQUESTs", x.what, sent)
		}
		if !c.quiescent() {
			t.Fatalf("%s: A holds it", x.what)
		}
	}
	c.net.settle()
	if n := c.published(); n != slots {
		t.Fatalf("slot %d, not %d", n, slots)
	}
	c.enters()
	for _, i := range []int{roleB, roleC} {
		c.writes(i, fmt.Sprint("after ", i))
	}
}

// What a RENAME does to names, links and parents, read at both nodes.
func TestClientRename(t *testing.T) {
	bothEnds(t, clientRename)
}

func clientRename(t *testing.T, edit ...func(*RoleConfig)) {
	c := newNamesWorld(t, 9210, 64, edit...)
	volume, root, none := c.authority.Volumes[0].Volume, c.rootOf(roleC), fsapi.ObjectID{}
	a, b := c.file(roleC, "a"), c.file(roleB, "b")
	c.does(roleC, fsapi.Command{Operation: fsapi.LinkOp, Object: a, Destination: root, DestinationMount: volume, NewName: "a2"})

	// Onto itself, and onto another name of the same object: a success that changes nothing.
	for _, to := range []string{"a", "a2"} {
		if r := c.does(roleC, c.renameOf(root, "a", root, to)); r.Attr != nil {
			t.Fatalf("%+v", r)
		}
		c.sees(root, "a", a)
		c.sees(root, "a2", a)
		c.links(a, 2)
	}
	// Over a file: its last name is gone. The object stays readable by ID, or ends with it.
	c.does(roleB, fsapi.Command{Operation: fsapi.Write, Object: b, Data: []byte("of b")})
	if r := c.does(roleC, c.renameOf(root, "a", root, "b")); r.Attr == nil || r.Attr.Object != a || r.Attr.Nlink != 2 {
		t.Fatalf("%+v", r.Attr)
	}
	c.sees(root, "a", none)
	c.sees(root, "b", a)
	c.links(a, 2)
	c.nameless(b)
	if r := c.done(roleC, fsapi.Command{Operation: fsapi.Read, Object: b, Size: 9}); c.namelessEnds() && r.Code != fsapi.NotFound || !c.namelessEnds() && string(r.Data) != "of b" {
		t.Fatalf("%v %q", r.Code, r.Data)
	}
	// Directories: over an empty one, and to another parent.
	d, e := c.mkdir(roleC, root, "d"), c.mkdir(roleB, root, "e")
	inner := c.mkdir(roleC, d, "inner")
	c.links(root, 4)
	c.does(roleB, c.renameOf(root, "d", root, "e"))
	c.sees(root, "d", none)
	c.sees(root, "e", d)
	c.sees(d, "inner", inner)
	c.links(root, 3)
	c.nameless(e)
	c.does(roleC, c.renameOf(d, "inner", root, "d"))
	c.sees(d, "inner", none)
	c.sees(root, "d", inner)
	c.links(root, 4)
	c.links(d, 2)
	if r := c.does(roleC, c.renameOf(root, "d", root, "d")); r.Attr != nil {
		t.Fatalf("a directory onto itself: %+v", r)
	}
	// Without replacing, onto a free name; a file into a directory.
	free := c.renameOf(root, "b", d, "file")
	free.NoReplace = true
	c.does(roleB, free)
	c.sees(d, "file", a)
	c.does(roleC, unlinkOf(d, "file"))
	c.does(roleB, unlinkOf(root, "a2"))
	c.nameless(a)
	c.does(roleB, rmdirOf(root, "e"))
	c.does(roleC, rmdirOf(root, "d"))
	c.links(root, 2)
	// Nothing is made or moved into a directory that is gone.
	last := c.file(roleC, "last")
	for what, command := range map[string]fsapi.Command{
		"create": {Operation: fsapi.Create, Parent: d, Name: "x", Flags: clientFlags},
		"mkdir":  {Operation: fsapi.Mkdir, Parent: d, Name: "x"},
		"link":   {Operation: fsapi.LinkOp, Object: last, Destination: d, DestinationMount: volume, NewName: "x"},
		"rename": c.renameOf(root, "last", d, "x"),
		"unlink": unlinkOf(d, "x"),
		"relink": {Operation: fsapi.LinkOp, Object: a, Destination: root, DestinationMount: volume, NewName: "back"},
	} {
		if r := c.callsAs(roleB, fsapi.Cred{}, command); r.Code != fsapi.NotFound {
			t.Errorf("%s: %v", what, r.Code)
		}
	}
	c.sees(root, "last", last)
	c.net.settle()
	c.enters()
}

// request is C's REQUEST in f, or nil.
func (c *clientWorld) request(f transport.Frame) *record.Request {
	if f.Session != c.ac {
		return nil
	}
	if m, err := record.DecodeControl(f.Body); err == nil {
		if q, ok := m.Payload.(record.Request); ok {
			return &q
		}
	}
	return nil
}

// Between C's look and A's plan B gives the name to another object. A denies what C
// saw. C looks again and does it to what is there now, or says what it finds.
func TestClientLooksAgain(t *testing.T) {
	for what, x := range map[string]struct {
		command func(c *clientWorld, root fsapi.ObjectID) fsapi.Command
		between func(c *clientWorld, root fsapi.ObjectID, n int)
		want    fsapi.Errno
		tries   int
	}{
		"another file": {func(_ *clientWorld, root fsapi.ObjectID) fsapi.Command { return unlinkOf(root, "a") },
			func(c *clientWorld, root fsapi.ObjectID, n int) {
				if n == 1 {
					c.does(roleB, c.renameOf(root, "b", root, "a"))
				}
			}, fsapi.OK, 2},
		"gone": {func(_ *clientWorld, root fsapi.ObjectID) fsapi.Command { return unlinkOf(root, "a") },
			func(c *clientWorld, root fsapi.ObjectID, n int) { c.does(roleB, unlinkOf(root, "a")) }, fsapi.NotFound, 1},
		"another target": {func(c *clientWorld, root fsapi.ObjectID) fsapi.Command { return c.renameOf(root, "a", root, "new") },
			func(c *clientWorld, root fsapi.ObjectID, n int) {
				if n == 1 {
					c.does(roleB, c.renameOf(root, "b", root, "new"))
				}
			}, fsapi.OK, 2},
		"target gone": {func(c *clientWorld, root fsapi.ObjectID) fsapi.Command { return c.renameOf(root, "a", root, "b") },
			func(c *clientWorld, root fsapi.ObjectID, n int) {
				if n == 1 {
					c.does(roleB, unlinkOf(root, "b"))
				}
			}, fsapi.OK, 2},
		// Every time another object: C gives up, and says that nothing was done.
		"never the same": {func(_ *clientWorld, root fsapi.ObjectID) fsapi.Command { return unlinkOf(root, "a") },
			func(c *clientWorld, root fsapi.ObjectID, n int) {
				c.file(roleB, fmt.Sprint("other ", n))
				c.does(roleB, c.renameOf(root, fmt.Sprint("other ", n), root, "a"))
			}, fsapi.Unavailable, nameTries},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			c := newNamesWorld(t, 9220, 256)
			root := c.rootOf(roleC)
			c.file(roleC, "a")
			c.file(roleC, "b")
			c.net.settle()
			n := 0
			c.net.lose.set(func(f transport.Frame) bool {
				if c.request(f) != nil {
					n++
					x.between(c, root, n)
				}
				return false
			})
			got := c.callsAs(roleC, fsapi.Cred{}, x.command(c, root)).Code
			c.net.settle()
			if got != x.want || n != x.tries {
				t.Fatalf("%v after %d tries, want %v after %d", got, n, x.want, x.tries)
			}
			if _, code := c.looksUp(roleB, "a"); (code == fsapi.NotFound) != (x.want != fsapi.Unavailable) {
				t.Fatalf("a: %v", code)
			}
			if !c.quiescent() {
				t.Fatal("A holds it")
			}
			c.net.lose.set(nil)
			c.enters()
		})
	}
}

// If A's plan differs although no name has changed, a new look cures nothing: C asks
// once and says Unavailable, and does not ask for ever.
func TestClientDoesNotRepeatInVain(t *testing.T) {
	c := newNamesWorld(t, 9230, 64)
	root := c.rootOf(roleC)
	c.file(roleC, "a")
	c.file(roleC, "b")
	served := c.net.carriers[roleA].planner
	c.net.carriers[roleA].planner = func(ctx context.Context, m record.NormalControl) (Planning, error) {
		p, err := served(ctx, m)
		if p.Command.Operation == fsapi.Unlink {
			p.Command.Name = "b"
		}
		return p, err
	}
	before := c.net.requestsSent()
	if code := c.callsAs(roleC, fsapi.Cred{}, unlinkOf(root, "a")).Code; code != fsapi.Unavailable {
		t.Fatal(code)
	}
	if n := c.net.requestsSent() - before; n != 1 || !c.quiescent() {
		t.Fatalf("%d REQUESTs", n)
	}
}

// UNLINK of the last name of a file that B is writing, and a RENAME over it. The object gets
// no name again. Without the key all_origin_nameless_end no write fails or is lost, and both
// nodes go on reading the object by its ID. With it each write is either acknowledged before
// the slot that takes the name, or NotFound and in no claim; the object is then gone.
func TestClientUnlinkOfAFileInUse(t *testing.T) {
	bothEnds(t, clientUnlinkOfAFileInUse)
}

func clientUnlinkOfAFileInUse(t *testing.T, edit ...func(*RoleConfig)) {
	c := newNamesWorld(t, 9240, 256, edit...)
	root, ends := c.rootOf(roleC), c.namelessEnds()
	for round, take := range []func(){
		func() { c.does(roleC, unlinkOf(root, "file")) },
		func() { c.does(roleC, c.renameOf(root, "other", root, "file")) },
	} {
		file := c.file(roleC, "file")
		c.file(roleC, "other")
		var writer sync.WaitGroup
		started := make(chan struct{})
		acked, over := "", false
		writer.Go(func() {
			for n := range 12 {
				if n == 3 {
					close(started)
				}
				if r := c.callsAs(roleB, fsapi.Cred{}, fsapi.Command{Operation: fsapi.Write, Object: file, Offset: int64(n), Data: []byte{byte('a' + n)}}); r.Code == fsapi.OK && r.Count == 1 && !over {
					acked += string(rune('a' + n))
				} else if over = true; !ends || r.Code != fsapi.NotFound {
					t.Errorf("round %d, write %d: %+v", round, n, r)
				}
			}
		})
		<-started
		take()
		writer.Wait()
		c.nameless(file)
		if m := c.endingModel(); len(acked) < 3 || string(m.data[file]) != acked || ends && m.late != 0 {
			t.Fatalf("round %d: %q acknowledged, %q in the claims, %d changes after the end", round, acked, m.data[file], m.late)
		}
		for _, i := range []int{roleB, roleC} {
			if ends {
				break
			}
			if r := c.does(i, fsapi.Command{Operation: fsapi.Read, Object: file, Size: 64}); string(r.Data) != "abcdefghijkl" {
				t.Fatalf("round %d, node %d reads %q", round, i, r.Data)
			}
		}
		if r := c.callsAs(roleB, fsapi.Cred{}, fsapi.Command{Operation: fsapi.LinkOp, Object: file, Destination: root, DestinationMount: c.authority.Volumes[0].Volume, NewName: "back"}); r.Code != fsapi.NotFound {
			t.Fatalf("round %d: a new name: %v", round, r.Code)
		}
		if round == 0 {
			c.does(roleC, unlinkOf(root, "other"))
		}
	}
	c.net.settle()
	c.enters()
}

// race runs one command at each node at once and returns their codes.
func (c *clientWorld) race(ofB, ofC fsapi.Command) (b, a fsapi.Errno) {
	c.t.Helper()
	var both sync.WaitGroup
	both.Go(func() { b = c.callsAs(roleB, fsapi.Cred{}, ofB).Code })
	both.Go(func() { a = c.callsAs(roleC, fsapi.Cred{}, ofC).Code })
	both.Wait()
	return b, a
}

// Two nodes on the same names at once. Exactly one order explains each round; nobody
// hears Unavailable or IO, and A never keeps a slot.
func TestClientNameRaces(t *testing.T) {
	bothEnds(t, clientNameRaces)
}

func clientNameRaces(t *testing.T, edit ...func(*RoleConfig)) {
	type outcome struct{ b, c fsapi.Errno }
	for what, x := range map[string]struct {
		round func(c *clientWorld, root fsapi.ObjectID) (ofB, ofC fsapi.Command, after func(outcome))
		want  []outcome
	}{
		"rmdir and create in it": {func(c *clientWorld, root fsapi.ObjectID) (fsapi.Command, fsapi.Command, func(outcome)) {
			d := c.mkdir(roleC, root, "d")
			return fsapi.Command{Operation: fsapi.Create, Parent: d, Name: "x", Flags: clientFlags}, rmdirOf(root, "d"), func(o outcome) {
				if o.b == fsapi.OK {
					c.does(roleB, unlinkOf(d, "x"))
					c.does(roleB, rmdirOf(root, "d"))
				}
			}
		}, []outcome{{fsapi.OK, fsapi.NotEmpty}, {fsapi.NotFound, fsapi.OK}}},
		"two renames that make a loop": {func(c *clientWorld, root fsapi.ObjectID) (fsapi.Command, fsapi.Command, func(outcome)) {
			x, y := c.mkdir(roleC, root, "x"), c.mkdir(roleC, root, "y")
			return c.renameOf(root, "x", y, "in"), c.renameOf(root, "y", x, "in"), func(o outcome) {
				// The one that is still in the root holds the other.
				top, in, name := y, x, "y"
				if o.c == fsapi.OK {
					top, in, name = x, y, "x"
				}
				c.sees(root, name, top)
				c.sees(top, "in", in)
				c.does(roleB, rmdirOf(top, "in"))
				c.does(roleB, rmdirOf(root, name))
				c.links(root, 2)
			}
		}, []outcome{{fsapi.OK, fsapi.Invalid}, {fsapi.Invalid, fsapi.OK}}},
		"rename and unlink of one name": {func(c *clientWorld, root fsapi.ObjectID) (fsapi.Command, fsapi.Command, func(outcome)) {
			a := c.file(roleC, "a")
			return c.renameOf(root, "a", root, "b"), unlinkOf(root, "a"), func(o outcome) {
				if o.b == fsapi.OK {
					c.sees(root, "b", a)
					c.does(roleC, unlinkOf(root, "b"))
				}
				c.nameless(a)
			}
		}, []outcome{{fsapi.OK, fsapi.NotFound}, {fsapi.NotFound, fsapi.OK}}},
		"rename over a name and unlink of it": {func(c *clientWorld, root fsapi.ObjectID) (fsapi.Command, fsapi.Command, func(outcome)) {
			a, b := c.file(roleC, "a"), c.file(roleC, "b")
			return c.renameOf(root, "a", root, "b"), unlinkOf(root, "b"), func(outcome) {
				c.sees(root, "a", fsapi.ObjectID{})
				c.nameless(b)
				if _, code := c.looksUp(roleB, "b"); code == fsapi.OK { // the unlink was first
					c.sees(root, "b", a)
					c.does(roleC, unlinkOf(root, "b"))
				}
				c.nameless(a)
			}
		}, []outcome{{fsapi.OK, fsapi.OK}}},
		"unlink of one name": {func(c *clientWorld, root fsapi.ObjectID) (fsapi.Command, fsapi.Command, func(outcome)) {
			a := c.file(roleC, "a")
			return unlinkOf(root, "a"), unlinkOf(root, "a"), func(outcome) { c.nameless(a) }
		}, []outcome{{fsapi.OK, fsapi.NotFound}, {fsapi.NotFound, fsapi.OK}}},
		"swap by two renames": {func(c *clientWorld, root fsapi.ObjectID) (fsapi.Command, fsapi.Command, func(outcome)) {
			a, b := c.file(roleC, "a"), c.file(roleC, "b")
			return c.renameOf(root, "a", root, "b"), c.renameOf(root, "b", root, "a"), func(outcome) {
				// Whoever was first, his object was moved back: one name, and the other object has none.
				object, code := c.looksUp(roleB, "a")
				name := "a"
				if code != fsapi.OK {
					object, _ = c.looksUp(roleB, "b")
					name = "b"
				}
				if object != a && object != b {
					c.t.Errorf("the name has %v", object)
				}
				c.links(object, 1)
				c.does(roleC, unlinkOf(root, name))
				c.nameless(a)
				c.nameless(b)
			}
		}, []outcome{{fsapi.OK, fsapi.OK}}},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			seen := map[outcome]int{}
			for seed := range uint64(8) {
				c := newNamesWorld(t, 9300+seed, 64, edit...)
				root := c.rootOf(roleC)
				c.file(roleB, "first") // A has a cut to answer from
				for range 4 {
					ofB, ofC, after := x.round(c, root)
					o := outcome{}
					o.b, o.c = c.race(ofB, ofC)
					if !slices.Contains(x.want, o) {
						t.Fatalf("%v; A: %v", o, c.net.carriers[roleA].LastError())
					}
					seen[o]++
					after(o)
					if !c.quiescent() || c.sessionOf(roleC) != c.ac {
						t.Fatal("A holds something, or the session is gone")
					}
				}
				c.net.settle()
				c.enters()
			}
			t.Log(seen)
		})
	}
}

// The session ends at every message of each operation, the looks included, and C comes
// back. It was done once or not at all, as C was told if C was told. The same call once
// more then does it, or finds that it is done.
func TestClientNameSessionLost(t *testing.T) {
	bothEnds(t, clientNameSessionLost)
}

func clientNameSessionLost(t *testing.T, edit ...func(*RoleConfig)) {
	for name, of := range map[string]func(c *clientWorld, root fsapi.ObjectID) fsapi.Command{
		"unlink": func(_ *clientWorld, root fsapi.ObjectID) fsapi.Command { return unlinkOf(root, "file") },
		"rmdir":  func(_ *clientWorld, root fsapi.ObjectID) fsapi.Command { return rmdirOf(root, "dir") },
		"rename": func(c *clientWorld, root fsapi.ObjectID) fsapi.Command {
			return c.renameOf(root, "file", root, "other")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cut := func(k int64) (code fsapi.Errno, applied bool, n int64) {
				c := newNamesWorld(t, 9400+uint64(k), 64, edit...)
				root := c.rootOf(roleC)
				file, dir, other := c.file(roleC, "file"), c.mkdir(roleC, root, "dir"), c.file(roleC, "other")
				c.net.settle()
				effects := func() (n int) {
					for _, claim := range c.everyClaim() {
						if claim.Evidence != nil && !claim.Evidence.NoEffect {
							n++
						}
					}
					return n
				}
				command := of(c, root)
				is := func() bool {
					object, found := c.looksUp(roleB, command.Name)
					if found == fsapi.OK && object != file && object != dir {
						t.Fatalf("cut %d: %q has another object", k, command.Name)
					}
					return found == fsapi.NotFound
				}
				seen := c.cutAt(k)
				code = c.done(roleC, command).Code
				c.net.settle()
				n = seen()
				c.net.lose.set(nil)
				if k > 0 && n >= k {
					c.away(roleC, c.ac)
					c.net.settle()
					c.net.open(roleA, roleC)
				}
				c.until("A has nothing open", c.quiescent)
				c.net.settle()
				applied = is()
				if got := effects(); (got == 4) != applied || got > 4 {
					t.Fatalf("cut %d: %d effects, applied %v", k, got, applied)
				}
				// Once more, as a client that heard nothing does.
				want := fsapi.OK
				if applied {
					want = fsapi.NotFound
				}
				if again := c.done(roleC, command).Code; again != want || !is() || effects() != 4 {
					t.Fatalf("cut %d: %v, and again %v, %d effects", k, code, again, effects())
				}
				if name == "rename" {
					c.sees(root, "other", file)
					c.nameless(other)
				}
				c.net.settle()
				c.enters()
				c.writes(roleB, "of B")
				c.writes(roleC, "of C")
				return code, applied, n
			}
			code, applied, total := cut(0)
			if code != fsapi.OK || !applied {
				t.Fatalf("without a cut: %v, %v", code, applied)
			}
			heard := map[fsapi.Errno]int{}
			for k := int64(1); k <= total; k++ {
				code, applied, _ := cut(k)
				heard[code]++
				if code != fsapi.IO && (code != fsapi.OK || !applied) && (code != fsapi.Unavailable || applied) {
					t.Fatalf("cut %d: %v, applied %v", k, code, applied)
				}
			}
			if heard[fsapi.IO] == 0 || heard[fsapi.Unavailable] == 0 {
				t.Fatalf("%d messages: %v", total, heard)
			}
		})
	}
}

// The REQUEST of a finished UNLINK, RMDIR or RENAME reaches A again when its name has a
// new object, or the same one again. Nothing is done to either.
func TestClientNameRequestRepeated(t *testing.T) {
	for _, ledger := range []bool{true, false} {
		for name, of := range map[string]func(c *clientWorld, root fsapi.ObjectID) fsapi.Command{
			"unlink": func(_ *clientWorld, root fsapi.ObjectID) fsapi.Command { return unlinkOf(root, "file") },
			"rmdir":  func(_ *clientWorld, root fsapi.ObjectID) fsapi.Command { return rmdirOf(root, "dir") },
			"rename": func(c *clientWorld, root fsapi.ObjectID) fsapi.Command {
				return c.renameOf(root, "file", root, "moved")
			},
		} {
			t.Run(fmt.Sprint(name, " ", ledger), func(t *testing.T) {
				c := newHolderWorld(t, 9500)
				if ledger {
					c = newNamesWorld(t, 9501, 64)
				}
				root := c.rootOf(roleC)
				old := map[string]fsapi.ObjectID{"file": c.file(roleC, "file"), "dir": c.mkdir(roleC, root, "dir")}
				command := of(c, root)
				command.Mount = c.authority.Volumes[0].Volume
				k := c.clients[roleC]
				call := clientCall{request: fsapi.NewRequest(fsapi.Cred{}), command: command}
				seen, code := k.look(call)
				if code != fsapi.OK || seen.object != old[command.Name] {
					t.Fatal(code, seen)
				}
				q, object, err := k.claim(call, originStream(c.authority, c.nodes[roleC].launch.Node, k.repl.roles.cfg.Journal), &seen)
				if err != nil {
					t.Fatal(err)
				}
				if code := c.asks(roleC, q, object); code != fsapi.OK {
					t.Fatal(code)
				}
				c.net.settle()
				var sent record.NormalControl
				for _, f := range c.r9Sent(roleC, roleA) {
					if m, err := record.DecodeControl(f.Body); err == nil {
						if r, ok := m.Payload.(record.Request); ok && r.Operation == q.Operation {
							sent = m
						}
					}
				}
				again := func(what string, object fsapi.ObjectID) {
					t.Helper()
					c.net.settle()
					slots := c.published()
					p, err := c.net.carriers[roleA].planner(t.Context(), sent)
					if err != nil {
						t.Fatal(err)
					}
					if _, err = c.nodes[roleA].r.Request(t.Context(), sent, p); err != nil {
						t.Fatal(err)
					}
					c.net.settle()
					var said fsapi.Errno
					for _, f := range c.r9Sent(roleA, roleC) {
						if m, err := record.DecodeControl(f.Body); err == nil {
							if a, ok := m.Payload.(record.RequestReply); ok && a.Operation == q.Operation {
								said = fsapi.Errno(a.Code)
							}
						}
					}
					c.sees(root, command.Name, object)
					if said == fsapi.OK || ledger && said != fsapi.Stale || c.published() != slots || !c.quiescent() {
						t.Fatalf("%s: %v, slot %d after %d", what, said, c.published(), slots)
					}
					t.Logf("%s: %v", what, said)
				}
				var fresh fsapi.ObjectID
				if name == "rmdir" {
					fresh = c.mkdir(roleB, root, command.Name)
				} else {
					fresh = c.file(roleB, command.Name)
				}
				again("a new object", fresh)
				if name == "rename" { // the very object is back under the old name
					c.does(roleB, c.renameOf(root, "moved", root, "file"))
					again("the same object", old["file"])
				}
			})
		}
	}
}

// nameHistory: two nodes unlink, remove, rename, create and make directories on a few
// names of the root and of one directory, which one of them may remove.
func nameHistory(t *testing.T, seed uint64, loses bool, edit ...func(*RoleConfig)) *history {
	h := newHistory(t, seed, edit...)
	h.byName = true
	root, volume := h.rootOf(roleC), h.authority.Volumes[0].Volume
	create := func(name string) {
		h.calls(roleC, sim.ConcurrentIntent{Kind: "create", Source: h.path(name), Mode: 0o644}, fsapi.Command{Operation: fsapi.Create, Parent: root, Name: name, Mode: 0o644, Flags: clientFlags})
	}
	mkdir := func(name string) {
		h.calls(roleC, sim.ConcurrentIntent{Kind: "mkdir", Source: h.path(name), Mode: 0o755}, fsapi.Command{Operation: fsapi.Mkdir, Parent: root, Name: name, Mode: 0o755})
	}
	create("a")
	h.calls(roleC, sim.ConcurrentIntent{Kind: "write", Source: h.path("a"), Data: []byte("of a")}, fsapi.Command{Operation: fsapi.Write, Object: h.objects["a"], Data: []byte("of a")})
	h.calls(roleB, sim.ConcurrentIntent{Kind: "link", Source: h.path("a"), Destination: h.path("b")}, fsapi.Command{Operation: fsapi.LinkOp, Object: h.objects["a"], Destination: root, DestinationMount: volume, NewName: "b"})
	mkdir("d")
	mkdir("e")
	h.d = h.objects["d"]
	names := []string{"a", "b", "e", "d/a", "d/b"}
	step := func(h *history, i int, rng *rand.Rand) {
		name, to := names[rng.IntN(len(names))], names[rng.IntN(len(names))]
		kind := rng.IntN(9)
		if kind == 0 {
			name = "d"
		}
		parent, base := h.at(name)
		switch {
		case kind <= 1:
			h.calls(i, sim.ConcurrentIntent{Kind: "rmdir", Source: h.path(name)}, rmdirOf(parent, base))
		case kind <= 3:
			h.calls(i, sim.ConcurrentIntent{Kind: "unlink", Source: h.path(name)}, unlinkOf(parent, base))
		case kind == 4:
			h.calls(i, sim.ConcurrentIntent{Kind: "create", Source: h.path(name), Mode: 0o600}, fsapi.Command{Operation: fsapi.Create, Parent: parent, Name: base, Mode: 0o600, Flags: clientFlags})
		case kind == 5:
			h.calls(i, sim.ConcurrentIntent{Kind: "mkdir", Source: h.path(name), Mode: 0o700}, fsapi.Command{Operation: fsapi.Mkdir, Parent: parent, Name: base, Mode: 0o700})
		default:
			target, newName := h.at(to)
			command := h.renameOf(parent, base, target, newName)
			command.NoReplace = rng.IntN(4) == 0
			h.calls(i, sim.ConcurrentIntent{Kind: "rename", Source: h.path(name), Destination: h.path(to), NoReplace: command.NoReplace}, command)
		}
	}
	return h.run(loses, step, append(names, "d"))
}

// Some order of the calls explains every answer and every name, number of links and
// size that was read, in every third run with C's session lost in the middle.
func TestClientNameHistories(t *testing.T) {
	var mu sync.Mutex
	kinds, refused := map[string]int{}, map[string]int{}
	var doubts atomic.Int64
	t.Run("seeds", func(t *testing.T) {
		for seed := range uint64(60) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				h := nameHistory(t, 9600+seed, seed%3 == 2)
				mu.Lock()
				defer mu.Unlock()
				for _, call := range h.trace.Calls {
					switch call.Reply.Status {
					case "indeterminate":
						doubts.Add(1)
					case "committed":
						kinds[call.Intent.Kind]++
					default:
						refused[call.Intent.Kind+" "+call.Reply.Code]++
					}
				}
			})
		}
	})
	for _, kind := range []string{"unlink", "rmdir", "rename"} {
		if kinds[kind] == 0 {
			t.Errorf("no %s was ever done", kind)
		}
	}
	if doubts.Load() == 0 {
		t.Error("no call was ever in doubt")
	}
	t.Logf("done: %v, in doubt: %d, refused: %v", kinds, doubts.Load(), refused)
}

// On a volume that A's view has no more room for, a RENAME is NoSpace,
// UNLINK and RMDIR still pass. The bytes of an object without a name stay in use, as nobody tells A who
// has it open. A TRUNCATE to 0 first makes room. With the key all_origin_nameless_end the
// UNLINK makes the room itself, and so does a RENAME over the file that fills the volume.
func TestClientNamesOnAFullVolume(t *testing.T) {
	bothEnds(t, clientNamesOnAFullVolume)
}

func clientNamesOnAFullVolume(t *testing.T, edit ...func(*RoleConfig)) {
	if len(edit) > 0 {
		c, file, create := fullVolume(t, edit...)
		small, root := c.done(roleC, fsapi.Command{Operation: fsapi.Lookup, Parent: create.Parent, Name: "small", Unreferenced: true}).Attr.Object, create.Parent
		c.does(roleC, c.renameOf(root, "small", root, "file"))
		c.nameless(file)
		c.sees(root, "file", small)
		c.does(roleC, create)
		c.does(roleC, fsapi.Command{Operation: fsapi.Write, Object: small, Data: make([]byte, 16384)})
		c.net.settle()
		c.enters()
	}
	c, file, create := fullVolume(t, edit...)
	root := create.Parent
	if r := c.done(roleC, c.renameOf(root, "small", root, "moved to a longer name")); r.Code != fsapi.NoSpace {
		t.Fatalf("RENAME needs room for the new name: %v", r.Code)
	}
	for _, command := range []fsapi.Command{unlinkOf(root, "small"), rmdirOf(root, "dir"), unlinkOf(root, "file")} {
		c.does(roleC, command)
	}
	if !c.namelessEnds() {
		if r := c.done(roleC, create); r.Code != fsapi.NoSpace {
			t.Fatalf("the bytes of the unlinked file: %v", r.Code)
		}
		c.does(roleC, fsapi.Command{Operation: fsapi.Truncate, Object: file})
	}
	c.does(roleC, create)
	c.net.settle()
	c.enters()
}

// fullVolume has no room for the CREATE that it returns. "file" takes nearly all of it; "small"
// and "dir" are empty.
func fullVolume(t *testing.T, edit ...func(*RoleConfig)) (*clientWorld, fsapi.ObjectID, fsapi.Command) {
	t.Helper()
	c := newNamesWorld(t, 9250, 256, edit...)
	root := c.rootOf(roleC)
	file := c.file(roleC, "file")
	c.file(roleC, "small")
	c.mkdir(roleC, root, "dir")
	create := fsapi.Command{Operation: fsapi.Create, Parent: root, Name: "new", Flags: clientFlags}
	offset := int64(0)
	for _, size := range []int64{16384, 4096, 512, 64, 8, 1} {
		for c.done(roleC, fsapi.Command{Operation: fsapi.Write, Object: file, Offset: offset, Data: make([]byte, size)}).Code == fsapi.OK {
			offset += size
		}
	}
	if r := c.done(roleC, create); r.Code != fsapi.NoSpace {
		t.Fatalf("not full after %d bytes: %v", offset, r.Code)
	}
	if r := c.done(roleC, c.renameOf(root, "small", root, "moved")); r.Code != fsapi.NoSpace {
		t.Fatalf("RENAME needs room: %v", r.Code)
	}
	return c, file, create
}

// The histories of TestClientNameHistories hold with the key all_origin_nameless_end too: by
// name nobody can tell the difference.
func TestClientNameHistoriesNamelessEnd(t *testing.T) {
	for seed := range uint64(24) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			nameHistory(t, 9600+seed, seed%3 == 2, namelessEnd)
		})
	}
}

// A volume on which nothing was ever done has no cut to answer from: the three find
// nothing there and do nothing.
func TestClientNamesOnAFreshVolume(t *testing.T) {
	c := newNamesWorld(t, 9260, 64)
	root := c.rootOf(roleC)
	before := c.net.requestsSent()
	for _, command := range []fsapi.Command{unlinkOf(root, "a"), rmdirOf(root, "a"), c.renameOf(root, "a", root, "b")} {
		if r := c.done(roleC, command); r.Code != fsapi.Unavailable {
			t.Errorf("operation %d: %v", command.Operation, r.Code)
		}
	}
	if c.net.requestsSent() != before || !c.quiescent() {
		t.Fatal("something was sent")
	}
	c.writes(roleC, "a")
	c.does(roleB, unlinkOf(root, "a"))
}

// The oracle knows RMDIR: a history with one passes, and fails with another answer.
func TestClientNameHistoryOracle(t *testing.T) {
	h := newHistory(t, 9791)
	root := h.rootOf(roleC)
	mkdir := func(parent fsapi.ObjectID, path, name string) {
		h.calls(roleC, sim.ConcurrentIntent{Kind: "mkdir", Source: h.path(path), Mode: 0o755}, fsapi.Command{Operation: fsapi.Mkdir, Parent: parent, Name: name, Mode: 0o755})
	}
	mkdir(root, "d", "d")
	h.d = h.objects["d"]
	mkdir(h.d, "d/a", "a")
	h.calls(roleB, sim.ConcurrentIntent{Kind: "rmdir", Source: h.path("d")}, rmdirOf(root, "d"))
	h.calls(roleB, sim.ConcurrentIntent{Kind: "rmdir", Source: h.path("d/a")}, rmdirOf(h.d, "a"))
	h.probes(roleB, "d")
	limits := sim.ConcurrentLimits{States: 1_000_000}
	if r := sim.CheckConcurrentHistory(t.Context(), h.trace, limits); r.Verdict != sim.ConcurrentPass || h.trace.Calls[2].Reply.Code != "not_empty" || h.trace.Calls[3].Reply.Code != "ok" {
		t.Fatalf("%s: %s", r.Verdict, r.Reason)
	}
	for what, change := range map[string]func(*sim.ConcurrentTrace){
		"another refusal":   func(w *sim.ConcurrentTrace) { w.Calls[2].Reply.Code = "type" },
		"not removed":       func(w *sim.ConcurrentTrace) { w.Reads[0].Probe.Observed.Nlink = 3 },
		"nothing was there": func(w *sim.ConcurrentTrace) { w.Calls[3].Reply.Status, w.Calls[3].Reply.Code = "rejected", "not_found" },
	} {
		wrong := h.trace.Clone()
		change(&wrong)
		if r := sim.CheckConcurrentHistory(t.Context(), wrong, limits); r.Verdict != sim.ConcurrentFail {
			t.Errorf("%s: %s: %s", what, r.Verdict, r.Reason)
		}
	}
}
