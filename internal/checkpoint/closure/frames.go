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
// Run Verify first; this adds byte evidence, not the structural rules.
func VerifyFrames(m record.ClosureCheckpoint, frames map[record.NormalRef][]byte) error {
	for _, s := range m.Slots {
		if err := verifySlotFrames(s, frames); err != nil {
			return err
		}
	}
	for _, u := range m.Unresolved {
		p, err := decoded(frames, u)
		if err != nil {
			return err
		}
		g, ok := p.(record.NormalGrant)
		if !ok || g.Slot.Serial <= m.Cut.Slot.Serial || g.Slot.Serial > m.IssuedThrough {
			return refuse(RuleFrames, "unresolved %s:%d is not a grant in (K, IssuedThrough]", u.Stream.Origin, u.Sequence)
		}
	}
	return nil
}

func verifySlotFrames(s record.SlotMapping, frames map[record.NormalRef][]byte) error {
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
	grant, ok2 := payloads[1].(record.NormalGrant)
	choice, ok3 := payloads[2].(record.OriginChoice)
	fragment, ok4 := payloads[3].(record.OriginFragment)
	ok := ok1 && ok2 && ok3 && ok4 && sel.Grant == s.Grant && sel.Choice == s.Choice && sel.Slot.Serial == s.Serial &&
		grant.Slot.Serial == s.Serial && choice.Grant == s.Grant && slices.Contains(choice.Fragment, s.Fragment) &&
		sha256.Sum256(fragment.GrantBytes) == s.Grant.SHA256
	if ok && s.Result != nil {
		result, isResult := payloads[4].(record.NormalResult)
		ok = isResult && result.Grant == s.Grant && result.Selected.Certificate == s.Selection
	}
	if !ok {
		return refuse(RuleFrames, "slot %d frames do not bind one grant, choice, fragment and selection", s.Serial)
	}
	return nil
}
