// Package launchguard starts an enrolled lab guest only if the fence broker's
// records permit it (docs/spec/Fence-store.md, "Launch guard"). Every launch
// path of the guests has to go through Launch; paths_test.go lists them and
// fails for one that does not.
//
// Beside the start it gives the guest a permit file, without which the guest's
// bhyve ends at once: that closes the starts that no script sees (permit.go).
//
// The guard is on: the scripts have the switch launch_guard=on, and the host
// helper reports the digest of these sources (paths_test.go) for a guest whose
// configuration is closed. The daemon does not import this package.
package launchguard
