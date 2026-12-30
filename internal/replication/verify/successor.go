package verify

import (
	"errors"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// Journals are Frames whose streams can also be read on from a frame.
type Journals interface {
	Frames
	// After returns the first frame behind ref in ref's stream that match
	// accepts. false means that this node holds none now, not that there is
	// none. A ref at position 0 stands before the first frame that is held.
	After(ref record.NormalRef, match func(record.NormalRecord) bool) ([]byte, bool)
}

// restartable says that a launch of node may have a successor under this
// authority. It names the launches of A and B itself (recovery.ScopeOf).
func (v *Verifier) restartable(node record.UUID) bool {
	return v.journals != nil && node != v.authority.Sequencer.Node && node != v.authority.OwnerPartner.Node
}

// finishes says that ref may be a successor's word for a slot that was granted to
// another launch of its node. Then checkSuccessor must prove it.
func (v *Verifier) finishes(g logicalview.Stage, ref record.NormalRef) bool {
	return ref.Creator != g.OriginLaunch && ref.Creator.Node == g.OriginLaunch.Node && v.restartable(ref.Creator.Node)
}

// ends is the launch that wrote the result in e, if that may be a successor's.
// selection must then prove it by checkEnd. Otherwise it is the grant's.
func (v *Verifier) ends(g logicalview.Stage, e logicalview.Evidence) record.Launch {
	if ref, err := record.NormalReference(e.Result); err == nil && v.finishes(g, ref) {
		return ref.Creator
	}
	return g.OriginLaunch
}

// checkEnd is checkSuccessor for the result in e.
func (v *Verifier) checkEnd(g logicalview.Stage, e logicalview.Evidence, f *facts) error {
	ref, err := record.NormalReference(e.Result)
	if err != nil {
		return reject(fsapi.Invalid, "result bytes do not decode")
	}
	for _, accepted := range e.Acceptances {
		var a record.MemoryAcceptance
		if f.decode(accepted, &a) == nil && a.Phase == phaseResult && a.Target == ref {
			_, err := v.checkSuccessor(g, f, ref, accepted)
			return err
		}
	}
	return reject(fsapi.Unavailable, "missing RESULT_ACCEPT for the result of a successor")
}

// checkSuccessor proves that the launch which wrote work, the DECLINE or the
// result of this slot, is the successor of the launch that the grant names, by
// A's LifetimeSeal (docs/spec/Takeover/02-r17-streams-reconciliation.md).
//
// receipt is A's receipt for work. It is the first frame of A that rests
// on the successor in this slot, so the seal must lie before it, and behind the
// grant. The certificate is no such bound: A may have selected the old COMMIT
// before the launch ended. A's stream must be held without a gap from the
// grant to the receipt, for only that shows that no other launch came between.
// It returns the seal.
func (v *Verifier) checkSuccessor(g logicalview.Stage, f *facts, work, receipt record.NormalRef) (record.NormalRef, error) {
	l, err := v.succession(f.lookup, f.selection.Grant, receipt, g.OriginLaunch, work.Creator, g.Origin)
	if err != nil {
		return l.seal, err
	}
	declined, s := f.selection.Choice.Creator == work.Creator, l.s
	// Unresolved are the grants that Old staged and did not choose. Only of
	// those may a successor decline one, and only the others have a choice of Old.
	if s.IssuedThrough < g.Slot.Serial || !slices.Contains(s.Grants, f.selection.Grant) || slices.Contains(s.Unresolved, f.selection.Grant) != declined {
		return l.seal, reject(fsapi.Invalid, "the lifetime seal says otherwise about this grant")
	}
	return l.seal, l.ends(f, work, declined)
}

// succession is what A's seal and the report that it lists say of the change
// from one launch of an origin to the next in one of its journals.
type succession struct {
	seal, report record.NormalRef
	s            record.LifetimeSeal
	r            record.LifetimeReport
}

// succession proves that A let next follow old, by the only seal of their node
// in A's stream between the frames from and to, and that the report of stream
// agrees with it. A second seal means that the successor ended too, or never began.
func (v *Verifier) succession(lookup func(record.NormalRef) ([]byte, bool), from, to record.NormalRef, old, next record.Launch, stream record.OriginStream) (succession, error) {
	seals, err := v.sealsBetween(from, to, old.Node)
	switch {
	case err != nil:
		return succession{}, err
	case len(seals) == 0:
		return succession{}, errNoSeal
	case len(seals) != 1:
		return succession{}, errSecondSeal
	}
	l, err := v.sealed(lookup, seals[0])
	if err != nil {
		return l, err
	}
	if l.s.Old != old || l.s.Successor != next {
		return l, errOtherLaunches
	}
	return l, l.reported(lookup, stream)
}

var (
	errNoSeal        = reject(fsapi.Invalid, "frames of another launch without a lifetime seal before what A built on them")
	errSecondSeal    = reject(fsapi.Invalid, "a second lifetime seal of the node in between")
	errOtherLaunches = reject(fsapi.Invalid, "the lifetime seal names other launches than these frames")
	errFirstSeal     = reject(fsapi.Invalid, "the lifetime seal names other launches than these frames: none that wrote last")
	errSealUnseen    = reject(fsapi.Unavailable, "missing frames of A before the cut, where the lifetime seal of a successor may be")
)

// sealed reads a seal. It must be A's, of this authority.
func (v *Verifier) sealed(lookup func(record.NormalRef) ([]byte, bool), ref record.NormalRef) (succession, error) {
	l := succession{seal: ref}
	// Apart from the facts of a slot: these frames belong to no operation of a client.
	aside := &facts{lookup: lookup, loaded: map[record.NormalRef]record.NormalRecord{}}
	if err := aside.decode(ref, &l.s); err != nil {
		return l, err
	}
	if ref.Creator != v.authority.Sequencer || l.s.Authority != v.hash {
		return l, errOtherLaunches
	}
	return l, nil
}

// reported reads the report of stream that the seal lists. The two must agree.
func (l *succession) reported(lookup func(record.NormalRef) ([]byte, bool), stream record.OriginStream) error {
	s := l.s
	at := slices.IndexFunc(s.Reports, func(r record.NormalRef) bool { return r.Stream == stream })
	if at < 0 {
		return reject(fsapi.Invalid, "the lifetime seal has no report of the origin's stream")
	}
	l.report = s.Reports[at]
	aside := &facts{lookup: lookup, loaded: map[record.NormalRef]record.NormalRecord{}}
	if err := aside.decode(l.report, &l.r); err != nil {
		return err
	}
	r := l.r
	if r.Old != s.Old || r.Successor != s.Successor || r.Attempt != s.Attempt || r.Authority != s.Authority || r.Exclusion != s.Exclusion {
		return reject(fsapi.Invalid, "the lifetime report differs from its seal")
	}
	return nil
}

// whole: if the report says that the journal ends in a frame of a write, it must
// list that frame. Else it hides one.
func (l *succession) whole() error {
	if r := l.r; r.Last != nil {
		listed := map[uint16][]record.NormalRef{record.NormalFragmentKind: r.Fragments, record.NormalChoiceKind: r.Choices, record.NormalResultKind: r.Results}
		if refs, write := listed[r.Last.Kind]; write && !slices.Contains(refs, *r.Last) {
			return reject(fsapi.Invalid, "the lifetime report does not list the write that it ends in")
		}
	}
	return nil
}

// Handover is a journal of an origin that Old wrote last, and in which A gave the
// launch Next a slot. Old left no slot open. Launches between the two may have
// come and gone without a write there.
type Handover struct {
	Old, Next record.Launch
	// Last is the last position in the journal that is known to be used.
	Last uint64
	// Since is a frame of A from before Old's end was sealed. If this node does
	// not hold it any more, the search starts at Later, a frame of A in the cut.
	Since, Later record.NormalRef
	// Late says that Old may have ended before Since, too.
	Late bool
}

// CheckHandover proves h for the slot of grant, whose first frame in the journal
// is first. Between Since and the grant A's stream must have the seals that lead
// from Old to Next, each from the successor of the one before, and the journal
// their reports, in the same order, between Last and first. No other seal of the
// node may be there but those that led to Old.
//
// If A's frames before the start of the search are not all known, the first of those
// seals may be there: then it is Unavailable. A second seal there for the end of Old
// stays unseen. The reports still show that its launch wrote nothing in this journal.
func (v *Verifier) CheckHandover(h Handover, serial uint64, grant, first record.NormalRef) error {
	if h.Old == h.Next || h.Old.Node != h.Next.Node || !v.restartable(h.Next.Node) {
		return reject(fsapi.Invalid, "another writer within a journal")
	}
	since, unseen := h.Since, h.Late
	var refs []record.NormalRef
	if _, held := v.frames.Frame(since); !held && h.Later != (record.NormalRef{}) {
		since, unseen = h.Later, unseen || h.Later.Sequence > h.Since.Sequence+1
		if since.Kind == record.NormalLifetimeSealKind {
			l, err := v.sealed(v.frames.Frame, since)
			if err != nil {
				return err
			}
			if l.s.Old.Node == h.Old.Node {
				refs = append(refs, since)
			}
		}
	}
	behind, err := v.sealsBetween(since, grant, h.Old.Node)
	if err != nil {
		return err
	}
	links, err := v.leads(append(refs, behind...), h.Old, h.Next)
	if unseen && (len(refs)+len(behind) == 0 || errors.Is(err, errFirstSeal)) {
		return errSealUnseen
	}
	if err != nil {
		return err
	}
	at := h.Last
	for _, l := range links {
		if err := l.reported(v.frames.Frame, first.Stream); err != nil {
			return err
		}
		if len(l.s.Unresolved) != 0 || l.s.IssuedThrough >= serial {
			return reject(fsapi.Invalid, "the lifetime seal leaves a slot open before the successor's own")
		}
		if l.report.Sequence <= at || l.report.Sequence >= first.Sequence {
			return reject(fsapi.Invalid, "the lifetime report is not between the frames of the two launches")
		}
		at = l.report.Sequence
		// The launch that ended wrote the last frame, if only a report or a sync.
		// Else one wrote there that these seals do not name.
		if l.r.Last == nil || l.r.Last.Creator != l.s.Old {
			return reject(fsapi.Invalid, "the lifetime report ends in a frame of another launch")
		}
		for _, refs := range [][]record.NormalRef{l.r.Fragments, l.r.Choices, l.r.Results} {
			if highest(refs) > h.Last {
				return reject(fsapi.Invalid, "the lifetime report lists a write that was never published")
			}
		}
		if err := l.whole(); err != nil {
			return err
		}
	}
	return nil
}

// leads returns the seals of refs that lead from old to next. All of refs must
// follow each other, and the last one name next.
func (v *Verifier) leads(refs []record.NormalRef, old, next record.Launch) ([]*succession, error) {
	var links []*succession
	var before *record.LifetimeSeal
	for _, ref := range refs {
		l, err := v.sealed(v.frames.Frame, ref)
		if err != nil {
			return nil, err
		}
		if before != nil && l.s.Old != before.Successor {
			return nil, errSecondSeal
		}
		before = &l.s
		if len(links) != 0 || l.s.Old == old {
			links = append(links, &l)
		}
	}
	switch {
	case len(links) == 0 && (before == nil || before.Successor == old):
		return nil, errNoSeal
	case before.Successor != next:
		return nil, errOtherLaunches
	case len(links) == 0:
		return nil, errFirstSeal
	}
	return links, nil
}

// sealsBetween finds the seals of node between two frames of A's stream, which must
// be held without a gap.
func (v *Verifier) sealsBetween(from, to record.NormalRef, node record.UUID) (seals []record.NormalRef, err error) {
	if to.Stream != from.Stream || to.Sequence <= from.Sequence {
		return nil, reject(fsapi.Invalid, "frames of A for a successor do not follow each other in one stream")
	}
	for at := from; ; {
		next, gap := at.Sequence, false
		raw, ok := v.journals.After(at, func(r record.NormalRecord) bool {
			next++
			gap = r.Sequence != next
			s, seals := r.Payload.(record.LifetimeSeal)
			return gap || next >= to.Sequence || seals && s.Old.Node == node
		})
		if !ok || gap {
			return nil, reject(fsapi.Unavailable, "missing frames of A where the lifetime seal of a successor must be")
		}
		ref, err := record.NormalReference(raw)
		if err != nil || ref.Stream != from.Stream || ref.Sequence != next {
			return nil, reject(fsapi.Invalid, "frames of A do not decode or do not follow each other")
		}
		if ref == to {
			return seals, nil
		}
		if ref.Sequence >= to.Sequence {
			return nil, reject(fsapi.Invalid, "another frame of A in the place of the one that rests on the successor")
		}
		seals, at = append(seals, ref), ref
	}
}

// CheckJournal proves that an origin's journal has no other frame of a write
// between last, the last one known to be used, and the end of a slot than own, the
// frames of that slot in their order. A report could hide one from A and from us.
// The journal must be held there without a gap.
func (v *Verifier) CheckJournal(last record.NormalRef, own []record.NormalRef) error {
	if v.journals == nil || len(own) == 0 {
		return reject(fsapi.Invalid, "no journal to compare a lifetime report with")
	}
	end, at, next := own[len(own)-1], last, last.Sequence
	if _, held := v.frames.Frame(last); !held {
		at = record.NormalRef{Stream: last.Stream}
	}
	for {
		gap := false
		raw, ok := v.journals.After(at, func(r record.NormalRecord) bool {
			if r.Sequence <= last.Sequence {
				return false
			}
			next++
			gap = r.Sequence != next
			switch r.Payload.(type) {
			case record.OriginFragment, record.OriginChoice, record.NormalResult:
				return true
			}
			return gap || next >= end.Sequence
		})
		if !ok || gap {
			return reject(fsapi.Unavailable, "missing frames of the journal that a lifetime report is about")
		}
		ref, err := record.NormalReference(raw)
		if err != nil || ref.Stream != last.Stream || ref.Sequence != next || !slices.Contains(own, ref) {
			return reject(fsapi.Invalid, "the journal has a write that no lifetime report and no slot names")
		}
		if ref == end {
			return nil
		}
		at = ref
	}
}

// ends checks a slot of the old launch that the successor finished with work
// against the report. The report lies between the old launch's frames of this
// slot and those of the successor, and lists as the old launch's choice behind
// the fragment exactly the one that was selected, or none.
//
// If the old launch never saved the grant, the successor staged it itself,
// behind the report, and declined it. Then every write in the report has its
// result.
func (l succession) ends(f *facts, work record.NormalRef, declined bool) error {
	if work.Sequence <= l.report.Sequence || declined && f.selection.Choice.Sequence <= l.report.Sequence {
		return reject(fsapi.Invalid, "a successor finished a slot before its report")
	}
	staged := uint64(0)
	for _, part := range f.choice.Fragment {
		switch {
		case part.Creator == l.s.Old && slices.Contains(l.r.Fragments, part):
		case part.Creator == l.s.Successor && declined && part.Sequence > l.report.Sequence && max(highest(l.r.Fragments), highest(l.r.Choices)) <= highest(l.r.Results):
		default:
			return reject(fsapi.Invalid, "the lifetime report does not agree with who staged the grant")
		}
		staged = max(staged, part.Sequence)
	}
	behind := func(refs []record.NormalRef) (out []record.NormalRef) {
		for _, ref := range refs {
			if ref.Sequence > staged {
				out = append(out, ref)
			}
		}
		return out
	}
	var want []record.NormalRef
	if !declined {
		want = []record.NormalRef{f.selection.Choice}
	}
	if !slices.Equal(behind(l.r.Choices), want) || len(behind(l.r.Results)) != 0 {
		return reject(fsapi.Invalid, "the lifetime report lists another end of this slot")
	}
	return l.whole()
}

func highest(refs []record.NormalRef) (n uint64) {
	for _, ref := range refs {
		n = max(n, ref.Sequence)
	}
	return n
}
