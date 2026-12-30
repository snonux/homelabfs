package normalnode

import (
	"context"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// firstPublishedSeal needs the same independent exclusion and continuous
// ownership as firstSerialSeal. The only origin data it takes from C is a
// single report. Reconstruct the listed bytes from A's unretired store.
// This is not a client exclusion proof or permission to serve.
func (c *closure) firstPublishedSeal(ctx context.Context, x serialExclusion, proof, raw []byte, at record.Time) (recovery.Sealed, error) {
	s, ok := publishedSubmission(proof, raw, x.unfinished)
	if !ok || x.emptyOnly {
		return recovery.Sealed{Hold: recovery.Quarantined, Reason: "published-report"}, nil
	}
	return c.serialSeal(ctx, x, s, at, sealPublished)
}

// publishedSubmission takes a report with a torn tail only from an origin that may have
// left work open: the tail is the frame that it was writing.
func publishedSubmission(proof, raw []byte, unfinished bool) (recovery.Submission, bool) {
	f, err := record.DecodeNormal(raw)
	p, ok := f.Payload.(record.LifetimeReport)
	ref, rerr := record.NormalReference(raw)
	if err != nil || !ok || rerr != nil || p.Torn != nil && !unfinished || p.Last == nil {
		return recovery.Submission{}, false
	}
	r := recovery.Report{Stream: f.Stream, Ref: ref, Payload: p, Raw: raw}
	return recovery.Submission{Old: p.Old, Successor: p.Successor, Attempt: p.Attempt, Exclusion: p.Exclusion,
		Attestation: proof, Reports: []recovery.Report{r}}, true
}

// A may have retained ordinary B writes alongside C's. Never derive
// the partner prefix from a report or from the seal. Rebuild it under
// the same stream lock and serving right at installation.
func (c *closure) publishedEvidence(h *recovery.SerialHistory, r *recovery.Report, x serialExclusion) bool {
	covered := c.machine.Coverage()
	if len(covered) == 2 {
		i := slices.IndexFunc(covered, func(s record.SourceCoverage) bool { return s.Holder == h.Authority.OwnerPartner })
		if i < 0 {
			return false
		}
		h.Partner = c.partnerFrames(covered[i])
		if len(h.Partner) == 0 {
			return false
		}
	}
	return c.retainedReport(*h, r, x)
}

func (c *closure) partnerFrames(s record.SourceCoverage) []recovery.Frame {
	if s.Through == 0 || s.Through%3 != 0 || s.Through > 3*(4096/8) || s.Holder.Node != s.Stream.Origin ||
		s.Last.Kind != record.NormalResultKind || len(s.Dependencies) != 0 {
		return nil
	}
	frames := make([]recovery.Frame, s.Through)
	count := 0
	for _, ref := range c.frames.Refs() {
		if ref.Stream != s.Stream {
			continue
		}
		if ref.Creator != s.Holder || ref.Sequence == 0 || ref.Sequence > s.Through || frames[ref.Sequence-1].Ref.Sequence != 0 {
			return nil
		}
		raw, ok := c.frames.Frame(ref)
		if !ok {
			return nil
		}
		frames[ref.Sequence-1] = recovery.Frame{Ref: ref, Raw: raw}
		count++
	}
	if count != len(frames) || frames[count-1].Ref != s.Last {
		return nil
	}
	return frames
}

// Called inside Sequence. Only the first ordinary history fits, published in full
// but for what old may have left open: one write, or one sync. Require one fragment,
// choice and result per published grant, and beside them only the syncs that A itself
// completed: no list of the report names those, so the count shows one that A does not
// know. A has the bytes of all that. Those of the open write or sync may be in x.tail
// alone, and then they lie behind everything that A knows to be durable. Of the open write
// there may be nothing at all; then the report ends where A knows C's disk to end.
// SerialHistory verifies both streams against A's graph and ledger next.
func (c *closure) retainedReport(h recovery.SerialHistory, r *recovery.Report, x serialExclusion) bool {
	left, ok := c.machine.LeftBy(h.Origin)
	if !ok || c.copies != nil || c.trust != nil || !x.unfinished && (left.Grant != nil || left.Barrier) {
		return false
	}
	front, p, partner := h.Frontiers, r.Payload, uint64(len(h.Partner)/3)
	if front.Published == nil || p.Last == nil || front.Published.Slot.Serial <= partner {
		return false
	}
	n, open := int(front.Published.Slot.Serial-partner), 0
	if left.Grant != nil {
		if open = 1; partner != 0 {
			return false
		}
	}
	unstaged := open == 1 && !left.Selected && len(p.Fragments) == n
	if n+open+int(partner) > 4096/8 || front.Issued != uint64(n+open)+partner || len(p.Fragments) != n+open && !unstaged ||
		len(p.Choices) < n || len(p.Choices) > len(p.Fragments) || len(p.Results) < n || len(p.Results) > len(p.Choices) {
		return false
	}
	covered := c.machine.Coverage()
	i := slices.IndexFunc(covered, func(s record.SourceCoverage) bool { return s.Stream == r.Stream })
	if i < 0 || len(covered) > 2 || (len(covered) == 2) != (partner > 0) || covered[i].Holder != h.Origin || len(covered[i].Dependencies) != 0 ||
		covered[i].Through > p.VerifiedThrough || (open == 0 && !left.Barrier || unstaged) && covered[i].Last != *p.Last {
		return false
	}
	tail, syncs, ok := c.tailOf(h.Origin, r.Stream, covered[i].Through, left.Barrier, x.tail)
	if !ok || p.VerifiedThrough != uint64(len(p.Fragments)+len(p.Choices)+len(p.Results)+len(syncs)) {
		return false
	}
	r.Frames = make(map[record.NormalRef][]byte)
	for _, ref := range slices.Concat(p.Fragments, p.Choices, p.Results, syncs) {
		raw, ok := c.frames.Frame(ref)
		if !ok {
			raw, ok = tail[ref]
		}
		if !ok {
			return false
		}
		r.Frames[ref] = raw
	}
	if stated, ok := c.stated.last(r.Stream); ok && stated.Sequence <= p.VerifiedThrough {
		if _, same := r.Frames[stated]; !same { // a longer prefix alone is not enough (T2)
			return false
		}
	}
	_, last := r.Frames[*p.Last]
	_, known := r.Frames[covered[i].Last]
	return last && known && p.Last.Sequence == p.VerifiedThrough && uint64(len(r.Frames)) == p.VerifiedThrough
}

// tailOf returns the frames of tail behind through, and all syncs of the stream: those
// that A has and, if one was open, the one in tail.
func (c *closure) tailOf(old record.Launch, stream record.OriginStream, through uint64, sync bool, raws [][]byte) (map[record.NormalRef][]byte, []record.NormalRef, bool) {
	syncs := slices.DeleteFunc(c.frames.Refs(), func(ref record.NormalRef) bool {
		return ref.Stream != stream || ref.Kind != record.NormalBarrierKind
	})
	tail := make(map[record.NormalRef][]byte)
	for _, raw := range raws {
		ref, err := record.NormalReference(raw)
		if err != nil || ref.Stream != stream || ref.Creator != old {
			return nil, nil, false
		}
		if ref.Sequence <= through {
			continue
		}
		if tail[ref] = raw; ref.Kind == record.NormalBarrierKind && !slices.Contains(syncs, ref) {
			if !sync {
				return nil, nil, false
			}
			syncs = append(syncs, ref)
		}
	}
	return tail, syncs, true
}

func onlyPublished(d recovery.Reconciliation, partner []recovery.Frame, unfinished bool) bool {
	open := 0
	for _, verdict := range d.Verdicts {
		switch {
		case verdict.Class == recovery.ClassPublished && verdict.Treatment == recovery.TreatKeep:
		case unfinished && (verdict.Treatment == recovery.TreatDecline || verdict.Treatment == recovery.TreatStage || verdict.Treatment == recovery.TreatNoEffect ||
			verdict.Treatment == recovery.TreatReaccept || verdict.Treatment == recovery.TreatPublish):
			open++
		default:
			return false
		}
	}
	published := len(d.Verdicts) - open
	return d.Seal.State == 2 && open <= 1 && uint64(len(d.Verdicts)+len(partner)/3) == d.Seal.IssuedThrough && len(d.Seal.Unresolved) <= open &&
		len(d.Resend) <= 2*open && len(d.Seal.Retained) >= 3*published && len(d.Seal.Retained) <= 3*(published+open)
}
