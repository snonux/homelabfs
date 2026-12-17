package normalnode

import (
	"context"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// zz4 review round 1, B1: attestations and receipts carry no proof of
// origin, so a member that lost its disk can fabricate its peers' and
// re-form alone. Formation must then never report SERVING.

// forgedCommit re-forms member i alone from its own attestation and
// fabricated peer attestations and receipts naming peers.
func forgedCommit(t *testing.T, g *formationGroup, i int, seed byte, peers []record.Launch) error {
	t.Helper()
	att, err := g.nodes[i].FormationAttest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	atts := []FormationAttestation{att}
	for _, p := range peers {
		atts = append(atts, FormationAttestation{Cluster: att.Cluster, Closure: att.Closure, Authority: att.Authority, Member: p})
	}
	m := g.manifest(seed, atts)
	receipts := g.prepare([]int{i}, m)
	h, err := m.Hash()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range peers {
		receipts = append(receipts, FormationReceipt{Formation: m.Formation, Member: p, Manifest: h})
	}
	return g.nodes[i].FormationCommit(context.Background(), FormationCommit{Manifest: m, Receipts: receipts})
}

// C loses its disk and re-forms alone with fabricated receipts.
func TestFormationForgedReceiptsLostMember(t *testing.T) {
	g := newFormationGroup(t, true)
	g.form()
	_ = g.nodes[fC].Close()
	g.start(fC, "", true) // C's disk is lost
	g.installAll()
	err := forgedCommit(t, g, fC, 77, []record.Launch{g.authority.Sequencer, g.authority.OwnerPartner})
	// The commit is accepted: this pins the receipts being unauthenticated.
	// An authenticated formation must replace this probe, not weaken it.
	if err != nil {
		t.Fatalf("forged commit refused: %v", err)
	}
	g.wantNotServing(fC, "after re-forming alone with forged receipts")
}

// The sequencer A loses its disk, the authority is re-issued naming A's new
// launch, and A re-forms alone: it must not become ready.
func TestFormationForgedReceiptsLostSequencer(t *testing.T) {
	g := newFormationGroup(t, true)
	g.form()
	_ = g.nodes[fA].Close()
	g.file += ".new"
	g.start(fA, "", true)
	g.authority.Sequencer.Incarnation = g.nodes[fA].lifetime.Identity().Incarnation
	if err := InstallAuthorityFile(g.file, g.authority); err != nil {
		t.Fatal(err)
	}
	if ok, err := g.nodes[fA].InstallAuthority(); !ok || err != nil {
		t.Fatal(ok, err)
	}
	g.authority, g.hash, _ = g.nodes[fA].repl.installed()
	err := forgedCommit(t, g, fA, 78, []record.Launch{g.authority.OwnerPartner, g.nodes[fC].repl.local})
	// The commit is accepted: this pins the receipts being unauthenticated.
	// An authenticated formation must replace this probe, not weaken it.
	if err != nil {
		t.Fatalf("forged commit refused: %v", err)
	}
	g.wantNotServing(fA, "after the sequencer re-formed alone with forged receipts")
}
