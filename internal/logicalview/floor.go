package logicalview

import (
	"context"
	"fmt"
	"math"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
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
	s.crowded = false // who finds no room again says so
	s.pass, s.told = s.pass || s.told, false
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
	if l.tops != nil {
		return math.MaxUint64 // rows do not count them, and an ID below a top is known without an entry
	}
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

// ErrReceipts is the NoSpace of a change that would fit if a retirement took the receipts out of the files.
var ErrReceipts = fmt.Errorf("logicalview: the receipts of earlier changes take the room: %w", fsapi.NoSpace)

// fitsWithoutReceipts reports whether the files behind operations have room once no receipt of the changes so far is left.
func (s *Store) fitsWithoutReceipts(ctx context.Context, operations []storage.Operation) bool {
	if s.config.Limits.Ledger == 0 {
		return false // no retirement takes a receipt out
	}
	taken, _ := s.receipts()
	if taken == 0 {
		return false
	}
	floors := map[fsapi.UUID]uint64{}
	for volume, image := range s.selected.images {
		floors[volume] = image.Image.Position.Sequence
	}
	_, err := s.projectAbove(ctx, operations, floors)
	return err == nil
}

// receipts are about the bytes that the receipts of the files take, and of those the ones that the next change leaves out.
func (s *Store) receipts() (taken, given int64) {
	for volume, image := range s.selected.images {
		for _, r := range image.Image.Receipts {
			if r.Sequence > s.floors[volume] {
				taken += receiptBytes
			} else {
				given += receiptBytes
			}
		}
	}
	return taken, given
}

// receiptsFill reports that a transaction has little room now, and more once a retirement took the receipts out. It has its answer for
// good under its number, so it is better not begun, also where that may still not be enough: without receipts it learns so.
// It waits for one retirement only: beside a client that writes on there are always some receipts.
func (s *Store) receiptsFill() bool {
	if s.config.Limits.Ledger == 0 || s.pass {
		return false
	}
	taken, given := s.receipts()
	free, wants := s.config.Limits.MaxSnapshotBytes-s.selected.bytes+given, min(transactionBytes, s.config.Limits.MaxSnapshotBytes/8)
	return free < wants && taken > 0
}

// transactionBytes is more than the names and receipts of a rename or a link take.
const transactionBytes int64 = 4 << 10
