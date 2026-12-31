package normalnode

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Nobody writes any more, all nodes agree on a start behind the last slot, and the trims go as far as they may. The promise of a takeover has to
// name the certificate of a selected slot, from a copy of A's journal at B or C (TakeoverSelected): without one the plan says
// NEEDS_OPERATOR(no-selected-slot), and the volume has no takeover.
func TestReview9aAnIdleVolumeStillHasACertificate(t *testing.T) {
	bad := 0
	for n := range 8 {
		w := newCutWorld(t, 7960+uint64(n), vfs.Lose)
		w.serve()
		if !w.work(1 + n%3) {
			t.Fatal("dark")
		}
		w.known(2 + n%4)
		if n%2 == 1 && !w.work(1) { // a transaction is the last one
			t.Fatal("dark")
		}
		w.quiet()
		last, _ := w.stores[roleA].Last()
		if n >= 4 {
			break
		}
		w.until("the word of the last start at each node", func() bool {
			for _, s := range w.stores {
				if at, _ := s.Agreed(); at.Digest != last.Digest {
					return false
				}
			}
			return true
		})
		for range 3 {
			stopped, _ := w.passes(4)
			for m, err := range stopped {
				if err != nil {
					t.Logf("%d: node %d: %v", n, m, err)
				}
			}
		}
		for _, m := range []int{roleB, roleC} {
			at, _ := w.stores[m].Agreed()
			src := w.copyAt(m, roleA)
			ref, ok, err := lastSelected(t.Context(), []*segment.OriginSource{src})
			var cut record.NormalRef
			if c := last.At(w.svc[roleA].current().own.Stream()); c != nil {
				cut = *c
			}
			t.Logf("%d: node %d: agreed %d of %d, copy from frame %d to %d, cut %d (kind %d), certificate %v at %d, %v", n, m, at.Serial, last.Serial, src.Instances()[0].First, lastOf(src), cut.Sequence, cut.Kind, ok, ref.Sequence, err)
			if err != nil || !ok {
				bad++
			}
		}
		w.stop()
	}
	if bad > 0 {
		t.Errorf("%d copies have no certificate left", bad)
	}
}
