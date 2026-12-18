package simtest

import (
	"fmt"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/evidence"
	"git.buetow.org/homelabfs/internal/recovery/fullrestart"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/sim"
)

// eachRestart runs fn once per seed and seeded boundary class on a world
// whose five nodes all crashed at once.
func eachRestart(t *testing.T, fn func(*testing.T, *RestartWorld)) {
	for i, class := range SeedClasses {
		for j, seed := range seeds {
			t.Run(fmt.Sprintf("%s/seed%d", class, seed), func(t *testing.T) { fn(t, NewRestart(New(t, seed), class, i*len(seeds)+j)) })
		}
	}
}

func restartReport(t *testing.T, s fullrestart.Status) admin.RecoveryEvidence {
	t.Helper()
	if s.Err != nil || s.Report == nil {
		t.Fatalf("status %s without a report: %v", s.State, s.Err)
	}
	v, err := admin.DecodeRecoveryEvidence(s.Report)
	if err != nil {
		t.Fatalf("report does not decode under %s: %v", admin.EvidenceSchema, err)
	}
	return v
}

// TestFullRestartEveryOrderSelectsOneCut is R09 steps 1-6: all five nodes
// crash at once (RAM lost, disks intact, host boot ID changed), then every
// one of the 120 restart orders runs on a fresh survey. Until the last
// report arrives the closure is RECOVERING, every booted node is
// RECOVERING and B's reads are unavailable; afterwards the cut is
// selected without approval, identical across orders, equal to the RC13
// survey of the same disks, and the history oracle passes.
func TestFullRestartEveryOrderSelectsOneCut(t *testing.T) {
	t.Parallel()
	eachRestart(t, func(t *testing.T, rw *RestartWorld) {
		if !rw.OutsideOnlyFragment() {
			t.Fatal("no committed slot whose only durable fragment is on the outside origin D")
		}
		var want record.Hash
		for k, order := range restartOrders() {
			c := rw.Survey()
			for i, n := range order {
				rw.Boot(c, n)
				s := c.Evaluate(rw.Observed())
				if i < len(order)-1 {
					if s.State != fullrestart.Recovering || s.WaitReason != evidence.MissingReport {
						t.Fatalf("order %v after %d boots: %s %s", order, i+1, s.State, s.WaitReason)
					}
					if p := rw.Phases(c); slices.ContainsFunc(order[:i+1], func(m Node) bool { return p[m] != fullrestart.PhaseRecovering }) {
						t.Fatalf("order %v: booted node not RECOVERING: %v", order, p)
					}
					if k == 0 { // the oracle bounds a trace to 16 reads
						rw.gatedRead(fmt.Sprintf("b%d", i))
					}
					continue
				}
				if s.State != fullrestart.Selected {
					t.Fatalf("order %v complete: %+v", order, s)
				}
				if want == (record.Hash{}) {
					want = s.Digest
				}
				if s.Digest != want {
					t.Fatalf("order %v selected another cut", order)
				}
			}
		}
		if want != rw.RC13Digest {
			t.Fatal("full-restart cut differs from the RC13 survey of the same disks")
		}
		rw.Serve(rw.mustSelect(t))
		if got := rw.Preserved(rw.mustSelect(t)); len(got) != 0 {
			t.Fatalf("lost history: %q", got)
		}
		if r := rw.History.Check(); r.Verdict != sim.ConcurrentPass {
			t.Fatalf("oracle %s: %s", r.Verdict, r.Reason)
		}
	})
}

func (rw *RestartWorld) mustSelect(t *testing.T) fullrestart.Status {
	t.Helper()
	c := rw.Survey()
	for _, n := range allNodes() {
		rw.Boot(c, n)
	}
	s := c.Evaluate(rw.Observed())
	if s.State != fullrestart.Selected {
		t.Fatalf("complete survey: %+v", s)
	}
	return s
}

