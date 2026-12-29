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
	s, ok := publishedSubmission(proof, raw)
	if !ok || x.emptyOnly {
		return recovery.Sealed{Hold: recovery.Quarantined, Reason: "published-report"}, nil
	}
	return c.serialSeal(ctx, x, s, at, sealPublished)
}

func publishedSubmission(proof, raw []byte) (recovery.Submission, bool) {
	f, err := record.DecodeNormal(raw)
	p, ok := f.Payload.(record.LifetimeReport)
	ref, rerr := record.NormalReference(raw)
	if err != nil || !ok || rerr != nil || p.Torn != nil || p.Last == nil {
		return recovery.Submission{}, false
	}
	r := recovery.Report{Stream: f.Stream, Ref: ref, Payload: p, Raw: raw}
	return recovery.Submission{Old: p.Old, Successor: p.Successor, Attempt: p.Attempt, Exclusion: p.Exclusion,
		Attestation: proof, Reports: []recovery.Report{r}}, true
}

// A may have retained ordinary B writes alongside C's. Never derive
// the partner prefix from a report or from the seal. Rebuild it under
// the same stream lock and serving right at installation.
func (c *closure) publishedEvidence(h *recovery.SerialHistory, r *recovery.Report) bool {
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
	return c.retainedReport(*h, r)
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

// Called inside Sequence. Only the first fully published ordinary
// history fits. Require one fragment, choice and result per grant, and
// beside them only the syncs that A itself completed: no list of the report
// names those, so the count shows one that A does not know.
// SerialHistory verifies both streams against A's graph and ledger next.
func (c *closure) retainedReport(h recovery.SerialHistory, r *recovery.Report) bool {
	if !c.machine.Quiescent() || !c.machine.Between() || c.copies != nil || c.trust != nil {
		return false
	}
	front := h.Frontiers
	n := len(r.Payload.Results)
	p := r.Payload
	syncs := slices.DeleteFunc(c.frames.Refs(), func(ref record.NormalRef) bool {
		return ref.Stream != r.Stream || ref.Kind != record.NormalBarrierKind
	})
	if n == 0 || n+len(h.Partner)/3 > 4096/8 || len(p.Fragments) != n || len(p.Choices) != n || p.VerifiedThrough != uint64(3*n+len(syncs)) ||
		front.Issued != uint64(n+len(h.Partner)/3) || front.Published == nil || front.Published.Slot.Serial != front.Issued {
		return false
	}
	covered := c.machine.Coverage()
	i := slices.IndexFunc(covered, func(s record.SourceCoverage) bool { return s.Stream == r.Stream })
	if i < 0 || len(covered) > 2 || (len(covered) == 2) != (len(h.Partner) > 0) || covered[i].Holder != h.Origin ||
		covered[i].Through != p.VerifiedThrough || p.Last == nil || covered[i].Last != *p.Last ||
		p.Last.Kind != record.NormalResultKind && p.Last.Kind != record.NormalBarrierKind || len(covered[i].Dependencies) != 0 {
		return false
	}
	r.Frames = make(map[record.NormalRef][]byte)
	for _, ref := range slices.Concat(p.Fragments, p.Choices, p.Results, syncs) {
		raw, ok := c.frames.Frame(ref)
		if !ok {
			return false
		}
		r.Frames[ref] = raw
	}
	return len(r.Frames) == 3*n+len(syncs)
}

func onlyPublished(d recovery.Reconciliation, partner []recovery.Frame) bool {
	if d.Seal.State != 2 || len(d.Resend)+len(d.Seal.Unresolved) != 0 || uint64(len(d.Verdicts)+len(partner)/3) != d.Seal.IssuedThrough ||
		len(d.Seal.Retained) != 3*len(d.Verdicts) {
		return false
	}
	for _, verdict := range d.Verdicts {
		if verdict.Class != recovery.ClassPublished || verdict.Treatment != recovery.TreatKeep {
			return false
		}
	}
	return true
}
