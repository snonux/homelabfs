package origintxn

import (
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Review of slice 5c: CaptureMixed facts against the recovered view,
// matchesCheckpoint against a mid-chain place, and own writes mixed with
// another's behind an open transaction.

func TestLook5cCheckpointFactsMatchTheRecoveredHistory(t *testing.T) {
	w := mixedWorld(t)
	v := mixedView(t, w)
	r, _ := mixedRecover(t, w)
	facts := r.CheckpointFacts(v.Cut)
	if facts.History != r.Baseline() || facts.Place != v.Cut || facts.Version != 1 {
		t.Fatalf("facts place/history/version: %+v baseline %x cut %+v", facts, r.Baseline(), v.Cut)
	}
	if len(facts.Sessions) != len(r.Sessions()) {
		t.Fatalf("facts sessions %d, recovered %d", len(facts.Sessions), len(r.Sessions()))
	}
	open, answers := 0, 0
	for _, x := range r.Transactions() {
		if x.Outcome == nil {
			open++
			continue
		}
		answers++
	}
	if len(facts.Open) != open || len(facts.Answers) != answers {
		t.Fatalf("facts open %d answers %d, recovered open %d answers %d", len(facts.Open), len(facts.Answers), open, answers)
	}
	if n := len(r.OwnWrites()) + len(r.OthersWrites()) + len(r.Transactions()); len(facts.Identities) != n {
		t.Fatalf("facts identities %d, recovered writes and transactions %d", len(facts.Identities), n)
	}
}

func TestLook5cAnOwnWriteMixedWithCsBehindAnOpenTransaction(t *testing.T) {
	own := fmt.Sprintf("%v: an own write of A behind the open transaction of request 7", ErrUnsupported)
	txn := txnAt(7, place{1, 4}, place{}, 0)
	// Same authority as the claim: still refused, as a run holds the closure.
	r := &Recovered{sessions: []recoveredSession{{}}, transactions: []*RecoveredTransaction{txn},
		own: []OwnWrite{ownAt(1, 5, true)}, others: []OwnWrite{ownAt(1, 6, true)}}
	err := r.close()
	if err == nil || !errors.Is(err, ErrUnsupported) || err.Error() != own {
		t.Fatalf("own write of A under the claim's authority behind an open transaction: %v", err)
	}
	// Later authority after a take-back: A's own write mixed with C's stands (V1).
	r.own = []OwnWrite{ownAt(2, 1, true)}
	r.others = []OwnWrite{ownAt(2, 2, true)}
	if err := r.close(); err != nil {
		t.Fatalf("own write of A mixed with C's under a later authority behind an open transaction: %v", err)
	}
	r.own = nil
	if err := r.close(); err != nil {
		t.Fatalf("C's write alone under a later authority: %v", err)
	}
}

func look5cCapture(t *testing.T, v closure.View, history record.Hash, facts record.MixedChain) record.MixedClosureCheckpoint {
	t.Helper()
	meta := mixedMeta()
	meta.History = history
	mixed, err := closure.CaptureMixed(v, meta, facts)
	if err != nil {
		t.Fatalf("mixed capture: %v", err)
	}
	return mixed
}

// A checkpoint cut in the middle of the chain is not that history at the
// recovered end. matchesCheckpoint must refuse it, or the recovery starts at
// the checkpoint's place.
func TestLook5cAMidChainCheckpointIsNotTheRecoveredEnd(t *testing.T) {
	w, _ := orderedWorld(t)
	w.ready(w.lw)
	w.settle()
	early := mixedView(t, w)
	w.submit(w.lw, 1)
	w.settle()
	late := mixedView(t, w)
	if early.Cut.Slot.Serial >= late.Cut.Slot.Serial {
		t.Fatalf("no mid-chain cut: early %d late %d", early.Cut.Slot.Serial, late.Cut.Slot.Serial)
	}
	full, in := mixedRecover(t, w)
	facts := full.CheckpointFacts(early.Cut)
	mixed := look5cCapture(t, early, full.Baseline(), facts)
	if mixed.Mixed.Place.Slot.Serial != early.Cut.Slot.Serial {
		t.Fatalf("place %+v, want the mid-chain cut %+v", mixed.Mixed.Place, early.Cut)
	}
	in.Checkpoint = &mixed
	got, err := Recover(in)
	if err == nil {
		t.Fatalf("a mid-chain checkpoint at serial %d was taken as the recovered history at serial %d (baseline %x, generation %d)",
			mixed.Mixed.Place.Slot.Serial, late.Cut.Slot.Serial, got.Baseline(), got.Generation())
	}
}

// CaptureMixed must not write answers, sessions or open transactions that the
// recovered history does not have. matchesCheckpoint must refuse them too.
func TestLook5cCaptureMixedFactsMustMatchTheView(t *testing.T) {
	w := mixedWorld(t)
	v := mixedView(t, w)
	full, in := mixedRecover(t, w)
	facts := full.CheckpointFacts(v.Cut)
	facts.Answers = nil
	facts.Open = nil
	facts.Sessions = nil
	facts.Identities = nil
	meta := mixedMeta()
	meta.History = full.Baseline()
	mixed, err := closure.CaptureMixed(v, meta, facts)
	if err != nil {
		t.Logf("CaptureMixed refused empty facts: %v", err)
		return
	}
	in.Checkpoint = &mixed
	if _, err := Recover(in); err == nil {
		t.Fatal("a checkpoint whose answers, sessions, identities and open transactions are empty was taken as this history")
	}
}
