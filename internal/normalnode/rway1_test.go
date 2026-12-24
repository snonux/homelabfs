package normalnode

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
)

// Review of 9d5-lost-way1, finding 2, cured: the closure checkpoint alone shows that A lost a
// covered frame, and its store cannot be read for the one moment in which the round opens. The
// copy takes the frame again and the next lifetime finds everything whole, but the note is
// there, as with a store that can be read. Before that the witness sees the loss by itself.
// (The test stated the fault before.)
func TestRway1StoreUnreadableAtTheOpen(t *testing.T) {
	for i, unreadable := range []bool{false, true} {
		w := newCoveredWorld(t, 9990+uint64(i))
		stream, current := w.copies.streamOfC(), w.root+"CURRENT"
		scan := func() tornwitness.Result {
			r, err := tornwitness.Scan(t.Context(), w.disk, tornwitness.Question{Stream: stream, Sequence: w.covered.Sequence + 1}, nil)
			if err != nil {
				t.Fatal(err)
			}
			// This world keeps A's own stream on another disk than its copies.
			r.Short = slices.DeleteFunc(r.Short, func(c tornwitness.ShortCopy) bool { return c.Journal != tornwitness.StreamText(stream) })
			return r
		}
		if r := scan(); r.Lost != "" || len(r.Short) != 0 {
			t.Fatalf("nothing is lost: %+v", r)
		}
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
		if r := scan(); len(r.Short) != 1 || r.Short[0].Held != w.covered.Sequence-1 || r.Short[0].Confirmed != w.covered.Sequence {
			t.Fatalf("store unreadable %v: %+v", unreadable, r.Short)
		}
		w.copies.feedAll()
		w.copies.knows("the next lifetime", w.copies.lifetime(153), w.covered.Sequence)
		if r := scan(); !r.Clear() || r.Held != w.covered.Sequence || len(r.Short) != 0 || r.Lost == "" {
			t.Fatalf("store unreadable %v: %+v", unreadable, r)
		}
	}
}
