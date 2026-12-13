package promotion

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/replication/delivery"
)

// fetchFixture: the selected graph is A's grants 1..3 and D's frames 1..2;
// the survey preserved A's stream on A's disk and D's on D's disk and, for
// D only, a copy at B. C is the lagging target.
func fetchFixture() FetchInput {
	graph := []record.NormalRef{ref(nodeA, 1, record.NormalGrantKind), ref(nodeA, 2, record.NormalGrantKind), ref(nodeA, 3, record.NormalGrantKind),
		ref(nodeD, 1, record.NormalFragmentKind), ref(nodeD, 2, record.NormalChoiceKind), ref(nodeC, 1, record.NormalChoiceKind)}
	var frames []delivery.Frame
	for _, r := range graph {
		frames = append(frames, delivery.Frame{Ref: r, Bytes: 10})
	}
	return FetchInput{Target: nodeC, Graph: graph,
		Sources: []record.SourceCoverage{
			{Stream: stream(nodeB), Holder: nodeB, Through: 9},
			{Stream: stream(nodeD), Holder: nodeB, Through: 2, Last: graph[4]},
			{Stream: stream(nodeD), Holder: nodeD, Through: 2, Last: graph[4]},
			{Stream: stream(nodeA), Holder: nodeA, Through: 3, Last: graph[2]},
			{Stream: stream(nodeC), Holder: nodeC, Through: 1, Last: graph[5]},
		},
		Delivery: delivery.Input{Volume: stream(nodeA).Volume, Replicas: []record.Launch{nodeC}, Frames: frames}}
}

// Without a receiver checkpoint the target's lag is UNKNOWN: it holds
// nothing it can prove, so every foreign stream is fetched from 1, from its
// creator when the creator preserved it. Its own stream is never fetched.
func TestPlanFetchFromSurveySources(t *testing.T) {
	p := PlanFetch(fetchFixture())
	want := []Fetch{
		{Stream: stream(nodeA), From: 1, Through: 3, Source: nodeA},
		{Stream: stream(nodeD), From: 1, Through: 2, Source: nodeD},
	}
	if p.Hold != transition.Running || !slices.Equal(p.Fetches, want) {
		t.Fatalf("plan %+v\nwant %+v", p, want)
	}
}

// A durable receiver checkpoint (delivery.Derive's discharged prefix) is
// what the target already holds; only the rest is fetched.
func TestPlanFetchStartsAfterTheCheckpoint(t *testing.T) {
	in := fetchFixture()
	last := ref(nodeA, 2, record.NormalGrantKind)
	cp := ref(nodeC, 2, record.NormalFrontierKind)
	in.Delivery.Frames = append(in.Delivery.Frames, delivery.Frame{Ref: cp, Bytes: 10})
	in.Delivery.Checkpoints = []delivery.Checkpoint{{Frame: cp, Frontier: record.NormalFrontier{Stream: stream(nodeA), Received: 2, Durable: 2,
		Sources: []record.SourceCoverage{{Stream: stream(nodeA), Holder: nodeC, Through: 2, Last: last}}}}}
	p := PlanFetch(in)
	if p.Hold != transition.Running || len(p.Fetches) != 2 || p.Fetches[0] != (Fetch{Stream: stream(nodeA), From: 3, Through: 3, Source: nodeA}) {
		t.Fatalf("plan %+v", p)
	}
	// Fully discharged: nothing to fetch for A's stream.
	in.Graph = in.Graph[:2]
	if p := PlanFetch(in); p.Hold != transition.Running || len(p.Fetches) != 0 {
		t.Fatalf("discharged plan %+v", p)
	}
}

// Without a creator copy the smallest other holder serves; a holder short
// of the needed prefix never does, and neither does the target itself.
func TestPlanFetchSourceChoice(t *testing.T) {
	in := fetchFixture()
	in.Sources = slices.DeleteFunc(in.Sources, func(s record.SourceCoverage) bool { return s.Holder == nodeD })
	p := PlanFetch(in)
	if p.Hold != transition.Running || len(p.Fetches) != 2 || p.Fetches[1].Source != nodeB {
		t.Fatalf("plan %+v", p)
	}
	for i := range in.Sources {
		if in.Sources[i].Stream == stream(nodeD) {
			in.Sources[i].Through = 1
		}
	}
	in.Sources = append(in.Sources, record.SourceCoverage{Stream: stream(nodeD), Holder: nodeC, Through: 2})
	if p := PlanFetch(in); p.Hold != transition.Waiting || p.Reason != ReasonFetchSource || p.Fetches != nil {
		t.Fatalf("short sources: %+v", p)
	}
}

// A byte conflict at the target quarantines; nothing is fetched over it.
func TestPlanFetchConflictQuarantines(t *testing.T) {
	in := fetchFixture()
	in.Delivery.Frames = append(in.Delivery.Frames, delivery.Frame{Ref: refSalt(nodeD, 2, record.NormalChoiceKind, "x"), Bytes: 10})
	if p := PlanFetch(in); p.Hold != transition.Quarantined || p.Reason != ReasonFetchConflict {
		t.Fatalf("plan %+v", p)
	}
}

func serveFixture() ServeInput {
	g := fetchFixture().Graph
	return ServeInput{Pair: Pair{A: nodeC, B: nodeB}, Graph: g, A: receipt(nodeC, g), B: receipt(nodeB, g), BReady: true, Applied: 7, Selected: 7}
}

// R04: workload I/O on the lagging A' opens only with the complete graph
// durable on it and on a distinct ready B', and the cut applied.
func TestServeGate(t *testing.T) {
	if ok, why := Serve(serveFixture()); !ok || why != "" {
		t.Fatalf("complete: %v %s", ok, why)
	}
	short := fetchFixture().Graph[1:]
	for name, tc := range map[string]struct {
		spoil func(*ServeInput)
		why   string
	}{
		"no pair":          {func(in *ServeInput) { in.Pair = Pair{Hold: transition.Waiting} }, GateNoPair},
		"same node":        {func(in *ServeInput) { in.Pair.B = relaunch(nodeC) }, GateNoPair},
		"A' fetch backlog": {func(in *ServeInput) { in.A = receipt(nodeC, short) }, GateFetchA},
		"A' receipt other": {func(in *ServeInput) { in.A = receipt(relaunch(nodeC), in.Graph) }, GateFetchA},
		"B' not ready":     {func(in *ServeInput) { in.BReady = false }, GatePartnerReady},
		"B' backlog":       {func(in *ServeInput) { in.B = receipt(nodeB, short) }, GateFetchB},
		"not applied":      {func(in *ServeInput) { in.Applied = 6 }, GateApply},
		"empty graph":      {func(in *ServeInput) { in.Graph = nil }, GateNoGraph},
	} {
		in := serveFixture()
		tc.spoil(&in)
		if ok, why := Serve(in); ok || why != tc.why {
			t.Errorf("%s: %v %q, want %q", name, ok, why, tc.why)
		}
	}
}
