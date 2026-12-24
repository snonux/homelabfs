package sequencer_test

import (
	"errors"
	"math/rand/v2"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/replication/verify"
)

// phases counts the slots of runs in the chain.
func (x *mixed) phases() int {
	n := 0
	for _, p := range x.chain() {
		if p.kind != record.NormalGrantKind {
			n++
		}
	}
	return n
}

// Random histories of writes, declined writes, fsyncs, and transactions that are refused
// or cancelled, over the real view and the real verifier: the file is always what the
// last committed write made it, and each phase slot below a write is proved once.
func TestReviewWritesAboveRandomRuns(t *testing.T) {
	runs, writes := 0, 0
	for seed := range uint64(12) {
		r := rand.New(rand.NewPCG(seed, 6)) //nolint:gosec // a seeded history
		x, frames := newSeen(t, true)
		x.setup(launchO1)
		x.settle()
		origins := []record.Launch{launchA, launchO1, launchO2}
		number := uint64(0)
		for op := byte(1); op <= 22; op++ {
			o := origins[r.IntN(3)]
			switch r.IntN(5) {
			case 0: // declined
				x.write(o, op)
				x.step(sequencer.Granted)
				x.origin(o).complete(false)
				writes++
			case 1, 2:
				x.write(o, op)
				x.settle()
				writes++
			case 3:
				x.submitBarrier(o, op)
				x.settle()
			case 4:
				number++
				if r.IntN(2) == 0 {
					x.plans.reject = fsapi.DestinationExists
				} else {
					x.intercept = func(m origintxn.Message) bool { // cancelled at its first prepare
						if m.Grant.Kind == record.TxnPreparedKind {
							x.seq.Cancel(record.RequestID{Session: x.session, Number: number})
						}
						return false
					}
				}
				x.rename(o, number)
				x.settle()
				x.plans.reject, x.intercept = 0, nil
				if state := x.replies[len(x.replies)-1].State; state == origintxn.Committed {
					t.Fatalf("seed %d: the transaction committed", seed)
				}
				runs++
			}
		}
		x.write(launchO2, 30)
		x.settle()
		x.requireWritten(30)
		if frames.asked != x.phases() {
			t.Fatalf("seed %d: %d slots looked at, %d phases", seed, frames.asked, x.phases())
		}
	}
	t.Logf("%d transactions, %d writes", runs, writes)
	if runs < 20 || writes < 80 {
		t.Fatal("the histories are too poor")
	}
}

// A retirement forgets the ordinary frames below its cut, but not those of the cut. The
// proof must not need more.
func TestReviewTheProofNeedsNoForgottenFrame(t *testing.T) {
	x, _ := newSeen(t, true)
	x.setup(launchO1)
	x.settle()
	for op := byte(1); op <= 3; op++ {
		x.write(launchO2, op)
		x.settle()
	}
	cut := x.chain()[len(x.chain())-1]
	keep := map[record.NormalRef]bool{}
	for _, ref := range x.frames.Refs() {
		raw, _ := x.frames.Frame(ref)
		r, err := record.DecodeNormal(raw)
		if err != nil {
			t.Fatal(err)
		}
		if s, ok := r.Payload.(record.SlotSelection); ok && s.Slot == cut.slot {
			keep[ref], keep[s.Grant], keep[s.Choice], keep[s.Acceptance] = true, true, true, true
		}
	}
	forgotten := 0
	for _, ref := range x.frames.Refs() {
		if !keep[ref] {
			x.frames.Forget(ref)
			forgotten++
		}
	}
	x.plans.reject = fsapi.DestinationExists
	x.rename(launchO1, 1)
	x.settle()
	x.write(launchO2, 9)
	for range 3 {
		e, err := x.advance()
		if err != nil {
			t.Fatalf("%d frames forgotten: %v", forgotten, err)
		}
		x.finish(e)
	}
	if n := x.net.count("published"); n != 4 {
		t.Fatalf("%d published", n)
	}
}

// Evidence that is gone does not come back, and then the write at the head fails at each
// Step for ever. The node has two ways to free the closure from a head that cannot go on:
// DenyQueued, once Holder names one, and DenyWaiting, when a snapshot drains. One of them
// must work, or whatever waits behind waits without a bound and without an answer.
func TestReviewAWriteWithoutEvidenceCanBeDenied(t *testing.T) {
	x, frames := newSeen(t, true)
	x.setup(launchO1)
	x.settle()
	frames.hide = record.TxnAffinityKind
	x.write(launchO2, 1)
	x.write(launchO1, 2)
	x.submitBarrier(launchO1, 3)
	for range 20 {
		if _, err := x.machine.Step(t.Context()); !errors.Is(err, fsapi.Unavailable) {
			t.Fatalf("step: %v", err)
		}
	}
	_, open := x.machine.Holder()
	denied, err := x.machine.DenyWaiting(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !open && !denied {
		t.Errorf("no holder is named and the write is not denied; %d answers to three waiting requests", x.net.count("reply"))
	}
	// What works: its client gives up.
	x.machine.CancelFrom(launchO2, uid(101))
	if x.machine.InUse(uid(101)) {
		t.Error("a cancel does not take it back")
	}
}

// The view is behind by a write and a refused transaction: the write between them is not
// taken for a slot without effect, whichever cut the proof starts from.
func TestReviewAnUnseenWriteIsNeverSkipped(t *testing.T) {
	x, _ := newSeen(t, true)
	x.setup(launchO1)
	x.settle()
	x.write(launchO2, 1)
	x.settle()
	x.plans.reject = fsapi.DestinationExists
	x.rename(launchO1, 1)
	x.settle()
	chain := x.chain()
	write := len(setupKinds) // its index
	for from := 0; from <= write; from++ {
		var visible *record.SelectedRef
		if from > 0 {
			visible = chain[from-1].selected
		}
		for to := write + 1; to < len(chain); to++ {
			c := verify.Config{Authority: x.authority, Frames: x.frames, Delegate: allow{}, Trusted: visible,
				Transactions: &verify.Transactions{Frames: &engineFrames{x: x}, Runs: true}}
			v, err := verify.New(c)
			if err != nil {
				t.Fatal(err)
			}
			for range 2 { // a refusal is not remembered as a proof
				if err := v.Descends(t.Context(), visible, chain[to].selected); err == nil {
					t.Fatalf("slot %d is hidden between %d and %d", write+1, from, to+1)
				}
			}
		}
	}
}
