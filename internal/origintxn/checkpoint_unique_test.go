package origintxn

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
)

func TestMixedCheckpointSingleOwnEnd(t *testing.T) {
	w := mixedWorld(t)
	v := mixedView(t, w)
	full, in := mixedRecover(t, w)
	meta := mixedMeta()
	meta.History = full.Baseline()
	cp, err := closure.CaptureMixed(v, meta, full.CheckpointFacts(v.Cut))
	if err != nil {
		t.Fatal(err)
	}
	in.Checkpoint = &cp
	if _, err := Recover(in); err != nil {
		t.Fatal(err)
	}
	for i := range in.Witnesses {
		d := &in.Witnesses[i].Disk
		for _, end := range d.Ends {
			if end.Stream.Origin != d.Node || end.Through == 0 {
				continue
			}
			d.Ends = append(d.Ends, end)
			if _, err := Recover(in); !errors.Is(err, ErrContradiction) {
				t.Errorf("duplicate full end: %v", err)
			}
			last := &d.Ends[len(d.Ends)-1]
			last.First, last.Through, last.Frames = 0, 0, nil
			if _, err := Recover(in); !errors.Is(err, ErrContradiction) {
				t.Errorf("empty end after full end: %v", err)
			}
			return
		}
	}
	t.Fatal("no sealed own stream")
}
