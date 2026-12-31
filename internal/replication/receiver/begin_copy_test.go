package receiver

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/segment"
)

// The first frames of a copy that this node has from elsewhere: a second try writes the rest and nothing twice, a power cut takes nothing back, and
// the receiver goes on behind them.
func TestACopyBeginsWithFramesFromElsewhere(t *testing.T) {
	limits := segment.OriginLimits{}
	l, a := newLab(t, limits), newForeign(t, origins[0])
	one, two, three := a.next(), a.next(), a.next()
	for _, frames := range [][][]byte{{one}, {one, two}, {one, two}} {
		if err := BeginCopy(t.Context(), l.sim, limits, frames...); err != nil {
			t.Fatal(err)
		}
		l.sim.Crash()
	}
	if err := BeginCopy(t.Context(), l.sim, limits, two); err == nil {
		t.Fatal("a journal begins with its second frame")
	}
	l.open()
	for _, x := range []struct {
		frame []byte
		want  Action
	}{{two, Duplicate}, {three, Appended}} {
		if r := l.ingest(x.frame); r.Action != x.want {
			t.Fatalf("%+v, want %v", r, x.want)
		}
	}
}
