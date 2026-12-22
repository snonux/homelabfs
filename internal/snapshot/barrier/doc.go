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
//	B5 RELEASED   write kind 24 RELEASED, reopen admission     durable
//
// A deadline expiry, an operator or transition abort and a refused hold-ack
// write kind 24 ABORTED and reopen the gate; they never drop pins. A timeout
// never releases. A restart never resumes a gate: Open writes ABORTED with
// reason restart for every set without a terminal record, reopens admission
// (the gate may have outlived the machine), captures nothing, and reinstalls
// every set's pins by the pin rule (snapshot.Pins). So a crash at any step
// boundary resumes without a second capture or an early release, and an
// interrupted set stays pinned until a kind 26 release.
//
// Service runs the machine for the admin socket (W10): off by default and
// built by no daemon command. The serving path and the lab do not use it.
// Gate stands in for the I6-equivalent closure gate, which no merged code
// implements. No daemon key may enable a Service before it aborts with reason
// transition when the authority changes: Conflict is read only at B0, so a
// held barrier could otherwise end as RELEASED after a promotion. Log stands
// in for A's stream; the predecessor-stream scan of a successor A is not
// implemented (one Log per closure).
package barrier
