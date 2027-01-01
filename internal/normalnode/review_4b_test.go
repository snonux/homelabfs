package normalnode

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// openSlot leaves A with one grant that its origin never answers: a slot that was given
// out and never published.
func openSlot(t *testing.T, seed uint64) (*retireWorld, *Replication, record.Hash) {
	t.Helper()
	w := newRetireWorld(t, seed, 3)
	at := w.lost(w.ac, 3)
	if _, err := w.create(roleC, "slow"); err != nil {
		t.Fatal(err)
	}
	<-at
	a := w.nodes[roleA].r
	cl := a.roles.closure
	if _, ok := cl.published.Newest(); ok || w.quiescent() {
		t.Fatal("something was published, or no slot is open")
	}
	return w, a, cl.hash
}

// The same authority installed again beside an open slot is an ordinary event (a session
// or a grant is renewed): the Machine stays, and errSpent has no part in it.
func TestReviewTheSameAuthorityKeepsASpentMachine(t *testing.T) {
	w, a, _ := openSlot(t, 9850)
	before := a.roles.closure
	for range 3 {
		if err := a.Install(w.authority); err != nil {
			t.Fatal(err)
		}
	}
	if a.roles.closure != before || len(a.roles.spent) != 0 {
		t.Fatalf("another closure, spent %v", a.roles.spent)
	}
}

// A slot that was given and never published: after a failed install the Machine goes. Its
// authority is spent, and it alone, also when neither errHeld nor errGone is there.
func TestReviewASlotGrantedAndNeverPublishedSpends(t *testing.T) {
	w, a, hash := openSlot(t, 9851)
	journals := &failingJournals{Journals: a.roles.cfg.Journals, fail: true}
	a.roles.cfg.Journals = journals
	if err := a.Install(another(w.authority)); err == nil {
		t.Fatal("installed without a journal")
	}
	journals.fail = false
	r := a.roles
	if !r.spent[hash] || len(r.spent) != 1 || len(r.gone) != 0 {
		t.Fatalf("spent %v, gone %v", r.spent, r.gone)
	}
	// Today the view still holds the claim, so an older rule answers first, for every
	// authority: errSpent takes nothing from an ordinary node that it had before.
	if len(r.held) != 1 || !errors.Is(r.secondErrUnder(record.Hash{}), errHeld) {
		t.Fatalf("held %d, %v", len(r.held), r.secondErrUnder(record.Hash{}))
	}
	r.mu.Lock()
	r.held = nil
	r.mu.Unlock()
	if _, err := r.build(t.Context(), w.authority); !errors.Is(err, errSpent) {
		t.Fatalf("the same authority: %v", err)
	}
	cl, err := r.build(t.Context(), another(w.authority))
	if errors.Is(err, errSpent) {
		t.Fatalf("another authority: %v", err)
	}
	if err == nil {
		cl.release()
	}
}
