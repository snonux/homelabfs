package normalnode

import (
	"context"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// These are the tests of condition E2 of the review of 4d-4d
// (docs/spec/Transactions/07-one-order-visible-cuts.md, item 8): the look of an install is
// old if anything was installed since.

// lookWorld is a power world after one life and a power cut of both, with the authority
// one that is about to be installed and a second one, two, behind it. Its control plane
// calls the launches that live now ended, as one that is too early does.
type lookWorld struct {
	*powerWorld
	one, two record.NormalAuthority
}

func newLookWorld(t *testing.T, seed uint64) *lookWorld {
	t.Helper()
	w := &lookWorld{powerWorld: newPowerWorld(t, seed, vfs.Lose)}
	if !w.begin() || !w.work(1) {
		t.Fatal("dark")
	}
	w.cut(true)
	w.one = w.authority
	w.two = w.one
	w.two.RegistryRevision++
	w.two.ManifestVersion++
	w.two.Volumes = slices.Clone(w.one.Volumes)
	w.two.Volumes[0].Epoch++
	w.hide = func(e *runEvidence) { e.Ended = append(e.Ended, w.nodes[roleA].launch, w.nodes[roleB].launch) }
	return w
}

// between makes what run once, behind the look of the next install of the authority of on
// A and before that install has the lock of the Replication. It reports whether it ran.
func (w *lookWorld) between(of record.NormalAuthority, what func()) *bool {
	w.t.Helper()
	hash, err := record.NormalAuthorityHash(of)
	if err != nil {
		w.t.Fatal(err)
	}
	ran := new(bool)
	w.nodes[roleA].r.before = func(_ context.Context, x record.NormalAuthority) (func(bool), error) {
		if h, err := record.NormalAuthorityHash(x); err != nil || h != hash || *ran {
			return func(bool) {}, err
		}
		*ran = true
		what()
		return func(bool) {}, nil
	}
	return ran
}

// An install looks at the disk before it has the lock of the Replication. Between the two
// the authority before it is installed on the same node, late, and answers a client's
// write. The install must not go on with its look, which lacks that write: it is refused,
// what is installed stays and serves the write, and the next install of the same authority
// looks anew and has it.
func TestAnInstallComparesItsLookWithWhatWasInstalledSince(t *testing.T) {
	w := newLookWorld(t, 114)
	a := w.nodes[roleA].r
	ran := w.between(w.two, func() {
		w.lineage = w.lineage[:len(w.lineage)-1] // begin names it again
		if !w.begin() || !w.work(2) {
			t.Error("the first authority did not do its work")
		}
	})
	w.lineage = append(w.lineage, w.one) // the control plane knows of both
	err := a.Install(w.two)
	if !*ran || t.Failed() {
		t.Fatalf("the install of the second authority did not come to the lock: %v", err)
	}
	if !errors.Is(err, errOldLook) || !errors.Is(err, fsapi.Stale) {
		if err == nil {
			t.Fatalf("the second authority is installed with the look from before the write of the first: it shows %q, and the client was told that the rename to %q is done", w.names(), script[1][1])
		}
		t.Fatalf("the second install: %v", err)
	}
	if one, err := record.NormalAuthorityHash(w.one); err != nil || a.hash != one || a.Ready() != nil {
		t.Fatalf("after the refusal the first authority is not installed any more: %v, ready %v", err, a.Ready())
	}
	if got := w.names(); got != script[1][1] {
		t.Fatalf("after the refusal the node shows %q", got)
	}
	// Again: now the roles of the first go before the look, which reads its write.
	if err := a.Install(w.two); err != nil {
		t.Fatalf("the second install, again: %v", err)
	}
	if two, err := record.NormalAuthorityHash(w.two); err != nil || a.hash != two {
		t.Fatalf("the second authority is not installed: %v", err)
	}
	if got := w.names(); got != script[1][1] {
		t.Fatalf("the second authority shows %q, and the client was told that the rename to %q is done", got, script[1][1])
	}
}

// Two installs of one authority beside each other: the second finds that the very same
// authority was installed since its look, and is then a second install of it. It does not
// refuse, and it does not put its own look in the place of what the first one began from.
func TestTwoInstallsOfOneAuthorityBesideEachOther(t *testing.T) {
	w := newLookWorld(t, 115)
	a := w.nodes[roleA].r
	var began *runStart
	ran := w.between(w.one, func() {
		if !w.begin() || !w.work(2) {
			t.Error("the install beside it did not do its work")
		}
		began = a.roles.begins
	})
	if err := a.Install(w.authority); !*ran || err != nil || t.Failed() {
		t.Fatalf("the install beside another of the same authority: %v", err)
	}
	if a.roles.begins != began {
		t.Fatal("the second install put its look in the place of what the authority began from")
	}
	if got := w.names(); got != script[1][1] {
		t.Fatalf("the node shows %q", got)
	}
	w.net.open(roleA, roleB) // an install ends the sessions
	w.net.open(roleA, roleC)
	if !w.work(3) {
		t.Fatal("dark")
	}
}
