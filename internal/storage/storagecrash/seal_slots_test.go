package storagecrash

import (
	"fmt"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/storage"
)

// TestASealBeforeTheMarkAfterAKill (rc5): the redo notes the last SEAL before the first frame that
// it repeats, and that SEAL can lie before the kept record's mark. How many slots were applied at
// it nobody has kept, so it gets the count at the mark: too many, never too few (noteSeal). The
// floor that it becomes then lets receipts go of frames that the journal still has, but none above
// the mark. Compared here with the run that was not killed; and the volume must trim past that
// floor, survive the next kill over it, and serve every byte, with the key on and off.
func TestASealBeforeTheMarkAfterAKill(t *testing.T) {
	const ops, first, more = 110, 50, 60
	v := format(t, t.TempDir())
	v.Reuse, v.Trim, v.Interval = true, true, 64<<10 // commits further apart than SEALs
	n, _ := attachInStep(t, v)
	defer n.close()
	if err := n.start(0); err != nil {
		t.Fatal(err)
	}
	type killed struct {
		v    volume
		want map[string][]byte
		mark storage.Committed
	}
	exact, want := map[uint64]uint64{}, map[string][]byte{} // SEAL: the slots applied at it
	var kills []killed
	for i, o := range script(1, ops) {
		if err := n.run(o, func(string) {}, func() {}); err != nil {
			t.Fatalf("op %d: %v", i, err)
		}
		o.applyTo(want)
		c := n.service.Status().Catalog
		if c.NextFloor.Slots != 0 {
			exact[storage.MarkSequence(c.NextFloor)] = c.NextFloor.Slots
		}
		if i >= first && i < ops-10 && i%2 == 0 {
			then := map[string][]byte{} // applyTo writes into the bytes of want
			for name, b := range want {
				then[name] = slices.Clone(b)
			}
			kills = append(kills, killed{copyVolume(t, v), then, c})
		}
	}
	if err := n.stop(); err != nil {
		t.Fatal(err)
	}
	high := 0
	for i, k := range kills {
		seal, over := sealAfterKill(t, k.v, k.want, k.mark, exact, more)
		if over == 0 {
			continue
		}
		high++
		t.Logf("kill %d: record %d with mark %d; SEAL %d has %d slots too many", i, k.mark.Epoch, storage.MarkSequence(k.mark.Through), seal, over)
		if high > 2 {
			continue // the starts below take the time
		}
		for _, on := range []bool{true, false} {
			startsAndServes(t, copyVolume(t, k.v), on, k.want, fmt.Sprintf("kill %d", i))
		}
	}
	if high == 0 {
		t.Error("fixture: no SEAL before a mark got the count of the mark")
	}
}

// sealAfterKill starts the killed volume and works until the floor has passed the SEAL that the
// redo noted, and leaves the volume as another kill does. over is by how much its slots were too many.
func sealAfterKill(t *testing.T, v volume, want map[string][]byte, kept storage.Committed, exact map[uint64]uint64, more int) (seal, over uint64) {
	t.Helper()
	n, err := reopenReuse(t, v, false)
	if err != nil {
		t.Fatal(err)
	}
	defer n.close()
	mark := storage.MarkSequence(kept.Through)
	runRound(t, n, 1, 77, more, want, func() bool {
		c := n.service.Status().Catalog
		if at := storage.MarkSequence(c.NextFloor); at > storage.MarkSequence(kept.NextFloor) && at < mark && seal == 0 {
			seal = at
			slots, known := exact[at]
			switch {
			case c.NextFloor.Slots > kept.Through.Slots:
				t.Fatalf("SEAL %d before the mark %d has %d slots, more than the mark's %d", at, mark, c.NextFloor.Slots, kept.Through.Slots)
			case known && c.NextFloor.Slots < slots:
				t.Fatalf("SEAL %d has %d slots, and %d were applied: too few, a later start can be refused", at, c.NextFloor.Slots, slots)
			case known:
				over = c.NextFloor.Slots - slots
			}
		}
		return seal != 0 && storage.MarkSequence(c.Floor) >= seal && n.service.Trim().Trims > 0
	})
	if got, err := n.snapshot(); err != nil || diff(got, want) != "" {
		t.Fatalf("serving over SEAL %d: %v %s", seal, err, diff(got, want))
	}
	return seal, over
}
