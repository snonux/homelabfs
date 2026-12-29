package normalnode

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Review of r15 slice 4d-5 (r15-one-order-4d5, 59429581), my own attacks: the refusal of a
// chain with phase slots and the replacement of the authority file. Report:
// REVIEW-r15-4d5.md. A test that shows a finding logs it and says "cured" once it no
// longer occurs.

// The look for phase slots in each order of builds and disks. The disks are those of
// nodes with runs after one transaction; A's journal is also copied to B's disk, as a
// catch-up would. Then A loses its power and a successor serves, so A's disk holds the
// chain of both authorities. A node without runs looks at each disk under each authority,
// with the whole look (a build with the key, key off) and without it (the default, and
// every build before the key):
//
//   - with the whole look every disk that holds a phase slot is refused by name, a copy
//     as well as a journal, under the old authority and under the successor;
//   - without it a disk is taken in silence whenever it has a frame of the authority that
//     is asked for (D1).
func TestLook4d5ThePhaseLookInEachOrder(t *testing.T) {
	w, first, _ := phaseDisks(t, 440)
	w.copyTo(roleB) // B's disk now has a copy of A's journal, with the phase slots
	w.cut(false)
	if !w.begin() || !w.work(2) {
		t.Fatal("the successor does not serve")
	}
	second := w.authority
	silent := 0
	for _, c := range []struct {
		role      int
		authority record.NormalAuthority
		name      string
		slots     bool // the disk holds a phase slot
	}{
		{roleA, first, "A's disk under the old authority", true},
		{roleA, second, "A's disk under the successor", true},
		{roleB, first, "B's disk, with a copy of A's journal, under the old authority", true},
		{roleB, second, "B's disk, with a copy of A's journal, under the successor", true},
	} {
		whole := keyless(t, w, w.disks[c.role], true).refuseEarlierData(t.Context(), c.authority)
		if c.slots && !errors.Is(whole, ErrPhaseSlots) {
			t.Fatalf("%s, the whole look: %v", c.name, whole)
		}
		byDefault := keyless(t, w, w.disks[c.role], false).refuseEarlierData(t.Context(), c.authority)
		switch {
		case byDefault == nil:
			silent++
			t.Logf("D1: %s: the default look takes the disk in silence", c.name)
		case !errors.Is(byDefault, ErrEarlierData):
			t.Fatalf("%s, the default look: %v", c.name, byDefault)
		default:
			t.Logf("%s: the default look refuses; it names phase slots: %v", c.name, errors.Is(byDefault, ErrPhaseSlots))
		}
	}
	if silent == 0 {
		t.Log("D1 is cured: no disk with a phase slot is taken in silence by default")
	}
}

// lookFour is an authority with four nodes, two of them neither A nor B, and two fences
// in its lineage, and a successor with another B as replaceable makes one.
func lookFour(t *testing.T) (old, next record.NormalAuthority) {
	t.Helper()
	old = testAuthorityValue()
	nodes := []record.UUID{id(2), id(3), id(4), id(5)}
	old.Admitted = slices.Clone(nodes)
	old.Volumes = []record.NormalVolume{{Volume: id(13), Generation: id(14), Configuration: id(15), Epoch: 3, Replicas: slices.Clone(nodes)}}
	old.FenceLineage = []record.Hash{{1}, {2}}
	old.ManifestVersion, old.RegistryRevision = 5, 5
	if _, err := record.EncodeNormalAuthority(old); err != nil {
		t.Fatal(err)
	}
	next = old
	next.ManifestVersion++
	next.Admitted, next.FenceLineage = slices.Clone(old.Admitted), slices.Clone(old.FenceLineage)
	next.Volumes = []record.NormalVolume{old.Volumes[0]}
	next.Volumes[0].Epoch++
	next.Volumes[0].Replicas = slices.Clone(nodes)
	next.OwnerPartner = record.Launch{Node: id(2), Incarnation: id(77)}
	if err := successorWithAnotherB(old, next); err != nil {
		t.Fatal(err)
	}
	return old, next
}

