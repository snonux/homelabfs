package daemoncli

import "testing"

// Attack (review of cb5): what the gated producer excludes beside the barrier, and what the text says is "not with it".
func TestReviewCb5KeysBesideTheBarrier(t *testing.T) {
	refusedConfigs(t, map[string]func(*Config){
		"control, the gated producer and a transition": func(c *Config) {
			withSnapshotCheckpoints(c)
			c.AllOriginClientIO, c.AllOriginReadiness, c.AllOriginTransition = true, true, true
		},
		"transition": func(c *Config) { besideProducer(c); c.AllOriginReadiness, c.AllOriginTransition = true, true },
		"inspect":    func(c *Config) { besideProducer(c); c.AllOriginReplicaInspect = true },
		"resync":     func(c *Config) { besideProducer(c); c.AllOriginReplicaResync = true },
		"trim":       func(c *Config) { besideProducer(c); c.Trim = true },
		"both":       func(c *Config) { besideProducer(c); c.AllOriginSnapshotCheckpoints = true },
	})
}
