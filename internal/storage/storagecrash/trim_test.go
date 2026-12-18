package storagecrash

import (
	"testing"

	"git.buetow.org/homelabfs/internal/storage"
)

// Storage step S6 (task k55 part 2; docs/design/Storage-core-S5-plan.md
// 4 and 6): the harness with storage.Config.Trim on as well as Reuse.

// trimSegmentBytes is the segment size of a Trim volume: a few frames of
// the workload each, so SEALs, floors and trims come within 60 commands.
const trimSegmentBytes = 16 << 10

// TestTrimFloorRisesInService (S6, B1): with Reuse and Trim on, a real
// service's records name a floor and a next_floor within one workload; the
// floor trails the record's mark and never passes its next_floor.
func TestTrimFloorRisesInService(t *testing.T) {
	v := format(t, t.TempDir())
	v.Reuse, v.Trim = true, true
	n := attach(t, v, nil)
	defer n.close()
	if err := n.start(0); err != nil {
		t.Fatal(err)
	}
	var last storage.Committed
	for i, o := range script(1, 120) {
		if err := n.run(o, func(string) {}, func() {}); err != nil {
			t.Fatalf("op %d: %v", i, err)
		}
		c := n.service.Status().Catalog
		if f, nf, th := storage.MarkSequence(c.Floor), storage.MarkSequence(c.NextFloor), storage.MarkSequence(c.Through); f > nf || f != 0 && f >= th {
			t.Fatalf("record %d: floor %d, next_floor %d, through %d", c.Epoch, f, nf, th)
		}
		last = c
	}
	if storage.MarkSequence(last.Floor) == 0 {
		t.Fatalf("no floor after 120 commands (record %d, next_floor %d)", last.Epoch, storage.MarkSequence(last.NextFloor))
	}
	t.Logf("record %d: floor %d, next_floor %d, through %d", last.Epoch, storage.MarkSequence(last.Floor), storage.MarkSequence(last.NextFloor), storage.MarkSequence(last.Through))
}
