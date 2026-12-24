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
