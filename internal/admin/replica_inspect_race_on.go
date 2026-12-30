//go:build race || slowvm

package admin

// inspectSlowdown gives an inspection more time in the race detector's builds, which are only for
// tests: it took 29 s there for 255 changes beside other tests, and 4 s without the detector. The tag slowvm
// is for a test in emulated VMs, where 130 slots took over 30 s. No release is built with it.
const inspectSlowdown = 6
