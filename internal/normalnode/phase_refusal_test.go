package normalnode

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// A node without the key refuses a chain with phase slots by name, and writes nothing
// after it (r15 slice 4d-5; Transactions part 6, item 3, "The key switched off"). The
// disks here are those of nodes with runs, after one transaction; the node that looks has
// none.

// phaseDisks is a world after one transaction, its authority, and one of the same volume
// that follows it.
func phaseDisks(t *testing.T, seed uint64) (w *powerWorld, same, next record.NormalAuthority) {
	t.Helper()
	w = newPowerWorld(t, seed, vfs.Lose)
	if !w.begin() || !w.work(1) {
		t.Fatal("dark")
	}
	same = w.lineage[len(w.lineage)-1]
	next = same
	next.RegistryRevision++
	next.ManifestVersion++
	next.Volumes = append([]record.NormalVolume(nil), same.Volumes...)
	next.Volumes[0].Epoch++
	return w, same, next
}

// keyless is a node without runs over disk, whose look reads the whole disk.
func keyless(t *testing.T, w *powerWorld, disk *vfs.Simulator, whole bool) *Node {
	t.Helper()
	r, err := NewReplication(w.nodes[roleC].launch, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &Node{repl: r, journal: disk, phaseLook: whole}
}

func isPhaseRefusal(err error) bool {
	return errors.Is(err, ErrPhaseSlots) && errors.Is(err, ErrEarlierData) && errors.Is(err, fsapi.Unsupported) &&
		strings.Contains(err.Error(), "phase slot") && strings.Contains(err.Error(), "Nothing was written")
}

// Under the same authority, as after a restart without the key: the look that reads the
// whole disk refuses by name on a disk that holds a phase slot, names the file and the
// slot, and the refusal is kept. A disk of the same chain without one passes.
func TestANodeWithoutTheKeyRefusesItsOwnChainWithPhaseSlots(t *testing.T) {
	w, same, _ := phaseDisks(t, 431)
	for _, role := range []int{roleA, roleB, roleC} {
		before := diskFiles(t, w.disks[role])
		n := keyless(t, w, w.disks[role], true)
		err := n.refuseEarlierData(t.Context(), same)
		if role != roleA { // in this world only A's disk holds the transaction's slots
			if err != nil || len(before) == 0 {
				t.Fatalf("node %d, whose disk holds %d files and no phase slot: %v", role, len(before), err)
			}
			continue
		}
		if !isPhaseRefusal(err) || !strings.Contains(err.Error(), "UNSUPPORTED(phase-slots)") || !strings.Contains(err.Error(), ".hfsn") {
			t.Fatalf("node %d: %v", role, err)
		}
		if again := n.refuseEarlierData(t.Context(), same); again == nil || again.Error() != err.Error() {
			t.Fatalf("node %d, the second look: %v", role, again)
		}
		if after := diskFiles(t, w.disks[role]); len(after) != len(before) {
			t.Fatalf("node %d: the look changed the disk", role)
		}
	}
}

// The node's look reads the whole disk by default (D1 of the review of 4d-5, first half):
// a node without runs refuses its own chain with phase slots without any switch. This
// test was TestByDefaultTheLookEndsAtTheFirstFrameOfTheSameAuthority, and its rule is
// changed on purpose: the node's look no longer ends at the first frame of the same
// authority. Only the offline installer's look (CheckEarlierData) still does; the daemon
// looks again before it installs.
func TestByDefaultTheNodesLookRefusesItsOwnChainWithPhaseSlots(t *testing.T) {
	w, same, _ := phaseDisks(t, 432)
	r, err := NewReplication(w.nodes[roleC].launch, nil)
	if err != nil {
		t.Fatal(err)
	}
	n := &Node{repl: r, journal: w.disks[roleA]}
	if err := n.refuseEarlierData(t.Context(), same); !isPhaseRefusal(err) {
		t.Fatal(err)
	}
	if err := CheckEarlierData(t.Context(), w.disks[roleA], same); err != nil {
		t.Fatalf("the installer's look: %v", err)
	}
}

// Over another authority's chain every look reads the whole disk already, and now names
// the phase slots, with the key's option or without.
func TestTheRefusalOfAnotherAuthoritysChainNamesItsPhaseSlots(t *testing.T) {
	w, _, next := phaseDisks(t, 433)
	for _, whole := range []bool{false, true} {
		err := keyless(t, w, w.disks[roleA], whole).refuseEarlierData(t.Context(), next)
		if !isPhaseRefusal(err) || !strings.Contains(err.Error(), "WAITING(") {
			t.Fatalf("whole %v: %v", whole, err)
		}
	}
	if err := CheckEarlierData(t.Context(), w.disks[roleA], next); !isPhaseRefusal(err) {
		t.Fatal(err)
	}
}

// A chain of ordinary writes alone passes the whole look under its own authority, and is
// refused under another one without the name of phase slots.
func TestTheWholeLookPassesAChainWithoutPhaseSlots(t *testing.T) {
	c, _, ofC := written(t, 6107)
	n := &Node{repl: c.nodes[roleC].r, journal: diskWith(t, ofC), phaseLook: true}
	if err := n.lookForEarlierData(t.Context(), c.authority); err != nil {
		t.Fatal(err)
	}
	err := n.lookForEarlierData(t.Context(), successor(6107, c.authority))
	if !errors.Is(err, ErrEarlierData) || errors.Is(err, ErrPhaseSlots) || strings.Contains(err.Error(), "phase slot") {
		t.Fatal(err)
	}
}
