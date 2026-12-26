package recovery_test

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// The slot frontier in the payload does not order frames on A's disk.
// G-10 flushes the referenced frames first. A seal cannot occupy their
// positions, even if it reports an adequate IssuedThrough.
func TestReviewGrantSealFollowsIssuerFrames(t *testing.T) {
	for _, tc := range []struct {
		name string
		step phase
	}{
		{"grant", phaseStage},
		{"prepared", phaseChoice},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			if err := w.runTo(w.newClaim(0x31, false), tc.step); err != nil {
				t.Fatal(err)
			}
			m, st := reviewGrantReply(t, w, func(r *recovery.Reconciliation) {
				dep := r.Seal.Grants[0]
				if tc.step == phaseChoice {
					dep = r.Seal.Retained[0]
				}
				if dep.Stream != w.aStream || dep.Sequence >= w.aNext {
					t.Fatal("expected an earlier dependency in A's stream")
				}
				w.aNext = dep.Sequence
			})
			if st.Phase != recovery.Reconciling || st.Hold != recovery.Quarantined || len(m.Resend())+len(m.Seals()) != 0 {
				t.Fatalf("journal collision accepted at sequence %d: %+v, resend %d, seals %d", w.aNext, st, len(m.Resend()), len(m.Seals()))
			}
		})
	}
}

// A complete, plausible pair for another claim must not satisfy the
// remaining pair after the first one has already checked out.
func TestReviewGrantResendSecondPair(t *testing.T) {
	for _, mode := range []string{"intact", "mixed", "repeat"} {
		t.Run(mode, func(t *testing.T) {
			w := newWorld(t)
			if err := w.runTo(w.newClaim(0x31, false), phaseSelected); err != nil {
				t.Fatal(err)
			}
			if err := w.runTo(w.newClaim(0x32, false), phaseChoice); err != nil {
				t.Fatal(err)
			}
			m, st := reviewGrantReply(t, w, func(r *recovery.Reconciliation) {
				if len(r.Resend) != 4 {
					t.Fatalf("need two pending pairs, got %d references", len(r.Resend))
				}
				switch mode {
				case "mixed":
					r.Resend[3] = r.Resend[1]
				case "repeat":
					copy(r.Resend[2:], r.Resend[:2])
				}
			})
			if mode == "intact" {
				if st.Phase != recovery.Installing || st.Hold != recovery.Running || len(m.Resend()) != 4 {
					t.Fatalf("complete pairs rejected: %+v", st)
				}
			} else if st.Phase != recovery.Reconciling || st.Hold != recovery.Quarantined || len(m.Resend())+len(m.Seals()) != 0 {
				t.Fatalf("partial or mixed reply accepted: %+v, resend %d, seals %d", st, len(m.Resend()), len(m.Seals()))
			}
		})
	}
}

func reviewGrantReply(t *testing.T, w *world, change func(*recovery.Reconciliation)) (*recovery.Machine, recovery.Status) {
	t.Helper()
	w.launches = append(w.launches, record.Launch{Node: nodeO, Incarnation: uid(0xc1)})
	hints := recovery.Hints{Pointer: w.pointer()}
	cfg := inventoryConfig(w, w.harness(hints), hints)
	cfg.Streams = []record.OriginStream{w.stream}
	cfg.Sequencer = decisionReply{w, change}
	m, err := recovery.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for range 6 {
		st, err := m.Step(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if st.Phase == recovery.Installing || st.Hold != recovery.Running {
			return m, st
		}
	}
	t.Fatal("no decision at the phase boundary")
	return nil, recovery.Status{}
}
