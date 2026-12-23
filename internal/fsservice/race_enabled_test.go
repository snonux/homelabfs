//go:build race

package fsservice

// raceDetector reports a -race build:
// TestRemoveObjectWithMoreReleasesThanAReclaimCites then runs fewer cases.
const raceDetector = true
