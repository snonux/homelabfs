package authz

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

var nextO = record.Launch{Node: nodeO.Node, Incarnation: id(0xb0)}

// A delayed connection from O's old lifetime arrives after the new lifetime
// was installed and READY. It is refused and does not evict the live one.
func TestLateOldLifetimeRefusedAndDoesNotEvict(t *testing.T) {
	a := installedFor(t, nodeA)
	if err := a.ExpectIncarnation(nextO); err != nil {
		t.Fatal(err)
	}
	live := id(0xe0)
	ready(t, a, nextO, live)
	d, _ := a.Advertise()
	if err := a.Negotiate(ident(nodeO), id(0xe1), d); err == nil {
		t.Fatal("late old lifetime negotiated")
	}
	if err := a.Check(ident(nextO), control(t, "cancel", nextO, nodeA, live), transport.Incoming); err != nil {
		t.Fatalf("live lifetime evicted by a late old one: %v", err)
	}
	if got, ok := a.Expected(nodeO.Node); !ok || got != nextO {
		t.Fatalf("expectation moved to %v, %v", got, ok)
	}
}

// Arrival order never installs a lifetime: an uninstalled incarnation is
// refused, and the installed one keeps working, until ExpectIncarnation.
func TestNewLifetimeAdmittedOnlyAfterInstall(t *testing.T) {
	a := installedFor(t, nodeA)
	old := id(0xe2)
	ready(t, a, nodeO, old)
	d, _ := a.Advertise()
	if err := a.Negotiate(ident(nextO), id(0xe3), d); err == nil {
		t.Fatal("uninstalled incarnation negotiated")
	}
	if err := a.Check(ident(nodeO), control(t, "cancel", nodeO, nodeA, old), transport.Incoming); err != nil {
		t.Fatalf("installed lifetime disturbed: %v", err)
	}
	if err := a.ExpectIncarnation(nextO); err != nil {
		t.Fatal(err)
	}
	if err := a.Check(ident(nodeO), control(t, "cancel", nodeO, nodeA, old), transport.Incoming); err == nil {
		t.Fatal("superseded lifetime still authorized")
	}
	if err := a.Negotiate(ident(nextO), id(0xe3), d); err != nil {
		t.Fatalf("installed incarnation refused: %v", err)
	}
}

func TestExpectIncarnationScope(t *testing.T) {
	a, err := New(nodeA)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.ExpectIncarnation(nodeO); err == nil {
		t.Fatal("expectation without installed authority")
	}
	a = installedFor(t, nodeA)
	for name, l := range map[string]record.Launch{
		"A is authority-bound": staleA, "B is authority-bound": staleB, "outside S": alien,
		"local node": {Node: nodeA.Node, Incarnation: id(0x47)}, "invalid": {Node: nodeO.Node},
	} {
		if err := a.ExpectIncarnation(l); err == nil {
			t.Errorf("%s: expectation accepted", name)
		}
	}
	if got, ok := a.Expected(nodeB.Node); !ok || got != nodeB {
		t.Fatalf("B expectation = %v, %v", got, ok)
	}
	if a.Permitted(staleB) != 0 || a.Permitted(staleA) != 0 || a.Permitted(nextO) != 0 {
		t.Fatal("a non-installed lifetime has roles")
	}
}

// Expectations are bounded by the installed authority: one per node in S,
// pruned when a node leaves S, and A/B always follow the authority.
func TestExpectationsBoundedByAuthority(t *testing.T) {
	a := installedFor(t, nodeA)
	for i := byte(0); i < 100; i++ {
		if err := a.ExpectIncarnation(record.Launch{Node: nodeO.Node, Incarnation: id(0xb0 + i%16)}); err != nil {
			t.Fatal(err)
		}
	}
	if n := a.expectations(); n != 2 {
		t.Fatalf("%d expectations kept, want 2 (C and O)", n)
	}
	next := authority()
	next.ManifestVersion = 2
	next.Admitted = []record.UUID{nodeA.Node, nodeB.Node, nodeC.Node}
	if err := a.Install(next); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.Expected(nodeO.Node); ok {
		t.Fatal("expectation kept for a node outside S")
	}
	if got, ok := a.Expected(nodeC.Node); !ok || got != nodeC {
		t.Fatal("expectation for a node still in S lost")
	}
}

// A node promoted to A by a new authority loses its explicit expectation (A is
// bound by the authority). When a later authority demotes it again it is
// denied until ExpectIncarnation installs its lifetime afresh: the old
// expectation never revives.
func TestDemotedNodeNeedsFreshExpectation(t *testing.T) {
	demotionNeedsFreshExpectation(t, func(a *record.NormalAuthority) { a.Sequencer = nodeC })
}

// TestDemotedPartnerNeedsFreshExpectation is the B-promotion variant. It
// kills mutant M6, an Install that keeps the expectation of a node that
// became B.
func TestDemotedPartnerNeedsFreshExpectation(t *testing.T) {
	demotionNeedsFreshExpectation(t, func(a *record.NormalAuthority) { a.OwnerPartner = nodeC })
}

func demotionNeedsFreshExpectation(t *testing.T, promote func(*record.NormalAuthority)) {
	t.Helper()
	a := installedFor(t, nodeO)
	promoted := authority()
	promoted.ManifestVersion = 2
	promote(&promoted)
	if err := a.Install(promoted); err != nil {
		t.Fatal(err)
	}
	if a.Permitted(nodeC) == 0 {
		t.Fatal("promoted C has no roles under the authority that binds it")
	}
	demoted := authority()
	demoted.ManifestVersion = 3
	if err := a.Install(demoted); err != nil {
		t.Fatal(err)
	}
	if got, ok := a.Expected(nodeC.Node); ok || a.Permitted(nodeC) != 0 {
		t.Fatalf("demoted C kept its pre-promotion expectation %v", got)
	}
	d, _ := a.Advertise()
	if err := a.Negotiate(ident(nodeC), id(0xd0), d); err == nil {
		t.Fatal("demoted C negotiated without a fresh expectation")
	}
	if err := a.ExpectIncarnation(nodeC); err != nil {
		t.Fatal(err)
	}
	if err := a.Negotiate(ident(nodeC), id(0xd0), d); err != nil {
		t.Fatalf("freshly installed C refused: %v", err)
	}
}
