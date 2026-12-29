package daemoncli

import (
	"os"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
)

// The independent review of task 205. C, which nobody has met, comes. From its first session the
// authorizer knows its launch, but the delivery takes that launch only at the next step and derives
// what it owes in the pass after. In between the reply must not say converged: C has no frame yet,
// and the reply does not name it at all.
func TestReview205ConvergedNeverHidesAReplicaThatJustCame(t *testing.T) {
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
	s.await("A owes nothing that it knows of", func() bool {
		o, _ := s.serves[0].catchUp.DeliveryObservation()
		return o.Converged
	})
	named := func(l admin.ReplicationLag) bool {
		return slices.Contains(l.Disconnected, away) || slices.ContainsFunc(l.Entries, func(e admin.LagEntry) bool { return e.ReplicaNode == away })
	}
	s.startOne(2, retentionServeOptions)
	hidden, first := 0, time.Time{}
	var last time.Duration
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(time.Millisecond) {
		lag, err := s.serves[0].catchUp.AdminReplicationLag(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case lag.Converged && !named(lag):
			if hidden++; first.IsZero() {
				first = time.Now()
			}
			last = time.Since(first)
		case lag.Converged:
			if hidden > 0 {
				t.Errorf("%d replies in %v said converged and did not name C, which had nothing yet", hidden, last)
			}
			return
		}
	}
	t.Fatal("never converged with C")
}
