package normalnode

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/sim"
)

// Review of files that end with their last name beside transactions (r15): who gives a new object its ID.

// Each operation that makes an object names it by itself, and the repeat of a call is another operation with another object.
func TestReviewNamelessEachCreatorNamesItsObject(t *testing.T) {
	volume := sim.UUID(1, "volume")
	root := fsapi.ObjectID{Home: volume, Allocation: sim.UUID(1, "root")}
	r := fsapi.NewRequest(roleOwner)
	stream := record.OriginStream{Cluster: sim.UUID(1, "cluster"), Volume: volume}
	for _, command := range []fsapi.Command{
		{Operation: fsapi.Create, Mount: volume, Parent: root, Name: "file", Mode: 0o644, Flags: clientFlags},
		{Operation: fsapi.Mkdir, Mount: volume, Parent: root, Name: "dir", Mode: 0o755},
		{Operation: fsapi.SymlinkOp, Mount: volume, Parent: root, Name: "link", Data: []byte("file")},
	} {
		for _, names := range []bool{true, false} {
			seen := map[fsapi.UUID]bool{}
			for range 2 {
				q, object, err := (&Client{view: sim.UUID(1, "view")}).claim(clientCall{request: r, command: command, names: names}, stream, nil)
				if err != nil {
					t.Fatal(err)
				}
				_, allocation, err := commandOf(q.Document.Internal.Intent, volume)
				if err != nil || allocation != object || (object.Allocation == q.Operation) != names || seen[q.Operation] {
					t.Errorf("%v, names %t: operation %v, object %v, in the intent %v, %v", command.Operation, names, q.Operation, object, allocation, err)
				}
				seen[q.Operation] = true
			}
		}
	}
}

// A node that gives an object another ID, as one of an older build, hears no. It gets no slot, and the writing goes on.
func TestReviewNamelessAnotherIDIsDenied(t *testing.T) {
	w := newReviewNamelessWorld(t, 2290)
	root := w.image().Root
	for _, role := range []int{roleC, roleA} {
		before := w.image()
		q, p := w.net.b.claim(role, "old")
		p.Allocation.Allocation = sim.UUID(2290, "another"+string(rune('0'+role))) // not the one of the operation
		c := reviewLaterCreate("old")
		c.Mount, c.Parent = p.Command.Mount, root
		intent, err := intentOf(c, p.Allocation, nil)
		if err != nil {
			t.Fatal(err)
		}
		p.Command = c
		q.Document.Internal.Intent = intent
		w.net.mu.Lock()
		w.net.plans[q.Operation] = p
		w.net.mu.Unlock()
		w.a.handsOver.Store(true)
		o, err := w.nodes[role].r.Origin()
		if err != nil {
			t.Fatal(err)
		}
		_, _ = o.Submit(t.Context(), q)
		w.net.settle()
		if s, effect := w.toldAt(role, q.Operation); effect || s.Denied == nil {
			t.Errorf("role %d: a file with an ID of its own: %+v", role, s)
		}
		if now := w.image(); now.Position != before.Position {
			t.Fatalf("role %d: it took a slot", role)
		}
		w.n++
		if c.Name = "good" + string(rune('0'+role)); !w.write(role, c, fsapi.ObjectID{}, nil) {
			t.Fatalf("role %d: nobody can write any more", role)
		}
	}
}
