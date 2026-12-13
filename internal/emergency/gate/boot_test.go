package gate

import (
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

func evidence(t *testing.T, self byte, c em.Control) BootEvidence {
	t.Helper()
	b, _ := encode(t, c)
	return BootEvidence{Self: launch(self), Cluster: id(1), Members: members(), Minor: em.Minor20,
		Control: b, Guard: registry.Guard{Revision: 3, SHA256: hash(0x9a)}}
}

func TestDecideTable(t *testing.T) {
	act := active(7)
	_, actRef := encode(t, act)
	gated := active(8)
	gated.Phase = em.PhaseGated
	intent := active(2)
	intent.Phase, intent.Current = em.PhaseIntent, nil
	exited := active(9)
	exited.Phase, exited.Exit, exited.Current = em.PhaseExitCommitted, refp(em.KindExitCommitted, 0xe1), nil
	otherLaunch := active(7)
	stale := launch(nodeA)
	stale.Launch = id(0xee)
	otherLaunch.Current = &stale

	corrupt := evidence(t, nodeA, act)
	corrupt.Control = append([]byte(nil), corrupt.Control...)
	corrupt.Control[len(corrupt.Control)-6] ^= 0xff
	truncated := evidence(t, nodeA, act)
	truncated.Control = truncated.Control[:len(truncated.Control)-1]

	tests := []struct {
		name  string
		ev    BootEvidence
		want  Outcome
		err   error
		witRe uint64
	}{
		{"enrolled designated boots normal", evidence(t, nodeA, genesis()), Normal, nil, 1},
		{"enrolled member boots normal", evidence(t, nodeB, genesis()), Normal, nil, 1},
		{"exit committed boots normal", evidence(t, nodeC, exited), Normal, nil, 9},
		{"active designated recovers", evidence(t, nodeA, act), RecoveringEmergency, nil, 7},
		{"active member barred", evidence(t, nodeB, act), Barred, nil, 7},
		{"active other member barred", evidence(t, nodeC, act), Barred, nil, 7},
		{"gated designated recovers", evidence(t, nodeA, gated), RecoveringEmergency, nil, 8},
		{"gated member barred", evidence(t, nodeB, gated), Barred, nil, 8},
		{"intent member barred", evidence(t, nodeB, intent), Barred, nil, 2},
		{"intent designated without launch refused", evidence(t, nodeA, intent), Refuse, ErrLaunch, 0},
		{"stale designated launch refused", withSelf(evidence(t, nodeA, otherLaunch), launch(nodeA)), Refuse, ErrLaunch, 0},
		{"designated new incarnation refused", withSelf(evidence(t, nodeA, act), em.NodeLaunch{Node: id(nodeA), Incarnation: id(0xef), Launch: id(nodeA + 2)}), Refuse, ErrLaunch, 0},
		{"missing control refused", withControl(evidence(t, nodeA, act), nil, nil), Refuse, ErrControl, 0},
		{"unreadable control refused", withControl(evidence(t, nodeB, act), nil, registry.ErrContinuity), Refuse, ErrControl, 0},
		{"control error wins over bytes", withControl(evidence(t, nodeB, act), evidence(t, nodeB, act).Control, registry.ErrPending), Refuse, ErrControl, 0},
		{"corrupt control refused", corrupt, Refuse, ErrControl, 0},
		{"truncated control refused", truncated, Refuse, ErrControl, 0},
		{"wrong minor refused", withMinor(evidence(t, nodeB, act), em.Minor21), Refuse, ErrControl, 0},
		{"unknown minor refused", withMinor(evidence(t, nodeB, act), 9), Refuse, ErrControl, 0},
		{"rolled back control refused", withWitness(evidence(t, nodeB, act), Witness{Registry: id(0x0a), Revision: 8, Control: ref(em.KindControl, 0x08), GuardRevision: 1}), Refuse, ErrRollback, 0},
		{"rolled back to genesis refused", withWitness(evidence(t, nodeA, genesis()), Witness{Registry: id(0x0a), Revision: 7, Control: actRef, GuardRevision: 1}), Refuse, ErrRollback, 0},
		{"same revision other lineage refused", withWitness(evidence(t, nodeA, act), Witness{Registry: id(0x0a), Revision: 7, Control: ref(em.KindControl, 0x07), GuardRevision: 1}), Refuse, ErrLineage, 0},
		{"other registry refused", withWitness(evidence(t, nodeA, act), Witness{Registry: id(0x0b), Revision: 1, Control: ref(em.KindControl, 0x01), GuardRevision: 1}), Refuse, ErrLineage, 0},
		{"same witness accepted", withWitness(evidence(t, nodeA, act), Witness{Registry: id(0x0a), Revision: 7, Control: actRef, GuardRevision: 3}), RecoveringEmergency, nil, 7},
		{"older witness accepted", withWitness(evidence(t, nodeB, act), Witness{Registry: id(0x0a), Revision: 1, Control: ref(em.KindControl, 0x01), GuardRevision: 2}), Barred, nil, 7},
		{"malformed witness refused", withWitness(evidence(t, nodeB, act), Witness{Revision: 1}), Refuse, ErrWitness, 0},
		{"guard rolled back refused", withWitness(evidence(t, nodeB, act), Witness{Registry: id(0x0a), Revision: 1, Control: ref(em.KindControl, 0x01), GuardRevision: 4}), Refuse, ErrRollback, 0},
		{"missing guard refused", withGuard(evidence(t, nodeA, act), registry.Guard{}, nil), Refuse, ErrGuard, 0},
		{"unreadable guard refused", withGuard(evidence(t, nodeB, act), registry.Guard{Revision: 3}, errors.New("broker down")), Refuse, ErrGuard, 0},
		{"non-member refused", evidence(t, 0x77, act), Refuse, ErrIdentity, 0},
		{"invalid self refused", withSelf(evidence(t, nodeA, act), em.NodeLaunch{Node: id(nodeA)}), Refuse, ErrIdentity, 0},
		{"other cluster refused", withCluster(evidence(t, nodeA, act), id(9)), Refuse, ErrIdentity, 0},
		{"zero cluster refused", withCluster(evidence(t, nodeA, act), em.UUID{}), Refuse, ErrIdentity, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := Decide(tc.ev)
			if d.Outcome != tc.want {
				t.Fatalf("outcome %v, want %v (%v)", d.Outcome, tc.want, d.Err)
			}
			if tc.err == nil && d.Err != nil || tc.err != nil && !errors.Is(d.Err, tc.err) {
				t.Fatalf("err %v, want %v", d.Err, tc.err)
			}
			if d.Outcome == Refuse {
				if d.Witness != (Witness{}) {
					t.Fatal("refusal returned a witness to persist")
				}
				return
			}
			if d.Witness.Revision != tc.witRe || d.Witness.Registry != id(0x0a) || d.Witness.GuardRevision != 3 {
				t.Fatalf("witness %+v", d.Witness)
			}
			if d.Witness.Control != d.Control {
				t.Fatal("witness does not name the loaded control")
			}
		})
	}
}

