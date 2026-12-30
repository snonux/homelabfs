package sequencer_test

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// Review of r15 slice 6b2 and of the cure of F1.

// review6b2Declined is a history of three authorities. One operation is declined under the first,
// declined and then written under the second, and another one is declined under the second and
// written under the third. see gets the evidence at the end of each authority.
func review6b2Declined(t *testing.T, see func(w *crashWorld, in origintxn.RecoverInput, r *origintxn.Recovered)) {
	t.Helper()
	w := review5fWorld(t, review5fFirst)
	decline := func(n uint64) record.UUID { // of write n, or of a new one
		t.Helper()
		written := w.written
		if n > 0 {
			w.written = n - 1
		}
		op := w.reviewDecline(w.nodes[inO2])
		w.written = max(w.written, written)
		w.settle()
		return op
	}
	work := func(n uint64) {
		t.Helper()
		w.rename(w.nodes[inO1], n)
		w.settle()
		w.write(w.nodes[inO1])
		w.settle()
	}
	end := func(a int) {
		t.Helper()
		w.review5fEnds(a, func(in origintxn.RecoverInput, r *origintxn.Recovered) { see(w, in, r) })
		w.settle()
	}
	op := decline(0)
	first := w.written
	end(inC)
	work(2)
	if decline(first) != op {
		t.Fatal("another operation")
	}
	decline(0)
	second := w.written
	work(3)
	w.reviewLastAgain(w.nodes[inO2], first)
	work(4)
	end(inA)
	work(5)
	w.reviewLastAgain(w.nodes[inO2], second)
	work(6)
	end(inC)
}

// A client asks again for a write that was declined: under the same authority, under the next one,
// and behind a start of version 2, a chain of them and a start inside the authority that runs. Each
// checkpoint is the one that the full replay makes, and none is refused that the full replay takes.
func TestReview6b2DeclinedWritesOverAChainOfStarts(t *testing.T) {
	type below struct {
		name  string
		at    int
		start *origintxn.Start
	}
	var starts []below
	again, places, behind := 0, 0, 0
	review6b2Declined(t, func(w *crashWorld, in origintxn.RecoverInput, full *origintxn.Recovered) {
		last := len(in.Predecessors) - 1
		end, ok := w.capturedEnd(in, full)
		if !ok {
			t.Fatalf("no end of authority %d", last)
		}
		next, err := w.startable(end, in, full)
		if err != nil {
			t.Fatal(err)
		}
		of := map[record.UUID][]bool{}
		for _, x := range full.OthersWrites() {
			of[x.Operation] = append(of[x.Operation], x.Commit)
		}
		for _, x := range next.Checkpoint.Mixed.Identities {
			if !slices.Contains(of[x.Operation], true) && of[x.Operation] != nil {
				t.Errorf("the start behind authority %d names a declined write", last)
			}
		}
		running := runningEvidence(t, in, last)
		for _, s := range starts {
			if s.at >= last {
				continue
			}
			bare := w.startedAt(in, s.at, s.start)
			r, err := origintxn.Recover(bare)
			if err != nil {
				t.Fatalf("%s: %v", s.name, err)
			}
			sameHistory(t, s.name, s.start, r, full)
			chained, err := w.startable(end, bare, r) // a start behind a start
			if err != nil || chained.Digest != next.Digest {
				t.Fatalf("%s: another start behind authority %d: %v", s.name, last, err)
			}
			again++
			if s.at != last-1 {
				continue
			}
			from := w.startedAt(running, s.at, s.start) // the authority that runs, over the start before it
			view := review6bView(t, running)
			var inside []*origintxn.Start
			for k := uint64(1); ; k++ {
				p, ok := review6bAt(t, running, k)
				if !ok {
					break
				}
				whole, err := review6bWhole(t, running, p)
				got, errS := review6bWhole(t, from, p)
				if (err == nil) != (errS == nil) {
					t.Errorf("%s: slot %d of authority %d: %v, from the baseline: %v", s.name, k, last, errS, err)
				}
				if err != nil || errS != nil {
					continue
				}
				places++
				if got.Digest != whole.Digest {
					t.Errorf("%s: slot %d of authority %d: another start", s.name, k, last)
				}
				for _, x := range inside {
					n, _, err := w.nextStart(view, running, p, x)
					if err != nil {
						t.Errorf("%s: slot %d of authority %d behind slot %d: %v", s.name, k, last, x.Checkpoint.Mixed.Place.Slot.Serial, err)
					} else if behind++; !sameFacts(t, whole, n.Checkpoint.Mixed) {
						t.Errorf("%s: slot %d of authority %d behind slot %d: other facts", s.name, k, last, x.Checkpoint.Mixed.Place.Slot.Serial)
					}
				}
				if len(inside) == 0 || k%4 == 0 {
					inside = append(inside, got)
				}
			}
		}
		starts = append(starts, below{"behind " + string(rune('0'+last)), last, next})
	})
	t.Logf("%d recoveries, %d places over a start, %d behind one inside", again, places, behind)
	if again < 3 || places == 0 || behind == 0 {
		t.Fatal("too little was seen")
	}
}
