//go:build race

package admin

// inspectSlowdown gives an inspection more time in the race detector's builds, which are only for
// tests: it took 29 s there for 255 changes beside other tests, and 4 s without the detector.
const inspectSlowdown = 6
