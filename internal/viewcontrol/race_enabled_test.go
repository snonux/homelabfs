//go:build race

package viewcontrol

// raceDetector reports a -race build. The race detector makes the real
// daemon stack about 5-10 times slower (every JSON round trip, journal read
// and store export is instrumented), so the long zq3 workloads size or skip
// themselves under it (raceSized, task 0u4).
const raceDetector = true
