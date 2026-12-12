package transition

import (
	"context"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// memLog is a Recorded built by hand for the unit tests.
type memLog []Record

func (m memLog) Records() []Record { return m }

func completeRecord(code uint16, instance *record.UUID, ev []Evidence) Record {
	return Record{Type: TypeComplete, Step: code, Instance: instance, Evidence: SortEvidence(ev)}
}

func stepOf(t *testing.T, code uint16) Step {
	st, ok := StepByCode(code)
	if !ok {
		t.Fatalf("no step %d", code)
	}
	return st
}

func newMat(t *testing.T, n *nodes, log Recorded, floors []Floor, candidates ...record.UUID) *Materialize {
	t.Helper()
	m, err := NewMaterialize(MaterializeConfig{Log: log, Nodes: n, Graphs: n, Candidates: candidates, Floors: floors})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestM1ChoosesDistinctEligiblePair(t *testing.T) {
	n := newNodes(t)
	m := newMat(t, n, memLog{}, nil, nodeA, nodeA, nodeB)
	out, err := m.Perform(context.Background(), Request{Attempt: testAttempt, Step: stepOf(t, codeM1)})
	if err != nil || out.Hold != Running {
		t.Fatalf("%v %+v", err, out)
	}
	p, ok := decodePair(SortEvidence(out.Evidence))
	if !ok || p.A != launchA || p.B != launchB {
		t.Fatalf("pair %+v %v", p, ok)
	}
	if ok, _ := m.Verify(context.Background(), Request{Step: stepOf(t, codeM1)}, SortEvidence(out.Evidence)); !ok {
		t.Fatal("pair evidence does not verify")
	}
}

func TestM1RefusesBEqualsAAndShorterNewDisk(t *testing.T) {
	recorded := []record.SourceCoverage{{Stream: rc12Stream(nodeB), Holder: launchB, Through: 9}}
	for name, c := range map[string]struct {
		candidates []record.UUID
		mutate     func(n *nodes)
	}{
		"only one node (B == A)": {[]record.UUID{nodeA, nodeA}, func(*nodes) {}},
		"shorter disk with a new UUID": {[]record.UUID{nodeA, nodeB}, func(n *nodes) {
			st := n.status[nodeB]
			st.Disk = fill[record.UUID](0x99) // new disk identity
			st.Sources = []record.SourceCoverage{{Stream: rc12Stream(nodeB), Holder: launchB, Through: 4}}
			n.status[nodeB] = st
		}},
		"not RecoveryReady": {[]record.UUID{nodeA, nodeB}, func(n *nodes) {
			st := n.status[nodeB]
			st.Ready = false
			n.status[nodeB] = st
		}},
		"answer from another node": {[]record.UUID{nodeA, nodeB}, func(n *nodes) {
			st := n.status[nodeB]
			st.Launch = launchA
			n.status[nodeB] = st
		}},
	} {
		t.Run(name, func(t *testing.T) {
			n := newNodes(t)
			st := n.status[nodeB]
			st.Sources = recorded
			n.status[nodeB] = st
			c.mutate(n)
			m := newMat(t, n, memLog{}, []Floor{{Node: nodeB, Disk: diskB, Sources: recorded}}, c.candidates...)
			out, err := m.Perform(context.Background(), Request{Attempt: testAttempt, Step: stepOf(t, codeM1)})
			if err != nil || out.Hold != Waiting || out.Reason != reasonPair {
				t.Fatalf("%v %+v", err, out)
			}
		})
	}
	// A new disk UUID with the recorded prefix intact stays eligible.
	n := newNodes(t)
	st := n.status[nodeB]
	st.Disk, st.Sources = fill[record.UUID](0x99), recorded
	n.status[nodeB] = st
	m := newMat(t, n, memLog{}, []Floor{{Node: nodeB, Disk: diskB, Sources: recorded}}, nodeA, nodeB)
	if out, err := m.Perform(context.Background(), Request{Attempt: testAttempt, Step: stepOf(t, codeM1)}); err != nil || out.Hold != Running {
		t.Fatalf("intact new disk refused: %v %+v", err, out)
	}
}

func pairLog(p Pair) memLog {
	return memLog{completeRecord(codeM1, nil, pairEvidence(p))}
}

func TestM2RefusesAppliedMaximaOnlyReceipt(t *testing.T) {
	n := newNodes(t)
	n.appliedOK = true
	m := newMat(t, n, pairLog(Pair{launchA, launchB}), nil)
	out, err := m.Perform(context.Background(), Request{Attempt: testAttempt, Step: stepOf(t, codeM2), Instance: &nodeA})
	if err != nil || out.Hold != Waiting || out.Reason != "receipt:M2" {
		t.Fatalf("applied maxima accepted: %v %+v", err, out)
	}
}

func TestM2RefusesReceiptOfAnotherIncarnation(t *testing.T) {
	n := newNodes(t)
	n.current[nodeA] = record.Launch{Node: nodeA, Incarnation: fill[record.UUID](0x68)} // A restarted after M1
	m := newMat(t, n, pairLog(Pair{launchA, launchB}), nil)
	out, err := m.Perform(context.Background(), Request{Attempt: testAttempt, Step: stepOf(t, codeM2), Instance: &nodeA})
	if err != nil || out.Hold != Waiting {
		t.Fatalf("receipt of another incarnation accepted: %v %+v", err, out)
	}
}

func TestM2DurableReceiptVerifiesByReadBack(t *testing.T) {
	n := newNodes(t)
	m := newMat(t, n, pairLog(Pair{launchA, launchB}), nil)
	r := Request{Attempt: testAttempt, Step: stepOf(t, codeM2), Instance: &nodeA}
	out, err := m.Perform(context.Background(), r)
	if err != nil || out.Hold != Running || len(out.Evidence) != 2 {
		t.Fatalf("%v %+v", err, out)
	}
	ev := SortEvidence(out.Evidence)
	if ok, err := m.Verify(context.Background(), r, ev); !ok || err != nil {
		t.Fatalf("receipt does not verify: %v", err)
	}
	// The participant losing the frame (no durable receipt for the key)
	// fails verification: a missing receipt is never completion.
	delete(n.receipts, keyFor(r))
	if ok, _ := m.Verify(context.Background(), r, ev); ok {
		t.Fatal("verified without a receipt")
	}
}

func TestM3RefusesRecordedPairOnOneNode(t *testing.T) {
	n := newNodes(t)
	same := record.Launch{Node: nodeA, Incarnation: fill[record.UUID](0x69)}
	m := newMat(t, n, pairLog(Pair{launchA, same}), nil)
	out, err := m.Perform(context.Background(), Request{Attempt: testAttempt, Step: stepOf(t, codeM3), Instance: &nodeA})
	if err != nil || out.Hold != Quarantined || out.Reason != reasonDistinct {
		t.Fatalf("B == A written: %v %+v", err, out)
	}
	if ok, _ := m.Verify(context.Background(), Request{Step: stepOf(t, codeM1)}, SortEvidence(pairEvidence(Pair{launchA, same}))); ok {
		t.Fatal("pair on one node verified")
	}
}

func TestM4QuarantinesDifferentViewDigests(t *testing.T) {
	n := newNodes(t)
	n.views[nodeB] = record.Hash{9}
	log := pairLog(Pair{launchA, launchB})
	m := newMat(t, n, log, nil)
	out, err := m.Perform(context.Background(), Request{Attempt: testAttempt, Step: stepOf(t, codeM4), Instance: &nodeA})
	if err != nil || out.Hold != Running {
		t.Fatal(err, out)
	}
	log = append(log, completeRecord(codeM4, &nodeA, out.Evidence))
	m = newMat(t, n, log, nil)
	out, err = m.Perform(context.Background(), Request{Attempt: testAttempt, Step: stepOf(t, codeM4), Instance: &nodeB})
	if err != nil || out.Hold != Quarantined || out.Reason != reasonView {
		t.Fatalf("different views accepted: %v %+v", err, out)
	}
}

func TestRefLocatorRoundTrip(t *testing.T) {
	ref := record.NormalRef{Stream: rc12Stream(nodeA), Sequence: 5, Creator: launchA, Kind: record.NormalRecoveryKind, SHA256: record.Hash{1, 2}}
	back, ok := decodeRef(encodeRef(ref))
	if !ok || back != ref || len(encodeRef(ref)) != 178 {
		t.Fatalf("%+v %v", back, ok)
	}
	if _, ok := decodeRef(encodeRef(ref)[:177]); ok {
		t.Fatal("short locator decoded")
	}
}

// Review round 1: a receipt whose Holder is another incarnation is refused
// even when its recovery frame names the chosen launch as creator.
func TestM2RefusesReceiptHolderMismatch(t *testing.T) {
	n := newNodes(t)
	other := record.Launch{Node: nodeA, Incarnation: fill[record.UUID](0x68)}
	m := newMat(t, n, pairLog(Pair{launchA, launchB}), nil)
	r := Request{Attempt: testAttempt, Step: stepOf(t, codeM2), Instance: &nodeA}
	out, err := m.Perform(context.Background(), r)
	if err != nil || out.Hold != Running {
		t.Fatal(err, out)
	}
	rc := n.receipts[keyFor(r)]
	if rc.Recovery.Creator != launchA {
		t.Fatal("fixture: recovery not created by A")
	}
	rc.Holder = other
	n.receipts[keyFor(r)] = rc
	if out, err := m.Perform(context.Background(), r); err != nil || out.Hold != Waiting || out.Reason != "receipt:M2" {
		t.Fatalf("holder mismatch accepted: %v %+v", err, out)
	}
	if ok, _ := m.Verify(context.Background(), r, SortEvidence(out.Evidence)); ok {
		t.Fatal("holder mismatch verified")
	}
}
