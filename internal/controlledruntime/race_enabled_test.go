//go:build race

package controlledruntime

// raceDetector reports a -race build. The race detector makes the
// assembled runtime's request path (JSON round trips, transport ledger
// protection, the native endpoint's /proc checks) several times slower, so
// the T1 replays schedule themselves differently under it (raceSized, task
// eu4).
const raceDetector = true
