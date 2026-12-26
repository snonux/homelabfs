package transition

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Review of r15 slice 4d-6 (r15-one-order-4d6, 7d9ed378), my own attacks on C1 and V1 of
// my review of 4d-5. Report: REVIEW-r15-4d5.md, part 4.

// C1 in every order of three candidates and with every set of launches that build the one
// order. Whoever has it: with two or more both of the pair have it; with one it is B and A
// is the first of the others in the order of the candidates; with none nobody is chosen.
// The pair that is chosen verifies.
func TestLook4d6ThePairInEveryOrder(t *testing.T) {
	nodeC := fill[record.UUID](0xc1)
	all := []record.UUID{nodeA, nodeB, nodeC}
	orders := [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}
	for _, o := range orders {
		for set := range 8 {
			candidates := []record.UUID{all[o[0]], all[o[1]], all[o[2]]}
			has, count := map[record.UUID]bool{}, 0
			for i, node := range all {
				if has[node] = set&(1<<i) != 0; has[node] {
					count++
				}
			}
			what := fmt.Sprintf("order %v, set %03b", o, set)
			n := newNodes(t)
			m := orderMat(t, n, has, candidates...)
			out := choose(t, m)
			if count == 0 {
				if out.Hold != Waiting || len(out.Evidence) != 0 {
					t.Fatalf("%s: nobody builds the one order, and the outcome is %+v", what, out)
				}
				continue
			}
			p, ok := decodePair(SortEvidence(out.Evidence))
			if !ok || out.Hold != Running || p.A.Node == p.B.Node || !has[p.B.Node] {
				t.Fatalf("%s: pair %+v %v, outcome %+v", what, p, ok, out)
			}
			if count >= 2 && !has[p.A.Node] {
				t.Fatalf("%s: C1: two launches build the one order, and A does not", what)
			}
			if count == 1 {
				first := candidates[0]
				if first == p.B.Node {
					first = candidates[1]
				}
				if p.A.Node != first {
					t.Fatalf("%s: A is not the first of the others", what)
				}
			}
			if ok, err := m.Verify(context.Background(), Request{Step: stepOf(t, codeM1)}, SortEvidence(out.Evidence)); !ok || err != nil {
				t.Fatalf("%s: the chosen pair does not verify: %v, %v", what, ok, err)
			}
		}
	}
}

// lookDown are nodes of which one does not answer.
type lookDown struct {
	*nodes
	down  record.UUID
	asked int
}

func (l *lookDown) Status(ctx context.Context, node record.UUID) (NodeStatus, error) {
	l.asked++
	if node == l.down {
		return NodeStatus{}, errors.New("the node does not answer")
	}
	return l.nodes.Status(ctx, node)
}

// V1 with each change of each of the two, with the option: another launch, not ready, no
// disk, a lost property of B, a node that does not answer. None verifies; a node that does not answer is an error and no "no".
// A that loses the property still verifies: only B needs it. And D2: without the option
// the choice asks two candidates and the verification none.
func TestLook4d6ARecordedPairReadAgain(t *testing.T) {
	type change func(st *NodeStatus)
	other := func(st *NodeStatus) { st.Launch.Incarnation = fill[record.UUID](0x79) }
	unready := func(st *NodeStatus) { st.Ready = false }
	noDisk := func(st *NodeStatus) { st.Disk = record.UUID{} }
	lost := func(st *NodeStatus) { st.OneOrder = false }
	for _, c := range []struct {
		what     string
		node     record.UUID
		change   change
		verifies bool
	}{
		{"A is another launch", nodeA, other, false},
		{"A is not ready", nodeA, unready, false},
		{"A names no disk", nodeA, noDisk, false},
		{"A lost the property", nodeA, lost, true},
		{"B is another launch", nodeB, other, false},
		{"B is not ready", nodeB, unready, false},
		{"B names no disk", nodeB, noDisk, false},
		{"B lost the property", nodeB, lost, false},
	} {
		n := newNodes(t)
		m := orderMat(t, n, map[record.UUID]bool{nodeA: true, nodeB: true}, nodeA, nodeB)
		ev := SortEvidence(choose(t, m).Evidence)
		st := n.status[c.node]
		c.change(&st)
		n.status[c.node] = st
		ok, err := m.Verify(context.Background(), Request{Step: stepOf(t, codeM1)}, ev)
		if err != nil || ok != c.verifies {
			t.Fatalf("%s: verified %v, want %v (%v)", c.what, ok, c.verifies, err)
		}
	}
	for _, down := range []record.UUID{nodeA, nodeB} {
		l := &lookDown{nodes: newNodes(t), down: fill[record.UUID](0xee)}
		for node, st := range l.status {
			st.OneOrder = true
			l.status[node] = st
		}
		m, err := NewMaterialize(MaterializeConfig{Log: memLog{}, Nodes: l, Graphs: l.nodes, Candidates: []record.UUID{nodeA, nodeB}, OneOrder: true})
		if err != nil {
			t.Fatal(err)
		}
		ev := SortEvidence(choose(t, m).Evidence)
		l.down = down
		if ok, err := m.Verify(context.Background(), Request{Step: stepOf(t, codeM1)}, ev); ok || err == nil {
			t.Fatalf("a node of the pair does not answer: verified %v, %v", ok, err)
		}
	}
	nodeC := fill[record.UUID](0xc1)
	l := &lookDown{nodes: newNodes(t), down: nodeC}
	m, err := NewMaterialize(MaterializeConfig{Log: memLog{}, Nodes: l, Graphs: l.nodes, Candidates: []record.UUID{nodeA, nodeB, nodeC}})
	if err != nil {
		t.Fatal(err)
	}
	out, err := m.Perform(context.Background(), Request{Attempt: testAttempt, Step: stepOf(t, codeM1)})
	if err != nil || l.asked != 2 {
		t.Fatalf("D2: without the option the choice asked %d candidates: %v", l.asked, err)
	}
	if ok, err := m.Verify(context.Background(), Request{Step: stepOf(t, codeM1)}, SortEvidence(out.Evidence)); !ok || err != nil || l.asked != 2 {
		t.Fatalf("D2: without the option the verification asked a node (%d asks): %v, %v", l.asked, ok, err)
	}
}
