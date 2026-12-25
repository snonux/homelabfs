package receiver

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// MarkLost (task cl5): the power goes at every step of a mark. Whenever the mark is on the
// disk, whole, every journal of the disk has its note: the own one, the earlier own one and
// the copy. A mark that was cut off is made again and ends the same.
func TestMarkLostWritesTheMarkLast(t *testing.T) {
	var f *foreign
	own, earlier := ownStream(), ownStream()
	own.Journal, earlier.Journal = id(62), id(61)
	mark := []byte("{\"the mark\": true}\n")
	marked := func(t *testing.T, c *vfstest.Cut) bool {
		raw, err := readBounded(t.Context(), c, lostRoot+"/"+streamSuffix(earlier)+"/"+shortMark, 1<<10)
		return err == nil && slices.Equal(raw, mark)
	}
	all := func(t *testing.T, c *vfstest.Cut) int {
		return notes(t, c, f.stream) + notes(t, c, own) + notes(t, c, earlier)
	}
	before := 0
	vfstest.Sweep(t, func(t *testing.T, c *vfstest.Cut) {
		f = newForeign(t, origins[0])
		r, err := starts(t, c, 62, 61)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.Ingest(t.Context(), id(30), f.next()); err != nil {
			t.Fatal(err)
		}
		if err := r.Flush(t.Context()); err != nil {
			t.Fatal(err)
		}
	}, func(t *testing.T, c *vfstest.Cut) error {
		_, err := MarkLost(t.Context(), c, earlier, "why\n", mark)
		return err
	}, func(t *testing.T, c *vfstest.Cut) {
		if n := all(t, c); marked(t, c) && n != 3 {
			t.Fatalf("the mark is there with %d of 3 notes", n)
		} else if !marked(t, c) {
			before++
		}
		noted, err := MarkLost(t.Context(), c, earlier, "why\n", mark)
		if err != nil || len(noted) != 3 || !marked(t, c) || all(t, c) != 3 {
			t.Fatalf("the mark after the cut: %v, %d notes, %v", noted, all(t, c), err)
		}
	})
	if before == 0 {
		t.Fatal("no cut came before the mark")
	}
}
