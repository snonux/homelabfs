package logicalview

import (
	"cmp"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/storage"
)

// Retirable returns what a retirement through cut is about: the claims of the slots up to
// cut, in their order, and the files of the version at cut. ok is false if the view does
// not keep that version, or has an open claim among them: then nothing can go through cut.
//
// Both are shared with the view and must not be modified. A published claim and a version
// never change, so the caller may compare them without the view's lock; only a retirement
// takes them away.
func (s *Store) Retirable(cut record.SelectedRef) (claims []Claim, files []storage.Snapshot, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, nil, false
	}
	i := slices.IndexFunc(s.versions, func(v *version) bool { return sameCut(v.cut, &cut) })
	if i < 0 {
		return nil, nil, false
	}
	for _, c := range s.claims {
		if c.Stage.Slot.Serial > cut.Slot.Serial {
			continue
		}
		if c.Evidence == nil {
			return nil, nil, false
		}
		claims = append(claims, c)
	}
	for _, image := range s.versions[i].images {
		files = append(files, image)
	}
	slices.SortFunc(claims, func(a, b Claim) int { return cmp.Compare(a.Stage.Slot.Serial, b.Stage.Slot.Serial) })
	slices.SortFunc(files, func(a, b storage.Snapshot) int { return compareID(a.Image.Volume, b.Image.Volume) })
	return claims, files, true
}

// NewestAt is the cut of the version that the view had at the slot serial: the newest one that it
// keeps up to there. The slots between the two changed no file. ok is false if it keeps none, or
// only the baseline, or gave that version up: an older one can still be pinned.
func (s *Store) NewestAt(serial uint64) (cut record.SelectedRef, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range s.versions {
		if v.cut != nil && v.cut.Slot.Serial <= serial && (!ok || v.cut.Slot.Serial > cut.Slot.Serial) {
			cut, ok = *cloneCut(v.cut), true
		}
	}
	if d := s.frontiers.Durable; ok && d != nil && cut.Slot.Serial < d.Slot.Serial {
		return record.SelectedRef{}, false
	}
	return cut, ok
}

// Selected is the cut from which the next stage descends (Descender), or nil before the first one.
func (s *Store) Selected() *record.SelectedRef {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.selected == nil { // closed
		return nil
	}
	return cloneCut(s.selected.cut)
}

// Open reports a staged claim of a slot up to serial that is not selected yet: the view may still show it.
func (s *Store) Open(serial uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.pending
	return p != nil && p.next.cut == nil && p.claim.Stage.Slot.Serial <= serial
}

// receiptBytes is about what a receipt takes of Limits.MaxSnapshotBytes.
const receiptBytes = 150

// HalfFull reports that half of the claims or of the versions are taken, or of the bytes that the files leave: it is
// time to retire some. The receipts take those bytes, and only a retirement gives them back (floor.go).
func (s *Store) HalfFull() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	if 2*len(s.claims) >= s.config.Limits.Claims || 2*len(s.versions) > s.config.Limits.Versions {
		return true
	}
	var taken, given int64 // given: a retirement took their claims out, and the next change leaves them out
	for volume, image := range s.selected.images {
		for _, r := range image.Image.Receipts {
			if r.Sequence > s.floors[volume] {
				taken += receiptBytes
			} else {
				given += receiptBytes
			}
		}
	}
	return taken > 0 && taken >= s.config.Limits.MaxSnapshotBytes-s.selected.bytes+given
}
