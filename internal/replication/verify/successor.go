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
	ref, err := v.onlySeal(f.selection.Grant, receipt, g.OriginLaunch.Node)
	if err != nil {
		return ref, err
	}
	// Apart from f: these frames belong to no operation of a client.
	aside := &facts{lookup: f.lookup, loaded: map[record.NormalRef]record.NormalRecord{}}
	var s record.LifetimeSeal
	if err := aside.decode(ref, &s); err != nil {
		return ref, err
	}
	declined := f.selection.Choice.Creator == work.Creator
	if ref.Creator != v.authority.Sequencer || s.Authority != v.hash || s.Old != g.OriginLaunch || s.Successor != work.Creator {
		return ref, reject(fsapi.Invalid, "the lifetime seal names other launches than this slot")
	}
	// Unresolved are the grants that Old staged and did not choose. Only of
	// those may a successor decline one, and only the others have a choice of Old.
	if s.IssuedThrough < g.Slot.Serial || !slices.Contains(s.Grants, f.selection.Grant) || slices.Contains(s.Unresolved, f.selection.Grant) != declined {
		return ref, reject(fsapi.Invalid, "the lifetime seal says otherwise about this grant")
	}
	return ref, checkReport(g, f, aside, s, work, declined)
}

// onlySeal finds the one seal of node between grant and receipt in A's stream.
// A second one means that the successor ended too, or never began.
func (v *Verifier) onlySeal(grant, receipt record.NormalRef, node record.UUID) (record.NormalRef, error) {
	var seal *record.NormalRef
	if receipt.Stream != grant.Stream || receipt.Sequence <= grant.Sequence {
		return record.NormalRef{}, reject(fsapi.Invalid, "receipt for a successor does not follow the grant in A's stream")
	}
	for at := grant; ; {
		next, gap := at.Sequence, false
		raw, ok := v.journals.After(at, func(r record.NormalRecord) bool {
			next++
			gap = r.Sequence != next
			s, seals := r.Payload.(record.LifetimeSeal)
			return gap || next >= receipt.Sequence || seals && s.Old.Node == node
		})
		if !ok || gap {
			return record.NormalRef{}, reject(fsapi.Unavailable, "missing frames of A between a grant and the receipt for a successor")
		}
		ref, err := record.NormalReference(raw)
		if err != nil || ref.Stream != grant.Stream || ref.Sequence != next {
			return record.NormalRef{}, reject(fsapi.Invalid, "frames of A do not decode or do not follow each other")
		}
		switch {
		case ref == receipt && seal != nil:
			return *seal, nil
		case ref == receipt:
			return record.NormalRef{}, reject(fsapi.Invalid, "slot finished by another launch without a lifetime seal before A's receipt")
		case ref.Sequence >= receipt.Sequence:
			return record.NormalRef{}, reject(fsapi.Invalid, "another frame of A in the place of the receipt")
		case seal != nil:
			return record.NormalRef{}, reject(fsapi.Invalid, "a second lifetime seal of the node within one slot")
		}
		seal, at = &ref, ref
	}
}

// checkReport checks what the successor reported of the origin's stream: the
// report lies between the old launch's frames of this slot and work, and
// lists as the old launch's choice behind the fragment exactly the one that
// was selected, or none.
func checkReport(g logicalview.Stage, f, aside *facts, s record.LifetimeSeal, work record.NormalRef, declined bool) error {
	at := slices.IndexFunc(s.Reports, func(r record.NormalRef) bool { return r.Stream == g.Origin })
	if at < 0 {
		return reject(fsapi.Invalid, "the lifetime seal has no report of the origin's stream")
	}
	ref := s.Reports[at]
	var r record.LifetimeReport
	if err := aside.decode(ref, &r); err != nil {
		return err
	}
	if r.Old != s.Old || r.Successor != s.Successor || r.Attempt != s.Attempt || r.Authority != s.Authority || r.Exclusion != s.Exclusion {
		return reject(fsapi.Invalid, "the lifetime report differs from its seal")
	}
	if work.Sequence <= ref.Sequence {
		return reject(fsapi.Invalid, "a successor finished a slot before its report")
	}
	staged := uint64(0)
	for _, part := range f.choice.Fragment {
		if !slices.Contains(r.Fragments, part) {
			return reject(fsapi.Invalid, "the lifetime report does not list the staged grant")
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
	if !slices.Equal(behind(r.Choices), want) || len(behind(r.Results)) != 0 {
		return reject(fsapi.Invalid, "the lifetime report lists another end of this slot")
	}
	return nil
}
