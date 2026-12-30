package fsservice

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// Only a replay from the first slot may take a slot without one before it, and only slot 1.
func TestReviewSlotWithoutPredecessor(t *testing.T) {
	seq := record.Launch{Node: record.UUID{1}, Incarnation: record.UUID{2}}
	other := record.SelectedRef{Slot: record.OrderedSlot{Serial: 1}}
	third := record.SelectedRef{Slot: record.OrderedSlot{Serial: 3}}
	genesis := genesisPositions(record.NormalAuthority{Sequencer: seq})
	behind := positions{lifetimes: newLifetimes(seq)}
	for _, x := range []struct {
		name         string
		pos          positions
		serial       uint64
		stage, proof *record.SelectedRef
		want         bool
	}{
		{"genesis, slot 1", genesis, 1, nil, nil, true},
		{"genesis, slot 1 with a stage's predecessor", genesis, 1, &other, nil, false},
		{"genesis, slot 1 with a proof's predecessor", genesis, 1, nil, &other, false},
		{"genesis, slot 1 with both", genesis, 1, &other, &other, false},
		{"genesis, slot 2 without", genesis, 2, nil, nil, false},
		{"genesis, slot 0 without", genesis, 0, nil, nil, false},
		{"genesis, slot 2", genesis, 2, &other, &other, true},
		{"genesis, slot 2, two", genesis, 2, &other, &third, false},
		{"behind a cut, slot 1 without", behind, 1, nil, nil, false},
		{"behind a cut, slot 2 without", behind, 2, nil, nil, false},
		{"behind a cut, only the stage", behind, 2, &other, nil, false},
		{"behind a cut, only the proof", behind, 2, nil, &other, false},
		{"behind a cut", behind, 2, &other, &other, true},
	} {
		stage := logicalview.Stage{Slot: record.OrderedSlot{Serial: x.serial}, Previous: x.stage}
		if got := x.pos.follows(stage, record.SlotSelection{Predecessor: x.proof}); got != x.want {
			t.Errorf("%s: %v", x.name, got)
		}
	}
	if pos, err := cutPositions(record.ClosureCheckpoint{}, nil); err == nil && pos.genesis {
		t.Error("a checkpoint's positions are those of the first slot")
	}
}
