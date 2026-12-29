package transition

import (
	"context"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Request is one step's identical request. Its idempotency key is (Attempt,
// Step.Code, Instance): a retry after a crash or a lost reply sends the same
// key, never a new one, so a participant answers it from persisted state. Only C3 may
// follow a broker's UNKNOWN with a new request (Takeover, part 8, T2); not built yet.
type Request struct {
	Attempt  record.UUID
	Header   AttemptHeader
	Step     Step
	Instance *record.UUID
}

// Outcome is an action's answer. Exactly one of these applies: Superseded
// ends the attempt; a Hold other than Running keeps the step open with
// Reason; otherwise Evidence is the step's COMPLETE evidence, which the
// controller still checks against the step's classes and re-verifies.
// Members is the discovered closure for D1 and D5. Source and BytesRemaining
// feed the status only; they are observations, never authority.
type Outcome struct {
	Evidence       []Evidence
	Members        []record.UUID
	Hold           Hold
	Reason         string
	Superseded     bool
	Source         *record.Launch
	BytesRemaining *uint64
}

// Action is the shared contract of every phase action.
//
// Participants returns the required instances of a per-participant step (it
// is not asked for central steps). Perform runs, or idempotently resends, the
// side effect of one request; after an uncertain outcome it queries actual
// state by the idempotency key and never assumes rollback. Verify re-reads
// the bytes behind recorded evidence and re-verifies them; it has no side
// effect. A digest whose bytes cannot be found is not verified.
type Action interface {
	Participants(ctx context.Context, r Request) ([]record.UUID, error)
	Perform(ctx context.Context, r Request) (Outcome, error)
	Verify(ctx context.Context, r Request, evidence []Evidence) (bool, error)
}

// IntentGuard is optionally implemented by an Action. The controller asks it
// immediately before it writes the first INTENT of a step instance, and never
// again for that instance. ends ends the attempt as superseded and no INTENT
// is written; an error leaves the log as it is. It is for an attempt that may
// still end by itself before a step, and not once that step has begun.
type IntentGuard interface {
	BeforeIntent(ctx context.Context, r Request) (ends bool, err error)
}

// Discoverer runs D1–D5: closure discovery, the closure reservation, gates,
// RAM preservation and the recheck under the reservation.
type Discoverer interface{ Action }

// Closer runs C1–C4: promises, rights close, domain close, close verification.
type Closer interface{ Action }

// Surveyor runs S1–S5: close reports, forwarded reports, exclusion,
// equivalents and survey closure.
type Surveyor interface{ Action }

// Selector runs L1–L2: the issued-grant frontier and slot resolution (RC11).
type Selector interface{ Action }

// Materializer runs M1–M4: pair choice, durable writes at A and B, verify.
type Materializer interface{ Action }

// Installer runs I1–I5 and V1: successor authority, manifest, participants,
// activation, barriers and opening service.
type Installer interface{ Action }
