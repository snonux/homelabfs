package storage

import (
	"testing"

	"git.buetow.org/homelabfs/internal/index"
	"git.buetow.org/homelabfs/internal/workstats"
)

// TestGroupsFromStartsAtTheFirstGroup (m65 review round 4, N2): the scan
// costs the groups it returns, not all groups of the object, so a suffix of
// growths at the end of a large file does not walk the file's sums each time.
func TestGroupsFromStartsAtTheFirstGroup(t *testing.T) {
	f := reuseOSFixture(t)
	x := commitObject
	const all = 40
	if err := f.store.idx.Update(func(w index.Writer) error {
		for g := range uint64(all) {
			if err := w.Put(index.Sum, sumKey(x, g), []byte("sum")); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, first := range []uint64{0, 1, all - 2, all} {
		before := workstats.Read()
		got, err := f.store.groupsFrom(x, first)
		if err != nil || len(got) != int(all-first) || len(got) > 0 && got[0] != first {
			t.Fatalf("groups from %d: %v, %v", first, got, err)
		}
		if n := workstats.Read().Sub(before).IndexRecords; n != int64(len(got)) {
			t.Errorf("groups from %d: visited %d index records for %d groups", first, n, len(got))
		}
	}
}
