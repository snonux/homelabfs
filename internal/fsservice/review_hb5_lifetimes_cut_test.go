package fsservice

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Launch 2 resolved a slot in journal 1 and went on in journal 2. The first
// checkpoint after that lists the slot. Every later one has it before its
// slots, and journal 1 still ends in the same result. So the refusal is not
// a rare one: it lasts until a further lifetime reports journal 1. This pins
// the choice that e498ef13 made (fail closed); lift it before a daemon lets
// a successor adopt a slot.
func TestReviewHb5AdoptedSlotRefusesLaterCuts(t *testing.T) {
	adopted := lifetimeRef(3, 2, 1, 8, kindResult)
	first := reviewHb5Slot(1, lifetimeRef(3, 1, 1, 4, kindPart))
	first.Choice, first.Result = lifetimeRef(3, 1, 1, 5, kindChoice), &adopted
	own := func(serial, seq uint64) record.SlotMapping {
		result := lifetimeRef(3, 2, 2, seq+2, kindResult)
		s := reviewHb5Slot(serial, lifetimeRef(3, 2, 2, seq, kindPart))
		s.Choice, s.Result = lifetimeRef(3, 2, 2, seq+1, kindChoice), &result
		return s
	}
	for name, tc := range map[string]struct {
		last  record.NormalRef // of journal 1
		slots []record.SlotMapping
		next  record.NormalRef
		cut   bool
	}{
		"the slot is listed":         {adopted, []record.SlotMapping{first, own(2, 1)}, lifetimeRef(3, 2, 2, 4, kindPart), true},
		"the next checkpoint":        {adopted, []record.SlotMapping{own(2, 1)}, lifetimeRef(3, 2, 2, 4, kindPart), false},
		"a third lifetime reported":  {lifetimeRef(3, 3, 1, 9, kindReport), []record.SlotMapping{own(2, 1)}, lifetimeRef(3, 3, 3, 1, kindPart), true},
		"no slot of the node listed": {adopted, nil, lifetimeRef(3, 2, 2, 4, kindPart), false},
	} {
		t.Run(name, func(t *testing.T) {
			m := lifetimeCut(tc.last, lifetimeRef(3, 2, 2, 3, kindResult))
			m.Slots = tc.slots
			pos, err := cutPositions(m)
			if !tc.cut {
				if !errors.Is(err, fsapi.Unsupported) {
					t.Fatal("the documented refusal is gone:", err)
				}
				return
			}
			if err != nil || !pos.take(tc.next) {
				t.Fatal("a real history is refused:", err)
			}
		})
	}
}

// What the cut cannot tell. A replica's journal often ends in a frontier,
// which belongs to no slot. Launch 1 may then be older than the slots of
// launch 2, or a new lifetime that has no slot yet. Whichever publishes first
// is taken, and ends the other.
func TestReviewHb5FrontierLeavesTheOrderOpen(t *testing.T) {
	m := lifetimeCut(lifetimeRef(3, 1, 1, 6, kindFrontier), lifetimeRef(3, 2, 2, 5, kindResult))
	m.Slots = []record.SlotMapping{reviewHb5Slot(20, lifetimeRef(3, 2, 2, 3, kindPart))}
	one, two := lifetimeRef(3, 1, 1, 7, kindPart), lifetimeRef(3, 2, 2, 6, kindPart)
	for _, order := range [][2]record.NormalRef{{one, two}, {two, one}} {
		pos, err := cutPositions(m)
		if err != nil || !pos.take(order[0]) || pos.take(order[1]) {
			t.Fatal("wanted the first one alone", order[0].Creator, err)
		}
	}
}

// B's receipts stand in RAM, so no source of the cut has their stream, and
// the replay knows no earlier end of it. Within the suffix they keep the
// rule: one stream, rising positions, and no frame of B's origin in it.
func TestReviewHb5ReceiptsStayApart(t *testing.T) {
	const receipt = record.NormalAcceptanceKind
	for name, tc := range map[string]struct {
		next []record.NormalRef
		want int
	}{
		"position twice":            {[]record.NormalRef{lifetimeRef(2, 1, 8, 5, receipt), lifetimeRef(2, 1, 8, 5, receipt)}, 1},
		"origin in the receipts":    {[]record.NormalRef{lifetimeRef(2, 1, 8, 1, receipt), lifetimeRef(2, 1, 8, 2, kindPart)}, 1},
		"receipts of another B":     {[]record.NormalRef{lifetimeRef(2, 1, 8, 1, receipt), lifetimeRef(2, 2, 8, 2, receipt)}, 1},
		"an ended B gives receipts": {[]record.NormalRef{lifetimeRef(2, 2, 2, 1, kindPart), lifetimeRef(2, 1, 8, 1, receipt)}, 1},
	} {
		pos, err := cutPositions(lifetimeCut(lifetimeRef(2, 1, 1, 4, kindFrontier)))
		if err != nil {
			t.Fatal(err)
		}
		got := 0
		for got < len(tc.next) && pos.take(tc.next[got]) {
			got++
		}
		if got != tc.want {
			t.Errorf("%s: took %d frames, want %d", name, got, tc.want)
		}
	}
}
