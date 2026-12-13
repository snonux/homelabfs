// Package retention is the pure retention lease calculator of task RC19
// (docs/Journal-storage.md, "When segments may be deleted" and "Long outages
// and bounded storage"; docs/spec/Checkpoints.md, "Retention and source
// release"). Calculate performs no I/O and reads no clock: the caller passes
// the durable evidence, the surveyed pins and Now. It deletes nothing; a
// trim executor (RC20) acts on its result under a fresh lease.
//
// For every origin stream, the retained prefix is the UNION of what each
// category still needs, so the first sequence that must be kept (Keep) is the
// minimum over:
//
//   - the origin's protected source release (frames after Release.Through);
//     no release record keeps the whole stream;
//   - every assigned replica's durable coverage as derived by delivery.Derive
//     (frames after the replica's verified checkpoint Through);
//   - catch-up and transfer pins;
//   - recovery holds, read through the RecoveryHolds interface;
//   - home, transaction, result, snapshot, backup and PITR pins.
//
// A safety window then keeps a further Window.Frames sequences and every
// segment closed less than Window.Age before Now. Only closed segments wholly
// below Keep and outside the window are reclaimable, and only as a prefix of
// the stream's segment list (deletion runs in order).
//
// Missing progress is unknown and blocks: a replica without a lag entry or
// with UNKNOWN, CONFLICT or LOST lag, a pin category that was not surveyed, a
// recovery-hold source that is absent or failed, a pin without a position,
// and an inventory with gaps or overlaps all block reclamation (Blocked
// reasons with Unknown set). Capacity pressure never drops an obligation; it
// raises the admission Backpressure signal instead.
//
// Open questions in this scope, decided 2026-12-12 under the owner's
// delegation; the owner may override:
//
//   - "Slowest assigned replica" (Journal-storage.md, GC policy) is not a
//     minimum over replicas that could release an origin: release is the
//     union above, and a CURRENT replica never lowers what an unreleased
//     origin or a pin keeps (RC05 may reword the prose accordingly).
//   - Calculate forwards Input.Delivery to delivery.Derive unchanged, so
//     any retained bases (Delivery.Bases) and holder survey (Delivery.Survey)
//     the caller sets are applied; Calculate adds none of its own. An
//     UNAVAILABLE entry keeps from its Through+1 like BEHIND. A replica whose
//     lag is UNKNOWN, CONFLICT or LOST, or that has no lag entry at all
//     (for example a node listed with two launches), blocks the stream. A
//     HOLE or BEHIND replica keeps everything after its Through without
//     blocking; CHECKPOINT_BLOCKED is reported, not blocking.
//   - A LOST replica blocks until a recorded resync policy transition
//     (RC21) replaces its incremental obligation; this package has no such
//     input yet.
//   - Backpressure: PAUSE when capacity or a replica queue is unknown, or
//     when admitting one MaxRecord would cut into the reserve; THROTTLE when
//     free space above the reserve is within ThrottleMargin or a replica's
//     RAM queue reaches its high water or limit. A full queue throttles
//     rather than pauses because the journal, not RAM, buffers the backlog.
//
// After a trim the caller describes the retained suffix only: Segments need
// not start at sequence 1, and the holders' anchors go in Delivery.Bases.
//
// TransactionPins (txn_pins.go, SN24) derives the home, transaction and
// result pins from verified transaction frames; they are ordinary Pins input,
// and Pin.Wire writes one as a checkpoint RetentionPin through the E4 tags.
//
// Trim (trim.go, RC20) is the v3 trim executor that acts on such a result
// under a fresh lease: whole sealed instances only, release frame, discharge
// check, reclaim intent, anchor and the decided per-instance unlink order.
package retention
