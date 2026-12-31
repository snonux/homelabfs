package survey

import (
	"bytes"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// ErrKept: the records of what the partner kept do not belong together. No launch writes such ones.
var ErrKept = fmt.Errorf("%w: what the owner partner kept in memory", ErrInput)

// KeptWord says if all is there that the partner accepted of the sequencer's own work: as a set, which has so many frames, or in the copies
// of the sequencer's journals (Journals).
type KeptWord struct {
	Whole  bool
	Frames int
}

// KeptWordOf is that of journals.
func KeptWordOf(a record.NormalAuthority, journals []Journal) (KeptWord, error) {
	frames, whole, err := OwnWork(a, journals)
	return KeptWord{whole, len(frames)}, err
}

// OwnWork is the set of Kept, or none and whole if the copies have it all. Both are read in any case, as one that does not fit is a
// contradiction.
func OwnWork(a record.NormalAuthority, journals []Journal) (frames [][]byte, whole bool, err error) {
	ends, err := Journals(a, journals)
	if err == nil {
		frames, whole, err = Kept(a, journals)
	}
	if err != nil {
		return nil, false, err
	}
	return frames, whole || ends != nil, nil
}

// Kept is what the partner of a had in memory of the sequencer's own work when it ended, from its own journal in journals
// (record.PartnerKept). whole is false if the last record of it is not there, and then frames is nil: nobody can count on
// what is missing. A whole set can have no frame. Only the launch that a names wrote one.
func Kept(a record.NormalAuthority, journals []Journal) (frames [][]byte, whole bool, err error) {
	c, err := scopeOf(a)
	if err != nil {
		return nil, false, err
	}
	var first *record.PartnerKept
	for _, j := range journals {
		if !c.journal(j.Stream) || j.Stream.Origin != a.OwnerPartner.Node {
			continue
		}
		for _, raw := range j.Frames {
			ref, err := record.NormalReference(raw)
			if err != nil {
				return nil, false, err
			}
			if ref.Kind != record.NormalPartnerKeptKind {
				continue
			}
			r, err := record.DecodeNormal(raw)
			if err != nil {
				return nil, false, err
			}
			p := r.Payload.(record.PartnerKept)
			switch {
			case ref.Creator != a.OwnerPartner || p.Authority != c.hash:
				return nil, false, fmt.Errorf("%w: frame %d is of another launch or authority", ErrKept, ref.Sequence)
			case whole:
				return nil, false, fmt.Errorf("%w: frame %d is behind the last one", ErrKept, ref.Sequence)
			case first == nil:
				first = &p
			case p.Set != first.Set || p.Of != first.Of:
				return nil, false, fmt.Errorf("%w: frame %d is of another set", ErrKept, ref.Sequence)
			}
			if uint64(p.Place) != uint64(len(frames))+1 {
				return nil, false, fmt.Errorf("%w: frame %d has place %d behind place %d", ErrKept, ref.Sequence, p.Place, len(frames))
			}
			if whole = p.Closes(); !whole {
				frames = append(frames, bytes.Clone(p.Frame))
			}
		}
	}
	if !whole {
		return nil, false, nil
	}
	if record.PartnerSet(c.hash, frames) != first.Set {
		return nil, false, fmt.Errorf("%w: other frames than the set names", ErrKept)
	}
	return frames, true, nil
}
