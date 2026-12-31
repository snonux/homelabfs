package rollback

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// rvStreams gives node 0 n more journals of the epoch of the set, each of another launch in the same directory.
func rvStreams(w *world, n int, last bool) {
	for i := range n {
		for k, d := range w.old {
			s := w.old[0].statement.Streams[0]
			s.Stream.Journal = record.UUID{0: 2, 1: byte(i >> 8), 2: byte(i), 6: 0x40, 8: 0x80, 15: 1}
			s.Copy, s.Last = k > 0, nil
			if last {
				s.Last = &record.NormalRef{Stream: s.Stream, Sequence: 3, Creator: w.set.Sequencer, Kind: record.NormalSelectionKind, SHA256: record.Hash{4}}
			}
			d.statement.Streams = append(d.statement.Streams, s)
		}
	}
	w.checked.Statements = nil
	for _, d := range w.old {
		w.checked.Statements = append(w.checked.Statements, must[record.Hash](w.t)(d.statement.Digest()))
	}
	w.in = w.input(id(60))
}

// A plan that L0 takes and that no L6 can write.
func TestRvManyJournals(t *testing.T) {
	for _, last := range []bool{false, true} {
		for _, n := range []int{500, 1000, 1360, 1400, 1700, 2500} {
			w := newWorld(t)
			rvStreams(w, n, last)
			if _, err := MakePlan(t.Context(), w.etcd, w.in); err != nil {
				t.Logf("last %t, %d journals: L0 refuses: %.200s", last, n, err.Error())
				continue
			}
			p, err := w.ends(w.approved(w.in), nil)
			if err != nil {
				_, held := w.etcd.GetRollback(t.Context(), id(60))
				t.Errorf("last %t, %d journals: L0 took it, and it ends behind %v (etcd has it: %v): %.300s", last, n, p.Reached, held == nil, err.Error())
				continue
			}
			t.Logf("last %t, %d journals: committed", last, n)
		}
	}
}

func TestRvAStatementThatTheCheckNeverSaw(t *testing.T) {
	w := newWorld(t)
	w.in.Checked.Statements = w.in.Checked.Statements[:1]
	if _, err := MakePlan(t.Context(), w.etcd, w.in); err == nil {
		t.Error("the check had one statement of three, and the plan takes it")
	}
}
