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

// Called inside Sequence. Only the first single-origin serial history,
// with one fully published fragment, choice and result per grant, fits.
// A's visible frontier and coverage must independently reach the last
// grant and its result. SerialHistory verifies the graph and ledger next.
func (c *closure) retainedReport(h recovery.SerialHistory, r *recovery.Report) bool {
	if !c.machine.Quiescent() || !c.machine.Between() || c.copies != nil || c.trust != nil {
		return false
	}
	front := h.Frontiers
	n := len(r.Payload.Results)
	p := r.Payload
	if n == 0 || n > 4096/8 || len(p.Fragments) != n || len(p.Choices) != n || p.VerifiedThrough != uint64(3*n) ||
		front.Issued != uint64(n) || front.Published == nil || front.Published.Slot.Serial != front.Issued {
		return false
	}
	covered := c.machine.Coverage()
	if len(covered) != 1 || covered[0].Stream != r.Stream || covered[0].Holder != h.Origin ||
		covered[0].Through != p.VerifiedThrough || p.Last == nil || covered[0].Last != *p.Last ||
		p.Last.Kind != record.NormalResultKind || len(covered[0].Dependencies) != 0 {
		return false
	}
	r.Frames = make(map[record.NormalRef][]byte)
	for _, ref := range slices.Concat(p.Fragments, p.Choices, p.Results) {
		raw, ok := c.frames.Frame(ref)
		if !ok {
			return false
		}
		r.Frames[ref] = raw
	}
	return len(r.Frames) == 3*n
}

func onlyPublished(d recovery.Reconciliation) bool {
	if d.Seal.State != 2 || len(d.Resend)+len(d.Seal.Unresolved) != 0 || uint64(len(d.Verdicts)) != d.Seal.IssuedThrough ||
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
