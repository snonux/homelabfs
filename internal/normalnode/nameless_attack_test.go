package normalnode

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
)

// Second review of tg5: the key all_origin_nameless_end as it was built.

// begins is a view as A's was when its authority began, with the setting ends.
func (c *clientWorld) begins(ends bool) logicalview.Config {
	c.t.Helper()
	cfg := c.nodes[roleA].r.roles.cfg
	files, _, err := cfg.Committed.(AuthorityCommitted).BaselineFor(c.t.Context(), c.authority)
	if err != nil {
		c.t.Fatal(err)
	}
	return logicalview.Config{Authority: c.authority, Generation: id(77), Baseline: []storage.Snapshot{files}, Budget: viewBudget(c.t), Verifier: allowChecks{}, Limits: cfg.Limits, NamelessEnd: ends}
}

// replays does claims in a view that begins with config. With transfers the view is written
// and restored twice in each slot: with the candidate in it, and after its publication. It
// returns the slot that was refused, or 0.
func (c *clientWorld) replays(config logicalview.Config, claims []logicalview.Claim, transfers bool) (*logicalview.Store, uint64, error) {
	c.t.Helper()
	view, err := logicalview.New(c.t.Context(), config)
	if err != nil {
		c.t.Fatal(err)
	}
	moves := func(slot uint64) {
		if !transfers {
			return
		}
		var raw bytes.Buffer
		if err := view.WriteRecovery(c.t.Context(), &raw); err != nil {
			c.t.Fatal(err)
		}
		config.Budget = viewBudget(c.t)
		if view, err = logicalview.Restore(c.t.Context(), config, &raw, []byte("proof")); err != nil {
			c.t.Fatalf("a transfer in slot %d: %v", slot, err)
		}
	}
	for _, claim := range claims {
		slot := claim.Stage.Slot.Serial
		if _, err := view.Stage(c.t.Context(), claim.Stage); err != nil {
			return view, slot, err
		}
		moves(slot)
		if err := errors.Join(view.Select(c.t.Context(), *claim.Evidence), view.Publish(c.t.Context(), *claim.Evidence)); err != nil {
			c.t.Fatal(slot, err)
		}
		moves(slot)
	}
	return view, 0, nil
}

// Files with several names, directories that are removed and replaced, saves by rename and
// writes to files that somebody else takes, from two nodes. A view that does the claims again
// from the first slot on, and is handed over twice in every slot, has A's files exactly. An
// object is in them if and only if the claims leave it a name.
//
// How many objects end depends on how the two nodes' calls fall together: twelve histories end
// 25 to 33, and once in some hundred runs only 23. So more histories follow, up to three times
// as many, until 24 have ended: fewer would ask too little of the ends.
func TestAttackNamelessHandedOverInEverySlot(t *testing.T) {
	var ended atomic.Int64
	seeds := func(from, to uint64) {
		t.Run("seeds", func(t *testing.T) {
			for seed := from; seed < to; seed++ {
				t.Run(fmt.Sprint(seed), func(t *testing.T) {
					t.Parallel()
					ended.Add(int64(namelessHandedOver(t, seed)))
				})
			}
		})
	}
	seeds(0, 12)
	for from := uint64(12); ended.Load() < 24 && from < 36 && !t.Failed(); from += 4 {
		seeds(from, from+4)
	}
	if t.Logf("%d objects ended", ended.Load()); ended.Load() < 24 {
		t.Error("too few objects ended")
	}
}

// namelessHandedOver is one history of TestAttackNamelessHandedOverInEverySlot. It says how many objects ended.
func namelessHandedOver(t *testing.T, seed uint64) int {
	c := newNamesWorld(t, 23000+seed, 200, namelessEnd)
	w := &claimWorld{clientWorld: c}
	root := c.rootOf(roleC)
	dir, file := c.mkdir(roleC, root, "a"), c.file(roleB, "b")
	c.twoNodesAtWork(seed, dir, file)
	c.until("A has nothing open", c.quiescent)
	c.net.settle()
	view, slot, err := c.replays(c.begins(true), c.everyClaim(), true)
	if err != nil {
		t.Fatalf("slot %d: %v", slot, err)
	}
	w.sameAsA(view)
	m := c.endingModel()
	named := map[fsapi.ObjectID]bool{root: true}
	for _, object := range m.names {
		named[object] = true
	}
	image, _ := w.image()
	for _, o := range image.Objects {
		if !named[o.Attr.Object] {
			t.Errorf("an object without a name is there: %+v", o.Attr)
		}
		delete(named, o.Attr.Object)
	}
	if len(named) > 0 || m.late != 0 {
		t.Errorf("%d objects with a name are gone, %d changes after an end", len(named), m.late)
	}
	return len(m.ended)
}

