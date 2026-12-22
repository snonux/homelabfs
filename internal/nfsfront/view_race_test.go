package nfsfront

import (
	"bytes"
	"context"
	"encoding/binary"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Moves across a view's boundary while a call is being checked (batch
// review of oa5, items 1 to 3). The second view is a server outside the
// ViewSet, so nothing holds its renames back.

// before runs hook ahead of every command it passes on.
type before struct {
	inner fsapi.Filesystem
	hook  func(fsapi.Command)
}

func (b *before) Dispatch(ctx context.Context, r *fsapi.Request, c fsapi.Command) error {
	if b.hook != nil {
		b.hook(c)
	}
	return b.inner.Dispatch(ctx, r, c)
}

// raceView serves view /in of a planted volume through b.
func raceView(t *testing.T) (v viewTree, rw, c *client, s *Server, b *before) {
	t.Helper()
	r := newRig(t, nil)
	rw = r.dial()
	v = plant(t, rw)
	b = &before{inner: r.vol.Service}
	s, err := New(r.viewConfig(b, View{Subtree: objectOf(t, v.in)}, nil))
	if err != nil {
		t.Fatal(err)
	}
	return v, rw, r.listen(s).dial(), s, b
}

// once runs f at the first command match accepts.
func once(match func(fsapi.Command) bool, f func()) func(fsapi.Command) {
	ran := false
	return func(c fsapi.Command) {
		if !ran && match(c) {
			ran = true
			f()
		}
	}
}

func mustMove(t *testing.T, c *client, from []byte, a string, to []byte, b string) {
	t.Helper()
	if st := c.rename(from, a, to, b); st != nfs3OK {
		t.Error("RENAME", a, st)
	}
}

func refusedWrite(t *testing.T, c, rw *client, fh []byte) {
	t.Helper()
	if st, _, _, _ := c.write(fh, 0, []byte("EVIL"), stableFileSync); st != nfs3ErrStale {
		t.Error("WRITE to a file that was never in the view during the call:", st)
	}
	if _, data, _ := rw.read(fh, 0, 100); string(data) != "data" {
		t.Errorf("the outside file holds %q", data)
	}
}

// TestSubtreeRaceKnownEdges (item 1): the edges g->sub and sub->in are each
// true when looked at, but never at the same time.
func TestSubtreeRaceKnownEdges(t *testing.T) {
	v, rw, c, _, b := raceView(t)
	if st, _ := c.getattr(v.g); st != nfs3OK {
		t.Fatal(st)
	}
	mustMove(t, rw, v.in, "sub", v.out, "sub")
	in := objectOf(t, v.in)
	b.hook = once(func(c fsapi.Command) bool { return c.Operation == fsapi.Getattr && c.Object == in }, func() {
		mustMove(t, rw, v.sub, "g", v.out, "g")
		mustMove(t, rw, v.out, "sub", v.in, "sub")
	})
	refusedWrite(t, c, rw, v.g)
}

// TestSubtreeRaceSearch (item 2): the same without a remembered edge.
func TestSubtreeRaceSearch(t *testing.T) {
	v, rw, c, _, b := raceView(t)
	sub := objectOf(t, v.sub)
	b.hook = once(func(c fsapi.Command) bool { return c.Operation == fsapi.Readdir && c.Object == sub }, func() {
		mustMove(t, rw, v.in, "sub", v.out, "sub")
		mustMove(t, rw, v.out, "f", v.sub, "of")
	})
	refusedWrite(t, c, rw, v.of)
}

// TestSubtreeRaceDotDot (item 3): the directory leaves the view between its
// check and the LOOKUP of "..".
func TestSubtreeRaceDotDot(t *testing.T) {
	v, rw, c, s, b := raceView(t)
	// The front end's own counters see only references it kept, so count the
	// FORGETs: each refused lookup must give back the parent it acquired.
	forgets := map[fsapi.ObjectID]uint64{}
	counting := func(hook func(fsapi.Command)) func(fsapi.Command) {
		return func(c fsapi.Command) {
			if c.Operation == fsapi.Forget {
				forgets[c.Object] += c.Count
			}
			hook(c)
		}
	}
	forgot := func(what string, parent []byte) {
		t.Helper()
		if id := objectOf(t, parent); len(forgets) != 1 || forgets[id] != 1 {
			t.Errorf("%s: FORGETs %v, want one of %v", what, forgets, id)
		}
		clear(forgets)
	}
	b.hook = counting(once(func(c fsapi.Command) bool { return c.Operation == fsapi.Lookup && c.Name == ".." }, func() {
		mustMove(t, rw, v.sub, "deep", v.out, "deep")
	}))
	st, d := c.nfs(procLookup, diropArgs(v.deep, "..").b)
	if st != nfs3ErrStale {
		t.Fatal("LOOKUP '..' of a directory moved out:", st)
	}
	bare(t, procLookup, d)
	forgot("moved out", v.out)
	if s.HeldReferences() != 0 || s.LeakedReferences() != 0 {
		t.Fatal("the refused lookup left a reference", s.HeldReferences(), s.LeakedReferences())
	}
	// Moved within the view after the lookup: the parent found is no longer
	// the parent, so the client asks again.
	b.hook = nil
	mustMove(t, rw, v.out, "deep", v.sub, "deep")
	looked := false
	b.hook = counting(once(func(c fsapi.Command) bool {
		after := looked
		looked = looked || c.Operation == fsapi.Lookup && c.Name == ".."
		return after
	}, func() { mustMove(t, rw, v.sub, "deep", v.in, "deep") }))
	if st, _ := c.lookup(v.deep, ".."); st != nfs3ErrJukebox {
		t.Fatal("LOOKUP '..' of a directory moved within the view:", st)
	}
	forgot("moved within", v.sub)
	if st, fh := c.lookup(v.deep, ".."); st != nfs3OK || !bytes.Equal(fh, v.in) {
		t.Fatal("LOOKUP '..' asked again:", st)
	}
}

// TestSubtreeRaceBound: a path that changes during every try ends in
// JUKEBOX, neither in a pass nor in a loop.
func TestSubtreeRaceBound(t *testing.T) {
	v, rw, c, _, b := raceView(t)
	in, n := objectOf(t, v.in), 0
	b.hook = func(c fsapi.Command) {
		if (c.Operation == fsapi.Getattr || c.Operation == fsapi.Readdir) && c.Object == in {
			n++
			if st, _ := rw.create(v.sub, "n"+string(rune('a'+n)), createGuarded, 0o644); st != nfs3OK {
				t.Error("CREATE", st)
			}
			if st, _ := rw.create(v.in, "n"+string(rune('a'+n)), createGuarded, 0o644); st != nfs3OK {
				t.Error("CREATE", st)
			}
		}
	}
	if st, _ := c.getattr(v.h); st != nfs3ErrJukebox {
		t.Fatal("GETATTR while the path keeps changing:", st)
	}
	if n > 6*confineTries {
		t.Fatal("tries", n)
	}
	b.hook = nil
	if st, _ := c.getattr(v.h); st != nfs3OK {
		t.Fatal("GETATTR once it is quiet:", st)
	}
}

// TestViewSetHoldsMovesBack: within a ViewSet no RENAME, REMOVE or RMDIR of
// another view lands between the start of a call's check and its last service
// command. Each change starts once at the first command of the check, which
// the lock must therefore already cover, and once at the call's own command.
func TestViewSetHoldsMovesBack(t *testing.T) {
	r := newRig(t, nil)
	b := &before{inner: r.vol.Service}
	vs := newViewSetRig(t, r, func(i int) fsapi.Filesystem {
		if i == 2 {
			return b
		}
		return nil
	})
	v := vs.tree
	rw, c := vs.rigs[0].dial(), vs.rigs[2].dial()
	ok := must(t)
	f2 := ok(rw.create(v.in, "f2", createGuarded, 0o644))
	g2 := ok(rw.create(v.sub, "g2", createGuarded, 0o644))
	e1, e2 := ok(rw.mkdir(v.in, "e1", 0o755)), ok(rw.mkdir(v.in, "e2", 0o755))
	for name, fh := range map[string][]byte{"alias": v.f, "alias2": f2} {
		if st, _ := rw.link(fh, v.out, name); st != nfs3OK {
			t.Fatal(st)
		}
	}
	read := func(fh []byte) uint32 { st, _, _ := c.read(fh, 0, 10); return st }
	list := func(fh []byte) uint32 { return c.readdir(false, fh, 0, [8]byte{}, 4096).status }
	const check, call = "check", "call"
	for name, x := range map[string]struct {
		fh   []byte
		at   string
		use  func([]byte) uint32
		move func() uint32
	}{
		"RENAME during the check": {v.g, check, read, func() uint32 { return rw.rename(v.sub, "g", v.out, "g") }},
		"RENAME before the call":  {g2, call, read, func() uint32 { return rw.rename(v.sub, "g2", v.out, "g2") }},
		"REMOVE during the check": {v.f, check, read, func() uint32 { return rw.dirop(procRemove, v.in, "f") }},
		"REMOVE before the call":  {f2, call, read, func() uint32 { return rw.dirop(procRemove, v.in, "f2") }},
		"RMDIR during the check":  {e1, check, list, func() uint32 { return rw.dirop(procRmdir, v.in, "e1") }},
		"RMDIR before the call":   {e2, call, list, func() uint32 { return rw.dirop(procRmdir, v.in, "e2") }},
	} {
		moved := make(chan uint32, 1)
		id := objectOf(t, x.fh)
		b.hook = once(func(c fsapi.Command) bool {
			if x.at == check {
				return true
			}
			// The check never opens anything, and reads only directories
			// above the object.
			return c.Operation == fsapi.Open || c.Operation == fsapi.Readdir && c.Object == id
		}, func() {
			go func() { moved <- x.move() }()
			select {
			case st := <-moved:
				t.Error(name, "landed during the call", st)
				moved <- st
			case <-time.After(300 * time.Millisecond):
			}
		})
		if st := x.use(x.fh); st != nfs3OK {
			t.Error(name, "the call answers", st)
		}
		select {
		case st := <-moved:
			if st != nfs3OK {
				t.Error(name, st)
			}
		case <-time.After(10 * time.Second):
			t.Fatal(name, "never ran")
		}
		if st, _ := c.getattr(x.fh); st != nfs3ErrStale {
			t.Error(name, "afterwards the handle answers", st)
		}
	}
}

func TestEdgeTableEviction(t *testing.T) {
	id := func(n int) (o fsapi.ObjectID) {
		o.Home = stubVolume
		binary.BigEndian.PutUint64(o.Allocation[:], uint64(n)+1)
		return o
	}
	var e edgeTable
	for n := range maxEdges + 100 {
		e.set(id(n), edge{dir: stubRoot, revision: uint64(n) + 1})
		if got, ok := e.get(id(n)); !ok || got.revision != uint64(n)+1 {
			t.Fatal("the edge just set is missing", n)
		}
	}
	if len(e.m) != maxEdges {
		t.Fatal("edges", len(e.m))
	}
	// Changing a known edge of a full table evicts nothing.
	e.set(id(maxEdges+99), edge{dir: stubChild})
	if got, ok := e.get(id(maxEdges + 99)); !ok || got.dir != stubChild || len(e.m) != maxEdges {
		t.Fatal("update of a full table", got, ok, len(e.m))
	}
}

// TestSubtreeClimbLimit: remembered edges that form a loop end the walk; the
// search then answers.
func TestSubtreeClimbLimit(t *testing.T) {
	v, rw, c, s, b := raceView(t)
	in, sub, deep := objectOf(t, v.in), objectOf(t, v.sub), objectOf(t, v.deep)
	revision := func(id fsapi.ObjectID) uint64 {
		n, err := s.revision(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	s.edges.set(sub, edge{dir: deep, revision: revision(deep)})
	s.edges.set(deep, edge{dir: sub, revision: revision(sub)})
	n := 0
	b.hook = func(c fsapi.Command) { n++ }
	if st, _ := c.getattr(v.deep); st != nfs3OK {
		t.Fatal("GETATTR over a loop of edges", st)
	}
	if n < maxClimb || n > maxClimb+50 {
		t.Fatal("commands", n)
	}
	if e, _ := s.edges.get(sub); e.dir != in {
		t.Fatal("the search did not repair the edge")
	}
	_ = rw
}
