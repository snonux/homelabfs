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
	if !retainedList(l) {
		return nil, Quarantined, "acceptance-list"
	}
	issued := make(map[record.NormalRef]record.OriginStream, len(l.Grants))
	for _, g := range l.Grants {
		issued[g.Ref] = g.Origin
	}
	asserted := slices.Clip(l.Assertions)
	// Missing evidence waits, but cannot hide a known contradiction.
	wait := ""
	for _, ref := range l.Retained {
		raw, ok := l.RetainedFrames[ref]
		if !ok {
			wait = ReasonUnknownBoundary
			continue
		}
		frame, a, ok := retainedFrame(raw, ref, l.Authority)
		if !ok {
			return nil, Quarantined, "acceptance-bytes"
		}
		if issued[a.Grant] != a.Origin {
			return nil, Quarantined, "acceptance-grant"
		}
		asserted = append(asserted, segment.AcceptanceAssertion(a))
		r, ok := byStream[a.Origin]
		if !ok {
			wait = ReasonUnknownBoundary
			continue
		}
		// PREPARED can be emitted before the fragment reaches disk. It names the grant
		// alone and says nothing about O's disk, so stage-then-DECLINE keeps it.
		if _, staged := o.staged[a.Grant]; !staged && a.Phase == 1 {
			if !l.FirstReturn {
				wait = ReasonGrantNotDurable
			}
			continue
		}
		if !matchesAcceptance(r, o.staged[a.Grant], frame, a, hash) {
			return nil, Quarantined, "acceptance-target"
		}
	}
	if wait != "" {
		return asserted, Waiting, wait
	}
	return asserted, Running, ""
}

// Missing bytes in the list can still arrive. Surplus bytes or a
// duplicate reference disagree with the ledger.
func retainedList(l Ledger) bool {
	seen := make(map[record.NormalRef]bool, len(l.Retained))
	for _, ref := range l.Retained {
		if seen[ref] {
			return false
		}
		seen[ref] = true
	}
	for ref := range l.RetainedFrames {
		if !seen[ref] {
			return false
		}
	}
	return true
}

// An acceptance is on A's stream for the grant's own volume history.
// Only the origin node and journal identities differ.
func retainedFrame(raw []byte, ref record.NormalRef, authority record.NormalAuthority) (record.NormalRecord, record.MemoryAcceptance, bool) {
	got, err := record.NormalReference(raw)
	frame, derr := record.DecodeNormal(raw)
	a, ok := frame.Payload.(record.MemoryAcceptance)
	stream := a.Origin
	stream.Origin, stream.Journal = ref.Stream.Origin, ref.Stream.Journal
	valid := err == nil && derr == nil && ok && got == ref && ref.Creator == authority.Sequencer &&
		a.Recipient == ref.Creator && stream == ref.Stream && inventoryVolume(authority, ref.Stream)
	return frame, a, valid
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