// TestFullRestartDelayedOwner: the original A restarts last, after the
// survey bound. The closure is BLOCKED (missing-report, issued frontier
// unknown) and nothing serves; A's return resumes it to the same cut.
func TestFullRestartDelayedOwner(t *testing.T) {
	t.Parallel()
	eachRestart(t, func(t *testing.T, rw *RestartWorld) {
		c := rw.Survey()
		for _, n := range []Node{NodeE, NodeD, NodeC, NodeB} {
			rw.Boot(c, n)
		}
		if s := c.Evaluate(rw.Observed()); s.State != fullrestart.Recovering {
			t.Fatalf("within the bound: %s", s.State)
		}
		c.Expire()
		s := c.Evaluate(rw.Observed())
		v := restartReport(t, s)
		if s.State != fullrestart.Blocked || v.WaitReason != "missing-report" || v.Issued[0].IssuedThrough != nil || !v.UnknownOutcomes {
			t.Fatalf("delayed A: %s %s %+v", s.State, v.WaitReason, v.Issued)
		}
		rw.gatedRead("delayed")
		rw.Boot(c, NodeA)
		if s := c.Evaluate(rw.Observed()); s.State != fullrestart.Selected || s.Digest != rw.RC13Digest {
			t.Fatalf("after A returned: %+v", s)
		}
	})
}

// TestFullRestartRestoredGuardRegistry is R09 step 7.
func TestFullRestartRestoredGuardRegistry(t *testing.T) {
	t.Parallel()
	eachRestart(t, func(t *testing.T, rw *RestartWorld) {
		rw.Broker.RestoreOlderCopy()
		c := rw.Survey()
		for _, n := range allNodes() {
			rw.Boot(c, n)
		}
		c.Expire()
		s := c.Evaluate(rw.Observed())
		v := restartReport(t, s)
		if s.State != fullrestart.Blocked || v.WaitReason != "exclusion-unproven" || len(s.Missing) != 0 || len(s.Unexcluded) != int(nodeCount) {
			t.Fatalf("restored registry: %s %s missing %v unexcluded %v", s.State, v.WaitReason, s.Missing, s.Unexcluded)
		}
	})
}

// TestFullRestartOutsideOriginNeverReturns is R09 step 8.
func TestFullRestartOutsideOriginNeverReturns(t *testing.T) {
	t.Parallel()
	eachRestart(t, func(t *testing.T, rw *RestartWorld) {
		c := rw.Survey()
		for _, n := range []Node{NodeA, NodeB, NodeC, NodeE} {
			rw.Boot(c, n)
		}
		c.Expire()
		s := c.Evaluate(rw.Observed())
		v := restartReport(t, s)
		if s.State != fullrestart.Blocked || v.WaitReason != "missing-report" || !v.UnknownOutcomes || !slices.Equal(s.Missing, []record.Launch{rw.Old[NodeD]}) {
			t.Fatalf("D missing: %s %s missing %v", s.State, v.WaitReason, s.Missing)
		}
		for _, o := range v.Origins {
			want := []string{"COMPLETE", "SEALED_EMPTY"}
			if o.Launch.Node == rw.Old[NodeD].Node.String() {
				want = []string{"MISSING"}
			}
			if !slices.Contains(want, o.Report) {
				t.Fatalf("origin %+v, want %v", o, want)
			}
		}
		rw.gatedRead("without-d")
		if r := rw.History.Check(); r.Verdict != sim.ConcurrentPass {
			t.Fatalf("oracle %s: %s", r.Verdict, r.Reason)
		}
	})
}

// TestFullRestartFirstTwoUpPolicyIsCaught is the negative: serving from the
// first two nodes up (A with the complete ledger, and B), treating every
// unreported slot as NO_EFFECT, loses acknowledged writes and the
// preservation check catches it; the survey itself never selects there.
func TestFullRestartFirstTwoUpPolicyIsCaught(t *testing.T) {
	t.Parallel()
	rw := NewRestart(New(t, seeds[0]), "replied", 0)
	var naive fullrestart.Status
	for _, g := range rw.contrib[NodeA].Grants {
		naive.Decision.Cut = append(naive.Decision.Cut, selection.Slot{Serial: g.Serial, Grant: g.Ref, Outcome: selection.OutcomeNoEffect})
	}
	if got := rw.Preserved(naive); len(got) == 0 {
		t.Fatal("a cut from the first two nodes up was not caught")
	}
	c := rw.Survey()
	rw.Boot(c, NodeA)
	rw.Boot(c, NodeB)
	c.Expire()
	if s := c.Evaluate(rw.Observed()); s.State == fullrestart.Selected || len(s.Decision.Cut) != 0 {
		t.Fatalf("first two up selected: %+v", s)
	}
}
