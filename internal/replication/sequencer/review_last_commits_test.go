package sequencer_test

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// Review of the last commits of r15 slices 5f, 6a and 6b.

// reviewLastAgain submits the ordinary write number n once more, as a client that asks again does.
func (w *crashWorld) reviewLastAgain(o *crashNode, n uint64) record.UUID {
	w.t.Helper()
	written := w.written
	w.written = n - 1
	claim := w.write(o)
	w.written = written
	w.settle()
	return claim
}

// A write was declined under one authority. A DECLINE leaves no entry in the ledger (part 9 of the
// transactions, slice 3b), so a client that asks again under the successor gets a grant with the
// same operation. No A did wrong, and the checkpoint from the baseline of that successor takes it.
// The one behind a start inside the successor must take it as well, or no later one is made.
func TestReviewLastADeclinedWriteAskedAgainUnderTheSuccessor(t *testing.T) {
	w := review5fWorld(t, review5fFirst)
	op := w.reviewDecline(w.nodes[inO2])
	n := w.written
	w.settle()
	w.review5fEnds(inC, nil)
	w.settle()
	w.rename(w.nodes[inO1], 2)
	w.settle()
	w.write(w.nodes[inO1])
	w.settle()
	if again := w.reviewLastAgain(w.nodes[inO2], n); again != op {
		t.Fatal("another operation")
	}
	w.rename(w.nodes[inO1], 3)
	w.settle()
	w.review5fEnds(inA, func(in origintxn.RecoverInput, r *origintxn.Recovered) {
		var of []bool
		for _, x := range r.OthersWrites() {
			if x.Operation == op {
				of = append(of, x.Commit)
			}
		}
		if !slices.Equal(of, []bool{false, true}) {
			t.Fatalf("the writes with the operation: %v", of)
		}
		running := runningEvidence(t, in, 1)
		view := review6bView(t, running)
		var first *origintxn.Start
		taken, refused := 0, 0
		for k := uint64(1); ; k++ {
			p, ok := review6bAt(t, running, k)
			if !ok {
				break
			}
			whole, err := review6bWhole(t, running, p)
			if err != nil {
				continue
			}
			if first == nil {
				first = whole
				continue
			}
			next, _, err := w.nextStart(view, running, p, first)
			if err != nil {
				if refused++; refused == 1 {
					t.Errorf("slot %d behind %d: %v; from the baseline it is taken", k, first.Checkpoint.Mixed.Place.Slot.Serial, err)
				}
				continue
			}
			taken++
			if !sameFacts(t, whole, next.Checkpoint.Mixed) {
				t.Errorf("slot %d: other facts", k)
			}
		}
		t.Logf("%d taken, %d refused behind the start alone", taken, refused)
	})
}

// reviewLastPairs makes a checkpoint at each place of authority at that has one, from the baseline and
// behind each earlier start of the same authority. Both take it with the same facts, or both refuse.
func (w *crashWorld) reviewLastPairs(in origintxn.RecoverInput, at int) (taken int) {
	w.t.Helper()
	running := runningEvidence(w.t, in, at)
	view := review6bView(w.t, running)
	kinds := review5fKinds(w.t, in, at)
	var starts []*origintxn.Start
	for k := uint64(1); kinds[k] != 0; k++ {
		p, ok := review6bAt(w.t, running, k)
		if !ok {
			w.t.Fatalf("no slot %d", k)
		}
		whole, errW := review6bWhole(w.t, running, p)
		for _, s := range starts {
			next, _, err := w.nextStart(view, running, p, s)
			switch {
			case (err == nil) != (errW == nil):
				w.t.Errorf("authority %d, slot %d (kind %d) behind %d: %v, from the baseline: %v", at, k, kinds[k], s.Checkpoint.Mixed.Place.Slot.Serial, err, errW)
			case err == nil:
				taken++
				if !sameFacts(w.t, whole, next.Checkpoint.Mixed) {
					w.t.Errorf("authority %d, slot %d behind %d: other facts", at, k, s.Checkpoint.Mixed.Place.Slot.Serial)
				}
			}
		}
		if errW == nil {
			starts = append(starts, whole)
		}
	}
	return taken
}

// Floors of a successor over answers of the authority before it, over its own on both sides of a
// start, over numbers that nobody claimed, and those that its first run repeats, from every start to
// every later place. The floor that a start stands before lists each answer of this authority alone.
func TestReviewLastFloorsOverAnswersOfTwoAuthorities(t *testing.T) {
	w := review5fWorld(t, review5fFirst)
	do := func(numbers ...uint64) {
		t.Helper()
		for _, n := range numbers {
			w.rename(w.nodes[inO1+int(n%2)], n) //nolint:gosec // small
			w.settle()
			if !w.done(n) {
				t.Fatalf("request %d: %+v, %s", n, w.told[n], w.errs())
			}
		}
	}
	retire := func(through uint64) {
		t.Helper()
		if err := w.seq.RetireSession(w.nodes[inO1].launch, w.op(w.nodes[inO1]), w.session, through); err != nil {
			t.Fatal(err)
		}
		w.settle()
	}
	do(2, 3)
	retire(1)
	retire(2)
	do(6) // 4 and 5 are nobody's
	w.review5fEnds(inC, nil)
	w.settle()
	do(7)
	retire(4) // an answer of before and a number of nobody
	do(9)
	w.write(w.nodes[inO2])
	w.settle()
	retire(8) // an answer of before, one of this authority, and nobody's
	do(10)
	retire(20)
	w.review5fEnds(inA, func(in origintxn.RecoverInput, _ *origintxn.Recovered) {
		t.Logf("%d taken in the second authority", w.reviewLastPairs(in, 1))
	})
}
