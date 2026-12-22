// Package csirecord keeps the durable CSI publication records of one worker's
// colocated host (task qa5; docs/spec/CSI.md "Record bytes and claim steps"
// and docs/spec/Coordination.md "Publication claims"): stage generations,
// publication generations and the shared RWO claim of each volume.
//
// Store is the host's record file. ClaimStore is the shared compare-and-set
// store, on etcd or in memory. Nothing in this package reads a clock: a claim
// moves only when its holder completed a release, never on silence, a timeout
// or an unreachable store.
//
// The package grants nothing. It mounts nothing, opens no export and starts no
// goroutine, and no daemon or command imports it yet.
package csirecord
