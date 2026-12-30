package sequencer_test

import (
	"errors"
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// OwnWrites and OthersWrites are in no record of a takeover: each reader sets its own. A reader with
// others than the leading A had is refused, or it finds the very same.
func TestReview6b2AReaderWithOtherSwitches(t *testing.T) {
	refused, same := 0, 0
	read := func(name string, in origintxn.RecoverInput) {
		t.Helper()
		want, err := origintxn.Recover(in)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got, err := handedOn(t, in).Evidence(nil)
		if err != nil {
			t.Fatal(err)
		}
		for n := range 4 {
			got.OwnWrites, got.OthersWrites = n&1 != 0, n&2 != 0
			r, err := origintxn.Recover(got)
			if err != nil {
				if !errors.Is(err, origintxn.ErrUnsupported) && !errors.Is(err, origintxn.ErrWaiting) || n == 3 {
					t.Errorf("%s, switches %d: %v", name, n, err)
				}
				refused++
				continue
			}
			same++
			next := record.SelectedRef{Slot: record.OrderedSlot{Serial: 1}} // (which places have to be kept differs, and a reader keeps none)
			a, errA := r.StartFacts(next, startImages)
			b, errB := want.StartFacts(next, startImages)
			if !reflect.DeepEqual(a, b) || (errA == nil) != (errB == nil) || !reflect.DeepEqual(r.Effects(), want.Effects()) || !reflect.DeepEqual(r.CheckpointFacts(next), want.CheckpointFacts(next)) {
				t.Errorf("%s, switches %d: another history or checkpoint: %v, %v", name, n, errA, errB)
			}
		}
	}
	takeoverWorld(t, func(_ *crashWorld, in, _ origintxn.RecoverInput) { read("with writes", in) })

	// The only ordinary write of the other one was declined, or nobody chose for it.
	for _, name := range []string{"a declined write", "a grant that nobody chose", "both"} {
		w := review5fWorld(t, func(w *crashWorld) {
			w.rename(w.nodes[inO1], 1)
			w.settle()
		})
		if name != "a grant that nobody chose" {
			w.reviewDecline(w.nodes[inO2])
			w.settle()
			w.rename(w.nodes[inO1], 2)
			w.settle()
		}
		if name != "a declined write" {
			w.write(w.nodes[inO2])
			if _, err := w.machine.Step(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		w.review5fEnds(inC, func(in origintxn.RecoverInput, _ *origintxn.Recovered) { read(name, in) })
	}
	t.Logf("%d refused, %d the same", refused, same)
	if refused == 0 || same < 4 {
		t.Fatal("too little was seen")
	}
}
