package viewcontrol

import "os"

// raceSized reports whether the package's long workloads take their reduced
// -race size (task 0u4): under -race, unless HFS_RACE_FULL is set to run the
// full sizes by hand. The package's tests log a few KB in total, so their
// -race cost is CPU, not output: the real provider, bridge, service and
// controller stack instrumented by the race detector. Measured 2026-12-06
// with GOMAXPROCS=4 (go test -race -p 1, the zq3 tests alone, 1106 s):
// TestZQ3RunWorkloadFitsLifetimeBounds 983 s (600 s on its own),
// TestZQ3LeaseCyclesRecycleViewIdentities 594 s, and each T1 replay test
// 236-414 s, all in parallel. A reduced size keeps every assertion: a
// workload only shrinks where the test itself proves the smaller run still
// exceeds the walls it checks, and a fixed-size run that cannot shrink
// skips under -race and keeps running in plain go test.
func raceSized() bool {
	return raceDetector && os.Getenv("HFS_RACE_FULL") == ""
}
