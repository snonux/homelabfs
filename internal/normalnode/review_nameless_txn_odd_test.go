package normalnode

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Creates whose IDs are wrong in other ways than "not its operation": each hears no, takes no slot, and the next write goes on.
func TestReviewNamelessOddIDsAreDenied(t *testing.T) {
	w := newReviewNamelessWorld(t, 2291)
	w.a.handsOver.Store(true)
	root := w.image().Root
	create := func(name string) fsapi.Command {
		c := reviewLaterCreate(name)
		c.Mount, c.Parent = root.Home, root
		return c
	}
	good := func(role int, name string) fsapi.ObjectID {
		t.Helper()
		w.n++
		if !w.write(role, create(name), fsapi.ObjectID{}, nil) {
			t.Fatalf("role %d: nobody can write any more", role)
		}
		for _, e := range w.image().Entries {
			if e.Name == name {
				return *e.Target
			}
		}
		t.Fatal("no file")
		return fsapi.ObjectID{}
	}
	lives := good(roleA, "lives")
	ended := good(roleA, "ended")
	remove := fsapi.Command{Operation: fsapi.Unlink, Mount: root.Home, Parent: root, Name: "ended"}
	if w.n++; !w.write(roleA, remove, ended, nil) {
		t.Fatal("no unlink")
	}
	for name, operation := range map[string]fsapi.UUID{"the root": root.Allocation, "a file that lives": lives.Allocation, "a file that ended": ended.Allocation} {
		before := w.image()
		q, p := w.net.b.claim(roleC, "odd")
		q.Operation, p.Allocation, p.Command = operation, fsapi.ObjectID{Home: root.Home, Allocation: operation}, create("odd")
		intent, err := intentOf(p.Command, p.Allocation, nil)
		if err != nil {
			t.Fatal(err)
		}
		q.Document.Internal.Intent = intent
		w.net.mu.Lock()
		w.net.plans[q.Operation] = p
		w.net.mu.Unlock()
		origin, err := w.nodes[roleC].r.Origin()
		if err != nil {
			t.Fatal(err)
		}
		_, sent := origin.Submit(t.Context(), q)
		w.net.settle()
		s, effect := w.toldAt(roleC, q.Operation)
		t.Logf("%s: sent %v, %+v", name, sent, s)
		if effect || s.Denied == nil {
			t.Errorf("%s: %+v", name, s)
		}
		if w.image().Position != before.Position {
			t.Fatalf("%s: it took a slot", name)
		}
		good(roleC, "after "+name)
	}
}
