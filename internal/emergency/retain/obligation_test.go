package retain

import (
	"errors"
	"testing"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

func assigned() []Replica {
	return []Replica{{Node: nodeS, State: Serving}, {Node: nodeO, State: Offline}, {Node: nodeB, State: Barred}}
}

func obligations() []em.Obligation {
	return []em.Obligation{obligation(nodeS, 0), obligation(nodeO, 0), obligation(nodeB, 1)}
}

func TestObligationsComplete(t *testing.T) {
	if err := CheckObligations(closure(), assigned(), obligations(), em.Minor21); err != nil {
		t.Fatal(err)
	}
}

func TestObligationsNegative(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  []em.Obligation
	}{
		{"offline replica missing", []em.Obligation{obligation(nodeS, 0), obligation(nodeB, 1)}},
		{"barred replica missing", []em.Obligation{obligation(nodeS, 0), obligation(nodeO, 0)}},
		{"volume missing", []em.Obligation{obligation(nodeS, 0),
			{Replica: nodeO, Histories3: []em.History3{history(volA, 8)}}, obligation(nodeB, 1)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := CheckObligations(closure(), assigned(), tc.set, em.Minor21); !errors.Is(err, ErrObligation) {
				t.Fatalf("want ErrObligation, got %v", err)
			}
		})
	}
}

// TestObligationsCarry: obligations persist across generation and
// configuration changes; a dropped replica or volume is refused.
func TestObligationsCarry(t *testing.T) {
	prev := obligations()
	if err := CheckCarry(prev, prev); err != nil {
		t.Fatal(err)
	}
	if err := CheckCarry(prev, prev[:2]); !errors.Is(err, ErrObligation) {
		t.Fatalf("dropped barred obligation: %v", err)
	}
	next := obligations()
	next[1] = em.Obligation{Replica: nodeO, Histories3: []em.History3{history(volB, 8)}}
	if err := CheckCarry(prev, next); !errors.Is(err, ErrObligation) {
		t.Fatalf("dropped volume of an obligation: %v", err)
	}
	// A replica no longer assigned keeps its obligation (configuration change).
	if err := CheckObligations(closure(), assigned()[:1], prev, em.Minor21); err != nil {
		t.Fatalf("carried obligation of an unassigned replica: %v", err)
	}
}
