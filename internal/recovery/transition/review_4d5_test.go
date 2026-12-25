package transition

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Review of r15 slice 4d-5 (r15-one-order-4d5, 59429581), my own attacks on the choice of B.
// Report: REVIEW-r15-4d5.md on r15-review-4d4g. A test that shows a finding logs it and
// says "cured" once it no longer occurs.

// A pair that cannot order. With the option B has the property, and A is the first
// eligible launch whatever it says. So with two launches that build the one order and a
// first one that does not, the pair has an A without it, where a pair of the two others
// could order (C1). The test asks only what must hold: B has the property, the nodes
// differ, and the pair verifies.
func TestLook4d5APairWhoseADoesNotBuildTheOneOrder(t *testing.T) {
	nodeC := fill[record.UUID](0xc1)
	n := newNodes(t)
	m := orderMat(t, n, map[record.UUID]bool{nodeB: true, nodeC: true}, nodeA, nodeB, nodeC)
	out := choose(t, m)
	p, ok := decodePair(SortEvidence(out.Evidence))
	if !ok || out.Hold != Running || p.A.Node == p.B.Node || !n.status[p.B.Node].OneOrder {
		t.Fatalf("pair %+v %v, outcome %+v", p, ok, out)
	}
	if n.status[p.A.Node].OneOrder {
		t.Log("C1 is cured: with two launches that build the one order A is one of them")
		return
	}
	t.Logf("C1: two launches build the one order, and the pair is A on node %x, which does not, and B on node %x", p.A.Node[:2], p.B.Node[:2])
}

// A recorded pair against the launches that answer now, with the option. B is asked
// again: another launch, a lost property and a node that does not answer are all no
// verified pair. What is not asked again is logged (V1): A's launch, and whether B is
// still eligible.
func TestLook4d5ARecordedPairAndTheLaunchesThatAnswer(t *testing.T) {
	recorded := func() (*nodes, *Materialize, []Evidence) {
		n := newNodes(t)
		m := orderMat(t, n, map[record.UUID]bool{nodeB: true}, nodeA, nodeB)
		return n, m, SortEvidence(choose(t, m).Evidence)
	}
	verify := func(m *Materialize, ev []Evidence) (bool, error) {
		return m.Verify(context.Background(), Request{Step: stepOf(t, codeM1)}, ev)
	}
	n, m, ev := recorded()
	if ok, err := verify(m, ev); !ok || err != nil {
		t.Fatalf("unchanged: %v, %v", ok, err)
	}
	delete(n.status, nodeB)
	if ok, err := verify(m, ev); ok {
		t.Fatalf("B's node does not answer and the pair verifies (%v)", err)
	}

	n, m, ev = recorded()
	st := n.status[nodeB]
	st.Ready = false
	n.status[nodeB] = st
	notReady, err := verify(m, ev)
	if err != nil {
		t.Fatal(err)
	}

	n, m, ev = recorded()
	st = n.status[nodeA]
	st.Launch.Incarnation = fill[record.UUID](0x78)
	n.status[nodeA] = st
	otherA, err := verify(m, ev)
	if err != nil {
		t.Fatal(err)
	}
	if !notReady && !otherA {
		t.Log("V1 is cured: a pair whose B is not ready, or whose A is another launch now, does not verify")
		return
	}
	t.Logf("V1: with the option a recorded pair verifies although B is no longer ready: %v; although another launch answers for A's node: %v", notReady, otherA)
}

// lookNodes are nodes of which one does not answer, and which count the asks.
type lookNodes struct {
	*nodes
	down  record.UUID
	asked []record.UUID
}

func (l *lookNodes) Status(ctx context.Context, node record.UUID) (NodeStatus, error) {
	l.asked = append(l.asked, node)
	if node == l.down {
		return NodeStatus{}, errors.New("the node does not answer")
	}
	return l.nodes.Status(ctx, node)
}

// The default choice with a third candidate that does not answer. Before the slice the
// choice ended at the second eligible launch and never asked the third. If it asks every
// candidate now, a node that is down behind two that are ready fails the choice, without
// the option too (D2).
func TestLook4d5TheDefaultChoiceAndACandidateThatIsDown(t *testing.T) {
	nodeC := fill[record.UUID](0xc1)
	l := &lookNodes{nodes: newNodes(t), down: nodeC}
	m, err := NewMaterialize(MaterializeConfig{Log: memLog{}, Nodes: l, Graphs: l.nodes, Candidates: []record.UUID{nodeA, nodeB, nodeC}})
	if err != nil {
		t.Fatal(err)
	}
	out, err := m.Perform(context.Background(), Request{Attempt: testAttempt, Step: stepOf(t, codeM1)})
	if err == nil {
		p, ok := decodePair(SortEvidence(out.Evidence))
		if !ok || p.A != launchA || p.B != launchB {
			t.Fatalf("the default pair: %+v %v", p, ok)
		}
		t.Logf("D2 is cured: the default choice asked %d candidates and took the first two", len(l.asked))
		return
	}
	t.Logf("D2: by default the choice now asks all %d candidates, and with the third one down it says: %v; before the slice it chose the first two", len(l.asked), err)
}

// Without the option nothing of the property is read, in the choice and in the
// verification: a pair whose B says no, and one whose B is another launch now, verify as
// before the slice, and the node's status is not asked at all.
func TestLook4d5WithoutTheOptionNothingIsAsked(t *testing.T) {
	n := newNodes(t)
	m := newMat(t, n, memLog{}, nil, nodeA, nodeB)
	ev := SortEvidence(choose(t, m).Evidence)
	for node := range n.status {
		delete(n.status, node) // an ask would find no launch now
	}
	ok, err := m.Verify(context.Background(), Request{Step: stepOf(t, codeM1)}, ev)
	if !ok || err != nil {
		t.Fatalf("by default the verification of a pair asks a node: %v, %v", ok, errors.Join(err))
	}
}
