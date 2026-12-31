package normalnode

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// everyCopy wants the same last certificate, the one of A's own journal, in each copy of it; one of a node that is behind may be an older one.
func (w *cutWorld) everyCopy(what string, behind int) (ref record.NormalRef) {
	w.t.Helper()
	ctx := w.t.Context()
	own, ok, err := lastSelected(ctx, []*segment.OriginSource{w.svc[roleA].current().own.OriginSource})
	if err != nil || !ok {
		w.t.Fatalf("%s: A has none: %v", what, err)
	}
	for _, m := range []int{roleB, roleC} {
		src := w.copyAt(m, roleA)
		got, ok, err := lastSelected(ctx, []*segment.OriginSource{src})
		if err != nil || !ok || m != behind && got != own || m == behind && got.Sequence > own.Sequence {
			w.t.Errorf("%s: node %d has certificate %d (%v, %v), and A %d; the copy is %+v", what, m, got.Sequence, ok, err, own.Sequence, src.Instances())
		}
	}
	return own
}

// The last certificate stays through trims at every stand: while work goes on, with C behind, once C is back, and with nobody writing. Then all
// stop, and B and C, which are started again and have opened nothing, name it too, and a recovery has the whole history.
func TestReview9bTheLastCertificateAtEachStand(t *testing.T) {
	trimmed := 0
	for n := range 8 {
		w := newCutWorld(t, 8100+uint64(n), vfs.Lose)
		w.serve()
		if !w.work(1 + n%3) {
			t.Fatal("dark")
		}
		w.known(2 + n%3)
		w.passes(2)
		w.everyCopy("work goes on", -1)
		if n%2 == 1 {
			w.leaves()
			for range 1 + n%4 {
				w.passes(1)
			}
			w.everyCopy("C is away", roleC)
			w.returns()
		}
		if n%4 > 1 && !w.work(1) { // a transaction is the last slot
			t.Fatal("dark")
		}
		w.quiet()
		last, _ := w.stores[roleA].Last()
		for range 12 {
			w.passes(1)
			w.everyCopy("nobody writes", -1)
		}
		own := w.everyCopy("the end", -1)
		cut := uint64(0)
		if c := last.At(w.svc[roleA].current().own.Stream()); c != nil {
			cut = c.Sequence
		}
		low := w.svc[roleA].current().own.Instances()[0].First
		t.Logf("%d: A has frames from %d on, the certificate is %d, the cut %d, gone %v %v %v", n, low, own.Sequence, cut, w.gone(roleA), w.gone(roleB), w.gone(roleC))
		if low > 1 {
			trimmed++
		}
		w.stop2()
		for _, m := range []int{roleB, roleC} {
			ref, ok, err := w.svc[m].selectedUnopened(t.Context(), w.authority)
			if err != nil || !ok || ref != own {
				t.Errorf("%d: node %d, not open: %d %v %v, want %d", n, m, ref.Sequence, ok, err, own.Sequence)
			}
		}
		w.cut(true)
		got, whole := w.recovered()
		sameHistory(t, "behind the trims", got, whole)
	}
	if trimmed < 6 {
		t.Errorf("%d worlds trimmed A's journal", trimmed)
	}
}
