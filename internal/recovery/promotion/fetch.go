package promotion

import (
	"bytes"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/replication/delivery"
)

// Hold reasons of PlanFetch.
const (
	ReasonFetchSource   = "fetch-source"   // no other holder preserved the needed prefix
	ReasonFetchConflict = "fetch-conflict" // delivery.Derive reports a byte conflict at the target
)

// Reasons Serve keeps the lagging A' gated.
const (
	GateNoPair       = "no-pair"
	GateNoGraph      = "no-graph"
	GateFetchA       = "graph-not-durable-a"
	GatePartnerReady = "partner-not-ready"
	GateFetchB       = "graph-not-durable-b"
	GateApply        = "not-applied"
)

// FetchInput is one target's fetch question: the complete selected graph,
// the survey's preserved durable prefixes, and the durable delivery evidence
// of the volume. The target should be among Delivery.Replicas; without a lag
// entry it is taken to hold nothing.
type FetchInput struct {
	Target   record.Launch
	Graph    []record.NormalRef
	Sources  []record.SourceCoverage
	Delivery delivery.Input
}

// Fetch is one contiguous range of one stream to copy from Source.
type Fetch struct {
	Stream        record.OriginStream
	From, Through uint64
	Source        record.Launch
}

// FetchPlan is PlanFetch's answer, sorted by stream.
type FetchPlan struct {
	Fetches []Fetch
	Hold    transition.Hold
	Reason  string
}

// PlanFetch is the R04 fetch plan: for every stream of the graph that the
// target does not create, the target holds only delivery.Derive's verified
// discharged prefix (UNKNOWN, LOST and UNAVAILABLE hold nothing) and fetches
// the rest through the graph's last frame of that stream from one survey
// source that preserved it: the creator when it did, else the smallest other
// holder node. Never the target itself, and never a holder short of it.
func PlanFetch(in FetchInput) FetchPlan {
	need := map[record.OriginStream]uint64{}
	for _, r := range in.Graph {
		if r.Stream.Origin != in.Target.Node {
			need[r.Stream] = max(need[r.Stream], r.Sequence)
		}
	}
	held, conflict := heldPrefixes(in)
	streams := make([]record.OriginStream, 0, len(need))
	for s := range need {
		streams = append(streams, s)
	}
	slices.SortFunc(streams, cmpStream)
	var out []Fetch
	for _, s := range streams {
		if conflict[s] {
			return FetchPlan{Hold: transition.Quarantined, Reason: ReasonFetchConflict}
		}
		if held[s] >= need[s] {
			continue
		}
		src, ok := source(in, s, need[s])
		if !ok {
			return FetchPlan{Hold: transition.Waiting, Reason: ReasonFetchSource}
		}
		out = append(out, Fetch{Stream: s, From: held[s] + 1, Through: need[s], Source: src})
	}
	return FetchPlan{Fetches: out}
}

// heldPrefixes reads the target's verified prefixes from delivery.Derive.
func heldPrefixes(in FetchInput) (map[record.OriginStream]uint64, map[record.OriginStream]bool) {
	held, conflict := map[record.OriginStream]uint64{}, map[record.OriginStream]bool{}
	for _, l := range delivery.Derive(in.Delivery).Lag {
		if l.Replica != in.Target {
			continue
		}
		switch l.State {
		case delivery.StateConflict:
			conflict[l.Stream] = true
		case delivery.StateCurrent, delivery.StateBehind, delivery.StateHole:
			held[l.Stream] = l.Through
		}
	}
	return held, conflict
}

func source(in FetchInput, s record.OriginStream, through uint64) (record.Launch, bool) {
	var best *record.SourceCoverage
	for i, c := range in.Sources {
		if c.Stream != s || c.Through < through || c.Holder.Node == in.Target.Node {
			continue
		}
		creator := c.Holder.Node == s.Origin
		switch {
		case best == nil:
		case creator && best.Holder.Node != s.Origin:
		case !creator && best.Holder.Node == s.Origin:
			continue
		case bytes.Compare(c.Holder.Node[:], best.Holder.Node[:]) >= 0:
			continue
		}
		best = &in.Sources[i]
	}
	if best == nil {
		return record.Launch{}, false
	}
	return best.Holder, true
}

// ServeInput is the serving question of the lagging A'. A and B are the durable
// receipts read back from A' and B'; Applied is the local apply
// position of A' and Selected the last serial of the selected cut.
type ServeInput struct {
	Pair              Pair
	Graph             []record.NormalRef
	A, B              transition.Receipt
	BReady            bool
	Applied, Selected uint64
}

// Serve is the R04 gate: workload I/O on A' opens only when the pair is
// distinct, the complete graph is durable on A' (its exact launch), a ready
// B' durably holds it too, and A' has applied the cut. Ranking never waives
// any of it. The second result names the first missing condition.
func Serve(in ServeInput) (bool, string) {
	switch {
	case !in.Pair.Ready() || in.Pair.A.Node == in.Pair.B.Node:
		return false, GateNoPair
	case len(in.Graph) == 0:
		return false, GateNoGraph
	case in.A.Holder != in.Pair.A || !holdsAll(in.A.Durable, in.Graph):
		return false, GateFetchA
	case !in.BReady:
		return false, GatePartnerReady
	case in.B.Holder != in.Pair.B || !holdsAll(in.B.Durable, in.Graph):
		return false, GateFetchB
	case in.Applied < in.Selected:
		return false, GateApply
	}
	return true, ""
}
