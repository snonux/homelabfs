package metrics

import (
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/placement/count"
)

// collectPlacement emits the original request counters and the D10 placement
// families (Observability.md, "Original request counts and D10 placement
// counters").
func collectPlacement(b *builder, volume record.UUID, src *PlacementSource) error {
	if src == nil {
		return nil
	}
	for _, r := range src.Requests {
		if r.Kind.String() == "" || !r.Origin.Valid() {
			return invalid("request total %+v", r)
		}
		b.addOrigin(famRequests, r.Origin, opSum, float64(r.Total), Label{"kind", r.Kind.String()})
	}
	if src.Round != nil {
		windowFamilies(b, volume, *src.Round, src.Window)
	}
	for i := 1; i < len(incompleteNames); i++ {
		b.add(famIncomplete, opSum, float64(src.Incomplete[IncompleteReason(i)]), Label{"reason", incompleteNames[i]})
	}
	for i := 1; i < len(rejectNames); i++ {
		b.add(famRejected, opSum, float64(src.Rejected[RejectReason(i)]), Label{"reason", rejectNames[i]})
	}
	if src.Dedup != nil {
		b.add(famDedupEntries, opMax, float64(src.Dedup.Entries))
		b.add(famDedupLimit, opMax, float64(src.Dedup.Limit))
	}
	if src.Confirmations != nil {
		b.add(famConfirmations, opMax, float64(*src.Confirmations))
	}
	if src.Preferred != nil {
		for _, o := range b.origins {
			b.addOrigin(famPreferred, o, opMax, boolValue(o == *src.Preferred))
		}
		b.addOrigin(famPreferred, *src.Preferred, opMax, 1)
	}
	return nil
}

// windowFamilies reports, per installed host of the round, whether its
// window is complete, and the host's requests charged to this volume only
// when it is: the round has no cause for the host and its accepted summary
// is COMPLETE or CONTINUED with no flagged bucket.
func windowFamilies(b *builder, volume record.UUID, round count.Round, window []count.Summary) {
	for _, h := range round.Counts {
		sum, ok := hostWindow(volume, h.Node, window)
		ok = ok && round.Causes[h.Node] == 0
		b.addOrigin(famWindowComplete, h.Node, opMin, boolValue(ok))
		if ok {
			b.addOrigin(famWindowRequests, h.Node, opSum, float64(sum))
		} else {
			b.poisonOrigin(famWindowRequests, h.Node)
		}
	}
}

func hostWindow(volume, node record.UUID, window []count.Summary) (uint64, bool) {
	found := 0
	var sum uint64
	clean := true
	for _, s := range window {
		if s.Header.Sender.Node != node {
			continue
		}
		found++
		clean = clean && s.Continuity != count.Incomplete
		for _, bk := range s.Buckets {
			clean = clean && bk.Flags == 0
			for _, v := range bk.Volumes {
				if v.Volume == volume {
					sum += uint64(v.Requests)
				}
			}
		}
	}
	return sum, found == 1 && clean
}
