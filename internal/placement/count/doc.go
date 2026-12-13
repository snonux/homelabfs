// Package count implements the thin placement request counters, the
// one-minute PlacementSummary and its collector (task SN15; placement D9
// inputs, also qr3's D10 thin counters). The normative text is
// docs/spec/Preferred-owner.md, "Original request measurement" and the SN14
// addendum "Placement wire, numbers and D9/D10", and the PlacementBucket and
// HFSNCTL kind-20 rows of docs/spec/Normal-format.md, "Placement kinds 20-23".
//
// A Counter belongs to one reporter launch. It counts each original request
// once per immutable identity (frontend domain incarnation, request serial),
// only for its own frontend domains (host-scoped counting), in the one-minute
// bucket of its first admission, charging one unit to each participant volume
// of the closure. Retries and forwards of a known identity, and identities of
// another host's domain, add nothing. Exhausted credits, saturation, missing
// identities and late bindings never refuse a request: they flag the bucket,
// which makes every window containing it INCOMPLETE.
//
// Summarize builds the canonical HFSNCTL kind-20 frame for a closure's
// five-bucket window. The codec lives here, not in internal/journal/record,
// because SN15 touches only internal/placement; its control header is tested
// byte-equal to the record package's HFSNCTL header and its body against an
// independent field-by-field literal. When the record codec gains kind 20,
// this codec should move there unchanged.
//
// A Collector (the sequencer's daemon) accepts summaries into rounds. It
// rejects malformed, foreign-authority, non-current-launch (old incarnation),
// non-increasing or replayed, late and future summaries, holds a summary up to
// the 5 s clock tolerance early, and closes a round complete only with one
// clean COMPLETE or CONTINUED summary from every installed host.
//
// Decided 2026-12-13 under the owner's delegation; the owner may override:
// a summary whose Previous is absent (serial 1 of a new launch) starts a chain
// and is not a chain gap even when the collector has no stored entry; only a
// present Previous that does not match the stored entry is a gap.
//
// Nothing here is wired into the serving path, reads a clock or does I/O; the
// caller supplies bucket IDs, wall and monotonic times. The counter-checkpoint
// file (HFSNPCC) is not implemented: Continue takes the already verified
// predecessor state as input.
package count
