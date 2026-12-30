package fsservice

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

const kindFrontier = record.NormalFrontierKind

func reviewHb5Slot(serial uint64, part record.NormalRef) record.SlotMapping {
	return record.SlotMapping{Serial: serial, Grant: lifetimeRef(1, 1, 1, serial, kindGrant), Fragment: part}
}

// A successor resolves a write of its predecessor in the predecessor's
// journal: LifetimeReport, DECLINE and then the RESULT, or only the RESULT
// for a durable COMMIT (Takeover part 2, "Incoming boundary classes";
// recovery.settled, normalnode.reportFits). A checkpoint has no open slot,
// so what a copy ends with is that result, not the report or the DECLINE.
// It must not bind the successor to the predecessor's journal.
func TestReviewHb5SuccessorResultInPredecessorJournal(t *testing.T) {
	result := lifetimeRef(3, 2, 1, 8, kindResult) // launch 2 in journal 1
	slot := reviewHb5Slot(1, lifetimeRef(3, 1, 1, 4, kindPart))
	slot.Choice, slot.Result = lifetimeRef(3, 2, 1, 7, kindChoice), &result
	for name, m := range map[string]record.ClosureCheckpoint{
		"its own journal is still empty": lifetimeCut(result),
		"its own journal has frames":     lifetimeCut(result, lifetimeRef(3, 2, 2, 3, kindFrontier)),
	} {
		t.Run(name, func(t *testing.T) {
			m.Slots = []record.SlotMapping{slot}
			pos, err := cutPositions(m, nil)
			if err != nil {
				t.Fatal("the cut of a finished takeover of a journal is refused:", err)
			}
			if !pos.take(lifetimeRef(3, 2, 2, 4, kindResult)) {
				t.Fatal("the successor's first own write after the cut is refused")
			}
		})
	}
}

// A manifest names only the slots since its predecessor. If a node restarted
// before that, only its later launch has a slot here. The earlier one's
// journal ends in the result of a slot that is not listed, so of an older
// one: that launch had ended before the later one wrote, and cannot publish
// after the cut. The check before 2b02dd2c refused such a cut.
func TestReviewHb5EndedBeforeThePredecessorCheckpoint(t *testing.T) {
	m := lifetimeCut(lifetimeRef(3, 1, 1, 5, kindResult), lifetimeRef(3, 2, 2, 5, kindResult))
	m.Slots = []record.SlotMapping{reviewHb5Slot(20, lifetimeRef(3, 2, 2, 3, kindPart))}
	pos, err := cutPositions(m, nil)
	if err != nil {
		t.Fatal(err)
	}
	if pos.take(lifetimeRef(3, 1, 1, 6, kindResult)) {
		t.Fatal("a launch that ended before the slots of the cut publishes after it")
	}
}

// Restarts on both sides of the cut, also of a lifetime that only wrote
// checkpoints, and a continued journal whose report the cut has.
func TestReviewHb5RestartsAroundTheCut(t *testing.T) {
	for name, tc := range map[string]struct {
		cut, slots, next []record.NormalRef
		want             int
	}{
		"three lifetimes": {
			cut:   []record.NormalRef{lifetimeRef(3, 1, 1, 3, kindResult), lifetimeRef(3, 2, 2, 3, kindResult)},
			slots: []record.NormalRef{lifetimeRef(3, 1, 1, 1, kindPart), lifetimeRef(3, 2, 2, 1, kindPart)},
			next:  []record.NormalRef{lifetimeRef(3, 2, 2, 4, kindResult), lifetimeRef(3, 3, 3, 1, kindResult), lifetimeRef(3, 4, 4, 1, kindResult), lifetimeRef(3, 3, 3, 2, kindResult)}, want: 3},
		"a lifetime without a slot goes on": {
			cut:   []record.NormalRef{lifetimeRef(3, 1, 1, 3, kindResult), lifetimeRef(3, 2, 2, 1, kindFrontier)},
			slots: []record.NormalRef{lifetimeRef(3, 1, 1, 1, kindPart)},
			next:  []record.NormalRef{lifetimeRef(3, 2, 2, 2, kindResult), lifetimeRef(3, 1, 1, 4, kindResult)}, want: 1},
		"a journal that its successor reported and continues": {
			cut:   []record.NormalRef{lifetimeRef(3, 2, 1, 4, kindReport)},
			slots: []record.NormalRef{lifetimeRef(3, 1, 1, 1, kindPart)},
			next:  []record.NormalRef{lifetimeRef(3, 2, 1, 5, kindResult), lifetimeRef(3, 1, 1, 6, kindResult)}, want: 1},
	} {
		t.Run(name, func(t *testing.T) {
			m := lifetimeCut(tc.cut...)
			for i, part := range tc.slots {
				m.Slots = append(m.Slots, reviewHb5Slot(uint64(i+1), part))
			}
			pos, err := cutPositions(m, nil)
			if err != nil {
				t.Fatal(err)
			}
			got := 0
			for got < len(tc.next) && pos.take(tc.next[got]) {
				got++
			}
			if got != tc.want {
				t.Fatalf("took %d frames, want %d", got, tc.want)
			}
		})
	}
}
