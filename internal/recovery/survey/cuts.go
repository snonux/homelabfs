package survey

import (
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// A cut end of an own journal (task ad5, T15; docs/spec/Takeover/13-building-the-messages.md, "An end that was never written").
// Its append never returned, so nobody was told of it, as long as the disk keeps what it synced. The report names it, and the journal
// ends before it. A word on either disk that the journal was longer denies that: on the disk of the reporter it makes
// the report UNKNOWN (CutNamed), and on the other one it is a contradiction, as for each journal that ends too early (selection).

// CutNamed says which of cuts a word of the disk of r denies, empty if none does. Behind S2 the frames of the other node are on that disk
// too; what they say is for the decision.
func (r Report) CutNamed(cuts []record.TornTail) string {
	for _, c := range cuts {
		for _, s := range r.Disk.Statements {
			if s.Stream == c.Stream && s.Through >= c.Sequence {
				return CutDenied(c, s.Through)
			}
		}
	}
	return ""
}

// CutDenied is the mark for a cut end that is denied by a word up to frame through. A frame that its creator may have sent from
// memory is no such word (memoryKind), whether a cut one is left of it or none.
func CutDenied(c record.TornTail, through uint64) string {
	return fmt.Sprintf("the last write to journal %s was cut off at frame %d, and this disk has a word that the journal had frame %d", c.Stream.Journal, c.Sequence, through)
}

// LongestNamed gives the reader of single frames that says how far one of a journal of a says that the journal stream was durable,
// 0 for no word of it.
func LongestNamed(a record.NormalAuthority) (func(raw []byte, stream record.OriginStream) (uint64, error), error) {
	c, err := scopeOf(a)
	if err != nil {
		return nil, err
	}
	return func(raw []byte, stream record.OriginStream) (through uint64, err error) {
		s := &sealer{sayings: sayings{scope: c}, lifetimes: map[record.Launch]*lifetime{}}
		s.out.slots = map[record.NormalRef]record.NormalGrant{}
		f, err := record.DecodeNamed(raw)
		if err == nil {
			err = errors.Join(s.place(f.Ref.Stream, f.Ref, false), s.payload(f, false), s.unknown)
		}
		for _, x := range s.statements {
			if x.Stream == stream {
				through = max(through, x.Through)
			}
		}
		return through, err
	}, nil
}

// cutsFollow wants each cut end directly behind the last frame of its own journal. One that is the first frame has none before it, and a
// journal without a frame is not among the ends of every node.
func (s *sealer) cutsFollow() error {
	for _, c := range s.disk.Cuts {
		at := slices.IndexFunc(s.out.Disk.Ends, func(e selection.End) bool { return e.Stream == c.Stream })
		through := uint64(0)
		if at >= 0 {
			through = s.out.Disk.Ends[at].Through
		}
		if through+1 != c.Sequence {
			return fmt.Errorf("the cut frame %d of journal %s does not follow the last one that is there", c.Sequence, c.Stream.Journal)
		}
	}
	return nil
}

// Cuts are the cut ends that the set names.
func (s Set) Cuts() []record.TornTail { return s.Records[len(s.Records)-1].Cuts }

// checkCuts holds them against all records, as that of a launch without a frame has no frontier.
func (s Set) checkCuts() error {
	for i, r := range s.Records {
		if len(r.Cuts) > 0 && i < len(s.Records)-1 {
			return fmt.Errorf("%w: frame %d has cut ends, which only the last one may have", ErrSet, i+1)
		}
	}
	for _, c := range s.Cuts() {
		if c.Stream == s.Stream { // a report goes behind the last frame of its journal, and there the cut one would be
			return fmt.Errorf("%w: it has a cut end in the journal that it is in", ErrSet)
		}
		if through, _ := s.Through(c.Stream); through+1 != c.Sequence {
			return fmt.Errorf("%w: it has journal %s up to frame %d, and a cut end at frame %d", ErrSet, c.Stream.Journal, through, c.Sequence)
		}
	}
	return nil
}
