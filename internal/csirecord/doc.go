// Package csirecord keeps the durable CSI publication records of one worker's
// colocated host (task qa5; docs/spec/CSI-records.md
// and docs/spec/Coordination.md "Publication claims"): stage generations,
// publication generations and the exclusive or shared reader claim of each volume.
//
// Store is the host's record file. ClaimStore is the shared compare-and-set
// store, on etcd or in memory. Nothing in this package reads a clock: a claim
// moves only when its holder completed a release, never on silence, a timeout
// or an unreachable store.
//
// The package grants nothing. It mounts nothing, opens no export and starts no
// goroutine.
package csirecord
