package etcdgate

import (
	"encoding/hex"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// L2 of a rollback (task or3) is an attempt like every other one to the gate: a daemon that serves the old authority stops for
// good, by the reservation. A daemon of the new authority waits for L7 and then opens.
func TestARollbackEndsTheGate(t *testing.T) {
	w := newWorld(t).opened()
	policy, err := w.reader.GetPolicy(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	look, err := w.reader.GateLook(t.Context(), id(5), id(4))
	if err != nil {
		t.Fatal(err)
	}
	h := cluster.History{Generation: id(51), Configuration: id(52), Epoch: 2, CoordinatorTerm: 1}
	next := authorityOf(2, 3, h)
	fresh := newWorld(t)
	fresh.etcd, fresh.reader, fresh.recorder = w.etcd, w.reader, w.recorder
	fresh.node = &fakeNode{authority: next, hash: hashOf(t, next), installed: true, epoch: 2, term: 1}
	fresh.start()

	if _, err := w.operator.BeginRollback(t.Context(), coord.RollbackRequest{Transition: id(41), Closure: id(9), Volume: id(5), Plan: strings.Repeat("ab", 32), History: h,
		Sequencer: coordLaunch(launch(2)), Partner: coordLaunch(launch(3)), Predecessors: []string{look.Activation.Activation.Authority}, Ended: []fsapi.UUID{history1.Generation}, Registry: 1,
		PolicyRevision: policy.Revision, GrantRevision: look.Grant.Revision, ActivationRevision: look.Activation.Revision}); err != nil {
		t.Fatal(err)
	}
	w.round()
	if s := w.is(Superseded); !strings.Contains(s.Cause, id(41).String()) {
		t.Fatalf("%+v", s)
	}
	fresh.round()
	fresh.is(Unconfirmed)

	hash := hex.EncodeToString(fresh.node.hash[:])
	lineage := []string{look.Activation.Activation.Authority, strings.Repeat("cd", 32)}
	slices.Sort(lineage)
	if _, err := w.operator.CommitRollback(t.Context(), coord.RollbackCommit{Transition: id(41), Authority: hash, Lineage: lineage}); err != nil {
		t.Fatal(err)
	}
	w.round()
	w.is(Superseded)
	fresh.round()
	fresh.is(Open)
}
