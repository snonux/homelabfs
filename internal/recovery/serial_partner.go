package recovery

import "git.buetow.org/homelabfs/internal/journal/record"

// oldLedger projects only C's grants into C's seal, keeping the global
// issued frontier. The graph still includes every slot and every byte
// from B. B supplies no exclusion or report and changes no binding.
func (b *serialBuilder) oldLedger(s Submission) (Ledger, bool) {
	l := b.l
	if len(s.Reports) != 1 || s.Reports[0].Payload.Torn != nil || len(b.partner) == 0 ||
		len(l.Retained) != 3*len(l.Grants) || len(b.partner)%3 != 0 {
		return Ledger{}, false
	}
	out := Ledger{Authority: l.Authority, Old: l.Old, Continuous: true, IssuedThrough: l.IssuedThrough,
		Assertions: l.Assertions, RetainedFrames: make(map[record.NormalRef][]byte)}
	r := s.Reports[0]
	old := make([]Frame, len(r.Frames))
	for ref, raw := range r.Frames {
		if ref.Stream != r.Stream || ref.Sequence == 0 || ref.Sequence > uint64(len(old)) {
			return Ledger{}, false
		}
		old[ref.Sequence-1] = Frame{Ref: ref, Raw: raw}
	}
	at := 0
	for i, g := range l.Grants {
		if g.Published != Yes || g.Selected != Yes || g.ResultProtected != Yes {
			return Ledger{}, false
		}
		accepted := l.Retained[3*i : 3*i+3]
		if g.Origin.Origin == l.Old.Node {
			if !b.publishedGrant(g, accepted, old, l.Old, 3*len(out.Grants)) {
				return Ledger{}, false
			}
			out.Grants = append(out.Grants, g)
			for _, ref := range accepted {
				out.Retained = append(out.Retained, ref)
				out.RetainedFrames[ref] = l.RetainedFrames[ref]
			}
			continue
		}
		if !b.publishedGrant(g, accepted, b.partner, l.Authority.OwnerPartner, at) {
			return Ledger{}, false
		}
		at += 3
	}
	n := len(out.Grants)
	return out, at == len(b.partner) && n > 0 && len(r.Frames) == 3*n && len(r.Payload.Fragments) == n &&
		len(r.Payload.Choices) == n && len(r.Payload.Results) == n && r.Payload.VerifiedThrough == uint64(3*n)
}

// Exactly one stream per launch, starting at frame one.
// Each slot has a fragment of this grant, a COMMIT and a selected result.
// Never use Frame.Record from the caller to identify any of them.
func (b *serialBuilder) publishedGrant(g LedgerGrant, accepted []record.NormalRef, frames []Frame, owner record.Launch, at int) bool {
	l := b.l
	if at+3 > len(frames) || g.Origin != frames[0].Ref.Stream || g.Origin.Origin != owner.Node {
		return false
	}
	for i, f := range frames[at : at+3] {
		ref, err := record.NormalReference(f.Raw)
		if err != nil || ref != f.Ref || ref.Stream != g.Origin || ref.Creator != owner ||
			ref.Sequence != uint64(at+i+1) || !b.originOrder(ref, f.Raw) {
			return false
		}
		aRef := accepted[i]
		_, a, ok := retainedFrame(l.RetainedFrames[aRef], aRef, l.Authority)
		if !ok || a.Phase != uint8(i+1) || a.Grant != g.Ref || a.Origin != g.Origin ||
			a.DurableThrough > uint64(len(frames)) || len(a.Dependencies) != 1 || a.Dependencies[0] != a.Target ||
			!publishedTarget(f, a, accepted[0], frames[at].Ref) {
			return false
		}
	}
	return true
}

func publishedTarget(f Frame, a record.MemoryAcceptance, prepared, fragment record.NormalRef) bool {
	frame, err := record.DecodeNormal(f.Raw)
	if err != nil {
		return false
	}
	switch p := frame.Payload.(type) {
	case record.OriginFragment:
		grant, err := record.NormalReference(p.GrantBytes)
		return a.Phase == 1 && err == nil && a.Grant == grant
	case record.OriginChoice:
		return a.Phase == 2 && a.Target == f.Ref && a.Grant == p.Grant && p.Choice == choiceCommit &&
			p.Prepared != nil && *p.Prepared == prepared && len(p.Fragment) == 1 && p.Fragment[0] == fragment
	case record.NormalResult:
		return a.Phase == 3 && a.Target == f.Ref && a.Grant == p.Grant
	}
	return false
}
