package retention

import (
	"bytes"
	"cmp"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func (c *calc) report() Report {
	r := Report{Lag: c.lag}
	for _, s := range c.order {
		sr := c.streamReport(s)
		r.Streams = append(r.Streams, sr)
		r.ReclaimableBytes += sr.ReclaimableBytes
		r.RetainedBytes += sr.RetainedBytes
		if sr.Oldest != 0 && (r.Oldest == nil || sr.OldestAge > r.Oldest.Age) {
			r.Oldest = &Position{Stream: sr.Stream, Sequence: sr.Oldest, Age: sr.OldestAge}
		}
	}
	r.Backlog = backlog(c)
	r.Backpressure = backpressure(c.in.Capacity, c.in.Queues, distinctLaunches(c.in.Delivery.Replicas))
	slices.SortFunc(c.reasons, compareReason)
	r.Reasons = c.reasons
	return r
}

// streamReport selects the reclaimable segment prefix: closed, wholly below
// Keep and outside the safety window.
func (c *calc) streamReport(s *streamState) StreamReport {
	sr := StreamReport{Stream: s.stream, Keep: s.keep, Blocked: s.blocked || c.global}
	if sr.Blocked {
		sr.Keep = 1
	}
	w := c.in.Window
	reclaiming := !sr.Blocked
	for _, g := range s.segs {
		if reclaiming && g.Closed && g.Last < sr.Keep {
			if g.Last+w.Frames < sr.Keep && (w.Age == 0 || c.in.Now.Sub(g.ClosedAt) >= w.Age) {
				sr.Reclaimable = append(sr.Reclaimable, g)
				sr.ReclaimThrough, sr.ReclaimableBytes = g.Last, sr.ReclaimableBytes+g.Bytes
				continue
			}
			c.reasons = append(c.reasons, Reason{Category: CategoryWindow, Stream: s.stream, Keep: g.First, Detail: "inside the safety window"})
		}
		reclaiming = false
		if sr.Oldest == 0 {
			sr.Oldest, sr.OldestAge = g.First, c.in.Now.Sub(g.FirstAt)
		}
		sr.RetainedBytes += g.Bytes
	}
	return sr
}

// backlog totals BytesBehind per replica launch over every lag entry.
func backlog(c *calc) []ReplicaBacklog {
	var out []ReplicaBacklog
	for _, r := range distinctLaunches(c.in.Delivery.Replicas) {
		b := ReplicaBacklog{Replica: r}
		for _, l := range c.lag {
			if l.Replica == r {
				b.BytesBehind += l.BytesBehind
			}
		}
		out = append(out, b)
	}
	return out
}

func distinctLaunches(ls []record.Launch) []record.Launch {
	out := slices.Clone(ls)
	slices.SortFunc(out, compareLaunch)
	return slices.Compact(out)
}

func compareUUID(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) }

func compareLaunch(a, b record.Launch) int {
	return cmp.Or(compareUUID(a.Node, b.Node), compareUUID(a.Incarnation, b.Incarnation))
}

func compareStream(a, b record.OriginStream) int {
	return cmp.Or(compareUUID(a.Cluster, b.Cluster), compareUUID(a.Volume, b.Volume),
		compareUUID(a.Generation, b.Generation), compareUUID(a.Configuration, b.Configuration),
		cmp.Compare(a.Epoch, b.Epoch), compareUUID(a.Origin, b.Origin), compareUUID(a.Journal, b.Journal))
}

func compareSegment(a, b Segment) int {
	return cmp.Or(cmp.Compare(a.First, b.First), cmp.Compare(a.Last, b.Last), cmp.Compare(a.Bytes, b.Bytes),
		boolCompare(a.Closed, b.Closed), a.FirstAt.Compare(b.FirstAt), a.ClosedAt.Compare(b.ClosedAt))
}

func compareReason(a, b Reason) int {
	return cmp.Or(compareStream(a.Stream, b.Stream), cmp.Compare(a.Category, b.Category),
		compareLaunch(a.Replica, b.Replica), cmp.Compare(a.ID, b.ID), cmp.Compare(a.Keep, b.Keep),
		boolCompare(a.Unknown, b.Unknown), cmp.Compare(a.Detail, b.Detail))
}

func boolCompare(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}
