package closure

import (
	"crypto/sha256"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// RuleFrames: a mapped frame is missing, has other bytes than its ref, or
// its payload does not bind the slot it is mapped to.
const RuleFrames Rule = "frames"

// decoded is one frame whose bytes hash to its exact ref.
func decoded(frames map[record.NormalRef][]byte, ref record.NormalRef) (any, error) {
	raw, ok := frames[ref]
	if !ok {
		return nil, refuse(RuleFrames, "no bytes for %s:%d", ref.Stream.Origin, ref.Sequence)
	}
	got, err := record.NormalReference(raw)
	if err != nil || got != ref {
		return nil, refuse(RuleFrames, "bytes of %s:%d are not its ref", ref.Stream.Origin, ref.Sequence)
	}
	r, err := record.DecodeNormal(raw)
	if err != nil {
		return nil, refuse(RuleFrames, "%v", err)
	}
	return r.Payload, nil
}

// VerifyFrames checks the slot-to-fragment mapping and the unresolved grants
// against actual verified bytes: each slot's selection names its grant and
// choice at its serial, the choice names its grant and fragment, the
// fragment encloses exactly the grant bytes, the result binds grant and
// selection, and every unresolved grant's serial lies in (K, IssuedThrough].
// Run Verify first with the same predecessor. For a continuation the
// first selection must link to the exact cut of that checkpoint.
func VerifyFrames(m record.ClosureCheckpoint, frames map[record.NormalRef][]byte, pred *record.ClosureCheckpoint) error {
	return verifyFrames(m, frames, ordinary(pred))
}

func verifyFrames(m record.ClosureCheckpoint, frames map[record.NormalRef][]byte, pred *predecessor) error {
	start, err := firstSerial(m, pred)
	if err != nil {
		return err
	}
	var previous *record.SelectedRef
	if start > 1 {
		previous = &pred.Cut
	}
	for _, s := range m.Slots {
		if err := verifySlotFrames(s, m.Cut.Slot, previous, frames); err != nil {
			return err
		}
		slot := m.Cut.Slot
		slot.Serial = s.Serial
		previous = &record.SelectedRef{Slot: slot, Certificate: s.Selection}
	}
	return verifyUnresolvedFrames(m, frames)
}

// verifyUnresolvedFrames requires each unresolved grant to be K's
// sequencer's grant at a distinct serial in (K, IssuedThrough]; with the
// count rule of Verify the serials are then exactly K+1..IssuedThrough.
func verifyUnresolvedFrames(m record.ClosureCheckpoint, frames map[record.NormalRef][]byte) error {
	serials := map[uint64]bool{}
	for _, u := range m.Unresolved {
		p, err := decoded(frames, u)
		if err != nil {
			return err
		}
		slot, ok := grantSlot(p)
		if !ok || slot.Serial <= m.Cut.Slot.Serial || slot.Serial > m.IssuedThrough || serials[slot.Serial] ||
			slot.Authority != m.Cut.Slot.Authority || slot.Sequencer != m.Cut.Slot.Sequencer {
			return refuse(RuleFrames, "unresolved %s:%d is not a distinct grant of K's lineage in (K, IssuedThrough]", u.Stream.Origin, u.Sequence)
		}
		serials[slot.Serial] = true
	}
	return nil
}

// verifySlotFrames binds one slot's bytes: the selection is at slot
// (K's authority, K's sequencer, Serial) and chains to the previous slot's
// selection, the grant is for the same slot, the choice names the grant and
// lists the fragment, the fragment encloses the grant bytes, and the result
// names grant and selection. The record codec already binds a selection's
// creator to its slot's sequencer.
func verifySlotFrames(s record.SlotMapping, k record.OrderedSlot, previous *record.SelectedRef, frames map[record.NormalRef][]byte) error {
	payloads := make([]any, 0, 5)
	refs := []record.NormalRef{s.Selection, s.Grant, s.Choice, s.Fragment}
	if s.Result != nil {
		refs = append(refs, *s.Result)
	}
	for _, r := range refs {
		p, err := decoded(frames, r)
		if err != nil {
			return err
		}
		payloads = append(payloads, p)
	}
	sel, ok1 := payloads[0].(record.SlotSelection)
	slot, ok2 := grantSlot(payloads[1])
	choice, ok3 := payloads[2].(record.OriginChoice)
	fragment, ok4 := payloads[3].(record.OriginFragment)
	want := record.OrderedSlot{Authority: k.Authority, Sequencer: k.Sequencer, Serial: s.Serial}
	ok := ok1 && ok2 && ok3 && ok4 && sel.Grant == s.Grant && sel.Choice == s.Choice && sel.Slot == want &&
		slot == want && choice.Grant == s.Grant && slices.Contains(choice.Fragment, s.Fragment) &&
		sha256.Sum256(fragment.GrantBytes) == s.Grant.SHA256 && stagedByRight(s, k, choice, fragment, frames) && chains(sel, previous)
	if ok && s.Result != nil {
		result, isResult := payloads[4].(record.NormalResult)
		ok = isResult && result.Grant == s.Grant && result.Selected.Certificate == s.Selection
	}
	if !ok {
		return refuse(RuleFrames, "slot %d frames do not bind one grant, choice, fragment and selection", s.Serial)
	}
	return nil
}

// stagedByRight reports whether the fragment of slot s is by a launch that may write it: the
// one that the grant names, or its successor (Takeover part 2, stage-then-DECLINE). For the
// successor frames must hold A's seal that says so, which lies in A's stream between the
// grant and the selection, and the choice must be the successor's DECLINE.
func stagedByRight(s record.SlotMapping, k record.OrderedSlot, choice record.OriginChoice, f record.OriginFragment, frames map[record.NormalRef][]byte) bool {
	r, err := record.DecodeNormal(f.GrantBytes)
	if err != nil {
		return false
	}
	g, ok := r.Payload.(record.NormalGrant)
	if !ok {
		h, ok := record.PhaseGrant(r.Payload)
		return ok && s.Fragment.Creator == h.OriginLaunch
	}
	by := s.Fragment.Creator
	if by == g.OriginLaunch {
		return true
	}
	if by != s.Choice.Creator || s.Choice.Sequence <= s.Fragment.Sequence {
		return false
	}
	for ref := range frames {
		if ref.Kind != record.NormalLifetimeSealKind || ref.Creator != k.Sequencer || ref.Stream != s.Grant.Stream || ref.Stream != s.Selection.Stream ||
			ref.Sequence <= s.Grant.Sequence || ref.Sequence >= s.Selection.Sequence {
			continue
		}
		p, err := decoded(frames, ref)
		if err != nil {
			return false
		}
		seal, ok := p.(record.LifetimeSeal)
		if !ok {
			return false
		}
		a, ok := record.AdoptionOf(seal, f.GrantBytes)
		if a, ok = a.Unstaged(); ok && a.Stages(g.Slot, g.OriginLaunch, by) && a.Chooses(g.Slot, g.OriginLaunch, by, choice.Choice) {
			return true
		}
	}
	return false
}

// grantSlot is the ordered slot of a kind 3 grant or of a phase grant.
func grantSlot(payload any) (record.OrderedSlot, bool) {
	if g, ok := payload.(record.NormalGrant); ok {
		return g.Slot, true
	}
	h, ok := record.PhaseGrant(payload)
	return h.Slot, ok
}

// Only the first serial of a new chain has no predecessor.
func chains(sel record.SlotSelection, previous *record.SelectedRef) bool {
	if previous == nil {
		return sel.Slot.Serial == 1 && sel.Predecessor == nil
	}
	return sel.Predecessor != nil && *sel.Predecessor == *previous
}
