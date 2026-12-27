package origintxn

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Review of slice 5e, whole recoveries: C was fenced once and came back; only a frame of its
// own below the start shows that. Behind the start an answered commit is known to C's lost disk
// alone. The old fence must be refuted there as in the full replay, by the start's list that a
// real recovery made; else the commit is gone without an error. If C left no trace at all, the
// word of the caller stands, with a start as without one.
func TestReview5eAnOldFenceBehindAStart(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]error{"C chose below the start": ErrWaiting, "C left no trace": nil} {
		w := newSyncWorld(scenarios[0].begin(t))
		w.end()
		if want != nil {
			w.submit(w.lc, 4)
			w.end()
		}
		v := mixedView(t, w.world)
		in := w.evidence(w.input(w.next(w.la, w.lb)), all)
		r, err := Recover(in)
		if err != nil {
			t.Fatal(err)
		}
		facts, err := r.StartFacts(v.Cut, []record.MixedImage{{Volume: w.v[0]}})
		if err != nil {
			t.Fatal(err)
		}
		c, err := closure.CaptureMixed(v, mixedMeta(), facts)
		if err != nil {
			t.Fatal(err)
		}
		d, err := record.MixedClosureCheckpointDigest(c)
		if err != nil {
			t.Fatal(err)
		}
		w.successor(in)
		w.end()
		in = w.answerLost(w.answer(5))
		in.Equivalents[len(in.Equivalents)-1].Fence = w.a.FenceLineage[0]
		if _, err := Recover(in); !errors.Is(err, want) {
			t.Fatalf("%s, the full replay: %v", name, err)
		}
		in.Start = &Start{Checkpoint: c, Digest: d}
		if _, err := Recover(in); !errors.Is(err, want) {
			t.Errorf("%s, from the start: %v, want %v", name, err, want)
		}
	}
}

// A history of which nobody had the ledger makes no start.
func TestReview5eNoStartWithoutALedger(t *testing.T) {
	r := &Recovered{unledgered: []record.Hash{{1}}}
	if _, err := r.StartFacts(record.SelectedRef{}, nil); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
}
