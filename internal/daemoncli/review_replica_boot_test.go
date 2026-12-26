package daemoncli

import (
	"testing"

	"git.buetow.org/homelabfs/internal/emergency/hostreg"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/vfs"
)

func TestReviewReplicaBootNoEnrollment(t *testing.T) {
	for _, tc := range []string{"assemble", "emergency", "disabled", "ungated"} {
		t.Run(tc, func(t *testing.T) {
			s := &replicationServe{}
			s.opts.orderLaunches = true
			s.opts.replicaBoot = func() string { t.Fatal("queried boot outside eligible deployment"); return "" }
			r := normalnode.ReplicationConfig{Enabled: true, Readiness: &normalnode.ReadinessOptions{}}
			switch tc {
			case "assemble":
				s.opts.assemble = func(Config, *vfs.OS, *normalnode.ReplicationConfig) {}
			case "emergency":
				s.emergency = &hostreg.Installed{}
			case "disabled":
				r.Enabled = false
			case "ungated":
				r.Readiness = nil
			}
			if id := s.orderedBoot(r); id.Valid() {
				t.Errorf("got boot %v", id)
			}
		})
	}
}
