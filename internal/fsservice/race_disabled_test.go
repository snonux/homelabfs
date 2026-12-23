//go:build !race

package fsservice

// raceDetector reports a -race build (race_enabled_test.go).
const raceDetector = false
