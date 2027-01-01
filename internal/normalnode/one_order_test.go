package normalnode

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// C4 of the review of r15 slice 4a: an authority whose Machine gave out a slot gets no
// second one, whatever else would let it: here every claim is retired, the closure is
// dropped, and the memory of the publication (errGone) is taken away. A run's slot, which
// no view shows, is known in the same way.
func TestNoSecondMachineUnderASpentAuthority(t *testing.T) {
	w, a := withoutClaims(t, 9840)
	hash := w.closureOfA().hash
	if err := a.Install(w.authority); err != nil {
		t.Fatalf("the same Machine again: %v", err)
	}
	journals := &failingJournals{Journals: a.roles.cfg.Journals, fail: true}
	a.roles.cfg.Journals = journals
	if err := a.Install(another(w.authority)); err == nil {
		t.Fatal("installed without a journal")
	}
	journals.fail = false
	if a.roles.closure != nil || len(a.roles.held) != 0 || !a.roles.spent[hash] {
		t.Fatalf("spent: %v", a.roles.spent)
	}
	a.roles.mu.Lock()
	a.roles.gone = nil
	a.roles.mu.Unlock()
	for range 2 {
		if err := a.Install(w.authority); err == nil || !strings.Contains(err.Error(), errSpent.Error()) {
			t.Fatalf("a second Machine: %v", err)
		}
	}
	other, err := record.NormalAuthorityHash(another(w.authority))
	if err != nil {
		t.Fatal(err)
	}
	if err := a.roles.spentErr(other); err != nil {
		t.Fatalf("another authority: %v", err)
	}
}

// A Machine that gave out nothing leaves its authority free.
func TestAnUnusedMachineSpendsNothing(t *testing.T) {
	g := newGateWorld(t)
	g.a.roles.reset(record.Hash{})
	if len(g.a.roles.spent) != 0 || g.a.roles.secondErrUnder(record.Hash{}) != nil {
		t.Fatalf("spent %v, %v", g.a.roles.spent, g.a.roles.secondErrUnder(record.Hash{}))
	}
}

// Neither a checkpoint beside clients nor a snapshot takes a cut once phase slots were
// given out: it would leave them out.
func TestNoCutAfterARun(t *testing.T) {
	w := newClaimWorld(t, 9841, 256)
	w.more(2)
	wish := &cutWish{authority: w.authority, taken: make(chan clientCut, 1)}
	w.machine(func(cl *closure) {
		real := cl.gaveRun
		cl.gaveRun = func() bool { return true }
		if err := wish.take(t.Context(), cl); !errors.Is(err, errCutRuns) || len(wish.taken) != 0 {
			t.Errorf("a cut after a run: %v", err)
		}
		cl.gaveRun = real
		if err := wish.take(t.Context(), cl); err != nil || len(wish.taken) != 1 {
			t.Errorf("a cut without a run: %v", err)
		}
	})

	g := newGateWorld(t)
	g.a.AdmitSnapshots(g.in.Generation)
	g.wantRefused("one", false)
	g.settle()
	if err := g.gate.Close(t.Context(), g.id); err != nil {
		t.Fatal(err)
	}
	cl, err := g.a.roles.closureFor(g.a.hash)
	if err != nil {
		t.Fatal(err)
	}
	real := cl.gaveRun
	cl.gaveRun = func() bool { return true }
	if _, err := g.a.SnapshotCut(t.Context(), g.in.Generation, g.id); !errors.Is(err, errCutRuns) {
		t.Fatalf("a snapshot after a run: %v", err)
	}
	cl.gaveRun = real
	if _, err := g.a.SnapshotCut(t.Context(), g.in.Generation, g.id); err != nil {
		t.Fatalf("a snapshot without a run: %v", err)
	}
}

// Both PUBLISHED that A makes again name the generation of the first: base plus serial.
func TestARepeatedAnswerNamesTheGenerationWithItsBase(t *testing.T) {
	const base = 40
	sent := &sentNetwork{}
	p, err := NewPublishedLog(sent)
	if err != nil {
		t.Fatal(err)
	}
	cut := record.SelectedRef{Slot: record.OrderedSlot{Serial: 3}}
	if _, err := p.record(cut); err != nil {
		t.Fatal(err)
	}
	for _, want := range []uint64{3, base + 3} {
		if ok, err := p.again(t.Context(), record.Launch{}, record.MemoryAcceptance{Phase: resultPhase, Slot: cut.Slot}, false); !ok || err != nil {
			t.Fatal(ok, err)
		}
		if got := sent.published[len(sent.published)-1].Generation; got != want {
			t.Fatalf("from the cut alone: generation %d, want %d", got, want)
		}
		p.base = func() uint64 { return base }
	}

	w := newClaimWorld(t, 9842, 256)
	w.more(1)
	w.machine(func(cl *closure) {
		done := cl.published.complete(1)
		if done == nil || cl.published.base == nil || cl.published.generations() != 0 || cl.readConfig().Base != 0 {
			t.Fatal("no complete entry, or no base of the Machine")
		}
		next := cl.published.next
		cl.published.next, cl.published.base = sent, func() uint64 { return base }
		defer func() { cl.published.next = next }()
		a := record.MemoryAcceptance{Phase: resultPhase, Slot: done.cut().Slot, Grant: done.grant.ref()}
		if ok, err := cl.published.again(t.Context(), record.Launch{}, a, false); !ok || err != nil {
			t.Fatal(ok, err)
		}
		if got := sent.published[len(sent.published)-1].Generation; got != base+1 {
			t.Fatalf("from the table: generation %d", got)
		}
	})
}
