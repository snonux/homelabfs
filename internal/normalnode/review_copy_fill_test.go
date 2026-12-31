package normalnode

import (
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// Attacks of the review of copy_fill.go.

// Only the last frame is compared with B's word. A frame before it that B sent, but whose
// place B gave to another one, is written. So D2 rests on this too: an origin
// never gives a place again that it once sent. If it did, the copy is in conflict, not silently wrong.
func TestReviewAWrongFrameInTheMiddleIsWritten(t *testing.T) {
	w := newGapWorld(t, 20590)
	ref, err := record.NormalReference(w.beside[0])
	if err != nil {
		t.Fatal(err)
	}
	other, _ := remade(t, w.beside[0], ref.Sequence)
	w.hears(other, w.beside[1])
	if err := w.fill(w.covered()); err != nil || w.end() != w.covered().Through {
		t.Fatalf("the copy ends at %d: %v", w.end(), err)
	}
	reply, err := w.copies.rcv.Ingest(t.Context(), ref.Stream.Origin, w.beside[0])
	if err != nil || reply.Action != receiver.Conflict {
		t.Fatal(reply, err)
	}
}

// B's delivery comes alive while A fills, and B's PROGRESS arrives again and is let go.
func TestReviewAFillRacesWithADelivery(t *testing.T) {
	for i := range uint64(8) {
		w := newGapWorld(t, 20600+i)
		w.hears(w.beside...)
		s, f, cl := w.covered(), w.filler(), w.closureOfA()
		generation := w.generation()
		var errs [2]error
		var all sync.WaitGroup
		all.Go(func() { errs[0] = f.fill(t.Context(), cl, generation, s, time.Now().Add(time.Minute)) })
		all.Go(func() { errs[1] = w.copies.feed(roleB, nil) })
		all.Go(func() {
			for range 50 {
				w.hears(w.beside...)
				w.kept.drop(s.Stream.Epoch, f.through)
			}
		})
		all.Wait()
		// A frame that drop let go is in the copy; the look of the filler may be older than that.
		t.Log(errs[0])
		if st := w.copies.rcv.Status(s.Stream); errs[1] != nil || st.State != receiver.StateOK || st.Through < s.Through {
			t.Fatal(errs, st)
		}
		w.mustPass(w.p)
		w.keeps("the pass")
	}
}
