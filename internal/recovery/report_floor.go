package recovery

import (
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// T2, necessary length check only. One submission need not cover all
// streams. A longer prefix alone cannot establish equal frame contents
// or that all external witnesses have reported.
func checkReportFloors(assertions []segment.DurableAssertion, reports []Report) string {
	floor := make(map[record.OriginStream]uint64)
	for _, a := range assertions {
		floor[a.Stream] = max(floor[a.Stream], a.Through)
	}
	for _, r := range reports {
		end, ok := r.inspectedEnd()
		if !ok {
			return "report-prefix"
		}
		var through uint64
		if end != nil {
			through = end.Sequence
		}
		if through < floor[r.Stream] {
			return "short-asserted-durable"
		}
		for ref := range r.Frames {
			if ref.Sequence > through || ref.Sequence == through && (end == nil || ref != *end) {
				return "frame-outside-prefix"
			}
		}
	}
	return ""
}

// VerifiedThrough includes earlier reports that the successor proposes
// to append during INSTALLING. Follow their exact Last references to the
// actual inspected end. A new lifetime cannot have been its author.
func (r Report) inspectedEnd() (*record.NormalRef, bool) {
	p := r.Payload
	seen := map[record.Launch]bool{p.Old: true}
	for i := len(r.Prior) - 1; i >= 0; i-- {
		if p.Last == nil || p.Torn != nil {
			return nil, false
		}
		ref, err := record.NormalReference(r.Prior[i])
		if err != nil || ref != *p.Last || ref.Creator != p.Successor || ref.Stream != r.Stream {
			return nil, false
		}
		rec, err := record.DecodeNormal(r.Prior[i])
		q, ok := rec.Payload.(record.LifetimeReport)
		if err != nil || !ok || seen[q.Old] || q.Successor != p.Successor || q.Attempt != p.Attempt ||
			rec.Operation != p.Attempt || q.Authority != p.Authority || q.Exclusion != p.Exclusion {
			return nil, false
		}
		seen[q.Old] = true
		p = q
	}
	return p.Last, p.Last == nil || p.Last.Creator != p.Successor
}
