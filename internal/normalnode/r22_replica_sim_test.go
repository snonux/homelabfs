package normalnode

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/replication/delivery"
)

// R22 (task 8z4), 7r3 acceptance: a replica-only restart with catch-up.
//
// The origin's real R21 delivery loop has caught both replicas up. One
// replica crashes (its disk drops unsynced state) while the origin keeps
// appending; it restarts as a new incarnation on the same disk, so its
// durable checkpoints and own stream survive. Its closure walks the R17
// restart phases through RunRecovery; it is ServingReady at SERVING while it
// is still behind, because CATCHING_UP runs in the background and never
// gates serving (Takeover.md, R17 addendum), and its admin reason names the
// catch-up meanwhile. The installed new lifetime is given to the delivery
// loop (SetDeliveryReplicas: W1 does this from the installed authority);
// the loop catches it up, admin lag returns to zero for the new lifetime and
// the old lifetime no longer appears.
func TestR22ReplicaRestartCatchesUpWithoutGatingServing(t *testing.T) {
	f := newDeliveryFixture(t)
	f.held.append(5)
	n := deliveryStart(t, f.options(t))
	waitObservation(t, n, func(o DeliveryObservation) bool { return o.Converged })
	old := f.replicas[id(4)]
	old.offline.Store(true)
	old.disk.Crash()
	f.held.append(4) // the origin keeps appending while the replica is down
	restarted := openTestReplica(t, old.disk, record.Launch{Node: id(4), Incarnation: id(77)})
	f.replicas[id(4)] = restarted // the fixture's Dial now reaches only the new lifetime

	gate := NewReadinessGate()
	a := deliveryAuthority() // the delivery fixture's authority, with its closure roles named
	a.Closure, a.Sequencer, a.OwnerPartner = id(12), record.Launch{Node: id(3), Incarnation: id(30)}, record.Launch{Node: id(2), Incarnation: id(20)}
	closure := a.Closure
	if scope := recovery.ScopeOf(a, id(4)); scope.Path != recovery.Restart || !scope.Replica {
		t.Fatalf("replica scope %+v", scope)
	}
	steps := restartSteps(closure)
	steps[len(steps)-1].Reason = "catch-up"
	if s, err := RunRecovery(t.Context(), gate, &scripted{steps: steps, errAt: -1}); err != nil || s.Phase != recovery.Serving {
		t.Fatalf("replica restart: %+v %v", s, err)
	}
	s, _ := gate.Status(closure)
	if r := s.Readiness(); !r.ServingReady || r.Admin != "SERVING" || r.WaitReason != "catch-up" {
		t.Fatalf("replica readiness while catching up: %+v", r)
	}
	// The loop still names the old lifetime, which is gone and owed frames.
	waitObservation(t, n, func(o DeliveryObservation) bool { return !o.Converged && disconnected(o, old.launch) })
	if s, _ := gate.Status(closure); !s.Readiness().ServingReady {
		t.Fatal("catch-up gated serving")
	}

	if err := n.SetDeliveryReplicas([]record.Launch{f.replicas[id(3)].launch, restarted.launch}); err != nil {
		t.Fatal(err)
	}
	o := waitObservation(t, n, func(o DeliveryObservation) bool { return o.Converged })
	for _, l := range o.Lag {
		if l.Replica.Node == id(4) && l.Replica != restarted.launch {
			t.Fatalf("old lifetime still in the lag vector: %+v", l)
		}
		if l.State != delivery.StateCurrent || l.Through != 9 || l.FramesBehind != 0 {
			t.Fatalf("lag entry not zero: %+v", l)
		}
	}
	lag := adminLag(t, n)
	if !lag.Converged || len(lag.Entries) != 2 {
		t.Fatalf("admin lag: %+v", lag)
	}
	for _, e := range lag.Entries {
		if e.ReplicaNode == id(4).String() && e.ReplicaIncarnation != id(77).String() || e.State != "CURRENT" || e.Through != 9 {
			t.Fatalf("admin lag entry: %+v", e)
		}
	}
	steps[len(steps)-1].Reason = ""
	if err := gate.Report(steps[len(steps)-1]); err != nil || !gate.ServingReady(closure) {
		t.Fatalf("caught-up report: %v", err)
	}
	if err := (&Node{}).SetDeliveryReplicas(nil); err == nil {
		t.Fatal("SetDeliveryReplicas without delivery succeeded")
	}
}
