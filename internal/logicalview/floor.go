package logicalview

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// The receipt floor (task 9d5, slice 6c6; docs/design/Core-client-receipts.md). An image has
// a receipt for each mutation, and they count in MaxSnapshotBytes. What a retirement took
// out of the view is in a checkpoint, and its IDs stay in the permanent ledger, which Stage
// asks before it looks at an image. So the next candidate leaves those receipts out. A
// version that exists never changes, for others compare it with the checkpoint's.

// raiseFloors moves the floors up to the files of v, through which a retirement just went.
// Without a permanent ledger, or if a claim up to there is still in the view, they stay.
func (s *Store) raiseFloors(v *version) {
	if s.config.Limits.Ledger == 0 || v.cut == nil {
		return
	}
	for _, c := range s.claims {
		if c.Stage.Slot.Serial <= v.cut.Slot.Serial {
			return
		}
	}
	for volume, image := range v.images {
		s.raiseFloor(volume, image.Image.Position.Sequence)
	}
}

func (s *Store) raiseFloor(volume fsapi.UUID, floor uint64) {
	if s.floors == nil {
		s.floors = map[fsapi.UUID]uint64{}
	}
	s.floors[volume] = max(s.floors[volume], floor)
}

// ForgetReceipts lets the next candidate leave out every receipt of volume up to floor. It
// is for a view that was just restored from a checkpoint, which holds all of that. The view
// must have no claim, and its ledger an ID for each receipt.
func (s *Store) ForgetReceipts(volume fsapi.UUID, floor uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.replayed || s.pending != nil || len(s.claims) > 0 || s.config.Limits.Ledger == 0 {
		return fmt.Errorf("%w: a view that may not forget receipts", fsapi.Stale)
	}
	image, ok := s.selected.images[volume]
	if !ok || floor > image.Image.Position.Sequence || floor > s.ledger.retired() {
		return fmt.Errorf("%w: a receipt floor of %d", fsapi.Stale, floor)
	}
	s.raiseFloor(volume, floor)
	return nil
}

func floorsOf(v *version) map[fsapi.UUID]uint64 {
	floors := make(map[fsapi.UUID]uint64, len(v.images))
	for volume, image := range v.images {
		floors[volume] = image.Image.ReceiptFloor
	}
	return floors
}

// retired is the number of retired IDs. An ID stands for at most one receipt in a volume.
func (l *ledger) retired() (n uint64) {
	for _, id := range l.ids {
		if id.State == 3 {
			n++
		}
	}
	return n
}

// coversFloors wants a permanent ledger with an ID for each receipt that versions left out.
func (l *ledger) coversFloors(versions []*version, limits Limits) error {
	retired := l.retired()
	for _, v := range versions {
		for _, image := range v.images {
			if floor := image.Image.ReceiptFloor; floor > 0 && (limits.Ledger == 0 || floor > retired) {
				return fmt.Errorf("%w: files with a receipt floor of %d, and %d retired operations", fsapi.Stale, floor, retired)
			}
		}
	}
	return nil
}
