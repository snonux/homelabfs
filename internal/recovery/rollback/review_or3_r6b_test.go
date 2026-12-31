package rollback

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/nextview/nextviewtest"
)

// The first rollback is committed, formed and served. A second one goes back to a set of the new volume, or to the old set once more.
func TestRvASecondRollbackBehindAVolumeThatServed(t *testing.T) {
	for _, newer := range []bool{true, false} {
		w := newWorld(t)
		a := w.approved(w.in)
		if _, err := w.ends(a, nil); err != nil {
			t.Fatal(err)
		}
		next := must[*bound](t)(bind(a.Plan, a.Terms, a.View)).next
		w.abandons()
		stream := record.OriginStream{Cluster: id(1), Volume: id(5), Generation: next.RecoveryGeneration, Configuration: next.Volumes[0].Configuration, Epoch: next.Volumes[0].Epoch, Origin: next.Sequencer.Node, Journal: JournalOf(next.Sequencer)}
		for i, d := range w.old[3:] {
			last := record.NormalRef{Stream: stream, Sequence: 30, Creator: next.Sequencer, Kind: record.NormalSelectionKind, SHA256: record.Hash{41}}
			d.statement.Streams = []StatedStream{{Stream: stream, Copy: i > 0, Last: &last}}
			d.statement.Committed, d.statement.Slots, d.statement.Epoch = []record.Hash{hashOf(t, next)}, []StatedSlot{{hashOf(t, next), 11}}, stream.Epoch
			d.statement.Generations = append(d.statement.Generations, id(6))
		}
		super := []record.UUID{id(60)}
		if newer {
			w.old, super = slices.Clone(w.old[3:]), nil
			w.set = next
			w.view = nextviewtest.View(t, next, 9)
			_, cut := w.view.Through()
			w.checked.Cut.Selected, w.checked.View, w.checked.Sources = *cut, w.view.Digest(), []record.SourceCut{{Stream: stream, Through: 20}}
		}
		w.checked.Statements = nil
		for _, d := range w.old {
			w.checked.Statements = append(w.checked.Statements, must[record.Hash](t)(d.statement.Digest()))
		}
		w.in = w.input(id(62), super...)
		if _, err := MakePlan(t.Context(), w.etcd, w.in); err == nil {
			t.Error("a formed volume went without --served")
		} else {
			t.Logf("without --served: %v", err)
		}
		w.in.Served = []record.Hash{hashOf(t, next)}
		p, err := MakePlan(t.Context(), w.etcd, w.in)
		if err != nil {
			t.Errorf("newer %t: %v", newer, err)
			continue
		}
		s := must[Summary](t)(Summarize(p))
		t.Logf("newer %t: slots %d, streams %+v", newer, s.Slots, s.Streams)
		w.dir += "-2"
		b := w.approved(w.in)
		if _, err := w.ends(b, nil); err != nil {
			t.Errorf("newer %t: %v", newer, err)
			continue
		}
		w.over(b)
	}
}