// twoNodesAtWork lets B and C change names and write, 22 calls each at the same time, and returns when both are through.
func (c *clientWorld) twoNodesAtWork(seed uint64, dir, file fsapi.ObjectID) {
	volume, root := c.authority.Volumes[0].Volume, c.rootOf(roleC)
	var both sync.WaitGroup
	for _, i := range []int{roleB, roleC} {
		both.Go(func() {
			rng := rand.New(rand.NewPCG(seed, uint64(i)))
			names, parents, known := []string{"a", "b", "c"}, []fsapi.ObjectID{root, root, dir}, []fsapi.ObjectID{file}
			for range 22 {
				p, q, name, other := parents[rng.IntN(3)], parents[rng.IntN(3)], names[rng.IntN(3)], names[rng.IntN(3)]
				object := known[rng.IntN(len(known))]
				var command fsapi.Command
				switch rng.IntN(8) {
				case 0:
					command = unlinkOf(p, name)
				case 1:
					command = rmdirOf(p, name)
				case 2, 3:
					command = c.renameOf(p, name, q, other)
				case 4:
					command = fsapi.Command{Operation: fsapi.Mkdir, Parent: p, Name: name, Mode: 0o755}
				case 5:
					command = fsapi.Command{Operation: fsapi.LinkOp, Object: object, Destination: p, DestinationMount: volume, NewName: name}
				case 6:
					command = fsapi.Command{Operation: fsapi.Create, Parent: p, Name: name, Mode: 0o644, Flags: clientFlags}
				default:
					command = fsapi.Command{Operation: fsapi.Write, Object: object, Offset: int64(rng.IntN(9)), Data: []byte(fmt.Sprint(i, name))}
				}
				if r := c.callsAs(i, fsapi.Cred{}, command); r.Code == fsapi.OK && command.Operation == fsapi.Create {
					known = append(known, r.Attr.Object)
				}
			}
		})
	}
	both.Wait()
}

// Only a checkpoint and a view's own state say which setting they are of. The claims do not,
// so before the first checkpoint nothing on any disk says it. Whoever does the claims of one
// setting again with the other is refused in the middle, or gets other files and no word.
// Nobody does this today: the takeover that will has to be told the setting (ad5). When the
// claims, the authority or the promise say it, change this test.
func TestAttackClaimsDoNotSayTheirSetting(t *testing.T) {
	for _, k := range []struct {
		name          string
		made, late    bool
		again, silent bool
	}{
		{name: "made with the key, no name comes back", made: true, silent: true},
		{name: "made with the key, a name comes back", made: true, again: true},
		{name: "made without it, a write after the last name", late: true},
	} {
		t.Run(k.name, func(t *testing.T) {
			c := newNamesWorld(t, 23100, 64, func(c *RoleConfig) { c.NamelessEnd = k.made })
			w := &claimWorld{clientWorld: c}
			root, file := c.rootOf(roleC), c.file(roleC, "file")
			c.does(roleC, unlinkOf(root, "file"))
			if k.late {
				c.does(roleB, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("acknowledged")})
			}
			if k.again {
				c.file(roleB, "file")
			}
			c.net.settle()
			claims := c.everyClaim()
			same, _, err := c.replays(c.begins(k.made), claims, false)
			if err != nil {
				t.Fatal("its own setting:", err)
			}
			w.sameAsA(same)
			_, slot, err := c.replays(c.begins(!k.made), claims, false)
			if (err == nil) != k.silent {
				t.Fatalf("the other setting: slot %d, %v", slot, err)
			}
			t.Logf("the other setting: slot %d, %v", slot, err)
		})
	}
}

// Only A's key counts, and a difference between the nodes changes nothing for a client: it is
// neither refused nor half of a rule. Nothing reports it either.
func TestAttackNodesWithDifferentKeys(t *testing.T) {
	for _, atA := range []bool{true, false} {
		t.Run(fmt.Sprint("A has the key ", atA), func(t *testing.T) {
			node := 0
			c := newNamesWorld(t, 23200, 64, func(c *RoleConfig) { c.NamelessEnd = (node == roleA) == atA; node++ })
			for i, n := range c.nodes {
				if n.r.roles.cfg.NamelessEnd != ((i == roleA) == atA) {
					t.Fatal("the nodes have other keys than the test wants")
				}
			}
			root := c.rootOf(roleC)
			for _, i := range []int{roleB, roleC, roleB} {
				old := c.file(roleC, "document")
				c.does(roleB, fsapi.Command{Operation: fsapi.Write, Object: old, Data: []byte("old")})
				fresh := c.file(i, "new")
				c.does(i, c.renameOf(root, "new", root, "document"))
				c.nameless(old)
				c.sees(root, "document", fresh)
				c.does(roleC, unlinkOf(root, "document"))
				c.nameless(fresh)
			}
			c.net.settle()
			c.enters()
		})
	}
}
