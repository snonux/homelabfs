package fsservice

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// Launch 2 resolved a slot in journal 1 and went on in journal 2. The first
// checkpoint after that lists the slot. Every later one has it before its
// slots, and journal 1 still ends in the same result.
//
// This test was written to pin the refusal of those later checkpoints, which
// e498ef13 chose since a manifest does not say whose journal 1 is. It is
// turned round on purpose: the retired claims of the checkpoint name the launch
// of each grant, so now they are accepted, and refused only without the claims.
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
		cut   bool // also without the claims
	}{
		"the slot is listed":         {adopted, []record.SlotMapping{first, own(2, 1)}, lifetimeRef(3, 2, 2, 4, kindPart), true},
		"the next checkpoint":        {adopted, []record.SlotMapping{own(2, 1)}, lifetimeRef(3, 2, 2, 4, kindPart), false},
		"a third lifetime reported":  {lifetimeRef(3, 3, 1, 9, kindReport), []record.SlotMapping{own(2, 1)}, lifetimeRef(3, 3, 3, 1, kindPart), true},
		"no slot of the node listed": {adopted, nil, lifetimeRef(3, 2, 2, 4, kindPart), false},
	} {
		t.Run(name, func(t *testing.T) {
			m := lifetimeCut(tc.last, lifetimeRef(3, 2, 2, 3, kindResult))
			m.Slots = tc.slots
			if _, err := cutPositions(m, nil); tc.cut != (err == nil) || err != nil && !errors.Is(err, fsapi.Unsupported) {
				t.Fatal("without the claims:", err)
			}
			pos, err := cutPositions(m, adoptedClaims)
			if err != nil || !pos.take(tc.next) {
				t.Fatal("a real history is refused:", err)
			}
			ended := []record.NormalRef{lifetimeRef(3, 1, 1, 20, kindPart), lifetimeRef(3, 2, 5, 1, kindPart)}
			if tc.last.Kind == kindResult { // a report asks for no claim, and does not name launch 1 here
				ended = append(ended, lifetimeRef(3, 1, 4, 1, kindPart))
			}
			for _, ref := range ended {
				if pos.take(ref) {
					t.Fatal("taken from a launch that ended, or in a second journal:", ref)
				}
			}
		})
	}
	failed := errors.New("unreadable claim artifact")
	m := lifetimeCut(adopted)
	if _, err := cutPositions(m, func(func(logicalview.Claim) error) error { return failed }); !errors.Is(err, failed) {
		t.Fatal("went on without the claims:", err)
	}
}

// adoptedClaims are those of slot 1, which A granted to launch 1 in journal 1,
// and of slots 2 and 3 of launch 2 in journal 2.
func adoptedClaims(visit func(logicalview.Claim) error) error {
	for _, launch := range []byte{1, 2, 2} {
		ref := lifetimeRef(3, launch, launch, 1, kindPart)
		if err := visit(logicalview.Claim{Stage: logicalview.Stage{Origin: ref.Stream, OriginLaunch: ref.Creator}}); err != nil {
			return err
		}
	}
	return nil
}

// A successor finishes a slot in the suffix. Its predecessor has ended with
// that, and its own writes go on in its own journal, or behind its frames in
// the old one. Without finish it may not write there at all.
func TestReplicaLifetimesFinish(t *testing.T) {
	at := func() positions {
		pos, err := cutPositions(lifetimeCut(lifetimeRef(3, 1, 1, 4, kindResult)), nil)
		if err != nil || !pos.take(lifetimeRef(3, 1, 1, 5, kindPart)) {
			t.Fatal(err)
		}
		return pos
	}
	if at().take(lifetimeRef(3, 2, 1, 7, kindResult)) || at().finish(lifetimeRef(3, 2, 1, 5, kindResult)) {
		t.Fatal("another writer without finish, or finish at a used position")
	}
	for name, tc := range map[string]struct {
		next record.NormalRef
		want bool
	}{
		"own journal":           {lifetimeRef(3, 2, 2, 1, kindPart), true},
		"same journal":          {lifetimeRef(3, 2, 1, 8, kindPart), true},
		"position of the end":   {lifetimeRef(3, 2, 1, 7, kindPart), false},
		"predecessor":           {lifetimeRef(3, 1, 1, 8, kindPart), false},
		"predecessor elsewhere": {lifetimeRef(3, 1, 3, 1, kindPart), false},
		"a third launch":        {lifetimeRef(3, 3, 3, 1, kindPart), true},
	} {
		pos := at()
		if !pos.finish(lifetimeRef(3, 2, 1, 7, kindResult)) {
			t.Fatal("a successor may not finish the slot")
		}
		if pos.take(tc.next) != tc.want {
			t.Errorf("%s: want %v", name, tc.want)
		}
	}
	pos := at()
	if !pos.take(lifetimeRef(3, 2, 2, 1, kindPart)) || !pos.take(lifetimeRef(3, 3, 3, 1, kindPart)) || pos.finish(lifetimeRef(3, 2, 1, 7, kindResult)) {
		t.Fatal("a launch that ended finishes a slot")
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
		pos, err := cutPositions(m, nil)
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
		pos, err := cutPositions(lifetimeCut(lifetimeRef(2, 1, 1, 4, kindFrontier)), nil)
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
