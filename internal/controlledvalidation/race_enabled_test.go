//go:build race

package controlledvalidation

// raceDetector reports a -race build. The race detector (with its checkptr
// instrumentation) makes the journal's record decoding and the service's
// history reads several times slower, so the one fixture that seeds a full
// 256-entry directory skips under it (raceSized, task eu4).
const raceDetector = true