// TestDecideZeroEvidenceRefuses pins fail-closed defaults: nothing loaded
// is never "normal by default".
func TestDecideZeroEvidenceRefuses(t *testing.T) {
	if d := Decide(BootEvidence{}); d.Outcome != Refuse || d.Err == nil {
		t.Fatalf("%+v", d)
	}
	var o Outcome
	if o != Refuse {
		t.Fatal("zero outcome is not Refuse")
	}
	for _, o := range []Outcome{Refuse, Normal, RecoveringEmergency, Barred, Outcome(9)} {
		if fmt.Sprint(o) == "" {
			t.Fatal("empty outcome name")
		}
	}
}

// TestDecideDoesNotRetainInput pins that the decision copies nothing the
// caller can later mutate into a different outcome.
func TestDecideDoesNotRetainInput(t *testing.T) {
	ev := evidence(t, nodeA, active(7))
	d := Decide(ev)
	for i := range ev.Control {
		ev.Control[i] = 0
	}
	if d.Outcome != RecoveringEmergency || d.Generation != id(0x23) || d.Designated != id(nodeA) {
		t.Fatalf("%+v", d)
	}
}

func withSelf(e BootEvidence, s em.NodeLaunch) BootEvidence { e.Self = s; return e }
func withMinor(e BootEvidence, m uint16) BootEvidence       { e.Minor = m; return e }
func withCluster(e BootEvidence, c em.UUID) BootEvidence    { e.Cluster = c; return e }
func withWitness(e BootEvidence, w Witness) BootEvidence    { e.Witness = w; return e }
func withControl(e BootEvidence, b []byte, err error) BootEvidence {
	e.Control, e.ControlErr = b, err
	return e
}
func withGuard(e BootEvidence, g registry.Guard, err error) BootEvidence {
	e.Guard, e.GuardErr = g, err
	return e
}
