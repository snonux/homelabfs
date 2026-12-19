//go:build race

package storagecrash

// raceDetector reports a -race build: TestRestartBoundedByHistory then
// measures a smaller large N (its child's 64,000 writes take minutes
// without the detector).
const raceDetector = true
