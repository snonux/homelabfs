package normalnode

import (
	"testing"
	"time"
)

// Attack: every turn fails for good behind its proof, with a full view and the loop running. How often does it take the lease?
func TestReviewCb5TurnsBehindALastingFault(t *testing.T) {
	w := newRetireWorld(t, 8973, 16)
	w.p.o.Interval = time.Hour
	w.fed(40)
	host := w.hosts[roleA]
	had := host.catchUp.Swap(&CatchUp{round: &catchUpRound{}})
	defer host.catchUp.Store(had)
	go w.p.runBeside(w.p.ctx, nil)
	time.Sleep(10 * time.Second)
	o := w.p.observed()
	_, low := w.p.unproven()
	t.Logf("10 s: %d turns, low %v, proven %d, %d claims, %v", o.Passes, low, o.ProvenCut, len(w.live()), o.Err)
	if o.Passes == 0 || o.Passes > 3 || !low {
		t.Fatal("a quick row of turns, or none")
	}
}

// A new producer over a checkpoint whose claims are gone: it proves it, is idle, and leaves no mark.
func TestReviewCb5AnIdleTurnThatProvesLeavesNoMark(t *testing.T) {
	w := newRetireWorld(t, 8974, 16)
	w.fed(40)
	if err := w.p.timed(t.Context()); err != nil || len(w.live()) != 0 {
		t.Fatal(err, len(w.live()))
	}
	w.again()
	if err := w.p.timed(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, low := w.p.unproven(); w.p.unretired || low || w.p.observed().ProvenCut != 40 {
		t.Fatalf("mark %v, low %v, %+v", w.p.unretired, low, w.p.observed())
	}
}

// Attack: the proof is lost (disproved) above claims that left long ago; then a turn keeps a few new ones. The mark counts from 0.
func TestReviewCb5AKeptTurnBehindALostProof(t *testing.T) {
	w := newRetireWorld(t, 8975, 16)
	w.fed(20)
	if err := w.p.timed(t.Context()); err != nil || len(w.live()) != 0 {
		t.Fatal(err, len(w.live()))
	}
	w.p.disprove(w.p.observed().Proven, 20, errInjected)
	w.fed(17)
	w.without(func() {
		if err := w.p.timed(t.Context()); err != nil {
			t.Fatal(err)
		}
	})
	_, low := w.p.unproven()
	t.Logf("mark %v from %d, low %v with %d claims", w.p.unretired, w.p.before, low, len(w.live()))
	if err := w.p.timed(t.Context()); err != nil || w.p.unretired || len(w.live()) != 0 {
		t.Fatalf("%v, mark %v, %d claims", err, w.p.unretired, len(w.live()))
	}
}
