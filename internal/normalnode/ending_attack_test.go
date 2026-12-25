package normalnode

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"slices"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/transport"
)

// Review of the design "The space of an object without a name" (tg5). The first test holds
// without the key all_origin_nameless_end and with it. The second needs the key.

// endingModel is what the claims say, by itself: names, contents, and the slot that took the
// last name of an object.
type endingModel struct {
	names map[rtg5bName]fsapi.ObjectID
	data  map[fsapi.ObjectID][]byte
	ended map[fsapi.ObjectID]uint64
	late  int // changes of an object after its end
}

func (c *clientWorld) endingModel() endingModel {
	m := endingModel{map[rtg5bName]fsapi.ObjectID{}, map[fsapi.ObjectID][]byte{}, map[fsapi.ObjectID]uint64{}, 0}
	for _, claim := range c.everyClaim() {
		if claim.Evidence == nil || claim.Evidence.NoEffect {
			continue
		}
		for _, op := range claim.Stage.Operations {
			if m.ended[op.Object] != 0 {
				m.late++
			}
			if op.Kind == storage.Write {
				had := m.data[op.Object]
				for int64(len(had)) < op.Offset+int64(len(op.Data)) {
					had = append(had, 0)
				}
				copy(had[op.Offset:], op.Data)
				m.data[op.Object] = had
			}
			for _, e := range op.Entries {
				at := rtg5bName{e.After.Parent, e.After.Name}
				delete(m.names, at)
				if e.After.Target != nil {
					m.names[at] = *e.After.Target
				}
			}
			for _, e := range op.Entries {
				if t := e.Before.Target; t != nil && !slices.Contains(m.targets(), *t) {
					m.ended[*t] = claim.Stage.Slot.Serial
				}
			}
		}
	}
	return m
}

func (m endingModel) targets() (out []fsapi.ObjectID) {
	for _, t := range m.names {
		out = append(out, t)
	}
	return out
}

// Two nodes link, unlink, rename over, write and remove on a few names, in half of the runs
// with a session that breaks. A checkpoint is somewhere in between, and another view takes
// the claims after it, as a takeover would. No object that has a name is missing or has
// other bytes, and the other view has A's files exactly.
func TestAttackEndingTakesOnlyTheNameless(t *testing.T) {
	bothEnds(t, attackEndingTakesOnlyTheNameless)
}

func attackEndingTakesOnlyTheNameless(t *testing.T, edit ...func(*RoleConfig)) {
	var mu sync.Mutex
	seen := map[string]int{}
	t.Run("seeds", func(t *testing.T) {
		for seed := range uint64(16) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				ended, late, nameless := endingRun(t, seed, edit...)
				mu.Lock()
				defer mu.Unlock()
				seen["ended"] += ended
				seen["changed after the end"] += late
				seen["nameless"] += nameless
			})
		}
	})
	t.Log(seen)
	if seen["ended"] < 16 || (seen["nameless"] == 0) != (len(edit) > 0) || seen["nameless"] == 0 && seen["changed after the end"] != 0 {
		t.Error("too little, or a change of an object that is gone")
	}
}

func endingRun(t *testing.T, seed uint64, edit ...func(*RoleConfig)) (ended, late, nameless int) {
	w := newRetireWorld(t, 22000+seed, 2, edit...)
	volume, root := w.authority.Volumes[0].Volume, w.rootOf(roleC)
	objects := []fsapi.ObjectID{w.file(roleC, "a"), w.file(roleB, "b"), w.file(roleC, "c")}
	step := func(i int, rng *rand.Rand) {
		names := []string{"a", "b", "c"}
		name, other, object := names[rng.IntN(3)], names[rng.IntN(3)], objects[rng.IntN(3)]
		switch rng.IntN(6) {
		case 0:
			w.callsAs(i, fsapi.Cred{}, unlinkOf(root, name))
		case 1:
			w.callsAs(i, fsapi.Cred{}, w.renameOf(root, name, root, other))
		case 2:
			w.callsAs(i, fsapi.Cred{}, fsapi.Command{Operation: fsapi.LinkOp, Object: object, Destination: root, DestinationMount: volume, NewName: name})
		case 3:
			w.callsAs(i, fsapi.Cred{}, fsapi.Command{Operation: fsapi.Create, Parent: root, Name: name, Mode: 0o644, Flags: clientFlags})
		default:
			w.callsAs(i, fsapi.Cred{}, fsapi.Command{Operation: fsapi.Write, Object: object, Offset: int64(rng.IntN(40)), Data: []byte(fmt.Sprint(i, name))})
		}
	}
	both := func(n int) {
		var wait sync.WaitGroup
		for _, i := range []int{roleB, roleC} {
			wait.Go(func() {
				rng := rand.New(rand.NewPCG(seed*100+uint64(n), uint64(i)))
				for range n {
					step(i, rng)
				}
			})
		}
		wait.Wait()
		w.until("A has nothing open", w.quiescent)
		w.net.settle()
		w.notes()
	}
	both(5)
	w.copies.feedAll()
	w.mustPass(w.p)
	k := w.newest()
	if seed%2 == 1 {
		session := w.ac
		at, ended := w.lost(session, int64(10+seed*5)), make(chan struct{})
		go func() {
			defer close(ended)
			both(16)
		}()
		select {
		case <-at:
			w.away(roleC, session)
			w.net.settle()
			w.ac = w.net.open(roleA, roleC)
		case <-ended:
		}
		<-ended
		w.net.lose.set(func(transport.Frame) bool { return false })
	} else {
		both(16)
	}
	m := w.endingModel()
	image, _ := w.image()
	has := map[fsapi.ObjectID]uint64{}
	for _, o := range image.Objects {
		has[o.Attr.Object] = o.Attr.Nlink
		if o.Attr.Nlink == 0 {
			nameless++
		}
	}
	count := map[fsapi.ObjectID]uint64{}
	for name, object := range m.names {
		count[object]++
		w.sees(name.parent, name.name, object)
	}
	for object, n := range count {
		if has[object] != n {
			t.Errorf("seed %d: an object with %d names has %d links", seed, n, has[object])
		}
		if r := w.does(roleB, fsapi.Command{Operation: fsapi.Read, Object: object, Size: 256}); !bytes.Equal(r.Data, m.data[object]) {
			t.Errorf("seed %d: %q, acknowledged %q", seed, r.Data, m.data[object])
		}
	}
	view, err := w.restore(k.whole)
	if err != nil {
		t.Fatal(err)
	}
	for _, claim := range w.everyClaim() {
		if claim.Stage.Slot.Serial <= k.serial() {
			continue
		}
		if _, err := view.Stage(t.Context(), claim.Stage); err != nil {
			t.Fatalf("seed %d: slot %d: %v", seed, claim.Stage.Slot.Serial, err)
		}
		if err := view.Select(t.Context(), *claim.Evidence); err != nil {
			t.Fatal(err)
		}
		e := *claim.Evidence
		if err := view.Publish(t.Context(), e); err != nil {
			t.Fatal(err)
		}
	}
	w.sameAsA(view)
	for _, slot := range m.ended {
		if slot > 0 {
			ended++
		}
	}
	return ended, m.late, nameless
}

