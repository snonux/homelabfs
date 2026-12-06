//go:build !race

package viewcontrol

// raceDetector reports a -race build; see race_enabled_test.go.
const raceDetector = false
