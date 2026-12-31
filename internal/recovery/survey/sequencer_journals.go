package survey

import (
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// ErrJournals: the word that the copies have all of the sequencer's journals is not so. Either a disk was set back, the sequencer's too,
// or no launch wrote it.
var ErrJournals = fmt.Errorf("%w: the word that all of the old sequencer's journals are here", ErrInput)

// Journals gives the ends of the journals of a's sequencer if the node of its partner says that it has every frame of them
// (record.SequencerJournals; docs/spec/Transactions/19-the-disk-of-the-lost-node.md), nil if it says nothing. journals have to have each
// end, and nothing of that launch behind one or in another journal. Of two such words the one with more counts: the other one came from an
// older state of that disk.
func Journals(a record.NormalAuthority, journals []Journal) (ends []record.NormalRef, err error) {
	c, err := scopeOf(a)
	if err != nil {
		return nil, err
	}
	for _, j := range journals {
		if !c.journal(j.Stream) || j.Stream.Origin != a.OwnerPartner.Node {
			continue
		}
		for _, raw := range j.Frames {
			at, err := record.PlaceOf(raw)
			if err != nil {
				return nil, err
			}
			if at.Kind != record.NormalSequencerJournalsKind {
				continue
			}
			r, err := record.DecodeNormal(raw)
			if err != nil {
				return nil, err
			}
			p := r.Payload.(record.SequencerJournals)
			switch {
			case p.Authority != c.hash || p.Ends[0].Creator != a.Sequencer:
				return nil, fmt.Errorf("%w: frame %d is about another launch or authority", ErrJournals, at.Sequence)
			case EndsCover(p.Ends, ends):
				ends = p.Ends
			case !EndsCover(ends, p.Ends):
				return nil, fmt.Errorf("%w: frame %d has other ends than another one", ErrJournals, at.Sequence)
			}
		}
	}
	if ends == nil {
		return nil, nil
	}
	return ends, c.holdEnds(a, ends, journals)
}

// EndsCover is whether every journal in less is in ends, and goes at least as far there.
func EndsCover(ends, less []record.NormalRef) bool {
	return !slices.ContainsFunc(less, func(l record.NormalRef) bool {
		return !slices.ContainsFunc(ends, func(e record.NormalRef) bool {
			return e.Stream == l.Stream && (e.Sequence > l.Sequence || e == l)
		})
	})
}

func (c scope) holdEnds(a record.NormalAuthority, ends []record.NormalRef, journals []Journal) error {
	for _, e := range ends {
		if !c.journal(e.Stream) || !slices.ContainsFunc(journals, func(j Journal) bool { return j.Has(e) }) {
			return fmt.Errorf("%w: no copy has frame %d, the last one of journal %s", ErrJournals, e.Sequence, e.Stream.Journal)
		}
	}
	for _, j := range journals {
		if !c.journal(j.Stream) || j.Stream.Origin != a.Sequencer.Node {
			continue
		}
		last, err := j.Last()
		if err != nil {
			return err
		}
		if last == nil || last.Creator != a.Sequencer {
			continue // of another launch, which never was the sequencer
		}
		if at := slices.IndexFunc(ends, func(e record.NormalRef) bool { return e.Stream == j.Stream }); at < 0 || last.Sequence > ends[at].Sequence {
			return behindTheEnd(j.Stream, last.Sequence)
		}
	}
	return nil
}

func behindTheEnd(s record.OriginStream, through uint64) error {
	return fmt.Errorf("%w: something says that journal %s had frame %d, and the disk of its node did not have it any more: it was set back", ErrJournals, s.Journal, through)
}

// within holds the word of Journals against all that the two reports say of these journals. Only behind S2 both are here.
func (b Both) within(a record.NormalAuthority) error {
	ends, err := Journals(a, b.Disks[0].Journals)
	if err != nil || ends == nil {
		return err
	}
	for _, r := range b.Reports {
		if err := noneBehind(a, ends, r.Disk.Statements); err != nil {
			return err
		}
	}
	return nil
}

func noneBehind(a record.NormalAuthority, ends []record.NormalRef, says []selection.Statement) error {
	for _, s := range says {
		at := slices.IndexFunc(ends, func(e record.NormalRef) bool { return e.Stream == s.Stream })
		// A frame that the sequencer sends before its disk has it is named without a number (memoryKind).
		if at >= 0 && s.Through > ends[at].Sequence || at < 0 && s.Through > 0 && s.Frame != nil && s.Frame.Creator == a.Sequencer {
			return behindTheEnd(s.Stream, s.Through)
		}
	}
	return nil
}

// JournalsFit holds ends, which are to become that word, against all that the disk d of the partner's node says, as within does behind S2.
// So a file from a disk that was set back is refused before anything of it is kept. d needs its Reporter, Journals and Statements.
func JournalsFit(a record.NormalAuthority, ends []record.NormalRef, d Disk) error {
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return err
	}
	d.Lifetimes = []record.Launch{d.Reporter}
	wrote := func(l record.Launch) {
		if !slices.Contains(d.Lifetimes, l) {
			d.Lifetimes = append(d.Lifetimes, l)
		}
	}
	for _, j := range d.Journals {
		if j.Stream.Origin != d.Reporter.Node {
			continue
		}
		for _, raw := range j.Frames {
			ref, err := record.NormalReference(raw)
			if err != nil {
				return err
			}
			wrote(ref.Creator)
		}
		for _, l := range j.Left { // a launch can have written its report alone
			wrote(l.Ref.Creator)
		}
	}
	s, err := sealerOf(a, record.TransitionPromise{PredecessorAuthority: hash}, d)
	if err != nil {
		return err
	}
	readFor(d.Journals, s)
	if s.unknown != nil {
		return s.unknown
	}
	if s.out.Disk.Unread != "" {
		return errors.New(s.out.Disk.Unread)
	}
	return noneBehind(a, ends, s.statements)
}
