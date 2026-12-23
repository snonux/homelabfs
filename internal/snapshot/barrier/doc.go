// Package barrier is the SN09 restart-recoverable snapshot barrier machine of
// docs/spec/Backup-policy.md ("Admin barrier operations"). One Machine runs on
// the closure's sequencer A and steps one barrier at a time:
//
//	B0 REQUESTED  validate, write kind 24 REQUESTED            durable
//	B1 GATED      close mutation admission (Gate), gate_ms     RAM
//	B2 CUT        checkpoint/closure.Capture, write kind 24 CUT durable
//	B3 PINNED     install the SNAPSHOT pins at the CUT floors  from B2
//	B4 HELD       collect one kind 25 hold-ack per allowlist
//	              entry under hold_ms                          RAM (acks durable)
//	B5 RELEASED   B and A record the decision, write kind 24 RELEASED,
//	              reopen admission                             durable
//
// A deadline expiry, an operator or transition abort and a refused hold-ack
// end the set ABORTED, decided with B in the same way, and reopen the gate;
// they never drop pins. A timeout
// never releases. A restart never resumes a gate: Open reinstalls
// every set's pins by the pin rule (snapshot.Pins), ends every set without a
// terminal record (as it was decided, else ABORTED), then reopens
// admission (the gate may have outlived the machine), and captures nothing. So a crash at any step
// boundary resumes without a second capture or an early release, and an
// interrupted set stays pinned until a kind 26 release.
//
// BackupRelease (ab5, release.go) writes that kind 26: REPLACE, DISCARD or
// RETIRE. B and A decide it first, as they do the end of a set, and Open completes it.
//
// Service runs the machine for the admin socket (W10), for one installed
// authority. A promise that closes the authority ends the running barrier with
// reason transition (Config.Current); an install ends the service, and the
// next sequencer ends the set. replication-serve builds one with
// all_origin_snapshot_holder, off by default (9b5): Gate is
// normalnode.SnapshotGate and Records is book.Records there, over A's stream
// and B's copy (bb5). A bare Log serves tests and the simulator.
package barrier
