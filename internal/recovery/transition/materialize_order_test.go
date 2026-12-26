package transition

import (
	"context"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The choice of B for runs (r15 slice 4d-5, first step; Transactions part 6, items 1 and
// 8). A launch says as a plain property that it builds both memory roles over one order.
// With MaterializeConfig.OneOrder the choice of the pair reads it for B; without it, the
// default, the choice is as it was.

// orderMat is a Materialize that asks for the property, over n and one more node C.
func orderMat(t *testing.T, n *nodes, has map[record.UUID]bool, candidates ...record.UUID) *Materialize {
	t.Helper()
	nodeC, launchC := fill[record.UUID](0xc1), record.Launch{Node: fill[record.UUID](0xc1), Incarnation: fill[record.UUID](0xc2)}
	n.status[nodeC] = NodeStatus{Launch: launchC, Disk: fill[record.UUID](0xc3), Ready: true}
	for node, st := range n.status {
		st.OneOrder = has[node]
		n.status[node] = st
	}
	m, err := NewMaterialize(MaterializeConfig{Log: memLog{}, Nodes: n, Graphs: n, Candidates: candidates, OneOrder: true})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func choose(t *testing.T, m *Materialize) Outcome {
	t.Helper()
	out, err := m.Perform(context.Background(), Request{Attempt: testAttempt, Step: stepOf(t, codeM1)})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// Without the option the property is not read: the first two eligible nodes are the pair,
// whatever they say of the one order.
func TestM1ByDefaultDoesNotReadTheOneOrder(t *testing.T) {
	n := newNodes(t)
	out := choose(t, newMat(t, n, memLog{}, nil, nodeA, nodeB))
	if p, ok := decodePair(SortEvidence(out.Evidence)); !ok || p.A != launchA || p.B != launchB || out.Hold != Running {
		t.Fatalf("%+v %v %+v", p, ok, out)
	}
}

// With the option B is an eligible launch that has the property. A stays the first eligible
// one if another has the property; if only the first has it, it is B and the second is A.
func TestM1ChoosesAsBALaunchThatBuildsTheOneOrder(t *testing.T) {
	nodeC := fill[record.UUID](0xc1)
	for name, c := range map[string]struct {
		has        map[record.UUID]bool
		candidates []record.UUID
		a, b       record.UUID
	}{
		"the second has it":                   {map[record.UUID]bool{nodeB: true}, []record.UUID{nodeA, nodeB, nodeC}, nodeA, nodeB},
		"only the third has it":               {map[record.UUID]bool{nodeC: true}, []record.UUID{nodeA, nodeB, nodeC}, nodeA, nodeC},
		"only the first has it":               {map[record.UUID]bool{nodeA: true}, []record.UUID{nodeA, nodeB, nodeC}, nodeB, nodeA},
		"all have it":                         {map[record.UUID]bool{nodeA: true, nodeB: true, nodeC: true}, []record.UUID{nodeA, nodeB, nodeC}, nodeA, nodeB},
		"the first and the third do":          {map[record.UUID]bool{nodeA: true, nodeC: true}, []record.UUID{nodeA, nodeB, nodeC}, nodeA, nodeC},
		"the one that has it is listed twice": {map[record.UUID]bool{nodeB: true}, []record.UUID{nodeB, nodeB, nodeA}, nodeA, nodeB},
	} {
		n := newNodes(t)
		m := orderMat(t, n, c.has, c.candidates...)
		out := choose(t, m)
		p, ok := decodePair(SortEvidence(out.Evidence))
		if !ok || out.Hold != Running || p.A.Node != c.a || p.B.Node != c.b {
			t.Fatalf("%s: pair %+v %v, outcome %+v", name, p, ok, out)
		}
		if ok, err := m.Verify(context.Background(), Request{Step: stepOf(t, codeM1)}, SortEvidence(out.Evidence)); !ok || err != nil {
			t.Fatalf("%s: the pair does not verify: %v", name, err)
		}
	}
}

// If no eligible launch has the property, or only one node is eligible beside it, nobody
// is chosen, and the reason says which of the two it is.
func TestM1WithoutALaunchThatBuildsTheOneOrderChoosesNobody(t *testing.T) {
	nodeC := fill[record.UUID](0xc1)
	for name, c := range map[string]struct {
		has    map[record.UUID]bool
		mutate func(*nodes)
		reason string
	}{
		"no launch has it": {nil, func(*nodes) {}, reasonOrder},
		"the one that has it is not ready": {map[record.UUID]bool{nodeC: true}, func(n *nodes) {
			st := n.status[nodeC]
			st.Ready = false
			n.status[nodeC] = st
		}, reasonOrder},
		"the one that has it is alone": {map[record.UUID]bool{nodeC: true}, func(n *nodes) {
			for _, node := range []record.UUID{nodeA, nodeB} {
				st := n.status[node]
				st.Ready = false
				n.status[node] = st
			}
		}, reasonPair},
	} {
		n := newNodes(t)
		m := orderMat(t, n, c.has, nodeA, nodeB, nodeC)
		c.mutate(n)
		if out := choose(t, m); out.Hold != Waiting || out.Reason != c.reason || len(out.Evidence) != 0 {
			t.Fatalf("%s: %+v", name, out)
		}
	}
}

// A recorded pair is read again with the option: its B must be the launch that answers
// now, and must still say that it builds the one order.
func TestM1VerifyRefusesAPairWhoseBDoesNotBuildTheOneOrder(t *testing.T) {
	for name, mutate := range map[string]func(*NodeStatus){
		"B lost the property":    func(st *NodeStatus) { st.OneOrder = false },
		"another launch answers": func(st *NodeStatus) { st.Launch.Incarnation = fill[record.UUID](0x77) },
	} {
		n := newNodes(t)
		m := orderMat(t, n, map[record.UUID]bool{nodeB: true}, nodeA, nodeB)
		ev := SortEvidence(choose(t, m).Evidence)
		st := n.status[nodeB]
		mutate(&st)
		n.status[nodeB] = st
		if ok, err := m.Verify(context.Background(), Request{Step: stepOf(t, codeM1)}, ev); ok || err != nil {
			t.Fatalf("%s: verified %v, %v", name, ok, err)
		}
	}
}

// C1 of the review of 4d-5. If two eligible launches build the one order, they are the
// pair, the first of them A: an A that does not build it would leave runs off although
// two others could order. If only one does, it is B, as before.
func TestM1PrefersAPairThatCanOrder(t *testing.T) {
	nodeC := fill[record.UUID](0xc1)
	for name, c := range map[string]struct {
		has        map[record.UUID]bool
		candidates []record.UUID
		a, b       record.UUID
	}{
		"the first does not, the two others do":  {map[record.UUID]bool{nodeB: true, nodeC: true}, []record.UUID{nodeA, nodeB, nodeC}, nodeB, nodeC},
		"the second does not, the two others do": {map[record.UUID]bool{nodeA: true, nodeC: true}, []record.UUID{nodeA, nodeB, nodeC}, nodeA, nodeC},
		"all three do":                           {map[record.UUID]bool{nodeA: true, nodeB: true, nodeC: true}, []record.UUID{nodeA, nodeB, nodeC}, nodeA, nodeB},
		"only the third does":                    {map[record.UUID]bool{nodeC: true}, []record.UUID{nodeA, nodeB, nodeC}, nodeA, nodeC},
	} {
		m := orderMat(t, newNodes(t), c.has, c.candidates...)
		p, ok := decodePair(SortEvidence(choose(t, m).Evidence))
		if !ok || p.A.Node != c.a || p.B.Node != c.b {
			t.Fatalf("%s: pair %+v %v", name, p, ok)
		}
	}
}

// V1 of the review of 4d-5. With the option a recorded pair is read again whole: each of
// A and B must be the launch that answers now and still eligible, and B must build the
// one order.
func TestM1VerifyReadsBothOfThePairAgain(t *testing.T) {
	for name, c := range map[string]struct {
		node   record.UUID
		mutate func(*NodeStatus)
	}{
		"B is not ready":               {nodeB, func(st *NodeStatus) { st.Ready = false }},
		"A is not ready":               {nodeA, func(st *NodeStatus) { st.Ready = false }},
		"another launch answers for A": {nodeA, func(st *NodeStatus) { st.Launch.Incarnation = fill[record.UUID](0x78) }},
		"B has no disk identity":       {nodeB, func(st *NodeStatus) { st.Disk = record.UUID{} }},
	} {
		n := newNodes(t)
		m := orderMat(t, n, map[record.UUID]bool{nodeB: true}, nodeA, nodeB)
		ev := SortEvidence(choose(t, m).Evidence)
		st := n.status[c.node]
		c.mutate(&st)
		n.status[c.node] = st
		if ok, err := m.Verify(context.Background(), Request{Step: stepOf(t, codeM1)}, ev); ok || err != nil {
			t.Fatalf("%s: verified %v, %v", name, ok, err)
		}
	}
}
