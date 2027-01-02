package normalnode

// The fourth node behind a takeover (docs/design/Fourth-node.md, slice 3c). The nodes are those of takeover_fourth_test.go.

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The sequencer, here A, says whether a launch of D is the first one. Without it nobody does. A launch that served before had its record there, and
// one that did not come so far had no right.
func TestTheFirstLaunchOfTheFourthNode(t *testing.T) {
	w := newFenceWorldOf(t, 2, 3, 4, 5)
	first := func(n *Node) (bool, error) {
		return n.takeover.fence.isFirst(t.Context(), w.hosts[5].auth, w.hosts[5].hash())
	}
	w.start(2)
	w.start(4)
	d := w.start(5)
	w.installs(d) // B and C have its record
	if _, err := first(d); !errors.Is(err, errFirst) {
		t.Fatalf("without the sequencer: %v", err)
	}
	w.stop[5]()
	d = w.start(5)
	w.start(3)
	for range 2 {
		if yes, err := first(d); !yes || err != nil {
			t.Fatalf("the launch before never came to the sequencer: %v %v", yes, err)
		}
		if got := w.joins(d); len(got) != 2 {
			t.Fatalf("D has the records %+v", got)
		}
	}
	w.stop[3]()
	if yes, err := first(d); !yes || err != nil {
		t.Fatalf("it does not change for a launch: %v %v", yes, err)
	}
	w.stop[5]()
	d = w.start(5)
	w.start(3)
	for range 2 {
		if yes, err := first(d); yes || err != nil {
			t.Fatalf("the sequencer knows the launch before: %v %v", yes, err)
		}
	}
}

// Of a node that a takeover gave up A takes requests of one launch only: the first one that says that it looked at its disk, if the node keeps no
// copy. Another authority begins anew.
func TestWhichLaunchOfTheFourthNodeAsks(t *testing.T) {
	a := newFenceWorldOf(t, 2, 3, 4, 5).host(2).auth
	r := &Replication{local: a.Sequencer, roles: &roleState{}, hash: record.Hash{1}, authority: &a}
	r.roles.inherited.Store(&succession{hash: r.hash, gone: goneOf(a, a, []record.Launch{{Node: id(2), Incarnation: id(92)}})})
	planned := errors.New("planned")
	s := &SessionCarrier{repl: r, planner: func(context.Context, record.NormalControl) (Planning, error) { return Planning{}, planned }}
	asks := func(node, launch byte, want error) {
		t.Helper()
		c := record.NormalControl{Header: record.ControlHeader{Sender: record.Launch{Node: id(node), Incarnation: id(launch)}}, Payload: record.Request{}}
		if err := s.request(t.Context(), c); !errors.Is(err, want) {
			t.Errorf("launch %d of node %d: %v", launch, node, err)
		}
	}
	says := func(node, launch byte) {
		at := id(launch + 100)
		r.sessions = map[record.UUID]*session{at: {peer: record.Launch{Node: id(node), Incarnation: id(launch)}, ready: true}}
		if err := r.peerChecked(at, r.earlierRule()); err != nil {
			t.Fatal(err)
		}
	}
	asks(5, 95, ErrKeepsCopies)
	says(5, 95)
	asks(5, 95, planned)
	asks(5, 96, ErrKeepsCopies)
	says(5, 96)
	asks(5, 96, ErrKeepsCopies)
	asks(5, 95, planned)
	says(2, 92)
	asks(2, 92, ErrKeepsCopies) // it keeps copies, and can be of a pair
	r.local = a.OwnerPartner
	r.claims = nil
	says(5, 95)
	if r.claimed(record.Launch{Node: id(5), Incarnation: id(95)}) {
		t.Error("a node that is not the sequencer takes requests")
	}
}
