package exit

import (
	"context"
	"errors"
	"testing"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/rejoin"
)

// Sim M02 (Emergency.md "Final barrier, coordination and explicit exit",
// l.676-683; Emergency-format.md D7 exclusion set): after exit an unbarred
// known member rejoins automatically through the RC15 rejoin machine, and a
// barred member is refused before the machine starts, in every role, after
// restart and whatever authority or epoch it presents.
//
// Under D7 every member of S outside the exit pair is barred, so the
// unbarred known member is a pair node returning in a new launch: node 55
// held A in the pre-emergency normal3 authority (old launch 55/88), was the
// recovery-only peer and is B after exit; it restarts after exit (launch
// 55/5a) and its pre-emergency streams rejoin against the exit successor.
// Its successor B role in launch 55/58 is replaced only by a later normal
// transition (not EM16's).

// exited runs the exit to completion and returns the world.
func exited(t *testing.T) *world {
	t.Helper()
	w := newWorld(t)
	c := w.controller()
	w.start(c)
	if err := c.Run(t.Context()); err != nil {
		t.Fatalf("exit: %v", err)
	}
	return w
}

func TestM02UnbarredMemberRejoinsAutomatically(t *testing.T) {
	w := exited(t)
	succ := w.successor()
	self := record.Launch{Node: rid(nodeB), Incarnation: rid(0x5a)}
	old := record.Launch{Node: rid(nodeB), Incarnation: rid(0x88)}
	rj, err := w.participant(nodeA).Rejoin(t.Context(), rejoin.Entry{Self: self, Old: old, Former: rejoin.FormerSequencer, Successor: succ})
	if err != nil {
		t.Fatalf("unbarred member refused: %v", err)
	}
	if rj.State() != rejoin.Recovering || rj.Serving() {
		t.Fatalf("returning member state %v serving %v", rj.State(), rj.Serving())
	}
	if err := rj.Classify(); err != nil {
		t.Fatal(err)
	}
	if err := rj.Preserve(t.Context(), func(context.Context, rejoin.Plan) error { return nil }); err != nil {
		t.Fatal(err)
	}
	passes := 0
	for rj.State() != rejoin.Replica {
		if err := rj.CatchUp(t.Context(), func(context.Context) (bool, error) { passes++; return passes == 2, nil }); err != nil {
			t.Fatal(err)
		}
	}
	if err := rj.Eligible(rejoin.RoleReplica); err != nil {
		t.Fatalf("caught-up member not an eligible replica: %v", err)
	}
	if !errors.Is(rj.Eligible(rejoin.RoleSequencer), rejoin.ErrNoFailback) {
		t.Fatal("returning former A may reclaim A (automatic failback)")
	}
	if err := w.participant(nodeA).Admit(t.Context(), self); err != nil {
		t.Fatalf("unbarred launch refused at admission: %v", err)
	}
}

func TestM02BarredMemberRefused(t *testing.T) {
	w := exited(t)
	succ := w.successor()
	for _, node := range []byte{nodeC, nodeW} {
		self := record.Launch{Node: rid(node), Incarnation: rid(node + 3)}
		old := record.Launch{Node: rid(node), Incarnation: rid(node + 2)}
		e := rejoin.Entry{Self: self, Old: old, Former: rejoin.FormerPartner, Successor: succ}
		// The rejoin machine alone would start: the refusal is the bar.
		if _, err := rejoin.Begin(e); err != nil {
			t.Fatalf("fixture: rejoin machine refuses %x by itself: %v", node, err)
		}
		for _, n := range []byte{nodeA, nodeB} {
			p := w.participant(n)
			if _, err := p.Rejoin(t.Context(), e); !errors.Is(err, ErrBarred) {
				t.Fatalf("barred %x rejoined at %x: %v", node, n, err)
			}
			wantErr(t, p.Admit(t.Context(), self), ErrBarred)
		}
		// The installed authorizer refuses the barred launch in every role.
		if role := w.authz[id(nodeA)].Permitted(self); role != 0 {
			t.Fatalf("barred %x permitted role %v", node, role)
		}
		wantErr(t, barredAuthz{w.authz[id(nodeA)], []em.UUID{id(node)}}.ExpectIncarnation(self), ErrBarred)
	}
	// A restart of both pair nodes, a larger epoch and a fresh coordination
	// lineage never shrink the exclusion set.
	w.startNode(launch(nodeA, 0x7b, 0x7c))
	w.startNode(launch(nodeB, 0x5a, 0x5b))
	succ.Volumes[0].Epoch += 10
	succ.Registry = rid(0x0e)
	self := record.Launch{Node: rid(nodeC), Incarnation: rid(0x6c)}
	e := rejoin.Entry{Self: self, Old: record.Launch{Node: rid(nodeC), Incarnation: rid(0x68)}, Former: rejoin.FormerPartner, Successor: succ}
	for _, n := range []byte{nodeA, nodeB} {
		if _, err := w.participant(n).Rejoin(t.Context(), e); !errors.Is(err, ErrBarred) {
			t.Fatalf("bar lost after restart at %x: %v", n, err)
		}
	}
	s, err := w.stores[id(nodeA)].Load(t.Context())
	if err != nil || len(s.Barred) != 2 {
		t.Fatalf("durable exclusion set %x %v", s.Barred, err)
	}
}
