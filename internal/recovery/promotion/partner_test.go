package promotion

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// The head-slot table of "Losing B while A stays continuous", row by row.
func TestClassifyHead(t *testing.T) {
	for _, tc := range []struct {
		name  string
		facts HeadFacts
		head  Head
		scope Scope
	}{
		{"none", HeadFacts{}, HeadNone, ScopeOwnerOrigin},
		{"published", HeadFacts{Granted: true, Published: true, OwnerOrigin: true, Choice: ChoiceCommit}, HeadNone, ScopeOwnerOrigin},
		{"W slot", HeadFacts{Granted: true}, HeadRemote, ScopeOwnerOrigin},
		{"owner, no choice", HeadFacts{Granted: true, OwnerOrigin: true}, HeadOwnerUnchosen, ScopeAll},
		{"owner, unaccepted DECLINE", HeadFacts{Granted: true, OwnerOrigin: true, Choice: ChoiceDecline}, HeadOwnerUnchosen, ScopeAll},
		{"owner, unaccepted COMMIT", HeadFacts{Granted: true, OwnerOrigin: true, Choice: ChoiceCommit}, HeadOwnerCommit, ScopeAll},
		{"owner, RESULT missing", HeadFacts{Granted: true, OwnerOrigin: true, Choice: ChoiceCommit, ChoiceAccepted: true}, HeadOwnerResult, ScopeAll},
		{"owner, retained", HeadFacts{Granted: true, OwnerOrigin: true, Choice: ChoiceCommit, ChoiceAccepted: true, ResultAccepted: true}, HeadOwnerRetained, ScopeOwnerOrigin},
		{"owner, accepted DECLINE", HeadFacts{Granted: true, OwnerOrigin: true, Choice: ChoiceDecline, ChoiceAccepted: true}, HeadOwnerRetained, ScopeOwnerOrigin},
	} {
		h := ClassifyHead(tc.facts)
		if h != tc.head || h.Scope() != tc.scope || h.Unretained() != (tc.scope == ScopeAll) {
			t.Errorf("%s: head %v scope %v, want %v %v", tc.name, h, h.Scope(), tc.head, tc.scope)
		}
	}
}

// Owner-origin only: W+A grants continue, owner-origin grants queue until
// B' is installed; the old B launch stays refused afterwards.
func TestPartnerGateOwnerOriginOnly(t *testing.T) {
	g := LoseB(nodeB, HeadRemote)
	if g.Admit(true) || !g.Admit(false) || g.Scope() != ScopeOwnerOrigin {
		t.Fatalf("gate after B loss: owner %v W %v scope %v", g.Admit(true), g.Admit(false), g.Scope())
	}
	if g.Accepts(nodeB) || g.Accepts(nodeC) {
		t.Fatal("partner receipts before install")
	}
	if err := g.Install(nodeC, false); err != nil {
		t.Fatal(err)
	}
	if !g.Admit(true) || !g.Admit(false) || g.Scope() != ScopeOpen || !g.Accepts(nodeC) || g.Accepts(nodeB) {
		t.Fatalf("gate after install: %+v", g)
	}
	if err := g.Install(nodeC, false); err != nil {
		t.Fatalf("idempotent install: %v", err)
	}
	if err := g.Install(nodeD, false); !errors.Is(err, ErrInstalled) {
		t.Fatalf("second B': %v", err)
	}
}

// An unretained owner-origin head stops every grant of every origin until a
// B' that retains the head is installed.
func TestPartnerGateUnretainedHead(t *testing.T) {
	g := LoseB(nodeB, HeadOwnerResult)
	if g.Admit(true) || g.Admit(false) || g.Scope() != ScopeAll {
		t.Fatal("unretained head admitted a grant")
	}
	if err := g.Install(nodeC, false); !errors.Is(err, ErrHeadUnretained) {
		t.Fatalf("install without the head: %v", err)
	}
	if g.Admit(false) {
		t.Fatal("refused install opened the gate")
	}
	if err := g.Install(nodeC, true); err != nil || !g.Admit(true) || !g.Admit(false) {
		t.Fatalf("install with the head: %v", err)
	}
}

// B' is never the revoked launch; a new launch of B's node can be.
func TestPartnerGateRefusesTheOldLaunch(t *testing.T) {
	g := LoseB(nodeB, HeadNone)
	if err := g.Install(nodeB, true); !errors.Is(err, ErrRevoked) {
		t.Fatalf("old launch as B': %v", err)
	}
	if err := g.Install(record.Launch{}, true); !errors.Is(err, ErrRevoked) {
		t.Fatalf("zero launch as B': %v", err)
	}
	if err := g.Install(relaunch(nodeB), true); err != nil || g.Accepts(nodeB) || !g.Accepts(relaunch(nodeB)) {
		t.Fatalf("new launch of B: %v", err)
	}
}

// R06: one VM failure, three closures with different A on the three nodes.
func TestAssessOneVMThreeClosures(t *testing.T) {
	r := []record.UUID{nodeA.Node, nodeB.Node, nodeC.Node}
	cs := []Closure{
		{ID: volume(1), A: nodeA, B: nodeB, Replicas: r},
		{ID: volume(2), A: nodeB, B: nodeC, Replicas: r},
		{ID: volume(3), A: nodeC, B: nodeA, Replicas: r},
		{ID: volume(4), A: nodeB, B: nodeC, Replicas: []record.UUID{nodeB.Node, nodeC.Node, nodeD.Node}},
	}
	got := Assess(cs, nodeA.Node)
	want := []Impact{
		{Closure: volume(1), Role: RoleA, Path: PathCrash, Trigger: transition.TriggerSequencer},
		{Closure: volume(2), Role: RoleReplica, Path: PathDelivery},
		{Closure: volume(3), Role: RoleB, Path: PathPartner, Trigger: transition.TriggerPartner},
		{Closure: volume(4), Role: RoleNone, Path: PathNone},
	}
	if len(got) != len(want) {
		t.Fatalf("impacts %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("closure %d: %+v, want %+v", i+1, got[i], want[i])
		}
	}
	// Exactly one transition per closure that lost A or B; none otherwise.
	transitions := 0
	for _, im := range got {
		if im.Trigger != 0 {
			transitions++
		}
	}
	if transitions != 2 {
		t.Fatalf("%d transitions", transitions)
	}
}
