//go:build !race

package storagecrash

// raceDetector reports a -race build (race_enabled_test.go).
const raceDetector = false