// A successor that names less than the old authority, or another thing. What the rule of
// the file must refuse is asked for; what it takes although it is less or other than "the
// same closure with another B" is logged (R1).
func TestLook4d5ASuccessorThatNamesLess(t *testing.T) {
	type edit func(old record.NormalAuthority, next *record.NormalAuthority)
	refused := map[string]edit{
		"another cluster":  func(_ record.NormalAuthority, n *record.NormalAuthority) { n.Cluster = id(90) },
		"another registry": func(_ record.NormalAuthority, n *record.NormalAuthority) { n.Registry = id(90) },
		"an earlier epoch": func(o record.NormalAuthority, n *record.NormalAuthority) { n.Volumes[0].Epoch = o.Volumes[0].Epoch - 1 },
		"the same epoch":   func(o record.NormalAuthority, n *record.NormalAuthority) { n.Volumes[0].Epoch = o.Volumes[0].Epoch },
		"a node less is admitted": func(_ record.NormalAuthority, n *record.NormalAuthority) {
			n.Admitted = n.Admitted[:3]
			n.Volumes[0].Replicas = n.Volumes[0].Replicas[:3]
		},
		"the manifest version after next": func(_ record.NormalAuthority, n *record.NormalAuthority) { n.ManifestVersion++ },
		"an earlier manifest version":     func(o record.NormalAuthority, n *record.NormalAuthority) { n.ManifestVersion = o.ManifestVersion - 1 },
		"B is the launch of before":       func(o record.NormalAuthority, n *record.NormalAuthority) { n.OwnerPartner = o.OwnerPartner },
		"a volume more": func(_ record.NormalAuthority, n *record.NormalAuthority) {
			v := n.Volumes[0]
			v.Volume = id(99)
			n.Volumes = append(n.Volumes, v)
		},
		"an earlier revision of the registry": func(o record.NormalAuthority, n *record.NormalAuthority) { n.RegistryRevision = o.RegistryRevision - 1 },
	}
	for what, e := range refused {
		old, next := lookFour(t)
		e(old, &next)
		if err := successorWithAnotherB(old, next); !errors.Is(err, ErrNoSuccessor) {
			t.Fatalf("%s: %v", what, err)
		}
	}
	other := map[string]edit{
		"a replica less in the volume": func(_ record.NormalAuthority, n *record.NormalAuthority) {
			n.Volumes[0].Replicas = []record.UUID{id(2), id(3), id(4)}
		},
		"another generation of the volume":    func(_ record.NormalAuthority, n *record.NormalAuthority) { n.Volumes[0].Generation = id(98) },
		"another configuration of the volume": func(_ record.NormalAuthority, n *record.NormalAuthority) { n.Volumes[0].Configuration = id(98) },
		"a fence less in the lineage":         func(_ record.NormalAuthority, n *record.NormalAuthority) { n.FenceLineage = n.FenceLineage[:1] },
		"another lineage of fences":           func(_ record.NormalAuthority, n *record.NormalAuthority) { n.FenceLineage = []record.Hash{{7}} },
		"another recovery generation":         func(_ record.NormalAuthority, n *record.NormalAuthority) { n.RecoveryGeneration = id(98) },
		"another A, on a third node": func(_ record.NormalAuthority, n *record.NormalAuthority) {
			n.Sequencer = record.Launch{Node: id(5), Incarnation: id(78)}
		},
		"A and B change places": func(o record.NormalAuthority, n *record.NormalAuthority) {
			n.Sequencer, n.OwnerPartner = o.OwnerPartner, o.Sequencer
		},
		"an epoch far ahead": func(_ record.NormalAuthority, n *record.NormalAuthority) { n.Volumes[0].Epoch += 1000 },
	}
	var taken []string
	for what, e := range other {
		old, next := lookFour(t)
		e(old, &next)
		if _, err := record.EncodeNormalAuthority(next); err != nil {
			t.Fatalf("%s: my successor is no authority: %v", what, err)
		}
		if err := successorWithAnotherB(old, next); err == nil {
			taken = append(taken, what)
		}
	}
	slices.Sort(taken)
	if len(taken) == 0 {
		t.Log("R1 is cured: the rule takes nothing but another B")
		return
	}
	t.Logf("R1: the rule of the file takes a successor with %s", strings.Join(taken, "; "))
}

