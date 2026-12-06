//go:build !race

package controlledruntime

// raceDetector reports a -race build; see race_enabled_test.go.
const raceDetector = false
