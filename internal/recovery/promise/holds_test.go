package promise

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Holds is about these exact bytes on this disk, also below a higher promise.
func TestHolds(t *testing.T) {
	sim := newSim(t, vfs.Lose, 1)
	s := openReady(t, sim, noGrants(), vol1)
	pred, l := authority(1, vol1), Lineage{cluster1, gen1, vol1}
	p, higher := promiseFor(t, pred, 9, 3, 3, 1), promiseFor(t, pred, 8, 5, 5, 1)
	body := func(p record.TransitionPromise) []byte {
		b, err := record.EncodeTransitionPromise(p)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	want := func(when string, l Lineage, p record.TransitionPromise, want bool) {
		t.Helper()
		if got, err := s.Holds(t.Context(), l, body(p)); err != nil || got != want {
			t.Fatalf("%s: %v, %v", when, got, err)
		}
	}
	want("before", l, p, false)
	mustPromise(t, s, pred, p, nil, Accepted)
	want("after", l, p, true)
	want("another at the same counters", l, promiseFor(t, pred, 7, 3, 3, 1), false)
	want("another volume", Lineage{cluster1, gen1, vol2}, p, false)
	mustPromise(t, s, pred, higher, nil, Accepted)
	want("below a higher one", l, p, true)
	sim.Crash()
	s = openReady(t, sim, noGrants(), vol1)
	want("after a power cut", l, p, true)

	name := lineageDir(l) + "/" + promiseName(3, 3)
	if err := sim.Rename(t.Context(), name, "aside"); err != nil {
		t.Fatal(err)
	}
	want("its file is gone, the higher one is there", l, p, false)
	f, err := s.read(t.Context(), "aside")
	if err != nil {
		t.Fatal(err)
	}
	f[len(f)/2] ^= 1
	if err := vfs.PublishFile(t.Context(), sim, name+".tmp", name, f, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Holds(t.Context(), l, body(p)); err == nil || got {
		t.Fatalf("damaged: %v, %v", got, err)
	}
	// A file put back below a running store does not bind it.
	if err := sim.Rename(t.Context(), "aside", name); err != nil {
		t.Fatal(err)
	}
	s = openReady(t, newSim(t, vfs.Lose, 2), noGrants(), vol1)
	s.root = sim
	want("on disk, and not in the floor", l, p, false)
	if _, err := s.Holds(t.Context(), l, []byte("x")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("no promise: %v", err)
	}
}
