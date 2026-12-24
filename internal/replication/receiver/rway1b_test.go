package receiver

import (
	"testing"

	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// Second look at 9d5-lost-way1. An honest disk: the power goes at every step of an ordinary
// run with two copies and their checkpoints. Nothing that was confirmed is lost, so no scan may
// find a short journal and no later start may write a note: either would stop a repair for good.
func TestRway1bAPowerCutIsNoLoss(t *testing.T) {
	var f, other *foreign
	vfstest.Sweep(t, func(t *testing.T, _ *vfstest.Cut) {
		f, other = newForeign(t, origins[0]), newForeign(t, origins[1])
		for range 3 {
			f.next()
			other.next()
		}
	}, func(t *testing.T, c *vfstest.Cut) error {
		r, err := starts(t, c, 61)
		if err != nil {
			return err
		}
		for n := range f.frames {
			for _, frame := range [][]byte{f.frames[n], other.frames[n]} {
				if _, err := r.Ingest(t.Context(), id(30), frame); err != nil {
					return err
				}
			}
			if err := r.Flush(t.Context()); err != nil {
				return err
			}
		}
		return nil
	}, func(t *testing.T, c *vfstest.Cut) {
		scan := func(when string) {
			q := tornwitness.Question{Stream: f.stream, Sequence: 9}
			r, err := tornwitness.Scan(t.Context(), c.Simulator, q, nil)
			if err != nil {
				t.Fatalf("%s: %v", when, err)
			}
			if len(r.Short) != 0 || r.Lost != "" {
				t.Fatalf("%s: short %+v, lost %q", when, r.Short, r.Lost)
			}
		}
		scan("after the cut")
		r, err := starts(t, c, 62, 61)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		scan("after the next start")
	})
}

// If the notes of a doubt cannot be written, the open copies take no frame. A copy that is made
// after that, because its directory was what the disk lost, writes its own note alone and takes
// its frames. The next start can read the store, finds nothing missing, and the other journals
// have no note. This states what the code does today (note 7 of the second look).
func TestRway1bFailedDoubtAndANewCopy(t *testing.T) {
	l, f := lostLab(t, 5, 5, 0)
	c := &vfstest.Cut{Simulator: l.sim, Left: 0}
	l.rcv.cfg.Backend = c
	if err := l.rcv.NoteDoubt(t.Context()); err == nil {
		t.Fatal("no error")
	}
	c.Left = -1
	later := newForeign(t, origins[1])
	l.ingest(later.next())
	if notes(t, l.sim, later.stream) != 1 {
		t.Fatal("the new copy has no note")
	}
	if notes(t, l.sim, f.stream) != 0 {
		t.Fatal("note 7 is cured; turn this test round")
	}
}
