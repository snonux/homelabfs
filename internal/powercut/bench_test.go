package powercut

import (
	"path/filepath"
	"testing"
)

// TestBench: both workloads run on a new volume and say how much they wrote
// and how long the acknowledgements took.
func TestBench(t *testing.T) {
	for _, kind := range []string{BenchPayload, BenchIndex} {
		dir := filepath.Join(t.TempDir(), kind)
		if err := BenchInit(t.Context(), dir); err != nil {
			t.Fatal(err)
		}
		r, err := Bench(t.Context(), dir, kind, 60)
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		if r.Commands != 60 || r.Bytes <= 0 || r.P50US <= 0 || r.P50US > r.P99US || r.P99US > r.MaxUS || r.MS <= 0 {
			t.Errorf("%s: %+v", kind, r)
		}
		if _, err := Bench(t.Context(), dir, "other", 1); err == nil {
			t.Error("an unknown workload ran")
		}
	}
}
