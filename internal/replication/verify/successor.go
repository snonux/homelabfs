package verify

import (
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
	// none.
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
// agrees with it.
func (v *Verifier) succession(lookup func(record.NormalRef) ([]byte, bool), from, to record.NormalRef, old, next record.Launch, stream record.OriginStream) (l succession, err error) {
	if l.seal, err = v.onlySeal(from, to, old.Node); err != nil {
		return l, err
	}
	// Apart from the facts of a slot: these frames belong to no operation of a client.
	aside := &facts{lookup: lookup, loaded: map[record.NormalRef]record.NormalRecord{}}
	if err := aside.decode(l.seal, &l.s); err != nil {
		return l, err
	}
	s := l.s
	if l.seal.Creator != v.authority.Sequencer || s.Authority != v.hash || s.Old != old || s.Successor != next {
		return l, reject(fsapi.Invalid, "the lifetime seal names other launches than these frames")
	}
	at := slices.IndexFunc(s.Reports, func(r record.NormalRef) bool { return r.Stream == stream })
	if at < 0 {
		return l, reject(fsapi.Invalid, "the lifetime seal has no report of the origin's stream")
	}
	l.report = s.Reports[at]
	if err := aside.decode(l.report, &l.r); err != nil {
		return l, err
	}
	if r := l.r; r.Old != old || r.Successor != next || r.Attempt != s.Attempt || r.Authority != s.Authority || r.Exclusion != s.Exclusion {
		return l, reject(fsapi.Invalid, "the lifetime report differs from its seal")
	}
	return l, nil
}

// Handover is a journal of an origin in which the launch Next goes on with its
// own writes behind those of Old, which left no slot open.
type Handover struct {
	Old, Next record.Launch
	// Last is the last position of Old in the journal that is known to be used.
	Last uint64
	// Since is a frame of A from before Old's end was sealed.
	Since record.NormalRef
}

// CheckHandover proves h for the slot of grant, the first one that Next staged
// in the journal, with the frame first. The seal must lie between Since and
// the grant, the report between Last and first.
func (v *Verifier) CheckHandover(h Handover, serial uint64, grant, first record.NormalRef) error {
	if first.Creator != h.Next || h.Old == h.Next || h.Old.Node != h.Next.Node || !v.restartable(h.Next.Node) {
		return reject(fsapi.Invalid, "another writer within a journal")
	}
	l, err := v.succession(v.frames.Frame, h.Since, grant, h.Old, h.Next, first.Stream)
	if err != nil {
		return err
	}
	if len(l.s.Unresolved) != 0 || l.s.IssuedThrough >= serial {
		return reject(fsapi.Invalid, "the lifetime seal leaves a slot open before the successor's own")
	}
	if l.report.Sequence <= h.Last || l.report.Sequence >= first.Sequence {
		return reject(fsapi.Invalid, "the lifetime report is not between the frames of the two launches")
	}
	for _, refs := range [][]record.NormalRef{l.r.Fragments, l.r.Choices, l.r.Results} {
		if slices.ContainsFunc(refs, func(ref record.NormalRef) bool { return ref.Sequence > h.Last }) {
			return reject(fsapi.Invalid, "the lifetime report lists a write that was never published")
		}
	}
	return nil
}

// onlySeal finds the one seal of node between two frames of A's stream, which are
// the grant and the receipt if the successor finished a slot. A second one means
// that the successor ended too, or never began.
func (v *Verifier) onlySeal(from, to record.NormalRef, node record.UUID) (record.NormalRef, error) {
	var seal *record.NormalRef
	if to.Stream != from.Stream || to.Sequence <= from.Sequence {
		return record.NormalRef{}, reject(fsapi.Invalid, "frames of A for a successor do not follow each other in one stream")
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
			return record.NormalRef{}, reject(fsapi.Unavailable, "missing frames of A where the lifetime seal of a successor must be")
		}
		ref, err := record.NormalReference(raw)
		if err != nil || ref.Stream != from.Stream || ref.Sequence != next {
			return record.NormalRef{}, reject(fsapi.Invalid, "frames of A do not decode or do not follow each other")
		}
		switch {
		case ref == to && seal != nil:
			return *seal, nil
		case ref == to:
			return record.NormalRef{}, reject(fsapi.Invalid, "frames of another launch without a lifetime seal before what A built on them")
		case ref.Sequence >= to.Sequence:
			return record.NormalRef{}, reject(fsapi.Invalid, "another frame of A in the place of the one that rests on the successor")
		case seal != nil:
			return record.NormalRef{}, reject(fsapi.Invalid, "a second lifetime seal of the node in between")
		}
		seal, at = &ref, ref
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
	if work.Sequence <= l.report.Sequence {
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
	return nil
}

func highest(refs []record.NormalRef) (n uint64) {
	for _, ref := range refs {
		n = max(n, ref.Sequence)
	}
	return n
}
