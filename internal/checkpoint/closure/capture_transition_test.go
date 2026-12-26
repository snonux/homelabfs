package closure

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/simtest"
)

func TestCaptureRestartsAfterATransition(t *testing.T) {
	w := simtest.New(t, 81)
	w.Submit(simtest.NodeC, "w1", write("ab"))
	w.Run()
	first, err := Capture(simView(t, w), simMeta())
	if err != nil {
		t.Fatal(err)
	}
	w.Submit(simtest.NodeD, "w2", write("cd"))
	w.Run()
	v := simView(t, w)
	meta := simMeta()
	meta.Checkpoint = id(2)
	meta.Predecessor = &first
	same, err := Capture(v, meta)
	if err != nil || len(same.Slots) != 1 || same.Slots[0].Serial != 2 {
		t.Fatalf("same lineage: %v, %d slots", err, len(same.Slots))
	}
	for _, change := range []string{"authority", "sequencer"} {
		t.Run(change, func(t *testing.T) {
			old := first
			old.Volumes = append([]record.VolumeCut(nil), first.Volumes...)
			if change == "authority" {
				old.Authority = hash(0x31)
				old.Cut.Slot.Authority = old.Authority
			} else {
				old.Cut.Slot.Sequencer.Incarnation = id(0x61)
				old.Cut.Certificate.Creator = old.Cut.Slot.Sequencer
			}
			old.Volumes[0].Cut = old.Cut
			checkTransition(t, v, meta, old)
		})
	}
}

func checkTransition(t *testing.T, v View, meta Meta, old record.ClosureCheckpoint) {
	t.Helper()
	meta.Predecessor = &old
	d, err := record.ClosureCheckpointDigest(old)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Capture(v, meta)
	if err != nil {
		t.Fatal(err)
	}
	if got.Predecessor == nil || *got.Predecessor != d || len(got.Slots) != 2 || got.Slots[0].Serial != 1 || got.Slots[1].Selection != v.Cut.Certificate {
		t.Fatalf("incomplete chain after transition: %d slots", len(got.Slots))
	}
	old.Closure = id(0x71)
	if _, err := Capture(v, meta); err == nil {
		t.Fatal("accepted predecessor of another closure")
	}
}