// What a power cut in the middle leaves, as far as files can show it. The replacement
// keeps the predecessor first and then renames the successor over the file. A cut between
// the two leaves the old file and the kept copy: the file still loads as the old
// authority, and the same command again goes through over the copy that is there. Until R2
// was cured it was refused for it, with nothing changed. A leftover of a cut write beside
// the file does not disturb either.
func TestLook4d5AReplacementThatWasCut(t *testing.T) {
	name, old, hash, next := replaceable(t)
	raw, err := record.EncodeNormalAuthority(old)
	if err != nil {
		t.Fatal(err)
	}
	kept, err := keepReplaced(name, hash, raw) // the first half, and then the power goes
	if err != nil {
		t.Fatal(err)
	}
	if !sameAuthority(t, name, old) || !sameAuthority(t, kept, old) {
		t.Fatal("after the first half the file or the kept copy is not the old authority")
	}
	leftover := filepath.Join(filepath.Dir(name), ".authority-install-0000000000000000")
	if err := os.WriteFile(leftover, []byte("cut"), 0o600); err != nil {
		t.Fatal(err)
	}
	again, err := ReplaceAuthorityFile(name, hash, next)
	if err == nil {
		if !sameAuthority(t, name, next) || !sameAuthority(t, again, old) {
			t.Fatal("the second run went through and the files are wrong")
		}
		t.Log("R2 is cured: the command goes through over the copy of a run that was cut")
		return
	}
	if !sameAuthority(t, name, old) {
		t.Fatal("the command was refused and the file changed")
	}
	t.Logf("R2: behind a cut between the two renames the same command says: %v", err)
	if err := os.Remove(kept); err != nil {
		t.Fatal(err)
	}
	if _, err := ReplaceAuthorityFile(name, hash, next); err != nil || !sameAuthority(t, name, next) {
		t.Fatalf("with the copy taken away by hand: %v", err)
	}
}

// Two operators at once, each with a successor of its own. Whatever the order, the file
// loads and is one of the two successors, the kept copy is the old authority, and nothing
// else is left. How often both were told that their successor is installed is logged: the
// command has no lock, and one of the two is then wrong (R3).
func TestLook4d5TwoOperatorsAtOnce(t *testing.T) {
	both, none := 0, 0
	const rounds = 50
	for range rounds {
		name, old, hash, first := replaceable(t)
		second := first
		second.OwnerPartner.Incarnation = id(78)
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i, next := range []record.NormalAuthority{first, second} {
			wg.Go(func() { _, errs[i] = ReplaceAuthorityFile(name, hash, next) })
		}
		wg.Wait()
		isFirst, isSecond := sameAuthority(t, name, first), sameAuthority(t, name, second)
		switch {
		case errs[0] != nil && errs[1] != nil:
			none++
			if !sameAuthority(t, name, old) {
				t.Fatalf("both were refused (%v; %v) and the file changed", errs[0], errs[1])
			}
			continue
		case !isFirst && !isSecond:
			t.Fatal("the file is neither successor")
		case errs[0] == nil && errs[1] == nil:
			both++
		case errs[0] == nil && !isFirst, errs[1] == nil && !isSecond:
			t.Logf("one operator was told that its successor is installed, the other was refused (%v), and the file is the other's", errors.Join(errs...))
		}
		kept := name + ".replaced-" + fmt.Sprintf("%x", hash[:8])
		if !sameAuthority(t, kept, old) {
			t.Fatal("the kept copy is not the old authority")
		}
		entries, err := os.ReadDir(filepath.Dir(name))
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 2 {
			t.Logf("%d entries are left beside each other: %v", len(entries), entries)
		}
	}
	if both == 0 {
		t.Logf("in %d rounds never both operators were told yes (%d times neither); R3 rests on reading", rounds, none)
		return
	}
	t.Logf("R3: in %d of %d rounds both operators were told that their successor is installed; the file holds one", both, rounds)
}
