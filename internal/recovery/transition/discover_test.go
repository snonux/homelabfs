package transition

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func vol(b byte) record.UUID {
	var u record.UUID
	u[0] = b
	return u
}

// D1 follows transactions, homes and pins transitively: a bind that names a
// participant outside the seed pulls it in, and a home of that participant
// pulls in a third volume.
func TestDiscoverTransitiveClosure(t *testing.T) {
	out := Discover(Discovery{Seed: []record.UUID{vol(2)}, Dependencies: []Dependency{
		{Kind: DependTransaction, Known: true, Volumes: []record.UUID{vol(2), vol(1)}},
		{Kind: DependHome, Known: true, Volumes: []record.UUID{vol(1), vol(3)}},
		{Kind: DependPin, Known: true, Volumes: []record.UUID{vol(8), vol(9)}}, // unrelated closure
		{Kind: DependManifest, Known: true, Volumes: []record.UUID{vol(3), vol(3)}},
	}})
	if out.Hold != Running || !slices.Equal(out.Members, []record.UUID{vol(1), vol(2), vol(3)}) {
		t.Fatalf("outcome %+v", out)
	}
}

// Negative: an unknown dependency that touches the closure, or whose
// volumes are unknown, is WAITING(discovery) and carries no members.
func TestDiscoverUnknownDependencyWaits(t *testing.T) {
	for name, dep := range map[string]Dependency{
		"touching": {Kind: DependTransaction, Volumes: []record.UUID{vol(2)}},
		"unbound":  {Kind: DependHome},
	} {
		out := Discover(Discovery{Seed: []record.UUID{vol(2)}, Dependencies: []Dependency{dep}})
		if out.Hold != Waiting || out.Reason != "discovery" || out.Members != nil {
			t.Fatalf("%s: outcome %+v", name, out)
		}
	}
	// An unknown dependency of another closure does not hold this one.
	out := Discover(Discovery{Seed: []record.UUID{vol(2)}, Dependencies: []Dependency{{Kind: DependPin, Volumes: []record.UUID{vol(7)}}}})
	if out.Hold != Running || !slices.Equal(out.Members, []record.UUID{vol(2)}) {
		t.Fatalf("outcome %+v", out)
	}
	if out := Discover(Discovery{}); out.Hold != Waiting {
		t.Fatalf("empty seed: %+v", out)
	}
}

// An unknown dependency reached only through a known one still holds.
func TestDiscoverUnknownReachedTransitively(t *testing.T) {
	out := Discover(Discovery{Seed: []record.UUID{vol(2)}, Dependencies: []Dependency{
		{Kind: DependPin, Volumes: []record.UUID{vol(5)}},
		{Kind: DependTransaction, Known: true, Volumes: []record.UUID{vol(2), vol(5)}},
	}})
	if out.Hold != Waiting {
		t.Fatalf("outcome %+v", out)
	}
}

// TransactionDependencies reads the closure facts of verified phase
// payloads: bind and begin participants with the coordinator, the affinity
// members, and the foreign homes of a prepare's ledgers and of a home record.
func TestTransactionDependencies(t *testing.T) {
	home := record.ObjectID{Home: vol(4)}
	redo := record.Redo{Ledgers: []record.LedgerEdit{{Object: home, Add: []record.Reference{{Parent: record.ObjectID{Home: vol(5)}, Name: "n", EntryRevision: 1}}}}}
	deps := TransactionDependencies([]any{
		record.TxnBind{Coordinator: vol(1), Participants: []record.UUID{vol(1), vol(2)}},
		record.TxnAffinity{Members: []record.UUID{vol(1), vol(2), vol(3)}},
		record.TxnPrepared{Redo: redo},
		record.TxnHome{Edits: []record.HomeEdit{{Object: home, Volume: vol(6)}}},
		record.TxnDecision{},
	})
	out := Discover(Discovery{Seed: []record.UUID{vol(2)}, Dependencies: deps})
	if out.Hold != Running || !slices.Equal(out.Members, []record.UUID{vol(1), vol(2), vol(3)}) {
		t.Fatalf("outcome %+v deps %+v", out, deps)
	}
	out = Discover(Discovery{Seed: []record.UUID{vol(4)}, Dependencies: deps})
	if !slices.Equal(out.Members, []record.UUID{vol(4), vol(5), vol(6)}) {
		t.Fatalf("home closure %+v", out)
	}
	kinds := map[DependencyKind]int{}
	for _, d := range deps {
		kinds[d.Kind]++
	}
	if kinds[DependTransaction] != 1 || kinds[DependJoin] != 1 || kinds[DependHome] != 2 || len(deps) != 4 {
		t.Fatalf("dependencies %+v", deps)
	}
}