// Editors save in more ways than the four programs of TestRtg5bSavesUntilFull. With the rule
// the volume is after 60 saves as large as after 20.
func TestAttackEditorsKeepTheVolume(t *testing.T) {
	type calls struct {
		w    *retireWorld
		root fsapi.ObjectID
		i    int
	}
	do := func(c calls, x fsapi.Command) fsapi.ObjectID {
		c.w.rtg5Room()
		r := c.w.does(c.i, x)
		if r.Attr == nil {
			return fsapi.ObjectID{}
		}
		return r.Attr.Object
	}
	fresh := func(c calls, name string, n int) {
		object := do(c, fsapi.Command{Operation: fsapi.Create, Parent: c.root, Name: name, Mode: 0o600, Flags: clientFlags})
		do(c, fsapi.Command{Operation: fsapi.Write, Object: object, Data: bytes.Repeat([]byte{byte('a' + n%26)}, 1<<10)})
	}
	for name, save := range map[string]func(c calls, n int){
		"the old one kept as a backup": func(c calls, n int) {
			do(c, c.w.renameOf(c.root, "document", c.root, "document~"))
			fresh(c, "document", n)
		},
		"a backup that goes again": func(c calls, n int) {
			fresh(c, fmt.Sprint(".new", n), n)
			do(c, c.w.renameOf(c.root, "document", c.root, fmt.Sprint("document~", n)))
			do(c, c.w.renameOf(c.root, fmt.Sprint(".new", n), c.root, "document"))
			do(c, unlinkOf(c.root, fmt.Sprint("document~", n)))
		},
		"a second link as the backup": func(c calls, n int) {
			old := do(c, fsapi.Command{Operation: fsapi.Lookup, Parent: c.root, Name: "document", Unreferenced: true})
			do(c, fsapi.Command{Operation: fsapi.LinkOp, Object: old, Destination: c.root, DestinationMount: c.w.authority.Volumes[0].Volume, NewName: fmt.Sprint("bak", n)})
			fresh(c, ".tmp", n)
			do(c, c.w.renameOf(c.root, ".tmp", c.root, "document"))
			do(c, unlinkOf(c.root, fmt.Sprint("bak", n)))
		},
		"a directory as the lock, two nodes": func(c calls, n int) {
			c.i = []int{roleB, roleC}[n%2]
			do(c, fsapi.Command{Operation: fsapi.Mkdir, Parent: c.root, Name: fmt.Sprint(".lock", n%3), Mode: 0o700})
			fresh(c, ".tmp", n)
			do(c, c.w.renameOf(c.root, ".tmp", c.root, "document"))
			do(c, rmdirOf(c.root, fmt.Sprint(".lock", n%3)))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newRetireWorld(t, 22100+uint64(len(name)), 8, namelessEnd, rolls)
			c := calls{w, w.rootOf(roleC), roleC}
			w.mkdir(roleB, c.root, "of B")
			fresh(c, "document", 0)
			fresh(c, "gone", 0)
			do(c, unlinkOf(c.root, "gone"))
			at := 0
			for n := 1; n <= 60; n++ {
				save(c, n)
				names, tombs, _, nameless, total := w.rtg5bUse()
				if tombs != 0 || nameless != 0 {
					t.Fatalf("save %d: %d removed names, %d objects without one", n, tombs, nameless)
				}
				if n == 20 {
					at = total
				}
				if n == 60 && total > at+2<<10 {
					t.Fatalf("%d bytes after 20 saves, %d after 60", at, total)
				}
				if n == 60 {
					t.Logf("%d names, %d bytes after 20 saves, %d after 60; ledger %+v", names, at, total, w.use())
				}
			}
		})
	}
}
