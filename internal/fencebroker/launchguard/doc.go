// Package launchguard starts an enrolled lab guest only if the fence broker's
// records permit it (docs/spec/Fence-store.md, "Launch guard"). Every launch
// path of the guests has to go through Launch; paths_test.go lists them and
// fails for one that does not.
//
// Beside the start it gives the guest a permit file, without which the guest's
// bhyve ends at once: that closes the starts that no script sees (permit.go). The
// same file tells the guest which launch it is in (package handin).
//
// The guard is off: the scripts have the switch launch_guard=off and run vm
// start as before, the daemon does not import this package, and the host helper
// still reports launch_guard=none, so that no Executor accepts an enrolment.
package launchguard
