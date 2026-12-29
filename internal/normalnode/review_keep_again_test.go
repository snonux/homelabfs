package normalnode

import (
	"context"
	"errors"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/vfs"
)

// An install that is refused behind its look must leave nothing behind that refuses the next
// one, as a recovery that is refused. Two installs run at once on A, with the reading of the
// others' writes on. The first authority has looked. The second looks too: it finds the
// first one without a slot, and keeps that place. Then the first is installed and answers a
// client, and the second is refused for its old look, which says to install it again.
func TestReviewAnInstallWithAnOldLookDoesNotStandInTheWay(t *testing.T) {
	w := newLookWorld(t, 114)
	for _, role := range []int{roleA, roleB, roleC} {
		w.nodes[role].r.roles.cfg.runs.othersWrites = true
	}
	a := w.nodes[roleA].r
	one, err := record.NormalAuthorityHash(w.one)
	if err != nil {
		t.Fatal(err)
	}
	w.lineage = append(w.lineage, w.one)
	for _, role := range []int{roleB, roleC} {
		if err := w.nodes[role].r.Install(w.one); err != nil {
			t.Fatal(err)
		}
	}
	looked, served, second := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	var first, other sync.Once
	a.before = func(_ context.Context, x record.NormalAuthority) (func(bool), error) {
		hash, err := record.NormalAuthorityHash(x)
		if err == nil && hash == one {
			first.Do(func() { go func() { second <- a.Install(w.two) }(); <-looked })
		} else {
			other.Do(func() { close(looked); <-served })
		}
		return func(bool) {}, err
	}
	err = a.Install(w.one)
	if errors.Is(err, errAuthorityEnded) { // as good: the second one kept where it ended
		close(served)
		if err := <-second; err != nil {
			t.Fatalf("the first authority was refused for the look of the second, and that one too: %v", err)
		}
		return
	}
	if err != nil {
		t.Fatalf("the first authority: %v", err)
	}
	for _, role := range []int{roleA, roleB} {
		if err := w.nodes[role].r.ExpectIncarnation(w.nodes[roleC].launch); err != nil {
			t.Fatal(err)
		}
	}
	w.net.open(roleA, roleB)
	w.net.open(roleA, roleC)
	worked := w.work(2)
	close(served)
	if err := <-second; !worked || !errors.Is(err, errOldLook) {
		t.Fatalf("the install behind an old look: worked %v, %v", worked, err)
	}
	places, _ := look5b0Places(w.kept)
	if err := a.Install(w.two); err != nil {
		t.Fatalf("again, with a new look and %d places kept: %v", len(places), err)
	}
	if got := w.names(); got != script[1][1] {
		t.Fatalf("the second authority shows %q, and the client was told %q", got, script[1][1])
	}
}

// Known hazard of a store that is left out of the evidence. A recovers over a disk of C
// without its choice, and its power goes when B's store has the records and its own has
// none. The next recovery has every disk but not B's store, reads C's COMMIT and keeps that.
// Then B's store is read again: the lower place in it stands, though its recovery never
// served, and the COMMIT that the second one served is read as nothing, without an error.
// With B's store in the evidence of the second one there is one history from the start.
// Cured by keepstore.Join, which refuses the two stores by name.
func TestReviewACutBetweenTheTwoStores(t *testing.T) {
	w, in, _, _ := look5b0Alone(t, 571)
	lost, ok := w.withoutCsChoice()
	if !ok {
		t.Fatal("C's journal has no choice")
	}
	var stores [2]*vfs.Simulator
	for i := range stores {
		var err error
		if stores[i], err = vfs.NewSimulator(vfs.Config{Seed: 1}); err != nil {
			t.Fatal(err)
		}
	}
	keep := func(role int, in origintxn.RecoverInput) {
		t.Helper()
		r, err := origintxn.Recover(in)
		if err != nil {
			t.Fatal(err)
		}
		if err := keptOn(t, stores[role], func(s *keepstore.Store) error { return s.Keep(t.Context(), r.Volatile()) }); err != nil {
			t.Fatal(err)
		}
	}
	keep(roleB, lost) // and then A's power goes
	ofB := readKept(t, stores[roleB])
	if got, err := look5aRead(look5b0With(in, ofB...)); got != "nothing" {
		t.Fatalf("with B's store in the evidence: %s (%v)", got, err)
	}
	if got, err := look5aRead(in); got != "COMMIT" {
		t.Fatalf("without B's store: %s (%v)", got, err)
	}
	keep(roleA, in)
	if joined, err := keepstore.Join(readKept(t, stores[roleA]), ofB); !errors.Is(err, keepstore.ErrDiffer) {
		got, _ := look5aRead(look5b0With(in, joined...))
		t.Fatalf("two stores with different places are joined: %v, and then the recovery reads %s", err, got)
	}
}
