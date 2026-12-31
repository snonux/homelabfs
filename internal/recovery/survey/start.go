package survey

import (
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// A survey behind an agreed start of the authority (docs/spec/Transactions/16-the-takeover-of-a-daemon.md, item 6). Each node may have
// trimmed its journals below such a start, each at another place, and what lies there is in the start. So both nodes leave out what
// lies below the cuts of the same start, whether they still have it or not. The frame at a cut stays at every trim.

// Start is the place of that start.
type Start struct {
	Serial  uint64
	Digest  record.Hash
	Sources []record.SourceCut
}

// at is the last frame of stream that s covers, nil for none.
func (s *Start) at(stream record.OriginStream) *record.NormalRef {
	if s == nil {
		return nil
	}
	if i := slices.IndexFunc(s.Sources, func(c record.SourceCut) bool { return c.Stream == stream }); i >= 0 {
		return s.Sources[i].Last
	}
	return nil
}

// Covers is whether ref lies below s, where a disk may have nothing any more, or is the frame at its cut, which each disk still has. Another
// frame at the cut is not covered. No start covers nothing.
func (s *Start) Covers(ref record.NormalRef) bool {
	last := s.at(ref.Stream)
	return last != nil && (ref.Sequence < last.Sequence || ref == *last)
}

// behindAll is behind for all journals of the authority. A node without one of those that s cuts has a new disk: whoever proved s had them.
func (s *Start) behindAll(all []Journal) (out []Journal, err error) {
	for _, j := range all {
		if j, err = s.behind(j); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	for _, c := range s.Sources {
		if c.Last != nil && !slices.ContainsFunc(all, func(j Journal) bool { return j.Stream == c.Stream }) {
			return nil, fmt.Errorf("%w: journal %s of node %s, which the agreed start at slot %d cuts, is not here", ErrPair, c.Stream.Journal, c.Stream.Origin, s.Serial)
		}
	}
	return out, nil
}

// behind is j from the frame at the cut on. A journal without that frame was set back, or was trimmed for a later start.
func (s *Start) behind(j Journal) (Journal, error) {
	last := s.at(j.Stream)
	if last == nil {
		return j, wholeFrom(j)
	}
	out, found := Journal{Stream: j.Stream}, false
	for i, raw := range j.Frames {
		at, err := record.PlaceOf(raw)
		if err != nil {
			return j, err
		}
		if at.Sequence < last.Sequence {
			continue
		}
		if at.Sequence == last.Sequence {
			if found = at.Ref(raw) == *last; !found {
				return j, fmt.Errorf("%w: frame %d of journal %s is another one than in the agreed start at slot %d", ErrBroken, last.Sequence, j.Stream.Journal, s.Serial)
			}
		}
		out.Frames = j.Frames[i:]
		break
	}
	for _, l := range j.Left { // names of what a recovery wrote; no start ends at one, or it would be work
		if l.Ref.Sequence > last.Sequence {
			out.Left = append(out.Left, l)
		}
	}
	if !found {
		return j, fmt.Errorf("%w: journal %s does not have frame %d, where the agreed start at slot %d cuts it", ErrPair, j.Stream.Journal, last.Sequence, s.Serial)
	}
	return out, nil
}

// wholeFrom refuses a journal that was trimmed, and of which no start says what is gone.
func wholeFrom(j Journal) error {
	all := j.inOrder()
	if len(all) == 0 {
		return nil
	}
	first := uint64(0)
	if all[0].left != nil {
		first = all[0].left.Ref.Sequence
	} else if at, err := record.PlaceOf(all[0].raw); err != nil {
		return err
	} else {
		first = at.Sequence
	}
	if first != 1 {
		return fmt.Errorf("%w: journal %s begins at frame %d, and no agreed start covers what was before it", ErrPair, j.Stream.Journal, first)
	}
	return nil
}

// restores gives the records of now, which was sealed of the journals behind s, what the report was, sealed when they were longer, says
// of the frames that are left out since. Whatever else differs stays so, and then the two are not the same.
func (s *Start) restores(was, now []record.OriginCloseReport, frontiers []record.NormalFrontier) {
	if s == nil {
		return
	}
	for i := range now {
		at := slices.IndexFunc(was, func(r record.OriginCloseReport) bool { return r.Origin == now[i].Origin })
		if at < 0 {
			continue
		}
		old, r := was[at], &now[i]
		if old.State == 3 && r.State == 2 { // all that this launch wrote lies below
			r.State, r.Frontiers = 3, frontiers
		}
		if r.IssuedThrough < old.IssuedThrough && old.IssuedThrough <= s.Serial {
			r.IssuedThrough = old.IssuedThrough
		}
		for _, ref := range old.Unresolved {
			if s.Covers(ref) && !slices.Contains(r.Unresolved, ref) {
				r.Unresolved = append(r.Unresolved, ref)
			}
		}
	}
}

// ErrStarts: two nodes agreed on two starts at one slot. One of their disks is not of this history.
var ErrStarts = errors.New("survey: the two nodes know of different agreed starts at one slot")

// Later is the later one of what the two nodes say, nil if neither has one. Each trims below the one that it knows, and the partner
// forgets only below its own, so above the later one both have everything. Whoever agreed on it knew that every node keeps it.
func Later(x, y *record.AgreedStart) (*record.AgreedStart, error) {
	switch {
	case x == nil || y != nil && y.Serial > x.Serial:
		return y, nil
	case y != nil && y.Serial == x.Serial && y.Digest != x.Digest:
		return nil, fmt.Errorf("%w: slot %d, %x and %x", ErrStarts, x.Serial, x.Digest[:4], y.Digest[:4])
	}
	return x, nil
}
