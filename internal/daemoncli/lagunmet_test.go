package daemoncli

import (
	"os"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/replication/delivery"
)

// A and B alone go on after a restart. Everything they know of has everything, so the
// delivery calls itself converged. C, a replica of the volume that nobody has met since, may
// have nothing of it: the admin socket must name C and must not say converged (found by the
// native suite, task 205).
func TestLagNamesAReplicaThatNobodyHasMet(t *testing.T) {
	s := newCatchUpCluster(t)
	s.run(retentionServeOptions)
	away := s.serves[2].node.Identity().Node.String()
	s.stop()
	for _, c := range s.configs {
		if err := os.Remove(c.AllOriginAuthority); err != nil {
			t.Fatal(err)
		}
	}
	for m := range 2 {
		s.startOne(m, retentionServeOptions)
	}
	s.install(0, 1)
	s.await("A and B READY", func() bool {
		return s.serves[0].node.Replication().Ready() == nil && s.serves[1].node.Replication().Ready() == nil
	})
	s.append(0, 5)
	stream := s.own(0)
	s.await("B's copy", func() bool {
		o, _ := s.serves[0].catchUp.DeliveryObservation()
		return slices.ContainsFunc(o.Lag, func(l delivery.Lag) bool { return l.Stream == stream && l.Through >= 5 }) && o.Converged
	})
	r, err := s.lagOf(0)
	if err != nil || r.ReplicationLag == nil {
		t.Fatalf("%+v %v", r, err)
	}
	if lag := r.ReplicationLag; lag.Converged || !slices.Contains(lag.Disconnected, away) {
		t.Errorf("converged %v, disconnected %v, want C (%s) there", lag.Converged, lag.Disconnected, away)
	}
	s.startOne(2, retentionServeOptions)
	s.await("C's copy", func() bool {
		r, err := s.lagOf(0)
		return err == nil && r.ReplicationLag != nil && r.ReplicationLag.Converged && len(r.ReplicationLag.Disconnected) == 0
	})
}
