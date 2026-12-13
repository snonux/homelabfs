package handoff

import "context"

// Request is one phase's identical request. Its idempotency key is
// (Attempt, Phase): a resend after a crash or a lost reply carries the same
// key and header, never a new attempt, so participants answer it from their
// persisted state.
type Request struct {
	Attempt UUID
	Header  Header
	Phase   Phase
}

// Outcome is a phase action's answer. Exactly one applies, in this order:
//
//   - Superseded names the SHA-256 of a strictly later reconciled
//     transition's ordinal-1 record (a placement or a transition attempt);
//     the attempt ends SUPERSEDED.
//   - Lost names why cooperation or retention continuity is gone (a failed or
//     missing transfer, lost holder continuity, an unknown source). It is
//     valid from phase 2 on. The attempt never reopens: it falls through to
//     the crash-recovery gates and waits there to be superseded.
//   - Hold other than Running keeps the phase open with Reason.
//   - Otherwise Evidence holds the exact bodies the phase relies on. The
//     controller keeps each body in the control root, names their SHA-256
//     in the COMPLETE record, and completes only after Verify accepts them.
type Outcome struct {
	Evidence   [][]byte
	Hold       Hold
	Reason     string
	Lost       string
	Superseded *Hash
}

// Action is one phase's participant side.
//
// Perform runs, or idempotently resends, the phase's side effect; after an
// uncertain outcome it queries actual state by the idempotency key and never
// assumes rollback. Verify re-checks evidence bodies against current state
// with no side effect; a restart re-verifies every completed phase. Verify
// always receives the distinct bodies in SHA-256 order (the COMPLETE
// record's order), on the first verification and on every re-verification.
type Action interface {
	Perform(ctx context.Context, r Request) (Outcome, error)
	Verify(ctx context.Context, r Request, evidence [][]byte) (bool, error)
}

// Reconciler answers whether the predecessor's gates and authority are
// positively reconciled (every gate reopened under the unchanged
// predecessor), which CANCELED requires.
type Reconciler interface {
	Reconcile(ctx context.Context, r Request) (bool, error)
}
