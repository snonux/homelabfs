package recovery

import (
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Recompute the assertions from the same bytes A will flush for G-10.
// PREPARED names the grant itself. Choice and result acceptances also
// witness specific origin frames, even if the reported length matches.
func checkRetained(l Ledger, s Submission, o observed, hash record.Hash) ([]segment.DurableAssertion, Hold, string) {
	byStream := make(map[record.OriginStream]Report)
	for _, r := range s.Reports {
		byStream[r.Stream] = r
	}
	seen := make(map[record.NormalRef]bool)
	asserted := slices.Clip(l.Assertions)
	for _, ref := range l.Retained {
		raw, ok := l.RetainedFrames[ref]
		if !ok {
			return nil, Waiting, ReasonUnknownBoundary
		}
		got, err := record.NormalReference(raw)
		frame, derr := record.DecodeNormal(raw)
		a, ok := frame.Payload.(record.MemoryAcceptance)
		if err != nil || derr != nil || !ok || seen[ref] || ref != got || ref.Creator != l.Authority.Sequencer ||
			a.Recipient != ref.Creator || !inventoryVolume(l.Authority, ref.Stream) {
			return nil, Quarantined, "acceptance-bytes"
		}
		seen[ref] = true
		if !slices.ContainsFunc(l.Grants, func(g LedgerGrant) bool { return g.Ref == a.Grant && g.Origin == a.Origin }) {
			return nil, Quarantined, "acceptance-grant"
		}
		r, ok := byStream[a.Origin]
		if !ok {
			return nil, Waiting, ReasonUnknownBoundary
		}
		// PREPARED can be emitted before the fragment reaches disk.
		if _, staged := o.staged[a.Grant]; !staged && a.Phase == 1 {
			return nil, Waiting, ReasonGrantNotDurable
		}
		if !matchesAcceptance(r, o.staged[a.Grant], frame, a, hash) {
			return nil, Quarantined, "acceptance-target"
		}
		asserted = append(asserted, segment.AcceptanceAssertion(a))
	}
	if len(seen) != len(l.RetainedFrames) {
		return nil, Quarantined, "acceptance-list"
	}
	return asserted, Running, ""
}

func matchesAcceptance(r Report, fragment record.NormalRef, frame record.NormalRecord, a record.MemoryAcceptance, hash record.Hash) bool {
	f, err := record.DecodeNormal(r.Frames[fragment])
	part, ok := f.Payload.(record.OriginFragment)
	if err != nil || !ok {
		return false
	}
	issuer, err := record.DecodeNormal(part.GrantBytes)
	g, ok := issuer.Payload.(record.NormalGrant)
	if err != nil || !ok || g.Origin != r.Stream || g.OriginLaunch != r.Payload.Old || g.Slot != a.Slot ||
		g.Recipient != a.Recipient || g.Operation != frame.Operation || g.Slot.Authority != hash {
		return false
	}
	if a.Phase == 1 {
		return true
	}
	target, err := record.DecodeNormal(r.Frames[a.Target])
	if err != nil || target.Operation != g.Operation || a.Target.Sequence <= fragment.Sequence {
		return false
	}
	switch p := target.Payload.(type) {
	case record.OriginChoice:
		return a.Phase == 2 && p.Grant == a.Grant && p.Slot == a.Slot
	case record.NormalResult:
		return a.Phase == 3 && p.Grant == a.Grant && p.Selected.Slot == a.Slot
	default:
		return false
	}
}
