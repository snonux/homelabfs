package normalnode

import (
	"testing"

	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
)

// Review of 9d5-lost-way1, finding 2: the closure checkpoint alone shows that A lost a covered
// frame, and its store cannot be read for the one moment in which the round opens. The copy
// takes the frame again all the same, no note is written, and the next lifetime finds
// everything whole. A's witness is then clean. The control is the same with a store that can
// be read. This states what the code does today; with the cure both have the note.
func TestRway1StoreUnreadableAtTheOpen(t *testing.T) {
	for i, unreadable := range []bool{false, true} {
		w := newCoveredWorld(t, 9990+uint64(i))
		stream, current := w.copies.streamOfC(), w.root+"CURRENT"
		if unreadable {
			if err := w.disk.Simulator.Rename(t.Context(), current, current+"-away"); err != nil {
				t.Fatal(err)
			}
		}
		w.whole(w.covered.Sequence-1, false)
		if unreadable { // the next read works
			if err := w.disk.Simulator.Rename(t.Context(), current+"-away", current); err != nil {
				t.Fatal(err)
			}
		}
		w.copies.feedAll()
		w.copies.knows("the next lifetime", w.copies.lifetime(153), w.covered.Sequence)
		r, err := tornwitness.Scan(t.Context(), w.disk, tornwitness.Question{Stream: stream, Sequence: w.covered.Sequence + 1}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !r.Clear() || r.Held != w.covered.Sequence {
			t.Fatalf("%+v", r)
		}
		if noted := r.Lost != ""; noted == unreadable {
			t.Fatalf("store unreadable %v, noted %v; if finding 2 is cured, turn this test round", unreadable, noted)
		}
	}
}
