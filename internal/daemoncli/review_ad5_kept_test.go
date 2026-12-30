package daemoncli

import "testing"

// A plan does not name all_origin_client_io, which the view behind C1 needs too (docs/spec/Takeover/19). It need not: no daemon with
// all_origin_takeover starts without it, whichever other key is there or not, so it is as sure as all_origin_retirement.
func TestReviewNoTakeoverWithoutClientIO(t *testing.T) {
	keys := []func(*Config, bool){
		func(c *Config, on bool) { c.AllOriginCheckpoints = on },
		func(c *Config, on bool) { c.AllOriginRetirement = on },
		func(c *Config, on bool) { c.AllOriginRetention = on },
		func(c *Config, on bool) { c.AllOriginReadiness = on },
		func(c *Config, on bool) { c.AllOriginNFSLabRestart = on },
		func(c *Config, on bool) { c.AllOriginNFSLabTakeover = on },
		func(c *Config, on bool) { c.AllOriginNFSLab, c.AllOriginNFSLabMount = on, on },
		func(c *Config, on bool) { c.AllOriginSnapshotCheckpoints = on },
	}
	for set := range 1 << len(keys) {
		if _, err := loadTakeover(t, func(c *Config) {
			for i, key := range keys {
				key(c, set&(1<<i) != 0)
			}
			c.AllOriginClientIO = false
		}); err == nil {
			t.Fatalf("keys %07b: a daemon that answers a takeover and has no client I/O", set)
		}
	}
}
